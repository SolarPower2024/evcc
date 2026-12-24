package core

// Custom extension: the optimizer's hold on a BYD battery. While the optimizer
// in automatic mode holds the battery (see site_optimizer_gate.go) and peak shaving is on,
// the soc threshold of the external peak shaving goes to its maximum, so it only discharges
// for a peak above the limit. The value before is kept, persisted, and written back when
// peak shaving is released. Without peak shaving the hold is evcc's battery mode.

import (
	"strconv"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/db/settings"
)

// omniHoldThreshold is the soc threshold written while the optimizer holds
const omniHoldThreshold = 100.0

// omniThreshold returns the soc threshold to write: the reserve, or the maximum while the
// optimizer holds. ok is false if reading the entity failed, the next cycle tries again.
// Called with s.out held.
func (site *Site) omniThreshold(reserve float64) (threshold float64, hold, ok bool) {
	// a Marstek holds with the battery mode, its script sets the request hold
	if !site.optimizerHolds() || site.omniType() {
		return reserve, false, true
	}

	s := site.peak()

	s.mu.Lock()
	raised, entity := s.holdSoc > 0, s.protSoc
	s.mu.Unlock()

	if !raised {
		conn, err := site.haConnection()
		if !site.logWrite("peak shaving connect", "connect", err) {
			return 0, true, false
		}

		_, state, err := numberState(conn, entity)
		// the name of the write: the threshold written after the hold ends the error, see peakStatus
		if !site.logWrite("peak shaving soc threshold", "read "+entity, err) {
			return 0, true, false
		}

		// nothing sensible to give back: the reserve, which every cycle writes
		before, err := strconv.ParseFloat(state, 64)
		if err != nil || before <= 0 {
			before = reserve
		}

		site.setHoldSoc(before)
		site.log.DEBUG.Printf("peak shaving soc threshold: optimizer holds, %.0f%% kept", before)
	}

	return omniHoldThreshold, true, true
}

// setHoldSoc keeps the threshold before the hold raised it, 0 = not raised
func (site *Site) setHoldSoc(soc float64) {
	s := site.peak()

	s.mu.Lock()
	changed := s.holdSoc != soc
	s.holdSoc = soc
	s.mu.Unlock()

	if changed {
		settings.SetFloat(keys.PeakShavingHoldSoc, soc)
		site.persistHeld()
	}
}

// restoreOmniThreshold writes back the threshold the optimizer's hold raised and
// reports whether nothing is left raised. Without the entity there is nothing to
// write to. Called with s.out held.
func (site *Site) restoreOmniThreshold() bool {
	s := site.peak()

	s.mu.Lock()
	before, entity := s.holdSoc, s.protSoc
	s.mu.Unlock()

	if before <= 0 {
		return true
	}

	set, _ := site.numberSetter(entity, true) // none without a connection either
	if set != nil && !site.writeOutput("peak shaving soc threshold", "%", set, before) {
		return false
	}

	site.setHoldSoc(0)

	return true
}
