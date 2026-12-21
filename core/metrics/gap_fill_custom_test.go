package metrics

import (
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gapDB is a database with the schema, in UTC
func gapDB(t *testing.T) {
	t.Helper()

	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, SetupSchema())

	local := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = local })
}

func gapTime(d, h, m int) time.Time { return time.Date(2026, 9, d, h, m, 0, 0, time.UTC) }

// gapSlotsOf returns the stored slots of an entity in [from,to) by ts
func gapSlotsOf(t *testing.T, e entity, from, to time.Time) map[int64]meter {
	t.Helper()

	var rows []meter
	require.NoError(t, db.Instance.Where("meter = ? AND ts >= ? AND ts < ?", e.Id, from.Unix(), to.Unix()).Find(&rows).Error)

	res := make(map[int64]meter, len(rows))
	for _, r := range rows {
		res[r.Timestamp] = r
	}
	return res
}

// gapFixture is a grid counter that is down from 08:00 to 09:45 on the 10th
// (8 slots) and writes the catch-up slot of 10:00 with 4 kWh draw and 0.8 kWh feed-in.
// The day before has the shape of weights, one per slot of 08:00 to 10:00.
func gapFixture(t *testing.T, weights, returnWeights []float64) entity {
	t.Helper()
	return gapFixtureOf(t, Grid, weights, returnWeights)
}

// gapFixtureOf is gapFixture for a counter of another group
func gapFixtureOf(t *testing.T, group string, weights, returnWeights []float64) entity {
	t.Helper()
	gapDB(t)

	grid, err := createEntity(group, group, group)
	require.NoError(t, err)

	slot := time.Duration(slotSeconds) * time.Second
	for i := range 9 {
		ts := gapTime(9, 8, 0).Add(time.Duration(i) * slot)
		if weights != nil {
			require.NoError(t, persist(grid, ts, weights[i], returnWeights[i], nil, false))
		}
	}
	require.NoError(t, persist(grid, gapTime(10, 7, 45), 1, 0, nil, false))
	require.NoError(t, persist(grid, gapTime(10, 10, 0), 4, 0.8, nil, true))

	return grid
}

func gapSum(rows map[int64]meter) (e, re float64) {
	for _, r := range rows {
		e += r.Energy
		re += r.ReturnEnergy
	}
	return
}

// TestGapFillSpreadByDayBefore: the energy of the catch-up slot is spread by the
// shape of the day before, draw and feed-in each on their own; the sum stays
func TestGapFillSpreadByDayBefore(t *testing.T) {
	grid := gapFixture(t,
		[]float64{1, 1, 1, 1, 2, 2, 2, 2, 4},
		[]float64{0, 0, 0, 0, 0, 0, 0, 0, 1})

	plan, err := planGapFill(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	require.Len(t, plan.parts, 1)
	part := plan.parts[0]
	assert.Equal(t, 8, part.slots)

	assert.InDelta(t, 4.0*1/16, part.energy[0], 1e-12)
	assert.InDelta(t, 4.0*2/16, part.energy[4], 1e-12)
	assert.InDelta(t, 4.0*4/16, part.energy[8], 1e-12, "the catch-up slot keeps its share")
	assert.InDelta(t, 0, part.returnE[0], 1e-12)
	assert.InDelta(t, 0.8, part.returnE[8], 1e-12, "all feed-in of the day before was in that slot")

	written, err := FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	assert.EqualValues(t, 8, written)

	rows := gapSlotsOf(t, grid, gapTime(10, 8, 0), gapTime(10, 10, 15))
	require.Len(t, rows, 9)
	e, re := gapSum(rows)
	assert.InDelta(t, 4.0, e, 1e-12, "no energy appears or goes missing")
	assert.InDelta(t, 0.8, re, 1e-12)
	for ts, r := range rows {
		assert.Equal(t, slotRecovered, r.Recovered, time.Unix(ts, 0).String())
	}
	assert.Equal(t, slotMeasured, gapSlotsOf(t, grid, gapTime(10, 7, 45), gapTime(10, 8, 0))[gapTime(10, 7, 45).Unix()].Recovered)
}

// TestGapFillEven: without a shape (no day before, or only 0 there) a counter
// with no daily course (here the battery) is spread evenly
func TestGapFillEven(t *testing.T) {
	for name, weights := range map[string][]float64{
		"no day before": nil,
		"zero":          make([]float64, 9),
	} {
		t.Run(name, func(t *testing.T) {
			bat := gapFixtureOf(t, Battery, weights, weights)

			written, err := FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
			require.NoError(t, err)
			assert.EqualValues(t, 8, written)

			rows := gapSlotsOf(t, bat, gapTime(10, 8, 0), gapTime(10, 10, 15))
			require.Len(t, rows, 9)
			for _, r := range rows {
				assert.InDelta(t, 4.0/9, r.Energy, 1e-12)
				assert.InDelta(t, 0.8/9, r.ReturnEnergy, 1e-12)
			}
			e, _ := gapSum(rows)
			assert.InDelta(t, 4.0, e, 1e-12)
		})
	}
}

// TestGapFillNoShapeNoNight: production and feed-in never come evenly over the
// night. Without any day to take the shape from the gap of the counter is left out,
// with a shape of only 0 the energy stays in the catch-up slot.
func TestGapFillNoShapeNoNight(t *testing.T) {
	for _, group := range []string{PV, Grid} {
		t.Run(group+" without a day before", func(t *testing.T) {
			e := gapFixtureOf(t, group, nil, nil)

			plan, err := planGapFill(gapTime(10, 0, 0), gapTime(11, 0, 0))
			require.NoError(t, err)
			assert.Empty(t, plan.parts)
			assert.Empty(t, plan.gaps)

			written, err := FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
			require.NoError(t, err)
			assert.Zero(t, written)
			rows := gapSlotsOf(t, e, gapTime(10, 8, 0), gapTime(10, 10, 15))
			require.Len(t, rows, 1)
			assert.InDelta(t, 4.0, rows[gapTime(10, 10, 0).Unix()].Energy, 1e-12, "all in the catch-up slot")
		})
	}

	t.Run("pv shape of only 0", func(t *testing.T) {
		pv := gapFixtureOf(t, PV, make([]float64, 9), make([]float64, 9))
		_, err := FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
		require.NoError(t, err)
		rows := gapSlotsOf(t, pv, gapTime(10, 8, 0), gapTime(10, 10, 15))
		require.Len(t, rows, 9)
		for ts, r := range rows {
			want := 0.0
			if ts == gapTime(10, 10, 0).Unix() {
				want = 4
			}
			assert.InDelta(t, want, r.Energy, 1e-12)
		}
	})

	t.Run("grid feed-in without a feed-in the day before", func(t *testing.T) {
		grid := gapFixture(t, []float64{1, 1, 1, 1, 1, 1, 1, 1, 1}, make([]float64, 9))
		_, err := FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
		require.NoError(t, err)
		rows := gapSlotsOf(t, grid, gapTime(10, 8, 0), gapTime(10, 10, 15))
		assert.InDelta(t, 4.0/9, rows[gapTime(10, 8, 0).Unix()].Energy, 1e-12, "the draw is even")
		assert.InDelta(t, 0, rows[gapTime(10, 8, 0).Unix()].ReturnEnergy, 1e-12)
		assert.InDelta(t, 0.8, rows[gapTime(10, 10, 0).Unix()].ReturnEnergy, 1e-12, "the feed-in stays")
	})
}

// TestGapFillMissingReferenceSlot: a slot missing the day before takes the same slot
// of an earlier day, else 0
func TestGapFillMissingReferenceSlot(t *testing.T) {
	grid := gapFixture(t, []float64{1, 1, 1, 1, 2, 2, 2, 2, 4}, make([]float64, 9))
	// 09:00 is missing the day before, the day before that has 6
	require.NoError(t, db.Instance.Exec(`DELETE FROM meters WHERE meter = ? AND ts = ?`, grid.Id, gapTime(9, 9, 0).Unix()).Error)
	require.NoError(t, persist(grid, gapTime(8, 9, 0), 6, 0, nil, false))

	plan, err := planGapFill(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	require.Len(t, plan.parts, 1)
	// weights 1,1,1,1,6,2,2,2,4 = 20
	assert.InDelta(t, 4.0*6/20, plan.parts[0].energy[4], 1e-12)
	assert.InDelta(t, 4.0*1/20, plan.parts[0].energy[0], 1e-12)

	// no earlier day either: 0
	require.NoError(t, db.Instance.Exec(`DELETE FROM meters WHERE meter = ? AND ts = ?`, grid.Id, gapTime(8, 9, 0).Unix()).Error)
	plan, err = planGapFill(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	assert.InDelta(t, 0, plan.parts[0].energy[4], 1e-12)
	assert.InDelta(t, 4.0*1/14, plan.parts[0].energy[0], 1e-12)
}

// TestGapFillDayBeforeRecovered: a day before that holds catch-up energy is no shape
func TestGapFillDayBeforeRecovered(t *testing.T) {
	grid := gapFixture(t, []float64{1, 1, 1, 1, 2, 2, 2, 2, 4}, make([]float64, 9))
	require.NoError(t, db.Instance.Exec(`UPDATE meters SET recovered = ? WHERE meter = ? AND ts = ?`,
		slotRecovered, grid.Id, gapTime(9, 9, 0).Unix()).Error)

	_, err := FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)

	rows := gapSlotsOf(t, grid, gapTime(10, 8, 0), gapTime(10, 10, 15))
	assert.InDelta(t, 4.0/14, rows[gapTime(10, 8, 0).Unix()].Energy, 1e-12, "09:00 of the day before is no shape: 0")
	assert.InDelta(t, 0, rows[gapTime(10, 9, 0).Unix()].Energy, 1e-12)
}

// TestGapFillLongGapRepeatsDay: a gap longer than a day takes the last day before it
func TestGapFillLongGapRepeatsDay(t *testing.T) {
	gapDB(t)

	grid, err := createEntity(Grid, Grid, Grid)
	require.NoError(t, err)

	slot := time.Duration(slotSeconds) * time.Second
	// the 8th is measured, 1 kWh at noon, else 0
	for ts := gapTime(8, 0, 0); ts.Before(gapTime(9, 0, 0)); ts = ts.Add(slot) {
		e := 0.0
		if ts.Hour() == 12 && ts.Minute() == 0 {
			e = 1
		}
		require.NoError(t, persist(grid, ts, e, 0, nil, false))
	}
	// down from the 9th 00:00 to the 10th 23:45, back at midnight of the 11th
	require.NoError(t, persist(grid, gapTime(11, 0, 0), 6, 0, nil, true))

	_, err = FillGaps(gapTime(11, 0, 0), gapTime(12, 0, 0))
	require.NoError(t, err)

	rows := gapSlotsOf(t, grid, gapTime(9, 0, 0), gapTime(11, 0, 0).Add(slot))
	require.Len(t, rows, 2*96+1)
	// noon of the 8th is repeated on the 9th and 10th, 1 of 2 each
	assert.InDelta(t, 3.0, rows[gapTime(9, 12, 0).Unix()].Energy, 1e-12)
	assert.InDelta(t, 3.0, rows[gapTime(10, 12, 0).Unix()].Energy, 1e-12)
	assert.InDelta(t, 0.0, rows[gapTime(11, 0, 0).Unix()].Energy, 1e-12)
	e, _ := gapSum(rows)
	assert.InDelta(t, 6.0, e, 1e-12)
}

// TestGapFillLimits: longer than 7 days, no slot before and a gap evcc interpolated
// stay as they are
func TestGapFillLimits(t *testing.T) {
	slot := time.Duration(slotSeconds) * time.Second

	t.Run("seven days", func(t *testing.T) {
		gapDB(t)
		grid, err := createEntity(Battery, Battery, Battery)
		require.NoError(t, err)

		start := gapTime(1, 0, 0)
		require.NoError(t, persist(grid, start, 1, 0, nil, false))
		// 672 missing slots are the longest gap
		require.NoError(t, persist(grid, start.Add(673*slot), 5, 0, nil, true))
		written, err := FillGaps(start, start.Add(24*time.Hour*8))
		require.NoError(t, err)
		assert.EqualValues(t, 672, written)

		// one more is too long
		require.NoError(t, persist(grid, start.Add(2000*slot), 1, 0, nil, false))
		require.NoError(t, persist(grid, start.Add(2674*slot), 5, 0, nil, true))
		written, err = FillGaps(start.Add(2674*slot), start.Add(2675*slot))
		require.NoError(t, err)
		assert.Zero(t, written)
		assert.Len(t, gapSlotsOf(t, grid, start.Add(2001*slot), start.Add(2674*slot)), 0)
	})

	t.Run("no slot before", func(t *testing.T) {
		gapDB(t)
		grid, err := createEntity(Grid, Grid, Grid)
		require.NoError(t, err)

		require.NoError(t, persist(grid, gapTime(10, 10, 0), 4, 0, nil, true))
		written, err := FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
		require.NoError(t, err)
		assert.Zero(t, written)
	})

	t.Run("interpolated", func(t *testing.T) {
		gapDB(t)
		grid, err := createEntity(Grid, Grid, Grid)
		require.NoError(t, err)

		require.NoError(t, persist(grid, gapTime(10, 9, 30), 2, 0, nil, false))
		require.NoError(t, db.Instance.Exec(`INSERT INTO meters (meter, ts, energy, return_energy, recovered) VALUES (?, ?, 3, 0, ?)`,
			grid.Id, gapTime(10, 9, 45).Unix(), slotInterpolated).Error)
		require.NoError(t, persist(grid, gapTime(10, 10, 0), 4, 0, nil, false))

		written, err := FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
		require.NoError(t, err)
		assert.Zero(t, written)
		assert.Len(t, gapSlotsOf(t, grid, gapTime(10, 0, 0), gapTime(11, 0, 0)), 3)
	})

	t.Run("single slot before a catch-up slot", func(t *testing.T) {
		gapDB(t)
		grid, err := createEntity(Battery, Battery, Battery)
		require.NoError(t, err)

		require.NoError(t, persist(grid, gapTime(10, 9, 30), 2, 0, nil, false))
		require.NoError(t, persist(grid, gapTime(10, 10, 0), 4, 0, nil, true))

		// evcc interpolates between measured slots only, the catch-up slot is none
		written, err := FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
		require.NoError(t, err)
		assert.EqualValues(t, 1, written)
		rows := gapSlotsOf(t, grid, gapTime(10, 9, 30), gapTime(10, 10, 15))
		assert.InDelta(t, 2.0, rows[gapTime(10, 9, 45).Unix()].Energy, 1e-12)
		assert.InDelta(t, 2.0, rows[gapTime(10, 10, 0).Unix()].Energy, 1e-12)
	})

	t.Run("temperature and forecast", func(t *testing.T) {
		gapDB(t)
		for _, g := range []string{Temperature, Forecast, Home} {
			e, err := createEntity(g, g+"x", g)
			require.NoError(t, err)
			require.NoError(t, persist(e, gapTime(10, 9, 0), 1, 0, nil, false))
			require.NoError(t, persist(e, gapTime(10, 10, 0), 4, 0, nil, true))
		}
		written, err := FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
		require.NoError(t, err)
		assert.Zero(t, written)
	})
}

// TestGapFillHome: the home consumption of the gap comes from the balance, never
// below 0 and only where the home slot is missing; missing battery and loadpoint
// count 0
func TestGapFillHome(t *testing.T) {
	gapDB(t)

	grid, err := createEntity(Grid, Grid, Grid)
	require.NoError(t, err)
	pv, err := createEntity(PV, "pv", "pv")
	require.NoError(t, err)
	bat, err := createEntity(Battery, "bat", "bat")
	require.NoError(t, err)
	lp, err := createEntity(Loadpoint, "lp", "lp")
	require.NoError(t, err)
	home, err := createEntity(Home, "home", "home")
	require.NoError(t, err)
	// the day before for the shape of grid and pv: the same every slot
	for i := range 4 {
		ts := gapTime(9, 8, 0).Add(time.Duration(i) * 15 * time.Minute)
		require.NoError(t, persist(grid, ts, 1, 1, nil, false))
		require.NoError(t, persist(pv, ts, 1, 0, nil, false))
	}

	// down from 08:00 to 08:30, back at 08:45 with 3 slots worth of energy
	prev := gapTime(10, 7, 45)
	for _, e := range []entity{grid, pv, bat, lp} {
		require.NoError(t, persist(e, prev, 0, 0, nil, false))
	}
	require.NoError(t, persist(grid, gapTime(10, 8, 45), 3, 0.6, nil, true))  // 1 and 0.2 a slot
	require.NoError(t, persist(pv, gapTime(10, 8, 45), 6, 0, nil, true))      // 2 a slot
	require.NoError(t, persist(bat, gapTime(10, 8, 45), 0.6, 1.2, nil, true)) // in 0.2, out 0.4
	require.NoError(t, persist(lp, gapTime(10, 8, 45), 0.3, 0, nil, true))    // 0.1 a slot
	// the home slot of 08:30 exists and stays
	require.NoError(t, persist(home, gapTime(10, 8, 30), 9, 0, nil, false))

	// even over 4 slots (3 missing and the catch-up slot)
	plan, err := planGapFill(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)

	got := map[int64]float64{}
	for _, h := range plan.home {
		got[h.ts] = h.energy
		assert.Equal(t, home.Id, h.meter)
	}
	// even over 4 slots: 0.75 draw, 0.15 feed-in, 1.5 PV, 0.15 in, 0.3 out, 0.075 loadpoint
	want := 1.5 + 0.75 + 0.3 - 0.15 - 0.15 - 0.075
	assert.Len(t, got, 3, "08:30 has a home slot")
	assert.InDelta(t, want, got[gapTime(10, 8, 0).Unix()], 1e-12)
	assert.InDelta(t, want, got[gapTime(10, 8, 15).Unix()], 1e-12)
	assert.InDelta(t, want, got[gapTime(10, 8, 45).Unix()], 1e-12)
	assert.NotContains(t, got, gapTime(10, 8, 30).Unix())

	require.Len(t, plan.gaps, 1)
	groups := map[string]GapEnergy{}
	for _, g := range plan.gaps[0].Groups {
		groups[g.Group] = g
	}
	assert.InDelta(t, 3.0, groups[Grid].Energy, 1e-12)
	assert.InDelta(t, 3*want, groups[Home].Energy, 1e-12)

	written, err := FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	assert.EqualValues(t, 4*3+3, written, "3 slots of 4 counters and 3 home slots")

	rows := gapSlotsOf(t, home, gapTime(10, 8, 0), gapTime(10, 9, 0))
	assert.InDelta(t, 9.0, rows[gapTime(10, 8, 30).Unix()].Energy, 1e-12, "the home slot that exists stays")
	assert.Equal(t, slotMeasured, rows[gapTime(10, 8, 30).Unix()].Recovered)
	assert.Equal(t, slotRecovered, rows[gapTime(10, 8, 0).Unix()].Recovered)
}

// TestGapFillHomeNeedsAllCounters: a counter that had values before the gap but has
// none in a slot of it (no catch-up slot, e.g. a second pv meter by power) leaves
// the home of that slot out
func TestGapFillHomeNeedsAllCounters(t *testing.T) {
	gapDB(t)

	grid, err := createEntity(Grid, Grid, Grid)
	require.NoError(t, err)
	pv, err := createEntity(PV, "pv", "pv")
	require.NoError(t, err)
	other, err := createEntity(PV, "pv2", "pv2")
	require.NoError(t, err)
	_, err = createEntity(Home, "home", "home")
	require.NoError(t, err)

	for _, e := range []entity{grid, pv, other} {
		require.NoError(t, persist(e, gapTime(10, 7, 45), 1, 0, nil, false))
	}
	for i := range 2 {
		ts := gapTime(9, 8, 0).Add(time.Duration(i) * 15 * time.Minute)
		require.NoError(t, persist(grid, ts, 1, 1, nil, false))
		require.NoError(t, persist(pv, ts, 1, 0, nil, false))
	}
	require.NoError(t, persist(grid, gapTime(10, 8, 15), 2, 0, nil, true))
	require.NoError(t, persist(pv, gapTime(10, 8, 15), 2, 0, nil, true))

	plan, err := planGapFill(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	assert.Len(t, plan.parts, 2)
	assert.Empty(t, plan.home, "pv2 has no value in the gap")

	// the counter has its slots: the home is there
	require.NoError(t, persist(other, gapTime(10, 8, 0), 1, 0, nil, false))
	require.NoError(t, persist(other, gapTime(10, 8, 15), 1, 0, nil, false))
	plan, err = planGapFill(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	assert.Len(t, plan.home, 2)
}

// TestGapFillPreviewInternalCounters: the peak counter, forecast and temperature are
// neither spread nor shown, nor are EEG counters without their parent
func TestGapFillPreviewInternalCounters(t *testing.T) {
	gapDB(t)

	for _, e := range [][3]string{{GridPeak, GridPeakName, ""}, {Meter, FeedInEeg, ""}, {Meter, ImportEeg, ""}, {Forecast, Forecast, ""}, {Temperature, Temperature, ""}} {
		ent, err := createEntity(e[0], e[1], e[1])
		require.NoError(t, err)
		require.NoError(t, persist(ent, gapTime(10, 7, 45), 1, 0, nil, false))
		require.NoError(t, persist(ent, gapTime(10, 10, 0), 4, 0, nil, true))
	}
	other, err := createEntity(Meter, "heatpump", "heatpump")
	require.NoError(t, err)
	require.NoError(t, persist(other, gapTime(10, 7, 45), 1, 0, nil, false))
	require.NoError(t, persist(other, gapTime(10, 10, 0), 4, 0, nil, true))

	sums, err := GapFillSummary(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	require.Len(t, sums, 1)
	require.Len(t, sums[0].Groups, 1)
	assert.Equal(t, Meter, sums[0].Groups[0].Group)
	assert.InDelta(t, 4.0, sums[0].Groups[0].Energy, 1e-12, "only the heat pump counts")
}

// TestGapFillSummaryHomePerGap: two restarts are two gaps, each with its own home;
// counters of one restart with different starts are one gap from the earliest start
func TestGapFillSummaryHomePerGap(t *testing.T) {
	gapDB(t)

	grid, err := createEntity(Grid, Grid, Grid)
	require.NoError(t, err)
	pv, err := createEntity(PV, "pv", "pv")
	require.NoError(t, err)
	_, err = createEntity(Home, "home", "home")
	require.NoError(t, err)

	// a day of shape for both, 1 a slot
	for ts := gapTime(9, 0, 0); ts.Before(gapTime(10, 0, 0)); ts = ts.Add(15 * time.Minute) {
		require.NoError(t, persist(grid, ts, 1, 0, nil, false))
		require.NoError(t, persist(pv, ts, 1, 0, nil, false))
	}
	// restart 1: grid down 08:00 and 08:15, pv down 08:15 only, both back at 08:30
	require.NoError(t, persist(grid, gapTime(10, 7, 45), 1, 0, nil, false))
	require.NoError(t, persist(pv, gapTime(10, 7, 45), 1, 0, nil, false))
	require.NoError(t, persist(pv, gapTime(10, 8, 0), 1, 0, nil, false))
	require.NoError(t, persist(grid, gapTime(10, 8, 30), 3, 0, nil, true))
	require.NoError(t, persist(pv, gapTime(10, 8, 30), 2, 0, nil, true))
	// restart 2 at 12:00 after 11:45
	require.NoError(t, persist(grid, gapTime(10, 11, 45), 1, 0, nil, false))
	require.NoError(t, persist(pv, gapTime(10, 11, 45), 1, 0, nil, false))
	require.NoError(t, persist(grid, gapTime(10, 12, 15), 2, 0, nil, true))
	require.NoError(t, persist(pv, gapTime(10, 12, 15), 2, 0, nil, true))

	sums, err := GapFillSummary(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	require.Len(t, sums, 2)

	home := func(g Gap) float64 {
		for _, e := range g.Groups {
			if e.Group == Home {
				return e.Energy
			}
		}
		return -1
	}
	assert.True(t, sums[0].Start.Equal(gapTime(10, 8, 0)))
	assert.Equal(t, 2, sums[0].Slots, "from the earliest start of its counters")
	assert.True(t, sums[1].Start.Equal(gapTime(10, 12, 0)))
	assert.Equal(t, 1, sums[1].Slots)
	// 3 slots of draw 1 and pv 1 each, 2 slots of draw 1 and pv 1 each
	assert.InDelta(t, 6.0, home(sums[0]), 1e-12)
	assert.InDelta(t, 4.0, home(sums[1]), 1e-12)
}

// TestGapFillHomeFloor: a negative balance is 0, and without draw or production
// there is no home slot
func TestGapFillHomeFloor(t *testing.T) {
	gapDB(t)

	grid, err := createEntity(Grid, Grid, Grid)
	require.NoError(t, err)
	pv, err := createEntity(PV, "pv", "pv")
	require.NoError(t, err)
	_, err = createEntity(Home, "home", "home")
	require.NoError(t, err)
	bat, err := createEntity(Battery, "bat", "bat")
	require.NoError(t, err)

	// feed-in above production and no battery out
	for _, e := range []entity{grid, pv, bat} {
		require.NoError(t, persist(e, gapTime(10, 7, 45), 0, 0, nil, false))
	}
	for _, ts := range []time.Time{gapTime(9, 8, 0), gapTime(9, 8, 15)} {
		require.NoError(t, persist(grid, ts, 1, 1, nil, false))
		require.NoError(t, persist(pv, ts, 1, 0, nil, false))
	}
	require.NoError(t, persist(grid, gapTime(10, 8, 15), 0, 4, nil, true))
	require.NoError(t, persist(pv, gapTime(10, 8, 15), 2, 0, nil, true))
	require.NoError(t, persist(bat, gapTime(10, 8, 15), 0, 0, nil, true))
	plan, err := planGapFill(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	require.Len(t, plan.home, 2)
	for _, h := range plan.home {
		assert.Zero(t, h.energy)
	}
}

// TestGapFillApply: the catch-up slot stays a catch-up slot, the rolled up days of
// the gap are dropped, a second run changes nothing
func TestGapFillApply(t *testing.T) {
	one := []float64{1, 1, 1, 1, 1, 1, 1, 1, 1}
	grid := gapFixture(t, one, one)
	require.NoError(t, db.Instance.Create(&energySum{Start: gapTime(10, 0, 0).Unix(), Meter: grid.Id, Energy: 9}).Error)
	require.NoError(t, db.Instance.Create(&flowDay{Day: gapTime(10, 0, 0).Unix(), Data: "{}"}).Error)
	require.NoError(t, db.Instance.Create(&energySum{Start: gapTime(9, 0, 0).Unix(), Meter: grid.Id, Energy: 9}).Error)

	sums, err := GapFillSummary(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	require.Len(t, sums, 1)
	assert.True(t, sums[0].Start.Equal(gapTime(10, 8, 0)))
	assert.Equal(t, 8, sums[0].Slots)
	require.Len(t, sums[0].Groups, 1)
	assert.Equal(t, Grid, sums[0].Groups[0].Group)
	assert.InDelta(t, 4.0, sums[0].Groups[0].Energy, 1e-12)

	// the summary changes nothing
	assert.Len(t, gapSlotsOf(t, grid, gapTime(10, 0, 0), gapTime(11, 0, 0)), 2)
	var n int64
	require.NoError(t, db.Instance.Model(new(energySum)).Count(&n).Error)
	assert.EqualValues(t, 2, n)

	written, err := FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	assert.EqualValues(t, 8, written)

	var sumsLeft []energySum
	require.NoError(t, db.Instance.Find(&sumsLeft).Error)
	require.Len(t, sumsLeft, 1, "only the day before the gap stays rolled up")
	assert.Equal(t, gapTime(9, 0, 0).Unix(), sumsLeft[0].Start)
	var flows int64
	require.NoError(t, db.Instance.Model(new(flowDay)).Count(&flows).Error)
	assert.Zero(t, flows)

	before := gapSlotsOf(t, grid, gapTime(10, 0, 0), gapTime(11, 0, 0))

	written, err = FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	assert.Zero(t, written, "the gap is closed")
	assert.Equal(t, before, gapSlotsOf(t, grid, gapTime(10, 0, 0), gapTime(11, 0, 0)))

	sums, err = GapFillSummary(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	assert.Empty(t, sums)
}

// TestGapFillRange: an invalid range is an error
func TestGapFillRange(t *testing.T) {
	gapDB(t)

	for name, r := range map[string][2]time.Time{
		"zero":     {},
		"reversed": {gapTime(11, 0, 0), gapTime(10, 0, 0)},
		"empty":    {gapTime(10, 0, 0), gapTime(10, 0, 0)},
		"too long": {gapTime(1, 0, 0), gapTime(1, 0, 0).AddDate(0, 0, 400)},
	} {
		_, err := GapFillSummary(r[0], r[1])
		assert.ErrorIs(t, err, ErrGapRange, name)
		_, err = FillGaps(r[0], r[1])
		assert.ErrorIs(t, err, ErrGapRange, name)
	}
}

// TestGapFillNotInProfileAndPeak: the load profile and the monthly peak do not see
// the slots the fill wrote
func TestGapFillNotInProfileAndPeak(t *testing.T) {
	clk := clock.NewMock()
	clk.Set(gapTime(12, 12, 20))

	gapDB(t)
	col, err := NewCollector(Grid, "grid", "", WithClock(clk))
	require.NoError(t, err)
	col.started = clk.Now()
	grid := col.entity

	// a whole day for a complete profile
	for ts := gapTime(9, 0, 0); ts.Before(gapTime(10, 0, 0)); ts = ts.Add(15 * time.Minute) {
		require.NoError(t, persist(grid, ts, 1, 0, nil, false))
	}
	require.NoError(t, persist(grid, gapTime(10, 7, 45), 1, 0, nil, false))
	require.NoError(t, persist(grid, gapTime(10, 10, 0), 40, 0, nil, true))

	_, err = FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	require.Len(t, gapSlotsOf(t, grid, gapTime(10, 8, 0), gapTime(10, 10, 15)), 9)

	profile, err := col.EnergyProfile(gapTime(1, 0, 0))
	require.NoError(t, err)
	for i, v := range profile {
		assert.InDelta(t, 1.0, v, 1e-12, "slot %d: only measured slots count", i)
	}

	var cache CompletedPeak
	energy, _, err := col.PeakCompleted(time.Time{}, &cache)
	require.NoError(t, err)
	assert.InDelta(t, 1.0, energy, 1e-12)
}

// TestRecovering: the collector reports a restore until its first slot is written
func TestRecovering(t *testing.T) {
	var c Collector
	assert.False(t, c.Recovering())
	c.restored = true
	assert.True(t, c.Recovering())
}

// TestGapFillHomeNotWithGapLeftOut: a pv gap left out for want of a shape keeps its
// energy in the catch-up slot, so the home of that gap would be made up from it
func TestGapFillHomeNotWithGapLeftOut(t *testing.T) {
	gapDB(t)

	grid, err := createEntity(Grid, Grid, Grid)
	require.NoError(t, err)
	pv, err := createEntity(PV, "pv", "pv")
	require.NoError(t, err)
	_, err = createEntity(Home, "home", "home")
	require.NoError(t, err)

	// a shape for the grid only
	for i := range 3 {
		ts := gapTime(9, 8, 0).Add(time.Duration(i) * 15 * time.Minute)
		require.NoError(t, persist(grid, ts, 1, 0, nil, false))
	}
	for _, e := range []entity{grid, pv} {
		require.NoError(t, persist(e, gapTime(10, 7, 45), 1, 0, nil, false))
	}
	require.NoError(t, persist(grid, gapTime(10, 8, 30), 3, 0, nil, true))
	require.NoError(t, persist(pv, gapTime(10, 8, 30), 6, 0, nil, true))

	plan, err := planGapFill(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	require.Len(t, plan.parts, 1, "the grid is spread, the pv left out")
	assert.Equal(t, grid.Id, plan.parts[0].meter)
	assert.Empty(t, plan.home, "no home from the pv catch-up slot")
}

// TestGapFillApplyChangedMeanwhile: a gap slot written between plan and write rolls
// the write back, the catch-up slot keeps its energy
func TestGapFillApplyChangedMeanwhile(t *testing.T) {
	one := []float64{1, 1, 1, 1, 1, 1, 1, 1, 1}
	grid := gapFixture(t, one, one)

	plan, err := planGapFill(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	require.Len(t, plan.parts, 1)

	require.NoError(t, persist(grid, gapTime(10, 9, 0), 0.5, 0, nil, false))

	_, err = plan.apply()
	require.ErrorIs(t, err, ErrGapChanged)

	rows := gapSlotsOf(t, grid, gapTime(10, 8, 0), gapTime(10, 10, 15))
	assert.Len(t, rows, 2, "only the slot written meanwhile and the catch-up slot")
	assert.InDelta(t, 4.0, rows[gapTime(10, 10, 0).Unix()].Energy, 1e-12)
}
