package metrics

// Custom extension: one-time repair of known bad slots at the start. A meter
// update wrote the whole counter as one slot's energy. Each repair names the
// group, the slot, the column and the bad value it was stored with; only a slot
// that still holds that value changes, so the repair runs once and finds nothing
// on any other database. The change runs through writeDays, which drops the
// rolled up day.

import (
	"time"

	"github.com/evcc-io/evcc/db"
	"gorm.io/gorm"
)

type slotRepair struct {
	group  string
	ts     int64   // slot start, unix
	column string  // energy or return_energy
	bad    float64 // value stored by the counter jump, kWh
	value  float64 // value written instead, kWh
}

// slotRepairs lists the known bad slots
var slotRepairs = []slotRepair{
	// 2026-11-14 18:00 UTC: grid feed-in of 20350.271 kWh, the neighbours feed in nothing
	{group: Grid, ts: 1794679200, column: "return_energy", bad: 20350.271, value: 0},
}

func init() {
	// a failed repair is logged and does not stop the start, it is tried again next time
	db.Register(func(_ *gorm.DB) error {
		if err := repairSlots(slotRepairs); err != nil {
			log.ERROR.Printf("history repair: %v", err)
		}
		return nil
	})
}

// repairSlots writes each repair whose slot still holds the bad value
func repairSlots(repairs []slotRepair) error {
	for _, r := range repairs {
		from := time.Unix(r.ts, 0)

		where := `ts = ? AND ABS(` + r.column + ` - ?) < 0.001
			AND meter IN (SELECT id FROM entities WHERE "group" = ?)`

		// a repaired slot or another database: nothing to do, the rolled up day stays
		var n int64
		if err := db.Instance.Model(new(meter)).Where(where, r.ts, r.bad, r.group).Count(&n).Error; err != nil {
			return err
		}
		if n == 0 {
			continue
		}

		var rows int64
		if err := writeDays(from, from.Add(15*time.Minute), func(tx *gorm.DB) error {
			res := tx.Model(new(meter)).Where(where, r.ts, r.bad, r.group).Update(r.column, r.value)
			rows = res.RowsAffected
			return res.Error
		}); err != nil {
			return err
		}

		if rows > 0 {
			log.INFO.Printf("history: repaired %s %s of the slot %s (%.3f → %.3f kWh)",
				r.group, r.column, from.UTC().Format(time.RFC3339), r.bad, r.value)
		}
	}
	return nil
}
