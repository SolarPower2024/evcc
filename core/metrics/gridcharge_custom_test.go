package metrics

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGridChargeOf(t *testing.T) {
	for _, tc := range []struct {
		name string
		slot flowSlot
		want float64
	}{
		{"only pv charges", flowSlot{PV: 3, BatIn: 2, Home: 1}, 0},
		{"grid charges at night", flowSlot{GridIn: 3.25, BatIn: 3.25}, 3.25},
		{"grid covers home first, the rest charges", flowSlot{GridIn: 3, Home: 1, BatIn: 5}, 2},
		{"never more than the import", flowSlot{GridIn: 1, BatIn: 5}, 1},
		{"pv covers part of the charge", flowSlot{PV: 1, GridIn: 4, BatIn: 3}, 2},
		{"discharge does not charge", flowSlot{BatOut: 2, GridIn: 1, Home: 2, BatIn: 1}, 1},
		{"grid never exports", flowSlot{GridIn: 2, GridOut: 1}, 0},
		{"loadpoint after battery", flowSlot{GridIn: 4, BatIn: 1, Loadpoint: 5}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.InDelta(t, tc.want, gridChargeOf(tc.slot), 1e-9)
		})
	}
}

func TestQueryGridCharge(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, SetupSchema())
	require.NoError(t, db.Instance.AutoMigrate(new(tariffValue)))

	grid, err := createEntity(Grid, Grid, Grid)
	require.NoError(t, err)
	bat, err := createEntity(Battery, "bat", "Battery")
	require.NoError(t, err)

	loc := time.UTC
	local := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = local })
	slot := func(day, n int) time.Time {
		return time.Date(2026, 9, day, 2, 0, 0, 0, loc).Add(time.Duration(n) * 15 * time.Minute)
	}

	// day 1: two slots charge from the grid, one only draws; day 2: one slot, one
	// below 50 Wh that does not count and one at 50 Wh that does
	for _, s := range []struct {
		day, n        int
		gridIn, batIn float64
	}{
		{1, 0, 0.8, 0.8},
		{1, 1, 0.8, 0.5},
		{1, 2, 0.3, 0},
		{2, 0, 1, 1},
		{2, 1, 0.04, 0.04},
		{2, 2, 0.05, 0.05},
	} {
		require.NoError(t, persist(grid, slot(s.day, s.n), s.gridIn, 0, nil, false))
		require.NoError(t, persist(bat, slot(s.day, s.n), s.batIn, 0, nil, false))
	}

	from, to := time.Date(2026, 9, 1, 0, 0, 0, 0, loc), time.Date(2026, 10, 1, 0, 0, 0, 0, loc)

	res, err := QueryGridCharge(from, to, "day")
	require.NoError(t, err)
	require.Len(t, res, 2)
	assert.Equal(t, from, res[0].Start)
	assert.InDelta(t, 1.3, res[0].Energy, 1e-9)
	assert.InDelta(t, 1.05, res[1].Energy, 1e-9)

	res, err = QueryGridCharge(from, to, "month")
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.InDelta(t, 2.35, res[0].Energy, 1e-9)

	res, err = QueryGridCharge(from, to, "15m")
	require.NoError(t, err)
	assert.Len(t, res, 4)

	_, err = QueryGridCharge(from, to, "week")
	assert.Error(t, err)
}
