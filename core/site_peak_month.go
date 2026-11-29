package core

// Custom extension: one month's peak. With a grid-peak collector (the main circuit's
// meter, else the grid meter's) the peak of the statistics' running month and the
// battery's limit are evcc's: the highest completed quarter hour of its metrics. The
// statistics take the whole month (the real peak, also after a reset of the month's
// peak), the battery's limit the peak since the reset if there was one this month.
// The running quarter hour is left out (it would move the limit with the draw it is
// meant to limit), so are recovered slots. Without a collector, or before the month
// has a completed slot, the own measurement stays the source. Demand and the
// interventions stay the own measurement, evcc does not know them.

import (
	"time"

	"github.com/evcc-io/evcc/tariff"
)

// monthPeaks is the month's peak in W from evcc's metrics: the real one with the
// start of its quarter hour, and the one since a reset this month if there was one
type monthPeaks struct {
	peak, since float64
	at          time.Time
	reset       bool
}

// metricsMonthPeak returns the peaks, ok false if the metrics are not the source:
// no collector, a failed query, or no completed slot since the start of the month.
func (site *Site) metricsMonthPeak() (monthPeaks, bool) {
	c := site.gridPeakCollector()
	if c == nil {
		return monthPeaks{}, false
	}

	s := site.peak()
	from := site.peakResetAt()
	reset := !from.IsZero() && from.Local().Format("2006-01") == s.clock.Now().Local().Format("2006-01")

	s.monthMu.Lock()
	defer s.monthMu.Unlock()

	energy, at, err := c.PeakCompleted(time.Time{}, &s.monthPeak)
	if err != nil {
		site.log.ERROR.Printf("month's peak: %v", err)
		return monthPeaks{}, false
	}

	if energy <= 0 {
		return monthPeaks{}, false
	}

	res := monthPeaks{peak: toPower(energy), at: at}

	if reset {
		since, _, err := c.PeakCompleted(from, &s.sincePeak)
		if err != nil {
			site.log.ERROR.Printf("month's peak since the reset: %v", err)
			return monthPeaks{}, false
		}
		res.since, res.reset = toPower(since), true
	}

	return res, true
}

// toPower is the average power of a quarter hour of energy in kWh, in W
func toPower(energy float64) float64 {
	return energy * 1e3 / tariff.SlotDuration.Hours()
}

// setMonthPeak takes the metrics' peak into the running month's statistics, only
// ever raising it: within a month the known peak does not go down except by a reset
// (a source that starts mid-month knows less than what is stored). It returns the
// peak the month has now and whether the statistics changed. Must be called with
// the lock held.
func (s *peakState) setMonthPeak(peak float64, at time.Time) (float64, bool) {
	m, added := s.peakMonthOf(s.clock.Now())
	if !added && peak <= m.Peak {
		return m.Peak, false
	}

	m.Peak, m.PeakAt = peak, at
	s.monthsDirty = true

	return peak, true
}
