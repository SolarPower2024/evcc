package core

import (
	"net/http"
	"testing"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/peak"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	haRequest      = "select.request"
	haRequestPower = "number.request_power"
)

// newRequest is newOmni with the Marstek driven through the request of the
// Marstek-Steuerung: the request a select, the grid charge power a number, both as
// the integration offers them. Manual control, forced mode and the charge power of
// the manual way stay set up, they must stay untouched.
func newRequest(t *testing.T) (*scenario, *fakeHA) {
	t.Helper()

	sc, ha := newOmni(t)

	ha.mu.Lock()
	ha.states[haRequest] = &haEntity{"normal", map[string]any{"options": []string{"normal", "grid_charge", "hold"}}}
	ha.states[haRequestPower] = &haEntity{"0", map[string]any{"min": 0.0, "max": 20000.0, "step": 10.0}}
	ha.mu.Unlock()

	s := sc.site.peak()
	s.marstekControl = marstekControlRequest
	s.requestEntity = haRequest
	s.requestPowerEntity = haRequestPower
	require.NoError(t, sc.site.rebuildChargeSetter())

	return sc, ha
}

// requestCharging runs the first cycle of grid charging through the request: the power,
// then the request, then the peak shaving
func requestCharging(t *testing.T) (*scenario, *fakeHA) {
	t.Helper()

	sc, ha := newRequest(t)
	sc.site.lms().socChargeEnabled = true

	require.True(t, sc.cycle(20, 1000, 0))
	require.Equal(t, append([]string{
		"set_value " + haRequestPower + " 4000",
		"select_option " + haRequest + " grid_charge",
	}, protOn("30", "5000")...), ha.take())
	require.False(t, sc.site.peakOwned(), "no manual control")

	return sc, ha
}

// untouched asserts that the manual way was not used
func untouched(t *testing.T, ha *fakeHA) {
	t.Helper()

	assert.Equal(t, "off", ha.get(haSwitch), "no manual control")
	assert.Equal(t, "None", ha.get(haSelect), "no forced mode")
	assert.Equal(t, "0", ha.get(haChargeNum), "no charge power of the manual way")
}

// TestOmniRequestGridCharge verifies grid charging through the request: power, then
// grid_charge; written once; at the end normal, then the power 0
func TestOmniRequestGridCharge(t *testing.T) {
	sc, ha := requestCharging(t)
	untouched(t, ha)

	for range 3 {
		sc.cycle(20, 1000, 0)
	}
	assert.Empty(t, ha.take(), "written once while Home Assistant shows it")

	require.False(t, sc.cycle(90, 1000, 0))
	assert.Equal(t, []string{
		"select_option " + haRequest + " normal",
		"set_value " + haRequestPower + " 0",
	}, withoutProt(ha.take()))
	untouched(t, ha)
}

// TestOmniRequestHold verifies a hold of evcc's battery mode as the request hold, and
// back to normal
func TestOmniRequestHold(t *testing.T) {
	sc, ha := newRequest(t)
	sc.site.lms().socChargeEnabled = false
	sc.cycle(50, 1000, 0)
	ha.take()

	for _, m := range []api.BatteryMode{api.BatteryHoldDischarge, api.BatteryHoldCharge} {
		sc.site.SetBatteryMode(m)
		sc.site.applyOmni()
		assert.Equal(t, []string{"select_option " + haRequest + " hold"}, ha.take(), m.String())

		sc.site.SetBatteryMode(api.BatteryNormal)
		sc.site.applyOmni()
		assert.Equal(t, []string{"select_option " + haRequest + " normal"}, ha.take(), m.String())
	}
	untouched(t, ha)
}

// TestOmniRequestOptimizerHoldKeepsThreshold verifies that the optimizer's hold goes
// through the request: the threshold stays the reserve, nothing is kept to restore
func TestOmniRequestOptimizerHoldKeepsThreshold(t *testing.T) {
	freshSettings(t)
	sc, ha := newRequest(t)
	holdOptimizer(t, sc.site)
	enableAutomatic(t)
	sc.suggest(api.BatteryHoldDischarge.String())
	ha.set(haProtSoc, "30")

	sc.cycle(50, 3000, 0)
	assert.Equal(t, "hold", ha.get(haRequest))
	assert.Equal(t, "30", ha.get(haProtSoc), "no threshold of 100 %")
	assert.Equal(t, "on", ha.get(haProtSwitch))
	assert.Zero(t, sc.site.peak().holdSoc)

	sc.suggest(api.BatteryNormal.String())
	sc.cycle(50, 3000, 0)
	assert.Equal(t, "normal", ha.get(haRequest))
	assert.Equal(t, "30", ha.get(haProtSoc))
}

// TestOmniRequestSignOfLife verifies the limit as sign of life of evcc, as for BYD: once
// per quarter hour, also with the same value and without peak shaving. The manual way
// has none, see TestBydMarstekWithoutPeakShavingWritesNothing.
func TestOmniRequestSignOfLife(t *testing.T) {
	sc, ha := newRequest(t)
	sc.site.lms().socChargeEnabled = false
	clk := mockClock(sc)

	sc.cycle(25, 8000, 0)
	assert.Equal(t, protOn("30", "5000"), ha.take())

	clk.Add(14 * time.Minute)
	sc.site.updateBatteryModePeakAware(false, false, sc.rate)
	assert.Empty(t, ha.take())

	clk.Add(time.Minute)
	sc.site.updateBatteryModePeakAware(false, false, sc.rate)
	assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())

	// without peak shaving as well, the switch goes off
	require.NoError(t, sc.site.SetPeakShaving(false))
	assert.Equal(t, []string{"turn_off " + haProtSwitch}, ha.take())
	clk.Add(peak.Window)
	sc.site.applyOmni()
	assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())
	sc.site.applyOmni()
	assert.Empty(t, ha.take())
}

// TestOmniRequestBeforeLimit verifies the order: a request left from before a restart is
// set back before the sign of life lets it act
func TestOmniRequestBeforeLimit(t *testing.T) {
	sc, ha := newRequest(t)
	sc.site.lms().socChargeEnabled = false
	ha.set(haRequest, "grid_charge")
	ha.set(haRequestPower, "3000")

	sc.cycle(50, 1000, 0)
	assert.Equal(t, append([]string{
		"select_option " + haRequest + " normal",
		"set_value " + haRequestPower + " 0",
	}, protOn("30", "5000")...), ha.take(), "the limit after the request")
}

// TestOmniRequestFailedNoSignOfLife verifies that no limit is written while the request
// cannot be set: the sign of life would keep an old grid_charge acting
func TestOmniRequestFailedNoSignOfLife(t *testing.T) {
	sc, ha := requestCharging(t)
	clk := mockClock(sc)
	ha.fail["select/select_option"] = http.StatusInternalServerError

	// charging ends, normal fails; the next quarter hour writes no limit
	clk.Add(peak.Window)
	sc.cycle(90, 1000, 0)
	assert.Equal(t, []string{"select_option " + haRequest + " normal"}, ha.take())
	assert.Equal(t, "grid_charge", ha.get(haRequest))

	// back: normal, power 0, then the limit again
	delete(ha.fail, "select/select_option")
	sc.cycle(90, 1000, 0)
	assert.Equal(t, []string{
		"select_option " + haRequest + " normal",
		"set_value " + haRequestPower + " 0",
		"set_value " + haProtLimit + " 5000",
	}, ha.take())
}

// TestOmniRequestShutdownFails verifies that a failed hand back at shutdown writes no
// limit, which would renew the sign of life
func TestOmniRequestShutdownFails(t *testing.T) {
	sc, ha := requestCharging(t)
	ha.set(haProtLimit, "6700")
	ha.fail["select/select_option"] = http.StatusInternalServerError

	sc.site.releasePeakOnShutdown()
	assert.Equal(t, []string{"select_option " + haRequest + " normal"}, ha.take())
	assert.Equal(t, "6700", ha.get(haProtLimit))
}

// TestOmniRequestWithoutEntity verifies that grid charging without the request entity
// sends nothing and warns once; the manual way is not taken instead
func TestOmniRequestWithoutEntity(t *testing.T) {
	sc, ha := newRequest(t)
	sc.site.lms().socChargeEnabled = true
	sc.site.peak().requestEntity = ""

	sc.cycle(20, 1000, 0)
	sc.cycle(20, 1000, 0)
	assert.Empty(t, withoutProt(ha.take()))
	assert.True(t, sc.site.peak().omniWarned)
	untouched(t, ha)
}

// TestOmniRequestSwitchControl verifies the hand over between the two ways: to the request
// the manual control is released, back the request is set to normal and the power to 0
func TestOmniRequestSwitchControl(t *testing.T) {
	t.Run("manual to request", func(t *testing.T) {
		sc, ha := charging(t)
		ha.mu.Lock()
		ha.states[haRequest] = &haEntity{"normal", map[string]any{"options": []string{"normal", "grid_charge", "hold"}}}
		ha.states[haRequestPower] = &haEntity{"0", map[string]any{"min": 0.0, "max": 20000.0, "step": 10.0}}
		ha.mu.Unlock()
		s := sc.site.peak()
		s.requestEntity, s.requestPowerEntity = haRequest, haRequestPower

		require.NoError(t, sc.site.SetPeakShavingMarstekControl(marstekControlRequest))
		assert.Equal(t, []string{"set_value " + haChargeNum + " 0", "turn_off " + haSwitch}, ha.take())
		assert.False(t, sc.site.peakOwned())
		assert.Equal(t, marstekControlRequest, sc.site.GetPeakShavingMarstekControl())

		v, err := settings.String(keys.PeakShavingMarstekControl)
		require.NoError(t, err)
		assert.Equal(t, marstekControlRequest, v)

		sc.cycle(20, 1000, 0)
		assert.Equal(t, []string{
			"set_value " + haRequestPower + " 4000",
			"select_option " + haRequest + " grid_charge",
		}, withoutProt(ha.take()))
		assert.Equal(t, "off", ha.get(haSwitch))
		assert.Equal(t, "0", ha.get(haChargeNum))
	})

	t.Run("a raised threshold goes back", func(t *testing.T) {
		sc, ha := newOmni(t)
		ha.mu.Lock()
		ha.states[haRequest] = &haEntity{"normal", map[string]any{"options": []string{"normal", "grid_charge", "hold"}}}
		ha.mu.Unlock()
		s := sc.site.peak()
		s.holdSoc = 30
		ha.set(haProtSoc, "100")

		require.NoError(t, sc.site.SetPeakShavingMarstekControl(marstekControlRequest))
		assert.Equal(t, "30", ha.get(haProtSoc))
		assert.Zero(t, s.holdSoc)
	})

	t.Run("request to manual", func(t *testing.T) {
		sc, ha := requestCharging(t)

		require.NoError(t, sc.site.SetPeakShavingMarstekControl(marstekControlManual))
		assert.Equal(t, []string{
			"select_option " + haRequest + " normal",
			"set_value " + haRequestPower + " 0",
		}, ha.take())

		sc.cycle(20, 1000, 0)
		assert.Equal(t, []string{
			"turn_on " + haSwitch,
			"select_option " + haSelect + " Charge",
			"set_value " + haChargeNum + " 4000",
		}, withoutProt(ha.take()))
		assert.Equal(t, "normal", ha.get(haRequest))
	})

	t.Run("refused when not handed back", func(t *testing.T) {
		sc, ha := requestCharging(t)
		ha.fail["select/select_option"] = http.StatusInternalServerError

		require.ErrorIs(t, sc.site.SetPeakShavingMarstekControl(marstekControlManual), errHandBack)
		assert.Equal(t, marstekControlRequest, sc.site.GetPeakShavingMarstekControl())
	})

	t.Run("unknown", func(t *testing.T) {
		sc, _ := newRequest(t)
		assert.Error(t, sc.site.SetPeakShavingMarstekControl("auto"))
	})
}

// TestOmniRequestTypeChange verifies that a change of the battery type sets the request
// back and the charge output to the entity of the type
func TestOmniRequestTypeChange(t *testing.T) {
	sc, ha := requestCharging(t)

	require.NoError(t, sc.site.SetPeakShavingBatteryType(batteryTypeBYD))
	assert.Equal(t, []string{
		"select_option " + haRequest + " normal",
		"set_value " + haRequestPower + " 0",
		"turn_off " + haProtSwitch,
	}, ha.take())

	sc.cycle(20, 1000, 0)
	assert.Equal(t, []string{"set_value " + haChargeNum + " 4000"}, withoutProt(ha.take()), "BYD charges with its own entity")
}

// TestOmniRequestShutdown verifies the hand back when evcc stops: normal and power 0,
// Omnibattery's peak shaving stays on with the peak limit
func TestOmniRequestShutdown(t *testing.T) {
	sc, ha := requestCharging(t)

	sc.site.releasePeakOnShutdown()
	assert.Equal(t, []string{
		"select_option " + haRequest + " normal",
		"set_value " + haRequestPower + " 0",
	}, ha.take())
	assert.Equal(t, "on", ha.get(haProtSwitch))
	untouched(t, ha)
}

// TestOmniRequestEntityChecks verifies the checks of the two entities and the hand back
// of a replaced one
func TestOmniRequestEntityChecks(t *testing.T) {
	sc, ha := requestCharging(t)

	ha.mu.Lock()
	ha.states["select.other"] = &haEntity{"normal", map[string]any{"options": []string{"normal", "hold"}}}
	ha.states["select.new"] = &haEntity{"normal", map[string]any{"options": []string{"hold", "grid_charge", "normal", "more"}}}
	ha.mu.Unlock()

	assert.Error(t, sc.site.SetPeakShavingRequestEntity("number.request"))
	assert.ErrorContains(t, sc.site.SetPeakShavingRequestEntity("select.other"), "normal, grid_charge, hold")
	assert.Error(t, sc.site.SetPeakShavingRequestEntity("select.missing"))
	assert.Error(t, sc.site.SetPeakShavingRequestPowerEntity("select.power"))
	assert.Equal(t, haRequest, sc.site.GetPeakShavingRequestEntity())
	assert.Empty(t, ha.take())

	// replaced: the old one is set back first
	require.NoError(t, sc.site.SetPeakShavingRequestEntity("select.new"))
	assert.Equal(t, []string{
		"select_option " + haRequest + " normal",
		"set_value " + haRequestPower + " 0",
	}, ha.take())

	v, err := settings.String(keys.PeakShavingRequestEntity)
	require.NoError(t, err)
	assert.Equal(t, "select.new", v)

	// the power entity removed: grid charging sends nothing
	require.NoError(t, sc.site.SetPeakShavingRequestPowerEntity(""))
	ha.take()
	assert.False(t, sc.site.chargePowerControlled())
}

// TestPeakWindowHAWritesExactly verifies that with the window measured in Home Assistant
// the peak limit is written exactly, also a small rise without demand, for both battery
// types; evcc's own window keeps the rule
func TestPeakWindowHAWritesExactly(t *testing.T) {
	for _, typ := range []string{batteryTypeMarstek, batteryTypeBYD} {
		t.Run(typ, func(t *testing.T) {
			sc, ha := newOmni(t)
			if typ == batteryTypeBYD {
				sc, ha = newByd(t)
			}
			sc.site.lms().socChargeEnabled = false
			require.NoError(t, sc.site.SetPeakShavingWindowSource(peakWindowHA))

			sc.cycle(50, 1000, 0)
			ha.take()

			ha.set(haProtLimit, "4900")
			sc.cycle(50, 1000, 0)
			assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())

			// evcc's window: the small rise without demand stays unwritten
			require.NoError(t, sc.site.SetPeakShavingWindowSource(peakWindowEvcc))
			ha.set(haProtLimit, "4900")
			sc.cycle(50, 1000, 0)
			assert.Empty(t, ha.take())
		})
	}
}
