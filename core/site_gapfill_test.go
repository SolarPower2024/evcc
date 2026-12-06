package core

import (
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gapFillTime(h, m, s int) time.Time { return time.Date(2026, 1, 10, h, m, s, 0, time.UTC) }

// gapFillSite is a site with a grid collector that restarts at 10:07 after the
// downtime from 09:00, the last slot before it is 08:45; the clock is at the start
func gapFillSite(t *testing.T) (*Site, *clock.Mock, *metrics.Collector) {
	t.Helper()
	keepSettings(t)

	clk := clock.NewMock()
	clk.Set(gapFillTime(10, 7, 0))

	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })
	require.NoError(t, metrics.SetupSchema())

	// the first run left its readings and the slot 08:45
	_, err := metrics.NewCollector(metrics.Grid, "grid", "", metrics.WithClock(clk))
	require.NoError(t, err)
	require.NoError(t, db.Instance.Exec(`UPDATE entities SET energy_meter = 100, return_energy_meter = 10 WHERE "group" = ?`, metrics.Grid).Error)
	require.NoError(t, db.Instance.Exec(`INSERT INTO meters (meter, ts, energy, return_energy, recovered)
		SELECT id, ?, 1, 0, 0 FROM entities WHERE "group" = ?`, gapFillTime(8, 45, 0).Unix(), metrics.Grid).Error)

	// the day before gives the shape of the gap
	for ts := gapFillTime(9, 0, 0).AddDate(0, 0, -1); ts.Before(gapFillTime(10, 15, 0).AddDate(0, 0, -1)); ts = ts.Add(15 * time.Minute) {
		require.NoError(t, db.Instance.Exec(`INSERT INTO meters (meter, ts, energy, return_energy, recovered)
			SELECT id, ?, 1, 0, 0 FROM entities WHERE "group" = ?`, ts.Unix(), metrics.Grid).Error)
	}

	col, err := metrics.NewCollector(metrics.Grid, "grid", "", metrics.WithClock(clk))
	require.NoError(t, err)
	require.True(t, col.Recovering())

	site := &Site{
		log:        util.NewLogger("test"),
		valueChan:  make(chan util.Param, 16),
		collectors: map[string]*metrics.Collector{"grid": col},
	}
	site.restoreGapFill()

	return site, clk, col
}

func gapFillCount(t *testing.T) (n int64) {
	t.Helper()
	require.NoError(t, db.Instance.Raw(`SELECT COUNT(*) FROM meters`).Scan(&n).Error)
	return n
}

// read is a reading of the grid meter: 8 kWh drawn since the last one
func gapFillRead(t *testing.T, col *metrics.Collector, draw float64) {
	t.Helper()
	imp, exp := 100+draw, 10.0
	require.NoError(t, col.AddEnergy(&imp, &exp, 0))
}

// TestGapFillAfterRestart: once, when the counter has written the catch-up slot,
// for the downtime before it, and not again
func TestGapFillAfterRestart(t *testing.T) {
	site, clk, col := gapFillSite(t)
	assert.True(t, site.GetGapFillAuto(), "on by default")

	// the first slot after the start is not complete: nothing is checked
	gapFillRead(t, col, 8)
	site.updateGapFill(clk.Now())
	assert.EqualValues(t, 6, gapFillCount(t))
	assert.True(t, site.gapFill().checked.IsZero())

	// the slot is complete, the counter has not written it yet: wait
	clk.Set(gapFillTime(10, 15, 5))
	site.updateGapFill(clk.Now())
	assert.EqualValues(t, 6, gapFillCount(t))
	assert.False(t, site.gapFill().done)

	// the counter writes the catch-up slot of 10:00 (the reading at 10:15 still counts for it)
	gapFillRead(t, col, 9)
	require.False(t, col.Recovering())
	assert.EqualValues(t, 7, gapFillCount(t))

	// checked once per slot
	site.updateGapFill(clk.Now())
	assert.False(t, site.gapFill().done)

	// the next slot: 09:00 to 09:45 are filled, the catch-up slot keeps its share
	clk.Set(gapFillTime(10, 30, 5))
	site.updateGapFill(clk.Now())
	assert.True(t, site.gapFill().done)
	assert.EqualValues(t, 11, gapFillCount(t))

	var sum float64
	var recovered int64
	require.NoError(t, db.Instance.Raw(`SELECT SUM(energy), SUM(recovered) FROM meters WHERE ts >= ?`, gapFillTime(9, 0, 0).Unix()).Row().Scan(&sum, &recovered))
	assert.InDelta(t, 9.0, sum, 1e-9, "the energy of the catch-up slot, spread")
	assert.EqualValues(t, 5, recovered, "09:00 to 10:00 are recovered, 08:45 is measured")

	// once
	require.NoError(t, db.Instance.Exec(`DELETE FROM meters WHERE ts = ?`, gapFillTime(9, 30, 0).Unix()).Error)
	clk.Set(gapFillTime(10, 45, 5))
	site.updateGapFill(clk.Now())
	assert.EqualValues(t, 10, gapFillCount(t))
}

// TestGapFillWaitsAtMostTwoSlots: a counter that does not write its slot holds the
// fill back for one slot, then it runs with what is there
func TestGapFillWaitsAtMostTwoSlots(t *testing.T) {
	site, clk, col := gapFillSite(t)
	require.True(t, col.Recovering())
	gapFillRead(t, col, 8)
	site.updateGapFill(clk.Now()) // the first cycle

	clk.Set(gapFillTime(10, 15, 5))
	site.updateGapFill(clk.Now())
	assert.False(t, site.gapFill().done)

	clk.Set(gapFillTime(10, 30, 5))
	site.updateGapFill(clk.Now())
	assert.True(t, site.gapFill().done, "two slots after the start it runs without the counter")
	assert.EqualValues(t, 6, gapFillCount(t))
}

// TestGapFillSwitchOff: with the switch off nothing is written, the check is
// still done
func TestGapFillSwitchOff(t *testing.T) {
	site, clk, col := gapFillSite(t)
	require.NoError(t, site.SetGapFillAuto(false))
	assert.False(t, site.GetGapFillAuto())

	gapFillRead(t, col, 8)
	clk.Set(gapFillTime(10, 15, 5))
	gapFillRead(t, col, 9)
	clk.Set(gapFillTime(10, 30, 5))
	site.updateGapFill(clk.Now())
	clk.Add(15 * time.Minute)
	site.updateGapFill(clk.Now())
	assert.EqualValues(t, 7, gapFillCount(t))
}

// TestGapFillRestore: the switch is on without a setting, a saved value comes back
// and is published
func TestGapFillRestore(t *testing.T) {
	keepSettings(t)
	noSettingsDB(t)

	pub := make(chan util.Param, 4)
	a := &Site{log: util.NewLogger("test"), valueChan: pub}
	a.restoreGapFill()
	assert.True(t, a.GetGapFillAuto())
	assert.Equal(t, util.Param{Key: keys.GapFillAuto, Val: true}, <-pub)

	require.NoError(t, a.SetGapFillAuto(false))
	assert.Equal(t, util.Param{Key: keys.GapFillAuto, Val: false}, <-pub)

	b := &Site{log: util.NewLogger("test"), valueChan: pub}
	b.restoreGapFill()
	assert.False(t, b.GetGapFillAuto())
	assert.Equal(t, util.Param{Key: keys.GapFillAuto, Val: false}, <-pub)
}

// TestGapFillRetries: a failing fill is tried again in the next slot, three times at
// most, and is done only after it worked
func TestGapFillRetries(t *testing.T) {
	site, clk, col := gapFillSite(t)

	gapFillRead(t, col, 8)
	site.updateGapFill(clk.Now()) // the first cycle
	clk.Set(gapFillTime(10, 15, 5))
	gapFillRead(t, col, 9) // the catch-up slot is written
	require.False(t, col.Recovering())

	// the table is not there: the first attempt fails and the second works
	require.NoError(t, db.Instance.Exec(`ALTER TABLE meters RENAME TO meters_off`).Error)
	clk.Set(gapFillTime(10, 30, 5))
	site.updateGapFill(clk.Now())
	assert.False(t, site.gapFill().done, "a failure is not done")
	assert.Equal(t, 1, site.gapFill().failed)

	require.NoError(t, db.Instance.Exec(`ALTER TABLE meters_off RENAME TO meters`).Error)
	clk.Set(gapFillTime(10, 45, 5))
	site.updateGapFill(clk.Now())
	assert.True(t, site.gapFill().done)
	assert.EqualValues(t, 11, gapFillCount(t))
}

// TestGapFillGivesUp: after three failures in a row it stops
func TestGapFillGivesUp(t *testing.T) {
	site, clk, col := gapFillSite(t)

	gapFillRead(t, col, 8)
	site.updateGapFill(clk.Now())
	clk.Set(gapFillTime(10, 15, 5))
	gapFillRead(t, col, 9)
	require.NoError(t, db.Instance.Exec(`ALTER TABLE meters RENAME TO meters_off`).Error)

	for i, at := range []time.Time{gapFillTime(10, 30, 5), gapFillTime(10, 45, 5), gapFillTime(11, 0, 5)} {
		clk.Set(at)
		site.updateGapFill(clk.Now())
		assert.Equal(t, i == 2, site.gapFill().done, "attempt %d", i+1)
	}
	assert.Equal(t, 3, site.gapFill().failed)

	require.NoError(t, db.Instance.Exec(`ALTER TABLE meters_off RENAME TO meters`).Error)
	before := gapFillCount(t)
	clk.Set(gapFillTime(11, 15, 5))
	site.updateGapFill(clk.Now())
	assert.Equal(t, before, gapFillCount(t), "not tried again")
}
