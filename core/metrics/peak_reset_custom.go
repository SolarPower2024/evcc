package metrics

import (
	"slices"
	"time"

	"github.com/evcc-io/evcc/tariff"
)

// Custom extension: the month's peak after a reset, see core/site_peak_reset.go.
// The query is evcc's (dailyPeakEnergy) with the start of the month moved to the
// reset, the slots before it do not count.

// PeakDays holds the persisted days of DailyPeakEnergySince for a slot and a
// reset, as evcc's DailyPeakEnergy keeps them per slot: the query runs once per
// slot, not once per cycle. The caller owns it and reads and writes it from one
// goroutine only.
type PeakDays struct {
	collector  *Collector // a switch of the source queries at once
	slot, from time.Time
	days       []*float64
}

// last returns the days of an earlier slot of the same month, source and reset, padded to
// slotStart's day, nil if there are none
func (p *PeakDays) last(c *Collector, slotStart, from time.Time) []*float64 {
	y, m, _ := p.slot.Date()
	if p.days == nil || p.collector != c || !from.Equal(p.from) || y != slotStart.Year() || m != slotStart.Month() {
		return nil
	}
	return append(slices.Clone(p.days), make([]*float64, max(0, slotStart.Day()-len(p.days)))...)
}

// DailyPeakEnergySince is DailyPeakEnergy for the slots starting at or after from.
// The slot a reset falls into does not count, nor the running slot if it started
// before the reset. On an error the last known days remain, as in DailyPeakEnergy. The cache
// belongs to the caller.
func (c *Collector) DailyPeakEnergySince(from time.Time, cache *PeakDays) ([]*float64, error) {
	slotStart := c.accu.clock.Now().Truncate(tariff.SlotDuration)

	var err error
	res := cache.last(c, slotStart, from)
	if res == nil || !slotStart.Equal(cache.slot) {
		var days []*float64
		if days, err = dailyPeakEnergy(c.entity.Group, slotStart, from); err == nil {
			*cache = PeakDays{collector: c, slot: slotStart, from: from, days: days}
			res = slices.Clone(days)
		}
	}

	// the running slot as in DailyPeakEnergy, if it started after the reset
	if today, energy := len(res)-1, c.accu.Energy; today >= 0 && !slotStart.Before(from) && energy > 0 && !c.recovering() && (res[today] == nil || energy > *res[today]) {
		res[today] = &energy
	}

	return res, err
}
