package metrics

import (
	"errors"
	"time"

	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/tariff"
	"github.com/jinzhu/now"
)

// Custom extension: the month's peak from completed slots only, see
// core/site_peak_month.go. evcc's DailyPeakEnergy adds the running slot, which
// moves with the draw it is meant to limit; the days come from evcc's query
// (dailyPeakEnergy, no running slot, no recovered slots), the time of the highest
// slot from a second query.

// CompletedPeak holds the result of PeakCompleted for a slot and a start, as
// evcc's DailyPeakEnergy keeps its days per slot: the queries run once per slot,
// not once per cycle. The caller owns it and locks it.
type CompletedPeak struct {
	collector  *Collector // a switch of the source queries at once
	slot, from time.Time
	energy     float64
	at         time.Time
	set        bool
}

// PeakCompleted returns the highest persisted slot of the month in kWh and its
// start, zero if there is none, counting the slots starting at or after from (zero
// = the whole month). The slot a start falls into does not count.
func (c *Collector) PeakCompleted(from time.Time, cache *CompletedPeak) (float64, time.Time, error) {
	slotStart := c.accu.clock.Now().Truncate(tariff.SlotDuration)

	if !cache.set || cache.collector != c || !slotStart.Equal(cache.slot) || !from.Equal(cache.from) {
		energy, at, err := completedPeak(c.entity.Group, slotStart, from)
		if err != nil {
			return 0, time.Time{}, err
		}

		// the collector writes the slot that just ended on its first update in the
		// next one: until then the answer misses it and is not kept
		if c.started.IsZero() || !c.started.Truncate(tariff.SlotDuration).Equal(slotStart) {
			return energy, at, nil
		}

		*cache = CompletedPeak{collector: c, slot: slotStart, from: from, energy: energy, at: at, set: true}
	}

	return cache.energy, cache.at, nil
}

func completedPeak(group string, slotStart, from time.Time) (float64, time.Time, error) {
	days, err := dailyPeakEnergy(group, slotStart, from)
	if err != nil {
		return 0, time.Time{}, err
	}

	var peak float64
	for _, d := range days {
		if d != nil {
			peak = max(peak, *d)
		}
	}
	if peak <= 0 {
		return 0, time.Time{}, nil
	}

	// the first slot with that energy: the same range as dailyPeakEnergy
	var ts int64
	err = db.Instance.Table("meters m").
		Select("m.ts").
		Joins("JOIN entities e ON m.meter = e.id").
		Where(`e."group" = ? AND m.ts >= ? AND m.ts < ? AND COALESCE(m.recovered, 0) = 0 AND m.energy = ?`,
			group, max(now.With(slotStart).BeginningOfMonth().Unix(), from.Unix()), slotStart.Unix(), peak).
		Order("m.ts").
		Limit(1).
		Scan(&ts).Error
	if err != nil {
		return 0, time.Time{}, err
	}
	// changed between the two reads: no time rather than 1970
	if ts == 0 {
		return 0, time.Time{}, errors.New("peak slot not found")
	}

	return peak, time.Unix(ts, 0), nil
}
