package core

// Custom extension: the gate the optimizer's automatic mode passes. Its charge
// request passes the same gate as the fork's own grid charging (peak, charge power
// setpoint) and becomes hold when refused; hold gives way to normal
// while a peak has to be covered. Without a current result the fork's grid
// charging applies.
// Why: wiki fork/optimizer.md, Automatikmodus.

import (
	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/peak"
)

// optimizerInControl reports whether the optimizer in automatic mode decides
// the battery mode right now: automatic mode with a current result
func (site *Site) optimizerInControl() bool {
	if !site.Automatic() || site.GetBatteryModeExternal() != api.BatteryUnknown {
		return false
	}
	_, ok := site.batterySuggestionMode()
	return ok
}

// optimizerCharges reports whether the optimizer in control wants grid charging
func (site *Site) optimizerCharges() bool {
	if !site.optimizerInControl() {
		return false
	}
	mode, _ := site.batterySuggestionMode()
	return mode == api.BatteryCharge
}

// optimizerHolds reports whether the optimizer in control withholds discharging
func (site *Site) optimizerHolds() bool {
	if !site.optimizerInControl() {
		return false
	}
	mode, _ := site.batterySuggestionMode()
	return mode == api.BatteryHoldDischarge || mode == api.BatteryHoldCharge
}

// peakNeedsBattery reports whether the demand exceeds what may be drawn from the
// grid right now. It stays for the hold-off after the demand fell below; without
// meter values the battery covers.
func (site *Site) peakNeedsBattery() bool {
	holdOff := site.lmHoldOff()

	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.enabled || !s.configured() {
		return false
	}

	now := s.clock.Now()
	if s.metersStale(now) {
		return true
	}

	// the allowed power of the running window only, one left behind by failing meters is
	// over (why: wiki fork/peak-shaving.md, Regelung, ohne Zählerwerte)
	allowed := s.limit
	if s.window.Start.Equal(now.Truncate(peak.Window)) {
		allowed = s.window.Allowed
	}

	if s.demand > allowed {
		s.batteryNeeded = now.Add(holdOff)
		return true
	}

	return now.Before(s.batteryNeeded)
}

// lmGateBatteryMode passes the battery mode upstream decided in automatic mode: a
// refused charge request becomes hold, hold gives way to normal while a peak has
// to be covered, without a current result the fork's grid charging applies.
func (site *Site) lmGateBatteryMode(mode api.BatteryMode, gridCharge bool) api.BatteryMode {
	if !site.Automatic() || site.GetBatteryModeExternal() != api.BatteryUnknown {
		return mode
	}

	current := site.GetBatteryMode()
	change := func(m api.BatteryMode) api.BatteryMode {
		if m == current {
			return api.BatteryUnknown
		}
		return m
	}

	// missing or stale result: the fork's own grid charging, as without the optimizer
	if !site.optimizerInControl() {
		if gridCharge {
			return change(api.BatteryCharge)
		}
		return mode
	}

	target := mode
	if target == api.BatteryUnknown {
		target = current
	}

	switch target {
	case api.BatteryCharge:
		stale := site.batterySocStale() // the plan goes by the soc too
		if stale {
			site.releaseGridCharge()
		}
		if stale || !site.gridChargeGate() {
			// a running peak needs the battery, see the hold below
			if site.peakNeedsBattery() {
				site.log.DEBUG.Println("battery mode: optimizer charge refused, covering a peak")
				return change(api.BatteryNormal)
			}
			site.log.DEBUG.Println("battery mode: optimizer charge refused, holding")
			return change(api.BatteryHoldDischarge)
		}

	case api.BatteryHoldDischarge, api.BatteryHoldCharge:
		site.releaseGridCharge()
		if site.peakNeedsBattery() {
			site.log.DEBUG.Println("battery mode: optimizer hold, covering a peak")
			return change(api.BatteryNormal)
		}

	default:
		site.releaseGridCharge()
	}

	return mode
}
