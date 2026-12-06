package core

// Custom extension: the plans that follow from the absences and trips of the
// vehicle (see site_trips.go and core/lm/trip.go). They are fed into the plans
// evcc makes (vehiclePlans), so the planner, the active plan, the plan goals of the
// optimizer and the preview see them like any other plan:
//   - a trip with km or percent is a goal at its departure: the reserve on arrival
//     plus the percent of the trip, at most 100 %, with the id tripPlanBase + number
//     of the entry;
//   - a plan inside an absence that has not begun moves to the departure: the
//     vehicle is not there later.
//
// An absence that has begun does nothing any more: a vehicle that is still plugged
// in is plugged in, the normal plans apply and evcc counts from the real soc.
// Without entries nothing changes.

import (
	"slices"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/lm"
	"github.com/evcc-io/evcc/core/vehicle"
)

// tripPlanBase is the first plan id of an entry: evcc's own are 1 (single) and 2 and up (repeating)
const tripPlanBase = 100

// tripHorizonDays is how far ahead an entry that has no occurrence within the days asked for still counts: the next one,
// as for evcc's repeating plans
const tripHorizonDays = 8

// tripOccurrence is an occurrence with what it takes and the soc to leave with
type tripOccurrence struct {
	lm.Occurrence
	Percent int // percent the trip takes, 0 = none known
	Reserve int // reserve on arrival
	Goal    int // soc to leave with, 0 = no goal
}

// tripLive returns the range (km) and soc the vehicle shows now, 0 if unknown
func (lp *Loadpoint) tripLive() (int64, float64) {
	lp.RLock()
	defer lp.RUnlock()
	return lp.vehicleRange, lp.vehicleSoc
}

// tripOccurrences returns the occurrences of the vehicle's entries that have not
// ended: for each entry the ones within days of its next one, at least eight days
// ahead. The caller holds the loadpoint's lock or is the only one.
func (lp *Loadpoint) tripOccurrences(v api.Vehicle, days int) []tripOccurrence {
	name, ok := vehicleConfigName(v)
	if !ok {
		return nil
	}

	trips := loadTrips(name)
	if len(trips) == 0 {
		return nil
	}

	now := lp.clock.Now()

	var state *tripState
	if site, ok := lp.site.(*Site); ok && site != nil {
		state = &site.custom.trips
	}

	rates := state.rates(name, v, lp.vehicleRange, lp.vehicleSoc, true, now)
	minSoc := lp.tripMinSoc(v)

	var res []tripOccurrence
	for _, t := range trips {
		var first time.Time
		for _, o := range t.Occurrences(now, time.Duration(max(days, tripHorizonDays))*24*time.Hour) {
			if first.IsZero() && o.Depart.After(now) {
				first = o.Depart
			}
			// the occurrences of a running absence count for the window only; the next
			// one and the ones within the days after it for the plans
			if !first.IsZero() && !o.Depart.Before(first.Add(time.Duration(days)*24*time.Hour)) {
				break
			}

			to := tripOccurrence{Occurrence: o, Reserve: t.Reserve(minSoc)}
			if pct, ok := t.Need(rates.km); ok {
				to.Percent = pct
				to.Goal = lm.Goal(to.Reserve, pct)
			}
			res = append(res, to)
		}
	}

	slices.SortStableFunc(res, func(a, b tripOccurrence) int { return a.Depart.Compare(b.Depart) })
	return res
}

// tripMinSoc returns the minimum soc of the vehicle
func (lp *Loadpoint) tripMinSoc(v api.Vehicle) int {
	return vehicle.Settings(lp.log, v).GetMinSoc()
}

// tripPlans adds the plans of the vehicle's entries to the plans of evcc and moves
// the ones that fall into an absence that has not begun to its departure
func (lp *Loadpoint) tripPlans(v api.Vehicle, days int, plans []plan) []plan {
	occ := lp.tripOccurrences(v, days)
	if len(occ) == 0 {
		return plans
	}

	now := lp.clock.Now()

	plain := make([]lm.Occurrence, 0, len(occ))
	for _, o := range occ {
		plain = append(plain, o.Occurrence)
	}

	windows := lm.MergeWindows(plain)
	for i, p := range plans {
		for _, w := range windows {
			if w.Start.After(now) && p.End.After(w.Start) && p.End.Before(w.End) {
				lp.log.DEBUG.Printf("trip: plan %d at %v moves to the departure at %v", p.Id, p.End.Round(time.Minute).Local(), w.Start.Round(time.Minute).Local())
				plans[i].End = w.Start
				break
			}
		}
	}

	for _, o := range occ {
		if o.Goal > 0 && o.Depart.After(now) {
			plans = append(plans, plan{Id: tripPlanBase + o.Trip.Id, Soc: o.Goal, End: o.Depart})
		}
	}

	return plans
}
