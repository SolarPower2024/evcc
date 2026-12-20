package core

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const haWindowSwitch = "input_boolean.peak_window"

// withWindowSwitch adds the window switch in Home Assistant, off
func withWindowSwitch(sc *scenario, ha *fakeHA) {
	ha.mu.Lock()
	ha.states[haWindowSwitch] = &haEntity{"off", map[string]any{}}
	ha.mu.Unlock()

	sc.site.peak().windowSwitch = haWindowSwitch
}

// drawAbove runs five minutes of a draw above the peak limit, which lowers the
// power evcc's window still allows
func drawAbove(sc *scenario) {
	clk := mockClock(sc)
	for range 10 {
		clk.Add(30 * time.Second)
		sc.cycle(25, 8000, 0)
	}
}

// TestPeakWindowEvccWritesAllowed verifies the default: evcc measures the window
// and writes the power still allowed in it, for both battery types
func TestPeakWindowEvccWritesAllowed(t *testing.T) {
	for _, typ := range []string{batteryTypeMarstek, batteryTypeBYD} {
		t.Run(typ, func(t *testing.T) {
			sc, ha := newOmni(t)
			if typ == batteryTypeBYD {
				sc, ha = newByd(t)
			}
			assert.Equal(t, peakWindowEvcc, sc.site.GetPeakShavingWindowSource())

			drawAbove(sc)

			allowed := sc.site.peak().window.Allowed
			require.Less(t, allowed, 4900.0)
			limit, err := strconv.ParseFloat(ha.get(haProtLimit), 64)
			require.NoError(t, err)
			assert.Less(t, limit, 4900.0, "the allowed power of evcc's window")
		})
	}
}

// TestPeakWindowHAWritesPeakLimit verifies that with the window measured in Home
// Assistant evcc writes the peak limit as is, for both battery types: the
// controller turns it into the allowed power itself, a second window would count
// twice. evcc's own window goes on for everything else.
func TestPeakWindowHAWritesPeakLimit(t *testing.T) {
	for _, typ := range []string{batteryTypeMarstek, batteryTypeBYD} {
		t.Run(typ, func(t *testing.T) {
			sc, ha := newOmni(t)
			if typ == batteryTypeBYD {
				sc, ha = newByd(t)
			}
			require.NoError(t, sc.site.SetPeakShavingWindowSource(peakWindowHA))

			drawAbove(sc)

			assert.Equal(t, "5000", ha.get(haProtLimit))
			assert.Equal(t, "on", ha.get(haProtSwitch))
			assert.Less(t, sc.site.peak().window.Allowed, 4900.0, "evcc's window goes on")

			// back to evcc: the allowed power again, written right away as it is lower
			require.NoError(t, sc.site.SetPeakShavingWindowSource(peakWindowEvcc))
			sc.cycle(25, 8000, 0)
			limit, err := strconv.ParseFloat(ha.get(haProtLimit), 64)
			require.NoError(t, err)
			assert.Less(t, limit, 4900.0)
		})
	}
}

// TestPeakWindowHAKeepAlive verifies that the sign of life of the battery type BYD
// without peak shaving is the peak limit too with the window in Home Assistant
func TestPeakWindowHAKeepAlive(t *testing.T) {
	sc, ha := newByd(t)
	require.NoError(t, sc.site.SetPeakShavingWindowSource(peakWindowHA))
	require.NoError(t, sc.site.SetPeakShaving(false))
	ha.take()

	drawAbove(sc)
	ha.set(haProtLimit, "0")
	sc.cycle(25, 8000, 0)

	assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())
	assert.Equal(t, "off", ha.get(haProtSwitch))
}

// TestPeakWindowSwitch verifies that evcc sets the window switch in Home
// Assistant to the setting, only when it shows something else, before the limit
func TestPeakWindowSwitch(t *testing.T) {
	sc, ha := newOmni(t)
	withWindowSwitch(sc, ha)
	require.NoError(t, sc.site.SetPeakShavingWindowSource(peakWindowHA))

	sc.cycle(25, 8000, 0)
	assert.Equal(t, []string{
		"set_value " + haProtSoc + " 30",
		"turn_on " + haWindowSwitch,
		"set_value " + haProtLimit + " 5000",
		"turn_on " + haProtSwitch,
	}, ha.take())

	sc.cycle(25, 8000, 0)
	assert.Empty(t, ha.take(), "nothing while it shows the setting")

	// a change by hand is corrected
	ha.set(haWindowSwitch, "off")
	sc.cycle(25, 8000, 0)
	assert.Equal(t, []string{"turn_on " + haWindowSwitch}, ha.take())

	// evcc measures: the switch goes off
	require.NoError(t, sc.site.SetPeakShavingWindowSource(peakWindowEvcc))
	sc.cycle(25, 8000, 0)
	assert.Equal(t, "off", ha.get(haWindowSwitch))
}

// TestPeakWindowSwitchFails verifies that evcc writes the peak limit while the
// window switch does not show what is set: right with the window in Home
// Assistant, stricter than needed without it, never counted twice
func TestPeakWindowSwitchFails(t *testing.T) {
	sc, ha := newOmni(t)
	withWindowSwitch(sc, ha)
	ha.set(haWindowSwitch, "on")
	ha.fail["input_boolean/turn_off"] = http.StatusInternalServerError

	drawAbove(sc)
	require.Less(t, sc.site.peak().window.Allowed, 4900.0)
	assert.Equal(t, "5000", ha.get(haProtLimit), "the window switch is still on")
	assert.Equal(t, "on", ha.get(haProtSwitch), "peak shaving goes on")

	// once it is off, the allowed power of evcc's window
	delete(ha.fail, "input_boolean/turn_off")
	sc.cycle(25, 8000, 0)
	assert.Equal(t, "off", ha.get(haWindowSwitch))
	limit, err := strconv.ParseFloat(ha.get(haProtLimit), 64)
	require.NoError(t, err)
	assert.Less(t, limit, 4900.0)

	// a switch that answers the call but stays on: the peak limit
	ha.set(haWindowSwitch, "on")
	ha.mu.Lock()
	ha.stuck = map[string]bool{haWindowSwitch: true}
	ha.mu.Unlock()
	ha.set(haProtLimit, "20000")
	sc.cycle(25, 8000, 0)
	assert.Equal(t, "on", ha.get(haWindowSwitch))
	assert.Equal(t, "5000", ha.get(haProtLimit), "the switch does not show off")

	// a switch Home Assistant does not know: the peak limit
	ha.forget(haWindowSwitch)
	ha.set(haProtLimit, "20000") // a lower limit is written at once
	sc.cycle(25, 8000, 0)
	assert.Equal(t, "5000", ha.get(haProtLimit))
}

// TestPeakWindowSettings verifies the checks, the storing and the restoring of who
// measures the window and the switch
func TestPeakWindowSettings(t *testing.T) {
	sc, _ := newOmni(t)
	site := sc.site

	assert.Error(t, site.SetPeakShavingWindowSource("omni"))
	assert.Equal(t, peakWindowEvcc, site.GetPeakShavingWindowSource())
	assert.Error(t, site.SetPeakShavingWindowSwitch("number.window"))
	assert.Error(t, site.SetPeakShavingWindowSwitch(haProtSwitch), "the peak shaving switch")
	assert.Empty(t, site.GetPeakShavingWindowSwitch())

	require.NoError(t, site.SetPeakShavingWindowSource(peakWindowHA))
	require.NoError(t, site.SetPeakShavingWindowSwitch("switch.window"))
	v, err := settings.String(keys.PeakShavingWindowSource)
	require.NoError(t, err)
	assert.Equal(t, peakWindowHA, v)

	s := site.peak()
	s.windowSource, s.windowSwitch = "", ""
	site.restorePeakWindow()
	assert.Equal(t, peakWindowHA, site.GetPeakShavingWindowSource())
	assert.Equal(t, "switch.window", site.GetPeakShavingWindowSwitch())

	require.NoError(t, site.SetPeakShavingWindowSwitch(""))
	assert.Empty(t, site.GetPeakShavingWindowSwitch())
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
