package metrics

import (
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPeakCompleted: the running slot and recovered slots do not count, a start
// leaves out the slots before it, the earliest of equal slots gives the time, and
// the slot is queried once
func TestPeakCompleted(t *testing.T) {
	clk := clock.NewMock()

	loc := time.Now().Location()
	day := func(d, hour, min int) time.Time {
		return time.Date(2026, 11, d, hour, min, 0, 0, loc)
	}
	clk.Set(day(3, 12, 20))

	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, SetupSchema())

	col, err := NewCollector(Grid, "grid", "", WithClock(clk))
	require.NoError(t, err)
	var cache CompletedPeak

	col.started = clk.Now() // the collector is in the running slot
	e := col.entity
	require.NoError(t, persist(e, day(1, 10, 0), 5.0, 0, nil, false))
	require.NoError(t, persist(e, day(1, 10, 15), 5.0, 0, nil, false))
	require.NoError(t, persist(e, day(2, 9, 0), 7.0, 0, nil, true)) // recovered
	require.NoError(t, persist(e, day(2, 14, 0), 2.0, 0, nil, false))
	require.NoError(t, persist(e, day(3, 12, 0), 1.0, 0, nil, false))

	// the running slot is higher: it does not count, evcc's days have it
	col.accu.Energy = 9.0
	days, err := col.DailyPeakEnergy()
	require.NoError(t, err)
	assert.InDelta(t, 9.0, *days[2], 1e-9)

	energy, at, err := col.PeakCompleted(time.Time{}, &cache)
	require.NoError(t, err)
	assert.InDelta(t, 5.0, energy, 1e-9, "the running and the recovered slot do not count")
	assert.True(t, at.Equal(day(1, 10, 0)), "the first of equal slots: %v", at)

	// the slot is cached: the table is gone, the answer stays
	require.NoError(t, db.Instance.Migrator().DropTable("meters"))
	again, _, err := col.PeakCompleted(time.Time{}, &cache)
	require.NoError(t, err)
	assert.Equal(t, energy, again)
}

func TestPeakCompletedSince(t *testing.T) {
	clk := clock.NewMock()

	loc := time.Now().Location()
	day := func(d, hour, min int) time.Time {
		return time.Date(2026, 11, d, hour, min, 0, 0, loc)
	}
	clk.Set(day(3, 12, 20))

	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, SetupSchema())

	col, err := NewCollector(Grid, "grid", "", WithClock(clk))
	require.NoError(t, err)
	var cache CompletedPeak

	col.started = clk.Now() // the collector is in the running slot
	e := col.entity
	require.NoError(t, persist(e, day(1, 10, 0), 5.0, 0, nil, false))
	require.NoError(t, persist(e, day(2, 14, 0), 2.0, 0, nil, false))
	require.NoError(t, persist(e, day(3, 12, 0), 1.0, 0, nil, false))

	// a reset in the slot of the 5 kWh one: it does not count
	energy, at, err := col.PeakCompleted(day(1, 10, 7), &cache)
	require.NoError(t, err)
	assert.InDelta(t, 2.0, energy, 1e-9)
	assert.True(t, at.Equal(day(2, 14, 0)))

	// a start exactly at a slot counts it
	energy, at, err = col.PeakCompleted(day(1, 10, 0), &cache)
	require.NoError(t, err)
	assert.InDelta(t, 5.0, energy, 1e-9)
	assert.True(t, at.Equal(day(1, 10, 0)))

	// nothing since: zero
	energy, at, err = col.PeakCompleted(day(3, 12, 10), &cache)
	require.NoError(t, err)
	assert.Zero(t, energy)
	assert.True(t, at.IsZero())
}

// TestPeakCompletedOtherCollector: the cache belongs to a collector, another one
// is queried at once
func TestPeakCompletedOtherCollector(t *testing.T) {
	clk := clock.NewMock()
	clk.Set(time.Date(2026, 11, 3, 12, 20, 0, 0, time.Now().Location()))

	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, SetupSchema())

	a, err := NewCollector(Grid, "grid", "", WithClock(clk))
	require.NoError(t, err)
	b, err := NewCollector(GridPeak, GridPeakName, GridPeakName, WithClock(clk))
	require.NoError(t, err)

	require.NoError(t, persist(a.entity, time.Date(2026, 11, 1, 10, 0, 0, 0, time.Now().Location()), 5.0, 0, nil, false))
	require.NoError(t, persist(b.entity, time.Date(2026, 11, 2, 10, 0, 0, 0, time.Now().Location()), 2.0, 0, nil, false))
	a.started, b.started = clk.Now(), clk.Now()

	var cache CompletedPeak
	energy, _, err := a.PeakCompleted(time.Time{}, &cache)
	require.NoError(t, err)
	assert.InDelta(t, 5.0, energy, 1e-9)

	energy, _, err = b.PeakCompleted(time.Time{}, &cache)
	require.NoError(t, err)
	assert.InDelta(t, 2.0, energy, 1e-9)
}

// TestPeakCompletedBeforeAdvance: as long as the collector has not moved into the
// running slot, the slot that just ended is not written and the answer is not kept
func TestPeakCompletedBeforeAdvance(t *testing.T) {
	clk := clock.NewMock()
	clk.Set(time.Date(2026, 11, 3, 12, 0, 0, 0, time.Now().Location()))

	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, SetupSchema())

	col, err := NewCollector(Grid, "grid", "", WithClock(clk))
	require.NoError(t, err)
	var cache CompletedPeak

	require.NoError(t, col.AddEnergy(nil, nil, 0))
	clk.Add(14 * time.Minute)
	require.NoError(t, col.AddEnergy(nil, nil, 12000))
	clk.Add(2 * time.Minute) // 12:16, the collector still is in the slot of 12:00

	energy, _, err := col.PeakCompleted(time.Time{}, &cache)
	require.NoError(t, err)
	assert.Zero(t, energy, "not written yet")

	// the collector's next update writes it: the answer is not the primed one
	require.NoError(t, col.AddEnergy(nil, nil, 12000))
	energy, at, err := col.PeakCompleted(time.Time{}, &cache)
	require.NoError(t, err)
	assert.InDelta(t, 3.2, energy, 1e-9) // 12 kW for 16 minutes, the update books it to the slot it was in
	assert.True(t, at.Equal(time.Date(2026, 11, 3, 12, 0, 0, 0, time.Now().Location())))
}
