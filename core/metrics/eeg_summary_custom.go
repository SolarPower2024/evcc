package metrics

// Custom extension: the energy community (EEG) in the summary of the energy page,
// see core/site_eeg.go. evcc's flow calculation (db_flow.go) is not changed: this
// reads the same slots and attributes with evcc's own attribute, then splits what
// the energy community counters say off the pv share.
//
// Import: the energy community feeds the plant as a pv system, so evcc counts it
// as pv. Per slot the counter's share of the pv energy that reached home,
// loadpoints and battery is EEG import (it cannot be exported); home first, then
// loadpoints, then the battery. What the EEG import to home and loadpoints cost
// differs from evcc's calculation, which values pv at the feed-in price (0 where
// there is none): costDelta is the difference, only for slots that carry grid
// price and EEG import price.
//
// Export: of the grid meter's export the EEG counter's part is EEG export, the
// rest regular. Only slots with an EEG export price are split.

import (
	"time"

	"github.com/evcc-io/evcc/db"
)

// EegSummary is the part of the energy community in a period. Energy in kWh,
// money in the currency of the prices.
type EegSummary struct {
	ImportHome      float64 `json:"importHome"`      // EEG import that went to the home
	ImportLoadpoint float64 `json:"importLoadpoint"` // ... to loadpoints
	ImportBattery   float64 `json:"importBattery"`   // ... into the battery
	CostDelta       float64 `json:"costDelta"`       // EEG import price instead of the feed-in price on home and loadpoints
	DeltaEnergy     float64 `json:"deltaEnergy"`     // kWh of home and loadpoints the delta covers
	ExportEeg       float64 `json:"exportEeg"`       // EEG export, of the grid meter's export
	ExportEegPv     float64 `json:"exportEegPv"`     // ... of it from pv, as the summary's export ring counts
	ExportStandard  float64 `json:"exportStandard"`  // regular export, in the slots with an EEG export price
	EegRevenue      float64 `json:"eegRevenue"`
	StandardRevenue float64 `json:"standardRevenue"`
}

// eegSlot is a slot with its EEG data
type eegSlot struct {
	flowSlot
	ImportCount *float64 // EEG import counter, nil = no row
	ExportCount *float64 // EEG export counter
	ExportPrice *float64
	ImportPrice *float64
}

// add adds one slot to the summary
func (r *EegSummary) add(s eegSlot) {
	// pv energy that reached home, battery and loadpoints, and what went into the export
	var pvHome, pvBat, pvLp, pvExport float64
	attribute(s.flowSlot, func(from, to string, energy float64) {
		if from != PV {
			return
		}
		switch to {
		case Home:
			pvHome += energy
		case Battery:
			pvBat += energy
		case Loadpoint:
			pvLp += energy
		case Export:
			pvExport += energy
		}
	})

	if s.ImportPrice != nil && s.ImportCount != nil && *s.ImportCount > 0 {
		// the counter's share is attributed like pv, home before loadpoints (battery
		// charging is the rest): evcc's attribute with the counter as the only source
		eeg := min(*s.ImportCount, pvHome+pvBat+pvLp)
		var home, lp float64
		attribute(flowSlot{PV: eeg, Home: pvHome, Loadpoint: pvLp}, func(from, to string, energy float64) {
			switch to {
			case Home:
				home += energy
			case Loadpoint:
				lp += energy
			}
		})
		bat := min(eeg-home-lp, pvBat)

		r.ImportHome += home
		r.ImportLoadpoint += lp
		r.ImportBattery += bat

		// evcc prices pv at the feed-in price (0 without one), the EEG import has its own
		if s.Grid != nil {
			var feedIn float64
			if s.FeedIn != nil {
				feedIn = *s.FeedIn
			}
			r.CostDelta += (home + lp) * (*s.ImportPrice - feedIn)
			r.DeltaEnergy += home + lp
		}
	}

	if s.ExportPrice != nil {
		var counter float64
		if s.ExportCount != nil {
			counter = *s.ExportCount
		}
		eeg, standard := splitSlot(s.GridOut, &counter)

		r.ExportEeg += eeg
		r.ExportEegPv += min(eeg, pvExport)
		r.ExportStandard += standard
		r.EegRevenue += eeg * *s.ExportPrice
		if s.FeedIn != nil {
			r.StandardRevenue += standard * *s.FeedIn
		}
	}
}

// QueryEegSummary returns the EEG part of [from,to). Zero bounds are open ended.
// A period without any EEG price gives zeros.
func QueryEegSummary(from, to time.Time) (EegSummary, error) {
	var res EegSummary

	// open ended bounds, a zero time would be before 1970
	if from.IsZero() {
		from = time.Unix(0, 0)
	}
	if to.IsZero() {
		to = time.Unix(1<<40, 0)
	}

	slots, err := sinkSlots(from, to)
	if err != nil {
		return res, err
	}

	type tsSum struct {
		Ts  int64
		Sum float64
	}
	var lps []tsSum
	if err := db.Instance.Raw(`
		SELECT m.ts AS ts, SUM(m.energy) AS sum
		FROM meters m JOIN entities e ON e.id = m.meter AND e."group" = ?
		WHERE m.ts >= ? AND m.ts < ? GROUP BY m.ts`,
		Loadpoint, from.Unix(), to.Unix()).Scan(&lps).Error; err != nil {
		return res, err
	}
	loadpoints := make(map[int64]float64, len(lps))
	for _, l := range lps {
		loadpoints[l.Ts] = l.Sum
	}

	// counters and prices per slot
	var eegs []struct {
		Ts          int64
		ImportCount *float64
		ExportCount *float64
		ExportPrice *float64
		ImportPrice *float64
	}
	if err := db.Instance.Raw(`
		SELECT p.ts AS ts, i.energy AS import_count, x.energy AS export_count, p.price AS export_price, p."import" AS import_price
		FROM tariffs_eeg p
		LEFT JOIN entities ie ON ie."group" = ? AND ie.name = ?
		LEFT JOIN meters i ON i.meter = ie.id AND i.ts = p.ts
		LEFT JOIN entities xe ON xe."group" = ? AND xe.name = ?
		LEFT JOIN meters x ON x.meter = xe.id AND x.ts = p.ts
		WHERE p.ts >= ? AND p.ts < ?`,
		Meter, ImportEeg, Meter, FeedInEeg, from.Unix(), to.Unix()).Scan(&eegs).Error; err != nil {
		return res, err
	}
	bySlot := make(map[int64]int, len(eegs))
	for i, e := range eegs {
		bySlot[e.Ts] = i
	}

	for _, s := range slots {
		i, ok := bySlot[s.Ts]
		if !ok {
			continue
		}
		e := eegs[i]
		s.Loadpoint = loadpoints[s.Ts]
		res.add(eegSlot{
			flowSlot:    s,
			ImportCount: e.ImportCount,
			ExportCount: e.ExportCount,
			ExportPrice: e.ExportPrice,
			ImportPrice: e.ImportPrice,
		})
	}

	return res, nil
}
