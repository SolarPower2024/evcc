package server

// Custom extension: the site routes added by this fork. They live here rather
// than in the route table in http.go, so that upstream changes to that table
// merge without conflicts.

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/evcc-io/evcc/core/lm"
	"github.com/evcc-io/evcc/core/lm/profile"
	"github.com/evcc-io/evcc/core/logfile"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/core/site"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/auth"
	"github.com/gorilla/mux"
)

// namePattern is evcc's own name rule, see nameRE in cmd/setup.go. It includes
// the colon of device names like db:3.
const namePattern = "[a-zA-Z0-9_.:-]+"

// customAuth is the authentication of the http server, set by
// RegisterSystemHandler after the site routes are registered
var customAuth atomic.Pointer[auth.Auth]

// setCustomAuth hands the authentication to the routes of customConfigRoutes
func setCustomAuth(a auth.Auth) {
	customAuth.Store(&a)
}

// customConfigAuth lets a request through to next if evcc's authentication does,
// see EnsureAuthHandler. Without authentication set, nothing passes.
func customConfigAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a := customAuth.Load()
		if a == nil || *a == nil {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		EnsureAuthHandler(*a)(next).ServeHTTP(w, r)
	}
}

// addCustomSiteRoutes adds the fork's site routes to upstream's route table, the
// routes of customConfigRoutes behind the authentication
func addCustomSiteRoutes(routes map[string]route, site site.API) {
	config := customConfigRoutes(site)
	for name, r := range config {
		r.HandlerFunc = customConfigAuth(r.HandlerFunc)
		config[name] = r
	}

	addCustomRoutes(routes, config)
	addCustomRoutes(routes, customOperateRoutes(site))
}

// addCustomRoutes adds routes of the fork to upstream's route table. A route
// upstream already has, by name or by method and path, stays upstream's: after
// an evcc update that added the same route, ours must not replace it unnoticed.
func addCustomRoutes(routes, add map[string]route) {
	for _, name := range mergeRoutes(routes, add) {
		util.NewLogger("httpd").ERROR.Printf("custom route %s collides with an evcc route, left out", name)
	}
}

// mergeRoutes adds the routes of add to dst that collide with none of dst and
// returns the names of those left out
func mergeRoutes(dst, add map[string]route) []string {
	used := make(map[string]bool, len(dst))
	for _, r := range dst {
		used[r.Method+" "+patternShape(r.Pattern)] = true
	}

	var res []string
	for name, r := range add {
		if _, ok := dst[name]; ok || used[r.Method+" "+patternShape(r.Pattern)] {
			res = append(res, name)
			continue
		}
		dst[name] = r
	}

	slices.Sort(res)
	return res
}

// patternShape returns a route pattern without the regular expressions of its
// variables, {name:[0-9]+} becomes {name}: the same route with another
// expression is the same route. The braces inside an expression, as in
// {until:[0-9]{2}:[0-9]{2}}, are counted.
func patternShape(pattern string) string {
	var sb strings.Builder

	depth := 0
	skip := false
	for _, c := range pattern {
		switch {
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				skip = false
			}
		case c == ':' && depth == 1:
			skip = true
		}

		if !skip || (c == '}' && depth == 0) {
			sb.WriteRune(c)
		}
	}

	return sb.String()
}

// customConfigRoutes are the routes that change power limits, entities,
// tariffs, profiles, files or priorities, or read them back: they
// need a login or the api key, like evcc's own configuration. Without
// authentication (--disable-auth) they are open. A new route belongs here if in doubt.
func customConfigRoutes(site site.API) map[string]route {
	return map[string]route{
		// what grid charging goes by, see core/site_lm_grid_mode.go
		"batterygridchargemode": {"POST", "/batterygridchargemode/{value:both|soc|price}", stringHandler(site.SetBatteryGridChargeMode, site.GetBatteryGridChargeMode)},

		// load management shed priorities, see core/site_lm.go
		"lmpriority": {"POST", "/lmpriority/{name:" + namePattern + "}/{value:[0-9]+}", namedHandler(strconv.Atoi, site.SetLmPriority)},

		// load management shed guard, see core/site_lm_guard.go
		"lmshedguard":   {"POST", "/lmshedguard/{value:[0-9]+}", intHandler(site.SetLmShedGuard, site.GetLmShedGuard)},
		"lmshedprotect": {"POST", "/lmshedprotect/{name:" + namePattern + "}/{value:[01truefalse]+}", namedHandler(strconv.ParseBool, site.SetLmShedProtected)},

		// battery identification, see core/site_battery_ident.go
		"batteryidentuse": {"POST", "/batteryidentuse/{value:[01truefalse]+}", boolHandler(site.SetBatteryIdentUse, site.GetBatteryIdentUse)},

		// advanced load management settings, see core/site_lm_advanced.go
		"lmadvanced":             {"POST", "/lmadvanced/{name:[a-zA-Z]+}/{value:[0-9.]+}", namedHandler(parseFloat, site.SetLmAdvanced)},
		"lmexportforecast":       {"POST", "/lmexportforecast/{value:[a-zA-Z0-9_.]+}", stringHandler(site.SetLmExportForecast, site.GetLmExportForecast)},
		"lmexportforecastdelete": {"DELETE", "/lmexportforecast", stringHandler(site.SetLmExportForecast, site.GetLmExportForecast)},

		// battery profiles, see core/site_lm_profiles.go
		"lmprofile":       {"POST", "/lmprofile", lmProfileSaveHandler(site)},
		"lmprofiledelete": {"DELETE", "/lmprofile/{id:[a-z0-9]+}", lmProfileHandler(site.DeleteLmProfile)},

		// energy community (EEG): counters and prices, see core/site_eeg.go
		"eeg": {"POST", "/eeg", eegHandler(site)},

		// colors of the fixed chart colors, see ui/colors_chart.go
		"chartcolors": {"PUT", "/chartcolors", chartColorHandler(site)},

		// debug, see core/site_peak_reset.go
		"peakreset": {"POST", "/peakreset", actionHandler(site.ResetMonthPeak)},

		// log in daily files, see core/logfile
		"logfile":         {"GET", "/logfile", getHandler(logfile.Status)},
		"logfileset":      {"POST", "/logfile", bodyHandler(4<<10, setLogFile)},
		"logfiledownload": {"GET", "/logfile/files/{name}", logFileDownloadHandler},

		// statistics gap after a restart, see core/site_gapfill.go
		"gapfillauto": {"POST", "/gapfillauto/{value:[01truefalse]+}", boolHandler(site.SetGapFillAuto, site.GetGapFillAuto)},

		// peak shaving, see core/site_peakshaving.go
		"peakshavinglimit":              {"POST", "/peakshavinglimit/{value:[0-9.]+}", floatHandler(site.SetPeakShavingLimit, site.GetPeakShavingLimit)},
		"peakshavingbatterytype":        {"POST", "/peakshavingbatterytype/{value:byd|marstek}", stringHandler(site.SetPeakShavingBatteryType, site.GetPeakShavingBatteryType)},
		"peakshavingprotswitch":         {"POST", "/peakshavingprotswitch/{value:[a-zA-Z0-9_.]+}", stringHandler(site.SetPeakShavingProtSwitch, site.GetPeakShavingProtSwitch)},
		"peakshavingprotswitchdelete":   {"DELETE", "/peakshavingprotswitch", stringHandler(site.SetPeakShavingProtSwitch, site.GetPeakShavingProtSwitch)},
		"peakshavingprotlimit":          {"POST", "/peakshavingprotlimit/{value:[a-zA-Z0-9_.]+}", stringHandler(site.SetPeakShavingProtLimit, site.GetPeakShavingProtLimit)},
		"peakshavingprotlimitdelete":    {"DELETE", "/peakshavingprotlimit", stringHandler(site.SetPeakShavingProtLimit, site.GetPeakShavingProtLimit)},
		"peakshavingprotsoc":            {"POST", "/peakshavingprotsoc/{value:[a-zA-Z0-9_.]+}", stringHandler(site.SetPeakShavingProtSoc, site.GetPeakShavingProtSoc)},
		"peakshavingprotsocdelete":      {"DELETE", "/peakshavingprotsoc", stringHandler(site.SetPeakShavingProtSoc, site.GetPeakShavingProtSoc)},
		"peakshavingwindow":             {"POST", "/peakshavingwindow/{value:evcc|ha}", stringHandler(site.SetPeakShavingWindowSource, site.GetPeakShavingWindowSource)},
		"peakshavingwindowswitch":       {"POST", "/peakshavingwindowswitch/{value:[a-zA-Z0-9_.]+}", stringHandler(site.SetPeakShavingWindowSwitch, site.GetPeakShavingWindowSwitch)},
		"peakshavingwindowswitchdelete": {"DELETE", "/peakshavingwindowswitch", stringHandler(site.SetPeakShavingWindowSwitch, site.GetPeakShavingWindowSwitch)},
		"peakshavingchargeentity":       {"POST", "/peakshavingchargeentity/{value:[a-zA-Z0-9_.]+}", stringHandler(site.SetPeakShavingChargeEntity, site.GetPeakShavingChargeEntity)},
		"peakshavingchargeentitydelete": {"DELETE", "/peakshavingchargeentity", stringHandler(site.SetPeakShavingChargeEntity, site.GetPeakShavingChargeEntity)},
	}
}

// customOperateRoutes are switches, actions and soc thresholds of the main and
// the battery page. They stay open, like evcc's battery settings.
func customOperateRoutes(site site.API) map[string]route {
	return map[string]route{
		// soc-based grid charging, see core/site_lm.go
		"batterysocgridcharge":      {"POST", "/batterysocgridcharge/{value:[01truefalse]+}", boolHandler(site.SetBatterySocGridCharge, site.GetBatterySocGridCharge)},
		"batterysocgridchargestart": {"POST", "/batterysocgridchargestart/{value:[0-9.]+}", floatHandler(site.SetBatterySocGridChargeStart, site.GetBatterySocGridChargeStart)},
		"batterysocgridchargestop":  {"POST", "/batterysocgridchargestop/{value:[0-9.]+}", floatHandler(site.SetBatterySocGridChargeStop, site.GetBatterySocGridChargeStop)},

		// one-time grid charging, see core/site_lm_once.go
		"batterygridchargeonce":       {"POST", "/batterygridchargeonce/{soc:[0-9]+}", gridChargeOnceHandler(site)},
		"batterygridchargeonceuntil":  {"POST", "/batterygridchargeonce/{soc:[0-9]+}/{until:[0-9]{2}:[0-9]{2}}", gridChargeOnceHandler(site)},
		"batterygridchargeoncecancel": {"DELETE", "/batterygridchargeonce", actionHandler(site.CancelBatteryGridChargeOnce)},

		// battery profiles, see core/site_lm_profiles.go
		"lmprofileapply": {"POST", "/lmprofile/{id:[a-z0-9]+}/apply", lmProfileHandler(site.ApplyLmProfile)},

		// energy community (EEG): counters and prices, see core/site_eeg.go
		"feedinsplit": {"GET", "/feedinsplit", feedInSplitHandler},
		"gridcharge":  {"GET", "/gridcharge", gridChargeHandler},
		"eegsummary":  {"GET", "/eegsummary", eegSummaryHandler},

		// absences and trips of a vehicle, like its plans open, see core/site_trips.go
		"trips":         {"GET", "/vehicles/{name:" + namePattern + "}/trips", tripsHandler(site)},
		"tripsset":      {"POST", "/vehicles/{name:" + namePattern + "}/trips", tripsSetHandler(site)},
		"tripskip":      {"POST", "/vehicles/{name:" + namePattern + "}/trips/{id:[0-9]+}/skip", tripSkipHandler(site, true)},
		"tripskipclear": {"DELETE", "/vehicles/{name:" + namePattern + "}/trips/{id:[0-9]+}/skip", tripSkipHandler(site, false)},
		"tripsource":    {"POST", "/vehicles/{name:" + namePattern + "}/tripsource", tripSourceHandler(site)},

		// the events of the peak status in the battery page, see core/site_lm_events.go
		"peakshavingevents": {"GET", "/peakshaving/events", getHandler(site.PeakEvents)},

		// snow on pv, see core/site_snow.go and core/site_snow_auto.go
		"snowcover": {"POST", "/snowcover/{value:[01truefalse]+}", boolHandler(site.SetSnowCover, site.GetSnowCover)},
		"snowauto":  {"POST", "/snowauto/{value:[01truefalse]+}", boolHandler(site.SetSnowAuto, site.GetSnowAuto)},

		// peak shaving, see core/site_peakshaving.go
		"peakshaving":        {"POST", "/peakshaving/{value:[01truefalse]+}", boolHandler(site.SetPeakShaving, site.GetPeakShaving)},
		"peakshavingreserve": {"POST", "/peakshavingreserve/{value:[0-9.]+}", floatHandler(site.SetPeakShavingReserve, site.GetPeakShavingReserve)},
	}
}

// answer writes the result of a request, an error is always a 400, never the 409 of
// evcc's handlers
func answer(w http.ResponseWriter, res any, err error) {
	if err != nil {
		jsonError(w, http.StatusBadRequest, err)
		return
	}

	jsonWrite(w, res)
}

// namedHandler sets the value of the {name} in the path and answers the value
func namedHandler[T any](conv func(string) (T, error), set func(string, T) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		vars := mux.Vars(r)

		val, err := conv(vars["value"])
		if err == nil {
			err = set(vars["name"], val)
		}

		answer(w, val, err)
	}
}

// bodyHandler reads a json body of at most limit bytes and answers the result of set
func bodyHandler[T any](limit int64, set func(*http.Request, T) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var val T
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(&val); err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		res, err := set(r, val)
		answer(w, res, err)
	}
}

// tripsHandler returns the absences and trips of a vehicle
func tripsHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := site.GetTrips(mux.Vars(r)["name"])
		answer(w, res, err)
	}
}

// tripsSetHandler replaces the entries of a vehicle sent as json
func tripsSetHandler(s site.API) http.HandlerFunc {
	return bodyHandler(256<<10, func(r *http.Request, trips []lm.Trip) (any, error) {
		return tripsChanged(s)(s.SetTrips(mux.Vars(r)["name"], trips))
	})
}

// tripSkipHandler skips the next departure of an entry or takes the skip back
func tripSkipHandler(s site.API, skip bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		vars := mux.Vars(r)

		id, err := strconv.Atoi(vars["id"])
		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		res, err := tripsChanged(s)(s.SkipTrip(vars["name"], id, skip))
		answer(w, res, err)
	}
}

// tripSourceHandler sets where km become percent for a vehicle, sent as json
func tripSourceHandler(s site.API) http.HandlerFunc {
	return bodyHandler(4<<10, func(r *http.Request, body struct {
		Source      string  `json:"source"`
		Consumption float64 `json:"consumption"`
	}) (any, error) {
		return tripsChanged(s)(s.SetTripSource(mux.Vars(r)["name"], body.Source, body.Consumption))
	})
}

// tripsChanged runs the optimizer after a successful change of the trips
func tripsChanged(s site.API) func(site.Trips, error) (any, error) {
	return func(res site.Trips, err error) (any, error) {
		if err == nil {
			s.Optimize()
		}
		return res, err
	}
}

// setLogFile saves the log file setting and answers with the new state
func setLogFile(_ *http.Request, cfg logfile.Config) (any, error) {
	err := logfile.Set(cfg)
	return logfile.Status(), err
}

// lmProfileSaveHandler creates or updates a battery profile sent as json
func lmProfileSaveHandler(site site.API) http.HandlerFunc {
	return bodyHandler(64<<10, func(_ *http.Request, p profile.Profile) (any, error) {
		return site.SaveLmProfile(p)
	})
}

// lmProfileHandler runs an action on a battery profile
func lmProfileHandler(action func(string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := mux.Vars(r)["id"]
		answer(w, id, action(id))
	}
}

// gridChargeOnceHandler starts one-time grid charging up to a soc, right away
// or at the cheapest slots before the next occurrence of a time of day (HH:MM)
func gridChargeOnceHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		vars := mux.Vars(r)

		soc, err := strconv.ParseFloat(vars["soc"], 64)
		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		var until time.Time
		if s := vars["until"]; s != "" {
			t, err := time.ParseInLocation("15:04", s, time.Local)
			if err != nil {
				jsonError(w, http.StatusBadRequest, err)
				return
			}
			now := time.Now()
			until = time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, time.Local)
			if !until.After(now) {
				until = until.AddDate(0, 0, 1)
			}
		}

		answer(w, soc, site.SetBatteryGridChargeOnce(soc, until))
	}
}

// bucketRange returns the period and the buckets of a request like evcc's energy
// history, without an end up to tomorrow and in 15m buckets by default
func bucketRange(w http.ResponseWriter, r *http.Request) (from, to time.Time, aggregate string, ok bool) {
	from, to, ok = historyRange(w, r)
	if to.IsZero() {
		to = time.Now().AddDate(0, 0, 1)
	}

	return from, to, cmp.Or(r.URL.Query().Get("aggregate"), "15m"), ok
}

// feedInSplitHandler returns the export split by feed-in tariff in the
// buckets of the energy history
func feedInSplitHandler(w http.ResponseWriter, r *http.Request) {
	from, to, aggregate, ok := bucketRange(w, r)
	if !ok {
		return
	}

	res, err := metrics.QueryFeedInSplit(from, to, aggregate)
	answer(w, res, err)
}

// actionHandler runs an action without a value and answers true
func actionHandler(action func() error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		answer(w, true, action())
	}
}

// logFileDownloadHandler delivers a log file of the folder as it lies, the days before packed
func logFileDownloadHandler(w http.ResponseWriter, r *http.Request) {
	name := mux.Vars(r)["name"]

	f, err := logfile.Open(name)
	if err != nil {
		jsonError(w, http.StatusNotFound, err)
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	w.Header().Set("Cache-Control", "no-store")

	// Content-Length is the size at opening, a file still written ends there
	http.ServeContent(w, r, name, time.Time{}, f)
}

// noCompressLogFiles keeps the log file downloads out of the api compression: the
// .log.gz must reach the disk as it lies, and not every browser unpacks a
// transport layer around a .gz file (Firefox does not, the file would be packed twice).
// It takes the Accept-Encoding of the request and has to run before handlers.CompressHandler.
func noCompressLogFiles(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/logfile/files/") {
			r.Header.Del("Accept-Encoding")
		}
		next.ServeHTTP(w, r)
	})
}

// eegHandler sets the counters and prices of the energy community, both pairs in
// one body. A pair needs counter and price or none of them (400).
func eegHandler(s site.API) http.HandlerFunc {
	return bodyHandler(4<<10, func(_ *http.Request, cfg site.Eeg) (any, error) {
		err := s.SetEeg(cfg)
		return s.GetEeg(), err
	})
}

// eegSummaryHandler returns the part of the energy community in a period, for the
// summary of the energy page
func eegSummaryHandler(w http.ResponseWriter, r *http.Request) {
	from, to, ok := historyRange(w, r)
	if !ok {
		return
	}

	res, err := metrics.QueryEegSummary(from, to)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err)
		return
	}

	cacheUntilNextSlot(w)
	jsonWrite(w, res)
}

// gridChargeHandler returns the grid energy that charged the home battery in the
// buckets of the energy history
func gridChargeHandler(w http.ResponseWriter, r *http.Request) {
	from, to, aggregate, ok := bucketRange(w, r)
	if !ok {
		return
	}

	res, err := metrics.QueryGridCharge(from, to, aggregate)
	if errors.Is(err, metrics.ErrInvalidAggregate) {
		jsonError(w, http.StatusBadRequest, err)
		return
	}
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err)
		return
	}

	cacheUntilNextSlot(w)
	jsonWrite(w, res)
}
