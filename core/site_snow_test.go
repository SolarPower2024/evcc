package core

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util"
	optimizer "github.com/evcc-io/optimizer/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSnowStep(t *testing.T) {
	for _, tc := range []struct {
		name       string
		count      int
		fcst       float64
		hit        bool
		wantCount  int
		wantSwitch bool
	}{
		{"no forecast", 2, 0, false, 2, false},
		{"below 100 Wh does not count", 2, 99.9, true, 2, false},
		{"below 100 Wh does not reset", 3, 50, false, 3, false},
		{"below 100 Wh does not switch", 4, 50, true, 4, false},
		{"exactly 100 Wh counts", 0, 100, true, 1, false},
		{"a miss resets", 3, 300, false, 0, false},
		{"third in a row does not switch", 2, 400, true, 3, false},
		{"fourth in a row switches", 3, 400, true, 4, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count, on := snowStep(tc.count, tc.fcst, tc.hit)
			assert.Equal(t, tc.wantCount, count)
			assert.Equal(t, tc.wantSwitch, on)
		})
	}
}

// TestSnowRatios: a slot is free from 70 % of the forecast on and covered below 20 %
func TestSnowRatios(t *testing.T) {
	for _, tc := range []struct {
		pv, fcst   float64
		clear, low int
	}{
		{0, 400, 0, 3},
		{59, 300, 0, 3},
		{60, 300, 0, 0},
		{69.9, 100, 0, 0},
		{70, 100, 3, 0},
		{500, 400, 3, 0},
	} {
		m := newSnowMeasureSite(t)
		m.arm()
		m.next()
		m.snow().clear, m.snow().low = 2, 2
		m.slot(tc.pv, tc.fcst)
		m.next()
		assert.Equal(t, tc.clear, m.snow().clear, "free: %v of %v Wh", tc.pv, tc.fcst)
		assert.Equal(t, tc.low, m.snow().low, "covered: %v of %v Wh", tc.pv, tc.fcst)
	}
}

// Contract: the optimizer plans without solar yield while the switch is on, and
// the request is untouched while it is off.
func TestSnowCoverOptimizerInput(t *testing.T) {
	keepSettings(t)
	noSettingsDB(t)

	site := &Site{log: util.NewLogger("test")}
	newReq := func() optimizer.OptimizationInput {
		return optimizer.OptimizationInput{TimeSeries: optimizer.TimeSeries{
			Dt: quarterHours(4),
			Ft: []float32{100, 250, 400, 350},
			Gt: []float32{200, 200, 200, 200},
		}}
	}

	// off: inert
	req := newReq()
	site.applyLmOptimizerInputs(&req, nil)
	assert.Equal(t, newReq(), req)

	// on: no solar yield, nothing else
	require.NoError(t, site.SetSnowCover(true))
	req = newReq()
	site.applyLmOptimizerInputs(&req, nil)
	assert.Equal(t, []float32{0, 0, 0, 0}, req.TimeSeries.Ft)
	assert.Equal(t, newReq().TimeSeries.Gt, req.TimeSeries.Gt)

	// off again
	require.NoError(t, site.SetSnowCover(false))
	req = newReq()
	site.applyLmOptimizerInputs(&req, nil)
	assert.Equal(t, newReq(), req)
}

// TestSnowCoverAutoOff: the switch rates every completed slot once and turns
// off after four free slots in a row, saved and published
func TestSnowCoverAutoOff(t *testing.T) {
	site := newSnowMeasureSite(t)
	site.snow().autoOff = true // the measurement only, no weather
	clk, slot, next, pub := site.clk, site.slot, site.next, site.pub
	count := func() int { return site.snow().clear }

	// off: nothing is rated
	slot(0, 0)
	site.updateSnowCover(clk.Now())
	assert.Zero(t, count())
	assert.True(t, site.snow().slot.IsZero())

	require.NoError(t, site.SetSnowCover(true))
	assert.Equal(t, util.Param{Key: keys.SnowCover, Val: true}, <-pub)
	assert.Equal(t, util.Param{Key: keys.SnowCoverAuto, Val: false}, <-pub)

	// the first slot is not complete yet: tried again, nothing is marked
	site.updateSnowCover(clk.Now())
	assert.True(t, site.snow().slot.IsZero())

	slot(10, 300) // 10:00 snow
	next()
	assert.Equal(t, 0, count())
	assert.Equal(t, clk.Now().Add(-15*time.Minute), site.snow().slot)

	slot(250, 300) // 10:15 free
	next()
	assert.Equal(t, 1, count(), "rated once")

	slot(5, 50) // 10:30 dusk, does not count and does not reset
	next()
	assert.Equal(t, 1, count())

	slot(100, 300) // 10:45 below 70 %
	next()
	assert.Equal(t, 0, count())

	for i := range 4 {
		assert.True(t, site.GetSnowCover(), "after %d free slots", i)
		slot(300, 300) // 11:00 ... 11:45
		next()
	}

	assert.False(t, site.GetSnowCover(), "off after four free slots")
	v, err := settings.Bool(keys.SnowCover)
	require.NoError(t, err)
	assert.False(t, v)
	assert.Equal(t, util.Param{Key: keys.SnowCover, Val: false}, <-pub)
	assert.Equal(t, util.Param{Key: keys.SnowCoverAuto, Val: false}, <-pub)

	// off: further slots change nothing
	slot(0, 400)
	next()
	assert.Zero(t, count())
}

// TestSnowCoverStaysForComingSnow: snow the detection counted that is still to
// come keeps the switch on, however free the modules are now
func TestSnowCoverStaysForComingSnow(t *testing.T) {
	site := newSnowMeasureSite(t)
	site.snow().autoOff = true // the measurement only, no weather

	// sunny morning, snow forecast until 11:30
	site.setSnowCover(true, true)
	site.snow().seen = time.Date(2026, 1, 10, 11, 30, 0, 0, time.UTC)

	free := func() {
		site.slot(300, 300)
		site.next()
	}

	for range 4 {
		free() // 10:00 ... 10:45
	}
	assert.True(t, site.GetSnowCover(), "snow still to come")
	assert.Zero(t, site.snow().clear)

	for range 4 {
		free() // 11:00 ... 11:45, the snow ends at 11:30
	}
	assert.False(t, site.GetSnowCover(), "off after four free slots once the snow is past")
}

// TestSnowCoverNeedsMeterAndForecast: without a pv meter or forecast collector nothing is rated
func TestSnowCoverNeedsMeterAndForecast(t *testing.T) {
	keepSettings(t)
	noSettingsDB(t)

	site := &Site{log: util.NewLogger("test"), collectors: map[string]*metrics.Collector{}}
	site.snow().autoOff = true
	require.NoError(t, site.SetSnowCover(true))

	site.updateSnowCover(time.Now())
	assert.True(t, site.GetSnowCover())
	assert.True(t, site.snow().slot.IsZero())

	site.Meters.PVMetersRef = []string{"pv"}
	site.updateSnowCover(time.Now())
	assert.True(t, site.GetSnowCover())
	assert.True(t, site.snow().slot.IsZero())
}

// Contract of the hook in collectSolarForecast: the collector stores 0 while the switch
// is on and the forecast otherwise, evcc's collector keeps what was set last in
// the slot, and the rating still sees the real forecast.
func TestSnowForecastEnergyStored(t *testing.T) {
	site := newSnowMeasureSite(t)
	clk, fc := site.clk, site.collectors[metrics.Forecast]

	// store sets the running slot's forecast of 0.3 kWh as the hook does and
	// completes the slot, the stored value of the completed slot in kWh
	store := func() float64 {
		require.NoError(t, fc.SetEnergy(site.snowForecastEnergy(0.3, clk.Now())))
		clk.Add(15 * time.Minute)
		require.NoError(t, fc.SetEnergy(site.snowForecastEnergy(0.2, clk.Now())))
		v, ok := fc.LastSlotEnergy()
		require.True(t, ok)
		return v
	}

	assert.InDelta(t, 0.3, store(), 1e-9, "off: the forecast")

	site.setSnowCover(true, false)
	assert.InDelta(t, 0, store(), 1e-9, "on: 0")
	fcst, ok := site.snowForecastSlot(clk.Now().Truncate(15 * time.Minute).Add(-15 * time.Minute))
	assert.True(t, ok)
	assert.InDelta(t, 300, fcst, 1e-9, "the real forecast in Wh")

	site.setSnowCover(false, false)
	assert.InDelta(t, 0.2, site.snowForecastEnergy(0.2, clk.Now()), 1e-9, "off again")
}

// TestSnowForecastSlotRestart: after a restart or a gap the completed slot is
// not known and the slot is not rated, the count stays
func TestSnowForecastSlotRestart(t *testing.T) {
	site := &Site{log: util.NewLogger("test")}
	t0 := time.Date(2026, 1, 10, 10, 0, 0, 0, time.UTC)

	_, ok := site.snowForecastSlot(t0)
	assert.False(t, ok, "nothing seen")

	site.snowForecastEnergy(0.4, t0.Add(5*time.Minute)) // first slot after the start
	_, ok = site.snowForecastSlot(t0)
	assert.False(t, ok, "the running slot is not completed")

	site.snowForecastEnergy(0.5, t0.Add(20*time.Minute))
	v, ok := site.snowForecastSlot(t0)
	assert.True(t, ok)
	assert.InDelta(t, 400, v, 1e-9)

	// a gap of two slots
	site.snowForecastEnergy(0.5, t0.Add(65*time.Minute))
	_, ok = site.snowForecastSlot(t0.Add(45 * time.Minute))
	assert.False(t, ok)
	_, ok = site.snowForecastSlot(t0.Add(15 * time.Minute))
	assert.False(t, ok)
}

// TestSnowCoverNoForecastNoRating: switch on, collectors have the pv slot but
// the forecast was never seen (restart): not rated, the count stays
func TestSnowCoverNoForecastNoRating(t *testing.T) {
	site := newSnowMeasureSite(t)
	clk, pv := site.clk, site.collectors["pv"]
	delete(site.collectors, metrics.Forecast)
	site.snow().autoOff = true // the measurement only, no weather
	site.setSnowCover(true, false)
	site.snow().clear = 2

	require.NoError(t, pv.SetEnergy(0.3))
	clk.Add(15 * time.Minute)
	require.NoError(t, pv.SetEnergy(0))
	site.updateSnowCover(clk.Now())

	assert.Equal(t, 2, site.snow().clear)
	assert.True(t, site.snow().slot.IsZero())
	assert.True(t, site.GetSnowCover())
}
