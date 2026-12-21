package metrics

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// eegGap stores a gap from 08:00 to 09:45 on the 10th with the catch-up slot of
// 10:00: 12 kWh export of which 6 kWh are EEG, 18 kWh pv of which 3 kWh are EEG
// import. The day before exports and produces in the last three slots only.
func eegGap(t *testing.T) (exp, imp entity) {
	t.Helper()
	gapDB(t)

	create := func(group, name string) entity {
		e, err := createEntity(group, name, name)
		require.NoError(t, err)
		return e
	}
	grid, pv := create(Grid, Grid), create(PV, "roof")
	exp, imp = create(Meter, FeedInEeg), create(Meter, ImportEeg)

	for i := range 9 {
		ts := gapTime(9, 8, 0).Add(time.Duration(i) * time.Duration(slotSeconds) * time.Second)
		var out, sun float64
		if i >= 6 {
			out, sun = 1, 1.5
		}
		require.NoError(t, persist(grid, ts, 0.1, out, nil, false))
		require.NoError(t, persist(pv, ts, sun, 0, nil, false))
	}

	before, after := gapTime(10, 7, 45), gapTime(10, 10, 0)
	for _, c := range []struct {
		e       entity
		in, out float64
	}{{grid, 0.9, 12}, {pv, 18, 0}, {exp, 6, 0}, {imp, 3, 0}} {
		require.NoError(t, persist(c.e, before, 0, 0, nil, false))
		require.NoError(t, persist(c.e, after, c.in, c.out, nil, true))
	}
	require.NoError(t, PersistEegPrices(after, eegPriceOf(0.1), eegPriceOf(0.2)))

	return exp, imp
}

// TestGapFillEeg: the EEG counters follow their parent, so the whole EEG share still
// counts after the fill, with its price
func TestGapFillEeg(t *testing.T) {
	exp, imp := eegGap(t)
	from, to := gapTime(10, 0, 0), gapTime(11, 0, 0)

	split := func() FeedInSplit {
		res, err := QueryFeedInSplit(from, to, "day")
		require.NoError(t, err)
		require.Len(t, res, 1)
		return res[0]
	}
	require.InDelta(t, 6, split().Eeg, 1e-9, "before the fill")

	_, err := FillGaps(from, to)
	require.NoError(t, err)

	s := split()
	assert.InDelta(t, 12, s.Export, 1e-9)
	assert.InDelta(t, 6, s.Eeg, 1e-9)
	assert.InDelta(t, 0.6, s.EegRevenue, 1e-9)

	for _, c := range []struct {
		e    entity
		want float64
	}{{exp, 6}, {imp, 3}} {
		rows := gapSlotsOf(t, c.e, gapTime(10, 8, 0), gapTime(10, 10, 15))
		require.Len(t, rows, 9)
		sum, _ := gapSum(rows)
		assert.InDelta(t, c.want, sum, 1e-9, "no energy appears or goes missing")
		assert.Zero(t, rows[gapTime(10, 8, 0).Unix()].Energy, "nothing without export and sun")
		assert.InDelta(t, c.want/3, rows[gapTime(10, 9, 30).Unix()].Energy, 1e-9)
	}

	written, err := FillGaps(from, to)
	require.NoError(t, err)
	assert.Zero(t, written, "a second run changes nothing")
}

// TestGapFillEegAfterParent: a gap filled before without the EEG counters is made up
func TestGapFillEegAfterParent(t *testing.T) {
	exp, _ := eegGap(t)
	from, to := gapTime(10, 0, 0), gapTime(11, 0, 0)

	plan, err := planGapFill(from, to)
	require.NoError(t, err)
	require.Len(t, plan.eeg, 2)
	plan.eeg = nil
	_, err = plan.apply()
	require.NoError(t, err)

	written, err := FillGaps(from, to)
	require.NoError(t, err)
	assert.EqualValues(t, 16, written, "8 slots of each EEG counter")
	assert.InDelta(t, 2, gapSlotsOf(t, exp, from, to)[gapTime(10, 9, 30).Unix()].Energy, 1e-9)
}

// TestGapFillEegWithoutParent: without the parent's value in every slot the energy
// stays in the catch-up slot
func TestGapFillEegWithoutParent(t *testing.T) {
	gapDB(t)
	e, err := createEntity(Meter, FeedInEeg, FeedInEeg)
	require.NoError(t, err)
	require.NoError(t, persist(e, gapTime(10, 7, 45), 1, 0, nil, false))
	require.NoError(t, persist(e, gapTime(10, 10, 0), 4, 0, nil, true))

	written, err := FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)
	assert.Zero(t, written)
}

// TestGapFillEegKeepsPrice: a price stored for a slot of the gap stays
func TestGapFillEegKeepsPrice(t *testing.T) {
	eegGap(t)
	ts := gapTime(10, 9, 30)
	require.NoError(t, PersistEegPrices(ts, eegPriceOf(0.5), nil))

	_, err := FillGaps(gapTime(10, 0, 0), gapTime(11, 0, 0))
	require.NoError(t, err)

	var row eegPrice
	require.NoError(t, db.Instance.Where("ts = ?", ts.Unix()).First(&row).Error)
	assert.InDelta(t, 0.5, *row.Price, 1e-9)
	require.NotNil(t, row.Import, "the missing one is added")
	assert.InDelta(t, 0.2, *row.Import, 1e-9)
	assert.Nil(t, row.Battery)
}

// TestGapFillEegPreview: a gap of the EEG counters alone is in the preview, the page
// offers to fill only what it shows
func TestGapFillEegPreview(t *testing.T) {
	eegGap(t)
	from, to := gapTime(10, 0, 0), gapTime(11, 0, 0)

	plan, err := planGapFill(from, to)
	require.NoError(t, err)
	plan.eeg = nil
	_, err = plan.apply()
	require.NoError(t, err)

	gaps, err := GapFillSummary(from, to)
	require.NoError(t, err)
	require.Len(t, gaps, 1)
	assert.Equal(t, 8, gaps[0].Slots)
	require.Len(t, gaps[0].Groups, 1)
	g := gaps[0].Groups[0]
	assert.Equal(t, gapGroupEeg, g.Group)
	assert.InDelta(t, 3, g.Energy, 1e-9)
	assert.InDelta(t, 6, g.ReturnEnergy, 1e-9)
}

// TestGapFillEegWaitsForAllPV: the import waits for every pv counter that had values
// before the gap, half the pv would give it a wrong shape for good
func TestGapFillEegWaitsForAllPV(t *testing.T) {
	exp, imp := eegGap(t)
	second, err := createEntity(PV, "garage", "garage")
	require.NoError(t, err)
	require.NoError(t, persist(second, gapTime(10, 7, 45), 0, 0, nil, false))
	from, to := gapTime(10, 0, 0), gapTime(11, 0, 0)

	_, err = FillGaps(from, to)
	require.NoError(t, err)
	assert.Len(t, gapSlotsOf(t, exp, gapTime(10, 8, 0), to), 9, "the export needs the grid only")
	assert.Len(t, gapSlotsOf(t, imp, gapTime(10, 8, 0), to), 1)
}
