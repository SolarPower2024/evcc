package core

// Custom extension: a Marstek driven through the request of the Marstek-Steuerung (Omnibattery
// fork 2.0.1) instead of manual control and forced mode, chosen with the setting Ansteuerung
// (manual, the default, or request). evcc writes the request (normal, grid_charge, hold) and
// the grid charge power, the controller regulates itself; the limit is its sign of life as
// with BYD, see bydLimitRule. No manual control, no forced mode and no threshold raised for a
// hold. What evcc asked for is set back to normal and 0 on a change and when stopping.
// Why: wiki fork/peak-marstek-omnibattery.md, Ansteuerung über die Anforderung.

import (
	"fmt"
	"slices"
	"strings"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/db/settings"
)

const (
	marstekControlManual  = "manual"  // manual control and forced mode, see site_peak_omni.go
	marstekControlRequest = "request" // the request of the Marstek-Steuerung
)

// omniRequest is an option of the request select, as in evcc Peak Fronius
type omniRequest string

const (
	requestNormal     omniRequest = "normal"
	requestGridCharge omniRequest = "grid_charge"
	requestHold       omniRequest = "hold"
)

// omniRequests are the options the select has to offer
var omniRequests = []string{string(requestNormal), string(requestGridCharge), string(requestHold)}

// requestControl reports whether a Marstek is driven through the request. Called with
// s.mu held.
func (s *peakState) requestControl() bool {
	return s.batteryType == batteryTypeMarstek && s.marstekControl == marstekControlRequest
}

// signOfLife reports whether the limit is the sign of life of the controller: always for
// BYD, for a Marstek driven through the request. Called with s.mu held.
func (s *peakState) signOfLife() bool {
	return s.batteryType != batteryTypeMarstek || s.requestControl()
}

// chargeOutput is the entity the grid charge power is written to. Called with s.mu held.
func (s *peakState) chargeOutput() string {
	if s.requestControl() {
		return s.requestPowerEntity
	}

	return s.chargeEntity
}

// omniRequestMode reports whether a Marstek is driven through the request
func (site *Site) omniRequestMode() bool {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.requestControl()
}

// omniWantRequest is the request for this cycle: grid charging with a setpoint, a hold of
// evcc's battery mode, else normal
func (site *Site) omniWantRequest() (omniRequest, float64) {
	if charge, power := site.omniWant(); charge {
		return requestGridCharge, power
	}

	if m := site.GetBatteryMode(); m == api.BatteryHoldDischarge || m == api.BatteryHoldCharge {
		return requestHold, 0
	}

	return requestNormal, 0
}

// applyOmniRequest brings the request and the grid charge power to what evcc wants: for
// grid charging the power first, then the request, so it never runs with an old power;
// otherwise the request first, then the power 0. Each only if Home Assistant shows
// something else. Reports whether the request is in place; if not, the cycle writes no
// limit, see applyOmni. Called with s.out held, before the limit: a request left from
// before a restart is corrected before the sign of life lets it act.
func (site *Site) applyOmniRequest() bool {
	s := site.peak()

	req, power := site.omniWantRequest()

	s.mu.Lock()
	entity, out := s.requestEntity, s.chargeSet
	warn := req == requestGridCharge && entity == "" && !s.omniWarned
	s.omniWarned = entity == "" && (s.omniWarned || warn)
	s.mu.Unlock()

	if warn {
		site.log.WARN.Println("grid charge power: battery type Marstek needs the request entity for grid charging (Lastmanagement-Details → Peak Shaving)")
	}

	if entity == "" {
		return true
	}

	if req == requestGridCharge && !site.writeOutput("grid charge power", out, power) {
		return false
	}

	if !site.writeRequest(entity, req) {
		return false
	}

	// the power is only used with grid_charge, a failing 0 is tried again next cycle
	if req != requestGridCharge && out != nil {
		site.writeOutput("grid charge power", out, 0)
	}

	return true
}

// writeRequest selects the request unless the entity shows it, and reports whether it does
func (site *Site) writeRequest(entity string, req omniRequest) bool {
	conn, err := site.haConnection()
	if !site.logWrite("marstek connect", "connect", err) {
		return false
	}

	state, _, err := omniRead(conn, entity)
	if !site.logWrite("marstek request read", "read "+entity, err) {
		return false
	}

	if state != string(req) &&
		!site.logWrite("marstek request", "request "+string(req), conn.CallSelectService(entity, string(req))) {
		return false
	}

	s := site.peak()

	s.mu.Lock()
	changed := s.requestShown != string(req)
	s.requestShown = string(req)
	s.mu.Unlock()

	if changed {
		site.log.DEBUG.Printf("marstek: request %s", req)
	}

	return true
}

// releaseRequest sets the request back to normal and the grid charge power to 0 and reports
// whether both landed. An entity Home Assistant does not know (404) counts as released.
// Called with s.out held.
func (site *Site) releaseRequest() bool {
	s := site.peak()

	s.mu.Lock()
	entity, power := s.requestEntity, s.requestPowerEntity
	s.mu.Unlock()

	if entity != "" {
		conn, err := site.haConnection()
		if !site.logWrite("marstek connect", "connect", err) {
			return false
		}

		state, _, err := omniRead(conn, entity)
		switch {
		case notFound(err):
			site.log.WARN.Printf("marstek request: %s not found, nothing to hand back", entity)
		case !site.logWrite("marstek request read", "read "+entity, err):
			return false
		case state != string(requestNormal) &&
			!site.logWrite("marstek request", "request normal", conn.CallSelectService(entity, string(requestNormal))):
			return false
		}
	}

	if power != "" {
		set, err := site.numberSetter(power, false)
		if !site.logWrite("marstek connect", "connect", err) || !site.releaseOutput("grid charge power", set, 0) {
			return false
		}
	}

	s.mu.Lock()
	s.requestShown = ""
	s.mu.Unlock()

	return true
}

// restoreMarstekRequest restores the setting and the entities of the request
func (site *Site) restoreMarstekRequest() {
	s := site.peak()

	for key, v := range map[string]*string{
		keys.PeakShavingMarstekControl:     &s.marstekControl,
		keys.PeakShavingRequestEntity:      &s.requestEntity,
		keys.PeakShavingRequestPowerEntity: &s.requestPowerEntity,
	} {
		if val, err := settings.String(key); err == nil {
			s.mu.Lock()
			*v = val
			s.mu.Unlock()
		}
	}
}

// publishMarstekRequest publishes the setting and the entities of the request
func (site *Site) publishMarstekRequest() {
	site.publish(keys.PeakShavingMarstekControl, site.GetPeakShavingMarstekControl())
	site.publish(keys.PeakShavingRequestEntity, site.GetPeakShavingRequestEntity())
	site.publish(keys.PeakShavingRequestPowerEntity, site.GetPeakShavingRequestPowerEntity())
}

//
// api
//

// GetPeakShavingMarstekControl returns how a Marstek is driven, manual or request
func (site *Site) GetPeakShavingMarstekControl() string {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.marstekControl == marstekControlRequest {
		return marstekControlRequest
	}

	return marstekControlManual
}

// SetPeakShavingMarstekControl sets how a Marstek is driven. What evcc held the other way
// is handed back first: the manual control and a raised threshold, or the request.
func (site *Site) SetPeakShavingMarstekControl(control string) error {
	if control != marstekControlManual && control != marstekControlRequest {
		return fmt.Errorf("unknown marstek control: %s", control)
	}

	if site.GetPeakShavingMarstekControl() == control {
		return nil
	}

	s := site.peak()

	// handed back and swapped in one go, a cycle in between would write the old way
	s.out.Lock()

	released := true
	if site.omniType() {
		if control == marstekControlRequest {
			// both are tried, the one failing stays for the next attempt
			omni := site.releaseOmni()
			released = site.restoreOmniThreshold() && omni
		} else {
			released = site.releaseRequest()
		}
	}

	if !released {
		s.out.Unlock()
		return errHandBack
	}

	s.mu.Lock()
	s.marstekControl = control
	s.chargeSetpoint = 0
	s.mu.Unlock()

	err := site.rebuildChargeSetter()
	s.out.Unlock()

	site.log.DEBUG.Println("set peak shaving marstek control:", control)
	settings.SetString(keys.PeakShavingMarstekControl, control)
	site.publish(keys.PeakShavingMarstekControl, control)

	return err
}

// GetPeakShavingRequestEntity returns the select of the request
func (site *Site) GetPeakShavingRequestEntity() string {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.requestEntity
}

// SetPeakShavingRequestEntity sets the select of the request. It has to offer the options
// normal, grid_charge and hold. The previous one is set back to normal first.
func (site *Site) SetPeakShavingRequestEntity(entity string) error {
	if entity != "" {
		if !strings.HasPrefix(entity, "select.") && !strings.HasPrefix(entity, "input_select.") {
			return fmt.Errorf("must be a select or input_select entity: %s", entity)
		}

		conn, err := site.haConnection()
		if err != nil {
			return err
		}

		_, options, err := omniRead(conn, entity)
		if err != nil {
			return fmt.Errorf("%s: %w", entity, err)
		}
		for _, r := range omniRequests {
			if !slices.Contains(options, r) {
				return fmt.Errorf("%s has to offer the options %s, it offers %s", entity, strings.Join(omniRequests, ", "), strings.Join(options, ", "))
			}
		}
	}

	s := site.peak()

	s.mu.Lock()
	changed := s.requestEntity != entity
	s.mu.Unlock()

	if !changed {
		return nil
	}

	s.out.Lock()
	if site.omniRequestMode() && !site.releaseRequest() {
		s.out.Unlock()
		return errHandBack
	}
	s.mu.Lock()
	s.requestEntity = entity
	s.mu.Unlock()
	s.out.Unlock()

	site.log.DEBUG.Println("set peak shaving request entity:", entity)
	settings.SetString(keys.PeakShavingRequestEntity, entity)
	site.publish(keys.PeakShavingRequestEntity, entity)

	return nil
}

// GetPeakShavingRequestPowerEntity returns the number of the grid charge power of the request
func (site *Site) GetPeakShavingRequestPowerEntity() string {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.requestPowerEntity
}

// SetPeakShavingRequestPowerEntity sets the number of the grid charge power of the request.
// The previous one is set to 0 first.
func (site *Site) SetPeakShavingRequestPowerEntity(entity string) error {
	if entity != "" {
		if !strings.HasPrefix(entity, "number.") && !strings.HasPrefix(entity, "input_number.") {
			return fmt.Errorf("must be a number or input_number entity: %s", entity)
		}

		if _, err := site.haConnection(); err != nil {
			return err
		}
	}

	s := site.peak()

	s.mu.Lock()
	changed := s.requestPowerEntity != entity
	s.mu.Unlock()

	if !changed {
		return nil
	}

	s.out.Lock()
	if site.omniRequestMode() && !site.releaseRequest() {
		s.out.Unlock()
		return errHandBack
	}
	s.mu.Lock()
	previous := s.requestPowerEntity
	s.requestPowerEntity = entity
	s.chargeSetpoint = 0
	s.mu.Unlock()

	if err := site.rebuildChargeSetter(); err != nil {
		s.mu.Lock()
		s.requestPowerEntity = previous
		s.mu.Unlock()
		_ = site.rebuildChargeSetter()
		s.out.Unlock()

		return err
	}
	s.out.Unlock()

	site.log.DEBUG.Println("set peak shaving request power entity:", entity)
	settings.SetString(keys.PeakShavingRequestPowerEntity, entity)
	site.publish(keys.PeakShavingRequestPowerEntity, entity)

	return nil
}
