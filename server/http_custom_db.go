package server

// Custom extension: routes of the fork in the protected api/db group, see
// core/metrics/gap_fill_custom.go.

import (
	"errors"
	"net/http"
	"time"

	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/util"
)

// customDbRoutes are the fork's routes below api/db: the gaps a restart left can be
// listed and filled (Debug)
func customDbRoutes() map[string]route {
	return map[string]route{
		"gapfillsummary": {"GET", "/metrics/gapfill", gapFillHandler(gapFillSummary)},
		"gapfill":        {"POST", "/metrics/gapfill", gapFillHandler(gapFill)},
	}
}

// addCustomDbRoutes adds the fork's db routes to upstream's route table
func addCustomDbRoutes(routes map[string]route) {
	addCustomRoutes(routes, customDbRoutes())
}

// gapFillHandler answers the result of run for from/to: 400 for a range that
// cannot be taken, 500 for a failing database
func gapFillHandler(run func(from, to time.Time) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if db.Instance == nil {
			jsonError(w, http.StatusBadRequest, errors.New("database offline"))
			return
		}

		from, to, err := timeRange(r)
		if err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}

		res, err := run(from, to)
		if err != nil && !errors.Is(err, metrics.ErrGapRange) {
			jsonError(w, http.StatusInternalServerError, err)
			return
		}

		answer(w, res, err)
	}
}

// gapFillSummaryResult is what filling the gaps of from/to would write
type gapFillSummaryResult struct {
	Gaps []metrics.Gap `json:"gaps"`
}

// gapFillSummary returns the gaps of from/to with the energy spread over each
// without changing anything: the preview of gapFill
func gapFillSummary(from, to time.Time) (any, error) {
	gaps, err := metrics.GapFillSummary(from, to)
	return gapFillSummaryResult{gaps}, err
}

// gapFillResult is the number of written slots
type gapFillResult struct {
	Written int64 `json:"written"`
}

// gapFill fills the gaps of from/to
func gapFill(from, to time.Time) (any, error) {
	rows, err := metrics.FillGaps(from, to)
	if err == nil {
		// invalidate cached values derived from the history, as evcc's own deletion does
		util.ResetCached()
	}

	return gapFillResult{rows}, err
}
