package core

// Custom extension: evcc's circuit check of battery grid charging
// (batteryChargeExceedsCircuit, core/site_battery.go) gets the fork's inputs.
//
// evcc starts grid charging only with headroom on the root circuit for the
// battery's charge power, and holds it while the circuit is over limit. The fork
// feeds in the charge power it knows (the setpoint of a battery with a charge
// power entity, the power entered in the ui) and keeps its own check by priority,
// see batteryCircuitAllows: that one also counts what higher loads were refused
// and what starting loads still draw. Where the battery ranks above a loadpoint,
// the fork's check alone decides: evcc's holds the battery whenever the circuit is
// over limit, however low the loadpoints stand.

import (
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/lm"
	"github.com/evcc-io/evcc/hems/hems"
)

// lmGridChargePower is the power evcc's circuit check expects the battery to
// charge with, before its own source (the batteries' charge power limits): the
// setpoint of this cycle for a battery with a charge power entity, else the power
// entered in the ui. False when there is none, evcc calculates then.
func (site *Site) lmGridChargePower() (float64, bool) {
	if site.chargePowerControlled() {
		p := site.peak()

		p.mu.Lock()
		defer p.mu.Unlock()

		return p.chargeSetpoint, p.chargeSetpoint > 0
	}

	p := site.GetPeakShavingChargePower()
	return p, p > 0
}

// lmBatteryOutranks reports whether the battery stands above at least one
// loadpoint of the circuits: load management decides then, evcc's check is skipped
func (site *Site) lmBatteryOutranks() bool {
	if site.lmBatteryCircuit() == nil {
		return false
	}

	prio := site.lmm().Priority(site.lmBattery())

	for _, lp := range site.loadpoints {
		if lp != nil && lp.GetCircuit() != nil && site.lmm().Priority(lp) < prio {
			return true
		}
	}

	return false
}

// lmGridChargeShed reports whether grid charging is held back by the circuit:
// load management refused it, or evcc holds the battery although grid charging
// is wanted (the optimizer's charge request included). Not while HEMS dims,
// that holds the battery as well.
func (site *Site) lmGridChargeShed(gridCharge bool) bool {
	if site.lmBatteryCircuit() == nil {
		return false
	}

	s := site.lms()

	s.mu.Lock()
	denied := s.gridDenied
	s.mu.Unlock()

	if denied {
		return true
	}

	if dimmed := hems.Dimmed(site.hems); dimmed != nil && *dimmed {
		return false
	}

	return (gridCharge || site.optimizerCharges()) && site.GetBatteryMode() == api.BatteryHoldDischarge
}

// noteGridChargeShed keeps the state of lmGridChargeShed and writes the event
// when it turns on. The optimizer reads it for its next request (lmGridChargeBlocked).
func (site *Site) noteGridChargeShed(gridCharge bool) bool {
	shed := site.lmGridChargeShed(gridCharge)

	s := site.lms()

	s.mu.Lock()
	was := s.gridShed
	s.gridShed = shed
	s.mu.Unlock()

	if shed && !was {
		want, _ := site.lmBatteryChargePower()
		site.lmm().AddEvent(lm.Event{At: time.Now(), Type: lm.EventGridChargeDenied, A: 0, B: want})
	}

	return shed
}
