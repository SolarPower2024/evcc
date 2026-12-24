package metrics

// Custom extension: the energy community (EEG) in the summary of the energy page,
// see core/site_eeg.go. Every slot is attributed with evcc's attribute and what the
// EEG counters say is split off the pv share: the import (home first, then
// loadpoints, then the battery) and the export. The sum is a part of evcc's flowAcc
// (db_flow.go), filled by eegFlowPrice: evcc rolls it up with the day, drops it with
// the day and reads it from there. Why: wiki fork/eeg-feedin.md, „Energieseite“.

import (
	"time"

	"github.com/evcc-io/evcc/db"
)

// eegFlowVersion is the fork's part of evcc's flowVersion. Raise it with every change to
// EegSummary, its add or the EEG prices in the flows, so evcc sums up its days again.
const eegFlowVersion = 1

// EegSummary is the part of the energy community in a period. Energy in kWh,
// money in the currency of the prices.
type EegSummary struct {
	ImportHome      float64 `json:"importHome"`      // EEG import that went to the home
	ImportLoadpoint float64 `json:"importLoadpoint"` // ... to loadpoints
	ImportBattery   float64 `json:"importBattery"`   // ... into the battery
	CostDelta       float64 `json:"costDelta"`       // EEG import price instead of the feed-in price on home and loadpoints
	ExportEegPv     float64 `json:"exportEegPv"`     // EEG export from pv, as the summary's export ring counts
}

// merge adds the summary o
func (r *EegSummary) merge(o EegSummary) {
	r.ImportHome += o.ImportHome
	r.ImportLoadpoint += o.ImportLoadpoint
	r.ImportBattery += o.ImportBattery
	r.CostDelta += o.CostDelta
	r.ExportEegPv += o.ExportEegPv
}

// pvSinks is the pv energy of a slot that reached each sink
type pvSinks struct {
	home, battery, loadpoint, export float64
}

// slotPv attributes the slot with evcc's attribute and returns what pv reached
func slotPv(s flowSlot) (pv pvSinks) {
	attribute(s, func(from, to string, energy float64) {
		if from != PV {
			return
		}
		switch to {
		case Home:
			pv.home += energy
		case Battery:
			pv.battery += energy
		case Loadpoint:
			pv.loadpoint += energy
		case Export:
			pv.export += energy
		}
	})
	return pv
}

// eegImport splits the energy community's counter over the pv that reached home,
// loadpoints and battery (what is exported is no EEG import): the counter's share
// is attributed like pv, home before loadpoints, battery charging is the rest. It
// is evcc's attribute with the counter as the only source. Shared by the summary
// and the costs per consumer (eeg_flow_custom.go), so both assign the same way.
func (pv pvSinks) eegImport(count float64) (home, loadpoint, battery float64) {
	eeg := min(count, pv.home+pv.battery+pv.loadpoint)
	attribute(flowSlot{PV: eeg, Home: pv.home, Loadpoint: pv.loadpoint}, func(from, to string, energy float64) {
		switch to {
		case Home:
			home += energy
		case Loadpoint:
			loadpoint += energy
		}
	})
	return home, loadpoint, min(eeg-home-loadpoint, pv.battery)
}

// eegRow is the EEG data of a slot: its counters and the prices stored with it,
// nil = none
type eegRow struct {
	Ts           int64
	ImportCount  *float64
	ExportCount  *float64
	ExportPrice  *float64
	ImportPrice  *float64
	BatteryPrice *float64
}

// queryEegRows returns the EEG data of the slots in [from,to) by slot: those with a
// row of prices and those of the import counter, which counts without a price as well
func queryEegRows(from, to time.Time) (map[int64]eegRow, error) {
	var rows []eegRow
	if err := db.Instance.Raw(`
		SELECT s.ts AS ts, i.energy AS import_count, x.energy AS export_count, p.price AS export_price, p."import" AS import_price, p.battery AS battery_price
		FROM (
			SELECT ts FROM tariffs_eeg WHERE ts >= @from AND ts < @to
			UNION
			SELECT m.ts FROM entities e JOIN meters m ON m.meter = e.id
			WHERE e."group" = @group AND e.name = @import AND m.ts >= @from AND m.ts < @to
		) s
		LEFT JOIN tariffs_eeg p ON p.ts = s.ts
		LEFT JOIN entities ie ON ie."group" = @group AND ie.name = @import
		LEFT JOIN meters i ON i.meter = ie.id AND i.ts = s.ts
		LEFT JOIN entities xe ON xe."group" = @group AND xe.name = @export
		LEFT JOIN meters x ON x.meter = xe.id AND x.ts = s.ts`,
		map[string]any{"group": Meter, "import": ImportEeg, "export": FeedInEeg, "from": from.Unix(), "to": to.Unix()},
	).Scan(&rows).Error; err != nil {
		return nil, err
	}

	res := make(map[int64]eegRow, len(rows))
	for _, r := range rows {
		res[r.Ts] = r
	}
	return res, nil
}

// loadpointEnergy returns the energy of all loadpoints per slot of [from,to), which
// evcc's sinkSlots leave out
func loadpointEnergy(from, to time.Time) (map[int64]float64, error) {
	var rows []struct {
		Ts     int64
		Energy float64
	}
	if err := db.Instance.Raw(`
		SELECT m.ts AS ts, SUM(m.energy) AS energy
		FROM meters m JOIN entities e ON e.id = m.meter
		WHERE e."group" = ? AND m.ts >= ? AND m.ts < ? GROUP BY m.ts`,
		Loadpoint, from.Unix(), to.Unix()).Scan(&rows).Error; err != nil {
		return nil, err
	}

	res := make(map[int64]float64, len(rows))
	for _, r := range rows {
		res[r.Ts] = r.Energy
	}
	return res, nil
}

// add adds one slot to the summary. s carries the slot's loadpoint energy.
func (r *EegSummary) add(s flowSlot, row eegRow) {
	// pv energy that reached home, battery and loadpoints, and what went into the export
	pv := slotPv(s)

	if row.ImportCount != nil && *row.ImportCount > 0 {
		home, lp, bat := pv.eegImport(*row.ImportCount)

		r.ImportHome += home
		r.ImportLoadpoint += lp
		r.ImportBattery += bat

		// evcc prices pv at the feed-in price (0 without one), the EEG import has its own
		if row.ImportPrice != nil && s.Grid != nil {
			var feedIn float64
			if s.FeedIn != nil {
				feedIn = *s.FeedIn
			}
			r.CostDelta += (home + lp) * (*row.ImportPrice - feedIn)
		}
	}

	if row.ExportPrice != nil {
		eeg, _ := splitSlot(s.GridOut, row.ExportCount)
		r.ExportEegPv += min(eeg, pv.export)
	}
}

// QueryEegSummary returns the EEG part of [from,to), completed days from evcc's
// rollup. Zero bounds are open ended. A period without any EEG data gives zeros.
func QueryEegSummary(from, to time.Time) (EegSummary, error) {
	acc, err := dailyFlow(from, to)
	if err != nil {
		return EegSummary{}, err
	}
	return acc.Eeg, nil
}

// eegSlots passes each slot of [from,to) that has EEG data to add
func eegSlots(from, to time.Time, add func(flowSlot, eegRow)) error {
	slots, err := sinkSlots(from, to)
	if err != nil {
		return err
	}

	loadpoints, err := loadpointEnergy(from, to)
	if err != nil {
		return err
	}

	rows, err := queryEegRows(from, to)
	if err != nil {
		return err
	}

	for _, s := range slots {
		if row, ok := rows[s.Ts]; ok {
			s.Loadpoint = loadpoints[s.Ts]
			add(s, row)
		}
	}

	return nil
}
