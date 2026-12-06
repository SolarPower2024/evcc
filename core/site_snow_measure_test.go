package core

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/core/types"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSnowCoveredStep(t *testing.T) {
	for _, tc := range []struct {
		name       string
		count      int
		pv, fcst   float64
		wantCount  int
		wantSwitch bool
	}{
		{"covered", 0, 10, 300, 1, false},
		{"fourth covered", 3, 10, 300, 4, true},
		{"just under a fifth", 0, 59, 300, 1, false},
		{"a fifth is not covered", 3, 60, 300, 0, false},
		{"free resets", 3, 250, 300, 0, false},
		{"dusk leaves the count", 2, 0, 99, 2, false},
		{"dusk does not switch", 4, 0, 50, 4, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count, on := snowCoveredStep(tc.count, tc.pv, tc.fcst)
			assert.Equal(t, tc.wantCount, count)
			assert.Equal(t, tc.wantSwitch, on)
		})
	}
}

func TestSnowFallEndAndTemp(t *testing.T) {
	now := snowAt(10, 12, 0)
	slots := []snowSlot{
		{snowAt(10, 9, 0), 0.2, 0},   // snow
		{snowAt(10, 9, 15), 0.1, 3},  // too warm
		{snowAt(10, 9, 30), 0, -2},   // dry
		{snowAt(10, 11, 45), 0, 2.5}, // the last one up to now
		{snowAt(10, 12, 15), 0.5, 0}, // still to come
	}

	assert.Equal(t, snowAt(10, 9, 0), snowFallEnd(slots, now))
	assert.True(t, snowFallEnd(slots[1:3], now).IsZero())
	assert.True(t, snowFallEnd(nil, now).IsZero())

	temp, end, ok := snowTempNow(slots, now)
	assert.True(t, ok)
	assert.Equal(t, 2.5, temp)
	assert.Equal(t, snowAt(10, 11, 45), end)

	_, _, ok = snowTempNow(slots[4:], now)
	assert.False(t, ok)
}

// TestSnowAutoDefaultOn: without a stored setting the detection is on; the
// stored key switches it off, and a later switch on goes back to the default
func TestSnowAutoDefaultOn(t *testing.T) {
	keepSettings(t)
	noSettingsDB(t)

	pub := make(chan util.Param, 16)
	site := &Site{log: util.NewLogger("test"), valueChan: pub}
	assert.True(t, site.GetSnowAuto(), "on before anything is restored")

	site.restoreSnowCover()
	assert.True(t, site.GetSnowAuto())
	got := map[string]any{}
	for len(pub) > 0 {
		p := <-pub
		got[p.Key] = p.Val
	}
	assert.Equal(t, false, got[keys.SnowAutoOff])

	require.NoError(t, site.SetSnowAuto(false))
	v, err := settings.Bool(keys.SnowAutoOff)
	require.NoError(t, err)
	assert.True(t, v)

	other := &Site{log: util.NewLogger("test")}
	other.restoreSnowCover()
	assert.False(t, other.GetSnowAuto())

	// a stored snowAuto of an older version does nothing
	settings.SetBool("snowAuto", false)
	require.NoError(t, site.SetSnowAuto(true))
	third := &Site{log: util.NewLogger("test")}
	third.restoreSnowCover()
	assert.True(t, third.GetSnowAuto())
}

// snowMeasureSite is a site with a pv meter and a forecast collector on a mock
// clock at 10:00; slot sets the energies of the running slot in Wh, next
// completes it and runs the controller twice
type snowMeasureSite struct {
	*Site
	clk  *clock.Mock
	slot func(pvWh, fcstWh float64)
	next func()
	temp float64 // air temperature the weather data last gave
}

func newSnowMeasureSite(t *testing.T) *snowMeasureSite {
	t.Helper()
	keepSettings(t)

	clk := clock.NewMock()
	clk.Set(time.Date(2026, 1, 10, 10, 0, 0, 0, time.UTC))

	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })
	require.NoError(t, metrics.SetupSchema())

	pv, err := metrics.NewCollector(metrics.PV, "pv", "", metrics.WithClock(clk))
	require.NoError(t, err)
	fc, err := metrics.NewCollector(metrics.Forecast, metrics.Forecast, "", metrics.WithClock(clk))
	require.NoError(t, err)

	site := &Site{
		log:        util.NewLogger("test"),
		valueChan:  make(chan util.Param, 256),
		collectors: map[string]*metrics.Collector{"pv": pv, metrics.Forecast: fc},
	}
	site.Meters.PVMetersRef = []string{"pv"}

	m := &snowMeasureSite{Site: site, clk: clk, temp: 1}
	m.slot = func(pvWh, fcstWh float64) {
		require.NoError(t, pv.SetEnergy(pvWh/1e3))
		require.NoError(t, fc.SetEnergy(site.snowForecastEnergy(fcstWh/1e3, clk.Now())))
	}
	m.next = func() {
		clk.Add(15 * time.Minute)
		m.slot(0, 0)
		// the weather data of the last fetch
		s := site.snow()
		s.mu.Lock()
		s.temp, s.tempAt = m.temp, clk.Now()
		s.mu.Unlock()
		site.updateSnowCover(clk.Now())
		site.updateSnowCover(clk.Now())
	}

	return m
}

// arm sets that it snowed at the location a moment ago
func (m *snowMeasureSite) arm() {
	m.snow().fall = m.clk.Now().Add(-time.Hour)
}

// covered lets n slots in a row pass with a covered roof, 20 Wh of 300 Wh
func (m *snowMeasureSite) covered(n int) {
	for range n {
		m.slot(20, 300)
		m.next()
	}
}

// TestSnowCoverByMeasurement: after snowfall, four covered slots in a row at up
// to +3 °C turn the switch on, marked as automatic; nothing else does
func TestSnowCoverByMeasurement(t *testing.T) {
	t.Run("on", func(t *testing.T) {
		m := newSnowMeasureSite(t)
		m.arm()
		m.next() // the first slot is not complete before

		m.covered(3)
		assert.False(t, m.GetSnowCover(), "three covered slots")
		m.slot(5, 300)
		m.next()
		assert.True(t, m.GetSnowCover(), "the fourth")
		assert.True(t, m.snow().byAuto)

		v, err := settings.Bool(keys.SnowCoverAuto)
		require.NoError(t, err)
		assert.True(t, v)

		// the count restarts: free slots turn it off after one hour
		for range 4 {
			m.slot(300, 300)
			m.next()
		}
		assert.False(t, m.GetSnowCover())
		assert.False(t, m.snow().armed(), "the roof was reported free")
	})

	t.Run("not armed", func(t *testing.T) {
		m := newSnowMeasureSite(t)
		m.next()
		m.covered(6)
		assert.False(t, m.GetSnowCover(), "no snowfall seen")
	})

	t.Run("too warm", func(t *testing.T) {
		m := newSnowMeasureSite(t)
		m.arm()
		m.temp = 3.5
		m.next()
		m.covered(6)
		assert.False(t, m.GetSnowCover())

		m.temp = 3
		m.covered(1)
		assert.True(t, m.GetSnowCover(), "3 °C is still cold enough")
	})

	t.Run("old temperature", func(t *testing.T) {
		m := newSnowMeasureSite(t)
		m.arm()
		m.next()
		m.covered(3)
		s := m.snow()
		s.mu.Lock()
		s.tempAt = m.clk.Now().Add(-3 * time.Hour)
		s.mu.Unlock()
		m.slot(20, 300)
		m.clk.Add(15 * time.Minute)
		m.slot(0, 0)
		m.updateSnowCover(m.clk.Now())
		assert.False(t, m.GetSnowCover(), "the weather data is too old")
	})

	t.Run("dusk does not count", func(t *testing.T) {
		m := newSnowMeasureSite(t)
		m.arm()
		m.next()
		m.covered(2)
		for range 3 {
			m.slot(0, 90) // under 100 Wh: neither counts nor resets
			m.next()
		}
		assert.False(t, m.GetSnowCover())
		m.covered(2)
		assert.True(t, m.GetSnowCover(), "four covered slots around the dusk")
	})

	t.Run("a bright slot resets", func(t *testing.T) {
		m := newSnowMeasureSite(t)
		m.arm()
		m.next()
		m.covered(3)
		m.slot(100, 300) // a third
		m.next()
		m.covered(3)
		assert.False(t, m.GetSnowCover())
		m.covered(1)
		assert.True(t, m.GetSnowCover())
	})

	t.Run("detection off", func(t *testing.T) {
		m := newSnowMeasureSite(t)
		require.NoError(t, m.SetSnowAuto(false))
		m.arm()
		m.next()
		m.covered(6)
		assert.False(t, m.GetSnowCover())
	})
}

// TestSnowFreeDisarms: the roof is reported free by four free slots (with the
// switch off as well) or by hand; it takes new snowfall to arm it again
func TestSnowFreeDisarms(t *testing.T) {
	t.Run("measurement with the switch off", func(t *testing.T) {
		m := newSnowMeasureSite(t)
		m.arm()
		m.next()
		assert.True(t, m.snow().armed())

		for range 3 {
			m.slot(300, 300)
			m.next()
		}
		assert.True(t, m.snow().armed())
		m.slot(300, 300)
		m.next()
		assert.False(t, m.snow().armed())
		assert.False(t, m.GetSnowCover())
		free, err := settings.Time(keys.SnowFree)
		require.NoError(t, err)
		assert.True(t, free.Equal(m.clk.Now()))

		// covered slots without new snow: nothing
		m.covered(6)
		assert.False(t, m.GetSnowCover())

		// new snowfall arms it again
		m.snow().fall = m.clk.Now().Add(-5 * time.Minute)
		m.covered(4)
		assert.True(t, m.GetSnowCover())
	})

	t.Run("by hand with the switch off", func(t *testing.T) {
		m := newSnowMeasureSite(t)
		m.arm()
		require.NoError(t, m.SetSnowCover(false))
		assert.False(t, m.snow().armed())
		m.next()
		m.covered(6)
		assert.False(t, m.GetSnowCover())
	})

	t.Run("by hand with the switch on", func(t *testing.T) {
		m := newSnowMeasureSite(t)
		m.arm()
		require.NoError(t, m.SetSnowCover(true))
		assert.True(t, m.snow().armed(), "snow by hand does not disarm")
		require.NoError(t, m.SetSnowCover(false))
		assert.False(t, m.snow().armed())
	})
}

// TestSnowArmedFromWeather: snowfall in the weather data, at or below +1 °C and
// up to now, arms the measurement and is kept over a restart; the air
// temperature is taken from the same data
func TestSnowArmedFromWeather(t *testing.T) {
	keepSettings(t)
	snowAutoDB(t, snowTariff("open-meteo"))

	var status atomic.Int32
	data := readSnowTirol(t)
	site, _, _ := snowAutoSite(t, func() []byte { return data }, &status)

	// before the snow of the 25th (16:00 to 21:45): nothing seen yet
	site.snowAutoRun(snowAt(25, 8, 0))
	assert.False(t, site.snow().armed())

	// the snow of the 25th is past
	site.snowAutoRun(snowAt(26, 8, 0))
	assert.True(t, site.snow().armed())
	assert.Equal(t, snowTirolSnowEnd, site.snow().fall.UTC())
	assert.Equal(t, snowAt(26, 8, 0), site.snow().tempAt.UTC())
	stored, err := settings.Time(keys.SnowFall)
	require.NoError(t, err)
	assert.True(t, snowTirolSnowEnd.Equal(stored))

	// reported free: the same snow does not arm it again
	site.snowFree(snowAt(26, 12, 0))
	site.snowAutoRun(snowAt(26, 13, 0))
	assert.False(t, site.snow().armed())

	// the weather way switched it on for the snow of the 25th, off again
	site.setSnowCover(false, false)

	// snow afterwards does, also when it is under the 1 cm the weather way needs
	slots := readSnowTirolResponse(t)
	slots.add(snowAt(27, 8, 0), 1, 0.1, -1)
	data = slots.json(t)
	site.snowAutoRun(snowAt(27, 9, 0))
	assert.True(t, site.snow().armed())
	assert.False(t, site.GetSnowCover(), "0.1 cm is no snow for the weather way")

	// the state survives a restart
	again := &Site{log: util.NewLogger("test")}
	again.restoreSnowCover()
	assert.True(t, again.snow().armed())
	assert.True(t, again.snow().free.Equal(snowAt(26, 12, 0)))
}

func TestSnowCoverByMeasurementCurtailed(t *testing.T) {
	t.Run("full battery", func(t *testing.T) {
		m := newSnowMeasureSite(t)
		soc := 96.0
		m.batteryMeters = []config.Device[api.Meter]{config.NewStaticDevice(config.Named{Name: "bat"}, api.Meter(nil))}
		m.battery.Soc = soc
		m.battery.Devices = []types.Measurement{{Soc: &soc}}
		m.arm()
		m.next()
		m.covered(6)
		assert.False(t, m.GetSnowCover(), "zero export at a full battery is no snow")

		soc = 80
		m.battery.Soc = soc
		m.covered(4)
		assert.True(t, m.GetSnowCover(), "the battery takes the pv: low production is snow")
	})

	t.Run("soc unknown", func(t *testing.T) {
		m := newSnowMeasureSite(t)
		m.batteryMeters = []config.Device[api.Meter]{config.NewStaticDevice(config.Named{Name: "bat"}, api.Meter(nil))}
		m.arm()
		m.next()
		m.covered(6)
		assert.False(t, m.GetSnowCover())
	})

	t.Run("hems curtailment", func(t *testing.T) {
		m := newSnowMeasureSite(t)
		p := 60
		m.curtailPercent = &p
		m.arm()
		m.next()
		m.covered(6)
		assert.False(t, m.GetSnowCover())
	})
}
