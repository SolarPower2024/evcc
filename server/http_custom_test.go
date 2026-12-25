package server

import (
	"compress/gzip"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/evcc-io/evcc/core"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/lm"
	"github.com/evcc-io/evcc/core/lm/profile"
	"github.com/evcc-io/evcc/core/logfile"
	"github.com/evcc-io/evcc/core/site"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/auth"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNamePatternMatchesUiDevices is the regression test for device names like
// db:3, which the first version of a custom route rejected with a 404
func TestNamePatternMatchesUiDevices(t *testing.T) {
	var got string

	r := mux.NewRouter()
	r.Methods(http.MethodPost).Path("/lmpriority/{name:" + namePattern + "}/{value:[0-9]+}").HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = mux.Vars(r)["name"]
	})

	for path, want := range map[string]string{
		"/lmpriority/wallbox/5": "wallbox",
		"/lmpriority/db:1/5":    "db:1",
		"/lmpriority/db%3A12/5": "db:12", // as sent by encodeURIComponent
	} {
		got = ""
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))

		assert.Equal(t, http.StatusOK, w.Code, path)
		assert.Equal(t, want, got, path)
	}
}

// TestMergeRoutesKeepsUpstream: a custom route colliding with an upstream one by
// name or by method and path is left out, upstream's stays
func TestMergeRoutesKeepsUpstream(t *testing.T) {
	upstream := func(w http.ResponseWriter, r *http.Request) {}
	routes := map[string]route{
		"limit": {"POST", "/limit/{value:[0-9]+}", upstream},
		"state": {"GET", "/state", upstream},
	}

	left := mergeRoutes(routes, map[string]route{
		"limit":     {"POST", "/other/{value:[0-9]+}", nil},  // same name
		"mystate":   {"GET", "/state", nil},                  // same method and path
		"poststate": {"POST", "/state", nil},                 // other method: fine
		"new":       {"POST", "/new/{value:[0-9]+}", nil},    // fine
		"otherre":   {"POST", "/limit/{value:[0-9.]+}", nil}, // same path, other expression
	})

	assert.Equal(t, []string{"limit", "mystate", "otherre"}, left)
	assert.Equal(t, "/limit/{value:[0-9]+}", routes["limit"].Pattern)
	assert.NotNil(t, routes["limit"].HandlerFunc)
	assert.NotContains(t, routes, "mystate")
	assert.Contains(t, routes, "poststate")
	assert.Contains(t, routes, "new")
}

// profileSite records the profile the handler saves
type profileSite struct {
	site.API
	saved int
}

func (s *profileSite) SaveLmProfile(p profile.Profile) (profile.Profile, error) {
	s.saved++
	return p, nil
}

// TestLmProfileBodyLimit: a profile is a few hundred bytes, an oversized body is
// refused before it is read into memory
func TestLmProfileBodyLimit(t *testing.T) {
	s := new(profileSite)
	h := lmProfileSaveHandler(s)

	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodPost, "/lmprofile", strings.NewReader(`{"name":"Sommer"}`)))
	assert.Equal(t, http.StatusOK, w.Code)

	big := `{"name":"` + strings.Repeat("x", 100<<10) + `"}`
	w = httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodPost, "/lmprofile", strings.NewReader(big)))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, 1, s.saved)
}

// openCustomRoutes are the site routes that need no login. The list is apart from the
// tables on purpose: a route that gets into customOperateRoutes, new or moved there,
// fails TestCustomRoutesAuth until it is listed here too.
var openCustomRoutes = []string{
	"batterysocgridcharge", "batterysocgridchargestart", "batterysocgridchargestop",
	"batterygridchargeonce", "batterygridchargeonceuntil", "batterygridchargeoncecancel",
	"lmprofileapply", "snowcover", "snowauto",
	"peakshaving", "peakshavingreserve", "peakshavingevents", "feedinsplit", "eegsummary", "gridcharge",
	"trips", "tripsset", "tripskip", "tripskipclear", "tripsource",
}

// customSiteRoutes are the site routes of both tables, a name must not be in both
func customSiteRoutes(t *testing.T, site site.API) map[string]route {
	t.Helper()
	routes := customConfigRoutes(site)
	assert.Empty(t, mergeRoutes(routes, customOperateRoutes(site)), "route in both tables")
	return routes
}

// customRouter serves the site routes without authentication
func customRouter(t *testing.T, site site.API) *mux.Router {
	t.Helper()
	r := mux.NewRouter()
	for _, rt := range customSiteRoutes(t, site) {
		r.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)
	}
	return r
}

// customRouteSamples is a request for every custom route, and for no other: a route
// that is added or goes needs a change here, TestCustomRoutesMatch checks that.
var customRouteSamples = map[string]string{
	"batterysocgridcharge":          "/batterysocgridcharge/true",
	"batterysocgridchargestart":     "/batterysocgridchargestart/25",
	"batterysocgridchargestop":      "/batterysocgridchargestop/85",
	"batterygridchargemode":         "/batterygridchargemode/soc",
	"batterygridchargeonce":         "/batterygridchargeonce/80",
	"batterygridchargeonceuntil":    "/batterygridchargeonce/80/06:30",
	"batterygridchargeoncecancel":   "/batterygridchargeonce",
	"lmpriority":                    "/lmpriority/db%3A3/7",
	"lmshedguard":                   "/lmshedguard/10",
	"lmshedprotect":                 "/lmshedprotect/db:3/true",
	"batteryidentuse":               "/batteryidentuse/true",
	"lmadvanced":                    "/lmadvanced/hysteresis/3",
	"lmexportforecast":              "/lmexportforecast/sensor.evcc_einspeiseprognose",
	"lmexportforecastdelete":        "/lmexportforecast",
	"lmprofile":                     "/lmprofile",
	"lmprofiledelete":               "/lmprofile/abc1",
	"lmprofileapply":                "/lmprofile/abc1/apply",
	"eeg":                           "/eeg",
	"chartcolors":                   "/chartcolors",
	"feedinsplit":                   "/feedinsplit?from=2026-09-01&to=2026-10-01&aggregate=day",
	"eegsummary":                    "/eegsummary?from=2026-09-01T00:00:00Z&to=2026-10-01T00:00:00Z",
	"gridcharge":                    "/gridcharge?from=2026-09-01&to=2026-10-01&aggregate=day",
	"logfile":                       "/logfile",
	"logfileset":                    "/logfile",
	"logfiledownload":               "/logfile/files/evcc-2026-10-05.log",
	"snowcover":                     "/snowcover/true",
	"snowauto":                      "/snowauto/false",
	"gapfillauto":                   "/gapfillauto/true",
	"peakshaving":                   "/peakshaving/false",
	"peakshavinglimit":              "/peakshavinglimit/7000",
	"peakshavingreserve":            "/peakshavingreserve/40",
	"peakshavingbatterytype":        "/peakshavingbatterytype/marstek",
	"peakshavingprotswitch":         "/peakshavingprotswitch/switch.marstek_venus_system_spitzenlastkappung",
	"peakshavingprotswitchdelete":   "/peakshavingprotswitch",
	"peakshavingprotlimit":          "/peakshavingprotlimit/number.marstek_venus_system_spitzenlastkappung_limit",
	"peakshavingprotlimitdelete":    "/peakshavingprotlimit",
	"peakshavingprotsoc":            "/peakshavingprotsoc/number.marstek_venus_system_spitzenlastkappung_soc_schwelle",
	"peakshavingprotsocdelete":      "/peakshavingprotsoc",
	"peakshavingwindow":             "/peakshavingwindow/ha",
	"peakshavingwindowswitch":       "/peakshavingwindowswitch/switch.omnibattery_peak_window_15min_enabled",
	"peakshavingwindowswitchdelete": "/peakshavingwindowswitch",
	"peakshavingchargeentity":       "/peakshavingchargeentity/input_number.charge",
	"peakshavingchargeentitydelete": "/peakshavingchargeentity",
	"peakshavingevents":             "/peakshaving/events",
	"peakreset":                     "/peakreset",
	"trips":                         "/vehicles/vehicle_1/trips",
	"tripsset":                      "/vehicles/vehicle_1/trips",
	"tripskip":                      "/vehicles/vehicle_1/trips/1/skip",
	"tripskipclear":                 "/vehicles/vehicle_1/trips/1/skip",
	"tripsource":                    "/vehicles/vehicle_1/tripsource",
}

// TestCustomRoutesMatch sends a request to every custom route through a real
// site: each one must be matched by its own route and answered by its handler. Errors of the site
// without devices are fine here; the values that need none are checked as set.
func TestCustomRoutesMatch(t *testing.T) {
	site := core.NewSite()
	routes := customSiteRoutes(t, site)
	r := customRouter(t, site)

	for name := range customRouteSamples {
		assert.Contains(t, routes, name, "sample without a route")
	}

	for name, rt := range routes {
		sample, ok := customRouteSamples[name]
		if !assert.True(t, ok, "no sample for route %s", name) {
			continue
		}

		var body io.Reader
		switch name {
		case "lmprofile":
			body = strings.NewReader(`{"name":"Sommer","gridCharge":true}`)
		case "eeg":
			body = strings.NewReader(`{"importEntity":"sensor.eeg_import","importPrice":0.14,"exportEntity":"","exportPrice":null}`)
		case "chartcolors":
			body = strings.NewReader(`{"key":"grid","color":"#2563EB"}`)
		case "tripsset":
			body = strings.NewReader(`[{"occasion":"work","active":true,"weekdays":[1],"time":"07:30","endTime":"17:30","km":25,"roundTrip":true}]`)
		case "tripsource":
			body = strings.NewReader(`{"source":"fixed","consumption":28}`)
		}

		req := httptest.NewRequest(rt.Method, sample, body)

		// the router finds this route, not another one
		var m mux.RouteMatch
		if assert.True(t, r.Match(req, &m), "%s %s", rt.Method, sample) {
			assert.Equal(t, rt.Pattern, must(m.Route.GetPathTemplate()), "%s %s", rt.Method, sample)
		}

		// and its handler answers
		r.ServeHTTP(httptest.NewRecorder(), req)
	}

	// parsed and applied
	assert.Equal(t, 10, site.GetLmShedGuard())
	assert.Equal(t, 7000.0, site.GetPeakShavingLimit())
	assert.Equal(t, 40.0, site.GetPeakShavingReserve())
	assert.Equal(t, "marstek", site.GetPeakShavingBatteryType())
	// the detection is on by default: the route turned it off
	// (the snow switch is not checked, see core: TestSnowAutoHandOff)
	assert.False(t, site.GetSnowAuto())
	assert.True(t, site.GetGapFillAuto())
}

// TestPeakMarstekRoutes: the battery type takes byd and marstek only, the entities
// of a wrong domain are a 400 and the type stays
func TestPeakMarstekRoutes(t *testing.T) {
	site := core.NewSite()
	r := customRouter(t, site)

	do := func(method, path string) int {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w.Code
	}

	assert.Equal(t, http.StatusOK, do(http.MethodPost, "/peakshavingbatterytype/marstek"))
	assert.Equal(t, "marstek", site.GetPeakShavingBatteryType())
	assert.Equal(t, http.StatusNotFound, do(http.MethodPost, "/peakshavingbatterytype/zendure"))
	assert.Equal(t, "marstek", site.GetPeakShavingBatteryType())
	assert.Equal(t, http.StatusOK, do(http.MethodPost, "/peakshavingbatterytype/byd"))
	assert.Equal(t, "byd", site.GetPeakShavingBatteryType())

	// the entities of Omnibattery's peak shaving: a switch and two numbers
	assert.Equal(t, http.StatusBadRequest, do(http.MethodPost, "/peakshavingprotswitch/sensor.x"))
	assert.Equal(t, http.StatusBadRequest, do(http.MethodPost, "/peakshavingprotswitch/number.x"))
	assert.Equal(t, http.StatusBadRequest, do(http.MethodPost, "/peakshavingprotlimit/sensor.x"))
	assert.Equal(t, http.StatusBadRequest, do(http.MethodPost, "/peakshavingprotlimit/switch.x"))
	assert.Equal(t, http.StatusBadRequest, do(http.MethodPost, "/peakshavingprotsoc/sensor.x"))
	assert.Equal(t, http.StatusBadRequest, do(http.MethodPost, "/peakshavingprotsoc/switch.x"))
	assert.Empty(t, site.GetPeakShavingProtSwitch())
	assert.Empty(t, site.GetPeakShavingProtLimit())
	assert.Empty(t, site.GetPeakShavingProtSoc())

	assert.Equal(t, http.StatusOK, do(http.MethodPost, "/peakshavingprotswitch/switch.prot"))
	assert.Equal(t, "switch.prot", site.GetPeakShavingProtSwitch())
	assert.Equal(t, http.StatusOK, do(http.MethodPost, "/peakshavingprotswitch/input_boolean.prot"))
	assert.Equal(t, "input_boolean.prot", site.GetPeakShavingProtSwitch())
	assert.Equal(t, http.StatusOK, do(http.MethodDelete, "/peakshavingprotswitch"))
	assert.Empty(t, site.GetPeakShavingProtSwitch())
	assert.Equal(t, http.StatusOK, do(http.MethodDelete, "/peakshavingprotlimit"))
	assert.Equal(t, http.StatusOK, do(http.MethodDelete, "/peakshavingprotsoc"))
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// TestCustomRoutesAuth sends every route of the fork through evcc's real router: the
// routes below api/db need the admin password, those of openCustomRoutes nothing, all
// others a login or the api key. Without authentication set, only the open ones pass.
func TestCustomRoutesAuth(t *testing.T) {
	// a name left in the list would let a later route of that name pass unnoticed
	assert.ElementsMatch(t, openCustomRoutes, slices.Collect(maps.Keys(customOperateRoutes(core.NewSite()))))

	// what evcc's table gets is what is checked here, no third source
	added := make(map[string]route)
	addCustomSiteRoutes(added, core.NewSite())
	assert.ElementsMatch(t, slices.Collect(maps.Keys(customSiteRoutes(t, core.NewSite()))), slices.Collect(maps.Keys(added)))

	const pw, key = "secret", "evcc_token"
	enabled := fakeAuth{mode: auth.Enabled, password: pw, apiKey: key}
	session := authCookieName + "=jwt"

	t.Cleanup(func() { customAuth.Store(nil) })

	for _, tc := range []struct {
		name             string
		auth             auth.Auth
		header           http.Header
		config, database bool // passes
	}{
		{"without login", enabled, nil, false, false},
		{"wrong key", enabled, http.Header{"Authorization": {"Bearer wrong"}}, false, false},
		{"session", enabled, http.Header{"Cookie": {session}}, true, false},
		{"session and password", enabled, http.Header{"Cookie": {session}, "X-Admin-Password": {pw}}, true, true},
		{"api key", enabled, http.Header{"Authorization": {"Bearer " + key}}, true, true},
		{"authentication disabled", fakeAuth{mode: auth.Disabled}, nil, true, true},
		{"locked", fakeAuth{mode: auth.Locked, apiKey: key}, http.Header{"Authorization": {"Bearer " + key}}, false, false},
		{"no authentication set", nil, http.Header{"Authorization": {"Bearer " + key}}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := core.NewSite()
			httpd := NewHTTPd("127.0.0.1:0", nil, Customization{})
			httpd.RegisterSiteHandlers(site)
			customAuth.Store(nil)
			if tc.auth != nil {
				httpd.RegisterSystemHandler(site, func(string, any) {}, util.NewParamCache(), tc.auth, func() {}, "", nil)
			}

			passes := func(method, path string) bool {
				req := httptest.NewRequest(method, "/api"+path, nil)
				maps.Copy(req.Header, tc.header)
				w := httptest.NewRecorder()
				httpd.Server.Handler.ServeHTTP(w, req)
				return w.Code != http.StatusUnauthorized
			}

			for name, rt := range customSiteRoutes(t, site) {
				open := slices.Contains(openCustomRoutes, name)
				assert.Equal(t, open || tc.config, passes(rt.Method, customRouteSamples[name]), name)
			}

			if tc.auth != nil {
				for name, rt := range customDbRoutes() {
					assert.Equal(t, tc.database, passes(rt.Method, "/db"+rt.Pattern), name)
				}
			}
		})
	}
}

// TestCustomRoutesAgainstEvccRouter: in evcc's real route table, each custom
// route is matched by itself and by no other route. No match means evcc has a
// route of the same name and the custom one was left out, a second match an
// overlap, for example after an evcc update.
func TestCustomRoutesAgainstEvccRouter(t *testing.T) {
	site := core.NewSite()

	httpd := NewHTTPd("127.0.0.1:0", nil, Customization{})
	httpd.RegisterSiteHandlers(site)

	router := httpd.Server.Handler.(*mux.Router)

	for name, rt := range customSiteRoutes(t, site) {
		sample, ok := customRouteSamples[name]
		if !assert.True(t, ok, "no sample for route %s", name) {
			continue
		}

		var hits []string
		assert.NoError(t, router.Walk(func(route *mux.Route, _ *mux.Router, _ []*mux.Route) error {
			if route.GetHandler() == nil {
				return nil
			}

			var m mux.RouteMatch
			if route.Match(httptest.NewRequest(rt.Method, "/api"+sample, nil), &m) {
				tpl, _ := route.GetPathTemplate()
				hits = append(hits, tpl)
			}
			return nil
		}))

		assert.Equal(t, []string{"/api" + rt.Pattern}, hits, "route %s: %s %s", name, rt.Method, sample)
	}
}

// TestPatternShape: the expressions of the variables are dropped, also with
// braces inside
func TestPatternShape(t *testing.T) {
	assert.Equal(t, "/limit/{value}", patternShape("/limit/{value:[0-9]+}"))
	assert.Equal(t, "/batterygridchargeonce/{soc}/{until}", patternShape("/batterygridchargeonce/{soc:[0-9]+}/{until:[0-9]{2}:[0-9]{2}}"))
	assert.Equal(t, "/state", patternShape("/state"))
	assert.Equal(t, "/a/{b}", patternShape("/a/{b}"))
}

// TestPeakEventsRoute: the peak shaving dialog asks for its events, a list even when empty
func TestPeakEventsRoute(t *testing.T) {
	site := core.NewSite()

	w := httptest.NewRecorder()
	customRouter(t, site).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/peakshaving/events", nil))

	assert.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, "[]", w.Body.String())

	// the switch of peak shaving keeps its own route
	assert.NotContains(t, customOperateRoutes(site)["peakshavingevents"].Pattern, "{value")
}

// TestLogFileRoutes runs in evcc's real route table: setting, state and download, new lines arrive by
// themselves. The files come as they lie, without Content-Encoding also for a client that accepts gzip
// (hook noCompressLogFiles).
func TestLogFileRoutes(t *testing.T) {
	dir := t.TempDir()
	prev := logfile.Folder
	logfile.Folder = func() string { return dir }
	setCustomAuth(fakeAuth{mode: auth.Disabled})
	t.Cleanup(func() {
		_ = logfile.Set(logfile.Config{Level: "debug", Days: 14})
		_ = settings.Delete(keys.LogFile)
		logfile.Folder = prev
		customAuth.Store(nil)
	})

	httpd := NewHTTPd("127.0.0.1:0", nil, Customization{})
	httpd.RegisterSiteHandlers(core.NewSite())

	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/logfile"+path, strings.NewReader(body))
		req.Header.Set("Accept-Encoding", "gzip, deflate")
		w := httptest.NewRecorder()
		httpd.Server.Handler.ServeHTTP(w, req)
		return w
	}

	get := func() string {
		zr, err := gzip.NewReader(do(http.MethodGet, "", "").Body)
		require.NoError(t, err)
		return string(must(io.ReadAll(zr)))
	}
	assert.Contains(t, get(), `"enabled":false`)

	// disabled: stored, nothing written
	w := do(http.MethodPost, "", `{"enabled":false,"level":"WARN","days":7,"dir":"/ignored"}`)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, must(os.ReadDir(dir)))
	assert.Contains(t, get(), `"level":"warn","days":7`)
	assert.NotContains(t, get(), "ignored")

	for _, body := range []string{
		`{"enabled":true,"level":"loud","days":7}`,
		`{"enabled":true,"level":"info","days":0}`,
		`{"enabled":true,"level":"info","days":91}`,
		`{"enabled":true,"level":"info"}`,
		`not json`,
	} {
		assert.Equal(t, http.StatusBadRequest, do(http.MethodPost, "", body).Code, body)
	}
	assert.Equal(t, http.StatusOK, do(http.MethodPost, "", `{"enabled":true,"level":"INFO","days":7}`).Code)
	assert.Equal(t, "gzip", do(http.MethodGet, "", "").Header().Get("Content-Encoding"), "the other routes stay compressed")

	today := "evcc-" + time.Now().Format(time.DateOnly) + ".log"
	util.NewLogger("tstdl").INFO.Print("written by the ticker")
	assert.Eventually(t, func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, today))
		return strings.Contains(string(b), "written by the ticker")
	}, 5*time.Second, 100*time.Millisecond)

	packed := "evcc-" + time.Now().AddDate(0, 0, -1).Format(time.DateOnly) + ".log.gz"
	require.NoError(t, os.WriteFile(filepath.Join(dir, packed), []byte("\x1f\x8b as it lies \x00"), 0o644))
	util.NewLogger("tstdl").INFO.Print("not flushed yet")

	for name, want := range map[string]string{packed: "\x1f\x8b as it lies \x00", today: "not flushed yet"} {
		w := do(http.MethodGet, "/files/"+name, "")
		assert.Equal(t, http.StatusOK, w.Code, name)
		assert.Contains(t, w.Body.String(), want)
		assert.Empty(t, w.Header().Get("Content-Encoding"), name)
		assert.Equal(t, strconv.Itoa(w.Body.Len()), w.Header().Get("Content-Length"), name)
		assert.Equal(t, `attachment; filename="`+name+`"`, w.Header().Get("Content-Disposition"))
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"), name)
	}

	require.NoError(t, os.WriteFile(filepath.Join(dir, "other.log"), []byte("no"), 0o644))
	for _, name := range []string{"evcc-2020-01-01.log", "other.log", "..%2Foutside.log", "%2e%2e", "a%2Fevcc-2020-01-01.log"} {
		// the router either cleans the path and redirects or the name does not match: never served
		assert.Contains(t, []int{http.StatusNotFound, http.StatusMovedPermanently}, do(http.MethodGet, "/files/"+name, "").Code, name)
	}
}

// TestEegRoute: a pair of the energy community needs counter and price, one of
// them alone is a 400 and changes nothing; both empty turns it off
func TestEegRoute(t *testing.T) {
	s := core.NewSite()
	r := customRouter(t, s)

	post := func(body string) int {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/eeg", strings.NewReader(body)))
		return w.Code
	}

	assert.Equal(t, http.StatusBadRequest, post(`{"exportEntity":"sensor.eeg_export","exportPrice":null}`))
	assert.Equal(t, http.StatusBadRequest, post(`{"importEntity":"","importPrice":0.14}`))
	assert.Equal(t, http.StatusBadRequest, post(`{"importEntity":"sensor.x","importPrice":-1}`))
	assert.Equal(t, http.StatusBadRequest, post(`nope`))
	assert.Equal(t, http.StatusBadRequest, post(`{"importEntity":"`+strings.Repeat("x", 8<<10)+`"}`))
	assert.Equal(t, site.Eeg{}, s.GetEeg())

	assert.Equal(t, http.StatusOK, post(`{"importEntity":"","importPrice":null,"exportEntity":"","exportPrice":null}`))
}

// tripSite counts the runs of the optimizer, its setters answer err
type tripSite struct {
	site.API
	err  error
	runs int
}

func (s *tripSite) Optimize()                                      { s.runs++ }
func (s *tripSite) SetTrips(string, []lm.Trip) (site.Trips, error) { return site.Trips{}, s.err }
func (s *tripSite) SkipTrip(string, int, bool) (site.Trips, error) { return site.Trips{}, s.err }
func (s *tripSite) SetTripSource(string, string, float64) (site.Trips, error) {
	return site.Trips{}, s.err
}
func (s *tripSite) SetLmPriority(string, int) error                          { return s.err }
func (s *tripSite) CancelBatteryGridChargeOnce() error                       { return s.err }
func (s *tripSite) SaveLmProfile(p profile.Profile) (profile.Profile, error) { return p, s.err }

// TestCustomHandlerAnswers: a refused request is a 400, also where evcc's handlers answer
// 409, and only a change of the trips that was taken runs the optimizer. A body at the
// limit of its route is read, one byte more is refused.
func TestCustomHandlerAnswers(t *testing.T) {
	s := new(tripSite)
	r := customRouter(t, s)

	do := func(method, path, body string) (int, string) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w.Code, w.Body.String()
	}

	for _, tc := range []struct {
		method, path, body string
		limit, runs        int
		want               string
	}{
		{"POST", "/vehicles/db:3/trips", "[]", 256 << 10, 1, ""},
		{"POST", "/vehicles/db:3/tripsource", "{}", 4 << 10, 1, ""},
		{"POST", "/vehicles/db:3/trips/1/skip", "", 0, 1, ""},
		{"DELETE", "/vehicles/db:3/trips/1/skip", "", 0, 1, ""},
		{"POST", "/lmprofile", "{}", 64 << 10, 0, ""},
		{"POST", "/lmpriority/db:3/7", "", 0, 0, "7\n"},
		{"DELETE", "/batterygridchargeonce", "", 0, 0, "true\n"},
	} {
		s.err, s.runs = nil, 0
		code, res := do(tc.method, tc.path, tc.body)
		assert.Equal(t, http.StatusOK, code, tc.path)
		assert.Equal(t, tc.runs, s.runs, tc.path)
		if tc.want != "" {
			assert.Equal(t, tc.want, res, tc.path)
		}

		if tc.limit > 0 {
			body := strings.Repeat(" ", tc.limit-len(tc.body)) + tc.body
			code, _ = do(tc.method, tc.path, body)
			assert.Equal(t, http.StatusOK, code, tc.path)
			code, res = do(tc.method, tc.path, " "+body)
			assert.Equal(t, http.StatusBadRequest, code, tc.path)
			assert.Contains(t, res, "request body too large", tc.path)
		}

		s.err, s.runs = core.ErrOptimizerAutomatic, 0
		code, res = do(tc.method, tc.path, tc.body)
		assert.Equal(t, http.StatusBadRequest, code, tc.path)
		assert.Contains(t, res, s.err.Error(), tc.path)
		assert.Zero(t, s.runs, tc.path)
	}
}
