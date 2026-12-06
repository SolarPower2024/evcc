package metrics

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/require"
)

// The summary of days evcc rolled up is cached per day: the same result as from
// the slots, kept until a change of the day drops evcc's rollup.
func TestEegSummaryDaily(t *testing.T) {
	f := newEegFixture(t)
	require.NoError(t, db.Instance.AutoMigrate(new(eegDay)))

	// three days with two slots each, binary fractions add up exactly
	for day := range 3 {
		for k := range 2 {
			f.put(day*96+k, eegSlotData{
				pv: 8, gridOut: 2, batOut: 1, home: 4, lp: 3,
				importEeg: val(2), exportEeg: val(1),
				grid: val(0.25), feedIn: val(0.125), importPrice: val(0.5), exportPrice: val(0.0625),
			})
		}
	}

	from := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 3)
	cached := func() (days []int64) {
		require.NoError(t, db.Instance.Model(new(eegDay)).Order("day").Pluck("day", &days).Error)
		return days
	}
	query := func() EegSummary {
		res, err := QueryEegSummary(from, to)
		require.NoError(t, err)
		return res
	}

	slots, err := eegSummarySlots(from, to)
	require.NoError(t, err)
	require.InDelta(t, 12, slots.ImportHome+slots.ImportLoadpoint+slots.ImportBattery, 1e-9)

	// not rolled up: from the slots, nothing cached
	sameSummary(t, slots, query())
	require.Empty(t, cached())

	// rolled up: the first read caches the days, the next reads them
	require.NoError(t, rollupDays(to.Add(3*time.Hour)))
	sameSummary(t, slots, query())
	require.Equal(t, []int64{from.Unix(), from.AddDate(0, 0, 1).Unix(), from.AddDate(0, 0, 2).Unix()}, cached())
	sameSummary(t, slots, query())

	// a period starting mid day reads that part from the slots
	part, err := QueryEegSummary(from.Add(13*time.Hour), to)
	require.NoError(t, err)
	partSlots, err := eegSummarySlots(from.Add(13*time.Hour), to)
	require.NoError(t, err)
	sameSummary(t, partSlots, part)

	// evcc's row of the first day rebuilt by other means: its cached row no longer
	// counts, the day is summed again and stored with the new key
	require.NoError(t, db.Instance.Model(new(flowDay)).Where("day = ?", from.Unix()).Update("data", "{}").Error)
	sameSummary(t, slots, query())
	var first eegDay
	require.NoError(t, db.Instance.First(&first, "day = ?", from.Unix()).Error)
	require.Equal(t, eegDayKey("{}"), first.Key)
	require.NoError(t, rollupDays(to.Add(3*time.Hour)))

	// a new price for the second day drops its cached row along with evcc's
	_, err = SetEegPrices(from.AddDate(0, 0, 1), from.AddDate(0, 0, 2), 0.25, "import")
	require.NoError(t, err)
	require.Equal(t, []int64{from.Unix(), from.AddDate(0, 0, 2).Unix()}, cached())

	changed, err := eegSummarySlots(from, to)
	require.NoError(t, err)
	require.NotEqual(t, slots.CostDelta, changed.CostDelta)
	sameSummary(t, changed, query())

	// a day evcc has not rolled up again is not cached
	require.Equal(t, []int64{from.Unix(), from.AddDate(0, 0, 2).Unix()}, cached())
	require.NoError(t, rollupDays(to.Add(3*time.Hour)))
	sameSummary(t, changed, query())
	require.Len(t, cached(), 3)

	// evcc dropping its whole rollup drops the cache
	require.NoError(t, ResetRollup())
	require.Empty(t, cached())
}

// sameSummary compares field by field, the sums per day add up in another order
func sameSummary(t *testing.T, want, got EegSummary) {
	t.Helper()
	for _, p := range [][2]float64{
		{want.ImportHome, got.ImportHome}, {want.ImportLoadpoint, got.ImportLoadpoint},
		{want.ImportBattery, got.ImportBattery}, {want.CostDelta, got.CostDelta},
		{want.DeltaEnergy, got.DeltaEnergy}, {want.ExportEeg, got.ExportEeg},
		{want.ExportEegPv, got.ExportEegPv}, {want.ExportStandard, got.ExportStandard},
		{want.EegRevenue, got.EegRevenue}, {want.StandardRevenue, got.StandardRevenue},
	} {
		require.InDelta(t, p[0], p[1], 1e-9)
	}
}
