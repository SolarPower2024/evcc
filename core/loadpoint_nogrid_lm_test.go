package core

import (
	"testing"

	evbus "github.com/asaskevich/EventBus"
	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/util/grid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// prepareNoGrid makes lp ready for Update. Prepare resets the offer and the site.
func prepareNoGrid(t *testing.T, lp *Loadpoint) {
	t.Helper()

	lp.bus = evbus.New()
	lp.chargeMeter = newChargeMeter(&Null{})
	lp.chargeRater, lp.chargeTimer = &Null{}, &Null{}
	lp.progress = NewProgress(0, 10)
	lp.wakeUpTimer = NewTimer()
	lp.mode = api.ModeNow

	site, status, offered := lp.site, lp.status, lp.offeredCurrent
	attachListeners(t, lp)
	if site != nil {
		lp.site = site
	}
	lp.status, lp.offeredCurrent = status, offered
}

// noGridUpdate runs evcc's Update as the site does while the grid meter fails
func noGridUpdate(lp *Loadpoint) {
	lp.Update(nil, 0, nil, nil, false, false, 0, nil, nil, nil)
}

// TestNoGridStagesStepDown: without grid power evcc keeps running loads within their
// circuit through setLimit. A heater in stages steps down to what fits instead of
// going off, and does not step up again before the grid meter is back.
func TestNoGridStagesStepDown(t *testing.T) {
	lp, c, m := newStagesLoadpoint(t, "stagesnogrid")
	prepareNoGrid(t, lp)
	require.Equal(t, 9000.0, stagesCycle(t, lp, c, m, 0))

	cycle := func(base float64) float64 {
		lp.clock.(*clock.Mock).Add(stageUpDelay)
		lp.chargePower = stagesPower(t, c)
		m.power = base + lp.chargePower
		require.NoError(t, lp.circuit.Update(nil))
		noGridUpdate(lp)
		return stagesPower(t, c)
	}

	assert.Equal(t, 9000.0, cycle(0), "fits: keeps running")
	assert.Equal(t, 6000.0, cycle(4000), "two stages fit")
	assert.True(t, lp.enabled)
	assert.Equal(t, 6000.0, cycle(0), "no higher stage without grid power")
	assert.Equal(t, 0.0, cycle(7500), "no stage fits")
	assert.Equal(t, 0.0, cycle(0), "not started without grid power")
}

// TestNoGridPriority: the check evcc does without grid power goes through the
// priorities too, a running loadpoint gives way to the demand of a higher one.
func TestNoGridPriority(t *testing.T) {
	s := newIdleSetup(t, 14000, 2000)
	s.visit(s.high) // on without drawing, stands for its minimum

	s.meter.power = s.base + s.low.chargePower
	require.NoError(t, s.circuit.Update(nil))

	charger := s.low.charger.(*fakeCharger)
	charger.enabled, charger.current = true, 16
	prepareNoGrid(t, s.low)
	noGridUpdate(s.low)

	assert.True(t, s.low.enabled)
	assert.Equal(t, 11.0, s.low.offeredCurrent, "%.0f W are kept for the higher one", grid.CurrentToPower(6, 3))
}

// waitingCharger has a car connected that does not charge
type waitingCharger struct{ fakeCharger }

func (c *waitingCharger) Status() (api.ChargeStatus, error) { return api.StatusB, nil }

// TestNoGridOffKeepsNothing: a loadpoint that is off is not started without grid power, so
// a higher priority refused before does not take the power from a running one (hook in Update).
func TestNoGridOffKeepsNothing(t *testing.T) {
	s := newIdleSetup(t, 14000, 2000)
	s.high.charger = &waitingCharger{}
	s.visit(s.high)
	require.False(t, s.high.enabled, "refused, its demand is recorded")

	s.meter.power = s.base + s.low.chargePower
	require.NoError(t, s.circuit.Update(nil))

	charger := s.low.charger.(*fakeCharger)
	charger.enabled, charger.current = true, 16
	for _, lp := range []*Loadpoint{s.high, s.low} {
		prepareNoGrid(t, lp)
		noGridUpdate(lp)
	}

	assert.False(t, s.high.enabled, "not started")
	assert.Equal(t, 16.0, s.low.offeredCurrent, "keeps running")
}
