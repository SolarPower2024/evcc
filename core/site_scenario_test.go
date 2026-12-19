package core

// Scenario tests for the custom load management, grid charging and peak
// shaving: each step runs one full site cycle (peak shaving, grid charge
// decision, battery mode) and checks what reaches the battery and the two
// Home Assistant entities.

import (
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/circuit"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/loadpoint"
	"github.com/evcc-io/evcc/core/settings"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/config"
	"github.com/evcc-io/evcc/util/grid"
	"github.com/evcc-io/evcc/util/homeassistant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// scenarioBattery is a controllable battery recording the modes it is set to
type scenarioBattery struct {
	modes []api.BatteryMode
}

func (b *scenarioBattery) CurrentPower() (float64, error) { return 0, nil }

func (b *scenarioBattery) BatteryModes() []api.BatteryMode {
	return []api.BatteryMode{api.BatteryNormal, api.BatteryHoldDischarge, api.BatteryCharge, api.BatteryDischarge}
}

func (b *scenarioBattery) SetBatteryMode(m api.BatteryMode) error {
	b.modes = append(b.modes, m)
	return nil
}

// scenarioLoad is a circuit load such as a wallbox
type scenarioLoad struct {
	title   string
	prio    int
	power   float64
	current float64
	circuit api.Circuit
}

func (l *scenarioLoad) GetTitle() string            { return l.title }
func (l *scenarioLoad) LmPriority() int             { return l.prio }
func (l *scenarioLoad) GetCircuit() api.Circuit     { return l.circuit }
func (l *scenarioLoad) GetChargePower() float64     { return l.power }
func (l *scenarioLoad) GetMaxPhaseCurrent() float64 { return l.current }

type scenario struct {
	skip    bool // result of updateBatteryModePeakAware: no loadpoint update in this cycle
	t       *testing.T
	site    *Site
	circuit api.Circuit
	loads   []api.CircuitLoad
	peak    *float64  // last discharge setpoint computed (published, written nowhere)
	peaks   []float64 // every one of them
	ha      *fakeHA   // the Home Assistant of the external peak control
	values  chan util.Param
	charge  *float64 // last charge power written
	rate    api.Rate
}

// newScenario sets up a site with a controllable battery, peak shaving on with
// 5 kW limit and 30 % reserve, soc grid charging on from 20 % to 80 %, and an
// expected grid charge power of 6250 W
func newScenario(t *testing.T) *scenario {
	t.Helper()
	keepSettings(t)

	sc := &scenario{t: t}

	site := &Site{
		log:           util.NewLogger("test"),
		batteryMeters: []config.Device[api.Meter]{config.NewStaticDevice(config.Named{Name: "bat"}, api.Meter(&scenarioBattery{}))},
	}
	sc.site = site

	lms := site.lms()
	lms.socChargeEnabled = true

	s := site.peak()
	s.clock = clock.NewMock() // stands still at the start of a window, so its allowed power is the limit
	s.enabled = true
	s.chargePower = 6250
	setPeakLimit(site, 5000)

	// the external peak control against a fake Home Assistant, as the battery types use it
	conn, err := homeassistant.NewConnection(util.NewLogger("test"), homeassistant.SupervisorURI, "", false)
	require.NoError(t, err)
	sc.ha = newFakeHA()
	conn.Client.Transport = sc.ha
	guardHA(conn, util.NewLogger("test"))
	s.conn = conn
	s.protSwitch, s.protLimit, s.protSoc = haProtSwitch, haProtLimit, haProtSoc
	require.NoError(t, site.rebuildProtSetter())

	// the setpoint is published, see updatePeakShaving
	sc.values = make(chan util.Param, 1<<16)
	site.valueChan = sc.values

	site.lmm().SetFollowCycles(func() int { return defaultFollowCycles })

	return sc
}

// scenarioMeter is the meter of the circuit: the loads and the charging battery
type scenarioMeter struct{ sc *scenario }

func (m *scenarioMeter) CurrentPower() (float64, error) {
	res := max(0, -m.sc.site.battery.Power)
	for _, l := range m.sc.loads {
		res += l.GetChargePower()
	}
	return res, nil
}

func (m *scenarioMeter) Currents() (float64, float64, float64, error) {
	res := grid.PowerToCurrent(max(0, -m.sc.site.battery.Power), m.sc.site.lmBatteryPhases())
	for _, l := range m.sc.loads {
		res += l.GetMaxPhaseCurrent()
	}
	return res, res, res, nil
}

// withCircuit puts the battery and the loads on a metered main circuit
func (sc *scenario) withCircuit(maxPower float64, loads ...*scenarioLoad) {
	sc.withCircuitLimits(0, maxPower, loads...)
}

// withCircuitLimits is withCircuit with a current limit as well
func (sc *scenario) withCircuitLimits(maxCurrent, maxPower float64, loads ...*scenarioLoad) {
	c, err := circuit.New(util.NewLogger("test"), "test", maxCurrent, maxPower, &scenarioMeter{sc}, 0)
	require.NoError(sc.t, err)

	sc.circuit = c
	sc.site.circuit = c
	for _, l := range loads {
		l.circuit = c
		sc.loads = append(sc.loads, l)
	}
}

// withDynamicCharge sets a charge power entity
func (sc *scenario) withDynamicCharge() {
	sc.site.peak().chargeSet = func(v float64) error { sc.charge = &v; return nil }
}

// cycle runs one site cycle and returns whether a grid charge request passed the gate,
// evcc's circuit check decides after it, see mode
func (sc *scenario) cycle(soc, grid, battery float64) bool {
	site := sc.site

	setBatterySoc(site, soc)
	site.battery.Power = battery
	site.gridPower = grid

	if sc.circuit != nil {
		require.NoError(sc.t, sc.circuit.Update(sc.loads))
	}

	site.updatePeakShaving(site.state())
	sc.drain()
	charge := site.batteryGridChargeRequested(sc.rate)
	sc.skip = site.updateBatteryModePeakAware(charge, false, sc.rate)

	return charge
}

// drain takes the setpoint published so far
func (sc *scenario) drain() {
	for {
		select {
		case p := <-sc.values:
			if v, ok := p.Val.(float64); ok && p.Key == keys.PeakShavingPower {
				sc.peak = &v
				sc.peaks = append(sc.peaks, v)
			}
		default:
			return
		}
	}
}

// clearHoldOffs lets time pass beyond the hold-offs
func (sc *scenario) clearHoldOffs() {
	sc.site.peak().chargePause = time.Time{}
	sc.site.peak().batteryNeeded = time.Time{}
}

func (sc *scenario) mode() api.BatteryMode { return sc.site.GetBatteryMode() }

func val(f *float64) float64 {
	if f == nil {
		return -1
	}
	return *f
}

func TestScenarioDischargeSetpoint(t *testing.T) {
	for _, tc := range []struct {
		name          string
		soc, grid     float64
		battery       float64
		wantPeak      float64
		wantShaving   bool
		wantModeAfter api.BatteryMode
	}{
		{"above reserve: free", 50, 3000, 0, 10000, false, api.BatteryUnknown},
		{"above reserve, big demand: still free", 50, 12000, 0, 10000, false, api.BatteryUnknown},
		{"below reserve, no peak", 25, 3000, 0, 0, true, api.BatteryNormal},
		{"exactly at reserve counts as below", 30, 3000, 0, 0, true, api.BatteryNormal},
		{"below reserve, peak", 25, 8000, 0, 3000, true, api.BatteryNormal},
		{"below reserve, battery already covering", 25, 5000, 3000, 3000, true, api.BatteryNormal},
		{"below reserve, exporting", 25, -2000, 0, 0, true, api.BatteryNormal},
		{"below reserve, battery charging from pv", 25, 0, -2000, 0, true, api.BatteryNormal},
		{"below reserve, huge peak above free value", 25, 20000, 0, 15000, true, api.BatteryNormal},
		{"fractional meter values", 25, 6234.6, 0, 1235, true, api.BatteryNormal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sc := newScenario(t)
			sc.site.lms().socChargeEnabled = false // discharge only

			assert.False(t, sc.cycle(tc.soc, tc.grid, tc.battery))
			assert.Equal(t, tc.wantPeak, val(sc.peak), "discharge setpoint")
			assert.Equal(t, tc.wantShaving, sc.site.peakShavingActive(), "shaving")
			assert.Equal(t, tc.wantModeAfter, sc.mode(), "battery mode")
		})
	}
}

func TestScenarioReserveHysteresis(t *testing.T) {
	sc := newScenario(t)
	sc.site.lms().socChargeEnabled = false

	steps := []struct {
		soc      float64
		shaving  bool
		wantPeak float64
	}{
		{31, false, 10000}, // starts above the reserve: free
		{30, true, 3000},   // drops to the reserve: shaving
		{31, true, 3000},   // inside the 2 % band: still shaving
		{31.9, true, 3000}, // still inside
		{32, false, 10000}, // band left: free again
		{31, false, 10000}, // back inside the band from above: stays free
	}

	for _, st := range steps {
		sc.cycle(st.soc, 8000, 0)
		assert.Equal(t, st.shaving, sc.site.peakShavingActive(), "soc %.1f", st.soc)
		assert.Equal(t, st.wantPeak, val(sc.peak), "soc %.1f", st.soc)
	}
}

func TestScenarioPeakShavingOff(t *testing.T) {
	sc := newScenario(t)
	sc.site.lms().socChargeEnabled = false

	// shaving with a setpoint ...
	sc.cycle(25, 8000, 0)
	assert.Equal(t, 3000.0, val(sc.peak))
	assert.Equal(t, "on", sc.ha.get(haProtSwitch))

	// ... switched off: control is handed back and the battery left alone
	sc.site.peak().enabled = false
	sc.cycle(25, 8000, 0)
	assert.Equal(t, "off", sc.ha.get(haProtSwitch))
	assert.False(t, sc.site.peakShavingActive())
}

func TestScenarioSocGridChargeOnOff(t *testing.T) {
	sc := newScenario(t)

	// 21 %: above the start soc, not yet charging
	assert.False(t, sc.cycle(21, 3000, 0), "21%")

	// 20 %: start soc reached, charges although below the reserve
	assert.True(t, sc.cycle(20, 3000, 0), "20%")
	assert.Equal(t, api.BatteryCharge, sc.mode())
	assert.Equal(t, 0.0, val(sc.peak), "no discharge while charging")

	// the charger itself pushes the grid over the peak limit: keeps charging,
	// the demand without the battery is what counts
	assert.True(t, sc.cycle(25, 1000+6250, -6250), "own charge power")

	// a real peak: charging pauses, the battery shaves
	assert.False(t, sc.cycle(25, 8000+6250, -6250), "peak")
	assert.Equal(t, api.BatteryNormal, sc.mode())
	assert.Equal(t, 3000.0, val(sc.peak))

	// peak over, hold-off still running
	assert.False(t, sc.cycle(25, 3000, 0), "hold-off")

	// hold-off over: charging resumes, the hysteresis kept running meanwhile
	sc.clearHoldOffs()
	assert.True(t, sc.cycle(26, 3000, 0), "resumed")
	assert.Equal(t, api.BatteryCharge, sc.mode())

	// above the reserve, still below the stop soc: charging goes on, and the
	// discharge entity says 0 instead of the free value while it does
	assert.True(t, sc.cycle(50, 3000, 0), "50%")
	assert.Equal(t, 0.0, val(sc.peak), "no discharge while charging above the reserve")

	// a peak above the reserve pauses too, the battery then runs free
	assert.False(t, sc.cycle(50, 8000, 0), "peak above reserve")
	assert.Equal(t, api.BatteryNormal, sc.mode())
	assert.Equal(t, 10000.0, val(sc.peak))

	sc.clearHoldOffs()
	assert.True(t, sc.cycle(79, 3000, 0), "79%")

	// stop soc reached
	assert.False(t, sc.cycle(80, 3000, 0), "80%")
	assert.Equal(t, api.BatteryNormal, sc.mode())

	// dropping back below the stop but above the start does not restart
	assert.False(t, sc.cycle(60, 3000, 0), "60% after stop")
}

func TestScenarioPriceGridCharge(t *testing.T) {
	sc := newScenario(t)
	sc.site.lms().socChargeEnabled = false

	limit := 0.20
	sc.site.batteryGridChargeLimit = &limit

	now := time.Now()
	sc.rate = api.Rate{Start: now.Add(-time.Hour), End: now.Add(time.Hour), Value: 0.15}
	assert.True(t, sc.cycle(50, 3000, 0), "cheap")
	assert.True(t, sc.cycle(50, 3000, -6250), "cheap, charging")
	assert.Equal(t, 0.0, val(sc.peak), "no discharge while charging")

	// the peak pause applies to price-based charging as well
	assert.False(t, sc.cycle(50, 9000, 0), "cheap but peak")

	sc.clearHoldOffs()
	sc.rate.Value = 0.25
	assert.False(t, sc.cycle(50, 3000, 0), "expensive")
}

// TestScenarioCircuitOnOff: evcc's circuit check decides a battery that is switched on
// and off, there is no hold-off and the wallbox does not give way
func TestScenarioCircuitOnOff(t *testing.T) {
	t.Run("fits", func(t *testing.T) {
		sc := newScenario(t)
		sc.withCircuit(22000, &scenarioLoad{title: "wallbox", power: 7000})
		assert.True(t, sc.cycle(20, 3000, 0))
		assert.Equal(t, api.BatteryCharge, sc.mode())
	})

	t.Run("does not fit", func(t *testing.T) {
		sc := newScenario(t)
		wallbox := &scenarioLoad{title: "wallbox", power: 7000}
		sc.withCircuit(12000, wallbox)

		// 7000 + 6250 > 12000
		assert.True(t, sc.cycle(20, 3000, 0), "the request passes the gate")
		assert.Equal(t, api.BatteryHoldDischarge, sc.mode())
		assert.Equal(t, 7000.0, sc.site.lmm().ValidatePower(wallbox, sc.circuit, 7000, 7000))

		// room again
		wallbox.power = 5000
		sc.cycle(20, 3000, 0)
		assert.Equal(t, api.BatteryCharge, sc.mode())
	})

	t.Run("already charging is not re-checked against itself", func(t *testing.T) {
		sc := newScenario(t)
		wallbox := &scenarioLoad{title: "wallbox", power: 7000}
		sc.withCircuit(13250, wallbox)

		// circuit exactly full with the battery drawing 6250
		sc.cycle(20, 3000, 0)
		sc.cycle(20, 3000, -6250)
		assert.Equal(t, api.BatteryCharge, sc.mode())
		sc.cycle(21, 3000, -6250)
		assert.Equal(t, api.BatteryCharge, sc.mode())

		// over the limit
		wallbox.power = 7100
		sc.cycle(21, 3000, -6250)
		assert.Equal(t, api.BatteryHoldDischarge, sc.mode())
	})

	t.Run("unknown charge power does not start, as evcc", func(t *testing.T) {
		sc := newScenario(t)
		sc.site.peak().chargePower = 0 // nothing entered, meter reports no limits
		wallbox := &scenarioLoad{title: "wallbox", power: 21000}
		sc.withCircuit(22000, wallbox)
		sc.cycle(20, 3000, 0)
		assert.Equal(t, api.BatteryHoldDischarge, sc.mode())
	})

	t.Run("no circuit, unknown charge power does not block", func(t *testing.T) {
		sc := newScenario(t)
		sc.site.peak().chargePower = 0
		assert.True(t, sc.cycle(20, 3000, 0))
		assert.Equal(t, api.BatteryCharge, sc.mode())
	})
}

// TestScenarioCircuitCurrent verifies that battery grid charging respects a
// circuit's current limit when its power limit leaves room or is not set: a
// 35 A fuse, the battery's 6250 W draw 9.06 A per phase on three phases
func TestScenarioCircuitCurrent(t *testing.T) {
	t.Run("fits", func(t *testing.T) {
		sc := newScenario(t)
		sc.withCircuitLimits(35, 0, &scenarioLoad{title: "wallbox", power: 11000, current: 16})
		sc.cycle(20, 3000, 0)
		assert.Equal(t, api.BatteryCharge, sc.mode())
	})

	t.Run("current full, power free", func(t *testing.T) {
		sc := newScenario(t)
		sc.withCircuitLimits(35, 50000, &scenarioLoad{title: "wallbox", power: 20700, current: 30})

		// 30 A + 9.06 A > 35 A
		sc.cycle(20, 3000, 0)
		assert.Equal(t, api.BatteryHoldDischarge, sc.mode())
	})

	t.Run("one phase battery", func(t *testing.T) {
		sc := newScenario(t)
		one := 1.0
		sc.site.lms().adv.Phases = &one
		sc.withCircuitLimits(35, 0, &scenarioLoad{title: "wallbox", power: 6900, current: 10})

		// 10 A + 27.2 A on one phase > 35 A, on three phases it would fit
		sc.cycle(20, 3000, 0)
		assert.Equal(t, api.BatteryHoldDischarge, sc.mode())
	})
}

func TestScenarioDynamicCharge(t *testing.T) {
	t.Run("sized below the peak limit", func(t *testing.T) {
		sc := newScenario(t)
		sc.withDynamicCharge()

		for _, st := range []struct {
			name         string
			demand       float64
			charging     float64 // current battery charge power
			want         float64
			wantCharging bool
		}{
			{"1 kW demand", 1000, 0, 4000, true},
			// the grid meter includes the charging, the setpoint must not chase it
			{"stable while charging", 1000, 4000, 4000, true},
			{"demand rises", 2500, 4000, 2500, true},
			{"low demand, capped at the charge power", -3000, 2500, 6250, true},
			{"less than the minimum left", 4600, 2500, 0, false},
		} {
			got := sc.cycle(20, st.demand+st.charging, -st.charging)
			assert.Equal(t, st.wantCharging, got, st.name)
			assert.Equal(t, st.want, val(sc.charge), st.name)
		}
	})

	t.Run("peak pauses and writes zero", func(t *testing.T) {
		sc := newScenario(t)
		sc.withDynamicCharge()

		assert.True(t, sc.cycle(20, 1000, 0))
		assert.Equal(t, 4000.0, val(sc.charge))

		assert.False(t, sc.cycle(20, 8000+4000, -4000))
		assert.Equal(t, 0.0, val(sc.charge))
		assert.Equal(t, 3000.0, val(sc.peak))
		assert.Equal(t, api.BatteryNormal, sc.mode())
	})

	t.Run("peak shaving off: full power", func(t *testing.T) {
		sc := newScenario(t)
		sc.withDynamicCharge()
		sc.site.peak().enabled = false

		assert.True(t, sc.cycle(20, 9000, 0))
		assert.Equal(t, 6250.0, val(sc.charge))
	})

	t.Run("circuit full: setpoint 0, evcc holds", func(t *testing.T) {
		sc := newScenario(t)
		sc.withDynamicCharge()
		wallbox := &scenarioLoad{title: "wallbox", power: 7000}
		sc.withCircuit(9000, wallbox)

		// the 4000 W the peak limit leaves do not fit, the setpoint is not trimmed to the 2000 W left
		assert.True(t, sc.cycle(20, 1000, 0))
		assert.Equal(t, 0.0, val(sc.charge))
		assert.Equal(t, api.BatteryHoldDischarge, sc.mode())

		// room: only the peak limit trims
		wallbox.power = 2000
		assert.True(t, sc.cycle(20, 1000, 0))
		assert.Equal(t, 4000.0, val(sc.charge))
		assert.Equal(t, api.BatteryCharge, sc.mode())

		// over the limit while charging
		wallbox.power = 5200
		assert.True(t, sc.cycle(20, 5000, -4000))
		assert.Equal(t, 0.0, val(sc.charge))
		assert.Equal(t, api.BatteryHoldDischarge, sc.mode())
	})

	// the peak limit is a limit of evcc's circuit check too: the battery is trimmed to it,
	// throttled before evcc stops it, and stopped when it does not follow
	t.Run("peak limit at the circuit", func(t *testing.T) {
		type step struct {
			name             string
			demand, charging float64
			want             float64
			mode             api.BatteryMode
			skip             bool // the loadpoint is not updated in this cycle
		}

		for _, tc := range []struct {
			name   string
			off    bool // the fork's peak shaving
			target float64
			slot   float64 // budget of the running slot
			steps  []step
		}{
			{"same limit", false, 5000, 5000, []step{
				{"starts trimmed", 1000, 0, 3900, api.BatteryCharge, true},
				{"goes on at the limit", 1000, 3900, 3900, api.BatteryCharge, false},
				{"throttled", 2000, 3900, 2900, api.BatteryCharge, true},
				{"settled", 2000, 2900, 2900, api.BatteryCharge, false},
				{"less than the minimum left", 4600, 2900, 0, api.BatteryNormal, true},
			}},
			{"does not follow", false, 5000, 5000, []step{
				{"starts trimmed", 1000, 0, 3900, api.BatteryCharge, true},
				{"throttled, not skipped twice in a row", 2000, 3900, 2900, api.BatteryCharge, false},
				{"still at 3900 W", 2000, 3900, 0, api.BatteryHoldDischarge, true},
				{"starts again", 2000, 0, 2900, api.BatteryCharge, true},
				{"still at 3900 W again", 2000, 3900, 0, api.BatteryHoldDischarge, false},
			}},
			{"from discharging", true, 4500, 4500, []step{{"the discharge ends", 3000, -3000, 1400, api.BatteryCharge, true}}},
			{"lower in evcc", false, 4500, 4500, []step{{"trimmed to it", 1000, 0, 3400, api.BatteryCharge, true}}},
			{"slot budget below the target", true, 8000, 4500, []step{
				{"trimmed to it", 1000, 0, 3400, api.BatteryCharge, true},
				{"settled", 1000, 3400, 3400, api.BatteryCharge, false},
				{"gives way alone", 2000, 3400, 2400, api.BatteryCharge, true},
			}},
			{"peak shaving off", true, 4500, 4500, []step{{"trimmed to it", 1000, 0, 3400, api.BatteryCharge, true}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sc := newScenario(t)
				sc.withDynamicCharge()
				home := &scenarioLoad{title: "home"}
				sc.withCircuit(0, home)
				sc.circuit.SetPeakLimiter(gridPeakLimiter(sc.site.GetGridPeakTarget), gridPeakLimiter(sc.site.getGridPeakLimit))
				sc.site.gridPeakTarget, sc.site.gridPeakLimit = tc.target, tc.slot
				sc.site.peak().enabled = !tc.off

				for _, st := range tc.steps {
					home.power = st.demand + min(0, st.charging) // the circuit's meter sees a discharge
					sc.cycle(20, st.demand+st.charging, -st.charging)
					assert.Equal(t, st.want, val(sc.charge), st.name)
					assert.Equal(t, st.mode, sc.mode(), st.name)
					assert.Equal(t, st.skip, sc.skip, st.name)
				}
			})
		}
	})

	// what the last setpoint was lowered by does not count once the entity is gone
	t.Run("entity removed: evcc stops at the limit", func(t *testing.T) {
		sc := newScenario(t)
		sc.withDynamicCharge()
		home := &scenarioLoad{title: "home", power: 1000}
		sc.withCircuit(9000, home)

		sc.cycle(20, 1000, 0)
		home.power = 2000
		sc.cycle(20, 2000+4000, -4000)
		require.Equal(t, 3000.0, val(sc.charge))

		sc.site.peak().chargeSet = nil
		home.power = 5500
		sc.site.peak().enabled = false
		sc.cycle(20, 5500+4000, -4000)
		assert.Equal(t, api.BatteryHoldDischarge, sc.mode())
	})

	t.Run("hems dimmed: setpoint 0", func(t *testing.T) {
		sc := newScenario(t)
		sc.withDynamicCharge()
		h := api.NewMockHEMS(gomock.NewController(t))
		h.EXPECT().MaxConsumptionPower().Return(new(4200.0)).AnyTimes()
		h.EXPECT().CurtailedPercent().Return(nil).AnyTimes()
		sc.site.hems = h

		sc.cycle(20, 1000, 0)
		assert.Equal(t, 0.0, val(sc.charge))
		assert.Equal(t, api.BatteryHoldDischarge, sc.mode())
	})

	// evcc holds the battery for another reason: no setpoint either
	t.Run("held through the api: setpoint 0", func(t *testing.T) {
		sc := newScenario(t)
		sc.withDynamicCharge()
		sc.site.batteryModeExternal = api.BatteryHoldDischarge

		sc.cycle(20, 1000, 0)
		assert.Equal(t, 0.0, val(sc.charge))
	})

	t.Run("unknown charge power: no charging", func(t *testing.T) {
		sc := newScenario(t)
		sc.withDynamicCharge()
		sc.site.peak().chargePower = 0

		assert.False(t, sc.cycle(20, 1000, 0))
		assert.Equal(t, 0.0, val(sc.charge))
	})

	t.Run("stop writes zero", func(t *testing.T) {
		sc := newScenario(t)
		sc.withDynamicCharge()

		assert.True(t, sc.cycle(20, 1000, 0))
		assert.False(t, sc.cycle(80, 1000, 0))
		assert.Equal(t, 0.0, val(sc.charge))
	})
}

func TestScenarioSettingsValidation(t *testing.T) {
	sc := newScenario(t)
	site := sc.site

	for _, tc := range []struct {
		limit float64
		ok    bool
	}{
		{1999, false}, {2000, true}, {2250, true}, {2500, true}, {20000, true}, {20500, false},
	} {
		assert.Equal(t, tc.ok, site.SetPeakShavingLimit(tc.limit) == nil, "limit %.0f", tc.limit)
	}

	for _, tc := range []struct {
		soc float64
		ok  bool
	}{
		{0, false}, {5, true}, {95, true}, {100, false},
	} {
		assert.Equal(t, tc.ok, site.SetPeakShavingReserve(tc.soc) == nil, "reserve %.0f", tc.soc)
	}

	for _, tc := range []struct {
		power float64
		ok    bool
	}{
		{-1, false}, {0, true}, {6250, true}, {20000, true}, {20001, false},
	} {
		assert.Equal(t, tc.ok, site.SetPeakShavingChargePower(tc.power) == nil, "charge power %.0f", tc.power)
	}

	// start 20 / stop 80
	assert.Error(t, site.SetBatterySocGridChargeStart(80), "start at stop")
	assert.Error(t, site.SetBatterySocGridChargeStop(20), "stop at start")
	assert.NoError(t, site.SetBatterySocGridChargeStart(79))
	assert.NoError(t, site.SetBatterySocGridChargeStop(100))
	assert.Error(t, site.SetBatterySocGridChargeStart(-1))
	assert.Error(t, site.SetBatterySocGridChargeStop(101))

	assert.Error(t, site.SetPeakShavingChargeEntity("switch.battery"), "wrong domain")

	config.Reset()
	t.Cleanup(config.Reset)
	lp := NewLoadpoint(util.NewLogger("lp"), settings.NewDatabaseSettingsAdapter("lp"))
	require.NoError(t, config.Loadpoints().Add(config.NewStaticDevice(config.Named{Name: "lp"}, loadpoint.API(lp))))

	assert.NoError(t, site.SetLmPriority("lp", 0))
	assert.NoError(t, site.SetLmPriority("lp", 10))
	assert.Equal(t, 10, lp.GetPriority())
	assert.Error(t, site.SetLmPriority("lp", 11))
	assert.Error(t, site.SetLmPriority("lp", -1))
	assert.Error(t, site.SetLmPriority("no-such-loadpoint", 1))

	// switching on without the peak shaving entities is refused
	site.peak().protSwitch = ""
	site.peak().enabled = false
	assert.Error(t, site.SetPeakShaving(true))
}
