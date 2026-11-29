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
	local := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = local })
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

func TestEegPricesCorrect(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, SetupSchema())
	require.NoError(t, db.Instance.AutoMigrate(new(tariffValue), new(eegPrice)))

	grid, err := createEntity(Grid, Grid, Grid)
	require.NoError(t, err)
	eeg, err := createEntity(Meter, FeedInEeg, "EEG")
	require.NoError(t, err)

	loc := time.UTC
	local := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = local })

	base := time.Date(2026, 9, 10, 12, 0, 0, 0, loc)
	for n := range 4 {
		ts := base.Add(time.Duration(n) * 15 * time.Minute)
		require.NoError(t, persist(grid, ts, 0, 2, nil, false))
		require.NoError(t, persist(eeg, ts, 1, 0, nil, false))
		require.NoError(t, PersistEegPrices(ts, eegPriceOf(0), nil))
	}

	revenue := func() (float64, float64) {
		res, err := QueryFeedInSplit(base, base.Add(time.Hour), "day")
		require.NoError(t, err)
		require.Len(t, res, 1)
		return res[0].EegRevenue, res[0].EegPriced
	}
	at := func(n int) time.Time { return base.Add(time.Duration(n) * 15 * time.Minute) }

	rev, priced := revenue()
	assert.Zero(t, rev)
	assert.Equal(t, 4.0, priced)

	n, err := SetEegPrices(at(0), at(2), 0.082, "")
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	rev, _ = revenue()
	assert.InDelta(t, 2*0.082, rev, 1e-9)

	n, err = DeleteEegPrices(at(0), at(2), "export")
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	rev, priced = revenue()
	assert.Zero(t, rev)
	assert.Equal(t, 2.0, priced, "slots without a price are no revenue")

	_, err = SetEegPrices(at(0), at(2), -1, "export")
	assert.ErrorIs(t, err, ErrInvalidPrice)
	_, err = SetEegPrices(time.Time{}, at(2), 1, "export")
	assert.Error(t, err)
	_, err = DeleteEegPrices(at(0), time.Time{}, "export")
	assert.Error(t, err)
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

// The import price is set and deleted on its own: deleting one price leaves the
// other, a row without any price goes.
func TestEegPricesKinds(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, db.Instance.AutoMigrate(new(eegPrice)))

	base := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	for n := range 3 {
		require.NoError(t, PersistEegPrices(base.Add(time.Duration(n)*15*time.Minute), eegPriceOf(0.08), eegPriceOf(0.14)))
	}
	to := base.Add(time.Hour)

	n, err := SetEegPrices(base, to, 0.2, "import")
	require.NoError(t, err)
	assert.EqualValues(t, 3, n)
	var rows []eegPrice
	require.NoError(t, db.Instance.Order("ts").Find(&rows).Error)
	assert.InDelta(t, 0.08, *rows[0].Price, 1e-9)
	assert.InDelta(t, 0.2, *rows[0].Import, 1e-9)

	// the import prices go, the export prices stay
	n, err = DeleteEegPrices(base, to, "import")
	require.NoError(t, err)
	assert.EqualValues(t, 3, n)
	require.NoError(t, db.Instance.Find(&rows).Error)
	require.Len(t, rows, 3)
	assert.Nil(t, rows[0].Import)
	assert.NotNil(t, rows[0].Price)

	// then the export prices: the rows are empty and go
	_, err = DeleteEegPrices(base, to, "")
	require.NoError(t, err)
	require.NoError(t, db.Instance.Find(&rows).Error)
	assert.Empty(t, rows)

	_, err = DeleteEegPrices(base, to, "x")
	assert.ErrorIs(t, err, ErrInvalidKind)
	_, err = SetEegPrices(base, to, 1, "x")
	assert.ErrorIs(t, err, ErrInvalidKind)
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
