package metrics

// Custom extension: the costs per consumer and loadpoint with the energy
// community (EEG) and the home battery priced, see core/site_eeg.go and
// core/site_battery_price.go. evcc's flow calculation (db_flow.go) values every
// own energy at the feed-in tariff of the slot. Per slot that has a row of EEG
// prices:
//   - the EEG import that reached home and loadpoints counts at the EEG import
//     price, split like the summary does (eegImport: home first, then
//     loadpoints), so each consumer gets its share of the pv share of its sink,
//   - the energy from the battery to home and loadpoints counts at the battery
//     price of the slot.
//
// What this changes is the difference to evcc's cost (price − feed-in price,
// 0 without a feed-in price, as evcc values pv then), added to the flows of the
// consumers and loadpoints. The EEG part stays out of the flows of the whole
// site: the savings of the summary take it from the EEG summary (costDelta), so
// the corrections of all consumers add up to that costDelta. The battery part is
// no part of that summary, it is in the flows of the site as well.
//
// Only slots with a grid price are priced, as in evcc. Slots without an EEG price
// row stay as evcc counts them.

import (
	"slices"
	"time"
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

	if row.BatteryPrice != nil {
		i := slices.Index(flowSources, Battery)
		attribute(s, func(from, to string, energy float64) {
			if from != Battery {
				return
			}
			switch to {
			case Home:
				d.home[i] += energy * (*row.BatteryPrice - feedIn)
			case Loadpoint:
				d.loadpoint[i] += energy * (*row.BatteryPrice - feedIn)
			}
		})
	}

	return d
}

// eegFlowPrice adds the corrections of the EEG prices to the attribution acc of
// [from,to) made from slots and the energy of the entities per slot. A consumer
// or loadpoint gets its part of the sink's change, the way evcc scales the sink's
// split to it (flowEntity.share).
func eegFlowPrice(acc *flowAcc, slots []flowSlot, perSlot map[int64][]slotEnergy, from, to time.Time) {
	rows, err := queryEegRows(from, to)
	if err != nil {
		log.ERROR.Printf("eeg flow prices: %v", err)
		return
	}

	byTs := make(map[int64]eegRow, len(rows))
	for _, r := range rows {
		byTs[r.Ts] = r
	}

	battery := slices.Index(flowSources, Battery)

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

		// the battery's part is in the flows of the site, the EEG part is not
		acc.Flows[battery][slices.Index(flowSinks, Home)].Cost += d.home[battery]
		acc.Flows[battery][slices.Index(flowSinks, Loadpoint)].Cost += d.loadpoint[battery]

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
}

// LoadpointSources returns how much of the power of the loadpoints comes from pv and
// from the battery, split the way the energy page attributes it (evcc's attribute:
// export first, then home, battery charging, loadpoints; pv before battery before
// grid). The charging price of a session (core/site_eeg_price.go) takes its split from
// here, so the session and the costs per consumer agree. All values in W, positive.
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
