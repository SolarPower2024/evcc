package core

import (
	"errors"
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/cenkalti/backoff/v4"
	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/peak"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// TestPeakGridHookReportsRead verifies the hook in updateGridMeter: peak shaving
// learns whether the grid power was read. evcc keeps the old value for a meter that is
// not available, and peak shaving would count it as a reading.
func TestPeakGridHookReportsRead(t *testing.T) {
	var err error
	m := api.NewMockMeter(gomock.NewController(t))
	m.EXPECT().CurrentPower().DoAndReturn(func() (float64, error) { return 1000, err }).AnyTimes()

	site := &Site{
		log:       util.NewLogger("test"),
		gridMeter: config.NewStaticDevice(config.Named{Name: "grid"}, api.Meter(m)),
	}

	for _, err = range []error{nil, api.ErrNotAvailable, nil} {
		require.NoError(t, site.updateGridMeter())
		assert.Equal(t, err != nil, site.peak().read.gridUnread, "read error: %v", err)
	}
}

// peakOutageSite sets up a scenario below the reserve on a mock clock, and
// returns a step of 30s as a cycle runs it: the hooks of updateGridMeter and
// collectMeters, then the peak shaving cycle with the given values. The setpoints
// computed are recorded in writes.
func peakOutageSite(t *testing.T) (sc *scenario, s *peakState, step func(gridRead, batteryRead bool, grid, battery float64) bool, writes *[]float64) {
	t.Helper()

	sc = newScenario(t)
	clk := clock.NewMock()

	writes = &sc.peaks

	s = sc.site.peak()
	s.clock = clk

	step = func(gridRead, batteryRead bool, grid, battery float64) bool {
		clk.Add(30 * time.Second)
		sc.site.setPeakGridEnergy(nil, gridRead)
		sc.site.setPeakMeterRead("battery", 0, readError(batteryRead))
		return sc.cycle(20, grid, battery)
	}

	return sc, s, step, writes
}

// TestPeakGridUnreadIsAnOutage: a grid meter that has no power (a Home Assistant
// sensor unavailable) is no failure for evcc, which keeps the last value. For
// peak shaving it is an outage like a failing meter: the setpoint stays, after
// peak.MaxGap the reserve ends and grid charging pauses.
func TestPeakGridUnreadIsAnOutage(t *testing.T) {
	for _, tc := range []struct {
		name     string
		grid     float64
		setpoint float64
		charging bool // grid charging runs: a peak pauses it
	}{
		// the old value is above the limit: the setpoint would grow cycle by cycle
		{"old value above the limit", 6000, 1000, false},
		// below it: the old value would keep grid charging going for good
		{"old value below the limit", 3000, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sc, s, step, writes := peakOutageSite(t)

			assert.Equal(t, tc.charging, step(true, true, tc.grid, 0))
			assert.Equal(t, []float64{tc.setpoint}, *writes)

			// unavailable up to peak.MaxGap: nothing is metered or written
			*writes = nil
			start := s.window
			for range 4 {
				assert.Equal(t, tc.charging, step(false, true, tc.grid, tc.setpoint))
			}
			assert.Empty(t, *writes, "the setpoint stays")
			assert.Equal(t, start, s.window, "the stale value is not metered")
			assert.True(t, sc.site.peakShavingActive())

			// beyond it: no reserve, no grid charging
			assert.False(t, step(false, true, tc.grid, tc.setpoint))
			assert.False(t, step(false, true, tc.grid, tc.setpoint))
			assert.Empty(t, *writes, "no setpoint without meter values")
			assert.False(t, sc.site.peakShavingActive())
			assert.True(t, s.metersLost)

			// back: the setpoint again
			*writes = nil
			step(true, true, 3000, 0)
			assert.Equal(t, []float64{0}, *writes)
			assert.False(t, s.metersLost)
			assert.True(t, sc.site.peakShavingActive())
		})
	}
}

// TestPeakGridUnreadIgnoredWhenOff: with peak shaving off an unavailable grid meter
// changes nothing and logs nothing, the window is metered as before
func TestPeakGridUnreadIgnoredWhenOff(t *testing.T) {
	sc, s, step, writes := peakOutageSite(t)
	s.enabled = false

	for range 8 {
		step(false, true, 6000, 0)
	}

	assert.Empty(t, *writes)
	assert.Empty(t, s.read.lost)
	assert.False(t, sc.site.peakShavingActive())
	assert.Positive(t, s.window.DrawnWs, "the window is metered")
}

// TestPeakGridFrozenIsAnOutage: a grid power that is a number but stands still
// while the battery moves is no reading (a template sensor or an mqtt topic that
// does not expire). Without the check the setpoint grows by what the stale value
// exceeds the allowed power, every cycle.
func TestPeakGridFrozenIsAnOutage(t *testing.T) {
	sc, s, step, writes := peakOutageSite(t)

	// the grid power stays at 6000W, the battery follows the setpoint
	var battery float64
	for range 5 {
		step(true, true, 6000, battery)
		battery = (*writes)[len(*writes)-1]
	}
	assert.Greater(t, battery, 3000.0, "the setpoint grows while the value is trusted")
	assert.True(t, sc.site.peakShavingActive())

	// over peak.MaxGap it counts as an outage: no reserve at once, as it began
	// with the standstill
	*writes = nil
	assert.False(t, step(true, true, 6000, battery))
	assert.Empty(t, *writes, "no setpoint without meter values")
	assert.False(t, sc.site.peakShavingActive())
	assert.True(t, s.metersLost)

	// and stays one while it stands still
	*writes = nil
	for range 3 {
		step(true, true, 6000, battery)
	}
	assert.Empty(t, *writes)

	// a value that moves again ends it
	step(true, true, 4000, 0)
	assert.False(t, s.metersLost)
	assert.Empty(t, s.read.lost)
	assert.True(t, sc.site.peakShavingActive())
}

// TestPeakGridFollowingBatteryIsNoOutage: the grid power that follows the battery
// is a reading, also when the battery moves, and so is a value that stands still
// while the battery does
func TestPeakGridFollowingBatteryIsNoOutage(t *testing.T) {
	sc, s, step, _ := peakOutageSite(t)

	// demand 6000W, the battery covers what exceeds the allowed power
	var battery float64
	for range 12 {
		step(true, true, 6000-battery, battery)
		battery = val(sc.peak)
	}
	assert.True(t, sc.site.peakShavingActive())
	assert.False(t, s.metersLost)

	// a grid power at a standstill with a battery that stands still as well
	sc, s, step, _ = peakOutageSite(t)
	for range 12 {
		step(true, true, 4000, 800)
	}
	assert.True(t, sc.site.peakShavingActive())
	assert.False(t, s.metersLost)
}

// readError returns the result of a power read that worked or did not
func readError(ok bool) error {
	if ok {
		return nil
	}
	return api.ErrNotAvailable
}

// TestPeakMeterHookRecordsBatteryReads: collectMeters tells peak shaving which
// battery meters could not be read, and only those
func TestPeakMeterHookRecordsBatteryReads(t *testing.T) {
	ctrl := gomock.NewController(t)

	meter := func(err error) config.Device[api.Meter] {
		m := api.NewMockMeter(ctrl)
		m.EXPECT().CurrentPower().Return(0.0, err).AnyTimes()
		return config.NewStaticDevice(config.Named{Name: "bat"}, api.Meter(m))
	}

	good, bad := meter(nil), meter(api.ErrNotAvailable)
	failed := meter(backoff.Permanent(errors.New("timeout")))
	site := &Site{log: util.NewLogger("test")}
	s := site.peak()

	site.collectMeters("battery", []config.Device[api.Meter]{good, bad, failed})
	assert.Equal(t, map[int]bool{0: false, 1: true, 2: true}, s.read.batteryFailed)

	// the next cycle reads all
	site.collectMeters("battery", []config.Device[api.Meter]{good, good, good})
	assert.Equal(t, map[int]bool{0: false, 1: false, 2: false}, s.read.batteryFailed)

	// other meters are not peak shaving's business
	s.read.batteryFailed = nil
	site.collectMeters("pv", []config.Device[api.Meter]{bad})
	assert.Nil(t, s.read.batteryFailed)
}

// TestPeakBatteryUnreadIsAnOutage: a battery power that cannot be read stays 0 in
// evcc, and the setpoint, which adds the battery power back, jumps between the
// value with and without it (3000, 0, 3107, 0 ...). It counts as an outage: the
// setpoint stays, after peak.MaxGap the reserve ends and grid charging
// pauses.
func TestPeakBatteryUnreadIsAnOutage(t *testing.T) {
	sc, s, step, writes := peakOutageSite(t)

	// a peak 3 kW above the limit, the battery covers it
	step(true, true, 8000, 0)
	assert.Equal(t, []float64{3000}, *writes)

	// the battery follows, its power reads 0: the grid shows 5000W
	*writes = nil
	for range 4 {
		step(true, false, 5000, 0)
	}
	assert.Empty(t, *writes, "the setpoint stays")
	assert.True(t, sc.site.peakShavingActive())

	// beyond peak.MaxGap: no reserve
	step(true, false, 5000, 0)
	step(true, false, 5000, 0)
	assert.Empty(t, *writes, "no setpoint without meter values")
	assert.False(t, sc.site.peakShavingActive())
	assert.True(t, s.metersLost)
	assert.True(t, sc.site.peakPausesGridCharge())

	// readable again: the setpoint from the real battery power
	*writes = nil
	step(true, true, 5000, 3000)
	require.Len(t, *writes, 1)
	assert.InDelta(t, 3000, (*writes)[0], 150)
	assert.False(t, s.metersLost)
	assert.True(t, sc.site.peakShavingActive())
}

// TestPeakBatteryUnreadOnceKeepsRunning: a read that fails now and then, with
// values in between, never reaches peak.MaxGap and hands nothing back
func TestPeakBatteryUnreadOnceKeepsRunning(t *testing.T) {
	sc, s, step, writes := peakOutageSite(t)

	step(true, true, 8000, 0)
	for range 6 {
		step(true, false, 5000, 0)
		step(true, true, 5000, 3000)
	}

	assert.True(t, sc.site.peakShavingActive())
	assert.False(t, s.metersLost)
	for _, v := range *writes {
		assert.Less(t, v, peak.DefaultFreeValue)
	}
}

// TestPeakBatteryUnreadWithTwoBatteries: one battery that cannot be read is
// enough, the sum of the battery power is wrong then
func TestPeakBatteryUnreadWithTwoBatteries(t *testing.T) {
	site := &Site{log: util.NewLogger("test")}
	s := site.peak()

	site.setPeakMeterRead("battery", 0, nil)
	site.setPeakMeterRead("battery", 1, api.ErrNotAvailable)
	cause, _ := s.outage(time.Now(), 5000, 0)
	assert.Equal(t, outageBatteryUnread, cause)

	site.setPeakMeterRead("battery", 1, nil)
	cause, _ = s.outage(time.Now(), 5000, 0)
	assert.Empty(t, cause)
}
