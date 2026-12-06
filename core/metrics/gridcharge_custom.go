package metrics

// Custom extension: the part of the grid import that charged the home battery,
// for the energy page. It is the flow grid > battery of evcc's attribution
// (`attribute`), summed per bucket of the energy history, so the page shows what
// the flow diagram counts.

import (
	"cmp"
	"errors"
	"slices"
	"time"
)

// gridChargeMin is the least grid charging of a 15 minute slot that is shown: below
// it the attribution is mostly meter timing, the slot stays plain grid import
const gridChargeMin = 0.05 // kWh

// GridCharge is the grid energy of one bucket that went into the home battery
type GridCharge struct {
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	Energy float64   `json:"energy"` // kWh
}

// gridChargeOf is the grid energy the slot's attribution gives to the battery
func gridChargeOf(s flowSlot) float64 {
	var res float64
	attribute(s, func(from, to string, energy float64) {
		if from == Grid && to == Battery {
			res += energy
		}
	})
	return res
}

// ErrInvalidAggregate is returned for an unknown aggregate, a client error
var ErrInvalidAggregate = errors.New("invalid aggregate value")

// QueryGridCharge returns the grid energy that charged the battery in [from,to)
// per bucket of the energy history (15m, hour, day, month), oldest first. Slots
// below gridChargeMin do not count, buckets without it are left out.
func QueryGridCharge(from, to time.Time, aggregate string) ([]GridCharge, error) {
	addDuration, ok := aggregateDurations[aggregate]
	if !ok {
		return nil, ErrInvalidAggregate
	}

	slots, err := sinkSlots(from, to)
	if err != nil {
		return nil, err
	}

	slices.SortFunc(slots, func(a, b flowSlot) int { return cmp.Compare(a.Ts, b.Ts) })

	var res []GridCharge
	for _, s := range slots {
		x := gridChargeOf(s)
		if x < gridChargeMin {
			continue
		}

		start := aggregateStarts[aggregate](time.Unix(s.Ts, 0))
		if len(res) == 0 || !res[len(res)-1].Start.Equal(start) {
			res = append(res, GridCharge{Start: start, End: addDuration(start)})
		}
		res[len(res)-1].Energy += x
	}

	return res, nil
}
