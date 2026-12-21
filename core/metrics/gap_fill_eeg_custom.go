package metrics

// Custom extension: the EEG counters in the gap fill (gap_fill_custom.go). They
// count a part of the export or of the pv energy, and every slot counts them at
// most up to that. Spread over the gap by their parent's energy, the part fits
// into each slot; left in the catch-up slot most of it would be cut off.
// Why: wiki fork/gap-fill.md, „EEG-Zähler“.

import (
	"time"

	"github.com/evcc-io/evcc/db"
	"gorm.io/gorm"
)

// gapGroupEeg is the group of the EEG counters in the preview: import, and export as
// the return energy
const gapGroupEeg = "eeg"

// eegFromParent plans the gaps of the EEG counters with the shape of their parent
// after its own spread: the export, or the pv energy that was not exported. A gap
// the parent has no value for in some slot stays.
func (p *gapPlan) eegFromParent(from, to time.Time) error {
	found, err := findGaps(from, to, true)
	if err != nil {
		return err
	}

	for _, g := range found {
		weights, ok, err := p.eegWeights(g)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}

		n := g.slots + 1
		p.eeg = append(p.eeg, gapPart{
			gapFound: g,
			energy:   spreadGap(g.energy, weights, n, true),
			returnE:  spreadGap(g.returnE, nil, n, true),
		})
	}

	return nil
}

// eegWeights returns the parent's energy in every slot of the gap and the catch-up
// slot, false when a counter of it that had values before the gap has none in one of
// them: what is missing would shift the shape, and a gap is spread only once
func (p *gapPlan) eegWeights(g gapFound) ([]float64, bool, error) {
	groups := []string{Grid}
	if g.name == ImportEeg {
		groups = append(groups, PV)
	}
	required, err := gapRequired(g.start, groups...)
	if err != nil {
		return nil, false, err
	}

	var rows []gapRow
	if err := db.Instance.Raw(`
		SELECT m.meter AS meter, e."group" AS "group", m.ts AS ts,
			COALESCE(m.energy, 0) AS energy, COALESCE(m.return_energy, 0) AS return_energy
		FROM meters m JOIN entities e ON e.id = m.meter
		WHERE m.ts >= ? AND m.ts <= ? AND e."group" IN ?`,
		g.start, g.recovered, []string{Grid, PV}).Scan(&rows).Error; err != nil {
		return nil, false, err
	}

	type key struct {
		meter int
		ts    int64
	}
	cells := make(map[key]gapRow, len(rows))
	for _, r := range rows {
		cells[key{r.Meter, r.Ts}] = r
	}
	// the spread replaces the stored catch-up slot and adds the missing slots
	for _, part := range p.parts {
		if part.group != Grid && part.group != PV {
			continue
		}
		for i := range part.slots + 1 {
			ts := part.start + int64(i)*slotSeconds
			cells[key{part.meter, ts}] = gapRow{Meter: part.meter, Group: part.group, Ts: ts, Energy: part.energy[i], ReturnEnergy: part.returnE[i]}
		}
	}

	n := g.slots + 1
	pv, export := make([]float64, n), make([]float64, n)
	hasPV, hasGrid := make([]bool, n), make([]bool, n)
	for _, id := range required {
		for i := range n {
			if _, ok := cells[key{id, g.start + int64(i)*slotSeconds}]; !ok {
				return nil, false, nil
			}
		}
	}
	for k, r := range cells {
		i := (k.ts - g.start) / slotSeconds
		if k.ts < g.start || i >= int64(n) {
			continue
		}
		if r.Group == PV {
			pv[i], hasPV[i] = pv[i]+r.Energy, true
		} else {
			export[i], hasGrid[i] = export[i]+r.ReturnEnergy, true
		}
	}

	res := make([]float64, n)
	for i := range res {
		if !hasGrid[i] || g.name == ImportEeg && !hasPV[i] {
			return nil, false, nil
		}
		res[i] = export[i]
		if g.name == ImportEeg {
			res[i] = max(0, pv[i]-export[i])
		}
	}

	return res, true, nil
}

// copyEegPrices gives the slots of the gap the EEG prices of the catch-up slot: they
// are fixed, and energy without a price counts in no sum of money. A price stored
// for a slot stays; the battery's price changes with its stock and is not copied.
func (g gapPart) copyEegPrices(tx *gorm.DB) error {
	for i := range g.slots {
		if err := tx.Exec(`
			INSERT INTO tariffs_eeg (ts, price, "import")
			SELECT ?, price, "import" FROM tariffs_eeg
			WHERE ts = ? AND (price IS NOT NULL OR "import" IS NOT NULL)
			ON CONFLICT(ts) DO UPDATE SET
				price = COALESCE(tariffs_eeg.price, excluded.price),
				"import" = COALESCE(tariffs_eeg."import", excluded."import")`,
			g.start+int64(i)*slotSeconds, g.recovered).Error; err != nil {
			return err
		}
	}
	return nil
}
