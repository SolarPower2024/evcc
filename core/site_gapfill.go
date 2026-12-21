package core

// Custom extension: fills the gap a restart leaves in the statistics, once, in
// the first cycle after every counter has written the catch-up slot (at most
// two slots after the start), see core/metrics/gap_fill_custom.go. A failure is
// logged and never disturbs the cycle. A setting, on by default.

import (
	"errors"
	"sync"
	"time"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/tariff"
	"github.com/evcc-io/evcc/util"
)

// gapFillBefore is how far before the start gaps are looked for, and gapFillAfter
// how far after it the catch-up slots lie
const (
	gapFillBefore = 7 * 24 * time.Hour
	gapFillAfter  = 30 * time.Minute
)

// gapFillState is the state of the gap fill after a restart
type gapFillState struct {
	mu      sync.Mutex
	auto    bool      // the setting
	started time.Time // the first cycle, memory only
	checked time.Time // start of the slot last checked, memory only
	done    bool      // memory only
	failed  int       // attempts that failed, memory only
}

// gapFillAttempts is how many quarter hours in a row a failing fill is tried
const gapFillAttempts = 3

// gapFill returns the gap fill state
func (site *Site) gapFill() *gapFillState {
	return &site.custom.gapFill
}

// restoreGapFill applies the persisted setting, on without one
func (site *Site) restoreGapFill() {
	s := site.gapFill()

	s.mu.Lock()
	s.auto = true
	if v, err := settings.Bool(keys.GapFillAuto); err == nil {
		s.auto = v
	} else if !errors.Is(err, settings.ErrNotFound) {
		site.log.WARN.Println("fill gaps after restart: setting unreadable, on:", err)
	}
	auto := s.auto
	s.mu.Unlock()

	site.publish(keys.GapFillAuto, auto)
}

// GetGapFillAuto returns whether the gap after a restart is filled
func (site *Site) GetGapFillAuto() bool {
	s := site.gapFill()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.auto
}

// SetGapFillAuto sets whether the gap after a restart is filled
func (site *Site) SetGapFillAuto(val bool) error {
	s := site.gapFill()

	s.mu.Lock()
	changed := s.auto != val
	s.auto = val
	s.mu.Unlock()

	if !changed {
		return nil
	}

	site.log.DEBUG.Println("set fill gaps after restart:", val)
	settings.SetBool(keys.GapFillAuto, val)
	site.publish(keys.GapFillAuto, val)

	return nil
}

// updateGapFill fills the gap of the restart once, called with the clock's time
// each cycle: when the first slot after the start is complete and every counter
// has written it, at the latest when the second one is
func (site *Site) updateGapFill(now time.Time) {
	s := site.gapFill()

	s.mu.Lock()
	if s.started.IsZero() {
		s.started = now
	}
	started, slot := s.started, now.Truncate(tariff.SlotDuration)
	first := started.Truncate(tariff.SlotDuration)

	// from the first complete slot; a run that failed waits for the next slot
	if s.done || slot.Equal(s.checked) || slot.Before(first.Add(tariff.SlotDuration)) {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	// waiting for a counter is checked again in the next cycle
	waiting := site.gapFillWaiting()
	if waiting && slot.Before(first.Add(2*tariff.SlotDuration)) {
		return
	}

	s.mu.Lock()
	s.checked = slot
	auto := s.auto
	if !auto {
		s.done = true
	}
	s.mu.Unlock()

	if !auto {
		return
	}

	if waiting {
		site.log.INFO.Println("fill statistics gaps: a counter has not written its first slot after the restart, its gap stays (Konfiguration → System → Debug → Lücken berechnen)")
	}

	n, err := metrics.FillGaps(started.Add(-gapFillBefore), started.Add(gapFillAfter))

	// done after success; a failure is tried again in the next slot, three times at most
	s.mu.Lock()
	if err == nil {
		s.done = true
	} else if s.failed++; s.failed >= gapFillAttempts {
		s.done = true
	}
	giveUp := err != nil && s.done
	s.mu.Unlock()

	if err != nil {
		if giveUp {
			site.log.WARN.Printf("fill statistics gaps after the restart failed, not tried again (Konfiguration → System → Debug → Lücken berechnen): %v", err)
		} else {
			site.log.INFO.Println("fill statistics gaps failed, tried again in the next slot:", err)
		}
		return
	}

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
