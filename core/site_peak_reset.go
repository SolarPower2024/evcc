package core

// Custom extension: resets the month's peak (Konfiguration → System → Debug). The quarter
// hours before the reset no longer count for the limits; statistics and tariff card keep
// the real peak. Details: wiki fork/debug.md.

import (
	"time"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/tariff"
)

// peakResetAt returns the time of the last reset, zero without one
func (site *Site) peakResetAt() time.Time {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.resetAt
}

// restorePeakReset restores the time of the reset
func (site *Site) restorePeakReset() {
	v, err := settings.Int(keys.PeakResetAt)
	if err != nil || v <= 0 {
		return
	}

	s := site.peak()

	s.mu.Lock()
	s.resetAt = time.Unix(v, 0)
	if p, err := settings.Float(keys.PeakResetPeak); err == nil {
		s.resetPeak, s.resetPeakSaved = p, p
	}
	s.mu.Unlock()
}

// ResetMonthPeak lets the month start again: the quarter hours up to now no longer count
// for the peak. It only sets the time, the next cycle does the rest.
func (site *Site) ResetMonthPeak() error {
	s := site.peak()

	s.mu.Lock()
	now := s.clock.Now()
	s.resetAt = now

	s.resetPeak, s.resetPeakSaved = 0, 0
	s.mu.Unlock()

	settings.SetInt(keys.PeakResetAt, now.Unix())
	settings.SetFloat(keys.PeakResetPeak, 0)
	site.log.INFO.Printf("peak of the month reset")
	// no call at the collector from here: the next cycle of the site loop works the
	// limits out anew

	return nil
}

// peakResetInSlot reports whether the month's peak was reset in the running quarter hour. That
// one does not count for the peak, so its import so far takes nothing off the budget.
func (site *Site) peakResetInSlot() bool {
	at := site.peakResetAt()
	if at.IsZero() {
		return false
	}

	start := site.peak().clock.Now().Truncate(tariff.SlotDuration)
	return at.After(start) && at.Before(start.Add(tariff.SlotDuration))
}

// gridPeakEnergy is the collector's DailyPeakEnergy, from the quarter hours since the reset
// if there was one this month. Called from the site loop only (the cache is not locked).
func (site *Site) gridPeakEnergy(c *metrics.Collector) ([]*float64, error) {
	at := site.peakResetAt()
	if at.IsZero() || at.Local().Format("2006-01") != site.peak().clock.Now().Local().Format("2006-01") {
		return c.DailyPeakEnergy()
	}

	return c.DailyPeakEnergySince(at, &site.peak().resetDays)
}
