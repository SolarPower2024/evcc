package core

// Custom extension: why the fork's grid charging (soc-based or one-time) asks to charge
// and does not, shown on its cards on the battery page. Display only, derived after the
// decision of batteryGridChargeRequested and before evcc applies it.
// Why: wiki fork/grid-charging.md.

import (
	"time"

	"github.com/evcc-io/evcc/core/keys"
)

const (
	gridBlockedOptimizer = "optimizer" // the optimizer in automatic mode decides
	gridBlockedMeter     = "meter"     // no grid meter values, the demand is unknown
	gridBlockedSoc       = "soc"       // the battery soc has not been read for too long
	gridBlockedPeak      = "peak"      // a demand peak, without until while it lasts
	gridBlockedSetup     = "setup"     // the charge power is unknown, for the entity or evcc's circuit check
	gridBlockedCircuit   = "circuit"   // not enough power left on the circuit or below the peak limit
)

// gridChargeBlocked is what the ui gets, an empty reason when nothing is held back
type gridChargeBlocked struct {
	Soc    bool       `json:"soc"` // soc-based charging is held back, otherwise only the one-time charging
	Reason string     `json:"reason"`
	Until  *time.Time `json:"until"` // end of the hold-off, nil if unknown
}

// publishGridChargeBlocked publishes why the request of this cycle does not charge. One
// that passed the gate is still held by evcc's circuit check.
func (site *Site) publishGridChargeBlocked(soc, once, passed bool) {
	var res gridChargeBlocked
	if (soc || once) && (!passed || site.batteryChargeExceedsCircuit() || site.batteryChargeWaits()) {
		res = site.gridChargeBlockedBy()
		res.Soc = soc
	}
	site.publish(keys.BatteryGridChargeBlocked, res)
}

// gridChargeBlockedBy derives the reason in the order gridChargeGate checks
func (site *Site) gridChargeBlockedBy() gridChargeBlocked {
	if site.batterySocStale() {
		return gridChargeBlocked{Reason: gridBlockedSoc}
	}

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

	if site.lmGridChargeBlocked() {
		return gridChargeBlocked{Reason: gridBlockedSetup}
	}

	return gridChargeBlocked{Reason: gridBlockedCircuit}
}
