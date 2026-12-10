package core

import (
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/peak"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blocked runs the grid charge decision of a cycle and returns what it published
func (sc *scenario) blocked() (bool, gridChargeBlocked) {
	sc.t.Helper()
	sc.drain()
	charge := sc.site.batteryGridChargeRequested(sc.rate)

	for {
		select {
		case p := <-sc.values:
			if p.Key == keys.BatteryGridChargeBlocked {
				return charge, p.Val.(gridChargeBlocked)
			}
		default:
			require.Fail(sc.t, "nothing published")
		}
	}
}

// A peak holds the charging back: no end while it lasts, the end of the hold-off after it.
func TestGridChargeBlockedPeak(t *testing.T) {
	sc := newScenario(t)
	clk := clock.NewMock()
	sc.site.peak().clock = clk

	// above the start soc nothing is asked for, also during a peak
	assert.False(t, sc.cycle(50, 7000, 0))
	_, b := sc.blocked()
	assert.Equal(t, gridChargeBlocked{}, b)

	// at the start soc during a peak
	assert.False(t, sc.cycle(20, 7000, 0))
	charge, b := sc.blocked()
	assert.False(t, charge)
	assert.Equal(t, gridChargeBlocked{Soc: true, Reason: gridBlockedPeak}, b)

	// the peak is over, the hold-off still runs
	end := clk.Now().Add(sc.site.lmHoldOff())
	clk.Add(30 * time.Second)
	assert.False(t, sc.cycle(20, 1000, 0))
	_, b = sc.blocked()
	assert.Equal(t, gridBlockedPeak, b.Reason)
	require.NotNil(t, b.Until)
	assert.WithinDuration(t, end, *b.Until, 0)

	// charging: nothing held back
	sc.clearHoldOffs()
	assert.True(t, sc.cycle(20, 1000, 0))
	charge, b = sc.blocked()
	assert.True(t, charge)
	assert.Equal(t, gridChargeBlocked{}, b)
}

func TestGridChargeBlockedMeter(t *testing.T) {
	sc := newScenario(t)
	clk := clock.NewMock()
	sc.site.peak().clock = clk

	assert.True(t, sc.cycle(20, 1000, 0))
	clk.Add(peak.MaxGap + time.Second)

	_, b := sc.blocked()
	assert.Equal(t, gridChargeBlocked{Soc: true, Reason: gridBlockedMeter}, b)
}

// The request passes the gate, evcc holds the battery for the circuit.
func TestGridChargeBlockedCircuit(t *testing.T) {
	for _, dynamic := range []bool{false, true} {
		sc := newScenario(t)
		sc.site.peak().enabled = false
		wallbox := &scenarioLoad{title: "wallbox", power: 7000}
		sc.withCircuit(7200, wallbox)
		if dynamic {
			sc.withDynamicCharge()
		}

		sc.cycle(20, 7000, 0)
		require.Equal(t, api.BatteryHoldDischarge, sc.mode())
		charge, b := sc.blocked()
		assert.True(t, charge, "dynamic %v", dynamic)
		assert.Equal(t, gridChargeBlocked{Soc: true, Reason: gridBlockedCircuit}, b, "dynamic %v", dynamic)

		// room again: nothing held back
		wallbox.power = 0
		sc.cycle(20, 0, 0)
		require.Equal(t, api.BatteryCharge, sc.mode())
		_, b = sc.blocked()
		assert.Equal(t, gridChargeBlocked{}, b, "dynamic %v", dynamic)
	}
}

func TestGridChargeBlockedSetup(t *testing.T) {
	sc := newScenario(t)
	sc.site.peak().chargePower = 0 // unknown charge power

	// switched on and off there is nothing to set
	assert.True(t, sc.cycle(20, 1000, 0))
	_, b := sc.blocked()
	assert.Equal(t, gridChargeBlocked{}, b)

	sc.withDynamicCharge()
	assert.False(t, sc.cycle(20, 1000, 0))
	_, b = sc.blocked()
	assert.Equal(t, gridChargeBlocked{Soc: true, Reason: gridBlockedSetup}, b)
}

func TestGridChargeBlockedOptimizer(t *testing.T) {
	sc := gateScenario(t, api.BatteryHoldDischarge.String())

	assert.False(t, sc.cycle(20, 1000, 0))
	_, b := sc.blocked()
	assert.Equal(t, gridChargeBlocked{Soc: true, Reason: gridBlockedOptimizer}, b)
}

// Only the one-time charging is held back: the card of the soc charging keeps waiting.
func TestGridChargeBlockedOnce(t *testing.T) {
	sc := newScenario(t)
	setBatterySoc(sc.site, 50)
	t.Cleanup(func() { sc.site.setGridChargeOnce(gridChargeOnce{}) })
	require.NoError(t, sc.site.SetBatteryGridChargeOnce(80, time.Time{}))

	assert.False(t, sc.cycle(50, 7000, 0))
	_, b := sc.blocked()
	assert.Equal(t, gridChargeBlocked{Reason: gridBlockedPeak}, b)
}
