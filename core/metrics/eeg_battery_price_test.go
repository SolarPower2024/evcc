package metrics

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/require"
)

// The battery price joins the row of the slot beside the EEG prices, in either
// order, and a price stored before stays.
func TestPersistBatteryPrice(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, db.Instance.AutoMigrate(new(eegPrice)))

	ts := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	require.NoError(t, PersistBatteryPrice(ts, 0.048))
	require.NoError(t, PersistEegPrices(ts, eegPriceOf(0.12), eegPriceOf(0.14)))
	require.NoError(t, PersistBatteryPrice(ts, 0.09))

	next := ts.Add(15 * time.Minute)
	require.NoError(t, PersistEegPrices(next, nil, eegPriceOf(0.14)))
	require.NoError(t, PersistBatteryPrice(next, 0.05))

	var res []eegPrice
	require.NoError(t, db.Instance.Order("ts").Find(&res).Error)
	require.Len(t, res, 2)
	require.InDelta(t, 0.12, *res[0].Price, 1e-9)
	require.InDelta(t, 0.14, *res[0].Import, 1e-9)
	require.InDelta(t, 0.048, *res[0].Battery, 1e-9, "the price stored first stays")
	require.Nil(t, res[1].Price)
	require.InDelta(t, 0.05, *res[1].Battery, 1e-9)
}

// The battery price is fixed and deleted like the others, a row stays while it
// has a price of any kind.
func TestEegPricesKindBattery(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, db.Instance.AutoMigrate(new(eegPrice)))

	base := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	require.NoError(t, PersistBatteryPrice(base, 0.05))
	require.NoError(t, PersistBatteryPrice(base.Add(15*time.Minute), 0.05))
	require.NoError(t, PersistEegPrices(base.Add(15*time.Minute), eegPriceOf(0.08), nil))
	to := base.Add(time.Hour)

	n, err := SetEegPrices(base, to, 0.07, "battery")
	require.NoError(t, err)
	require.EqualValues(t, 2, n)

	n, err = DeleteEegPrices(base, to, "battery")
	require.NoError(t, err)
	require.EqualValues(t, 2, n)

	var res []eegPrice
	require.NoError(t, db.Instance.Find(&res).Error)
	require.Len(t, res, 1, "the row with a price of its own stays, the other goes")
	require.InDelta(t, 0.08, *res[0].Price, 1e-9)
	require.Nil(t, res[0].Battery)
}

// The export of slots without a row of the EEG counter is not counted for an EEG share.
func TestQueryFeedInSplitExportCounted(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, SetupSchema())
	require.NoError(t, db.Instance.AutoMigrate(new(tariffValue), new(eegPrice)))

	grid, err := createEntity(Grid, Grid, Grid)
	require.NoError(t, err)
	eeg, err := createEntity(Meter, FeedInEeg, "EEG")
	require.NoError(t, err)

	local := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = local })

	ts := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	require.NoError(t, persist(grid, ts, 0, 2, nil, false)) // before the counter
	require.NoError(t, persist(grid, ts.Add(15*time.Minute), 0, 3, nil, false))
	require.NoError(t, persist(eeg, ts.Add(15*time.Minute), 1, 0, nil, false))

	res, err := QueryFeedInSplit(ts, ts.Add(time.Hour), "hour")
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.InDelta(t, 5, res[0].Export, 1e-9)
	require.InDelta(t, 3, res[0].ExportCounted, 1e-9)
	require.InDelta(t, 1, res[0].Eeg, 1e-9)
}
