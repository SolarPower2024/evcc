package core

import (
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/core/types"
	"github.com/evcc-io/evcc/tariff"
	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// eegPriceSite is a site with a fixed grid and feed-in tariff
func eegPriceSite(t *testing.T, grid, feedIn float64) *Site {
	t.Helper()

	g, err := tariff.NewFixedFromConfig(map[string]any{"price": grid})
	require.NoError(t, err)
	f, err := tariff.NewFixedFromConfig(map[string]any{"price": feedIn})
	require.NoError(t, err)

	return &Site{log: util.NewLogger("test"), tariffs: &tariff.Tariffs{Grid: g, FeedIn: f}}
}

// withEegImport gives the site a complete pair and the readings of a constant power
func withEegImport(site *Site, price, watt float64) {
	clk := clock.NewMock()
	clk.Set(time.Date(2026, 9, 10, 12, 10, 0, 0, time.UTC))

	s := site.importEeg()
	s.clock = clk
	s.entity = "sensor.eeg_import"
	s.price = &price
	s.readings = []eegReading{
		{clk.Now().Add(-5 * time.Minute), 100},
		{clk.Now(), 100 + watt/1000*5/60},
	}
}

func sitePricePtr(v float64) *float64 { return &v }

// Without a pair and without a battery price the price is evcc's.
func TestEegEffectivePriceLikeEvccWithoutConfig(t *testing.T) {
	site := eegPriceSite(t, 0.30, 0.08)

	for _, tc := range []struct {
		pvShare, batteryShare, home, charge float64
		pv, battery                         float64
	}{
		{0, 0, 500, 6000, 0, 0},
		{0.5, 0, 500, 6000, 3500, 0},
		{1, 0, 500, 6000, 8000, 0},
		{0, 1, 500, 3000, 0, 4000},
		{0.3, 0.1, 0, 0, 3000, 1000},
		{0, 0, 0, 0, 0, 0},
	} {
		state := siteState{pvPower: tc.pv, battery: types.BatteryState{Power: tc.battery}}
		want := site.effectivePrice(tc.pvShare, tc.batteryShare, nil)
		got := site.eegEffectivePrice(tc.pvShare, tc.batteryShare, tc.home, tc.charge, state)
		require.NotNil(t, got)
		assert.Equal(t, *want, *got, "%+v", tc)
	}

	// evcc's formula, the contract the hook relies on
	want := 0.30*(1-0.25) + 0.08*0.25
	assert.InDelta(t, want, *site.effectivePrice(0.25, 0, nil), 1e-12)

	// no grid tariff: no price, as evcc
	site.tariffs.Grid = nil
	assert.Nil(t, site.eegEffectivePrice(0.5, 0, 500, 6000, siteState{pvPower: 4000}))
}

// A pair without power (no readings) and no battery price is evcc's price too.
func TestEegEffectivePricePairWithoutPower(t *testing.T) {
	site := eegPriceSite(t, 0.30, 0.08)
	withEegImport(site, 0.11, 0)

	state := siteState{pvPower: 4000}
	assert.Equal(t, *site.effectivePrice(3500.0/6000, 0, nil), *site.eegEffectivePrice(3500.0/6000, 0, 500, 6000, state))
}

// 6 kW car, 0.5 kW home, 4 kW from the community, the rest from the grid: 3.5 kW
// at the EEG price, 2.5 kW at the grid price.
func TestEegEffectivePriceExample(t *testing.T) {
	site := eegPriceSite(t, 0.30, 0)
	withEegImport(site, 0.11, 4000)
	require.InDelta(t, 4000, site.importEegPower(), 1)

	state := siteState{pvPower: 4000}
	gs := 3500.0 / 6000
	got := site.eegEffectivePrice(gs, 0, 500, 6000, state)
	require.NotNil(t, got)
	assert.InDelta(t, (2500*0.30+3500*0.11)/6000, *got, 1e-9)
}

func TestEegBlend(t *testing.T) {
	const grid, feedIn, eeg, bat = 0.30, 0.0, 0.11, 0.048
	in := func(eegPower float64, withEeg, withBat bool) eegPriceInput {
		res := eegPriceInput{grid: grid, feedIn: feedIn, eegPower: eegPower}
		if withEeg {
			res.eegImport = sitePricePtr(eeg)
		}
		if withBat {
			res.battery = sitePricePtr(bat)
		}
		return res
	}

	for _, tc := range []struct {
		name                     string
		greenShare, home, charge float64
		pv, discharge            float64
		in                       eegPriceInput
		want                     float64
	}{
		{"own pv only, feed-in 0", 1, 500, 3000, 3500, 0, in(0, true, false), 0},
		{"own pv only, feed-in tariff", 1, 500, 3000, 3500, 0, eegPriceInput{grid: grid, feedIn: 0.08}, 0.08},
		{"EEG covers the loadpoints", 1, 500, 3000, 3500, 0, in(3500, true, false), eeg},
		{"EEG covers the home first", 1, 2500, 2000, 4000, 0, in(3000, true, false), (500*eeg + 1500*feedIn) / 2000},
		{"EEG 0", 0.5, 500, 6000, 3500, 0, in(0, true, true), (3000*grid + 3000*feedIn) / 6000},
		{"EEG more than home and loadpoints", 1, 500, 6000, 8000, 0, in(8000, true, false), eeg},
		{"EEG more than the pv", 1, 0, 2000, 2000, 0, in(9000, true, false), eeg},
		{"battery discharges into the loadpoint", 1, 500, 2000, 0, 2500, in(0, false, true), bat},
		{"battery, no price: feed-in tariff", 1, 500, 2000, 0, 2500, in(0, false, false), feedIn},
		{"battery and grid", 0.5, 0, 4000, 0, 2000, in(0, false, true), (2000*grid + 2000*bat) / 4000},
		// the energy page: pv goes to the export and the home first, the battery covers the rest
		{"pv exported first, battery in the loadpoint", 1, 0, 3000, 2000, 2000, in(2000, true, true), (1000*eeg + 2000*bat) / 3000},
		{"pv to the home, the battery to the loadpoint", 1, 1000, 3000, 1000, 3000, in(0, false, true), bat},
		{"pair without a pair price", 1, 0, 3000, 3000, 0, in(3000, false, false), feedIn},
		{"no loadpoint power", 0, 500, 0, 3000, 0, in(3000, true, true), grid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// the grid power the plant would measure: what home and loadpoints draw beyond pv and battery
			gridPower := tc.home + tc.charge - tc.pv - tc.discharge
			got := eegBlend(tc.greenShare, tc.home, tc.charge, tc.pv, tc.discharge, gridPower, tc.in)
			assert.InDelta(t, tc.want, got, 1e-9)
		})
	}
}

// capturePrice is a loadpoint that keeps the effective price it was given
type capturePrice struct {
	updater
	price *float64
	seen  bool
}

func (c *capturePrice) Update(_, _ float64, _, _ api.Rates, _, _ bool, _ float64, effectivePrice, _ *float64, _ *dimState) {
	c.price, c.seen = effectivePrice, true
}
func (c *capturePrice) GetMode() api.ChargeMode             { return api.ModeNow }
func (c *capturePrice) GetBatteryBoost() int                { return 0 }
func (c *capturePrice) activeSuggestion() *types.Suggestion { return nil }

// The hook in updatePower: the loadpoint gets the price with the EEG import and
// the battery, and evcc's without them.
func TestEegEffectivePriceHookInUpdatePower(t *testing.T) {
	// home draws nothing, 6 kW of the car: 4 kW pv and 2 kW grid
	state := siteState{pvPower: 4000, gridPower: 2000}

	run := func(site *Site) float64 {
		lp := new(capturePrice)
		site.updatePower(lp, state, 6000, nil, nil)
		require.True(t, lp.seen)
		require.NotNil(t, lp.price)
		return *lp.price
	}

	plain := eegPriceSite(t, 0.30, 0)
	assert.InDelta(t, (2000*0.30)/6000, run(plain), 1e-9, "evcc's price: own pv at the feed-in tariff")

	withEeg := eegPriceSite(t, 0.30, 0)
	withEegImport(withEeg, 0.11, 4000)
	assert.InDelta(t, (2000*0.30+4000*0.11)/6000, run(withEeg), 1e-9)
}

// The session and the energy page split the battery the same way: with pv 1 kW,
// battery 3 kW, home 1 kW and a car of 3 kW the car runs on the battery alone.
func TestEegBlendSplitLikeEnergyPage(t *testing.T) {
	fromPv, fromBattery := metrics.LoadpointSources(1000, 3000, 0, 0, 0, 1000, 3000)
	assert.InDelta(t, 0, fromPv, 1e-9)
	assert.InDelta(t, 3000, fromBattery, 1e-9)

	got := eegBlend(1, 1000, 3000, 1000, 3000, 0, eegPriceInput{grid: 0.30, feedIn: 0.08, battery: sitePricePtr(0.05)})
	assert.InDelta(t, 0.05, got, 1e-9, "3 kW battery in the car")
}
