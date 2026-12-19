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

// The expected grid charge power set in the ui goes before the battery meters' limits in
// evcc's circuit check (hook in batteryGridChargePower).
func TestBatteryGridChargePowerSetting(t *testing.T) {
	bat := &struct {
		scenarioBattery
		api.BatteryPowerLimiter
	}{BatteryPowerLimiter: &mockBatteryPowerLimiter{charge: 5000, discharge: 5000}}
	site := &Site{
		log:           util.NewLogger("test"),
		batteryMeters: []config.Device[api.Meter]{config.NewStaticDevice(config.Named{Name: "bat"}, api.Meter(bat))},
	}

	p, err := site.batteryGridChargePower()
	require.NoError(t, err)
	assert.Equal(t, 5000.0, p, "evcc: the meters")

	site.peak().chargePower = 3000
	p, err = site.batteryGridChargePower()
	require.NoError(t, err)
	assert.Equal(t, 3000.0, p, "set in the ui")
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
			site.peak().chargePower = 1800
			if tc.phases > 0 {
				site.lms().adv.Phases = &tc.phases
			}

			site.updateBatteryMode(true, false, api.Rate{})
			assert.Equal(t, tc.expect, site.GetBatteryMode())
		})
	}
}

// With grid charging held by evcc's circuit check, a Marstek gets no charge request and
// no charge power, whether evcc starts or stops it.
func TestCircuitHoldsMarstek(t *testing.T) {
	t.Run("manual control", func(t *testing.T) {
		sc, ha := newOmni(t)
		sc.site.lms().socChargeEnabled = true
		wallbox := &scenarioLoad{title: "wallbox", power: 7000}
		sc.withCircuit(9000, wallbox)

		require.True(t, sc.cycle(20, 1000, 0), "requested")
		require.Equal(t, api.BatteryHoldDischarge, sc.mode())
		assert.Empty(t, withoutProt(ha.take()))

		wallbox.power = 0
		sc.cycle(20, 1000, 0)
		require.Equal(t, api.BatteryCharge, sc.mode())
		assert.Equal(t, "Charge", ha.get(haSelect))
		assert.Equal(t, "4000", ha.get(haChargeNum))

		wallbox.power = 7000
		sc.cycle(20, 5000, -4000)
		require.Equal(t, api.BatteryHoldDischarge, sc.mode())
		assert.Equal(t, "0", ha.get(haChargeNum))
		assert.Equal(t, "off", ha.get(haSwitch), "manual control released")
	})

	t.Run("request", func(t *testing.T) {
		sc, ha := newRequest(t)
		sc.site.lms().socChargeEnabled = true
		wallbox := &scenarioLoad{title: "wallbox", power: 7000}
		sc.withCircuit(9000, wallbox)

		require.True(t, sc.cycle(20, 1000, 0), "requested")
		require.Equal(t, api.BatteryHoldDischarge, sc.mode())
		assert.Equal(t, "hold", ha.get(haRequest))
		assert.Equal(t, "0", ha.get(haRequestPower))

		wallbox.power = 0
		sc.cycle(20, 1000, 0)
		assert.Equal(t, "grid_charge", ha.get(haRequest))
		assert.Equal(t, "4000", ha.get(haRequestPower))

		wallbox.power = 7000
		sc.cycle(20, 5000, -4000)
		assert.Equal(t, "hold", ha.get(haRequest))
		assert.Equal(t, "0", ha.get(haRequestPower))
	})
}
