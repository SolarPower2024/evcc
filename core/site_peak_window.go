package core

// Custom extension: who measures the 15 minute window of the external peak control.
//
// By default (evcc) evcc measures the window and writes the grid power allowed for
// the rest of it as the limit, see applyOmniProtection. The controller in Home
// Assistant can measure the window itself instead (ha): Omnibattery 2.0 with its
// switch "Peak-Limit als 15-Min-Mittel" on the real grid meter, evcc Peak Fronius
// with its switch "15-min-Fenster selbst rechnen". Then evcc writes the peak limit
// as is; writing the allowed power as well would count the window twice. Inside,
// evcc keeps its window for everything else (grid charging, the optimizer's gate,
// the month's peak, statistics and display).
//
// Optionally evcc sets the window switch in Home Assistant to match: on with ha,
// off with evcc. Whenever that switch is set and does not show what the setting
// wants, evcc writes the peak limit: it is right with the window in Home Assistant
// and stricter than needed, never looser, without it.

import (
	"fmt"
	"strings"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util/homeassistant"
)

const (
	peakWindowEvcc = "evcc" // evcc measures the window, the default
	peakWindowHA   = "ha"   // the controller in Home Assistant measures it

	// the name of the window switch in the log and in the failed writes, see
	// peakStorageWrites
	peakWindowSwitchName = "peak window switch"
)

// peakWindowHAOn reports whether the window is measured in Home Assistant. Called
// with s.mu held.
func (s *peakState) peakWindowHAOn() bool {
	return s.windowSource == peakWindowHA
}

// extLimit returns the limit to write to the controller and why, see
// omniLimitBasis: the peak limit with the window in Home Assistant, else the power
// allowed for the rest of the running window (running) or the peak limit without
// one. The window switch, if set, is brought to the setting first; while it does
// not show it the peak limit is written.
func (site *Site) extLimit(conn *homeassistant.Connection, peakLimit, allowed float64, running bool) (float64, string) {
	s := site.peak()

	s.mu.Lock()
	ha, sw := s.peakWindowHAOn(), s.windowSwitch
	s.mu.Unlock()

	if sw != "" && !site.syncWindowSwitch(conn, sw, ha) {
		return peakLimit, omniLimitBasis(limitBasisSwitch, peakLimit)
	}

	switch {
	case ha:
		return peakLimit, omniLimitBasis(limitBasisHA, peakLimit)
	case running:
		return allowed, omniLimitBasis(limitBasisWindow, peakLimit)
	default:
		return peakLimit, omniLimitBasis(limitBasisNoWindow, peakLimit)
	}
}

// syncWindowSwitch turns the window switch in Home Assistant on (on) or off, only
// when it shows something else, and reports whether it shows that afterwards: read
// again after the call, a switch that answers the call but stays (a template, an
// automation turning it back) must not count as set
func (site *Site) syncWindowSwitch(conn *homeassistant.Connection, sw string, on bool) bool {
	want := "off"
	if on {
		want = "on"
	}

	state, _, err := omniRead(conn, sw)
	if !site.logWrite(peakWindowSwitchName, "read "+sw, err) {
		return false
	}

	if strings.EqualFold(state, want) {
		return true
	}

	if !site.logWrite(peakWindowSwitchName, "switch "+want, conn.CallSwitchService(sw, on)) {
		return false
	}

	site.log.DEBUG.Printf("%s: %s", peakWindowSwitchName, want)

	state, _, err = omniRead(conn, sw)
	if !site.logWrite(peakWindowSwitchName, "read "+sw, err) {
		return false
	}

	return strings.EqualFold(state, want)
}

// limitBasis says why the limit written to the controller is what it is
type limitBasis int

const (
	limitBasisWindow   limitBasis = iota // allowed for the rest of evcc's window
	limitBasisNoWindow                   // no running window, e.g. without meter values
	limitBasisHA                         // the controller measures the window itself
	limitBasisSwitch                     // the window switch does not show the setting
)

// omniLimitBasis explains in the log the limit written to the controller, which
// differs from the peak limit set: within evcc's window it is the grid power still
// allowed for the rest of it, so it is above the peak limit while less than the
// budget was drawn and below it after a surplus draw.
func omniLimitBasis(basis limitBasis, peakLimit float64) string {
	switch basis {
	case limitBasisWindow:
		return fmt.Sprintf("allowed for the rest of the 15 min window, peak limit %.0fW", peakLimit)
	case limitBasisHA:
		return fmt.Sprintf("15 min window in Home Assistant, peak limit %.0fW", peakLimit)
	case limitBasisSwitch:
		return fmt.Sprintf("window switch not as set, peak limit %.0fW", peakLimit)
	default:
		return fmt.Sprintf("no window, peak limit %.0fW", peakLimit)
	}
}

// publishPeakWindow publishes who measures the window and the switch
func (site *Site) publishPeakWindow() {
	site.publish(keys.PeakShavingWindowSource, site.GetPeakShavingWindowSource())
	site.publish(keys.PeakShavingWindowSwitch, site.GetPeakShavingWindowSwitch())
}

// restorePeakWindow restores who measures the window and the switch
func (site *Site) restorePeakWindow() {
	s := site.peak()

	if v, err := settings.String(keys.PeakShavingWindowSource); err == nil {
		s.mu.Lock()
		s.windowSource = v
		s.mu.Unlock()
	}
	if v, err := settings.String(keys.PeakShavingWindowSwitch); err == nil {
		s.mu.Lock()
		s.windowSwitch = v
		s.mu.Unlock()
	}
}

//
// api
//

// GetPeakShavingWindowSource returns who measures the 15 minute window, evcc or ha
func (site *Site) GetPeakShavingWindowSource() string {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.peakWindowHAOn() {
		return peakWindowHA
	}

	return peakWindowEvcc
}

// SetPeakShavingWindowSource sets who measures the 15 minute window: with evcc the
// limit written is the allowed power of evcc's window, with ha the peak limit.
// Taken by the next cycle.
func (site *Site) SetPeakShavingWindowSource(source string) error {
	if source != peakWindowEvcc && source != peakWindowHA {
		return fmt.Errorf("unknown window source: %s", source)
	}

	s := site.peak()

	s.mu.Lock()
	s.windowSource = source
	s.mu.Unlock()

	site.log.DEBUG.Println("set peak shaving window source:", source)
	settings.SetString(keys.PeakShavingWindowSource, source)
	site.publish(keys.PeakShavingWindowSource, source)

	return nil
}

// GetPeakShavingWindowSwitch returns the window switch in Home Assistant
func (site *Site) GetPeakShavingWindowSwitch() string {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.windowSwitch
}

// SetPeakShavingWindowSwitch sets the window switch in Home Assistant, empty = none.
// evcc sets it to the window source from the next cycle on; a switch removed stays
// as it is.
func (site *Site) SetPeakShavingWindowSwitch(entity string) error {
	if entity != "" && !strings.HasPrefix(entity, "switch.") && !strings.HasPrefix(entity, "input_boolean.") {
		return fmt.Errorf("must be a switch or input_boolean entity: %s", entity)
	}

	s := site.peak()

	s.mu.Lock()
	// evcc would turn it off and on again in every cycle
	if entity != "" && (entity == s.protSwitch || entity == s.manualEntity) {
		s.mu.Unlock()
		return fmt.Errorf("must not be the peak shaving or manual control switch: %s", entity)
	}
	s.windowSwitch = entity
	s.mu.Unlock()

	site.log.DEBUG.Println("set peak shaving window switch:", entity)
	settings.SetString(keys.PeakShavingWindowSwitch, entity)
	site.publish(keys.PeakShavingWindowSwitch, entity)

	return nil
}
