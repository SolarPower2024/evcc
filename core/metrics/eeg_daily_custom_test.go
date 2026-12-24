package metrics

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/require"
)

// The summary is a part of evcc's rolled up days: the same result as from the slots,
// and every change that makes a day count anew drops it from there on.
func TestEegSummaryDaily(t *testing.T) {
	from := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	second, to := from.AddDate(0, 0, 1), from.AddDate(0, 0, 3)

	for name, tc := range map[string]struct {
		change func(t *testing.T) error
		days   []int64 // still rolled up
	}{
		"price": {func(*testing.T) error {
			_, err := DeleteTariffs(second, nextDay(second), "feedin")
			return err
		}, []int64{from.Unix()}},
		"counter": {func(*testing.T) error {
			_, err := DeleteEnergy(second, nextDay(second), EnergyFilter{Group: Meter, Name: ImportEeg})
			return err
		}, []int64{from.Unix()}},
		"other version": {func(t *testing.T) error {
			require.NoError(t, db.Instance.Exec("UPDATE tariffs SET feedin = 0").Error)
			require.NoError(t, db.Instance.Exec("UPDATE meters_flows_daily SET version = 1").Error)
			return LoadDaily()
		}, []int64{}},
		"reset": {func(t *testing.T) error {
			require.NoError(t, db.Instance.Exec("UPDATE tariffs SET feedin = 0").Error)
			return ResetRollup()
		}, []int64{}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newEegFixture(t)

			// three days with three slots each, binary fractions add up exactly
			for day := range 3 {
				for k := range 2 {
					f.put(day*96+k, eegSlotData{
						pv: 8, gridOut: 2, batOut: 1, home: 4, lp: 3,
						importEeg: val(2), exportEeg: val(1),
						grid: val(0.25), feedIn: val(0.125), importPrice: val(0.5), exportPrice: val(0.0625),
					})
				}
				f.put(day*96+2, eegSlotData{pv: 1, home: 1, importEeg: val(1)}) // the counter alone, no price
			}

			query := func(from time.Time) EegSummary {
				res, err := QueryEegSummary(from, to)
				require.NoError(t, err)
				return res
			}

			slots := eegSummarySlots(t, from, to)
			require.InDelta(t, 15, slots.ImportHome+slots.ImportLoadpoint+slots.ImportBattery, 1e-9)
			require.InDelta(t, 12*0.375, slots.CostDelta, 1e-9)
			require.InDelta(t, 6, slots.ExportEegPv, 1e-9)

			// not rolled up: from the slots
			sameSummary(t, slots, query(from))

			require.NoError(t, rollupDays(to.Add(3*time.Hour)))
			require.Len(t, rolled(t), 3)
			sameSummary(t, slots, query(from))

			// a period starting mid day reads that part from the slots
			mid := from.Add(12*time.Hour + 15*time.Minute)
			sameSummary(t, eegSummarySlots(t, mid, to), query(mid))

			require.NoError(t, tc.change(t))
			require.Equal(t, tc.days, rolled(t))

			changed := eegSummarySlots(t, from, to)
			require.NotEqual(t, slots.CostDelta, changed.CostDelta)
			sameSummary(t, changed, query(from))

			require.NoError(t, rollupDays(to.Add(3*time.Hour)))
			require.Len(t, rolled(t), 3)
			sameSummary(t, changed, query(from))

			// completed days are read from the rollup, not from the slots
			require.NoError(t, db.Instance.Exec("DELETE FROM meters WHERE meter = ?", f.importEeg.Id).Error)
			sameSummary(t, changed, query(from))
		})
	}
}

// evcc raised its own flowVersion: check that the EEG part still fits what a slot and
// flowAcc are now (eegFlowPrice, EegSummary.add), then set the number here
func TestEegFlowVersion(t *testing.T) {
	require.Equal(t, 1, flowVersion-100*eegFlowVersion)
	require.Positive(t, eegFlowVersion)
}

// eegSummarySlots sums up the slots of [from,to), without the rollup
func eegSummarySlots(t *testing.T, from, to time.Time) (res EegSummary) {
	t.Helper()
	require.NoError(t, eegSlots(from, to, res.add))
	return res
}

// sameSummary compares field by field, the sums per day add up in another order
func sameSummary(t *testing.T, want, got EegSummary) {
	t.Helper()
	for _, p := range [][2]float64{
		{want.ImportHome, got.ImportHome}, {want.ImportLoadpoint, got.ImportLoadpoint},
		{want.ImportBattery, got.ImportBattery}, {want.CostDelta, got.CostDelta},
		{want.ExportEegPv, got.ExportEegPv},
	} {
		require.InDelta(t, p[0], p[1], 1e-9)
	}
}
