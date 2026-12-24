package core

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// drawAbove runs five minutes of a draw above the peak limit, which lowers the
// power evcc's window still allows
func drawAbove(sc *scenario) {
	clk := mockClock(sc)
	for range 10 {
		clk.Add(30 * time.Second)
		sc.cycle(25, 8000, 0)
	}
}

// TestPeakLimitWritten verifies that evcc writes the peak limit as is, for both battery
// types: the controller turns it into the allowed power itself, a second window would count
// twice. evcc's own window goes on for everything else.
func TestPeakLimitWritten(t *testing.T) {
	for _, typ := range []string{batteryTypeMarstek, batteryTypeBYD} {
		t.Run(typ, func(t *testing.T) {
			sc, ha := newOmni(t)
			if typ == batteryTypeBYD {
				sc, ha = newByd(t)
			}

			drawAbove(sc)

			assert.Equal(t, "5000", ha.get(haProtLimit))
			assert.Equal(t, "on", ha.get(haProtSwitch))
			assert.Less(t, sc.site.peak().window.Allowed, 4900.0, "evcc's window goes on")
		})
	}
}

// TestPeakLimitKeepAlive verifies that the sign of life of the battery type BYD
// without peak shaving is the peak limit too
func TestPeakLimitKeepAlive(t *testing.T) {
	sc, ha := newByd(t)
	require.NoError(t, sc.site.SetPeakShaving(false))
	ha.take()

	drawAbove(sc)
	ha.set(haProtLimit, "0")
	sc.cycle(25, 8000, 0)

	assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())
	assert.Equal(t, "off", ha.get(haProtSwitch))
}

// TestPeakLimitExact verifies that the peak limit is written exactly, also a small rise
// without demand, for both battery types
func TestPeakLimitExact(t *testing.T) {
	for _, typ := range []string{batteryTypeMarstek, batteryTypeBYD} {
		t.Run(typ, func(t *testing.T) {
			sc, ha := newOmni(t)
			if typ == batteryTypeBYD {
				sc, ha = newByd(t)
			}
			sc.site.lms().socChargeEnabled = false

			sc.cycle(50, 1000, 0)
			ha.take()

			for _, shown := range []string{"4900", "5100"} {
				ha.set(haProtLimit, shown)
				sc.cycle(50, 1000, 0)
				assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take(), shown)
			}
		})
	}
}
