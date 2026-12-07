package core

import (
	"testing"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Without the battery's phases, grid charging stays off on a root circuit with a
// current limit. They are not needed for a circuit with a power limit only.
func TestBatteryPhasesRequired(t *testing.T) {
	site, main, sub := lmSwitchCircuits(t, 3500)
	p := site.peak()
	p.chargePower = 2500

	root := func(c api.Circuit) {
		site.circuit = c
		site.lms().adv.Phases = nil
	}

	// main: 32 A and 10 kW, no phases set
	root(main)
	assert.True(t, site.batteryPhasesMissing())
	assert.False(t, site.batteryCircuitAllows())
	assert.Zero(t, site.batteryChargeSetpoint())

	// set, the 2.5 kW fit
	require.NoError(t, site.SetLmAdvanced("phases", 1))
	assert.False(t, site.batteryPhasesMissing())
	assert.True(t, site.batteryCircuitAllows())
	assert.Equal(t, 2500.0, site.batteryChargeSetpoint())

	// a power limit only, nothing needed
	root(sub)
	assert.False(t, site.batteryPhasesMissing())
	assert.True(t, site.batteryCircuitAllows())

	// no circuit: not part of load management
	root(nil)
	assert.False(t, site.batteryPhasesMissing())
}

// A restart with a root circuit with a current limit and no phases set publishes
// phasesMissing.
func TestBatteryPhasesMissingPublishedAfterRestore(t *testing.T) {
	noSettingsDB(t)
	freshSettings(t)
	a, main, _ := lmSwitchCircuits(t, 3500)
	useLogFileDir(t)

	ch := make(chan util.Param, 1000)
	b := &Site{log: a.log, batteryMeters: a.batteryMeters, valueChan: ch, circuit: main}
	b.restoreCustom()

	var state lmAdvancedState
	for len(ch) > 0 {
		if p := <-ch; p.Key == keys.LmAdvanced {
			state = p.Val.(lmAdvancedState)
		}
	}
	assert.True(t, state.PhasesMissing)
}

// The optimizer is told that grid charging is refused without the phases on a
// circuit with a current limit.
func TestLmGridChargeBlockedPhases(t *testing.T) {
	site, main, _ := lmSwitchCircuits(t, 3500)
	site.peak().chargePower = 2500
	site.circuit = main

	assert.True(t, site.lmGridChargeBlocked(), "32 A circuit without phases")

	require.NoError(t, site.SetLmAdvanced("phases", 3))
	assert.False(t, site.lmGridChargeBlocked())
}
