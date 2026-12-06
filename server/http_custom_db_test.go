package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/util/auth"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAddCustomDbRoutesInPlace: the hook sits in the same block as ensureDbAuth,
// so the routes are behind the protected group
func TestAddCustomDbRoutesInPlace(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "http.go", nil, 0)
	require.NoError(t, err)

	calls := func(b *ast.BlockStmt, name string) bool {
		var found bool
		for _, st := range b.List {
			ast.Inspect(st, func(n ast.Node) bool {
				if _, ok := n.(*ast.BlockStmt); ok {
					return false
				}
				if id, ok := n.(*ast.Ident); ok && id.Name == name {
					found = true
				}
				return true
			})
		}
		return found
	}

	var guarded, hooked int
	ast.Inspect(f, func(n ast.Node) bool {
		if b, ok := n.(*ast.BlockStmt); ok && calls(b, "addCustomDbRoutes") {
			hooked++
			if calls(b, "ensureDbAuth") {
				guarded++
			}
		}
		return true
	})

	assert.Equal(t, 1, hooked, "addCustomDbRoutes must be called once")
	assert.Equal(t, 1, guarded, "addCustomDbRoutes must sit in the block of ensureDbAuth")
}

// TestCustomDbRoutesNoCollision: the routes are added, none is left out
func TestCustomDbRoutesNoCollision(t *testing.T) {
	routes := map[string]route{
		"deletetariffs": {"DELETE", "/metrics/tariffs", deleteTariffsHandler},
	}
	addCustomDbRoutes(routes)

	for name := range customDbRoutes() {
		assert.Contains(t, routes, name)
	}
	assert.Len(t, routes, 1+len(customDbRoutes()))
}

func TestEegPriceRoutes(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, metrics.SetupSchema())

	base := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	slot := func(n int) time.Time { return base.Add(time.Duration(n) * 15 * time.Minute) }

	for n := range 4 {
		require.NoError(t, metrics.PersistEegPrices(slot(n), new(float64), nil))
	}

	r := mux.NewRouter()
	for _, rt := range customDbRoutes() {
		r.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)
	}

	call := func(method string, q url.Values) (int, string) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/metrics/tariffs/eeg?"+q.Encode(), nil))
		return w.Code, w.Body.String()
	}
	rng := func(from, to int) url.Values {
		return url.Values{"from": {slot(from).Format(time.RFC3339)}, "to": {slot(to).Format(time.RFC3339)}}
	}
	prices := func() map[int64]float64 {
		var rows []struct {
			Ts    int64
			Price float64
		}
		require.NoError(t, db.Instance.Table("tariffs_eeg").Find(&rows).Error)
		res := make(map[int64]float64)
		for _, r := range rows {
			res[r.Ts] = r.Price
		}
		return res
	}

	// set slots 1 and 2 only ([from,to))
	q := rng(1, 3)
	q.Set("price", "0.082")
	code, _ := call(http.MethodPut, q)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, map[int64]float64{slot(0).Unix(): 0, slot(1).Unix(): 0.082, slot(2).Unix(): 0.082, slot(3).Unix(): 0}, prices())

	// missing bound, no or negative or not finite price
	for _, q := range []url.Values{
		{"to": {slot(3).Format(time.RFC3339)}, "price": {"0.1"}},
		{"from": {slot(1).Format(time.RFC3339)}, "price": {"0.1"}},
		func() url.Values { q := rng(0, 4); return q }(),
		func() url.Values { q := rng(0, 4); q.Set("price", "-0.01"); return q }(),
		func() url.Values { q := rng(0, 4); q.Set("price", "Inf"); return q }(),
		func() url.Values { q := rng(0, 4); q.Set("price", "NaN"); return q }(),
	} {
		code, _ := call(http.MethodPut, q)
		assert.Equal(t, http.StatusBadRequest, code, q.Encode())
	}
	assert.Equal(t, 0.082, prices()[slot(1).Unix()], "rejected requests change nothing")

	code, _ = call(http.MethodDelete, url.Values{"from": {slot(0).Format(time.RFC3339)}})
	assert.Equal(t, http.StatusBadRequest, code)

	// delete slot 0 and 1
	code, body := call(http.MethodDelete, rng(0, 2))
	assert.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"deleted":2}`, body)
	assert.Equal(t, map[int64]float64{slot(2).Unix(): 0.082, slot(3).Unix(): 0}, prices())
}

// TestFeedInRoutes: the summary shows what the deletion removes without changing
// it, the deletion sets the feed-in of the range to 0, and both need the admin
// password
func TestFeedInRoutes(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, metrics.SetupSchema())

	_, err := metrics.NewCollector(metrics.Grid, "grid", "grid")
	require.NoError(t, err)

	base := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	slot := func(n int) time.Time { return base.Add(time.Duration(n) * 15 * time.Minute) }
	require.NoError(t, db.Instance.Exec(`INSERT INTO meters (meter, ts, energy, return_energy)
		SELECT id, ?, 2, 3 FROM entities WHERE "group" = 'grid'`, slot(0).Unix()).Error)
	require.NoError(t, db.Instance.Exec(`INSERT INTO meters (meter, ts, energy, return_energy)
		SELECT id, ?, 2, 3 FROM entities WHERE "group" = 'grid'`, slot(1).Unix()).Error)

	const pw = "secret"
	authed := fakeAuth{mode: auth.Enabled, password: pw}

	r := mux.NewRouter()
	sub := r.PathPrefix("/db").Subrouter()
	sub.Use(ensureDbAuth(authed))
	for _, rt := range customDbRoutes() {
		sub.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)
	}

	call := func(method, password string, from, to int) (int, string) {
		q := url.Values{"from": {slot(from).Format(time.RFC3339)}, "to": {slot(to).Format(time.RFC3339)}}
		req := httptest.NewRequest(method, "/db/metrics/feedin?"+q.Encode(), nil)
		if password != "" {
			req.Header.Set("X-Admin-Password", password)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}

	// without the password nothing happens
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		code, _ := call(method, "", 0, 2)
		assert.Equal(t, http.StatusUnauthorized, code, method)
		code, _ = call(method, "wrong", 0, 2)
		assert.Equal(t, http.StatusUnauthorized, code, method)
	}

	code, body := call(http.MethodGet, pw, 0, 2)
	assert.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"energy":6,"revenue":0}`, body)

	// the second slot only
	code, body = call(http.MethodDelete, pw, 1, 2)
	assert.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"deleted":1}`, body)

	_, body = call(http.MethodGet, pw, 0, 2)
	assert.JSONEq(t, `{"energy":3,"revenue":0}`, body)

	// the draw is as it was
	var energy float64
	require.NoError(t, db.Instance.Raw(`SELECT SUM(energy) FROM meters`).Scan(&energy).Error)
	assert.Equal(t, 4.0, energy)

	// a range without sense
	code, _ = call(http.MethodDelete, pw, 2, 0)
	assert.Equal(t, http.StatusBadRequest, code)
}

// TestFeedInRoutesDatabaseError: a failing database is a 500, an invalid range a 400
func TestFeedInRoutesDatabaseError(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, metrics.SetupSchema())

	r := mux.NewRouter()
	for _, rt := range customDbRoutes() {
		r.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)
	}

	base := time.Date(2026, 9, 10, 0, 0, 0, 0, time.UTC)
	call := func(method string, from, to time.Time) int {
		q := url.Values{"from": {from.Format(time.RFC3339)}, "to": {to.Format(time.RFC3339)}}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/metrics/feedin?"+q.Encode(), nil))
		return w.Code
	}

	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		assert.Equal(t, http.StatusBadRequest, call(method, base.Add(time.Hour), base), method+" invalid range")
		assert.Equal(t, http.StatusBadRequest, call(method, base, time.Now().AddDate(0, 0, 1)), method+" today")
	}

	require.NoError(t, db.Instance.Migrator().DropTable("meters"))
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		assert.Equal(t, http.StatusInternalServerError, call(method, base, base.AddDate(0, 0, 1)), method+" database error")
	}
}

// TestFeedInRecalcRoutes: the preview shows old and new feed-in without changing
// it, the POST sets the feed-in to the balance, both need the admin password, a
// range reaching into today is a 400
func TestFeedInRecalcRoutes(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, metrics.SetupSchema())

	_, err := metrics.NewCollector(metrics.Grid, "grid", "grid")
	require.NoError(t, err)
	_, err = metrics.NewCollector(metrics.Home, "home", "home")
	require.NoError(t, err)
	_, err = metrics.NewCollector(metrics.PV, "pv", "pv")
	require.NoError(t, err)

	// pv 1, draw 2, feed-in 2 (a copy of the draw), home 2: balance 1 + 2 - 2 = 1
	base := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	require.NoError(t, db.Instance.Exec(`INSERT INTO meters (meter, ts, energy, return_energy)
		SELECT id, ?, 2, 2 FROM entities WHERE "group" = 'grid'`, base.Unix()).Error)
	require.NoError(t, db.Instance.Exec(`INSERT INTO meters (meter, ts, energy, return_energy)
		SELECT id, ?, 2, 0 FROM entities WHERE "group" = 'home'`, base.Unix()).Error)
	require.NoError(t, db.Instance.Exec(`INSERT INTO meters (meter, ts, energy, return_energy)
		SELECT id, ?, 1, 0 FROM entities WHERE "group" = 'pv'`, base.Unix()).Error)

	const pw = "secret"
	r := mux.NewRouter()
	sub := r.PathPrefix("/db").Subrouter()
	sub.Use(ensureDbAuth(fakeAuth{mode: auth.Enabled, password: pw}))
	for _, rt := range customDbRoutes() {
		sub.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)
	}

	call := func(method, password string, from, to time.Time) (int, string) {
		q := url.Values{"from": {from.Format(time.RFC3339)}, "to": {to.Format(time.RFC3339)}}
		req := httptest.NewRequest(method, "/db/metrics/feedinrecalc?"+q.Encode(), nil)
		if password != "" {
			req.Header.Set("X-Admin-Password", password)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	day, next := base.Add(-12*time.Hour), base.Add(12*time.Hour)

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		code, _ := call(method, "", day, next)
		assert.Equal(t, http.StatusUnauthorized, code, method)
	}

	code, body := call(http.MethodGet, pw, day, next)
	assert.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"oldEnergy":2,"newEnergy":1,"oldRevenue":0,"newRevenue":0,"skipped":0}`, body)

	var stored float64
	require.NoError(t, db.Instance.Raw(`SELECT SUM(return_energy) FROM meters`).Scan(&stored).Error)
	assert.Equal(t, 2.0, stored, "the preview changes nothing")

	code, body = call(http.MethodPost, pw, day, next)
	assert.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"changed":1}`, body)
	require.NoError(t, db.Instance.Raw(`SELECT SUM(return_energy) FROM meters`).Scan(&stored).Error)
	assert.Equal(t, 1.0, stored)

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		code, _ = call(method, pw, next, day)
		assert.Equal(t, http.StatusBadRequest, code, method+" invalid range")
		code, _ = call(method, pw, day, time.Now().AddDate(0, 0, 1))
		assert.Equal(t, http.StatusBadRequest, code, method+" today")
	}
}

// kind=import sets and deletes the import price, the export price stays; an
// unknown kind is a 400
func TestEegPriceRoutesKind(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, metrics.SetupSchema())

	base := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	price, imp := 0.08, 0.14
	require.NoError(t, metrics.PersistEegPrices(base, &price, &imp))

	r := mux.NewRouter()
	for _, rt := range customDbRoutes() {
		r.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)
	}
	call := func(method string, extra url.Values) int {
		q := url.Values{"from": {base.Format(time.RFC3339)}, "to": {base.Add(time.Hour).Format(time.RFC3339)}}
		for k, v := range extra {
			q[k] = v
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/metrics/tariffs/eeg?"+q.Encode(), nil))
		return w.Code
	}
	row := func() (p, i *float64) {
		var rows []struct {
			Price  *float64
			Import *float64
		}
		require.NoError(t, db.Instance.Table("tariffs_eeg").Find(&rows).Error)
		require.Len(t, rows, 1)
		return rows[0].Price, rows[0].Import
	}

	assert.Equal(t, http.StatusOK, call(http.MethodPut, url.Values{"price": {"0.2"}, "kind": {"import"}}))
	p, i := row()
	assert.Equal(t, 0.08, *p)
	assert.Equal(t, 0.2, *i)

	assert.Equal(t, http.StatusBadRequest, call(http.MethodPut, url.Values{"price": {"0.2"}, "kind": {"x"}}))
	assert.Equal(t, http.StatusBadRequest, call(http.MethodDelete, url.Values{"kind": {"x"}}))

	assert.Equal(t, http.StatusOK, call(http.MethodDelete, url.Values{"kind": {"import"}}))
	p, i = row()
	assert.Equal(t, 0.08, *p)
	assert.Nil(t, i)
}

// a failing query of the summary is a 500, a bad parameter a 400
func TestEegSummaryRouteStatus(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })

	get := func(q string) int {
		w := httptest.NewRecorder()
		eegSummaryHandler(w, httptest.NewRequest(http.MethodGet, "/eegsummary?"+q, nil))
		return w.Code
	}

	assert.Equal(t, http.StatusBadRequest, get("from=yesterday"))
	// no energy tables: the query fails
	require.NoError(t, db.Instance.Exec("DROP TABLE IF EXISTS meters").Error)
	assert.Equal(t, http.StatusInternalServerError, get(""))
}

// an unknown aggregate is a 400, a failing query a 500
func TestGridChargeRouteStatus(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })

	get := func(q string) int {
		w := httptest.NewRecorder()
		gridChargeHandler(w, httptest.NewRequest(http.MethodGet, "/gridcharge?"+q, nil))
		return w.Code
	}

	assert.Equal(t, http.StatusBadRequest, get("from=yesterday"))
	assert.Equal(t, http.StatusBadRequest, get("aggregate=week"))
	// no energy tables: the query fails
	require.NoError(t, db.Instance.Exec("DROP TABLE IF EXISTS meters").Error)
	assert.Equal(t, http.StatusInternalServerError, get("aggregate=day"))
}

// TestGapFillRoutes: the preview lists the gap and its energy without changing
// anything, the POST fills it, both need the admin password, a range that cannot
// be taken is a 400
func TestGapFillRoutes(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, metrics.SetupSchema())

	_, err := metrics.NewCollector(metrics.Grid, "grid", "grid")
	require.NoError(t, err)

	// down for one slot: 08:00 is missing, 08:15 holds the energy of both slots
	base := time.Date(2026, 9, 10, 7, 45, 0, 0, time.UTC)
	require.NoError(t, db.Instance.Exec(`INSERT INTO meters (meter, ts, energy, return_energy, recovered)
		SELECT id, ?, 1, 0, 0 FROM entities WHERE "group" = 'grid'`, base.Unix()).Error)
	require.NoError(t, db.Instance.Exec(`INSERT INTO meters (meter, ts, energy, return_energy, recovered)
		SELECT id, ?, 4, 0, 1 FROM entities WHERE "group" = 'grid'`, base.Add(30*time.Minute).Unix()).Error)

	// the day before gives the shape
	for _, d := range []time.Duration{15 * time.Minute, 30 * time.Minute} {
		require.NoError(t, db.Instance.Exec(`INSERT INTO meters (meter, ts, energy, return_energy, recovered)
			SELECT id, ?, 1, 0, 0 FROM entities WHERE "group" = 'grid'`, base.Add(d-24*time.Hour).Unix()).Error)
	}

	const pw = "secret"
	r := mux.NewRouter()
	sub := r.PathPrefix("/db").Subrouter()
	sub.Use(ensureDbAuth(fakeAuth{mode: auth.Enabled, password: pw}))
	for _, rt := range customDbRoutes() {
		sub.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)
	}

	call := func(method, password string, from, to time.Time) (int, string) {
		q := url.Values{"from": {from.Format(time.RFC3339)}, "to": {to.Format(time.RFC3339)}}
		req := httptest.NewRequest(method, "/db/metrics/gapfill?"+q.Encode(), nil)
		if password != "" {
			req.Header.Set("X-Admin-Password", password)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	day, next := base.Add(-12*time.Hour), base.Add(12*time.Hour)

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		code, _ := call(method, "", day, next)
		assert.Equal(t, http.StatusUnauthorized, code, method)
	}

	code, body := call(http.MethodGet, pw, day, next)
	assert.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"gaps":[{"start":"`+base.Add(15*time.Minute).In(time.Local).Format(time.RFC3339)+
		`","slots":1,"groups":[{"group":"grid","energy":4,"returnEnergy":0}]}]}`, body)

	var rows int64
	require.NoError(t, db.Instance.Raw(`SELECT COUNT(*) FROM meters`).Scan(&rows).Error)
	assert.EqualValues(t, 4, rows, "the preview changes nothing")

	code, body = call(http.MethodPost, pw, day, next)
	assert.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"written":1}`, body)
	require.NoError(t, db.Instance.Raw(`SELECT COUNT(*) FROM meters`).Scan(&rows).Error)
	assert.EqualValues(t, 5, rows)

	code, body = call(http.MethodGet, pw, day, next)
	assert.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"gaps":[]}`, body, "the gap is closed")

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		code, _ = call(method, pw, next, day)
		assert.Equal(t, http.StatusBadRequest, code, method+" invalid range")
		code, _ = call(method, pw, day, day.AddDate(2, 0, 0))
		assert.Equal(t, http.StatusBadRequest, code, method+" too long")
	}
}
