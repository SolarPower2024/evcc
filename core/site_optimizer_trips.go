package core

// Custom extension: absences and trips in the optimizer's request. The goals of the
// trips reach the optimizer through the plan goals (loadpoint_trip.go). What it cannot
// know is that the vehicle uses energy while it is away: it assumes it could charge
// during the absence, and a plan after the return that the car already reaches would not
// be charged for. So each goal after a return is raised by the energy of the trip, and
// the optimizer may use cheap hours before the trip for both. The goal at the departure
// itself is not raised. The optimizer page shows the real goals and says by how much the
// goals after a return were raised (batteryDetail.Trips).

import (
	"time"

	"github.com/evcc-io/evcc/core/lm"
	optimizer "github.com/evcc-io/optimizer/client"
)

// tripsDetail is the part of a vehicle's detail that shows its absences
type tripsDetail = lm.TripsDetail

// tripDetailDays is how far ahead the optimizer takes entries: as far as the plan goals
// (loadpoint.GetSocPlanGoals, 7 days), so a goal that far out is raised by the trips before it too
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

// raiseGoalsAfterTrips raises each goal of the vehicle at or after a return by the energy of that trip
// (capacity in kWh) and returns the energy added, in Wh (per trip the most that one goal took). Only trips that have not begun count: the
// energy of one under way or past is already out of the battery (soc initial). The goal at the
// departure of the trip itself is its own and stays, the departure of a later trip is raised by the
// earlier ones. The goals and s_max stay within the capacity, as capPlanGoal does.
func raiseGoalsAfterTrips(bat *optimizer.BatteryConfig, occ []tripOccurrence, capacity float64, now time.Time) float64 {
	if len(bat.SGoal) == 0 || capacity <= 0 {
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
		for slot := max(planSlot(now, o.Return), 0); slot < len(bat.SGoal); slot++ {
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
