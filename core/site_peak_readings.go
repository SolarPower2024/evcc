package core

// Custom extension: peak shaving and meter values evcc does not report as a failure: a grid
// meter without power (setPeakGridEnergy), a grid power that stands still while the battery
// moves, an unreadable battery power (setPeakMeterRead). All count as a meter outage: the
// cycle keeps the setpoint and after peak.MaxGap peakCheckMeters ends the reserve. The main
// circuit's meter has the grid meter to fall back on, see dropFrozenPeakCircuit.
// Why: wiki fork/peak-shaving.md, Messausfälle ohne Fehler.

import (
	"fmt"
	"math"
	"time"

	"github.com/evcc-io/evcc/core/peak"
)

// peakFrozenBatteryDelta is how far in W the battery power has to move while the grid
// power stands still for peak.MaxGap, to count the standstill as an outage
const peakFrozenBatteryDelta = 500.0

// Why the meter values of a cycle are not used
const (
	outageGridUnread    = "the grid meter delivered no power"
	outageGridFrozen    = "the grid power stands still while the battery power moves"
	outageBatteryUnread = "the battery power could not be read"
)

// peakReadings is what peak shaving knows about the meter values of the cycle
type peakReadings struct {
	gridUnread    bool         // the grid meter had no power this cycle, set by setPeakGridEnergy
	batteryFailed map[int]bool // by battery meter: its power could not be read, set by setPeakMeterRead

	grid standstill // of the grid power

	lost string // why the values were not used in the last cycle, empty = they were
}

// standstill is how long a power has had the same value and what the battery did meanwhile
type standstill struct {
	bits       uint64    // the power the standstill is counted for
	since      time.Time // it has had this value since
	batteryMin float64   // the range of the battery power since
	batteryMax float64
}

// frozen takes the power of a cycle and reports whether it is no reading: it has stood still
// for over peak.MaxGap while the battery power moved, by how much is returned as well
func (s *standstill) frozen(now time.Time, power, batteryPower float64) (moved float64, frozen bool) {
	if bits := math.Float64bits(power); s.since.IsZero() || bits != s.bits {
		*s = standstill{bits, now, batteryPower, batteryPower}
		return 0, false
	}

	s.batteryMin, s.batteryMax = min(s.batteryMin, batteryPower), max(s.batteryMax, batteryPower)
	moved = s.batteryMax - s.batteryMin

	return moved, now.Sub(s.since) > peak.MaxGap && moved > peakFrozenBatteryDelta
}

// outage returns why this cycle's meter values must not be used, empty if they can, and a
// detail for the log. Called with mu held.
func (s *peakState) outage(now time.Time, gridPower, batteryPower float64) (cause, detail string) {
	r := &s.read

	if r.gridUnread {
		return outageGridUnread, ""
	}

	for _, failed := range r.batteryFailed {
		if failed {
			return outageBatteryUnread, ""
		}
	}

	if moved, frozen := r.grid.frozen(now, gridPower, batteryPower); frozen {
		if s.updated.IsZero() || r.grid.since.Before(s.updated) {
			s.updated = r.grid.since
		}

		return outageGridFrozen, standstillDetail(gridPower, r.grid.since, moved)
	}

	return "", ""
}

// standstillDetail describes a standstill in the log
func standstillDetail(power float64, since time.Time, moved float64) string {
	return fmt.Sprintf(" (%.0fW since %s, the battery moved by %.0fW)", power, since.Format("15:04:05"), moved)
}

// peakReadingsOk checks the meter values of the cycle before peak shaving works with them.
// Without good values the cycle keeps the last setpoint and leaves the rest to
// peakCheckMeters. back reports that the values are back after an outage.
func (site *Site) peakReadingsOk(state siteState) (ok, back bool) {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.clock.Now()

	// peak shaving off or not set up: nothing to keep and nothing to report, the
	// window is metered as before
	if !s.enabled || !s.configured() {
		s.read.lost = ""
		s.updated = now
		return true, false
	}

	cause, detail := s.outage(now, state.gridPower, state.battery.Power)

	previous := s.read.lost
	s.read.lost = cause

	if cause == "" {
		s.updated = now
		return true, previous != ""
	}

	if cause != previous {
		site.log.WARN.Printf("peak shaving: %s%s, the setpoint stays as it is and the battery runs freely after %s without values", cause, detail, peak.MaxGap)
	}

	return false, false
}

// setPeakMeterRead takes the result of reading the power of a meter. Only the battery
// matters here: evcc leaves an unreadable power at 0 without a mark.
func (site *Site) setPeakMeterRead(key string, i int, err error) {
	if key != "battery" {
		return
	}

	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.read.batteryFailed == nil {
		s.read.batteryFailed = make(map[int]bool)
	}

	s.read.batteryFailed[i] = err != nil
}
