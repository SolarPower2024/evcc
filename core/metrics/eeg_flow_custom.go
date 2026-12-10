package metrics

// Custom extension: the costs per consumer and loadpoint with the energy
// community (EEG) priced, see core/site_eeg.go. Per slot with a row of EEG prices
// the EEG import counts at the EEG import price instead of the feed-in price of
// evcc's flow calculation (db_flow.go): the part that reached home and loadpoints
// in the flows of consumers and loadpoints, the part that charged the battery in
// evcc's battery stock. A slot with a price of the battery price entity
// (core/site_battery_price.go) takes that price for what the battery gave instead of
// the one evcc calculates. Only slots with a grid price are priced. Why: wiki fork/eeg-feedin.md, „EEG-Preise in allen Rechnungen (Fork-PR 148, 2026-11-29)“.

import (
	"slices"
	"time"

	"github.com/evcc-io/evcc/db"
)

// eegFlowDelta is the change of the cost of a slot per sink, per source of
// flowSources (pv, battery, grid)
type eegFlowDelta struct {
	home, loadpoint [3]float64
}

// eegSlotDelta returns what the EEG prices change in the slot. s carries the
// slot's loadpoint energy.
func eegSlotDelta(s flowSlot, row eegRow) (d eegFlowDelta) {
	if s.Grid == nil {
		return d
	}

	// evcc values own energy at the feed-in price, 0 without one
	var feedIn float64
	if s.FeedIn != nil {
		feedIn = *s.FeedIn
	}

	if row.ImportPrice != nil && row.ImportCount != nil && *row.ImportCount > 0 {
		home, lp, _ := slotPv(s).eegImport(*row.ImportCount)
		d.home[slices.Index(flowSources, PV)] = home * (*row.ImportPrice - feedIn)
		d.loadpoint[slices.Index(flowSources, PV)] = lp * (*row.ImportPrice - feedIn)
	}

	return d
}

// eegFlowPrice adds the corrections of the EEG prices to the attribution acc of
// [from,to) made from slots and the energy of the entities per slot. A consumer
// or loadpoint gets its part of the sink's change, the way evcc scales the sink's
// split to it (flowEntity.share).
func eegFlowPrice(acc *flowAcc, slots []flowSlot, perSlot map[int64][]slotEnergy, from, to time.Time) error {
	rows, err := queryEegRows(from, to)
	if err != nil {
		return err
	}

	byTs := make(map[int64]eegRow, len(rows))
	for _, r := range rows {
		byTs[r.Ts] = r
	}

	for _, s := range slots {
		row, ok := byTs[s.Ts]
		if !ok {
			continue
		}

		slotEntities := perSlot[s.Ts]
		for _, se := range slotEntities {
			if se.Group == Loadpoint {
				s.Loadpoint += se.energy
			}
		}

		d := eegSlotDelta(s, row)

		scale := func(e *flowEntity, energy, metered float64, delta [3]float64) {
			if energy <= 0 || metered <= 0 {
				return
			}
			for i := range delta {
				e.Flows[i].Cost += energy / metered * delta[i]
			}
		}

		var tracked float64
		for _, se := range slotEntities {
			if se.Group == Loadpoint {
				scale(se.flowEntity, se.energy, s.Loadpoint, d.loadpoint)
			} else {
				scale(se.flowEntity, se.energy, s.Home, d.home)
				tracked += se.energy
			}
		}
		scale(&acc.Others, max(0, s.Home-tracked), s.Home, d.home)
	}

	return nil
}

// eegStockPrice sets what the EEG import that charged the battery costs more than
// evcc counts for it (pv at the feed-in price), per kWh of the pv that charged it.
// evcc's batStock.charge adds it, so it stays with the stored energy. The split
// is the one of the summary: home first, then loadpoints, the rest the battery.
// It also hands the stored price of the battery price entity to batStock.discharge.
func eegStockPrice(slots []flowSlot, from, to time.Time) error {
	rows, err := queryEegRows(from, to)
	if err != nil {
		return err
	}

	byTs := make(map[int64]eegRow)
	battery := make(map[int64]*float64)
	for _, r := range rows {
		if r.ImportPrice != nil && r.ImportCount != nil && *r.ImportCount > 0 {
			byTs[r.Ts] = r
		}
		if r.BatteryPrice != nil {
			battery[r.Ts] = r.BatteryPrice
		}
	}
	for i := range slots {
		slots[i].batEntity = battery[slots[i].Ts]
	}
	if len(byTs) == 0 {
		return nil
	}

	// evcc's slots do not carry the loadpoints
	var lps []struct {
		Ts     int64
		Energy float64
	}
	if err := db.Instance.Raw(`
		SELECT m.ts AS ts, SUM(m.energy) AS energy
		FROM meters m
		JOIN entities e ON e.id = m.meter
		WHERE e."group" = ? AND m.ts >= ? AND m.ts < ?
		GROUP BY m.ts`, Loadpoint, from.Unix(), to.Unix()).Scan(&lps).Error; err != nil {
		return err
	}
	loadpoints := make(map[int64]float64, len(lps))
	for _, l := range lps {
		loadpoints[l.Ts] = l.Energy
	}

	for i := range slots {
		row, ok := byTs[slots[i].Ts]
		if !ok || slots[i].Grid == nil || slots[i].BatIn <= 0 {
			continue
		}

		s := slots[i]
		s.Loadpoint = loadpoints[s.Ts]
		pv := slotPv(s)
		if pv.battery <= 0 {
			continue
		}

		var feedIn float64
		if s.FeedIn != nil {
			feedIn = *s.FeedIn
		}
		_, _, eeg := pv.eegImport(*row.ImportCount)
		slots[i].eegCharge = eeg / pv.battery * (*row.ImportPrice - feedIn)
	}

	return nil
}

// LoadpointSources returns how much of the power of the loadpoints comes from pv
// and from the battery, split like the energy page (evcc's attribute). The
// charging price of a session (core/site_eeg_price.go) takes its split from here.
// All values in W, positive.
func LoadpointSources(pv, batteryOut, gridIn, gridOut, batteryIn, home, loadpoint float64) (fromPv, fromBattery float64) {
	attribute(flowSlot{
		PV: pv, BatOut: batteryOut, GridIn: gridIn,
		GridOut: gridOut, BatIn: batteryIn, Home: home, Loadpoint: loadpoint,
	}, func(from, to string, energy float64) {
		if to != Loadpoint {
			return
		}
		switch from {
		case PV:
			fromPv += energy
		case Battery:
			fromBattery += energy
		}
	})
	return fromPv, fromBattery
}
