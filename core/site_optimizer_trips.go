package core

// Custom extension: absences and trips in the optimizer's request. Each goal after
// a return is raised by the energy of the trip, as the optimizer does not know the
// vehicle uses energy while away; the goal at the departure is not raised. The
// optimizer page shows the real goals (batteryDetail.Trips).
// Why: wiki fork/trips.md, Wirkung.

import (
	"time"

	"github.com/evcc-io/evcc/core/lm"
	optimizer "github.com/evcc-io/optimizer/client"
)

// tripsDetail is the part of a vehicle's detail that shows its absences
type tripsDetail = lm.TripsDetail

// tripDetailDays is how far ahead the optimizer takes entries: as far as the plan
// goals (loadpoint.GetSocPlanGoals, 7 days)
const tripDetailDays = 7

// TripOccurrences returns the occurrences of the connected vehicle's entries within days
func (lp *Loadpoint) TripOccurrences(days int) []tripOccurrence {
	lp.RLock()
	defer lp.RUnlock()

	if v := lp.GetVehicle(); v != nil {
		return lp.tripOccurrences(v, days)
	}
	return nil
}

// applyTripInputs raises the goals of the vehicles after a trip's return by its energy
// and sets the entries in the details
func (site *Site) applyTripInputs(batteries []optimizerBattery, now time.Time) {
	for i := range batteries {
		b := &batteries[i]
		if b.detail.Type != batteryTypeVehicle || b.detail.loadpoint == nil || *b.detail.loadpoint >= len(site.loadpoints) {
			continue
		}

		lp := site.loadpoints[*b.detail.loadpoint]
		if lp == nil {
			continue
		}

		v := lp.GetVehicle()
		if v == nil {
			continue
		}

		occ := lp.TripOccurrences(tripDetailDays)
		if len(occ) == 0 {
			continue
		}

		detail := tripsDetail{Entries: make([]lm.TripDetail, 0, len(occ))}
		for _, o := range occ {
			detail.Entries = append(detail.Entries, lm.TripDetail{
				Occasion: o.Trip.Occasion,
				Depart:   o.Depart,
				Return:   o.Return,
				Km:       o.Trip.Distance(),
				Percent:  o.Percent,
				Reserve:  o.Reserve,
				Goal:     o.Goal,
			})
		}
		detail.Raised = raiseGoalsAfterTrips(&b.cfg, occ, v.Capacity(), now)

		b.detail.Trips = &detail
	}
}

// raiseGoalsAfterTrips raises each goal of the vehicle at or after a return by the
// energy of that trip (capacity in kWh) and returns the energy added in Wh. Only
// trips that have not begun count; the departure goal of a trip stays, that of a
// later trip is raised by the earlier ones. Goals and s_max stay within capacity.
// evcc's caps (s_cap, at most this much in the battery then) rise with the goals: the
// optimizer keeps a cap rather than a goal and would leave out the energy of the trip.
func raiseGoalsAfterTrips(bat *optimizer.BatteryConfig, occ []tripOccurrence, capacity float64, now time.Time) float64 {
	if capacity <= 0 {
		return 0
	}

	limit := float32(socToWh(capacity, 100))

	var raised float64
	for _, o := range occ {
		wh := socToWh(capacity, float64(o.Percent))
		if wh <= 0 || !o.Depart.After(now) {
			continue
		}

		var most float32
		own := planSlot(now, o.Depart)
		back := max(planSlot(now, o.Return), 0)

		// 0 means no cap
		for slot := back; slot < len(bat.SCap); slot++ {
			if bat.SCap[slot] > 0 && slot != own {
				bat.SCap[slot] = min(bat.SCap[slot]+float32(wh), limit)
			}
		}

		for slot := back; slot < len(bat.SGoal); slot++ {
			if bat.SGoal[slot] <= 0 || slot == own {
				continue
			}

			goal := min(bat.SGoal[slot]+float32(wh), limit)
			most = max(most, goal-bat.SGoal[slot])
			bat.SGoal[slot] = goal
			bat.SMax = max(bat.SMax, goal)
		}
		raised += float64(most)
	}

	return raised
}
