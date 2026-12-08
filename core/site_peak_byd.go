package core

// Custom extension: peak shaving with a BYD battery behind a Fronius inverter, regulated
// by the Home Assistant integration evcc Peak Fronius. evcc is its input (soc threshold,
// limit, switch, see site_peak_ext.go); the battery mode stays evcc's standard.
// The limit is also evcc's sign of life, written at least once per quarter hour and never
// below minBydLimit. What evcc held is handed back, see releasePeak.
// Why: wiki fork/peak-shaving.md, Regelung.

import "github.com/evcc-io/evcc/core/peak"

// bydHysteresis is the fixed soc band in % above the threshold in which the integration
// keeps holding the battery back; evcc's reserve state uses the same band.
const bydHysteresis = peak.DefaultHysteresis

// bydLimitRule returns what the limit written to the integration has to fulfil: at least
// minBydLimit, and written again when the entity shows 0 or when it is due this quarter hour.
// A Marstek driven through the request takes the limit as sign of life too, its floor is
// the entity's minimum, see site_peak_request.go.
func (site *Site) bydLimitRule() (floor float64, byd, due bool) {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.signOfLife() {
		return 0, false, false
	}

	if s.batteryType == batteryTypeMarstek {
		floor = 0
	} else {
		floor = minBydLimit
	}

	return floor, true, s.bydWritten.Before(s.clock.Now().Truncate(peak.Window))
}

// setBydWritten records that the limit was written to the integration just now
func (site *Site) setBydWritten() {
	s := site.peak()

	s.mu.Lock()
	s.bydWritten = s.clock.Now()
	s.mu.Unlock()
}

// peakRuns reports whether peak shaving runs: on, set up and with a battery
func (site *Site) peakRuns() bool {
	s := site.peak()

	s.mu.Lock()
	run := s.enabled && s.configured()
	s.mu.Unlock()

	return run && site.batteryConfigured()
}
