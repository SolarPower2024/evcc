package core

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/lm"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/config"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

// gridChargeCircuit is a metered root circuit with 10 kW and room as given; it records
// what evcc asks it for when grid charging would start
func gridChargeCircuit(ctrl *gomock.Controller, power float64, asked *float64) *api.MockCircuit {
	c := api.NewMockCircuit(ctrl)
	c.EXPECT().EffectiveMaxPower().Return(10000.0).AnyTimes()
	c.EXPECT().GetChargePower().Return(power).AnyTimes()
	c.EXPECT().HasMeter().Return(true).AnyTimes()
	c.EXPECT().GetParent().Return(nil).AnyTimes()
	c.EXPECT().GetMaxCurrent().Return(0.0).AnyTimes()
	c.EXPECT().GetMaxPhaseCurrent().Return(0.0).AnyTimes()
	c.EXPECT().ValidateCurrent(0.0, gomock.Any()).DoAndReturn(func(_, new float64) float64 { return new }).AnyTimes()
	c.EXPECT().ValidatePower(0.0, gomock.Any()).DoAndReturn(func(_, new float64) float64 {
		if asked != nil {
			*asked = new
		}
		return new
	}).AnyTimes()
	return c
}

// gridChargeSite is a site with a battery that reports a charge limit of 5 kW
func gridChargeSite(ctrl *gomock.Controller, c api.Circuit) *Site {
	var bat api.Meter = &struct {
		api.Meter
		api.BatteryController
		api.BatteryPowerLimiter
	}{BatteryController: batteryControllerMock(ctrl), BatteryPowerLimiter: &mockBatteryPowerLimiter{charge: 5000}}

	site := &Site{
		log:           util.NewLogger("foo"),
		batteryMeters: []config.Device[api.Meter]{config.NewStaticDevice(config.Named{Name: "bat"}, bat)},
		circuit:       c,
	}

	site.lmm().SetPriorityLookup(site.lmPriorityLookup)

	return site
}

// TestLmGridChargePowerHook pins what the hook in batteryMaxChargePower gives evcc's
// circuit check: the setpoint of a battery with a charge power entity, else the power
// entered in the ui, else evcc's own value (the batteries' charge limit).
func TestLmGridChargePowerHook(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ui       float64
		setpoint *float64 // charge power entity set, with this setpoint
		want     float64
	}{
		{"nothing set: evcc's limit", 0, nil, 5000},
		{"ui value", 3000, nil, 3000},
		{"setpoint", 3000, lo.ToPtr(2500.0), 2500},
		{"setpoint 0: evcc's limit", 0, lo.ToPtr(0.0), 5000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)

			var asked float64
			site := gridChargeSite(ctrl, gridChargeCircuit(ctrl, 0, &asked))
			site.peak().chargePower = tc.ui
			if tc.setpoint != nil {
				site.peak().chargeSet = func(float64) error { return nil }
				site.peak().chargeSetpoint = *tc.setpoint
			}

			assert.False(t, site.batteryChargeExceedsCircuit())
			assert.Equal(t, tc.want, asked, "evcc asks the circuit for")
		})
	}
}

// TestLmBatteryOutranksHook pins the hook in batteryChargeExceedsCircuit: a battery
// above a loadpoint is left to load management, evcc holds it on an overloaded circuit
// only when it stands at or below the loadpoints; without a circuit nothing changes.
func TestLmBatteryOutranksHook(t *testing.T) {
	for _, tc := range []struct {
		name        string
		battery     int
		loadpoint   int
		noLoadpoint bool
		outranks    bool
	}{
		{"above a loadpoint", 5, 2, false, true},
		{"equal", 2, 2, false, false},
		{"below", 1, 2, false, false},
		{"no loadpoint", 5, 0, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)

			c := gridChargeCircuit(ctrl, 12000, nil) // over its 10 kW limit
			site := gridChargeSite(ctrl, c)
			site.lms().prios = map[string]int{lmBatteryName: tc.battery}

			if !tc.noLoadpoint {
				site.loadpoints = []*Loadpoint{{priority: tc.loadpoint, circuit: c}}
			}

			assert.Equal(t, tc.outranks, site.lmBatteryOutranks())
			assert.Equal(t, !tc.outranks, site.batteryChargeExceedsCircuit(), "evcc holds an overloaded circuit unless the battery outranks")
		})
	}

	t.Run("above one of two", func(t *testing.T) {
		ctrl := gomock.NewController(t)

		c := gridChargeCircuit(ctrl, 12000, nil)
		site := gridChargeSite(ctrl, c)
		site.lms().prios = map[string]int{lmBatteryName: 3}
		site.loadpoints = []*Loadpoint{{priority: 5, circuit: c}, {priority: 1, circuit: c}}

		assert.True(t, site.lmBatteryOutranks())
	})

	t.Run("loadpoint without circuit does not count", func(t *testing.T) {
		ctrl := gomock.NewController(t)

		site := gridChargeSite(ctrl, gridChargeCircuit(ctrl, 0, nil))
		site.lms().prios = map[string]int{lmBatteryName: 5}
		site.loadpoints = []*Loadpoint{{priority: 0}}

		assert.False(t, site.lmBatteryOutranks())
	})

	t.Run("battery not on a circuit", func(t *testing.T) {
		ctrl := gomock.NewController(t)

		c := gridChargeCircuit(ctrl, 0, nil)
		site := gridChargeSite(ctrl, c)
		site.circuit = nil
		site.lms().prios = map[string]int{lmBatteryName: 5}
		site.loadpoints = []*Loadpoint{{priority: 0, circuit: c}}

		assert.False(t, site.lmBatteryOutranks())
	})
}

// TestLmGridChargeShed: refused by load management or held by evcc, not while HEMS dims
func TestLmGridChargeShed(t *testing.T) {
	ctrl := gomock.NewController(t)
	site := gridChargeSite(ctrl, gridChargeCircuit(ctrl, 0, nil))

	assert.False(t, site.lmGridChargeShed(true), "charging allowed")

	site.SetBatteryMode(api.BatteryHoldDischarge)
	assert.True(t, site.lmGridChargeShed(true), "wanted, evcc holds it")
	assert.False(t, site.lmGridChargeShed(false), "not wanted: just a hold")

	// HEMS dims: the hold is its doing
	dimmed := 4200.0
	h := api.NewMockHEMS(ctrl)
	h.EXPECT().MaxConsumptionPower().Return(&dimmed).AnyTimes()
	site.hems = h
	assert.False(t, site.lmGridChargeShed(true), "HEMS dims")

	// the circuit refuses it, whatever the mode
	site.hems = nil
	site.SetBatteryMode(api.BatteryNormal)
	site.setGridDenied(true)
	assert.True(t, site.lmGridChargeShed(false))

	// no circuit, no say
	site.circuit = nil
	assert.False(t, site.lmGridChargeShed(true))
}

// TestLmGridChargeShedEvent: the overview shows the battery as shed without an end
// and writes one event when it turns on, not one per cycle.
func TestLmGridChargeShedEvent(t *testing.T) {
	ctrl := gomock.NewController(t)
	site := gridChargeSite(ctrl, gridChargeCircuit(ctrl, 0, nil))
	site.lms().prios = map[string]int{lmBatteryName: 0}
	site.peak().chargePower = 4000

	events := func() int {
		var n int
		for _, e := range site.lmm().Events() {
			if e.Type == lm.EventGridChargeDenied {
				n++
			}
		}
		return n
	}

	site.setGridDenied(true)
	for range 3 {
		site.noteGridChargeShed(false)
	}
	assert.Equal(t, 1, events())

	st := site.lmBatteryStatus(time.Now(), false)
	assert.Equal(t, lmStateShed, st.State)
	assert.Nil(t, st.Until, "it starts once there is room")
	assert.True(t, site.lmGridChargeBlocked())

	site.setGridDenied(false)
	site.noteGridChargeShed(false)
	assert.False(t, site.lmGridChargeBlocked())
	assert.NotEqual(t, lmStateShed, site.lmBatteryStatus(time.Now(), false).State)

	site.setGridDenied(true)
	site.noteGridChargeShed(false)
	assert.Equal(t, 2, events(), "a new refusal is a new event")
}

// TestLmBatteryCircuitIsRoot: the battery counts in the root circuit, without one it
// is not part of load management
func TestLmBatteryCircuitIsRoot(t *testing.T) {
	ctrl := gomock.NewController(t)
	c := gridChargeCircuit(ctrl, 0, nil)
	site := gridChargeSite(ctrl, c)

	assert.Same(t, c, site.lmBatteryCircuit())
	assert.Equal(t, []string{lmBatteryName}, lo.Map(site.lmPriorities(), func(p lmPriority, _ int) string { return p.Name }))

	site.circuit = nil
	assert.Nil(t, site.lmBatteryCircuit())
	assert.Empty(t, site.lmPriorities())
}
