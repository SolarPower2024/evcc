package metrics

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQueryFeedInSplit(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, SetupSchema())
	require.NoError(t, db.Instance.AutoMigrate(new(tariffValue), new(eegPrice)))

	grid, err := createEntity(Grid, Grid, Grid)
	require.NoError(t, err)
	eeg, err := createEntity(Meter, FeedInEeg, "EEG")
	require.NoError(t, err)

	loc := time.UTC
	setLocal(t, loc)
	slot := func(month time.Month, n int) time.Time {
		return time.Date(2026, month, 10, 12, 0, 0, 0, loc).Add(time.Duration(n) * 15 * time.Minute)
	}
	feedin := func(v float64) *float64 { return &v }

	// August: counter not configured yet, all export is standard
	require.NoError(t, persist(grid, slot(8, 0), 0, 2, nil, false))
	require.NoError(t, PersistTariffs(slot(8, 0), nil, feedin(0.08), nil, nil))

	// September
	for _, s := range []struct {
		n              int
		export, eegKWh float64
		price          *float64 // eeg
		feedin         *float64
	}{
		{0, 3, 1, feedin(0.12), feedin(0.08)},   // 1 eeg, 2 standard
		{1, 1, 1.5, feedin(0.12), feedin(0.08)}, // counter above export: EEG capped at the export
		{2, 2, 0.5, nil, nil},                   // no prices: energy only
		{3, 0, 0.2, feedin(0.12), feedin(0.08)}, // export 0 (coarse grid counter)
	} {
		ts := slot(9, s.n)
		require.NoError(t, persist(grid, ts, 0, s.export, nil, false))
		require.NoError(t, persist(eeg, ts, s.eegKWh, 0, nil, false))
		if s.price != nil {
			require.NoError(t, PersistEegPrices(ts, s.price, nil))
		}
		if s.feedin != nil {
			require.NoError(t, PersistTariffs(ts, nil, s.feedin, nil, nil))
		}
	}

	res, err := QueryFeedInSplit(time.Date(2026, 1, 1, 0, 0, 0, 0, loc), time.Date(2027, 1, 1, 0, 0, 0, 0, loc), "month")
	require.NoError(t, err)
	require.Len(t, res, 2)

	aug := res[0]
	require.Equal(t, time.Date(2026, 8, 1, 0, 0, 0, 0, loc), aug.Start)
	require.Equal(t, time.Date(2026, 9, 1, 0, 0, 0, 0, loc), aug.End)
	require.InDelta(t, 2, aug.Export, 1e-9)
	require.InDelta(t, 0, aug.Eeg, 1e-9)
	require.InDelta(t, 2, aug.Standard, 1e-9)
	require.InDelta(t, 0.16, aug.StandardRevenue, 1e-9)

	sep := res[1]
	require.Equal(t, time.Date(2026, 9, 1, 0, 0, 0, 0, loc), sep.Start)
	require.InDelta(t, 6, sep.Export, 1e-9)
	require.InDelta(t, 1+1+0.5+0, sep.Eeg, 1e-9)
	require.InDelta(t, 2+0+1.5+0, sep.Standard, 1e-9)
	require.InDelta(t, (1+1)*0.12, sep.EegRevenue, 1e-9)
	require.InDelta(t, 1+1, sep.EegPriced, 1e-9)
	require.InDelta(t, 2*0.08, sep.StandardRevenue, 1e-9)
	require.InDelta(t, 2, sep.StandardPriced, 1e-9)

	// per day
	res, err = QueryFeedInSplit(time.Date(2026, 9, 1, 0, 0, 0, 0, loc), time.Date(2026, 10, 1, 0, 0, 0, 0, loc), "day")
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.Equal(t, time.Date(2026, 9, 10, 0, 0, 0, 0, loc), res[0].Start)

	// per slot, the slot without export is left out: the EEG part never exceeds the export
	res, err = QueryFeedInSplit(slot(9, 0), slot(9, 4), "15m")
	require.NoError(t, err)
	require.Len(t, res, 3)
	require.InDelta(t, 1, res[1].Eeg, 1e-9)

	// a price of 0 is a price: the energy counts as priced, without revenue
	require.NoError(t, persist(grid, slot(10, 0), 0, 2, nil, false))
	require.NoError(t, persist(eeg, slot(10, 0), 1, 0, nil, false))
	require.NoError(t, PersistEegPrices(slot(10, 0), feedin(0), nil))
	res, err = QueryFeedInSplit(slot(10, 0), slot(10, 1), "day")
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.Zero(t, res[0].EegRevenue)
	require.InDelta(t, 1, res[0].EegPriced, 1e-9)

	_, err = QueryFeedInSplit(slot(9, 0), slot(9, 4), "week")
	require.Error(t, err)
}

func TestPersistFeedInEegPrice(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, db.Instance.AutoMigrate(new(eegPrice)))

	ts := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	require.NoError(t, PersistEegPrices(ts, eegPriceOf(0), nil))
	require.NoError(t, PersistEegPrices(ts, eegPriceOf(0.12), nil))

	var res []eegPrice
	require.NoError(t, db.Instance.Find(&res).Error)
	require.Len(t, res, 1)
	require.NotNil(t, res[0].Price)
	require.Zero(t, *res[0].Price, "0 is a valid price and kept")
	require.Nil(t, res[0].Import)
}

func eegPriceOf(v float64) *float64 { return &v }

// The import price joins the row of the slot later, a price stored before stays.
func TestPersistEegImportPrice(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, db.Instance.AutoMigrate(new(eegPrice)))

	ts := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	require.NoError(t, PersistEegPrices(ts, eegPriceOf(0.12), nil))
	require.NoError(t, PersistEegPrices(ts, eegPriceOf(0.2), eegPriceOf(0.14)))
	require.NoError(t, PersistEegPrices(ts, nil, eegPriceOf(0.3)))

	var res []eegPrice
	require.NoError(t, db.Instance.Find(&res).Error)
	require.Len(t, res, 1)
	require.InDelta(t, 0.12, *res[0].Price, 1e-9)
	require.InDelta(t, 0.14, *res[0].Import, 1e-9)
}

// The EEG part never exceeds the export of the slot.
func TestSplitSlotCapsEeg(t *testing.T) {
	eeg, standard := splitSlot(1, eegPriceOf(1.5))
	assert.Equal(t, 1.0, eeg)
	assert.Zero(t, standard)

	eeg, standard = splitSlot(3, eegPriceOf(1))
	assert.Equal(t, 1.0, eeg)
	assert.Equal(t, 2.0, standard)

	eeg, standard = splitSlot(3, nil)
	assert.Zero(t, eeg)
	assert.Equal(t, 3.0, standard)
}
