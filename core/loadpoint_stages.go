package core

import (
	"time"

	"github.com/evcc-io/evcc/core/keys"
)

// Custom extension: tells the ui that the charger switches a heater in stages,
// see charger/switchstages.go. Without a power sensor its power is an assumption,
// used by control, circuits and load management, but not counted in the home
// consumption, energy flow, history and sessions.

// stagedCharger is implemented by charger.SwitchStages
type stagedCharger interface {
	Stages() int
}

// powerEstimator is implemented by charger.SwitchStages
type powerEstimator interface {
	PowerEstimated() bool
}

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
	pe, ok := lp.chargeMeter.source.(powerEstimator)
	return ok && pe.PowerEstimated()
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

// stageRunner is implemented by charger.SwitchStages
type stageRunner interface {
	RunningCurrent(phases int) float64
}

// holdStage keeps a heater in stages on the stages it runs while the pv surplus
// falls short of them, until the grid import has stayed at the disable threshold
// for the disable delay; a single stage is the disable timer's. The circuit limit
// in setLimit applies at once. Why: wiki fork/switch-and-stages.md, „Heizstab in Stufen (Abschnitt 4)“.
func (lp *Loadpoint) holdStage(target, sitePower, threshold, minCurrent float64) float64 {
	c, ok := lp.charger.(stageRunner)
	if !ok {
		return target
	}

	running := c.RunningCurrent(lp.ActivePhases())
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

// stagePhaser is implemented by charger.SwitchStages
type stagePhaser interface {
	StagePhaseCurrent() (float64, bool)
}

// stagePhaseCurrent returns the current one stage of a heater draws on its phase,
// 0 unless the heater has one stage per phase
func (lp *Loadpoint) stagePhaseCurrent() float64 {
	if c, ok := lp.charger.(stagePhaser); ok {
		if current, ok := c.StagePhaseCurrent(); ok {
			return current
		}
	}
	return 0
}

// isStagesCharger reports if the charger switches a heater in stages: it reports
// a current of its own on purpose (it adopts running stages after a restart and
// keeps what a failed switch left), so a mismatch to the offer is no logic error
func (lp *Loadpoint) isStagesCharger() bool {
	_, ok := lp.charger.(stagedCharger)
	return ok
}
