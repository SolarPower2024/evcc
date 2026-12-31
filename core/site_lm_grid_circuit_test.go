package core

import (
	"testing"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/circuit"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// limitedBattery has evcc's grid charge power and charge power limits
type limitedBattery struct {
	scenarioBattery
	api.BatteryPowerLimiter
}

// plainBattery has charge power limits only
type plainBattery struct {
	api.Meter
	api.BatteryPowerLimiter
}

// The expected charge power is evcc's: the grid charge power, else the charge power limit, the
// last good value on a failed read.
func TestLmBatteryChargePower(t *testing.T) {
	limits := &mockBatteryPowerLimiter{charge: 5000, discharge: 5000}
	site := func(m ...api.Meter) *Site {
		res := &Site{log: util.NewLogger("test")}
		for i, m := range m {
			res.batteryMeters = append(res.batteryMeters, config.NewStaticDevice(config.Named{Name: string(rune('a' + i))}, m))
		}
		return res
	}

	both := &limitedBattery{scenarioBattery{gridCharge: 1800}, limits}
	plain := &plainBattery{&scenarioBattery{}, limits}

	assert.Zero(t, site().lmBatteryChargePower())
	assert.Equal(t, 1800.0, site(both).lmBatteryChargePower(), "grid charge power first")
	assert.Equal(t, 5000.0, site(plain).lmBatteryChargePower(), "charge power limit")
	assert.Equal(t, 6800.0, site(both, plain).lmBatteryChargePower())
}

// evcc's circuit check gets the setpoint trimmed to the peak limit with a charge power entity,
// else evcc's power (hook in batteryChargeExceedsCircuit).
func TestBatteryStartPower(t *testing.T) {
	sc := newScenario(t)
	assert.Equal(t, 6250.0, sc.site.batteryStartPower(6250), "switched on and off")

	sc.withDynamicCharge()
	sc.site.peak().demand = 1000
	assert.Equal(t, 4000.0, sc.site.batteryStartPower(6250), "5000 - 1000 W")

	assert.Equal(t, 3000.0, sc.site.batteryStartPower(3000), "another battery is exempt: only the share of the circuit check")

	sc.site.peak().demand = 4900
	assert.Equal(t, 6250.0, sc.site.batteryStartPower(6250), "no setpoint: evcc's power, never 0 = nothing to check")
}

// currentMeter is a circuit meter with phase currents
type currentMeter struct{ power, current float64 }

func (m *currentMeter) CurrentPower() (float64, error) { return m.power, nil }
func (m *currentMeter) Currents() (float64, float64, float64, error) {
	return m.current, m.current, m.current, nil
}

// evcc's circuit check counts the battery on the phases set in the ui (hook in
// batteryChargeExceedsCircuit): 1800 W are 7.8 A on one phase and 2.6 A on three, 6 A
// are free.
func TestBatteryChargeCircuitPhases(t *testing.T) {
	for _, tc := range []struct {
		name   string
		phases float64 // 0 = not set
		expect api.BatteryMode
	}{
		{"one phase", 1, api.BatteryHoldDischarge},
		{"three phases", 3, api.BatteryCharge},
		{"not set, as evcc", 0, api.BatteryCharge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := circuit.New(util.NewLogger("test"), "main", 20, 0, &currentMeter{power: 9660, current: 14}, 0)
			require.NoError(t, err)
			require.NoError(t, c.Update(nil))

			site := newScenario(t).site
			site.circuit = c
			setGridChargePower(site, 1800)
			if tc.phases > 0 {
				site.lms().adv.Phases = &tc.phases
			}

			site.updateBatteryMode(true, false, api.Rate{})
			assert.Equal(t, tc.expect, site.GetBatteryMode())
		})
	}
}

// With grid charging held by evcc's circuit check, a Marstek is held and gets
// no charge power, whether evcc starts or stops it.
func TestCircuitHoldsMarstek(t *testing.T) {
	sc, ha := newOmni(t)
	sc.site.lms().socChargeEnabled = true
	wallbox := &scenarioLoad{title: "wallbox", power: 7000}
	sc.withCircuit(9000, wallbox)

	require.True(t, sc.cycle(20, 1000, 0), "requested")
	require.Equal(t, api.BatteryHoldDischarge, sc.mode())
	assert.Equal(t, "0", ha.get(haChargeNum))

	wallbox.power = 0
	sc.cycle(20, 1000, 0)
	assert.Equal(t, api.BatteryCharge, sc.mode())
	assert.Equal(t, "4000", ha.get(haChargeNum))

	wallbox.power = 7000
	sc.cycle(20, 5000, -4000)
	assert.Equal(t, api.BatteryHoldDischarge, sc.mode())
	assert.Equal(t, "0", ha.get(haChargeNum))
}

// While the battery covers the house, evcc's check adds that load, the circuit takes it over.
// The setpoint leaves room for it already, so a battery with an entity still starts.
func TestSetpointFitsCircuitWhileDischarging(t *testing.T) {
	for _, tc := range []struct {
		name     string
		entity   bool
		mode     api.BatteryMode
		setpoint float64
	}{
		{"entity: trimmed to 5000 - 3000 W", true, api.BatteryCharge, 2000},
		{"mode only: 6250 W do not fit", false, api.BatteryHoldDischarge, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := circuit.New(util.NewLogger("test"), "main", 0, 5000, &currentMeter{}, 0)
			require.NoError(t, err)
			require.NoError(t, c.Update(nil))

			sc := newScenario(t)
			sc.site.circuit = c
			sc.site.lms().socChargeEnabled = true
			if tc.entity {
				sc.withDynamicCharge()
			}

			sc.cycle(20, 0, 3000)
			assert.Equal(t, tc.mode, sc.mode())
			if tc.entity {
				assert.Equal(t, tc.setpoint, sc.charge())
			}
		})
	}
}
