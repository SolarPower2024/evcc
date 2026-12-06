package core

// Custom extension: one month's peak. With a grid-peak collector (the main circuit's
// meter, else the grid meter's) the statistics of the running month also hold
// evcc's peak: the highest completed quarter hour of its metrics, of the whole month
// (`MetricsPeak`, set again every cycle, so it goes down when the metrics are
// corrected). The own measurement (`Peak`, raised by every completed window) stays as
// it is. What the card, the status, the tariff and the battery's limit show is the
// higher of the two with its time (`effective`): a source that starts mid-month, or a
// failed query, does not take the peak away.
//
// The battery's limit after a reset of the month's peak takes the higher of the
// metrics' peak since the reset and the own one (`resetPeak`). The running quarter
// hour is left out of the metrics' (it would move the limit with the draw it is meant
// to limit), so are recovered slots. Demand and the interventions are the own
// measurement, evcc does not know them.

import (
	"time"

	"github.com/evcc-io/evcc/tariff"
)

// metricsState is what the metrics have to say about the month
type metricsState int

const (
	metricsNone   metricsState = iota // no collector, or no completed slot this month
	metricsOK                         // a peak
	metricsFailed                     // the query failed: what is stored stays
)

// monthPeaks is the month's peak in W from evcc's metrics: the whole month with
// the start of its quarter hour, and since a reset this month if there was one
type monthPeaks struct {
	peak, since float64
	at          time.Time
	reset       bool
}

// metricsMonthPeak returns the peaks of the metrics
func (site *Site) metricsMonthPeak() (monthPeaks, metricsState) {
	c := site.gridPeakCollector()
	if c == nil {
		return monthPeaks{}, metricsNone
	}

	s := site.peak()
	from := site.peakResetAt()
	reset := !from.IsZero() && from.Local().Format("2006-01") == s.clock.Now().Local().Format("2006-01")

	s.monthMu.Lock()
	defer s.monthMu.Unlock()

	energy, at, err := c.PeakCompleted(time.Time{}, &s.monthPeak)
	if err != nil {
		site.monthPeakFailed("month's peak: %v", err)
		return monthPeaks{}, metricsFailed
	}

	if energy <= 0 {
		return monthPeaks{}, metricsNone
	}

	res := monthPeaks{peak: toPower(energy), at: at}

	if reset {
		since, _, err := c.PeakCompleted(from, &s.sincePeak)
		if err != nil {
			site.monthPeakFailed("month's peak since the reset: %v", err)
			return monthPeaks{}, metricsFailed
		}
		res.since, res.reset = toPower(since), true
	}

	if s.monthErr {
		s.monthErr = false
		site.log.INFO.Println("month's peak: read again from the statistics")
	}

	return res, metricsOK
}

// monthPeakFailed logs a failed read of the month's peak: as error once, then at
// debug until a read works again, it is tried every cycle. Called with monthMu held.
func (site *Site) monthPeakFailed(format string, err error) {
	s := site.peak()
	if s.monthErr {
		site.log.DEBUG.Printf(format, err)
		return
	}
	s.monthErr = true
	site.log.ERROR.Printf(format+" (the stored peak stays until it works again)", err)
}

// toPower is the average power of a quarter hour of energy in kWh, in W
func toPower(energy float64) float64 {
	return energy * 1e3 / tariff.SlotDuration.Hours()
}

// setMetricsPeak takes the metrics' peak into the running month's statistics, zero
// when the metrics have none, true if it changed them. Must be called with the lock
// held.
func (s *peakState) setMetricsPeak(peak float64, at time.Time) bool {
	month := s.clock.Now().Local().Format("2006-01")
	if peak == 0 && (len(s.months) == 0 || s.months[0].Month != month) {
		return false // nothing to take back, no month to add
	}

	m, added := s.peakMonthOf(s.clock.Now())
	if !added && m.MetricsPeak == peak && m.MetricsPeakAt.Equal(at) {
		return false
	}

	m.MetricsPeak, m.MetricsPeakAt = peak, at
	s.monthsDirty = true

	return true
}

// effective returns the month with the higher of the own peak and the metrics' as
// its peak, the metrics' part dropped
func (m peakMonth) effective() peakMonth {
	if m.MetricsPeak > m.Peak {
		m.Peak, m.PeakAt = m.MetricsPeak, m.MetricsPeakAt
	}
	m.MetricsPeak, m.MetricsPeakAt = 0, time.Time{}

	return m
}

// effectivePeakMonths returns the months as they are shown
func effectivePeakMonths(months []peakMonth) []peakMonth {
	res := make([]peakMonth, len(months))
	for i, m := range months {
		res[i] = m.effective()
	}

	return res
}
