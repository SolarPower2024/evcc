package core

import (
	"testing"
	"time"

	evbus "github.com/asaskevich/EventBus"
	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/loadpoint"
	"github.com/evcc-io/evcc/core/settings"
	"github.com/evcc-io/evcc/messenger"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/grid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// phaseCurrentsLoadpoint returns a charging 1p3p loadpoint with 8-16A on 3p
// and the given 1p limits
func phaseCurrentsLoadpoint(t *testing.T, phases int, min1p, max1p float64) *Loadpoint {
	t.Helper()
	ctrl := gomock.NewController(t)

	plainCharger := api.NewMockCharger(ctrl)
	plainCharger.EXPECT().Enabled().Return(true, nil).AnyTimes()
	plainCharger.EXPECT().Enable(gomock.Any()).Return(nil).AnyTimes()
	plainCharger.EXPECT().MaxCurrent(gomock.Any()).Return(nil).AnyTimes()

	phaseCharger := api.NewMockPhaseSwitcher(ctrl)
	phaseCharger.EXPECT().Phases1p3p(gomock.Any()).Return(nil).AnyTimes()

	return &Loadpoint{
		log:                 util.NewLogger("foo"),
		bus:                 evbus.New(),
		clock:               clock.NewMock(),
		chargeMeter:         newChargeMeter(&Null{}),
		chargeRater:         &Null{},
		chargeTimer:         &Null{},
		progress:            NewProgress(0, 10),
		wakeUpTimer:         NewTimer(),
		mode:                api.ModePV,
		minCurrent:          8,
		maxCurrent:          16,
		phaseSwitchSettings: phaseSwitchSettings{minCurrent1p: min1p, maxCurrent1p: max1p},
		phases:              phases,
		measuredPhases:      phases,
		enabled:             true,
		solarShare:          1,
		status:              api.StatusC,
		charger: struct {
			*api.MockCharger
			*api.MockPhaseSwitcher
		}{plainCharger, phaseCharger},
	}
}

func TestEffectiveCurrent1p(t *testing.T) {
	lp := phaseCurrentsLoadpoint(t, 1, 6, 20)

	assert.Equal(t, 6.0, lp.effectiveMinCurrentFor(1), "1p min")
	assert.Equal(t, 20.0, lp.effectiveMaxCurrentFor(1), "1p max")
	assert.Equal(t, 8.0, lp.effectiveMinCurrentFor(3), "3p min")
	assert.Equal(t, 16.0, lp.effectiveMaxCurrentFor(3), "3p max")

	// the active phases decide
	assert.Equal(t, 6.0, lp.effectiveMinCurrent())
	assert.Equal(t, 20.0, lp.effectiveMaxCurrent())
	lp.phases, lp.measuredPhases = 3, 3
	assert.Equal(t, 8.0, lp.effectiveMinCurrent())
	assert.Equal(t, 16.0, lp.effectiveMaxCurrent())

	// min power from the 1p limit, max power from the 3p limit
	lp.phases, lp.measuredPhases = 0, 0
	assert.Equal(t, 230*6.0, lp.EffectiveMinPower(), "min power")
	assert.Equal(t, 3*230*16.0, lp.EffectiveMaxPower(), "max power")

	// unset 1p values fall back to the regular range
	lp.minCurrent1p, lp.maxCurrent1p = 0, 0
	assert.Equal(t, 8.0, lp.effectiveMinCurrentFor(1))
	assert.Equal(t, 16.0, lp.effectiveMaxCurrentFor(1))
}

// A min or max current changed after the 1p values is not checked against them:
// on 1p the 1p max wins rather than min exceeding max, which setLimit rejects.
func TestCurrents1pMinAboveMax(t *testing.T) {
	// 1p max 10A, 1p min unset: the regular min of 12A would exceed it
	lp := phaseCurrentsLoadpoint(t, 1, 0, 10)
	lp.minCurrent = 12

	assert.Equal(t, 10.0, lp.effectiveMinCurrentFor(1))
	assert.Equal(t, 10.0, lp.effectiveMaxCurrentFor(1))
	assert.True(t, lp.currents1pConflict.Load())
	assert.NoError(t, lp.setLimit(10), "no invalid config")

	// 1p min 12A, 1p max unset: the regular max lowered to 10A
	lp = phaseCurrentsLoadpoint(t, 1, 12, 0)
	lp.maxCurrent = 10
	assert.Equal(t, 10.0, lp.effectiveMinCurrentFor(1))

	// 3p is not affected
	assert.Equal(t, 8.0, lp.effectiveMinCurrentFor(3))

	// resolved again
	lp.maxCurrent = 16
	assert.Equal(t, 12.0, lp.effectiveMinCurrentFor(1))
	assert.False(t, lp.currents1pConflict.Load())
}

func TestCurrents1pIgnoredWithoutPhaseSwitching(t *testing.T) {
	// a fixed phase charger: the regular limits already are its 1p limits
	lp := phaseCurrentsLoadpoint(t, 1, 6, 20)
	lp.charger = api.NewMockCharger(gomock.NewController(t))

	assert.Equal(t, 8.0, lp.effectiveMinCurrentFor(1))
	assert.Equal(t, 16.0, lp.effectiveMaxCurrentFor(1))
}

func TestPvScalePhasesCurrents1p(t *testing.T) {
	// 3p: 8-16A, 1p: 6-20A unless set otherwise
	for _, tc := range []struct {
		desc         string
		phases       int
		min1p, max1p float64
		available    float64 // W
		want         int
	}{
		// scaling up needs the 1p maximum exhausted and the 3p minimum reached
		{"1p: 20A on 1p, 1p max not exceeded", 1, 6, 20, 4600, 0},
		{"1p: 22A on 1p, but only 7.3A on 3p", 1, 6, 20, 5060, 0},
		{"1p: 8.1A on 3p reaches the 3p min", 1, 6, 20, 5600, 3},
		{"1p: no 1p values, 16A max exceeded, 7.3A on 3p", 1, 0, 0, 5060, 0},
		{"1p: no 1p values, 8.1A on 3p", 1, 0, 0, 5600, 3},
		{"1p: 1p max 25A not exceeded at 24.3A", 1, 6, 25, 5600, 0},

		// scaling down below the 3p minimum, if 1p is sustainable
		{"3p: 8.1A stays", 3, 6, 20, 5600, 0},
		{"3p: 7.8A below the 3p min, 23.5A on 1p", 3, 6, 20, 5400, 1},
		{"3p: 2kW, 8.7A on 1p reaches the 1p min of 6A", 3, 6, 20, 2000, 1},
		{"3p: 2kW, 8.7A on 1p below a 1p min of 10A: disable instead", 3, 10, 20, 2000, 0},
		{"3p: 1.5kW, no 1p values: 6.5A below the regular 8A", 3, 0, 0, 1500, 0},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			lp := phaseCurrentsLoadpoint(t, tc.phases, tc.min1p, tc.max1p)

			// charging at the minimum of the active phases, the rest is grid
			// export (negative) or import (positive)
			lp.chargePower = grid.CurrentToPower(lp.effectiveMinCurrent(), tc.phases)
			sitePower := lp.chargePower - tc.available

			// as pvMaxCurrent passes them: the limits of the active phases
			got := lp.pvScalePhases(sitePower, 0, lp.effectiveMinCurrent(), lp.effectiveMaxCurrent(), true)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestScalePhasesUpMinCurrent1p: before scaling up, evcc drops to the min
// current; with 1p values the 3p minimum (8A) if it is above the 1p one, else
// the 1p minimum as evcc (setLimit refuses less than the active minimum)
func TestScalePhasesUpMinCurrent1p(t *testing.T) {
	for min1p, want := range map[float64]float64{6: 8, 10: 10} {
		lp := phaseCurrentsLoadpoint(t, 1, min1p, 20)
		lp.offeredCurrent = 20

		require.NoError(t, lp.scalePhases(3))
		assert.Equal(t, 3, lp.GetPhases())
		assert.Equal(t, want, lp.offeredCurrent, "1p min %.0fA", min1p)
	}
}

func TestSetCurrents1p(t *testing.T) {
	store := settings.NewMemorySettings()
	lp := NewLoadpoint(util.NewLogger("foo"), store)
	lp.minCurrent, lp.maxCurrent = 8, 16

	require.NoError(t, lp.SetCurrents1p(6, 20))
	minCurrent, maxCurrent := lp.GetCurrents1p()
	assert.Equal(t, 6.0, minCurrent)
	assert.Equal(t, 20.0, maxCurrent)

	assert.Error(t, lp.SetCurrents1p(-1, 20), "negative")
	assert.Error(t, lp.SetCurrents1p(21, 20), "min above max")

	// restored from the settings into a fresh loadpoint
	restored := NewLoadpoint(util.NewLogger("bar"), store)
	restored.restorePhaseSwitch()
	minCurrent, maxCurrent = restored.GetCurrents1p()
	assert.Equal(t, 6.0, minCurrent, "restored")
	assert.Equal(t, 20.0, maxCurrent, "restored")

	// only the 1p pair is checked: a value against the regular limit it falls back to is
	// accepted, the runtime resolves it (TestCurrents1pMinAboveMax)
	assert.NoError(t, lp.SetCurrents1p(18, 0), "min above the regular max it falls back to")
	assert.NoError(t, lp.SetCurrents1p(0, 7), "max below the regular min it falls back to")

	require.NoError(t, lp.SetCurrents1p(0, 0), "unset")
	minCurrent, maxCurrent = lp.GetCurrents1p()
	assert.Zero(t, minCurrent)
	assert.Zero(t, maxCurrent)
}

// TestCurrents1pConfig pins the config round trip: the ui sends and reads the
// 1p values with the regular dynamic config, applied after min and max current
func TestCurrents1pConfig(t *testing.T) {
	lp := phaseCurrentsLoadpoint(t, 3, 0, 0)
	lp.settings = settings.NewMemorySettings()
	lp.minCurrent = 6

	dynamic, _, err := loadpoint.SplitConfig(map[string]any{
		"title": "Wallbox", "defaultMode": "pv", "minCurrent": 8, "maxCurrent": 16,
		"minCurrent1p": 6, "maxCurrent1p": 20,
	})
	require.NoError(t, err)
	require.NoError(t, dynamic.Apply(lp))

	assert.Equal(t, 8.0, lp.GetMinCurrent())
	assert.Equal(t, loadpoint.PhaseSwitchConfig{MinCurrent1p: 6, MaxCurrent1p: 20}, loadpoint.PhaseSwitchConfigOf(lp))
}

// TestCurrents1pApplyAtStart pins that a regular min or max current changed after the
// 1p values were set does not stop the start (Apply failed with a DeviceError, evcc
// restarted without control): the 1p values are only checked against each other
func TestCurrents1pApplyAtStart(t *testing.T) {
	for _, tc := range []struct {
		desc                   string
		min, max, min1p, max1p float64
		wantErr                bool
	}{
		{"only 1p min above the regular max", 8, 10, 12, 0, false},
		{"only 1p max below the regular min", 8, 16, 0, 6, false},
		{"both 1p values, 1p min above the regular max", 8, 10, 12, 18, false},
		{"1p min above 1p max", 8, 16, 12, 10, true},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			lp := phaseCurrentsLoadpoint(t, 3, 0, 0)
			lp.settings = settings.NewMemorySettings()

			dynamic, _, err := loadpoint.SplitConfig(map[string]any{
				"title": "Wallbox", "defaultMode": "pv", "minCurrent": tc.min, "maxCurrent": tc.max,
				"minCurrent1p": tc.min1p, "maxCurrent1p": tc.max1p,
			})
			require.NoError(t, err)

			if tc.wantErr {
				assert.Error(t, dynamic.Apply(lp))
				return
			}

			require.NoError(t, dynamic.Apply(lp))
			assert.Equal(t, tc.min, lp.GetMinCurrent())
			assert.Equal(t, tc.max, lp.GetMaxCurrent())
			min1p, max1p := lp.GetCurrents1p()
			assert.Equal(t, tc.min1p, min1p)
			assert.Equal(t, tc.max1p, max1p)
		})
	}
}

// TestCurrents1pInertWhenUnused pins that without 1p values the regular limits
// apply exactly as upstream, without looking at the phases
func TestCurrents1pInertWhenUnused(t *testing.T) {
	lp := phaseCurrentsLoadpoint(t, 1, 0, 0)

	// a vehicle without expectations: any phase lookup would fail the test
	lp.vehicle = api.NewMockVehicle(gomock.NewController(t))
	lp.vehicle.(*api.MockVehicle).EXPECT().OnIdentified().Return(api.ActionConfig{}).AnyTimes()

	assert.Equal(t, 8.0, lp.effectiveMinCurrent())
	assert.Equal(t, 16.0, lp.effectiveMaxCurrent())
}

func TestPhaseScaleDelay(t *testing.T) {
	lp := phaseCurrentsLoadpoint(t, 1, 0, 0)
	lp.Enable.Delay, lp.Disable.Delay = time.Minute, 3*time.Minute

	// unset: enable delay up, disable delay down, as upstream
	assert.Equal(t, time.Minute, lp.phaseScaleDelay(3))
	assert.Equal(t, 3*time.Minute, lp.phaseScaleDelay(1))

	lp.phaseScale3pDelay, lp.phaseScale1pDelay = 5*time.Minute, 4*time.Minute
	assert.Equal(t, 5*time.Minute, lp.phaseScaleDelay(3))
	assert.Equal(t, 4*time.Minute, lp.phaseScaleDelay(1))

	// 1p not sustainable: evcc disables instead of switching, after the disable delay
	assert.Equal(t, 4*time.Minute, lp.phaseScaleDelay1p(false))
	assert.Equal(t, 3*time.Minute, lp.phaseScaleDelay1p(true))
}

func TestPvScalePhasesDelays(t *testing.T) {
	// 3p 8-16A, 1p 6-17A: up from 5.5 kW after the phase delay of 5 minutes,
	// not after the enable delay of 1 minute; down below 5.5 kW after 4 minutes
	lp := phaseCurrentsLoadpoint(t, 1, 6, 17)
	lp.Enable.Delay, lp.Disable.Delay = time.Minute, time.Minute
	lp.phaseScale3pDelay, lp.phaseScale1pDelay = 5*time.Minute, 4*time.Minute
	clk := lp.clock.(*clock.Mock)

	scale := func(available float64) int {
		t.Helper()
		lp.chargePower = grid.CurrentToPower(lp.effectiveMinCurrent(), lp.ActivePhases())
		return lp.pvScalePhases(lp.chargePower-available, 0, lp.effectiveMinCurrent(), lp.effectiveMaxCurrent(), true)
	}

	assert.Equal(t, 0, scale(6000), "timer starts")
	clk.Add(time.Minute)
	assert.Equal(t, 0, scale(6000), "enable delay passed, phase delay not")
	clk.Add(3 * time.Minute)
	assert.Equal(t, 0, scale(6000), "4 minutes")

	// a dip below the threshold restarts the wait
	assert.Equal(t, 0, scale(5000))
	clk.Add(2 * time.Minute)
	assert.Equal(t, 0, scale(6000), "timer restarted")
	clk.Add(4 * time.Minute)
	assert.Equal(t, 0, scale(6000), "4 minutes after the restart")
	clk.Add(time.Minute)
	assert.Equal(t, 3, scale(6000), "5 minutes after the restart")

	// down after its own delay, the settle time after the switch has passed
	lp.phases, lp.measuredPhases = 3, 3
	lp.phasesSwitched = clk.Now().Add(-2 * time.Minute)
	assert.Equal(t, 0, scale(5300), "timer starts")
	clk.Add(3 * time.Minute)
	assert.Equal(t, 0, scale(5300), "3 minutes")
	clk.Add(time.Minute)
	assert.Equal(t, 1, scale(5300), "4 minutes")
}

func TestPhaseDelaysSettings(t *testing.T) {
	store := settings.NewMemorySettings()
	lp := NewLoadpoint(util.NewLogger("foo"), store)

	require.NoError(t, lp.SetPhaseDelays(5*time.Minute, 4*time.Minute))
	assert.Error(t, lp.SetPhaseDelays(-time.Second, 0))

	restored := NewLoadpoint(util.NewLogger("bar"), store)
	restored.restorePhaseSwitch()
	up, down := restored.GetPhaseDelays()
	assert.Equal(t, 5*time.Minute, up)
	assert.Equal(t, 4*time.Minute, down)

	// through the config as the ui sends it, in ns
	lp = phaseCurrentsLoadpoint(t, 3, 0, 0)
	lp.settings = settings.NewMemorySettings()
	dynamic, _, err := loadpoint.SplitConfig(map[string]any{
		"title": "Wallbox", "minCurrent": 8, "maxCurrent": 16,
		"phaseScale3pDelay": int64(5 * time.Minute), "phaseScale1pDelay": int64(4 * time.Minute),
	})
	require.NoError(t, err)
	require.NoError(t, dynamic.Apply(lp))
	cfg := loadpoint.PhaseSwitchConfigOf(lp)
	assert.Equal(t, float64(5*time.Minute), cfg.PhaseScale3pDelay)
	assert.Equal(t, float64(4*time.Minute), cfg.PhaseScale1pDelay)

	// a field cleared in the ui arrives as "" and means unset
	dynamic, _, err = loadpoint.SplitConfig(map[string]any{
		"title": "Wallbox", "minCurrent": 8, "maxCurrent": 16,
		"phaseScale3pDelay": "", "phaseScale1pDelay": nil, "minCurrent1p": "", "maxCurrent1p": nil,
	})
	require.NoError(t, err)
	require.NoError(t, dynamic.Apply(lp))
	up, down = lp.GetPhaseDelays()
	assert.Zero(t, up)
	assert.Zero(t, down)
}

func TestProjectPhaseSwitch1p(t *testing.T) {
	// 3p at 8A with a pending scale down: evcc's projection drops two phases at 8A,
	// the 1p minimum of 6A takes another 2A off
	lp := phaseCurrentsLoadpoint(t, 3, 6, 20)
	lp.phaseTimer = lp.clock.Now()

	power, phases := lp.projectPhaseSwitch(1000, 8)
	assert.Equal(t, 1000-230*8*2.0, power, "evcc projection")
	assert.Equal(t, 1, phases)

	power, phases, minCurrent := lp.projectPhaseSwitch1p(1000, 8)
	assert.Equal(t, 1000-230*8*2.0-230*2.0, power)
	assert.Equal(t, 1, phases)
	assert.Equal(t, 6.0, minCurrent)

	// no pending switch or no 1p values: evcc's result unchanged
	lp.phaseTimer = time.Time{}
	power, phases, minCurrent = lp.projectPhaseSwitch1p(1000, 8)
	assert.Equal(t, []any{1000.0, 3, 8.0}, []any{power, phases, minCurrent})

	lp.phaseTimer = lp.clock.Now()
	lp.minCurrent1p = 0
	power, phases, minCurrent = lp.projectPhaseSwitch1p(1000, 8)
	assert.Equal(t, []any{1000 - 230*8*2.0, 1, 8.0}, []any{power, phases, minCurrent})
}

// circuitOf returns a circuit that grants the given power to every request
func circuitOf(t *testing.T, power float64) api.Circuit {
	t.Helper()
	circuit := api.NewMockCircuit(gomock.NewController(t))
	circuit.EXPECT().ValidatePower(gomock.Any(), gomock.Any()).Return(power).AnyTimes()
	circuit.EXPECT().ValidateCurrent(gomock.Any(), gomock.Any()).DoAndReturn(func(_, new float64) float64 { return new }).AnyTimes()
	circuit.EXPECT().GetMaxPower().Return(power).AnyTimes()
	return circuit
}

// TestFastChargingPhasesNoScaleUpWith1pMinOnly: the circuit has room for the 1p
// minimum on three phases (6A: 4140W), not for the 3p minimum (8A: 5520W). The
// scale up is judged with the limits of the 3p range, not the active 1p ones.
func TestFastChargingPhasesNoScaleUpWith1pMinOnly(t *testing.T) {
	lp := phaseCurrentsLoadpoint(t, 1, 6, 16)
	lp.circuit = circuitOf(t, 5000)

	waiting, err := lp.fastChargingPhases()
	require.NoError(t, err)
	assert.False(t, waiting)
	assert.Equal(t, 1, lp.GetPhases(), "no scale up")

	// control: a circuit with room for the 3p minimum and its buffer scales up
	lp = phaseCurrentsLoadpoint(t, 1, 6, 16)
	lp.circuit = circuitOf(t, 6500)

	_, err = lp.fastChargingPhases()
	require.NoError(t, err)
	assert.Equal(t, 3, lp.GetPhases(), "scale up")
}

// TestBoostPowerBridgesWith3pMin: the gap to bridge is the one between the 1p
// maximum and the minimum of the three phases, with the 3p minimum current
func TestBoostPowerBridgesWith3pMin(t *testing.T) {
	limit := 10000.0

	lp := phaseCurrentsLoadpoint(t, 1, 6, 16)
	lp.batteryBoost = boostContinue
	lp.site = &mockSite{maxDischargePower: &limit}
	lp.circuit = circuitOf(t, 10000)

	// 100W base + 230W step on 1p + (230V * 8A * 3 - 3680W of 1p at 16A)
	assert.Equal(t, 330.0+1840, lp.boostPower(0))

	// a circuit without room for the 3p minimum: nothing to bridge
	lp.circuit = circuitOf(t, 5000)
	assert.Equal(t, 330.0, lp.boostPower(0))
}

// TestPvMaxCurrentUsesLimitsOfNewPhases: after the scale up to 3p the current is
// capped with the limits of three phases, not with the 1p ones
func TestPvMaxCurrentUsesLimitsOfNewPhases(t *testing.T) {
	lp := phaseCurrentsLoadpoint(t, 1, 6, 10)
	lp.site = &mockSite{}
	lp.chargePower = grid.CurrentToPower(10, 1)

	// 9kW available: the 1p maximum (10A) is used up, the 3p minimum (8A) reached
	current := lp.pvMaxCurrent(lp.chargePower-9000, 0, false, false)

	assert.Equal(t, 3, lp.GetPhases(), "scaled up")
	// 3.33A of the charge power on three phases plus 6.7kW over three phases: above
	// the 1p maximum of 10A, below the 3p one of 16A
	assert.InDelta(t, 13.04, current, 0.01, "not capped at the 1p maximum of 10A")
}

// TestPreparePublishesPhaseSwitch: Prepare publishes the 1p limits and the two phase
// delays, the ui shows them in the loadpoint form
func TestPreparePublishesPhaseSwitch(t *testing.T) {
	lp := phaseCurrentsLoadpoint(t, 1, 6, 20)
	lp.phaseScale3pDelay, lp.phaseScale1pDelay = 5*time.Minute, 4*time.Minute

	uiChan := make(chan util.Param, 2000)
	lp.Prepare(new(Site), uiChan, make(chan messenger.Event, 10), make(chan *Loadpoint, 10))
	close(uiChan)

	got := make(map[string]any)
	for p := range uiChan {
		got[p.Key] = p.Val
	}

	assert.Equal(t, 6.0, got[keys.MinCurrent1p])
	assert.Equal(t, 20.0, got[keys.MaxCurrent1p])
	assert.Equal(t, 5*time.Minute, got[keys.PhaseScale3pDelay])
	assert.Equal(t, 4*time.Minute, got[keys.PhaseScale1pDelay])
}

// evcc's start on the phases it switches to decides on the limits of those phases
func TestEnablePhaseCurrents(t *testing.T) {
	lp := phaseCurrentsLoadpoint(t, 1, 6, 20)
	minCurrent, maxCurrent := lp.enablePhaseCurrents(6, 20, 3)
	assert.Equal(t, 8.0, minCurrent, "3p needs the 3p minimum")
	assert.Equal(t, 20.0, maxCurrent, "1p ends at the 1p maximum")

	lp = phaseCurrentsLoadpoint(t, 1, 0, 0)
	minCurrent, maxCurrent = lp.enablePhaseCurrents(7, 15, 3)
	assert.Equal(t, 7.0, minCurrent, "without 1p values as evcc")
	assert.Equal(t, 15.0, maxCurrent, "without 1p values as evcc")
}

// a disabled loadpoint starts on 1p at the 1p minimum and takes nothing off the site power
func TestProjectPhaseSwitch1pDisabled(t *testing.T) {
	lp := phaseCurrentsLoadpoint(t, 3, 6, 20)
	lp.enabled = false

	power, phases, minCurrent := lp.projectPhaseSwitch1p(1000, 8)
	assert.Equal(t, 1000.0, power)
	assert.Equal(t, 1, phases)
	assert.Equal(t, 6.0, minCurrent)
}

// a 1p maximum below the 3p minimum does not make a start on 3p impossible
func TestPvEnablePhases1pMaxBelow3pMin(t *testing.T) {
	ctrl := gomock.NewController(t)

	charger := &struct {
		*api.MockCharger
		*api.MockPhaseSwitcher
	}{
		api.NewMockCharger(ctrl),
		api.NewMockPhaseSwitcher(ctrl),
	}

	lp := &Loadpoint{
		log:          util.NewLogger("foo"),
		clock:        clock.NewMock(),
		charger:      charger,
		site:         &mockSite{},
		wakeUpTimer:  NewTimer(),
		minCurrent:   10,
		maxCurrent:   16,
		minCurrent1p: 6,
		maxCurrent1p: 8,
		phases:       3,
		solarShare:   1,
		status:       api.StatusB,
	}

	assert.Zero(t, lp.pvEnablePhases(-grid.CurrentToPower(10, 3), 0, 10, 16), "stays on 3p")
	assert.Equal(t, 1, lp.pvEnablePhases(-grid.CurrentToPower(6, 1), 0, 10, 16), "too little for 3p")
}

// TestOptimizerSetpointScalesWith3pMin: whether the optimizer's setpoint goes to 3p
// is judged with the 3p min current (8 A: 5520 W), not with the 1p one
func TestOptimizerSetpointScalesWith3pMin(t *testing.T) {
	for _, tc := range []struct {
		name  string
		min1p float64
		power float64
		want  float64
	}{
		{"1p min below, setpoint in the gap stays on 1p", 6, 5000, 16},
		{"1p min above, setpoint above the 3p min goes to 3p", 10, 6000, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lp := phaseCurrentsLoadpoint(t, 1, tc.min1p, 16)
			require.NoError(t, lp.optimizerSetpoint(tc.power))
			if tc.want == 3 {
				assert.Equal(t, 3, lp.GetPhases())
				return
			}
			assert.Equal(t, 1, lp.GetPhases())
			assert.Equal(t, tc.want, lp.offeredCurrent)
		})
	}
}
