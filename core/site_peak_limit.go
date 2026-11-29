package core

// Custom extension: one peak limit, evcc's grid import peak limit (Konfiguration →
// Externe Begrenzung → Netzbezugsspitze). A capacity tariff bills the month's
// highest quarter hour, so once the month has a higher peak, shaving below it
// saves nothing and only drains the battery: the battery's limit is the higher of
// the two and a new month starts at the limit again. Without a limit the battery
// keeps no reserve, see configured.

import (
	"math"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/db/settings"
)

// peakLimitRound is what the month's peak is rounded down to, in W: fine enough
// that the battery does not cover quarter hours below the month's peak (which
// saves nothing), the step of the battery entities
const peakLimitRound = 10.0

// peakLimitFor is the battery's limit for evcc's limit and the month's peak
func peakLimitFor(baseline, monthPeak float64) float64 {
	if baseline <= 0 {
		return 0
	}
	// a typo in the dialog must not drain the battery
	return max(baseline, minPeakLimit, math.Floor(min(monthPeak, maxPeakLimit)/peakLimitRound)*peakLimitRound)
}

// updatePeakLimit takes evcc's limit and the month's peak, once per cycle and on
// every change. The month's peak is the one of the metrics or, without, the statistics': both only know completed
// quarter hours, so the running one's budget does not move with its own draw: with
// a collector evcc's metrics are the source for the limit and the statistics alike
// (the statistics the real peak, the limit the one since a reset),
// see site_peak_month.go.
func (site *Site) updatePeakLimit() {
	baseline := site.GetGridPeakBaseline()

	s := site.peak()

	mp, fromMetrics := site.metricsMonthPeak()

	s.mu.Lock()
	var monthPeak float64
	var statsChanged bool
	s.fromMetric = fromMetrics
	if month := s.clock.Now().Local().Format("2006-01"); fromMetrics {
		// within a month the known peak does not go down, a reset aside: the battery's
		// limit since one is the higher of the metrics' and the own measurement's
		monthPeak, statsChanged = s.setMonthPeak(mp.peak, mp.at)
		if mp.reset {
			monthPeak = max(mp.since, s.resetPeak)
		}
	} else if !s.resetAt.IsZero() && s.resetAt.Local().Format("2006-01") == month {
		// reset this month: what counts is the peak since, the statistics keep the real one
		monthPeak = s.resetPeak
	} else if len(s.months) > 0 && s.months[0].Month == month {
		monthPeak = s.months[0].Peak
	}
	resetPeak, saved := s.resetPeak, s.resetPeakSaved
	s.resetPeakSaved = resetPeak

	limit := peakLimitFor(baseline, monthPeak)
	previous, baselineChanged := s.limit, s.baseline != baseline
	s.limit, s.baseline = limit, baseline
	s.mu.Unlock()

	if statsChanged {
		site.savePeakMonths()
	}

	if resetPeak != saved {
		settings.SetFloat(keys.PeakResetPeak, resetPeak)
	}

	if baselineChanged && baseline > 0 {
		site.raisePeakBaseline(baseline) // the month's savings are counted above it, see site_peak_stats.go
	}

	if limit == previous {
		return
	}

	site.log.DEBUG.Printf("peak shaving limit: %.2f kW (limit %.2f kW, month's peak %.2f kW)", limit/1e3, baseline/1e3, monthPeak/1e3)

	site.publish(keys.PeakShavingLimit, limit)
	site.Optimize() // custom: the optimizer inputs changed, see core/site_optimizer_lm.go
}

// restoreGridPeakBaseline restores evcc's limit when a failed restore step of evcc's
// before it left it out: peak shaving would run without a limit until the restart
func (site *Site) restoreGridPeakBaseline() {
	if v, err := settings.Float(keys.GridPeakBaseline); err == nil && v > 0 && site.GetGridPeakBaseline() == 0 {
		if err := site.SetGridPeakBaseline(v); err != nil {
			site.log.ERROR.Printf("restore %s: %v", keys.GridPeakBaseline, err)
		}
	}
}
