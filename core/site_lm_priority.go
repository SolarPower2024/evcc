package core

// Custom extension: one priority for pv surplus, planner and load management.
// Loadpoints are ranked by their upstream priority everywhere; the battery keeps
// a value of its own on the same 0-10 scale.

// lmBatteryPriority is the battery's priority: the value set in the ui, else 0
func (site *Site) lmBatteryPriority() int {
	if prio, ok := site.lmPriorityLookup(site.lmBattery()); ok {
		return prio
	}
	return 0
}
