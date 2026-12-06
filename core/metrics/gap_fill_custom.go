package metrics

// Custom extension: fills the gap a downtime leaves in the statistics. After a
// restart evcc writes the energy of the whole downtime of a counter with an energy
// meter into its first slot (recovered, see collector.go) and leaves the slots
// before it empty. Here the energy of that catch-up slot is spread over the missing
// slots and the slot itself, and the home consumption of the gap is worked out from
// the balance, as the home has no meter reading and so no catch-up slot. It runs
// once after a restart (core/site_gapfill.go) and from Konfiguration → System →
// Debug for the past.
//
//  1. Gap: one or more missing slots of a counter directly before a slot with
//     recovered = slotRecovered, at most gapMaxDays long, with an existing slot
//     before it.
//  2. Spread per counter, draw and feed-in separately, by the shape of the day
//     before (the same counter 24 h earlier, measured or interpolated slots only;
//     a slot missing there takes the same slot of an earlier day, up to
//     gapRefDays further back, else 0). A gap longer than a day repeats the last
//     day before it. The sum stays exactly the energy of the catch-up slot.
//     Without any shape the energy is spread evenly, except for the production
//     (PV) and the grid: production and feed-in never come at night, so without
//     a shape (no day to take it from) the whole gap of such a counter, draw and
//     feed-in, is left out and its energy stays in the catch-up slot, and a shape
//     of only zeros keeps all of it there. The home of a gap left out stays empty.
//     The shape is the day before in fixed 24 h, after a clock change one hour off.
//  3. Home of a slot of the gap (not of a gap left out in 2), where every counter that had values in the days
//     before the gap has one in this slot and the home row is missing:
//     max(0, PV + draw + battery out - feed-in - battery in - loadpoints).
//  4. New slots are recovered like the catch-up slot: they show in the energy view
//     but count neither for the load profile nor for the monthly peak.
//
// Temperature, forecast, the home group, the peak counter and the EEG counters
// (virtual, shares of other counters) are not spread. A counter without an
// energy meter has no catch-up slot, its gap stays. The write goes through
// writeDays, which drops the rolled up days of the range, and writes only slots
// that are still missing, so a second run changes nothing.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/evcc-io/evcc/db"
	"gorm.io/gorm"
)

const (
	// gapMaxDays is the longest gap that is filled
	gapMaxDays = 7
	// gapMaxRange is the longest range of one call
	gapMaxRange = 366 * 24 * time.Hour
	// gapRefDays is how many days further back a missing slot of the shape is looked for
	gapRefDays = 7
	// gapBalanceDays is how many days before a gap a counter counts as one that has values
	gapBalanceDays = 2

	daySeconds = int64(24 * 60 * 60)
)

// gapMaxSlots is the longest gap that is filled, in slots
var gapMaxSlots = gapMaxDays * daySeconds / slotSeconds

// gapInternal are the groups that are no counters of the user's: not spread, not shown
var gapInternal = []string{Temperature, Forecast, Home, GridPeak}

// ErrGapRange is returned for a range that cannot be taken
var ErrGapRange = errors.New("invalid range")

// ErrGapChanged is returned when a slot of a gap was written between plan and write
var ErrGapChanged = errors.New("statistics changed meanwhile, try again")

// GapEnergy is the energy of a group spread over a gap, in kWh
type GapEnergy struct {
	Group        string  `json:"group"`
	Energy       float64 `json:"energy"`
	ReturnEnergy float64 `json:"returnEnergy"`
}

// Gap is a gap of the statistics: Slots missing slots from Start on, up to the
// catch-up slot
type Gap struct {
	Start  time.Time   `json:"start"`
	Slots  int         `json:"slots"`
	Groups []GapEnergy `json:"groups"`
}

// gapFound is the gap of one counter before its catch-up slot
type gapFound struct {
	meter     int
	group     string
	slots     int   // missing slots
	start     int64 // first missing slot
	recovered int64 // the catch-up slot
	energy    float64
	returnE   float64 // the catch-up slot's energy to spread
}

// gapPart is the gap of one counter with the energy of each slot, the catch-up
// slot last
type gapPart struct {
	gapFound
	energy, returnE []float64
}

// gapHome is the home consumption of one slot of a gap
type gapHome struct {
	ts     int64
	meter  int
	energy float64
}

// gapPlan is what a run writes
type gapPlan struct {
	parts   []gapPart
	home    []gapHome
	gaps    []Gap
	skipped map[int64]bool // slots of the gaps left out, the catch-up slot included
}

// gapRange checks the range of the gap functions
func gapRange(from, to time.Time) error {
	if from.IsZero() || to.IsZero() {
		return fmt.Errorf("%w: missing from/to", ErrGapRange)
	}
	if !to.After(from) {
		return fmt.Errorf("%w: 'to' must be after 'from'", ErrGapRange)
	}
	if to.Sub(from) > gapMaxRange {
		return fmt.Errorf("%w: at most 366 days", ErrGapRange)
	}
	return nil
}

// gapRow is a stored slot of a group
type gapRow struct {
	Meter        int
	Group        string
	Ts           int64
	Energy       float64
	ReturnEnergy float64
}

// findGaps returns the gaps before the catch-up slots in [from,to), oldest first
func findGaps(from, to time.Time) ([]gapFound, error) {
	// the slot before each one in a single pass; a gap longer than gapMaxSlots has none
	// in the window and is left out
	window := from.Unix() - (gapMaxSlots+1)*slotSeconds

	var recovered []struct {
		Meter        int
		Group        string
		Ts           int64
		Energy       float64
		ReturnEnergy float64
		Prev         *int64
	}
	if err := db.Instance.Raw(`
		SELECT meter, "group", ts, energy, return_energy, prev FROM (
			SELECT m.meter AS meter, e."group" AS "group", m.ts AS ts,
				COALESCE(m.energy, 0) AS energy, COALESCE(m.return_energy, 0) AS return_energy,
				COALESCE(m.recovered, 0) AS recovered,
				LAG(m.ts) OVER (PARTITION BY m.meter ORDER BY m.ts) AS prev
			FROM meters m JOIN entities e ON e.id = m.meter
			WHERE m.ts >= ? AND m.ts < ? AND e."group" NOT IN ?
				AND NOT (e."group" = ? AND e.name IN ?)
		) WHERE ts >= ? AND recovered = ?
		ORDER BY ts, meter`,
		window, to.Unix(), gapInternal, Meter, []string{FeedInEeg, ImportEeg},
		from.Unix(), slotRecovered).Scan(&recovered).Error; err != nil {
		return nil, err
	}

	var res []gapFound
	for _, r := range recovered {
		// without a slot before there is no start, a slot not on the grid is no downtime
		if r.Prev == nil || (r.Ts-*r.Prev)%slotSeconds != 0 {
			continue
		}

		if n := (r.Ts-*r.Prev)/slotSeconds - 1; n > 0 && n <= gapMaxSlots {
			res = append(res, gapFound{
				meter: r.Meter, group: r.Group, slots: int(n),
				start: *r.Prev + slotSeconds, recovered: r.Ts,
				energy: r.Energy, returnE: r.ReturnEnergy,
			})
		}
	}

	return res, nil
}

// spreadGap spreads the energy over the slots by the weights, evenly where they are
// missing (nil) or all 0. For energy that only comes by day (shaped) it stays in the
// catch-up slot, the last one, instead of an even spread. The catch-up slot takes
// the remainder, so the sum is exactly the energy.
func spreadGap(energy float64, weights []float64, n int, shaped bool) []float64 {
	var sum float64
	for _, w := range weights {
		sum += w
	}

	res := make([]float64, n)
	rest := energy
	if sum > 0 || !shaped {
		for i := range n - 1 {
			if sum > 0 {
				res[i] = energy * weights[i] / sum
			} else {
				res[i] = energy / float64(n)
			}
			rest -= res[i]
		}
	}
	res[n-1] = rest

	return res
}

// gapWeights returns the shape of the days before a gap for one direction, one
// weight per slot of the gap and the catch-up slot: the value of the same counter
// 24 h earlier, for the slots after a day the last day before the gap. A slot that
// is missing or holds catch-up energy there takes the same slot of an earlier day
// (up to gapRefDays), else 0. nil when none of the slots has a value.
func gapWeights(g gapFound, ref map[int64]meter, direction func(meter) float64) []float64 {
	res := make([]float64, g.slots+1)
	found := false
	for i := range res {
		offset := int64(i) * slotSeconds
		for d := offset/daySeconds + 1; d <= offset/daySeconds+1+gapRefDays; d++ {
			if m, ok := ref[g.start+offset-d*daySeconds]; ok && m.Recovered != slotRecovered {
				res[i], found = max(0, direction(m)), true
				break
			}
		}
	}
	if !found {
		return nil
	}
	return res
}

// gapRefs reads the slots a gap takes its shape from
func gapRefs(g gapFound) (map[int64]meter, error) {
	days := int64(g.slots)*slotSeconds/daySeconds + 1 + gapRefDays

	var rows []meter
	if err := db.Instance.Raw(`
		SELECT meter, ts, COALESCE(energy, 0) AS energy, COALESCE(return_energy, 0) AS return_energy, COALESCE(recovered, 0) AS recovered
		FROM meters WHERE meter = ? AND ts >= ? AND ts < ?`,
		g.meter, g.start-days*daySeconds, g.start).Scan(&rows).Error; err != nil {
		return nil, err
	}

	res := make(map[int64]meter, len(rows))
	for _, r := range rows {
		res[r.Timestamp] = r
	}
	return res, nil
}

// planGapFill finds the gaps before the catch-up slots in [from,to) and works out
// what is written. Nothing is written.
func planGapFill(from, to time.Time) (gapPlan, error) {
	var plan gapPlan

	found, err := findGaps(from, to)
	if err != nil {
		return plan, err
	}

	for _, g := range found {
		ref, err := gapRefs(g)
		if err != nil {
			return plan, err
		}

		we := gapWeights(g, ref, func(m meter) float64 { return m.Energy })
		wr := gapWeights(g, ref, func(m meter) float64 { return m.ReturnEnergy })

		// production and feed-in never come at night: without a day to take the shape
		// from nothing is made up, the energy stays in the catch-up slot
		if we == nil && (g.group == PV || g.group == Grid) {
			// the balance of these slots misses this counter's share: no home either
			if plan.skipped == nil {
				plan.skipped = make(map[int64]bool)
			}
			for i := range g.slots + 1 {
				plan.skipped[g.start+int64(i)*slotSeconds] = true
			}
			continue
		}

		n := g.slots + 1
		plan.parts = append(plan.parts, gapPart{
			gapFound: g,
			energy:   spreadGap(g.energy, we, n, g.group == PV),
			returnE:  spreadGap(g.returnE, wr, n, g.group == PV || g.group == Grid),
		})
	}

	if err := plan.homeFromBalance(); err != nil {
		return plan, err
	}

	plan.summarize()

	return plan, nil
}

// slotBalance is the energy of the groups in a slot
type slotBalance struct {
	hasHome, hasGrid, hasPV                bool
	pv, gridIn, gridOut, batIn, batOut, lp float64
	have                                   map[int]bool // the counters with a value
}

func (b *slotBalance) add(group string, energy, returnEnergy float64) {
	switch group {
	case Home:
		b.hasHome = true
	case Grid:
		b.hasGrid, b.gridIn, b.gridOut = true, b.gridIn+energy, b.gridOut+returnEnergy
	case PV:
		b.hasPV, b.pv = true, b.pv+energy
	case Battery:
		b.batIn, b.batOut = b.batIn+energy, b.batOut+returnEnergy
	case Loadpoint:
		b.lp += energy
	}
}

// complete reports whether all counters have a value in the slot
func (b slotBalance) complete(required []int) bool {
	for _, id := range required {
		if !b.have[id] {
			return false
		}
	}
	return true
}

// home is the home consumption of the slot
func (b slotBalance) home() float64 {
	return max(0, b.pv+b.gridIn+b.batOut-b.gridOut-b.batIn-b.lp)
}

// homeFromBalance works out the home consumption of the slots of the gaps that have
// none from the energy of the other groups after the spread
func (p *gapPlan) homeFromBalance() error {
	if len(p.parts) == 0 {
		return nil
	}

	var homes []entity
	if err := db.Instance.Where(`"group" = ?`, Home).Order("id").Limit(1).Find(&homes).Error; err != nil {
		return err
	}
	if len(homes) == 0 {
		return nil
	}

	// the slots of the gaps with the catch-up slots, and the range they span
	slots := make(map[int64]bool)
	lo, hi := p.parts[0].start, p.parts[0].recovered
	for _, part := range p.parts {
		lo, hi = min(lo, part.start), max(hi, part.recovered)
		for i := range part.slots + 1 {
			slots[part.start+int64(i)*slotSeconds] = true
		}
	}

	// the counters that had values in the days before the gaps: all need one in a slot
	var required []int
	if err := db.Instance.Raw(`
		SELECT DISTINCT m.meter FROM meters m JOIN entities e ON e.id = m.meter
		WHERE m.ts >= ? AND m.ts < ? AND e."group" IN ?`,
		lo-gapBalanceDays*daySeconds, lo, []string{Grid, PV, Battery, Loadpoint}).Scan(&required).Error; err != nil {
		return err
	}

	var rows []gapRow
	if err := db.Instance.Raw(`
		SELECT m.meter AS meter, e."group" AS "group", m.ts AS ts,
			COALESCE(m.energy, 0) AS energy, COALESCE(m.return_energy, 0) AS return_energy
		FROM meters m JOIN entities e ON e.id = m.meter
		WHERE m.ts >= ? AND m.ts <= ? AND e."group" IN ?`,
		lo, hi, []string{Grid, PV, Battery, Loadpoint, Home}).Scan(&rows).Error; err != nil {
		return err
	}

	type cell struct {
		group  string
		ts     int64
		e, ret float64
	}
	cells := make(map[[2]int64]cell, len(rows))
	for _, r := range rows {
		cells[[2]int64{int64(r.Meter), r.Ts}] = cell{r.Group, r.Ts, r.Energy, r.ReturnEnergy}
	}
	// the spread replaces the stored catch-up slot and adds the missing slots
	for _, part := range p.parts {
		for i := range part.slots + 1 {
			ts := part.start + int64(i)*slotSeconds
			cells[[2]int64{int64(part.meter), ts}] = cell{part.group, ts, part.energy[i], part.returnE[i]}
		}
	}

	bal := make(map[int64]*slotBalance)
	for key, c := range cells {
		if !slots[c.ts] {
			continue
		}
		b := bal[c.ts]
		if b == nil {
			b = &slotBalance{have: make(map[int]bool)}
			bal[c.ts] = b
		}
		b.add(c.group, c.e, c.ret)
		b.have[int(key[0])] = true
	}

	tss := make([]int64, 0, len(bal))
	for ts := range bal {
		tss = append(tss, ts)
	}
	slices.Sort(tss)

	for _, ts := range tss {
		if b := bal[ts]; !p.skipped[ts] && !b.hasHome && b.hasGrid && b.hasPV && b.complete(required) {
			p.home = append(p.home, gapHome{ts: ts, meter: homes[0].Id, energy: b.home()})
		}
	}

	return nil
}

// summarize lists the gaps with the energy of each group: one per catch-up slot,
// from the earliest start of its counters
func (p *gapPlan) summarize() {
	idx := make(map[int64]int)
	end := make(map[int]int64)

	for _, part := range p.parts {
		i, ok := idx[part.recovered]
		if !ok {
			i = len(p.gaps)
			idx[part.recovered] = i
			end[i] = part.recovered
			p.gaps = append(p.gaps, Gap{Start: time.Unix(part.start, 0), Slots: part.slots})
		}
		if g := &p.gaps[i]; part.start < g.Start.Unix() {
			g.Start, g.Slots = time.Unix(part.start, 0), int((part.recovered-part.start)/slotSeconds)
		}

		var e, re float64
		for j := range part.energy {
			e += part.energy[j]
			re += part.returnE[j]
		}
		p.gaps[i].addGroup(part.group, e, re)
	}

	// the home belongs to the gap of the next catch-up slot at or after its slot
	for _, h := range p.home {
		best := -1
		for i, g := range p.gaps {
			if h.ts >= g.Start.Unix() && h.ts <= end[i] && (best < 0 || end[i] < end[best]) {
				best = i
			}
		}
		if best >= 0 {
			p.gaps[best].addGroup(Home, h.energy, 0)
		}
	}

	slices.SortFunc(p.gaps, func(a, b Gap) int { return a.Start.Compare(b.Start) })
	for i := range p.gaps {
		slices.SortFunc(p.gaps[i].Groups, func(a, b GapEnergy) int { return strings.Compare(a.Group, b.Group) })
	}
}

func (g *Gap) addGroup(group string, energy, returnEnergy float64) {
	for i := range g.Groups {
		if g.Groups[i].Group == group {
			g.Groups[i].Energy += energy
			g.Groups[i].ReturnEnergy += returnEnergy
			return
		}
	}
	g.Groups = append(g.Groups, GapEnergy{group, energy, returnEnergy})
}

// GapFillSummary returns the gaps before the catch-up slots in [from,to) with the
// energy spread over each. Nothing changes.
func GapFillSummary(from, to time.Time) ([]Gap, error) {
	if err := gapRange(from, to); err != nil {
		return nil, err
	}

	plan, err := planGapFill(from, to)
	if err != nil {
		return nil, err
	}
	if plan.gaps == nil {
		return []Gap{}, nil
	}
	return plan.gaps, nil
}

// FillGaps fills the gaps before the catch-up slots in [from,to). It returns the
// number of slots written.
func FillGaps(from, to time.Time) (int64, error) {
	if err := gapRange(from, to); err != nil {
		return 0, err
	}

	plan, err := planGapFill(from, to)
	if err != nil {
		return 0, err
	}
	return plan.apply()
}

// apply writes the plan in one transaction. Only slots still missing are written,
// the catch-up slot only while it is one.
func (p gapPlan) apply() (int64, error) {
	if len(p.parts) == 0 {
		return 0, nil
	}

	lo, hi := p.parts[0].start, p.parts[0].recovered
	for _, part := range p.parts {
		lo, hi = min(lo, part.start), max(hi, part.recovered)
	}

	var written int64
	err := writeDays(time.Unix(lo, 0), time.Unix(hi+slotSeconds, 0), func(tx *gorm.DB) error {
		written = 0

		insert := func(meter int, ts int64, energy, returnEnergy float64) error {
			res := tx.Exec(`INSERT OR IGNORE INTO meters (meter, ts, energy, return_energy, recovered) VALUES (?, ?, ?, ?, ?)`,
				meter, ts, energy, returnEnergy, slotRecovered)
			written += res.RowsAffected
			return res.Error
		}

		for _, part := range p.parts {
			for i := range part.slots {
				ts := part.start + int64(i)*slotSeconds
				before := written
				if err := insert(part.meter, ts, part.energy[i], part.returnE[i]); err != nil {
					return err
				}
				// written since the plan: its share would go missing from the catch-up slot
				if written == before {
					return fmt.Errorf("%w: meter %d, slot %s", ErrGapChanged, part.meter, time.Unix(ts, 0).Format(time.RFC3339))
				}
			}

			if err := tx.Exec(`UPDATE meters SET energy = ?, return_energy = ? WHERE meter = ? AND ts = ? AND recovered = ?`,
				part.energy[part.slots], part.returnE[part.slots], part.meter, part.recovered, slotRecovered).Error; err != nil {
				return err
			}
		}

		for _, h := range p.home {
			if err := insert(h.meter, h.ts, h.energy, 0); err != nil {
				return err
			}
		}

		return nil
	})

	return written, err
}
