package core

import (
	"testing"

	"github.com/evcc-io/evcc/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// externalControl makes peak shaving count as set up, against a fake Home Assistant
func externalControl(s *peakState) {
	s.protSwitch, s.protLimit, s.protSoc = haProtSwitch, haProtLimit, haProtSoc
	s.conn = fakeConnection(newFakeHA())
}

// newByd is newOmni with the battery type BYD, set up as the integration evcc Peak
// Fronius offers it: the limit shows 0 until evcc writes it, in steps of 1 W.
func newByd(t *testing.T) (*scenario, *fakeHA) {
	t.Helper()

	sc, ha := newOmni(t)

	ha.mu.Lock()
	ha.states[haProtLimit] = &haEntity{"0", map[string]any{"min": 0.0, "max": 100000.0, "step": 1.0}}
	ha.states[haProtSoc] = &haEntity{"20", map[string]any{"min": 5.0, "max": 100.0, "step": 1.0}}
	ha.mu.Unlock()

	s := sc.site.peak()
	s.batteryType = batteryTypeBYD

	return sc, ha
}

// TestBydLimitSignOfLife verifies the limit as sign of life of evcc: never below
// 100 W, as 0 means expired, and written again when the integration shows 0
func TestBydLimitSignOfLife(t *testing.T) {
	sc, ha := newByd(t)
	sc.site.lms().socChargeEnabled = false

	sc.cycle(25, 8000, 0)
	ha.take()

	// the quarter hour began: the integration shows 0, evcc writes the same limit again
	ha.set(haProtLimit, "0")
	sc.cycle(25, 8000, 0)
	assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())

	// a small limit is lifted to the minimum, and written again at 0 although it
	// is within the rise that is not written
	s := sc.site.peak()
	s.mu.Lock()
	s.window.Allowed = 40
	s.mu.Unlock()
	sc.site.updateBatteryModePeakAware(false, false, sc.rate)
	assert.Equal(t, []string{"set_value " + haProtLimit + " 100"}, ha.take())

	ha.set(haProtLimit, "0")
	sc.site.updateBatteryModePeakAware(false, false, sc.rate)
	assert.Equal(t, []string{"set_value " + haProtLimit + " 100"}, ha.take())

	sc.site.updateBatteryModePeakAware(false, false, sc.rate)
	assert.Empty(t, ha.take())
}

// TestBydLimitEntityChange: a new limit entity gets the sign of life at once, not only
// with the next quarter hour, also when it shows a limit that would not be written
func TestBydLimitEntityChange(t *testing.T) {
	sc, ha := newByd(t)
	sc.cycle(50, 1000, 0)
	ha.take()

	ha.mu.Lock()
	ha.states["number.other_limit"] = &haEntity{"4800", map[string]any{"min": 0.0, "max": 20000.0, "step": 1.0}}
	ha.mu.Unlock()

	require.NoError(t, sc.site.SetPeakShavingProtLimit("number.other_limit"))
	sc.cycle(50, 1000, 0)
	assert.Equal(t, []string{"set_value number.other_limit 5000"}, ha.take())
}

// TestBydLimitWithoutLimit: without a limit the integration keeps getting evcc's sign of
// life: holding and grid charging do not depend on the limit
func TestBydLimitWithoutLimit(t *testing.T) {
	sc, ha := newByd(t)
	sc.site.lms().socChargeEnabled = false
	require.NoError(t, sc.site.SetPeakShaving(false))
	require.NoError(t, sc.site.SetGridPeakBaseline(0))
	sc.site.updatePeakLimit()
	ha.take()

	ha.set(haProtLimit, "0")
	sc.cycle(50, 1000, 0)
	assert.Equal(t, []string{"set_value " + haProtLimit + " 100"}, ha.take())
}

// TestBydLimitWithoutPeakShaving verifies that evcc goes on writing the limit
// without peak shaving, whatever the battery mode: the integration takes evcc as
// gone otherwise. Rules as before: at least 100 W, again at 0, no small rise.
func TestBydLimitWithoutPeakShaving(t *testing.T) {
	sc, ha := newByd(t)
	sc.site.lms().socChargeEnabled = false
	ha.take()

	// peak shaving off, battery mode normal: the limit is there all the same
	require.NoError(t, sc.site.SetPeakShaving(false))
	assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())
	assert.Equal(t, "off", ha.get(haProtSwitch), "no switch, no threshold")

	sc.cycle(50, 1000, 0)
	assert.Empty(t, ha.take(), "written once while the entity shows it")

	// the quarter hour began
	ha.set(haProtLimit, "0")
	sc.cycle(50, 1000, 0)
	assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())

	// in any battery mode
	for _, m := range []api.BatteryMode{api.BatteryHoldDischarge, api.BatteryCharge} {
		sc.site.SetBatteryMode(m)
		ha.set(haProtLimit, "0")
		sc.site.applyOmni()
		assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take(), m.String())
	}

	// without a limit entity or a battery there is nothing to write
	s := sc.site.peak()
	ha.set(haProtLimit, "0")
	s.protLimit = ""
	sc.site.applyOmni()
	assert.Empty(t, ha.take())
	s.protLimit = haProtLimit
	sc.site.batteryMeters = nil
	sc.site.applyOmni()
	assert.Empty(t, ha.take())
}
