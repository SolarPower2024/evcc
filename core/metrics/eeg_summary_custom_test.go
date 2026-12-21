package metrics

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/require"
)

// eegFixture is a database with a plant of one slot per call of slot()
type eegFixture struct {
	t                                             *testing.T
	pv, grid, bat, home, lp, importEeg, exportEeg entity
}

func newEegFixture(t *testing.T) *eegFixture {
	t.Helper()

	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, SetupSchema())
	require.NoError(t, db.Instance.AutoMigrate(new(tariffValue), new(eegPrice)))
	t.Cleanup(func() { db.Instance = nil })

	loc := time.UTC
	setLocal(t, loc)

	f := &eegFixture{t: t}
	for _, e := range []struct {
		dst         *entity
		group, name string
	}{
		{&f.pv, PV, "pv"}, {&f.grid, Grid, Grid}, {&f.bat, Battery, "battery"}, {&f.home, Home, Home},
		{&f.lp, Loadpoint, "lp"}, {&f.importEeg, Meter, ImportEeg}, {&f.exportEeg, Meter, FeedInEeg},
	} {
		var err error
		*e.dst, err = createEntity(e.group, e.name, e.name)
		require.NoError(t, err)
	}

	return f
}

func eegSlotTime(n int) time.Time {
	return time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC).Add(time.Duration(n) * 15 * time.Minute)
}

type eegSlotData struct {
	pv, gridIn, gridOut, batIn, batOut, home, lp float64
	importEeg, exportEeg                         *float64 // counters
	grid, feedIn, importPrice, exportPrice       *float64
}

func (f *eegFixture) put(n int, d eegSlotData) {
	ts := eegSlotTime(n)
	for _, p := range []struct {
		e    entity
		a, b float64
	}{
		{f.pv, d.pv, 0}, {f.grid, d.gridIn, d.gridOut}, {f.bat, d.batIn, d.batOut}, {f.home, d.home, 0}, {f.lp, d.lp, 0},
	} {
		require.NoError(f.t, persist(p.e, ts, p.a, p.b, nil, false))
	}
	if d.importEeg != nil {
		require.NoError(f.t, persist(f.importEeg, ts, *d.importEeg, 0, nil, false))
	}
	if d.exportEeg != nil {
		require.NoError(f.t, persist(f.exportEeg, ts, *d.exportEeg, 0, nil, false))
	}
	require.NoError(f.t, PersistTariffs(ts, d.grid, d.feedIn, nil, nil))
	if d.importPrice != nil || d.exportPrice != nil {
		require.NoError(f.t, PersistEegPrices(ts, d.exportPrice, d.importPrice))
	}
}

func val(v float64) *float64 { return &v }

// The example of the concept: pv 240 of which 60 from the energy community,
// export 50 of which 30 EEG, a battery giving 5, prices 30 / 11 / 14 ct: evcc's
// savings of 37.05 are 35.25 with the EEG import at its own price.
func TestQueryEegSummaryExample(t *testing.T) {
	f := newEegFixture(t)

	f.put(0, eegSlotData{
		pv: 240, gridOut: 50, batOut: 5, home: 195,
		importEeg: val(60), exportEeg: val(30),
		grid: val(0.30), feedIn: val(0.11), importPrice: val(0.14), exportPrice: val(0.08),
	})

	res, err := QueryEegSummary(time.Time{}, time.Time{})
	require.NoError(t, err)

	require.InDelta(t, 60, res.ImportHome, 1e-9)
	require.Zero(t, res.ImportLoadpoint)
	require.Zero(t, res.ImportBattery)
	require.InDelta(t, 60, res.DeltaEnergy, 1e-9)
	require.InDelta(t, 1.8, res.CostDelta, 1e-9)

	require.InDelta(t, 30, res.ExportEeg, 1e-9)
	require.InDelta(t, 30, res.ExportEegPv, 1e-9)
	require.InDelta(t, 20, res.ExportStandard, 1e-9)
	require.InDelta(t, 2.4, res.EegRevenue, 1e-9)
	require.InDelta(t, 2.2, res.StandardRevenue, 1e-9)

	// savings as the energy page counts them: average grid price times what was
	// consumed minus what it cost, then corrected by the delta
	flow, err := QueryFlow(time.Time{}, time.Time{})
	require.NoError(t, err)
	var cost, energy float64
	for _, fl := range flow.Flows {
		if fl.To == Home || fl.To == Loadpoint {
			cost += fl.Cost
			energy += fl.Energy
		}
	}
	savings := flow.Cost.AvgGrid*energy - cost
	require.InDelta(t, 37.05, savings, 1e-9, "evcc's own value")
	require.InDelta(t, 35.25, savings-res.CostDelta, 1e-9)
}

// The counter above what the pv can have delivered is capped, the EEG import
// goes to the home first, then to the loadpoints, the rest charges the battery.
func TestQueryEegSummaryCapAndOrder(t *testing.T) {
	f := newEegFixture(t)

	// pv 10 in total: home 2, loadpoint 3, battery 1, export 4. The counter says 20.
	f.put(0, eegSlotData{
		pv: 10, gridOut: 4, batIn: 1, home: 2, lp: 3,
		importEeg: val(20), grid: val(0.30), feedIn: val(0.10), importPrice: val(0.20),
	})
	// pv 10: home 1, loadpoint 5, battery 2, export 2; counter 4: home 1, loadpoint 3
	f.put(1, eegSlotData{
		pv: 10, gridOut: 2, batIn: 2, home: 1, lp: 5,
		importEeg: val(4), grid: val(0.30), feedIn: val(0.10), importPrice: val(0.20),
	})

	res, err := QueryEegSummary(time.Time{}, time.Time{})
	require.NoError(t, err)

	// slot 0: 6 (capped at what reached home, loadpoint and battery, the export cannot be EEG import)
	// slot 1: 4
	require.InDelta(t, 3, res.ImportHome, 1e-9)
	require.InDelta(t, 6, res.ImportLoadpoint, 1e-9)
	require.InDelta(t, 1, res.ImportBattery, 1e-9)
	require.InDelta(t, 9*0.10, res.CostDelta, 1e-9)
	require.InDelta(t, 9, res.DeltaEnergy, 1e-9)
}

// A slot without EEG import price or grid price stays as evcc counts it: no
// correction; without a feed-in price evcc values pv at 0. The import counter is
// split without a price as well (energy only), the export needs its price.
func TestQueryEegSummaryNoPrice(t *testing.T) {
	f := newEegFixture(t)

	// no EEG row at all: the import energy, nothing else
	f.put(0, eegSlotData{pv: 10, gridOut: 2, home: 8, importEeg: val(5), exportEeg: val(1), grid: val(0.3), feedIn: val(0.1)})
	res, err := QueryEegSummary(time.Time{}, time.Time{})
	require.NoError(t, err)
	require.Equal(t, EegSummary{ImportHome: 5}, res)

	// neither price row nor import counter: empty
	f.put(4, eegSlotData{pv: 10, gridOut: 2, home: 8, exportEeg: val(1), grid: val(0.3), feedIn: val(0.1)})
	res, err = QueryEegSummary(eegSlotTime(4), time.Time{})
	require.NoError(t, err)
	require.Equal(t, EegSummary{}, res)

	// export price only: import energy without delta; import price without grid price: energy counted, no delta
	f.put(1, eegSlotData{pv: 10, gridOut: 2, home: 8, importEeg: val(5), exportEeg: val(1), exportPrice: val(0.08), feedIn: val(0.1)})
	f.put(2, eegSlotData{pv: 10, gridOut: 2, home: 8, importEeg: val(5), importPrice: val(0.2), feedIn: val(0.1)})
	// no feed-in price: evcc values pv at 0, the delta is the whole import price
	f.put(3, eegSlotData{pv: 10, gridOut: 2, home: 8, importEeg: val(5), importPrice: val(0.2), grid: val(0.3)})

	res, err = QueryEegSummary(time.Time{}, time.Time{})
	require.NoError(t, err)
	require.InDelta(t, 20, res.ImportHome, 1e-9)
	require.InDelta(t, 5*0.2, res.CostDelta, 1e-9)
	require.InDelta(t, 5, res.DeltaEnergy, 1e-9)
	require.InDelta(t, 1, res.ExportEeg, 1e-9)
	require.InDelta(t, 1, res.ExportStandard, 1e-9)
	require.InDelta(t, 0.08, res.EegRevenue, 1e-9)
	require.InDelta(t, 0.1, res.StandardRevenue, 1e-9)

	// period filter
	res, err = QueryEegSummary(eegSlotTime(1), eegSlotTime(2))
	require.NoError(t, err)
	require.InDelta(t, 5, res.ImportHome, 1e-9)
	require.InDelta(t, 1, res.ExportEeg, 1e-9)
}

// TestFeedInSplitImportEeg: a bucket says how much of the EEG import was used directly
// and how much charged the battery, as each slot has it and as the summary counts it
func TestFeedInSplitImportEeg(t *testing.T) {
	f := newEegFixture(t)

	f.put(0, eegSlotData{pv: 5, home: 1, batIn: 4, importEeg: val(3)}) // 1 home, 2 battery
	f.put(1, eegSlotData{pv: 6, home: 6})                              // own pv only
	f.put(2, eegSlotData{pv: 4, home: 1, lp: 2, batIn: 1, importEeg: val(3.5)})
	f.put(3, eegSlotData{pv: 1, home: 1, importEeg: val(2)}) // counter above the pv

	from, to := eegSlotTime(0), eegSlotTime(4)
	split, err := QueryFeedInSplit(from, to, "day")
	require.NoError(t, err)
	require.Len(t, split, 1)
	require.InDelta(t, 8.5, split[0].ImportEeg, 1e-9)
	require.InDelta(t, 1+3+1, split[0].ImportEegDirect, 1e-9)
	require.InDelta(t, 2+0.5, split[0].ImportEegBattery, 1e-9)

	sum, err := eegSummarySlots(from, to)
	require.NoError(t, err)
	require.InDelta(t, sum.ImportHome+sum.ImportLoadpoint, split[0].ImportEegDirect, 1e-9)
	require.InDelta(t, sum.ImportBattery, split[0].ImportEegBattery, 1e-9)

	split, err = QueryFeedInSplit(from, to, "15m")
	require.NoError(t, err)
	require.InDelta(t, 2, split[0].ImportEegBattery, 1e-9)
}

// TestFeedInSplitImportEegBounds: a request without a start does not walk through all
// months since the year one
func TestFeedInSplitImportEegBounds(t *testing.T) {
	f := newEegFixture(t)
	f.put(0, eegSlotData{pv: 5, home: 1, batIn: 4, importEeg: val(3)})

	for _, aggregate := range []string{"15m", "hour", "day", "month"} {
		start := time.Now()
		split, err := QueryFeedInSplit(time.Time{}, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), aggregate)
		require.NoError(t, err)
		require.Len(t, split, 1)
		require.InDelta(t, 1, split[0].ImportEegDirect, 1e-9, aggregate)
		require.InDelta(t, 2, split[0].ImportEegBattery, 1e-9, aggregate)
		require.Less(t, time.Since(start), 5*time.Second, aggregate)
	}
}
