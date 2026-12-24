package core

import (
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// importEegSite is a site with a counter that the test moves, and a price
func importEegSite(t *testing.T) (*Site, *clock.Mock, *float64) {
	t.Helper()

	clk := clock.NewMock()
	clk.Set(time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC))

	counter := new(float64)
	*counter = 100

	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })

	site := &Site{log: util.NewLogger("test")}
	s := site.importEeg()
	s.clock = clk
	require.NoError(t, site.applyEegCounter(site.importEeg(), "", false))
	s.entity, s.get = "sensor.eeg_import", func() (float64, error) { return *counter, nil }
	price := 0.11
	s.price = &price

	return site, clk, counter
}

// A counter that runs evenly gives its power, from the second minute on.
func TestImportEegPowerSteady(t *testing.T) {
	site, clk, counter := importEegSite(t)

	// 4 kW, a reading every 30 s
	for range 20 {
		site.updateImportEeg()
		*counter += 4 * 30.0 / 3600
		clk.Add(30 * time.Second)
	}

	assert.InDelta(t, 4000, site.importEegPower(), 4000*0.01)
}

// One reading, readings less than a minute apart and no reading at all give 0.
func TestImportEegPowerNeedsReadings(t *testing.T) {
	site, clk, counter := importEegSite(t)
	assert.Zero(t, site.importEegPower())

	site.updateImportEeg()
	assert.Zero(t, site.importEegPower())

	*counter += 0.5
	clk.Add(30 * time.Second)
	site.updateImportEeg()
	assert.Zero(t, site.importEegPower(), "less than a minute")

	*counter += 0.5
	clk.Add(30 * time.Second)
	site.updateImportEeg()
	assert.InDelta(t, 60000, site.importEegPower(), 1e-6, "1 kWh in a minute")
}

// The window moves: a load that stopped is gone after the window, and the power
// is 0 when the last reading is older than 10 minutes.
func TestImportEegPowerMovesAndGoesStale(t *testing.T) {
	site, clk, counter := importEegSite(t)

	for range 10 {
		site.updateImportEeg()
		*counter += 1.0 / 60 // 2 kW at 30 s steps
		clk.Add(30 * time.Second)
	}
	assert.InDelta(t, 2000, site.importEegPower(), 20)

	// the counter stands: after the window the power is 0
	for range 12 {
		site.updateImportEeg()
		clk.Add(30 * time.Second)
	}
	assert.Zero(t, site.importEegPower())

	// readings stop (Home Assistant down)
	for range 5 {
		site.updateImportEeg()
		*counter += 1.0 / 60
		clk.Add(30 * time.Second)
	}
	assert.NotZero(t, site.importEegPower())
	clk.Add(11 * time.Minute)
	assert.Zero(t, site.importEegPower(), "no reading for more than 10 minutes")
}

// A counter that goes back (reset) starts the window again instead of a negative
// power, and a changed counter drops the readings.
func TestImportEegPowerCounterReset(t *testing.T) {
	site, clk, counter := importEegSite(t)

	for range 6 {
		site.updateImportEeg()
		*counter += 0.1
		clk.Add(30 * time.Second)
	}
	assert.Positive(t, site.importEegPower())

	*counter = 3 // reset
	site.updateImportEeg()
	assert.Zero(t, site.importEegPower())

	for range 4 {
		clk.Add(30 * time.Second)
		*counter += 0.05
		site.updateImportEeg()
	}
	assert.InDelta(t, 6000, site.importEegPower(), 1, "0.2 kWh in 2 minutes after the reset")

	require.NoError(t, site.applyEegCounter(site.importEeg(), "", true))
	assert.Nil(t, site.importEeg().readings, "a changed counter starts fresh")
}

// Without a complete pair there is no power, even with readings.
func TestImportEegPowerNeedsPair(t *testing.T) {
	site, clk, counter := importEegSite(t)

	for range 6 {
		site.updateImportEeg()
		*counter += 0.5
		clk.Add(30 * time.Second)
	}
	require.NotZero(t, site.importEegPower())

	site.importEeg().price = nil
	assert.Zero(t, site.importEegPower())
}

func newEegClock() *clock.Mock {
	clk := clock.NewMock()
	clk.Set(time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC))
	return clk
}
