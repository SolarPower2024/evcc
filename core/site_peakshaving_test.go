package core

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/peak"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/homeassistant"
	"github.com/evcc-io/evcc/util/request"
	jww "github.com/spf13/jwalterweatherman"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPeakPausesGridCharge verifies that grid charging gives way to a running
// demand peak, stays off for the hold-off, and is never blocked by the charge
// power itself
func TestPeakPausesGridCharge(t *testing.T) {
	site := &Site{log: util.NewLogger("test")}

	s := site.peak()
	setPeakLimit(site, 5000)
	externalControl(s)

	// peak shaving off: nothing to give way to
	s.demand = 8000
	assert.False(t, site.peakPausesGridCharge())

	s.enabled = true

	// the charger alone may exceed the limit, only the demand without it counts
	s.demand = 1000
	assert.False(t, site.peakPausesGridCharge())

	// a peak pauses charging ...
	s.demand = 6000
	assert.True(t, site.peakPausesGridCharge())

	// ... and it stays paused for the hold-off after the peak is over
	s.demand = 1000
	assert.True(t, site.peakPausesGridCharge())

	// once the hold-off has run out, charging may resume
	s.chargePause = time.Now().Add(-time.Second)
	assert.False(t, site.peakPausesGridCharge())
}

// testLogger returns a logger writing every line to w
func testLogger(buf io.Writer) *util.Logger {
	return &util.Logger{Notepad: jww.NewNotepad(jww.LevelTrace, jww.LevelTrace, buf, io.Discard, "", 0)}
}

// TestPeakWriteErrorLoggedOnce verifies that the same error is logged once as an
// error and then at debug level, a different one is logged again, and a write
// landing again is logged once
func TestPeakWriteErrorLoggedOnce(t *testing.T) {
	var buf bytes.Buffer

	site := &Site{log: testLogger(&buf)}

	var err error
	set := func(float64) error { return err }

	count := func(level string) int { return strings.Count(buf.String(), level) }

	err = errors.New("rejected")
	for range 10 {
		assert.False(t, site.writeOutput("peak shaving", "W", set, 2000))
	}
	assert.Equal(t, 1, count("ERROR"))
	assert.Equal(t, 9, count("DEBUG"))

	// another error is a new line
	err = errors.New("unreachable")
	for range 3 {
		site.writeOutput("peak shaving", "W", set, 2000)
	}
	assert.Equal(t, 2, count("ERROR"))

	// another output has its own state
	site.writeOutput("grid charge power", "W", set, 0)
	assert.Equal(t, 3, count("ERROR"))

	// a landing write is reported once
	err = nil
	for range 3 {
		assert.True(t, site.writeOutput("peak shaving", "W", set, 2000))
	}
	assert.Equal(t, 1, count("INFO"))
	assert.Contains(t, buf.String(), "peak shaving: write 2000W ok again")

	// and the next failure is an error again
	err = errors.New("unreachable")
	site.writeOutput("peak shaving", "W", set, 2000)
	assert.Equal(t, 4, count("ERROR"))
}

// statusError returns the error of a failed request with the response body
func statusError(t *testing.T, code int, path, body string) error {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	req, err := http.NewRequest(http.MethodPost, srv.URL+path, nil)
	require.NoError(t, err)

	_, err = (&request.Helper{Client: srv.Client()}).DoBody(req)
	require.Error(t, err)

	return err
}

// TestPeakWriteErrorBody verifies that the response of the server is part of the
// logged error, on one line and shortened, and that a general 500 of Home
// Assistant points to its log
func TestPeakWriteErrorBody(t *testing.T) {
	err := statusError(t, http.StatusInternalServerError, "/api/services/number/set_value", "500 Internal Server Error\n\nServer got itself in trouble")
	text := writeErrorText(err)
	assert.Contains(t, text, "unexpected status: 500")
	assert.Contains(t, text, ": 500 Internal Server Error Server got itself in trouble")
	assert.NotContains(t, text, "\n")
	assert.True(t, strings.HasSuffix(text, " (details in the Home Assistant log)"), text)

	// shortened
	err = statusError(t, http.StatusBadRequest, "/api/services/number/set_value", strings.Repeat("x", 500))
	text = writeErrorText(err)
	assert.Contains(t, text, strings.Repeat("x", maxErrorBody)+"...")
	assert.NotContains(t, text, strings.Repeat("x", maxErrorBody+1))
	assert.NotContains(t, text, "Home Assistant log", "only a 500")

	// a 500 elsewhere is no service call
	err = statusError(t, http.StatusInternalServerError, "/api/states/number.x", "")
	assert.NotContains(t, writeErrorText(err), "Home Assistant log")

	// a plain error stays as it is
	assert.Equal(t, "boom", writeErrorText(errors.New("boom")))
}

// TestPeakEntityRemovedHandsBack verifies that removing the charge power entity
// while grid charging runs does not leave it on its last setpoint
func TestPeakEntityRemovedHandsBack(t *testing.T) {
	sc := newScenario(t)
	sc.withDynamicCharge()

	s := sc.site.peak()

	// below the reserve and grid charging
	assert.True(t, sc.cycle(20, 1000, 0))
	assert.Equal(t, 0.0, val(sc.peak))
	assert.Equal(t, 4000.0, sc.charge())

	require.NoError(t, sc.site.SetPeakShavingChargeEntity(""))
	assert.Equal(t, 0.0, sc.charge())
	assert.False(t, sc.site.chargePowerControlled())
	assert.Equal(t, 0.0, s.chargeSetpoint, "overview setpoint")
}

// TestBatteryChargeSetpoint verifies the controlled grid charge power: trimmed
// to the room below the peak limit, zero below the minimum, and the full
// expected power while peak shaving is off
func TestBatteryChargeSetpoint(t *testing.T) {
	site := &Site{log: util.NewLogger("test")}

	s := site.peak()
	setPeakLimit(site, 5000)
	setGridChargePower(site, 6250)
	externalControl(s)

	tc := []struct {
		name    string
		enabled bool
		demand  float64
		want    float64
	}{
		{"peak shaving off, full power", false, 1000, 6250},
		{"room below the limit", true, 1000, 4000},
		{"plenty of room, capped at the charge power", true, -3000, 6250},
		{"less than the minimum left", true, 4700, 0},
		{"demand above the limit", true, 6000, 0},
		{"fractions dropped", true, 1234.6, 3765},
	}

	for _, tc := range tc {
		t.Run(tc.name, func(t *testing.T) {
			s.enabled = tc.enabled
			s.demand = tc.demand
			assert.Equal(t, tc.want, site.batteryChargeSetpoint())
		})
	}

	// without any charge power to go by, nothing is charged
	setGridChargePower(site, 0)
	s.enabled = false
	assert.Equal(t, 0.0, site.batteryChargeSetpoint())
}

// TestChargeValueWrittenEveryCycle verifies that the charge setpoint reaches the
// entity every time, also when unchanged: a value changed by hand is corrected
func TestChargeValueWrittenEveryCycle(t *testing.T) {
	site := &Site{log: util.NewLogger("test")}
	ha := newFakeHA()

	s := site.peak()
	s.chargeEntity, s.conn = haChargeNum, fakeConnection(ha)

	for _, v := range []float64{4000, 4000, 0, 0} {
		ha.set(haChargeNum, "100")
		site.writeChargeValue(v)
		assert.Equal(t, []string{fmt.Sprintf("set_value %s %.0f", haChargeNum, v)}, ha.take())
	}

	site.writeChargeValue(4009)
	assert.Equal(t, "4000", ha.get(haChargeNum), "rounded down, it has to stay below the limit")

	assert.True(t, site.chargePowerControlled())
}

// TestPeakWithoutConnection verifies that the stored entities without a connection to Home
// Assistant (outside the add-on) count as not set up: no peak shaving, grid charging is
// switched on and off
func TestPeakWithoutConnection(t *testing.T) {
	freshSettings(t)
	t.Setenv(homeassistant.SupervisorToken, "")

	for key, v := range map[string]string{
		keys.PeakShavingBatteryType:  batteryTypeMarstek,
		keys.PeakShavingChargeEntity: haChargeNum,
		keys.PeakShavingProtSwitch:   haProtSwitch,
		keys.PeakShavingProtLimit:    haProtLimit,
		keys.PeakShavingProtSoc:      haProtSoc,
	} {
		settings.SetString(key, v)
	}

	site := &Site{log: util.NewLogger("test")}
	site.restorePeakSettings()

	assert.Equal(t, batteryTypeMarstek, site.GetPeakShavingBatteryType())
	assert.Equal(t, haChargeNum, site.GetPeakShavingChargeEntity())
	assert.Equal(t, haProtSwitch, site.GetPeakShavingProtSwitch())
	assert.Equal(t, haProtLimit, site.GetPeakShavingProtLimit())
	assert.Equal(t, haProtSoc, site.GetPeakShavingProtSoc())
	assert.False(t, site.peakConfigured())
	assert.False(t, site.chargePowerControlled())
	assert.Error(t, site.SetPeakShavingProtLimit("number.other"), "no number without a connection")
	assert.Equal(t, haProtLimit, site.GetPeakShavingProtLimit())
}

// TestPeakValueWrittenEveryCycle replays the log of a peak shaving run with
// constant values: 8160W grid, 6250W battery, soc below the reserve. The
// setpoint is computed in every cycle (shown, not written), the unchanged charge
// power has to be written in every cycle, so a value changed in Home Assistant
// does not stick.
func TestPeakValueWrittenEveryCycle(t *testing.T) {
	sc := newScenario(t)
	sc.withDynamicCharge()
	setPeakLimit(sc.site, 10000)

	for range 3 {
		sc.ha.set(haChargeNum, "100")
		sc.ha.take()
		sc.cycle(20, 8160, 6250)
		assert.Equal(t, []string{"set_value " + haChargeNum + " 0"}, withoutProt(sc.ha.take()), "the peak pauses grid charging")
	}

	assert.Equal(t, []float64{4410, 4410, 4410}, sc.peaks)
}

// TestPeakMetersLost verifies that the meters failing end the reserve after
// peak.MaxGap and pause grid charging, until the meters are back
func TestPeakMetersLost(t *testing.T) {
	sc := newScenario(t)
	clk := clock.NewMock()

	s := sc.site.peak()
	s.clock = clk

	// below the reserve, no peak: no discharge, soc-based grid charging runs
	assert.True(t, sc.cycle(20, 3000, 0))
	assert.Equal(t, []float64{0}, sc.peaks)

	// the meters fail: updatePeakShaving no longer runs, the rest of the cycle does
	failed := func() bool {
		clk.Add(30 * time.Second)
		charge := sc.site.batteryGridChargeRequested(sc.rate)
		sc.site.updateBatteryModePeakAware(charge, false, sc.rate)
		return charge
	}

	// up to peak.MaxGap nothing changes
	for range 4 {
		assert.True(t, failed())
	}
	assert.True(t, sc.site.peakShavingActive())
	assert.False(t, s.metersLost)

	// beyond it: no reserve, no grid charging
	assert.False(t, failed())
	assert.False(t, failed())
	assert.False(t, sc.site.peakShavingActive())
	assert.True(t, s.metersLost)
	assert.Equal(t, []float64{0}, sc.peaks, "no setpoint without meters")

	// meters back: the setpoint again
	clk.Add(30 * time.Second)
	sc.cycle(20, 3000, 0)
	assert.Equal(t, []float64{0, 0}, sc.peaks)
	assert.False(t, s.metersLost)
	assert.True(t, sc.site.peakShavingActive())
}

// peakWindowSite returns a site with a mock clock at the given minute of a window
func peakWindowSite(t *testing.T, minute int) (*Site, *clock.Mock) {
	t.Helper()

	clk := clock.NewMock()
	clk.Set(time.Date(2026, 9, 25, 10, minute, 0, 0, time.UTC))

	site := &Site{log: util.NewLogger("test")}
	site.custom.peak.clock = clk
	setPeakLimit(site, 5000)

	return site, clk
}

// energyStep advances the clock by 30s and updates the window with the grid
// power and the grid meter's counter, nil = meter without counter
func energyStep(site *Site, clk *clock.Mock, grid float64, meter *float64) {
	clk.Add(30 * time.Second)
	site.setPeakGridEnergy(meter, true)
	site.updatePeakWindow(grid, 0)
}

func kWh(v float64) *float64 { return &v }

// TestPeakWindowSources verifies the order of the energy sources: grid meter,
// then grid power
func TestPeakWindowSources(t *testing.T) {
	site, clk := peakWindowSite(t, 0)
	s := site.peak()

	// the grid meter's counter wins: 0.05kWh in 30s is 6kW, whatever the power says
	energyStep(site, clk, 0, kWh(100))
	energyStep(site, clk, 0, kWh(100.05))
	assert.InDelta(t, 180000, s.window.DrawnWs, 0.001)
	assert.Equal(t, peak.SourceMeter, s.window.Source)

	// without a meter counter the grid power is used
	energyStep(site, clk, 1000, nil)
	assert.InDelta(t, 180000+30000, s.window.DrawnWs, 0.001)
	assert.Equal(t, peak.SourcePower, s.window.Source)

	// the counter's return is a new baseline, so nothing is counted twice
	energyStep(site, clk, 2000, kWh(100.2))
	assert.InDelta(t, 210000+60000, s.window.DrawnWs, 0.001)
	energyStep(site, clk, 0, kWh(100.225))
	assert.InDelta(t, 270000+90000, s.window.DrawnWs, 0.001)
	assert.Equal(t, peak.SourceMeter, s.window.Source)
}

// TestPeakReserveKeepsExternalMode: below the reserve peak shaving keeps the
// battery in normal mode, but a mode set from outside through the api is left
// to upstream, which applies it
func TestPeakReserveKeepsExternalMode(t *testing.T) {
	sc := newScenario(t)
	sc.site.lms().socChargeEnabled = false

	// below the reserve, hold (e.g. from discharge control) gives way to normal
	sc.site.SetBatteryMode(api.BatteryHoldDischarge)
	sc.cycle(25, 3000, 0)
	assert.Equal(t, api.BatteryNormal, sc.mode())

	// an external mode wins, set as the api does (with its timer)
	require.NoError(t, sc.site.SetBatteryModeExternal(api.BatteryHoldDischarge))
	sc.cycle(25, 3000, 0)
	assert.Equal(t, api.BatteryHoldDischarge, sc.mode())
}

// TestPeakReserveKeepsEvHold: below the reserve upstream's hold for a fast
// charging vehicle stays (both controllers still cover peaks while held), ends
// with the fast charging, and without discharge control normal stays
func TestPeakReserveKeepsEvHold(t *testing.T) {
	sc := newScenario(t)
	sc.site.lms().socChargeEnabled = false

	lp := &Loadpoint{log: util.NewLogger("lp"), mode: api.ModeNow, status: api.StatusC}
	sc.site.loadpoints = []*Loadpoint{lp}

	// discharge control off: below the reserve the battery stays normal
	sc.cycle(15, 3000, 0)
	assert.True(t, sc.site.peakShavingActive())
	assert.Equal(t, api.BatteryNormal, sc.mode())

	// discharge control on: the fast charging vehicle holds the battery
	sc.site.batteryDischargeControl = true
	sc.cycle(15, 3000, 0)
	assert.Equal(t, api.BatteryHoldDischarge, sc.mode())
	sc.cycle(15, 3000, 0)
	assert.Equal(t, api.BatteryHoldDischarge, sc.mode(), "the hold stays while fast charging")

	// fast charging ends: back to normal for the reserve
	lp.mode = api.ModePV
	sc.cycle(15, 3000, 0)
	assert.Equal(t, api.BatteryNormal, sc.mode())

	// a pause of the vehicle releases the hold as well
	lp.mode = api.ModeNow
	sc.cycle(15, 3000, 0)
	assert.Equal(t, api.BatteryHoldDischarge, sc.mode())
	lp.status = api.StatusB
	sc.cycle(15, 3000, 0)
	assert.Equal(t, api.BatteryNormal, sc.mode())
}

// TestPeakReserveKeepsEvHoldGridDischarge: upstream also holds a fast charging
// vehicle while grid discharge is active, without discharge control; below the
// reserve that hold stays as well
func TestPeakReserveKeepsEvHoldGridDischarge(t *testing.T) {
	sc := newScenario(t)
	sc.site.lms().socChargeEnabled = false
	sc.site.loadpoints = []*Loadpoint{{log: util.NewLogger("lp"), mode: api.ModeNow, status: api.StatusC}}

	sc.cycle(15, 3000, 0)
	assert.Equal(t, api.BatteryNormal, sc.mode())

	sc.site.updateBatteryModePeakAware(false, true, sc.rate)
	assert.Equal(t, api.BatteryHoldDischarge, sc.mode())
}

// TestPeakReserveEvHoldNotAutomatic: with the optimizer in automatic mode the
// reserve keeps the battery normal for a fast charging vehicle as before
func TestPeakReserveEvHoldNotAutomatic(t *testing.T) {
	sc := newScenario(t)
	sc.site.lms().socChargeEnabled = false
	sc.site.batteryDischargeControl = true
	sc.site.loadpoints = []*Loadpoint{{log: util.NewLogger("lp"), mode: api.ModeNow, status: api.StatusC}}

	enableAutomatic(t)
	require.True(t, sc.site.Automatic())

	sc.site.SetBatteryMode(api.BatteryHoldDischarge)
	sc.cycle(15, 3000, 0)
	assert.Equal(t, api.BatteryNormal, sc.mode())
	assert.False(t, sc.site.upstreamHoldsBattery(true, sc.rate))
}

// TestPeakReserveGridChargeBeatsEvHold: soc-based grid charging below the reserve
// still wins over the hold of a fast charging vehicle, as upstream decides
func TestPeakReserveGridChargeBeatsEvHold(t *testing.T) {
	sc := newScenario(t)
	sc.site.batteryDischargeControl = true
	sc.site.loadpoints = []*Loadpoint{{log: util.NewLogger("lp"), mode: api.ModeNow, status: api.StatusC}}

	assert.True(t, sc.cycle(15, 3000, 0))
	assert.Equal(t, api.BatteryCharge, sc.mode())
}

// TestNumberWrite verifies that a value the entity already holds is not written
// again, while an unavailable entity and a real change are
func TestNumberWrite(t *testing.T) {
	r := peak.Range{Min: 0, Max: 15360, Step: 10}

	tc := []struct {
		name    string
		current string
		val     float64
		up      bool
		want    float64
		write   bool
	}{
		{"unchanged free value", "10000.0", 10000, true, 10000, false},
		{"rounded onto the held value", "4540", 4531, true, 4540, false},
		{"one step changed", "4540", 4545, true, 4550, true},
		{"stop lands", "40", 0, false, 0, true},
		{"unavailable", "unavailable", 4540, true, 4540, true},
	}

	for _, tc := range tc {
		t.Run(tc.name, func(t *testing.T) {
			val, write := numberWrite(r, tc.current, tc.val, tc.up)
			assert.Equal(t, tc.want, val)
			assert.Equal(t, tc.write, write)
		})
	}
}

// spikeThenHouse meters a window from its start: the car draws 6 kW for 8
// minutes, then the house 500 W until 13 minutes
func spikeThenHouse(site *Site, clk *clock.Mock) {
	site.setPeakGridEnergy(nil, true)
	site.updatePeakWindow(6000, 0) // the first sample of the window

	for range 16 {
		energyStep(site, clk, 6000, nil)
	}
	for range 10 {
		energyStep(site, clk, 500, nil)
	}
}

// TestChargeSetpointWindowBudget replays a spike early in the window: a car draws
// 6 kW from the grid for 8 minutes, then the house needs 500 W. The window allows
// 833 W for the rest, so grid charging with the battery's 1800 W would end the
// window above the limit; it stays off until the window has room.
func TestChargeSetpointWindowBudget(t *testing.T) {
	site, clk := peakWindowSite(t, 0)

	s := site.peak()
	s.enabled = true
	setPeakLimit(site, 3500)
	setGridChargePower(site, 1800)
	externalControl(s)

	spikeThenHouse(site, clk)
	s.demand = 500

	assert.InDelta(t, 833, s.window.Allowed, 1, "the window's rest")
	assert.Zero(t, site.batteryChargeSetpoint(), "333 W of room is below the minimum")
	assert.False(t, site.peakPausesGridCharge(), "the house alone fits")

	// a larger load: above what the window allows, though below the limit
	s.demand = 1200
	assert.True(t, site.peakPausesGridCharge())
	assert.Zero(t, site.batteryChargeSetpoint())

	// the charge power is trimmed to the room under the window's allowed power
	s.chargePause = time.Time{}
	s.demand = 100
	setGridChargePower(site, 6250)
	assert.False(t, site.peakPausesGridCharge())
	assert.Equal(t, 733.0, site.batteryChargeSetpoint(), "833 - 100 W")
}

// A window with budget left over never allows more than the fixed limit.
func TestChargeSetpointWindowBudgetAboveLimit(t *testing.T) {
	site, clk := peakWindowSite(t, 0)

	s := site.peak()
	s.enabled = true
	setPeakLimit(site, 3500)
	setGridChargePower(site, 6250)
	externalControl(s)

	site.setPeakGridEnergy(nil, true)
	site.updatePeakWindow(500, 0) // the first sample of the window
	for range 2 {
		energyStep(site, clk, 500, nil)
	}
	s.demand = 500

	assert.Greater(t, s.window.Allowed, 3500.0, "unused budget lifts the allowed power")
	assert.Equal(t, 3000.0, site.batteryChargeSetpoint(), "limit - demand")
	assert.False(t, site.peakPausesGridCharge())

	s.demand = 3600
	assert.True(t, site.peakPausesGridCharge(), "above the limit")
}

// Without a metered current window the fixed limit applies: before its first
// sample, and while the meters fail.
func TestChargeSetpointWindowStale(t *testing.T) {
	site, clk := peakWindowSite(t, 0)

	s := site.peak()
	s.enabled = true
	setPeakLimit(site, 3500)
	setGridChargePower(site, 1800)
	externalControl(s)

	spikeThenHouse(site, clk)
	s.demand = 500
	require.Zero(t, site.batteryChargeSetpoint(), "window used up")

	// the next window began, the cycle did not meter it yet
	clk.Add(3 * time.Minute)
	assert.Equal(t, 1800.0, site.batteryChargeSetpoint(), "the old window's budget no longer counts")

	// the meters failed: charging pauses, the headroom is the fixed one
	clk.Set(time.Date(2026, 9, 25, 10, 13, 0, 0, time.UTC))
	s.updated = clk.Now().Add(-5 * time.Minute)
	headroom, ok := site.peakChargeHeadroom()
	assert.True(t, ok)
	assert.Equal(t, 3000.0, headroom)
	assert.True(t, site.peakPausesGridCharge())
}

// TestPeakShavingOffWithoutBattery: turning off needs no battery, so clearing an
// entity after the battery went away is no error; turning on still is
func TestPeakShavingOffWithoutBattery(t *testing.T) {
	noSettingsDB(t)
	keepSettings(t)

	site := &Site{log: util.NewLogger("test")}
	s := site.peak()
	s.enabled = true

	require.NoError(t, site.SetPeakShaving(false))
	assert.False(t, site.GetPeakShaving())
	require.NoError(t, site.SetBatterySocGridCharge(false))

	assert.ErrorIs(t, site.SetPeakShaving(true), ErrBatteryNotConfigured)
	assert.ErrorIs(t, site.SetBatterySocGridCharge(true), ErrBatteryControlNotAvailable)

	// clearing the entities ends up in SetPeakShaving(false)
	s.batteryType = batteryTypeMarstek
	s.protSwitch, s.protSoc = "switch.prot", "number.soc"
	require.NoError(t, site.SetPeakShavingProtSwitch(""))
	s.protSoc = "number.soc"
	require.NoError(t, site.SetPeakShavingProtSoc(""))

	assert.NotPanics(t, site.applyOmni)
}

// TestPeakReserveExternalModeLapses: an external mode that lapses while the peak
// reserve holds the battery is handed back in the control loop and the battery
// returns to normal mode, also for the next external mode.
func TestPeakReserveExternalModeLapses(t *testing.T) {
	sc := newScenario(t)
	site := sc.site
	site.lms().socChargeEnabled = false

	// below the reserve, the battery in normal mode
	sc.cycle(25, 3000, 0)
	require.Equal(t, api.BatteryNormal, sc.mode())

	lapse := func() {
		site.Lock()
		site.batteryModeExternalTimer = time.Now().Add(-2 * time.Minute)
		site.Unlock()
	}

	for range 2 {
		require.NoError(t, site.SetBatteryModeExternal(api.BatteryHoldDischarge))
		sc.cycle(25, 3000, 0)
		require.Equal(t, api.BatteryHoldDischarge, sc.mode(), "the external mode is the caller's decision")

		// lapsed: the next cycle hands it back and the battery returns to normal
		lapse()
		sc.cycle(25, 3000, 0)
		assert.Equal(t, api.BatteryUnknown, site.GetBatteryModeExternal(), "external mode handed back")
		assert.Equal(t, api.BatteryNormal, sc.mode(), "battery back in normal mode")
	}
}

// TestPeakReserveExternalModeCleared: an external mode cleared through the api while the
// battery is already normal leaves evcc's timer. The reserve clears it, otherwise evcc
// keeps requiring normal mode and does not see its own hold.
func TestPeakReserveExternalModeCleared(t *testing.T) {
	sc := newScenario(t)
	site := sc.site
	site.lms().socChargeEnabled = false

	require.NoError(t, site.SetBatteryModeExternal(api.BatteryNormal))
	sc.cycle(25, 3000, 0)
	require.Equal(t, api.BatteryNormal, sc.mode())

	require.NoError(t, site.SetBatteryModeExternal(api.BatteryUnknown))
	sc.cycle(25, 3000, 0)

	site.RLock()
	defer site.RUnlock()
	assert.True(t, site.batteryModeExternalTimer.IsZero(), "external control ended")
}

// TestPeakLimitChangeSameCycle: a changed limit counts for the window in the
// cycle it is changed in, not one cycle later. With the old limit of 20 kW the
// window would allow 40 kW after 10 quiet minutes, more than the 2 x 13.5 kW
// the new limit allows at most.
func TestPeakLimitChangeSameCycle(t *testing.T) {
	sc := newScenario(t)
	clk := clock.NewMock()
	s := sc.site.peak()
	s.clock = clk
	setPeakLimit(sc.site, 20000)

	for range 20 {
		clk.Add(30 * time.Second)
		sc.cycle(20, 0, 0)
	}
	require.InDelta(t, 40000, s.window.Allowed, 1, "twice the limit of 20 kW")

	require.NoError(t, sc.site.SetGridPeakBaseline(13500))
	clk.Add(30 * time.Second)
	sc.cycle(20, 0, 0)

	assert.Equal(t, 13500.0, sc.site.GetPeakShavingLimit())
	assert.LessOrEqual(t, s.window.Allowed, 27000.0, "the new limit counts at once")
}
