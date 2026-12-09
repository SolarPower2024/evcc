package core

// Custom extension: why the fork's grid charging (soc-based or one-time) asks to charge
// and does not, shown on its cards on the battery page. Display only, derived after the
// decision of batteryGridChargeRequested.
// Why: wiki fork/grid-charging.md.

import (
	"time"

	"github.com/evcc-io/evcc/core/keys"
)

const (
	gridBlockedOptimizer = "optimizer" // the optimizer in automatic mode decides
	gridBlockedMeter     = "meter"     // no grid meter values, the demand is unknown
	gridBlockedPeak      = "peak"      // a demand peak, without until while it lasts
	gridBlockedSetup     = "setup"     // circuit, phases or charge power not configured
	gridBlockedCircuit   = "circuit"   // not enough power left on the circuit or below the peak limit
)

// gridChargeBlocked is what the ui gets, an empty reason when nothing is held back
type gridChargeBlocked struct {
	Soc    bool       `json:"soc"` // soc-based charging is held back, otherwise only the one-time charging
	Reason string     `json:"reason"`
	Until  *time.Time `json:"until"` // end of the hold-off, nil if unknown
}

// publishGridChargeBlocked publishes why the request of this cycle does not charge
func (site *Site) publishGridChargeBlocked(soc, once, charging bool) {
	var res gridChargeBlocked
	if (soc || once) && !charging {
		res = site.gridChargeBlockedBy()
		res.Soc = soc
	}
	site.publish(keys.BatteryGridChargeBlocked, res)
}

// gridChargeBlockedBy derives the reason in the order gridChargeGate checks
func (site *Site) gridChargeBlockedBy() gridChargeBlocked {
	if site.optimizerInControl() {
		return gridChargeBlocked{Reason: gridBlockedOptimizer}
	}

	p := site.peak()

	p.mu.Lock()
	peakOn, now, pause := p.enabled && p.configured(), p.clock.Now(), p.chargePause
	stale := peakOn && p.metersStale(now)
	peaking := peakOn && p.demand > p.chargeLimit(now)
	p.mu.Unlock()

	switch {
	case stale:
		return gridChargeBlocked{Reason: gridBlockedMeter}
	case peaking:
		return gridChargeBlocked{Reason: gridBlockedPeak}
	case peakOn && now.Before(pause):
		return gridChargeBlocked{Reason: gridBlockedPeak, Until: &pause}
	}

	if want, _ := site.lmBatteryChargePower(); want <= 0 || site.circuitOrphan() || site.phasesMissing() {
		return gridChargeBlocked{Reason: gridBlockedSetup}
	}

	s := site.lms()

	s.mu.Lock()
	shed := s.batteryShedUntil
	s.mu.Unlock()

	res := gridChargeBlocked{Reason: gridBlockedCircuit}
	// charging through a setpoint knows no hold-off
	if !site.chargePowerControlled() && time.Now().Before(shed) {
		res.Until = &shed
	}
	return res
}
