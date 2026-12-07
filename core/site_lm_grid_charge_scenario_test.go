package core

import (
	"testing"

	"github.com/evcc-io/evcc/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A refused battery asks every cycle and starts as soon as there is room for the
// expected power, with no wait in between. Once charging, it only asks for what it
// draws: a circuit just under its limit does not stop it, one over its limit does,
// when the wallbox above it has to be served.
func TestScenarioGridChargeStopsAndRestarts(t *testing.T) {
	sc := newScenario(t)
	wallbox := &scenarioLoad{title: "wallbox", prio: 1, power: 7000}
	sc.withCircuit(13250, wallbox, 0)

	// 7000 + 6250 fits exactly
	assert.True(t, sc.cycle(20, 3000, 0))
	assert.Equal(t, api.BatteryCharge, sc.mode())
	assert.True(t, sc.cycle(21, 3000, -6250), "charging within the limit")

	// the wallbox asks for more than is left: the battery below it gives way
	wallbox.power = 8000
	assert.False(t, sc.cycle(22, 3000, -6250), "over limit, the wallbox outranks the battery")
	assert.True(t, sc.site.lmGridChargeShed(false))

	// stopped, the battery needs the room for its whole expected power again
	assert.False(t, sc.cycle(22, 3000, 0), "8000 + 6250 > 13250")
	assert.Equal(t, api.BatteryNormal, sc.mode())

	wallbox.power = 6500
	assert.True(t, sc.cycle(22, 3000, 0), "room again")
	assert.False(t, sc.site.lmGridChargeShed(true))
}

// What the battery was granted is kept free for the loadpoints until it draws it,
// like the reserve of a starting loadpoint; stopping ends it.
func TestScenarioGridChargeStartReserve(t *testing.T) {
	sc := newScenario(t)
	wallbox := &scenarioLoad{title: "wallbox", prio: 1, power: 3000}
	sc.withCircuit(13250, wallbox, 0)

	reserve := func() float64 {
		power, _ := sc.site.lmm().StartReserve(wallbox, sc.circuit)
		return power
	}

	require.True(t, sc.cycle(20, 3000, 0))
	assert.Equal(t, 6250.0, reserve(), "granted, not drawn yet")

	// drawn: nothing left to keep
	require.True(t, sc.cycle(21, 3000, -6250))
	assert.Zero(t, reserve())

	// refused: no grant
	sc.site.battery.Power = 0
	sc.cycle(80, 3000, 0)
	assert.Zero(t, reserve())

	wallbox.power = 12000
	require.False(t, sc.cycle(20, 3000, 0))
	assert.Zero(t, reserve(), "a refused battery reserves nothing")
}

// A battery with a charge power entity: the setpoint is what the circuit leaves,
// the reserve follows it.
func TestScenarioGridChargeSetpointReserve(t *testing.T) {
	sc := newScenario(t)
	sc.withDynamicCharge()
	wallbox := &scenarioLoad{title: "wallbox", prio: 1, power: 7000}
	sc.withCircuit(10000, wallbox, 0)

	// peak room 4000 W, circuit room 3000 W
	require.True(t, sc.cycle(20, 1000, 0))
	assert.Equal(t, 3000.0, val(sc.charge))

	power, _ := sc.site.lmm().StartReserve(wallbox, sc.circuit)
	assert.Equal(t, 3000.0, power)
	assert.Equal(t, 3000.0, mustSetpoint(t, sc.site), "what evcc's check expects")
}

func mustSetpoint(t *testing.T, site *Site) float64 {
	t.Helper()
	p, ok := site.lmGridChargePower()
	require.True(t, ok)
	return p
}

// Without an expected power load management has nothing to check against: the
// battery starts, as it does in evcc.
func TestScenarioGridChargeUnknownPower(t *testing.T) {
	sc := newScenario(t)
	sc.site.peak().chargePower = 0
	sc.withCircuit(5000, &scenarioLoad{title: "wallbox", power: 7000}, 0)

	assert.True(t, sc.cycle(20, 3000, 0))
	assert.False(t, sc.site.lmGridChargeBlocked())
}

// A battery that drew more than its expected power when it was stopped needs room
// for what it drew to start again, so a too low expected power does not make it start
// and stop in every cycle.
func TestScenarioGridChargeRestartsWithWhatItDrew(t *testing.T) {
	sc := newScenario(t)
	sc.site.peak().chargePower = 4000
	wallbox := &scenarioLoad{title: "wallbox", prio: 1, power: 3000}
	sc.withCircuit(10000, wallbox, 0)

	assert.True(t, sc.cycle(20, 3000, 0), "4000 + 3000 fits")
	assert.True(t, sc.cycle(21, 3000, -6250), "it draws 6250, still within 10000")

	wallbox.power = 4500
	assert.False(t, sc.cycle(22, 3000, -6250), "over the limit: stopped")

	// 4500 + 4000 would fit, 4500 + 6250 does not
	assert.False(t, sc.cycle(22, 3000, 0), "needs the 6250 it drew")
	assert.False(t, sc.cycle(22, 3000, 0))

	wallbox.power = 3500
	assert.True(t, sc.cycle(22, 3000, 0), "room for 6250")
	assert.True(t, sc.cycle(23, 3000, -6250))
}
