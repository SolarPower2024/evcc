package metrics

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/require"
)

func TestQueryFeedInSplit(t *testing.T) {
	f := newEegFixture(t)
	grid, eeg := f.grid, f.exportEeg

	loc := time.UTC
	slot := func(month time.Month, n int) time.Time {
		return time.Date(2026, month, 10, 12, 0, 0, 0, loc).Add(time.Duration(n) * 15 * time.Minute)
	}

	// August: counter not configured yet, all export is standard
	require.NoError(t, persist(grid, slot(8, 0), 0, 2, nil, false))
	require.NoError(t, PersistTariffs(slot(8, 0), nil, val(0.08), nil, nil))

	// September
	for _, s := range []struct {
		n              int
		export, eegKWh float64
		price          *float64 // eeg
		feedin         *float64
	}{
		{0, 3, 1, val(0.12), val(0.08)},   // 1 eeg, 2 standard
		{1, 1, 1.5, val(0.12), val(0.08)}, // counter above export: EEG capped at the export
		{2, 2, 0.5, nil, nil},             // no prices: energy only
		{3, 0, 0.2, val(0.12), val(0.08)}, // export 0 (coarse grid counter)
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
	require.NoError(t, PersistEegPrices(slot(10, 0), val(0), nil))
	res, err = QueryFeedInSplit(slot(10, 0), slot(10, 1), "day")
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.Zero(t, res[0].EegRevenue)
	require.InDelta(t, 1, res[0].EegPriced, 1e-9)

	_, err = QueryFeedInSplit(slot(9, 0), slot(9, 4), "week")
	require.Error(t, err)
}

// The prices of a slot share one row, in either order: the first one of each kind
// stays, 0 as well, a missing one joins later.
func TestPersistEegPrices(t *testing.T) {
	newEegFixture(t)

	var want []eegPrice
	for n, tc := range []struct {
		steps []eegPrice // stored one after the other, the battery's on its own
		want  eegPrice
	}{
		{[]eegPrice{{Price: val(0)}, {Price: val(0.12)}}, eegPrice{Price: val(0)}},
		{[]eegPrice{{Price: val(0.12)}, {Price: val(0.2), Import: val(0.14)}, {Import: val(0.3)}}, eegPrice{Price: val(0.12), Import: val(0.14)}},
		{[]eegPrice{{Battery: val(0.048)}, {Price: val(0.12), Import: val(0.14)}, {Battery: val(0.09)}}, eegPrice{Price: val(0.12), Import: val(0.14), Battery: val(0.048)}},
		{[]eegPrice{{Import: val(0.14)}, {Battery: val(0.05)}}, eegPrice{Import: val(0.14), Battery: val(0.05)}},
	} {
		ts := eegSlotTime(n)
		for _, p := range tc.steps {
			if p.Battery != nil {
				require.NoError(t, PersistBatteryPrice(ts, *p.Battery))
			} else {
				require.NoError(t, PersistEegPrices(ts, p.Price, p.Import))
			}
		}
		tc.want.Timestamp = ts.Unix()
		want = append(want, tc.want)
	}

	var res []eegPrice
	require.NoError(t, db.Instance.Order("ts").Find(&res).Error)
	require.Equal(t, want, res)
}

// The import from the energy community comes with the split, per bucket, and
// changes nothing else; without a counter the field is 0.
func TestQueryFeedInSplitImportEeg(t *testing.T) {
	f := newEegFixture(t)
	require.NoError(t, db.Instance.Delete(&f.importEeg).Error)

	slot := eegSlotTime
	from, to := slot(0), slot(8)
	require.NoError(t, persist(f.grid, slot(0), 3, 0, nil, false))
	require.NoError(t, persist(f.grid, slot(1), 1, 2, nil, false))

	// no counter: nothing to show
	res, err := QueryFeedInSplit(from, to, "15m")
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.Zero(t, res[0].ImportEeg)

	imp, err := createEntity(Meter, ImportEeg, ImportEeg)
	require.NoError(t, err)
	require.NoError(t, persist(imp, slot(0), 0.4, 0, nil, false))
	require.NoError(t, persist(imp, slot(1), 0.6, 0, nil, false))
	// a slot the grid has no row for is not part of the chart
	require.NoError(t, persist(imp, slot(5), 9, 0, nil, false))

	res, err = QueryFeedInSplit(from, to, "15m")
	require.NoError(t, err)
	require.Len(t, res, 2)
	require.InDelta(t, 0.4, res[0].ImportEeg, 1e-9)
	require.InDelta(t, 0.6, res[1].ImportEeg, 1e-9)
	require.InDelta(t, 2, res[1].Export, 1e-9, "export as before")
	require.Zero(t, res[1].Eeg)

	// the route sends it as importEeg
	b, err := json.Marshal(res[1])
	require.NoError(t, err)
	require.Contains(t, string(b), `"importEeg":0.6`)

	res, err = QueryFeedInSplit(from, to, "day")
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.InDelta(t, 1.0, res[0].ImportEeg, 1e-9)

	// the counter is a monitoring meter: it is in no flow
	before, err := QueryFlow(time.Time{}, time.Time{})
	require.NoError(t, err)
	require.NoError(t, db.Instance.Where("meter = ?", imp.Id).Delete(new(meter)).Error)
	after, err := QueryFlow(time.Time{}, time.Time{})
	require.NoError(t, err)
	require.Equal(t, before, after)
}

// The export of slots without a row of the EEG counter is not counted for an EEG share.
func TestQueryFeedInSplitExportCounted(t *testing.T) {
	f := newEegFixture(t)
	require.NoError(t, persist(f.grid, eegSlotTime(0), 0, 2, nil, false)) // before the counter
	require.NoError(t, persist(f.grid, eegSlotTime(1), 0, 3, nil, false))
	require.NoError(t, persist(f.exportEeg, eegSlotTime(1), 1, 0, nil, false))

	res, err := QueryFeedInSplit(eegSlotTime(0), eegSlotTime(4), "hour")
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.InDelta(t, 5, res[0].Export, 1e-9)
	require.InDelta(t, 3, res[0].ExportCounted, 1e-9)
	require.InDelta(t, 1, res[0].Eeg, 1e-9)
}
