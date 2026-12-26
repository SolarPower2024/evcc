package core

// Custom extension: fills the gap a restart leaves in the statistics, once, in
// the first cycle after every counter has written the catch-up slot (at most
// two slots after the start), see core/metrics/gap_fill_custom.go. A counter that
// comes later gets its gap filled in a second run. A failure is logged and never
// disturbs the cycle; what it leaves open is filled after the next restart, as long
// as it is within gapFillBefore.

import (
	"time"

	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/tariff"
	"github.com/evcc-io/evcc/util"
)

// gapFillBefore is how far before the start gaps are looked for
const gapFillBefore = 7 * 24 * time.Hour

// gapFillState is the state of the gap fill after a restart, memory only and used
// by the cycle alone
type gapFillState struct {
	started time.Time // the first cycle
	checked time.Time // start of the slot last checked
	partial bool      // ran without a counter that has not written yet
	done    bool
	failed  int // attempts that failed
}

// gapFillAttempts is how many quarter hours in a row a failing fill is tried
const gapFillAttempts = 3

// gapFill returns the gap fill state
func (site *Site) gapFill() *gapFillState {
	return &site.custom.gapFill
}

// updateGapFill fills the gap of the restart once, called with the clock's time
// each cycle: when the first slot after the start is complete and every counter
// has written it, at the latest when the second one is; then once more when the last
// counter has
func (site *Site) updateGapFill(now time.Time) {
	s := site.gapFill()

	if s.started.IsZero() {
		s.started = now
	}
	slot, first := now.Truncate(tariff.SlotDuration), s.started.Truncate(tariff.SlotDuration)

	// from the first complete slot; a run that failed waits for the next slot
	if s.done || slot.Equal(s.checked) || slot.Before(first.Add(tariff.SlotDuration)) {
		return
	}

	// waiting for a counter is checked again in the next cycle
	waiting := site.gapFillWaiting()
	if waiting && (s.partial || slot.Before(first.Add(2*tariff.SlotDuration))) {
		return
	}

	s.checked = slot

	if waiting {
		site.log.INFO.Println("fill statistics gaps: a counter has not written its first slot after the restart, its gap is filled once it has")
	}

	n, err := metrics.FillGaps(s.started.Add(-gapFillBefore), now)

	// done after success; a failure is tried again in the next slot, three times at most
	if err != nil {
		if s.failed++; s.failed >= gapFillAttempts {
			s.done = true
			site.log.WARN.Println("fill statistics gaps after the restart failed, tried again by a restart within 7 days:", err)
		} else {
			site.log.INFO.Println("fill statistics gaps failed, tried again in the next slot:", err)
		}
		return
	}
	s.partial, s.done = waiting, !waiting

	if n == 0 {
		site.log.DEBUG.Println("fill statistics gaps: nothing to fill after the restart")
		return
	}

	site.log.INFO.Printf("statistics gap after the restart filled: %d slots", n)
	util.ResetCached()
}

// gapFillWaiting reports whether a counter has not written its catch-up slot yet
func (site *Site) gapFillWaiting() bool {
	for _, c := range site.collectors {
		if c.Recovering() {
			return true
		}
	}

	// the EEG counters follow their parents, see metrics/gap_fill_eeg_custom.go
	for _, s := range []*feedInEegState{site.eeg(), site.importEeg()} {
		s.mu.Lock()
		c := s.collector
		s.mu.Unlock()
		if c != nil && c.Recovering() {
			return true
		}
	}
	return false
}
