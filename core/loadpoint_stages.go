package core

import (
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
)

// Custom extension: a heater switched in stages, evcc's StagedHeater with the
// additions of charger/staged-heater_lm.go. It switches calmly, its stages count with
// their whole current on a phase, and without a power sensor its power is an assumption,
// used by control, circuits and load management, but not counted in the home
// consumption, energy flow, history and sessions.

// stagedHeater is implemented by charger.StagedHeater
type stagedHeater interface {
	PowerEstimated() bool
	StageCurrents(phases int) (running, stage float64)
	StagePhaseCurrent() (float64, bool)
}

// stageUpDelay is how old the last change has to be before a higher stage
const stageUpDelay = time.Minute

// publishStages publishes if the charger switches in stages and if its power is assumed
func (lp *Loadpoint) publishStages() {
	lp.publish(keys.ChargerStages, lp.isStagesCharger())
	lp.publish(keys.ChargePowerEstimated, lp.powerEstimated())
}

// powerEstimated reports if the charge power is assumed rather than measured:
// the charger is its own meter and estimates. A loadpoint meter measures.
func (lp *Loadpoint) powerEstimated() bool {
	if lp.chargeMeter == nil {
		return false
	}
	c, ok := lp.chargeMeter.source.(stagedHeater)
	return ok && c.PowerEstimated()
}

// meteredPower returns the power for home consumption, energy and sessions: 0
// for an assumed power
func (lp *Loadpoint) meteredPower(power float64) float64 {
	if lp.powerEstimated() {
		return 0
	}
	return power
}

// publishChargePower publishes the measured charge power, an assumed one apart
func (lp *Loadpoint) publishChargePower(power float64) {
	var estimate float64
	if lp.powerEstimated() {
		power, estimate = 0, power
	}
	lp.publish(keys.ChargePower, power)
	lp.publish(keys.ChargePowerEstimate, estimate)
}

// holdStage keeps a heater in stages on the stages it runs while the pv surplus
// falls short of them, until the grid import has stayed at the disable threshold
// for the disable delay; a single stage is the disable timer's. The circuit limit
// in setLimit applies at once. Why: wiki fork/switch-and-stages.md, „Heizstab in Stufen (Abschnitt 4)“.
func (lp *Loadpoint) holdStage(target, sitePower, threshold, minCurrent float64) float64 {
	c, ok := lp.charger.(stagedHeater)
	if !ok {
		return target
	}

	running, _ := c.StageCurrents(lp.ActivePhases())
	if !lp.enabled || target+1e-6 >= running || running <= minCurrent+1e-6 {
		lp.stageTimer = time.Time{}
		return target
	}

	if sitePower < threshold {
		lp.stageTimer = time.Time{}
		return running
	}

	now, delay := lp.clock.Now(), lp.GetDisableDelay()
	if lp.stageTimer.IsZero() {
		lp.log.DEBUG.Printf("stages short of %.3gA: %.0fW >= %.0fW disable threshold, down in %v", running, sitePower, threshold, delay)
		lp.stageTimer = now
	}

	if now.Sub(lp.stageTimer) < delay {
		return running
	}

	lp.log.DEBUG.Println("stages down: disable delay elapsed")
	lp.stageTimer = time.Time{}

	return target
}

// delayStage keeps a running heater in stages on them until the last change is old
// enough for a higher one. Switching on from off and down is not held. Stages found
// running at the start of evcc stay, Prepare requests the minimum.
func (lp *Loadpoint) delayStage(current float64) float64 {
	c, ok := lp.charger.(stagedHeater)
	if !ok {
		return current
	}

	now := lp.clock.Now()
	running, stage := c.StageCurrents(lp.ActivePhases())
	up := current+1e-6 >= running+stage

	switch {
	case lp.enabled && running > 0 && current > 0 && lp.stageChanged.IsZero() && lp.GetStatus() == api.StatusNone: // Prepare
		lp.stageChanged = now
		lp.offeredCurrent = running // nothing to write
		return running

	case lp.enabled && running > 0 && up && now.Sub(lp.stageChanged) < stageUpDelay:
		return running

	case up || current < running-1e-6:
		lp.stageChanged = now
	}

	return current
}

// stagePhaseCurrent returns the current one stage of a heater draws on its phase,
// 0 unless the heater has one stage per phase
func (lp *Loadpoint) stagePhaseCurrent() float64 {
	if c, ok := lp.charger.(stagedHeater); ok {
		if current, ok := c.StagePhaseCurrent(); ok {
			return current
		}
	}
	return 0
}

// isStagesCharger reports if the charger switches a heater in stages: it reports
// a current of its own on purpose (0 after a failed switch or a start with stages
// running), so a mismatch to the offer is no logic error
func (lp *Loadpoint) isStagesCharger() bool {
	_, ok := lp.charger.(stagedHeater)
	return ok
}
