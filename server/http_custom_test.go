package server

import (
	"bytes"
	"compress/gzip"
	"io"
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
	"github.com/evcc-io/evcc/core/lm/profile"
	"github.com/evcc-io/evcc/core/site"
	"github.com/evcc-io/evcc/util/auth"
	"github.com/evcc-io/evcc/util/logstash"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNamePatternMatchesUiDevices is the regression test for device names like
// db:3, which the first version of the circuit route rejected with a 404
func TestNamePatternMatchesUiDevices(t *testing.T) {
	var got string

	r := mux.NewRouter()
	r.Methods(http.MethodPost).Path("/peakshavingcircuit/{value:" + namePattern + "}").HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = mux.Vars(r)["value"]
	})

	for path, want := range map[string]string{
		"/peakshavingcircuit/hausanschluss": "hausanschluss",
		"/peakshavingcircuit/db:1":          "db:1",
		"/peakshavingcircuit/db%3A12":       "db:12", // as sent by encodeURIComponent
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

// customRouteSamples is a request for every custom route. A route added to
// customSiteRoutes needs a sample here, TestCustomRoutesMatch checks that.
var customRouteSamples = map[string]string{
	"batterysocgridcharge":                "/batterysocgridcharge/true",
	"batterysocgridchargestart":           "/batterysocgridchargestart/25",
	"batterysocgridchargestop":            "/batterysocgridchargestop/85",
	"batterygridchargemode":               "/batterygridchargemode/soc",
	"batterygridchargeonce":               "/batterygridchargeonce/80",
	"batterygridchargeonceuntil":          "/batterygridchargeonce/80/06:30",
	"batterygridchargeoncecancel":         "/batterygridchargeonce",
	"lmpriority":                          "/lmpriority/db%3A3/7",
	"lmshedguard":                         "/lmshedguard/10",
	"lmshedprotect":                       "/lmshedprotect/db:3/true",
	"batteryidentuse":                     "/batteryidentuse/true",
	"lmadvanced":                          "/lmadvanced/hysteresis/3",
	"lmexportforecast":                    "/lmexportforecast/sensor.evcc_einspeiseprognose",
	"lmexportforecastdelete":              "/lmexportforecast",
	"lmprofile":                           "/lmprofile",
	"lmprofiledelete":                     "/lmprofile/abc1",
	"lmprofileapply":                      "/lmprofile/abc1/apply",
	"eeg":                                 "/eeg",
	"chartcolors":                         "/chartcolors",
	"feedinsplit":                         "/feedinsplit?from=2026-09-01&to=2026-10-01&aggregate=day",
	"eegsummary":                          "/eegsummary?from=2026-09-01T00:00:00Z&to=2026-10-01T00:00:00Z",
	"gridcharge":                          "/gridcharge?from=2026-09-01&to=2026-10-01&aggregate=day",
	"logfile":                             "/logfile",
	"logfileset":                          "/logfile",
	"logfiledownload":                     "/logfile/files/evcc-2026-10-05.log",
	"snowcover":                           "/snowcover/true",
	"snowauto":                            "/snowauto/false",
	"gapfillauto":                         "/gapfillauto/true",
	"peakshaving":                         "/peakshaving/false",
	"peakshavinglimit":                    "/peakshavinglimit/7000",
	"peaktariff":                          "/peaktariff/price/40",
	"peakshavingreserve":                  "/peakshavingreserve/40",
	"peakshavingbatterytype":              "/peakshavingbatterytype/marstek",
	"peakshavingmanualentity":             "/peakshavingmanualentity/switch.marstek_manual",
	"peakshavingmanualentitydelete":       "/peakshavingmanualentity",
	"peakshavingmodeentity":               "/peakshavingmodeentity/select.marstek_mode",
	"peakshavingmodeentitydelete":         "/peakshavingmodeentity",
	"peakshavingmarstekcontrol":           "/peakshavingmarstekcontrol/request",
	"peakshavingrequestentity":            "/peakshavingrequestentity/select.omnibattery_evcc_request",
	"peakshavingrequestentitydelete":      "/peakshavingrequestentity",
	"peakshavingrequestpowerentity":       "/peakshavingrequestpowerentity/number.omnibattery_evcc_grid_charge_power",
	"peakshavingrequestpowerentitydelete": "/peakshavingrequestpowerentity",
	"peakshavingprotswitch":               "/peakshavingprotswitch/switch.marstek_venus_system_spitzenlastkappung",
	"peakshavingprotswitchdelete":         "/peakshavingprotswitch",
	"peakshavingprotlimit":                "/peakshavingprotlimit/number.marstek_venus_system_spitzenlastkappung_limit",
	"peakshavingprotlimitdelete":          "/peakshavingprotlimit",
	"peakshavingprotsoc":                  "/peakshavingprotsoc/number.marstek_venus_system_spitzenlastkappung_soc_schwelle",
	"peakshavingprotsocdelete":            "/peakshavingprotsoc",
	"peakshavingwindow":                   "/peakshavingwindow/ha",
	"peakshavingwindowswitch":             "/peakshavingwindowswitch/switch.omnibattery_peak_window_15min_enabled",
	"peakshavingwindowswitchdelete":       "/peakshavingwindowswitch",
	"peakshavingchargeentity":             "/peakshavingchargeentity/input_number.charge",
	"peakshavingchargeentitydelete":       "/peakshavingchargeentity",
	"peakshavingchargepower":              "/peakshavingchargepower/4000",
	"peakshavingcircuit":                  "/peakshavingcircuit/db:1",
	"peakshavingcircuitdelete":            "/peakshavingcircuit",
	"peakshavingevents":                   "/peakshaving/events",
	"peakreset":                           "/peakreset",
	"lmeventsclear":                       "/lmevents",
	"lmguardcount":                        "/lmguardcount",
	"lmguardrelease":                      "/lmguardrelease",
	"trips":                               "/vehicles/vehicle_1/trips",
	"tripsset":                            "/vehicles/vehicle_1/trips",
	"tripskip":                            "/vehicles/vehicle_1/trips/1/skip",
	"tripskipclear":                       "/vehicles/vehicle_1/trips/1/skip",
	"tripsource":                          "/vehicles/vehicle_1/tripsource",
}

// TestCustomRoutesMatch sends a request to every custom route through a real
// site: each one must be matched by its own route and answered by its handler. Errors of the site
// without devices are fine here; the values that need none are checked as set.
func TestCustomRoutesMatch(t *testing.T) {
	site := core.NewSite()
	routes := customSiteRoutes(site)

	r := mux.NewRouter()
	for _, rt := range routes {
		r.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)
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
	assert.Equal(t, 4000.0, site.GetPeakShavingChargePower())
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

	r := mux.NewRouter()
	for _, rt := range customSiteRoutes(site) {
		r.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)
	}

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

	assert.Equal(t, http.StatusBadRequest, do(http.MethodPost, "/peakshavingmanualentity/sensor.x"))
	assert.Equal(t, http.StatusBadRequest, do(http.MethodPost, "/peakshavingmodeentity/sensor.x"))
	assert.Empty(t, site.GetPeakShavingManualEntity())
	assert.Empty(t, site.GetPeakShavingModeEntity())

	assert.Equal(t, http.StatusOK, do(http.MethodPost, "/peakshavingmanualentity/switch.manual"))
	assert.Equal(t, "switch.manual", site.GetPeakShavingManualEntity())
	assert.Equal(t, http.StatusOK, do(http.MethodDelete, "/peakshavingmanualentity"))
	assert.Empty(t, site.GetPeakShavingManualEntity())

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

// TestLogFileRoutes: GET and POST answer the state, an invalid level or retention is a 400
func TestLogFileRoutes(t *testing.T) {
	r := mux.NewRouter()
	for _, rt := range customSiteRoutes(core.NewSite()) {
		r.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)
	}

	do := func(method, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/logfile", strings.NewReader(body)))
		return w
	}

	t.Cleanup(func() { _, _ = logstash.SetFile(logstash.DefaultFileConfig) })

	w := do(http.MethodGet, "")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"enabled":false`)

	// disabled: stored, nothing written
	w = do(http.MethodPost, `{"enabled":false,"level":"WARN","days":7,"dir":"/ignored"}`)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"level":"warn"`)
	assert.Contains(t, w.Body.String(), `"days":7`)
	assert.NotContains(t, w.Body.String(), "ignored")

	for _, body := range []string{
		`{"enabled":true,"level":"loud","days":7}`,
		`{"enabled":true,"level":"info","days":0}`,
		`{"enabled":true,"level":"info","days":91}`,
		`{"enabled":true,"level":"info"}`,
		`not json`,
	} {
		assert.Equal(t, http.StatusBadRequest, do(http.MethodPost, body).Code, body)
	}
}

// TestCustomRoutesAuth: the configuration routes need authentication, the
// operating routes do not, and without authentication set nothing of the first
// passes
func TestCustomRoutesAuth(t *testing.T) {
	const key = "evcc_token"
	site := core.NewSite()

	// every route is in exactly one list
	for name := range customSiteRoutes(site) {
		inConfig, inOperate := slices.Contains(customConfigRoutes, name), slices.Contains(customOperateRoutes, name)
		assert.True(t, inConfig != inOperate, "route %s must be in exactly one of customConfigRoutes and customOperateRoutes", name)
	}
	for _, name := range append(slices.Clone(customConfigRoutes), customOperateRoutes...) {
		assert.Contains(t, customSiteRoutes(site), name, "listed route does not exist")
	}

	code := func(a auth.Auth, name, bearer string) int {
		if a == nil {
			customAuth.Store(nil)
		} else {
			setCustomAuth(a)
		}

		routes := make(map[string]route)
		addCustomSiteRoutes(routes, site)

		rt := routes[name]
		r := mux.NewRouter()
		r.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)

		req := httptest.NewRequest(rt.Method, customRouteSamples[name], nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}

		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	t.Cleanup(func() { customAuth.Store(nil) })

	enabled := fakeAuth{mode: auth.Enabled, apiKey: key}

	for _, name := range customConfigRoutes {
		assert.Equal(t, http.StatusUnauthorized, code(enabled, name, ""), "%s without login", name)
		assert.Equal(t, http.StatusUnauthorized, code(enabled, name, "wrong"), "%s with wrong key", name)
		assert.NotEqual(t, http.StatusUnauthorized, code(enabled, name, key), "%s with api key", name)
		assert.NotEqual(t, http.StatusUnauthorized, code(fakeAuth{mode: auth.Disabled}, name, ""), "%s with authentication disabled", name)
		assert.Equal(t, http.StatusUnauthorized, code(fakeAuth{mode: auth.Locked}, name, key), "%s locked", name)
		assert.Equal(t, http.StatusUnauthorized, code(nil, name, key), "%s without authentication set", name)
	}

	for _, name := range customOperateRoutes {
		assert.NotEqual(t, http.StatusUnauthorized, code(enabled, name, ""), "%s without login", name)
		assert.NotEqual(t, http.StatusUnauthorized, code(nil, name, ""), "%s without authentication set", name)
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

	for name, rt := range customSiteRoutes(site) {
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

	rt := customSiteRoutes(site)["peakshavingevents"]
	r := mux.NewRouter()
	r.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/peakshaving/events", nil))

	assert.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, "[]", w.Body.String())

	// the switch of peak shaving keeps its own route
	assert.NotContains(t, rt.Pattern, "{value")
}

// TestLmEnabledRouteGone: the switch "load management on/off" is gone
func TestLmEnabledRouteGone(t *testing.T) {
	site := core.NewSite()

	r := mux.NewRouter()
	for _, rt := range customSiteRoutes(site) {
		r.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)
	}

	req := httptest.NewRequest("POST", "/lmenabled/false", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// TestLogFileDownloadNotCompressed pins the hook in RegisterSiteHandlers, in evcc's real route
// table: even for a client that accepts gzip, the log files come without Content-Encoding, with
// the Content-Length of the file and its bytes. Other api routes stay compressed.
func TestLogFileDownloadNotCompressed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	require.NoError(t, os.MkdirAll(dir, 0o755))

	var packed bytes.Buffer
	zw := gzip.NewWriter(&packed)
	_, _ = zw.Write([]byte(strings.Repeat("a log line\n", 500)))
	require.NoError(t, zw.Close())

	yesterday := "evcc-" + time.Now().AddDate(0, 0, -1).Format("2006-01-02") + ".log.gz"
	require.NoError(t, os.WriteFile(filepath.Join(dir, yesterday), packed.Bytes(), 0o644))

	t.Cleanup(func() { _, _ = logstash.SetFile(logstash.DefaultFileConfig); customAuth.Store(nil) })
	_, err := logstash.SetFile(logstash.FileConfig{Enabled: true, Level: "info", Days: 7, Dir: dir})
	require.NoError(t, err)

	site := core.NewSite()
	setCustomAuth(fakeAuth{mode: auth.Disabled})

	httpd := NewHTTPd("127.0.0.1:0", nil, Customization{})
	httpd.RegisterSiteHandlers(site)

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Accept-Encoding", "gzip, deflate")
		w := httptest.NewRecorder()
		httpd.Server.Handler.ServeHTTP(w, req)
		return w
	}

	today := "evcc-" + time.Now().Format("2006-01-02") + ".log"
	for _, name := range []string{yesterday, today} {
		w := get("/api/logfile/files/" + name)
		require.Equal(t, http.StatusOK, w.Code, name)
		assert.Empty(t, w.Header().Get("Content-Encoding"), name)
		assert.Equal(t, strconv.Itoa(w.Body.Len()), w.Header().Get("Content-Length"), name)

		onDisk, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		assert.Equal(t, onDisk, w.Body.Bytes(), name)
	}

	// counter check: another api route is still compressed
	w := get("/api/logfile")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "gzip", w.Header().Get("Content-Encoding"))
}

// TestLogFileDownload: today's file as text with the buffered lines, a day before as the .log.gz bytes
// unchanged and without Content-Encoding, every other name is a 404
func TestLogFileDownload(t *testing.T) {
	r := mux.NewRouter()
	for _, rt := range customSiteRoutes(core.NewSite()) {
		r.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)
	}

	dir := filepath.Join(t.TempDir(), "logs")
	require.NoError(t, os.MkdirAll(dir, 0o755))

	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	gzName := "evcc-" + yesterday + ".log.gz"
	gz := []byte("\x1f\x8b\x08 not unpacked \x00\xff")
	require.NoError(t, os.WriteFile(filepath.Join(dir, gzName), gz, 0o644))

	t.Cleanup(func() { _, _ = logstash.SetFile(logstash.DefaultFileConfig) })

	_, err := logstash.SetFile(logstash.FileConfig{Enabled: true, Level: "info", Days: 7, Dir: dir})
	require.NoError(t, err)

	// below the 2 s flush: only the download brings it to disk
	line := "[site  ] INFO " + time.Now().Format("2006/01/02 15:04:05") + " buffered line for the download\n"
	_, _ = logstash.Output.Write([]byte(line))

	get := func(name string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/logfile/files/"+name, nil))
		return w
	}

	today := "evcc-" + time.Now().Format("2006-01-02") + ".log"
	w := get(today)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "text/plain; charset=utf-8", w.Header().Get("Content-Type"))
	assert.Equal(t, `attachment; filename="`+today+`"`, w.Header().Get("Content-Disposition"))
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.Equal(t, strconv.Itoa(w.Body.Len()), w.Header().Get("Content-Length"))
	assert.Contains(t, w.Body.String(), "buffered line for the download")

	w = get(gzName)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/gzip", w.Header().Get("Content-Type"))
	assert.Equal(t, `attachment; filename="`+gzName+`"`, w.Header().Get("Content-Disposition"))
	assert.Empty(t, w.Header().Get("Content-Encoding"))
	assert.Equal(t, strconv.Itoa(len(gz)), w.Header().Get("Content-Length"))
	assert.Equal(t, gz, w.Body.Bytes())

	for _, name := range []string{"evcc-2020-01-01.log", "other.log", "..%2Foutside.log", "%2e%2e", "a%2Fevcc-2020-01-01.log"} {
		// the router either cleans the path and redirects or the name does not match: never served
		assert.Contains(t, []int{http.StatusNotFound, http.StatusMovedPermanently}, get(name).Code, name)
	}
}

// TestEegRoute: a pair of the energy community needs counter and price, one of
// them alone is a 400 and changes nothing; both empty turns it off
func TestEegRoute(t *testing.T) {
	s := core.NewSite()

	r := mux.NewRouter()
	for _, rt := range customSiteRoutes(s) {
		r.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)
	}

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
