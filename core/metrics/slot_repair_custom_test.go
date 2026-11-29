package metrics

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRepairSlots: only the slot that still holds the bad value changes, the
// draw, the neighbours and the other groups stay, its rolled up day is dropped
// and a second run changes nothing
func TestRepairSlots(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, SetupSchema())

	local := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = local })

	grid, err := createEntity(Grid, Grid, Grid)
	require.NoError(t, err)
	bat, err := createEntity(Battery, "battery", "battery")
	require.NoError(t, err)

	slot := time.Date(2026, 11, 14, 18, 0, 0, 0, time.UTC)
	other := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)

	require.NoError(t, persist(grid, slot.Add(-15*time.Minute), 0.003, 0.003, nil, false))
	require.NoError(t, persist(grid, slot, 0.005, 20350.271, nil, false))
	require.NoError(t, persist(bat, slot, 0, 20350.271, nil, false)) // another group with the same value stays
	require.NoError(t, persist(grid, other, 1, 20350.271, nil, false))
	for _, d := range []time.Time{slot, other} {
		day := dayStart(d).Unix()
		require.NoError(t, db.Instance.Create(&energySum{Start: day, Meter: grid.Id}).Error)
		require.NoError(t, db.Instance.Create(&flowDay{Day: day, Data: "{}"}).Error)
	}

	repairs := []slotRepair{{group: Grid, ts: slot.Unix(), column: "return_energy", bad: 20350.271, value: 0}}
	require.NoError(t, repairSlots(repairs))

	get := func(e entity, ts time.Time) meter {
		var m meter
		require.NoError(t, db.Instance.Where("meter = ? AND ts = ?", e.Id, ts.Unix()).First(&m).Error)
		return m
	}

	assert.Zero(t, get(grid, slot).ReturnEnergy)
	assert.InDelta(t, 0.005, get(grid, slot).Energy, 1e-9, "the draw stays")
	assert.InDelta(t, 0.003, get(grid, slot.Add(-15*time.Minute)).ReturnEnergy, 1e-9)
	assert.InDelta(t, 20350.271, get(bat, slot).ReturnEnergy, 1e-9)
	assert.InDelta(t, 20350.271, get(grid, other).ReturnEnergy, 1e-9)

	var days []energySum
	require.NoError(t, db.Instance.Find(&days).Error)
	require.Len(t, days, 1, "only the repaired day is dropped")
	assert.Equal(t, dayStart(other).Unix(), days[0].Start)

	// a second run finds nothing: a value written later and the rolled up day stay
	require.NoError(t, db.Instance.Create(&energySum{Start: dayStart(slot).Unix(), Meter: grid.Id}).Error)
	require.NoError(t, db.Instance.Exec(`UPDATE meters SET return_energy = 0.5 WHERE meter = ? AND ts = ?`, grid.Id, slot.Unix()).Error)
	require.NoError(t, repairSlots(repairs))
	assert.InDelta(t, 0.5, get(grid, slot).ReturnEnergy, 1e-9)
	require.NoError(t, db.Instance.Find(&days).Error)
	assert.Len(t, days, 2, "nothing to repair, no rolled up day is dropped")
}

// TestSlotRepairsKnown: the listed repair is the one bad slot of 2026-11-14
func TestSlotRepairsKnown(t *testing.T) {
	require.Len(t, slotRepairs, 1)
	r := slotRepairs[0]
	assert.Equal(t, time.Date(2026, 11, 14, 18, 0, 0, 0, time.UTC).Unix(), r.ts)
	assert.Equal(t, Grid, r.group)
	assert.Equal(t, "return_energy", r.column)
}
