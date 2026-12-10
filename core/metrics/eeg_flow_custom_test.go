package metrics

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/require"
)

// flowCost returns the cost of the flows of an entity from a source, 0 without one
func flowCost(res FlowResult, group, title, from string) float64 {
	for _, e := range res.Entities {
		if e.Group != group || e.Title != title {
			continue
		}
		for _, f := range e.Flows {
			if f.From == from {
				return f.Cost
			}
		}
	}
	return 0
}

func siteFlowCost(res FlowResult, from, to string) float64 {
	for _, f := range res.Flows {
		if f.From == from && f.To == to {
			return f.Cost
		}
	}
	return 0
}

// pv 200: home 100 (consumer a 60, the rest 40), loadpoint 60, export 40, the
// community counter says 130 (home first: 100, then 30 for the loadpoint).
// grid 30 ct, feed-in 8 ct, EEG import 14 ct.
func eegFlowFixture(t *testing.T) *eegFixture {
	f := newEegFixture(t)

	a, err := createEntity(Consumer, "a", "a")
	require.NoError(t, err)

	f.put(0, eegSlotData{
		pv: 200, gridOut: 40, home: 100, lp: 60,
		importEeg: val(130),
		grid:      val(0.30), feedIn: val(0.08), importPrice: val(0.14),
	})
	require.NoError(t, persist(a, eegSlotTime(0), 60, 0, nil, false))

	return f
}

// The corrections of the consumers and loadpoints add up to the costDelta of the
// summary, each gets its share of the pv of its sink; the flows of the site are evcc's.
func TestEegFlowPriceSumsToCostDelta(t *testing.T) {
	eegFlowFixture(t)

	sum, err := QueryEegSummary(time.Time{}, time.Time{})
	require.NoError(t, err)
	require.InDelta(t, 130*0.06, sum.CostDelta, 1e-9)

	res, err := QueryFlow(time.Time{}, time.Time{})
	require.NoError(t, err)

	// evcc: pv at the feed-in price
	a, others, lp := flowCost(res, Consumer, "a", PV), flowCost(res, Consumer, "", PV), flowCost(res, Loadpoint, "lp", PV)
	require.InDelta(t, 60*0.14, a, 1e-9, "all of the home's pv is EEG")
	require.InDelta(t, 40*0.14, others, 1e-9)
	require.InDelta(t, 30*0.14+30*0.08, lp, 1e-9, "30 of 60 kWh are EEG")

	baseline := 60*0.08 + 40*0.08 + 60*0.08
	require.InDelta(t, sum.CostDelta, a+others+lp-baseline, 1e-9)

	// the site's flows are evcc's, the summary corrects them with costDelta
	require.InDelta(t, 100*0.08, siteFlowCost(res, PV, Home), 1e-9)
	require.InDelta(t, 60*0.08, siteFlowCost(res, PV, Loadpoint), 1e-9)
}

// Energy from the battery to home and loadpoints counts at the battery price of
// the slot, in the flows of the consumers and of the site; a slot without a
// battery price stays as evcc counts it.
func TestEegFlowPriceBattery(t *testing.T) {
	f := newEegFixture(t)

	for n := range 2 {
		f.put(n, eegSlotData{batOut: 50, home: 30, lp: 20, grid: val(0.30), feedIn: val(0.08)})
	}
	require.NoError(t, PersistBatteryPrice(eegSlotTime(0), 0.048))

	res, err := QueryFlow(time.Time{}, time.Time{})
	require.NoError(t, err)

	// slot 0 at the battery price, slot 1 at the feed-in tariff
	require.InDelta(t, 30*0.048+30*0.08, siteFlowCost(res, Battery, Home), 1e-9)
	require.InDelta(t, 20*0.048+20*0.08, siteFlowCost(res, Battery, Loadpoint), 1e-9)
	require.InDelta(t, 30*0.048+30*0.08, flowCost(res, Consumer, "", Battery), 1e-9)
	require.InDelta(t, 20*0.048+20*0.08, flowCost(res, Loadpoint, "lp", Battery), 1e-9)

	// the entities add up to the site
	require.InDelta(t, siteFlowCost(res, Battery, Home)+siteFlowCost(res, Battery, Loadpoint),
		flowCost(res, Consumer, "", Battery)+flowCost(res, Loadpoint, "lp", Battery), 1e-9)
}

// No grid price, no price: nothing changes, as evcc values nothing then. A slot
// without a feed-in price values own energy at 0, the price replaces that.
func TestEegFlowPriceNeedsGridPrice(t *testing.T) {
	f := newEegFixture(t)

	f.put(0, eegSlotData{batOut: 10, home: 10, importEeg: val(0)})
	require.NoError(t, PersistBatteryPrice(eegSlotTime(0), 0.05))
	f.put(1, eegSlotData{batOut: 10, home: 10, grid: val(0.30)})
	require.NoError(t, PersistBatteryPrice(eegSlotTime(1), 0.05))

	res, err := QueryFlow(time.Time{}, time.Time{})
	require.NoError(t, err)
	require.InDelta(t, 10*0.05, siteFlowCost(res, Battery, Home), 1e-9, "only slot 1 is priced, without a feed-in price evcc's 0 is replaced")
}

// The EEG import that charges the battery costs the EEG import price, the rest of the
// pv the feed-in price, and the energy keeps that price until it is discharged.
func TestEegStockPrice(t *testing.T) {
	f := newEegFixture(t)

	// pv 100: home 20, battery 50, loadpoint 30. The community's 75 cover the home,
	// then the loadpoint, 25 are left for the battery.
	f.put(0, eegSlotData{
		pv: 100, batIn: 50, home: 20, lp: 30, importEeg: val(75),
		grid: val(0.30), feedIn: val(0.08), importPrice: val(0.14),
	})
	// the stock holds 45 kWh that cost 25 x 0.14 + 25 x 0.08
	f.put(1, eegSlotData{batOut: 45, home: 45, grid: val(0.30), feedIn: val(0.08)})

	res, err := QueryFlow(time.Time{}, time.Time{})
	require.NoError(t, err)
	require.InDelta(t, 25*0.14+25*0.08, siteFlowCost(res, Battery, Home), 1e-9)
	require.InDelta(t, siteFlowCost(res, Battery, Home), flowCost(res, Consumer, "", Battery), 1e-9)

	// a stored price of the battery price entity comes first, the stock goes on
	require.NoError(t, PersistBatteryPrice(eegSlotTime(1), 0.05))
	res, err = QueryFlow(time.Time{}, time.Time{})
	require.NoError(t, err)
	require.InDelta(t, 45*0.05, siteFlowCost(res, Battery, Home), 1e-9)

	// the published price, from the stock alone
	stock, err := stockAt(eegSlotTime(1))
	require.NoError(t, err)
	require.InDelta(t, 45, stock.Energy, 1e-9)
	require.InDelta(t, 25*0.14+25*0.08, stock.Cost, 1e-9)
}

// The stock keeps the EEG price over the end of a rolled up day.
func TestEegStockPriceInRollup(t *testing.T) {
	f := newEegFixture(t)
	require.NoError(t, SetupSchema())

	f.put(0, eegSlotData{pv: 50, batIn: 50, importEeg: val(50), grid: val(0.30), feedIn: val(0.08), importPrice: val(0.14)})
	f.put(96, eegSlotData{batOut: 45, home: 45, grid: val(0.30), feedIn: val(0.08)}) // the next day

	day2 := time.Date(2026, 10, 11, 0, 0, 0, 0, time.UTC)
	cost := func() float64 {
		res, err := QueryFlow(day2, day2.AddDate(0, 0, 1))
		require.NoError(t, err)
		return siteFlowCost(res, Battery, Home)
	}
	require.InDelta(t, 50*0.14, cost(), 1e-9)

	require.NoError(t, rollupDays(day2.Add(12*time.Hour)))
	var rolled int64
	require.NoError(t, db.Instance.Model(new(flowDay)).Count(&rolled).Error)
	require.EqualValues(t, 1, rolled, "the first day is rolled up")
	require.InDelta(t, 50*0.14, cost(), 1e-9)
}

// Without a price row, without a grid price or without EEG left for the battery the
// stock is evcc's.
func TestEegStockPriceLikeEvcc(t *testing.T) {
	for name, tc := range map[string]struct {
		slot eegSlotData
		want float64
	}{
		"no row":          {eegSlotData{pv: 50, batIn: 50, importEeg: val(50), grid: val(0.30), feedIn: val(0.08)}, 50 * 0.08},
		"no grid price":   {eegSlotData{pv: 50, batIn: 50, importEeg: val(50), feedIn: val(0.08), importPrice: val(0.14)}, 0},
		"home takes all":  {eegSlotData{pv: 100, batIn: 50, home: 50, importEeg: val(50), grid: val(0.30), feedIn: val(0.08), importPrice: val(0.14)}, 50 * 0.08},
		"no feed-in":      {eegSlotData{pv: 50, batIn: 50, importEeg: val(50), grid: val(0.30), importPrice: val(0.14)}, 50 * 0.14},
		"charged by grid": {eegSlotData{gridIn: 50, batIn: 50, importEeg: val(50), grid: val(0.30), feedIn: val(0.08), importPrice: val(0.14)}, 50 * 0.30},
	} {
		t.Run(name, func(t *testing.T) {
			newEegFixture(t).put(0, tc.slot)
			stock, err := stockAt(eegSlotTime(1))
			require.NoError(t, err)
			require.InDelta(t, tc.want, stock.Cost, 1e-9)
		})
	}
}

// A site without a row of prices is evcc's.
func TestEegFlowPriceWithoutRows(t *testing.T) {
	f := newEegFixture(t)

	f.put(0, eegSlotData{pv: 20, batOut: 10, home: 30, grid: val(0.30), feedIn: val(0.08)})

	res, err := QueryFlow(time.Time{}, time.Time{})
	require.NoError(t, err)
	require.InDelta(t, 20*0.08, siteFlowCost(res, PV, Home), 1e-9)
	require.InDelta(t, 10*0.08, siteFlowCost(res, Battery, Home), 1e-9)
	require.InDelta(t, 30*0.08, flowCost(res, Consumer, "", PV)+flowCost(res, Consumer, "", Battery), 1e-9)
}

// The prices are part of a rolled up day: the rollup reads the same as the slots.
func TestEegFlowPriceInRollup(t *testing.T) {
	f := newEegFixture(t)
	require.NoError(t, SetupSchema())

	a, err := createEntity(Consumer, "a", "a")
	require.NoError(t, err)

	for n := range 3 {
		f.put(n, eegSlotData{
			pv: 100, batOut: 20, home: 80, lp: 40, gridOut: 0, importEeg: val(50),
			grid: val(0.30), feedIn: val(0.08), importPrice: val(0.14),
		})
		require.NoError(t, PersistBatteryPrice(eegSlotTime(n), 0.05))
		require.NoError(t, persist(a, eegSlotTime(n), 30, 0, nil, false))
	}

	from, to := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC), time.Date(2026, 10, 11, 0, 0, 0, 0, time.UTC)

	slots, err := QueryFlow(from, to)
	require.NoError(t, err)

	require.NoError(t, rollupDays(time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC)))
	var rolled int64
	require.NoError(t, db.Instance.Model(new(flowDay)).Where("day = ?", from.Unix()).Count(&rolled).Error)
	require.EqualValues(t, 1, rolled, "the day is rolled up")

	day, err := QueryFlow(from, to)
	require.NoError(t, err)

	for _, from := range []string{PV, Battery} {
		require.InDelta(t, flowCost(slots, Consumer, "a", from), flowCost(day, Consumer, "a", from), 1e-9)
		require.InDelta(t, flowCost(slots, Loadpoint, "lp", from), flowCost(day, Loadpoint, "lp", from), 1e-9)
	}
	require.NotZero(t, flowCost(day, Consumer, "a", PV))
}

// A change to the stored prices of completed days drops their rolled up rows and
// the later ones, which carry on with the battery stock.
func TestEegPricesDropRollup(t *testing.T) {
	for name, change := range map[string]func(from, to time.Time) error{
		"set": func(from, to time.Time) error {
			_, err := SetEegPrices(from, to, 0.1, "import")
			return err
		},
		"delete": func(from, to time.Time) error {
			_, err := DeleteEegPrices(from, to, "import")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newEegFixture(t)
			for n := range 2 {
				f.put(n, eegSlotData{pv: 10, home: 10, grid: val(0.30), feedIn: val(0.08), importPrice: val(0.14)})
			}

			day := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
			require.NoError(t, db.Instance.Create(&flowDay{Day: day.Unix(), Data: "{}"}).Error)
			require.NoError(t, db.Instance.Create(&flowDay{Day: day.AddDate(0, 0, -5).Unix(), Data: "{}"}).Error)

			require.NoError(t, change(day, day.AddDate(0, 0, 1)))

			var flows []flowDay
			require.NoError(t, db.Instance.Find(&flows).Error)
			require.Len(t, flows, 1, "only the days before the change stay rolled up")
			require.Equal(t, day.AddDate(0, 0, -5).Unix(), flows[0].Day)
		})
	}
}
