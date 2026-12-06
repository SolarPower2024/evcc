package server

// Custom extension: the site routes added by this fork. They live here rather
// than in the route table in http.go, so that upstream changes to that table
// merge without conflicts.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/evcc-io/evcc/core/lm"
	"github.com/evcc-io/evcc/core/lm/profile"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/core/site"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/auth"
	"github.com/evcc-io/evcc/util/logstash"
	"github.com/gorilla/mux"
)

// namePattern is evcc's own name rule, see nameRE in cmd/setup.go. It includes
// the colon of device names like db:3.
const namePattern = "[a-zA-Z0-9_.:-]+"

// customConfigRoutes are the routes that change power limits, entities,
// circuits, tariffs, profiles, files or priorities, or read them back: they
// need a login or the api key, like evcc's own configuration. Without
// authentication (--disable-auth) they are open.
var customConfigRoutes = []string{
	"lmpriority", "lmshedguard", "lmshedprotect",
	"batteryidentuse", "lmadvanced", "lmexportforecast", "lmexportforecastdelete",
	"lmhomeprofile", "lmhomeprofiledelete", "lmhomeprofilecsv",
	"lmprofile", "lmprofiledelete",
	"eeg", "chartcolors", "logfile", "logfileset", "logfiledownload",
	"peakshavinglimit", "peaktariff",
	"peakshavingbatterytype",
	"peakshavingmanualentity", "peakshavingmanualentitydelete",
	"peakshavingmodeentity", "peakshavingmodeentitydelete",
	"peakshavingprotswitch", "peakshavingprotswitchdelete",
	"peakshavingprotlimit", "peakshavingprotlimitdelete",
	"peakshavingprotsoc", "peakshavingprotsocdelete",
	"peakshavingchargeentity", "peakshavingchargeentitydelete",
	"peakshavingchargepower",
	"peakshavingcircuit", "peakshavingcircuitdelete",
	"batterygridchargemode",
	"peakreset", "lmeventsclear", "lmguardcount", "lmguardrelease",
	"devtransfer", "gapfillauto",
}

// customOperateRoutes are switches, actions and soc thresholds of the main and
// the battery page. They stay open, like evcc's battery settings.
var customOperateRoutes = []string{
	"batterysocgridcharge", "batterysocgridchargestart", "batterysocgridchargestop",
	"batterygridchargeonce", "batterygridchargeonceuntil", "batterygridchargeoncecancel",
	"lmprofileapply", "snowcover", "snowauto",
	"peakshaving", "peakshavingreserve", "peakshavingevents", "feedinsplit", "eegsummary", "gridcharge",
	"trips", "tripsset", "tripskip", "tripskipclear", "tripsource",
}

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

// addCustomSiteRoutes adds the fork's site routes to upstream's route table. A
// route upstream already has, by name or by method and path, stays upstream's:
// after an evcc update that added the same route, ours must not replace it
// unnoticed. The routes of customConfigRoutes require authentication.
func addCustomSiteRoutes(routes map[string]route, site site.API) {
	add := customSiteRoutes(site)
	left := mergeRoutes(routes, add)

	for _, name := range left {
		util.NewLogger("httpd").ERROR.Printf("custom route %s collides with an evcc route, left out", name)
	}

	for _, name := range customConfigRoutes {
		if _, ok := add[name]; ok && !slices.Contains(left, name) {
			r := routes[name]
			r.HandlerFunc = customConfigAuth(r.HandlerFunc)
			routes[name] = r
		}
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

func customSiteRoutes(site site.API) map[string]route {
	return map[string]route{
		// soc-based grid charging, see core/site_lm.go
		"batterysocgridcharge":      {"POST", "/batterysocgridcharge/{value:[01truefalse]+}", boolHandler(site.SetBatterySocGridCharge, site.GetBatterySocGridCharge)},
		"batterysocgridchargestart": {"POST", "/batterysocgridchargestart/{value:[0-9.]+}", floatHandler(site.SetBatterySocGridChargeStart, site.GetBatterySocGridChargeStart)},
		"batterysocgridchargestop":  {"POST", "/batterysocgridchargestop/{value:[0-9.]+}", floatHandler(site.SetBatterySocGridChargeStop, site.GetBatterySocGridChargeStop)},

		// what grid charging goes by, see core/site_lm_grid_mode.go
		"batterygridchargemode": {"POST", "/batterygridchargemode/{value:both|soc|price}", stringHandler(site.SetBatteryGridChargeMode, site.GetBatteryGridChargeMode)},

		// one-time grid charging, see core/site_lm_once.go
		"batterygridchargeonce":       {"POST", "/batterygridchargeonce/{soc:[0-9]+}", gridChargeOnceHandler(site)},
		"batterygridchargeonceuntil":  {"POST", "/batterygridchargeonce/{soc:[0-9]+}/{until:[0-9]{2}:[0-9]{2}}", gridChargeOnceHandler(site)},
		"batterygridchargeoncecancel": {"DELETE", "/batterygridchargeonce", gridChargeOnceCancelHandler(site)},

		// load management shed priorities, see core/site_lm.go
		"lmpriority": {"POST", "/lmpriority/{name:" + namePattern + "}/{value:[0-9]+}", lmPriorityHandler(site)},

		// load management shed guard, see core/site_lm_guard.go
		"lmshedguard":   {"POST", "/lmshedguard/{value:[0-9]+}", intHandler(site.SetLmShedGuard, site.GetLmShedGuard)},
		"lmshedprotect": {"POST", "/lmshedprotect/{name:" + namePattern + "}/{value:[01truefalse]+}", lmShedProtectHandler(site)},

		// battery identification, see core/site_battery_ident.go
		"batteryidentuse": {"POST", "/batteryidentuse/{value:[01truefalse]+}", boolHandler(site.SetBatteryIdentUse, site.GetBatteryIdentUse)},

		// advanced load management settings, see core/site_lm_advanced.go
		"lmadvanced":             {"POST", "/lmadvanced/{name:[a-zA-Z]+}/{value:[0-9.]+}", lmAdvancedHandler(site)},
		"lmexportforecast":       {"POST", "/lmexportforecast/{value:[a-zA-Z0-9_.]+}", stringHandler(site.SetLmExportForecast, site.GetLmExportForecast)},
		"lmexportforecastdelete": {"DELETE", "/lmexportforecast", stringHandler(site.SetLmExportForecast, site.GetLmExportForecast)},

		// uploaded load profile for the home forecast, see core/site_load_manual.go
		"lmhomeprofile":       {"POST", "/lmhomeprofile", lmHomeProfileUploadHandler(site)},
		"lmhomeprofiledelete": {"DELETE", "/lmhomeprofile", lmHomeProfileDeleteHandler(site)},
		"lmhomeprofilecsv":    {"GET", "/lmhomeprofile", lmHomeProfileCsvHandler(site)},

		// battery profiles, see core/site_lm_profiles.go
		"lmprofile":       {"POST", "/lmprofile", lmProfileSaveHandler(site)},
		"lmprofiledelete": {"DELETE", "/lmprofile/{id:[a-z0-9]+}", lmProfileHandler(site.DeleteLmProfile)},
		"lmprofileapply":  {"POST", "/lmprofile/{id:[a-z0-9]+}/apply", lmProfileHandler(site.ApplyLmProfile)},

		// energy community (EEG): counters and prices, see core/site_eeg.go
		"eeg":         {"POST", "/eeg", eegHandler(site)},
		"feedinsplit": {"GET", "/feedinsplit", feedInSplitHandler},
		"gridcharge":  {"GET", "/gridcharge", gridChargeHandler},
		"eegsummary":  {"GET", "/eegsummary", eegSummaryHandler},

		// absences and trips of a vehicle, like its plans open, see core/site_trips.go
		"trips":         {"GET", "/vehicles/{name:" + namePattern + "}/trips", tripsHandler(site)},
		"tripsset":      {"POST", "/vehicles/{name:" + namePattern + "}/trips", tripsSetHandler(site)},
		"tripskip":      {"POST", "/vehicles/{name:" + namePattern + "}/trips/{id:[0-9]+}/skip", tripSkipHandler(site, true)},
		"tripskipclear": {"DELETE", "/vehicles/{name:" + namePattern + "}/trips/{id:[0-9]+}/skip", tripSkipHandler(site, false)},
		"tripsource":    {"POST", "/vehicles/{name:" + namePattern + "}/tripsource", tripSourceHandler(site)},

		// colors of the fixed chart colors, see ui/colors_chart.go
		"chartcolors": {"PUT", "/chartcolors", chartColorHandler(site)},

		// the events of the peak status in the battery page, see core/site_lm_events.go
		"peakshavingevents": {"GET", "/peakshaving/events", peakEventsHandler(site)},

		// debug, see core/site_peak_reset.go
		"peakreset":      {"POST", "/peakreset", actionHandler(site.ResetMonthPeak)},
		"lmeventsclear":  {"DELETE", "/lmevents", actionHandler(site.ClearLmEvents)},
		"lmguardcount":   {"GET", "/lmguardcount", func(w http.ResponseWriter, r *http.Request) { jsonWrite(w, site.LmGuardedCount()) }},
		"lmguardrelease": {"POST", "/lmguardrelease", func(w http.ResponseWriter, r *http.Request) { jsonWrite(w, site.ReleaseLmGuards()) }},

		// the test version's exchange with evcc custom: its state and the last give back, the
		// actions are below api/db, see http_custom_devtransfer.go
		"devtransfer": {"GET", "/devtransfer", devTransferStatusHandler},

		// log in daily files, see core/site_logfile.go
		"logfile":         {"GET", "/logfile", logFileHandler(site)},
		"logfileset":      {"POST", "/logfile", logFileSetHandler(site)},
		"logfiledownload": {"GET", "/logfile/files/{name}", logFileDownloadHandler},

		// snow on pv, see core/site_snow.go and core/site_snow_auto.go
		"snowcover": {"POST", "/snowcover/{value:[01truefalse]+}", boolHandler(site.SetSnowCover, site.GetSnowCover)},
		"snowauto":  {"POST", "/snowauto/{value:[01truefalse]+}", boolHandler(site.SetSnowAuto, site.GetSnowAuto)},

		// statistics gap after a restart, see core/site_gapfill.go
		"gapfillauto": {"POST", "/gapfillauto/{value:[01truefalse]+}", boolHandler(site.SetGapFillAuto, site.GetGapFillAuto)},

		// peak shaving, see core/site_peakshaving.go
		"peakshaving":                   {"POST", "/peakshaving/{value:[01truefalse]+}", boolHandler(site.SetPeakShaving, site.GetPeakShaving)},
		"peakshavinglimit":              {"POST", "/peakshavinglimit/{value:[0-9.]+}", floatHandler(site.SetPeakShavingLimit, site.GetPeakShavingLimit)},
		"peaktariff":                    {"POST", "/peaktariff/{name:[a-zA-Z]+}/{value:[0-9.]+}", peakTariffHandler(site)},
		"peakshavingreserve":            {"POST", "/peakshavingreserve/{value:[0-9.]+}", floatHandler(site.SetPeakShavingReserve, site.GetPeakShavingReserve)},
		"peakshavingbatterytype":        {"POST", "/peakshavingbatterytype/{value:byd|marstek}", stringHandler(site.SetPeakShavingBatteryType, site.GetPeakShavingBatteryType)},
		"peakshavingmanualentity":       {"POST", "/peakshavingmanualentity/{value:[a-zA-Z0-9_.]+}", stringHandler(site.SetPeakShavingManualEntity, site.GetPeakShavingManualEntity)},
		"peakshavingmanualentitydelete": {"DELETE", "/peakshavingmanualentity", stringHandler(site.SetPeakShavingManualEntity, site.GetPeakShavingManualEntity)},
		"peakshavingmodeentity":         {"POST", "/peakshavingmodeentity/{value:[a-zA-Z0-9_.]+}", stringHandler(site.SetPeakShavingModeEntity, site.GetPeakShavingModeEntity)},
		"peakshavingmodeentitydelete":   {"DELETE", "/peakshavingmodeentity", stringHandler(site.SetPeakShavingModeEntity, site.GetPeakShavingModeEntity)},
		"peakshavingprotswitch":         {"POST", "/peakshavingprotswitch/{value:[a-zA-Z0-9_.]+}", stringHandler(site.SetPeakShavingProtSwitch, site.GetPeakShavingProtSwitch)},
		"peakshavingprotswitchdelete":   {"DELETE", "/peakshavingprotswitch", stringHandler(site.SetPeakShavingProtSwitch, site.GetPeakShavingProtSwitch)},
		"peakshavingprotlimit":          {"POST", "/peakshavingprotlimit/{value:[a-zA-Z0-9_.]+}", stringHandler(site.SetPeakShavingProtLimit, site.GetPeakShavingProtLimit)},
		"peakshavingprotlimitdelete":    {"DELETE", "/peakshavingprotlimit", stringHandler(site.SetPeakShavingProtLimit, site.GetPeakShavingProtLimit)},
		"peakshavingprotsoc":            {"POST", "/peakshavingprotsoc/{value:[a-zA-Z0-9_.]+}", stringHandler(site.SetPeakShavingProtSoc, site.GetPeakShavingProtSoc)},
		"peakshavingprotsocdelete":      {"DELETE", "/peakshavingprotsoc", stringHandler(site.SetPeakShavingProtSoc, site.GetPeakShavingProtSoc)},
		"peakshavingchargeentity":       {"POST", "/peakshavingchargeentity/{value:[a-zA-Z0-9_.]+}", stringHandler(site.SetPeakShavingChargeEntity, site.GetPeakShavingChargeEntity)},
		"peakshavingchargeentitydelete": {"DELETE", "/peakshavingchargeentity", stringHandler(site.SetPeakShavingChargeEntity, site.GetPeakShavingChargeEntity)},
		"peakshavingchargepower":        {"POST", "/peakshavingchargepower/{value:[0-9.]+}", floatHandler(site.SetPeakShavingChargePower, site.GetPeakShavingChargePower)},
		"peakshavingcircuit":            {"POST", "/peakshavingcircuit/{value:" + namePattern + "}", stringHandler(site.SetPeakShavingCircuit, site.GetPeakShavingCircuit)},
		"peakshavingcircuitdelete":      {"DELETE", "/peakshavingcircuit", stringHandler(site.SetPeakShavingCircuit, site.GetPeakShavingCircuit)},
	}
}

// tripsHandler returns the absences and trips of a vehicle
func tripsHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := site.GetTrips(mux.Vars(r)["name"])
		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		jsonWrite(w, res)
	}
}

// tripsSetHandler replaces the entries of a vehicle sent as json
func tripsSetHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var trips []lm.Trip
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&trips); err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		res, err := site.SetTrips(mux.Vars(r)["name"], trips)
		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		site.Optimize()

		jsonWrite(w, res)
	}
}

// tripSkipHandler skips the next departure of an entry or takes the skip back
func tripSkipHandler(site site.API, skip bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		vars := mux.Vars(r)

		id, err := strconv.Atoi(vars["id"])
		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		res, err := site.SkipTrip(vars["name"], id, skip)
		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		site.Optimize()

		jsonWrite(w, res)
	}
}

// tripSourceHandler sets where km become percent for a vehicle, sent as json
func tripSourceHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Source      string  `json:"source"`
			Consumption float64 `json:"consumption"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		res, err := site.SetTripSource(mux.Vars(r)["name"], body.Source, body.Consumption)
		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		site.Optimize()

		jsonWrite(w, res)
	}
}

// logFileHandler returns the log file setting and the state of the files
func logFileHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		jsonWrite(w, site.LogFile())
	}
}

// logFileSetHandler saves the log file setting sent as json and answers like logFileHandler
func logFileSetHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var cfg logstash.FileConfig
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&cfg)
		if err == nil {
			err = site.SetLogFile(cfg)
		}

		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		jsonWrite(w, site.LogFile())
	}
}

// lmProfileSaveHandler creates or updates a battery profile sent as json
func lmProfileSaveHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var p profile.Profile
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p)
		if err == nil {
			p, err = site.SaveLmProfile(p)
		}

		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		jsonWrite(w, p)
	}
}

// lmProfileHandler runs an action on a battery profile
func lmProfileHandler(action func(string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := mux.Vars(r)["id"]

		if err := action(id); err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		jsonWrite(w, id)
	}
}

// peakTariffHandler sets one value of the capacity tariff
func peakTariffHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		vars := mux.Vars(r)

		value, err := strconv.ParseFloat(vars["value"], 64)
		if err == nil {
			err = site.SetPeakTariff(vars["name"], value)
		}

		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		jsonWrite(w, value)
	}
}

// lmAdvancedHandler sets one of the advanced load management settings
func lmAdvancedHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		vars := mux.Vars(r)

		value, err := strconv.ParseFloat(vars["value"], 64)
		if err == nil {
			err = site.SetLmAdvanced(vars["name"], value)
		}

		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		jsonWrite(w, value)
	}
}

// lmHomeProfileUploadHandler stores the load profile sent as csv in the body
func lmHomeProfileUploadHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		name := strings.TrimSpace(r.URL.Query().Get("name"))
		if name == "" {
			name = "lastprofil.csv"
		}
		if r := []rune(name); len(r) > 100 {
			name = string(r[:100])
		}

		if err := site.SetLmHomeProfile(name, data); err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		jsonWrite(w, name)
	}
}

// lmHomeProfileDeleteHandler removes the load profile
func lmHomeProfileDeleteHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := site.DeleteLmHomeProfile(); err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		jsonWrite(w, true)
	}
}

// lmHomeProfileCsvHandler returns the load profile as csv
func lmHomeProfileCsvHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data := site.LmHomeProfileCsv()
		if data == nil {
			jsonError(w, http.StatusNotFound, errors.New("no load profile"))
			return
		}

		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="lastprofil.csv"`)
		_, _ = w.Write(data)
	}
}

// peakEventsHandler answers the events of the peak status, newest first
func peakEventsHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		jsonWrite(w, site.PeakEvents())
	}
}

// lmShedProtectHandler adds a loadpoint to the shed guard or removes it
func lmShedProtectHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		vars := mux.Vars(r)

		protected, err := strconv.ParseBool(vars["value"])
		if err == nil {
			err = site.SetLmShedProtected(vars["name"], protected)
		}

		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		jsonWrite(w, protected)
	}
}

// lmPriorityHandler sets a load's shed priority
func lmPriorityHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		vars := mux.Vars(r)

		prio, err := strconv.Atoi(vars["value"])
		if err == nil {
			err = site.SetLmPriority(vars["name"], prio)
		}

		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		jsonWrite(w, prio)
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

		if err := site.SetBatteryGridChargeOnce(soc, until); err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		jsonWrite(w, soc)
	}
}

// gridChargeOnceCancelHandler stops one-time grid charging
func gridChargeOnceCancelHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := site.CancelBatteryGridChargeOnce(); err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}
		jsonWrite(w, true)
	}
}

// feedInSplitHandler returns the export split by feed-in tariff in the
// buckets of the energy history
func feedInSplitHandler(w http.ResponseWriter, r *http.Request) {
	from, to, ok := historyRange(w, r)
	if !ok {
		return
	}

	if to.IsZero() {
		to = time.Now().AddDate(0, 0, 1)
	}

	aggregate := r.URL.Query().Get("aggregate")
	if aggregate == "" {
		aggregate = "15m"
	}

	res, err := metrics.QueryFeedInSplit(from, to, aggregate)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err)
		return
	}

	jsonWrite(w, res)
}

// actionHandler runs an action without a value and answers true
func actionHandler(action func() error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := action(); err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		jsonWrite(w, true)
	}
}

// logFileDownloadHandler delivers a log file of the folder as it lies: today's as text, the days before
// as the .log.gz they are, without Content-Encoding so that the browser does not unpack them
func logFileDownloadHandler(w http.ResponseWriter, r *http.Request) {
	name := mux.Vars(r)["name"]

	rc, size, err := logstash.OpenFile(name)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, fs.ErrNotExist) {
			status = http.StatusNotFound
		}
		jsonError(w, status, err)
		return
	}
	defer rc.Close()

	typ := "text/plain; charset=utf-8"
	if strings.HasSuffix(name, ".gz") {
		typ = "application/gzip"
	}

	w.Header().Set("Content-Type", typ)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Cache-Control", "no-store")

	// delivered as it lies: noCompressLogFiles keeps evcc's api compression away, so Content-Length is true
	_, _ = io.Copy(w, rc)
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
	return func(w http.ResponseWriter, r *http.Request) {
		var cfg site.Eeg
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&cfg); err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		if err := s.SetEeg(cfg); err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		jsonWrite(w, s.GetEeg())
	}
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
	from, to, ok := historyRange(w, r)
	if !ok {
		return
	}

	if to.IsZero() {
		to = time.Now().AddDate(0, 0, 1)
	}

	aggregate := r.URL.Query().Get("aggregate")
	if aggregate == "" {
		aggregate = "15m"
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
