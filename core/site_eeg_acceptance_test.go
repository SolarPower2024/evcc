package core

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/core/types"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/util/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The plant that draws EEG power as a pv system and sells nothing at a feed-in
// tariff (grid 30 ct, feed-in 0, EEG import 11 ct, battery 4.8 ct), the counter
// runs, the loadpoint gets the price of the energy it draws through updatePower.
func TestEegChargingPriceScenario(t *testing.T) {
	const grid, eegPrice, battery = 0.30, 0.11, 0.048

	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })

	// the community delivers watt for 10 minutes, a reading every 30 s
	site := func(eegWatt float64) *Site {
		s := eegPriceSite(t, grid, 0)
		c, err := metrics.NewCollector(metrics.Home, "home", "home")
		require.NoError(t, err)
		s.collectors = map[string]*metrics.Collector{metrics.Home: c}
		s.importEeg().price = sitePricePtr(eegPrice)
		s.importEeg().entity = "sensor.eeg_import"
		clk := newEegClock()
		s.importEeg().clock = clk
		kwh := 100.0
		for range 20 {
			s.importEeg().readings = addEegReading(s.importEeg().readings, clk.Now(), kwh)
			kwh += eegWatt / 1000 * 30 / 3600
			clk.Add(30 * time.Second)
		}
		return s
	}

	price := func(s *Site, state siteState, home, charge float64) float64 {
		lp := new(capturePrice)
		// the loadpoint is the only consumer: grid = charge + home - pv - discharge
		state.gridPower = charge + home - state.pvPower - state.battery.Power
		s.siteState = state // what evcc's green share reads
		// measured grid and pv, so evcc does not derive them from the charge power
		s.gridMeter = config.NewStaticDevice(config.Named{Name: "grid"}, api.Meter(&scenarioBattery{}))
		s.pvMeters = []config.Device[api.Meter]{config.NewStaticDevice(config.Named{Name: "pv"}, api.Meter(&scenarioBattery{}))}
		s.updatePower(lp, state, charge, nil, nil)
		require.NotNil(t, lp.price)
		return *lp.price
	}

	// only from the community: 11 ct, within the window's 5 %
	s := site(6000)
	require.InDelta(t, 6000, s.importEegPower(), 6000*0.05)
	assert.InDelta(t, eegPrice, price(s, siteState{pvPower: 6000}, 0, 6000), eegPrice*0.05)

	// only from the battery: 4.8 ct
	s = site(0)
	assert.InDelta(t, battery, price(s, siteState{battery: types.BatteryState{Power: 6000, Price: sitePricePtr(battery)}}, 0, 6000), 1e-9)

	// the entity's price comes before evcc's
	s.batteryPrice().price = sitePricePtr(battery)
	assert.InDelta(t, battery, price(s, siteState{battery: types.BatteryState{Power: 6000, Price: sitePricePtr(0.2)}}, 0, 6000), 1e-9)

	// own pv, the feed-in tariff is 0: 0 ct
	s = site(0)
	assert.InDelta(t, 0, price(s, siteState{pvPower: 6000}, 0, 6000), 1e-9)

	// evcc knows no price of the stored energy: the feed-in tariff, as evcc
	s = site(0)
	assert.InDelta(t, 0, price(s, siteState{battery: types.BatteryState{Power: 6000}}, 0, 6000), 1e-9)

	// the example: 6 kW, home 0.5 kW, 4 kW from the community, the rest grid
	s = site(4000)
	assert.InDelta(t, (2500*grid+3500*eegPrice)/6000, price(s, siteState{pvPower: 4000}, 500, 6000), eegPrice*0.05)
}
