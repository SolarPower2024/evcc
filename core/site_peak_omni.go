package core

// Custom extension: peak shaving and grid charging with a Marstek battery behind the Home
// Assistant integration Omnibattery. At the end of each cycle (applyOmni) evcc writes the
// request with the grid charge power (applyOmniRequest, see site_peak_request.go) and then
// drives Omnibattery's own capacity protection: reserve as threshold, allowed power as
// limit, switch on (applyOmniProtection).
// BYD works the same way via site_peak_byd.go, the shared part is in site_peak_ext.go.
// Why: wiki fork/peak-marstek-omnibattery.md.

import (
	"fmt"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/db/settings"
)

const (
	batteryTypeBYD     = "byd"
	batteryTypeMarstek = "marstek"
)

// minOmniProtSoc is the lowest threshold the soc threshold entity of Omnibattery
// takes
const minOmniProtSoc = 20.0

// omniType reports whether the battery type is Marstek, set up or not: it is driven
// through the request, see site_peak_request.go
func (site *Site) omniType() bool {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.batteryType == batteryTypeMarstek
}

// effectiveReserve is the reserve peak shaving works with: for Marstek at least Omnibattery's
// lowest soc threshold, for BYD the value as set. Called with s.mu held.
func (s *peakState) effectiveReserve() float64 {
	if s.batteryType == batteryTypeMarstek {
		return max(minOmniProtSoc, s.reserve)
	}

	return s.reserve
}

// omniWant returns whether evcc grid charges the battery and with which power.
// Peak shaving is not part of it: that is Omnibattery's own, see
// applyOmniProtection.
func (site *Site) omniWant() (charge bool, power float64) {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.chargeSetpoint > 0 && s.chargeSet != nil {
		return true, s.chargeSetpoint
	}

	return false, 0
}

// applyOmni brings the external controller to what evcc wants: Omnibattery
// (the request, then peak shaving) or the integration for BYD
// (peak shaving)
func (site *Site) applyOmni() {
	s := site.peak()

	// against a swap of the outputs and a second apply
	s.out.Lock()
	defer s.out.Unlock()

	if site.peakStopped() {
		return
	}

	// the limit is the sign of life: not written while the request is not in place,
	// the controller lets go without it rather than keep an old grid_charge
	if site.omniType() && !site.applyOmniRequest() {
		return
	}
	site.applyOmniProtection()
}

func (site *Site) publishOmniSettings() {
	s := site.peak()

	s.mu.Lock()
	typ := s.batteryType
	protSwitch, protLimit, protSoc := s.protSwitch, s.protLimit, s.protSoc
	s.mu.Unlock()

	if typ == "" {
		typ = batteryTypeBYD
	}

	site.publish(keys.PeakShavingBatteryType, typ)
	site.publish(keys.PeakShavingProtSwitch, protSwitch)
	site.publish(keys.PeakShavingProtLimit, protLimit)
	site.publish(keys.PeakShavingProtSoc, protSoc)
	site.publishMarstekRequest()
	site.publishPeakWindow()
}

//
// api
//

// GetPeakShavingBatteryType returns the battery type, byd or marstek
func (site *Site) GetPeakShavingBatteryType() string {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.batteryType == "" {
		return batteryTypeBYD
	}

	return s.batteryType
}

// SetPeakShavingBatteryType sets the battery type (marstek or byd). What evcc held with the
// previous type is handed back first.
func (site *Site) SetPeakShavingBatteryType(typ string) error {
	if typ != batteryTypeBYD && typ != batteryTypeMarstek {
		return fmt.Errorf("unknown battery type: %s", typ)
	}

	if site.GetPeakShavingBatteryType() == typ {
		return nil
	}

	s := site.peak()

	// running peak shaving would otherwise stay on without writing anything
	if site.GetPeakShaving() && site.protMissing() {
		return errProtMissing
	}

	// handed back and swapped in one go, a cycle in between would write for the
	// previous type
	s.out.Lock()

	s.mu.Lock()
	previous := s.batteryType
	s.mu.Unlock()

	// both are tried, the one failing stays for the next attempt
	req := previous != batteryTypeMarstek || site.releaseRequest()
	prot := site.releaseProt()

	// what evcc holds would otherwise be left with the previous type
	if !req || !prot {
		s.out.Unlock()
		return errHandBack
	}

	s.mu.Lock()
	s.batteryType = typ
	reserve := s.effectiveReserve()
	s.chargeSetpoint = 0
	s.mu.Unlock()

	// the grid charge output of a Marstek is its own
	if err := site.rebuildChargeSetter(); err != nil {
		site.log.ERROR.Printf("grid charge power: %v", err)
	}

	s.out.Unlock()

	site.log.DEBUG.Println("set peak shaving battery type:", typ)
	settings.SetString(keys.PeakShavingBatteryType, typ)
	site.publish(keys.PeakShavingBatteryType, typ)
	site.publish(keys.PeakShavingReserve, reserve) // the reserve in effect depends on the type

	return nil
}
