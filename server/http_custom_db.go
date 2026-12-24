package server

// Custom extension: routes of the fork in the protected api/db group, see
// core/metrics/gap_fill_custom.go.

import (
	"errors"
	"net/http"

	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/util"
)

// customDbRoutes are the fork's routes below api/db: the gaps a restart left can be
// listed and filled (Debug)
func customDbRoutes() map[string]route {
	return map[string]route{
		"gapfillsummary": {"GET", "/metrics/gapfill", gapFillSummaryHandler},
		"gapfill":        {"POST", "/metrics/gapfill", gapFillHandler},
	}
}

// addCustomDbRoutes adds the fork's db routes to upstream's route table, a
// colliding route stays upstream's (see addCustomSiteRoutes)
func addCustomDbRoutes(routes map[string]route) {
	for _, name := range mergeRoutes(routes, customDbRoutes()) {
		util.NewLogger("httpd").ERROR.Printf("custom route %s collides with an evcc route, left out", name)
	}
}

// gapFillStatus is 400 for a range that cannot be taken, 500 for a failing database
func gapFillStatus(err error) int {
	if errors.Is(err, metrics.ErrGapRange) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// gapFillSummaryResult is what filling the gaps of from/to would write
type gapFillSummaryResult struct {
	Gaps []metrics.Gap `json:"gaps"`
}

// gapFillSummaryHandler answers the gaps of from/to with the energy spread over
// each without changing anything: the preview of gapFillHandler
func gapFillSummaryHandler(w http.ResponseWriter, r *http.Request) {
	if db.Instance == nil {
		jsonError(w, http.StatusBadRequest, errors.New("database offline"))
		return
	}

	from, to, err := timeRange(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err)
		return
	}

	gaps, err := metrics.GapFillSummary(from, to)
	if err != nil {
		jsonError(w, gapFillStatus(err), err)
		return
	}

	jsonWrite(w, gapFillSummaryResult{gaps})
}

// gapFillResult is the number of written slots
type gapFillResult struct {
	Written int64 `json:"written"`
}

// gapFillHandler fills the gaps of from/to
func gapFillHandler(w http.ResponseWriter, r *http.Request) {
	if db.Instance == nil {
		jsonError(w, http.StatusBadRequest, errors.New("database offline"))
		return
	}

	from, to, err := timeRange(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err)
		return
	}

	rows, err := metrics.FillGaps(from, to)
	if err != nil {
		jsonError(w, gapFillStatus(err), err)
		return
	}

	// invalidate cached values derived from the history, as evcc's own deletion does
	util.ResetCached()

	jsonWrite(w, gapFillResult{rows})
}
