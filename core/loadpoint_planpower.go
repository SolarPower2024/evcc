package core

import "time"

// Custom extension: the power the charge planner plans with, see site_planpower.go.
// PlanPower lowers evcc's PlanMaxPower (the loadpoint's maximum power within the power
// limits of its circuits) to what the circuits' currents, the peak limit and the home
// leave, so the plan starts early enough; EffectiveMaxPower stays as is.
//
// PlanPower returns that power and what limits it: "peak", "circuit" or "". It
// never goes below the minimum power, unless evcc's cap is lower. Without a site (tests), limits or circuits
// maxPower is returned unchanged. Call it without the loadpoint's lock.
// Why: wiki fork/plan-power.md, „Ladeplaner mit Planleistung“.
func (lp *Loadpoint) PlanPower(maxPower float64) (float64, string) {
	site, ok := lp.site.(*Site)
	if !ok || site == nil || maxPower <= 0 {
		return maxPower, ""
	}

	power, reason := maxPower, ""
	if maxPower < lp.EffectiveMaxPower() {
		reason = planReasonCircuit // evcc's PlanMaxPower capped it already
	}

	phases := lp.MaxActivePhases()
	for c := lp.GetCircuit(); c != nil && c.GetParent() != nil; c = c.GetParent() {
		if p := circuitLimit(c, phases); p > 0 && p < power {
			power, reason = p, planReasonCircuit
		}
	}

	if room, why := site.planRoom(time.Time{}, phases); room > 0 && (room < power || room == power && reason != "") {
		power, reason = room, why
	}

	if minPower := min(lp.EffectiveMinPower(), maxPower); power < minPower {
		power = minPower
	}
	if power >= maxPower {
		return maxPower, reason
	}

	return power, reason
}
