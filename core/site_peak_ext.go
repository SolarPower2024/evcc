package core

// Custom extension: the external peak control, shared by the battery types Marstek
// (Omnibattery) and BYD (the integration evcc Peak Fronius). A controller in Home Assistant
// regulates the discharge, evcc is its input: the soc threshold (the reserve, the maximum
// while the optimizer holds, see site_peak_omni_hold.go), the limit (the grid power allowed
// in the running 15 minute window) and the switch (on while peak shaving runs). The limit is
// also evcc's sign of life, see omniWriteLimit. evcc keeps marks of what it turned on
// (protOwned) to release it again, see releasePeak. The battery type is in site_peak_omni.go.
// Why: wiki fork/peak-shaving.md, Regelung.

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/peak"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util/homeassistant"
	"github.com/evcc-io/evcc/util/request"
)

// errHandBack refuses a change while what evcc holds could not be handed back,
// the battery would otherwise stay held with nothing left to release it
var errHandBack = errors.New("could not hand the battery back, see the log")

// configured reports whether peak shaving has what it needs to run: the three
// entities of the external peak control. Called with mu held.
func (s *peakState) configured() bool {
	return s.entitiesSet() && s.limit > 0
}

// entitiesSet returns whether the entities of the controller are set, with a connection to
// write to them (none outside the add-on): without them peak shaving cannot be switched on,
// without a limit it just holds no reserve. Called with mu held.
func (s *peakState) entitiesSet() bool {
	return s.protSwitch != "" && s.protLimit != "" && s.protSoc != "" && s.conn != nil
}

// minWrittenLimit is the lowest limit written to the controller: the integration for BYD
// takes 0 for a limit that ran out, the entity of Omnibattery has a higher minimum itself
const minWrittenLimit = 100.0

// peakConfigured reports whether peak shaving has what it needs to run, see
// peakState.configured
func (site *Site) peakConfigured() bool {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.entitiesSet()
}

// applyOmniProtection brings the external peak control to what peak shaving wants: while it
// runs the soc threshold is the reserve (Marstek: at least 20 %), the limit the allowed power
// of the running window (the peak limit without meter values or with the window measured in
// Home Assistant, see site_peak_window.go) and the switch on. Otherwise the switch is turned
// off, but only if evcc turned it on (protOwned), and the limit stays the sign of life. Called
// with s.out held.
func (site *Site) applyOmniProtection() {
	s := site.peak()

	s.mu.Lock()
	configured := site.batteryConfigured()
	want := s.enabled && s.configured() && configured
	keepAlive := !want && s.protLimit != "" && configured
	owned, raised, sw, limitEntity, socEntity := s.protOwned, s.holdSoc > 0, s.protSwitch, s.protLimit, s.protSoc
	threshold := s.effectiveReserve()

	// the window of the allowed power is the running one (why: wiki fork/peak-shaving.md,
	// Regelung, ohne Zählerwerte); who measures the window decides what is written, see
	// site_peak_window.go
	peakLimit, allowed := s.limit, s.window.Allowed
	running := !s.metersLost && s.window.Start.Equal(s.clock.Now().Truncate(peak.Window))
	s.mu.Unlock()

	if !want {
		if owned || raised {
			site.releaseProt()
		}

		if keepAlive {
			// the sign of life is the limit of the setting as well, so the window switch is set here too
			if conn, err := site.haConnection(); site.logWrite("peak shaving connect", "connect", err) {
				limit, basis, exact := site.extLimit(conn, peakLimit, allowed, running)
				site.omniWriteLimit(conn, limitEntity, limit, basis, true, exact)
			}
		}

		return
	}

	conn, err := site.haConnection()
	if !site.logWrite("peak shaving connect", "connect", err) {
		return
	}

	// limit and threshold first, so the peak shaving never starts with old values. Neither waits
	// for the other: the limit is the sign of life. It goes first, as a threshold that times out
	// ends the calls of the cycle, see site_ha_guard.go
	limit, basis, exact := site.extLimit(conn, peakLimit, allowed, running)
	limitOk := site.omniWriteLimit(conn, limitEntity, limit, basis, true, exact)
	if !site.omniWriteThreshold(socEntity, threshold) || !limitOk {
		return
	}

	res, err := conn.GetState(sw)
	if !site.logWrite("peak shaving switch read", "read "+sw, err) {
		return
	}

	if strings.EqualFold(res.State, "on") {
		// nothing to write, the switch is on: an earlier failed write is over, see peakStatus
		site.logWrite("peak shaving switch", "switch is on", nil)
	} else if !site.logWrite("peak shaving switch", "switch on", conn.CallSwitchService(sw, true)) {
		return
	}

	// from here evcc drives it with its values, also a switch turned on by hand,
	// so it turns it off afterwards rather than leaving its last limit in place
	site.setProtOwned(true)
}

// omniWriteThreshold writes the soc threshold, the reserve or the maximum while the optimizer
// holds (see site_peak_omni_hold.go), and reports whether it landed. Called with s.out held.
func (site *Site) omniWriteThreshold(entity string, reserve float64) bool {
	threshold, hold, ok := site.omniThreshold(reserve)
	if !ok {
		return false
	}

	set, _ := site.numberSetter(entity, true) // the connection is there, see entitiesSet
	if !site.writeOutput("peak shaving soc threshold", "%", set, threshold) {
		return false
	}

	if !hold {
		site.setHoldSoc(0)
	}

	return true
}

// minOmniLimitRise is how much the allowed power has to rise above the limit in the entity
// before it is written again; a falling limit is written right away.
const minOmniLimitRise = 500.0

// omniRiseMargin is how close the demand (grid and battery) has to come to the limit in the
// entity before a rise is written
const omniRiseMargin = 2000.0

// omniWriteLimit writes the limit, in whole watts, fitted to the entity and rounded down,
// when it is below the limit in the entity or at least minOmniLimitRise above it; a rise only
// once the demand comes near the limit (omniRiseNeeded) if gated. exact (the window measured
// in Home Assistant, the peak limit is written) writes every change. Below the entity's minimum
// the minimum is written, never less than minWrittenLimit. An entity that cannot be read is
// not written. As evcc's sign of life the limit is written again when the entity shows 0, and
// at least once per quarter hour. basis says in the log why the limit is what it is.
func (site *Site) omniWriteLimit(conn *homeassistant.Connection, entity string, limit float64, basis string, gated, exact bool) bool {
	r, current, err := numberState(conn, entity)
	if !site.logWrite("peak shaving limit read", "read "+entity, err) {
		return false
	}

	s := site.peak()

	s.mu.Lock()
	due := s.limitWritten.Before(s.clock.Now().Truncate(peak.Window))
	s.mu.Unlock()

	limit = r.Fit(math.Floor(max(limit, minWrittenLimit)), false)
	if v, perr := strconv.ParseFloat(current, 64); perr == nil && v != 0 && !due &&
		(limit == v || !exact && limit > v && (limit < v+minOmniLimitRise || gated && !site.omniRiseNeeded(v))) {
		// nothing to write, the entity shows the limit: an earlier failed write is over, see peakStatus
		site.logWrite("peak shaving limit", "limit in place", nil)
		return true
	}

	if !site.logWrite("peak shaving limit", fmt.Sprintf("write %.0fW", limit), conn.CallNumberService(entity, limit)) {
		return false
	}

	s.mu.Lock()
	s.limitWritten = s.clock.Now()
	s.mu.Unlock()

	if basis != "" {
		basis = " (" + basis + ")"
	}
	site.log.DEBUG.Printf("peak shaving limit: %.0fW%s", limit, basis)

	return true
}

// omniRiseNeeded reports whether a rise of the limit in the entity is to be
// written: once the demand of the last cycle is at least that limit less
// omniRiseMargin, and always without meter values, the demand is unknown then
func (site *Site) omniRiseNeeded(entity float64) bool {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.metersLost || s.demand >= entity-omniRiseMargin
}

// setProtOwned records whether evcc turned on Omnibattery's peak shaving
func (site *Site) setProtOwned(owned bool) {
	s := site.peak()

	s.mu.Lock()
	changed := s.protOwned != owned
	s.protOwned = owned
	s.mu.Unlock()

	if changed {
		settings.SetBool(keys.PeakShavingProtOwned, owned)
		site.persistHeld()
	}
}

// releaseProt turns Omnibattery's peak shaving off, if evcc turned it on, and
// reports whether it is released. Limit and threshold stay, only a threshold the
// optimizer's hold raised goes back first. Called with s.out held.
func (site *Site) releaseProt() bool {
	if !site.restoreOmniThreshold() {
		return false
	}

	s := site.peak()

	s.mu.Lock()
	owned, sw := s.protOwned, s.protSwitch
	s.mu.Unlock()

	if !owned {
		return true
	}

	if sw != "" && !site.omniSwitchOff(sw) {
		return false
	}

	site.setProtOwned(false)

	return true
}

// omniSwitchOff switches the peak shaving switch off unless it is already, and reports whether
// it is off. An entity not readable is not written to (Home Assistant would answer success and do
// nothing), what evcc holds stays held; only an entity Home Assistant does not know (404)
// counts as off. Why: wiki fork/peak-shaving.md, HA-Wächter.
func (site *Site) omniSwitchOff(entity string) bool {
	conn, err := site.haConnection()
	if !site.logWrite("peak shaving connect", "connect", err) {
		return false
	}

	res, err := conn.GetState(entity)
	if notFound(err) {
		site.log.WARN.Printf("peak shaving switch: %s not found, nothing to switch off", entity)
		return true
	}

	if !site.logWrite("peak shaving switch read", "read "+entity, err) {
		return false
	}

	if strings.EqualFold(res.State, "off") {
		return true
	}

	return site.logWrite("peak shaving switch", "switch off", conn.CallSwitchService(entity, false))
}

// releaseCharge writes 0 to the grid charge power entity and reports whether it is handed
// back, as it is without one. An entity Home Assistant does not know (404) counts as handed
// back, any other failure leaves it held and the next cycle tries again. Called with s.out held.
func (site *Site) releaseCharge() bool {
	// without a connection there is no setter either, nothing is held then
	set, _ := site.numberSetter(site.GetPeakShavingChargeEntity(), false)

	return set == nil || site.writeOutput("grid charge power", "W", func(v float64) error {
		err := set(v)

		if notFound(err) {
			site.log.WARN.Printf("grid charge power: %v, nothing to hand back", err)
			return nil
		}

		return err
	}, 0)
}

// notFound reports whether Home Assistant does not know the entity
func notFound(err error) bool {
	var se *request.StatusError

	return errors.As(err, &se) && se.StatusCode() == http.StatusNotFound
}

// errProtMissing refuses peak shaving without what it needs
var errProtMissing = errors.New("no peak shaving switch, limit or soc threshold entity configured")

// the domains of the entities peak shaving writes to
var (
	switchDomains = []string{"switch", "input_boolean"}
	numberDomains = []string{"number", "input_number"}
)

// setPeakEntity sets one of the entities peak shaving writes to, name points to it in the
// state. release hands back what evcc holds through the old one, if it fails the old one
// stays. Without an entity of the controller peak shaving is turned off, it cannot do
// anything then; the grid charge power is optional.
func (site *Site) setPeakEntity(key, entity string, name *string, domains []string, release func() bool) error {
	if domain, _, ok := strings.Cut(entity, "."); entity != "" && !(ok && slices.Contains(domains, domain)) {
		return fmt.Errorf("must be a %s entity: %s", strings.Join(domains, " or "), entity)
	}

	s := site.peak()

	s.mu.Lock()
	changed := *name != entity
	s.mu.Unlock()

	if !changed {
		return nil
	}

	// a number cannot be written without a connection, said here rather than in the log
	if entity != "" && key != keys.PeakShavingProtSwitch {
		if _, err := site.haConnection(); err != nil {
			return err
		}
	}

	// handed back and swapped in one go, no cycle writes in between
	s.out.Lock()
	released := release()
	if released {
		s.mu.Lock()
		*name = entity
		s.mu.Unlock()
	}
	s.out.Unlock()

	if !released {
		return errHandBack
	}

	site.log.DEBUG.Println("set", key+":", entity)
	settings.SetString(key, entity)
	site.publish(key, entity)

	if entity == "" && key != keys.PeakShavingChargeEntity {
		return site.SetPeakShaving(false)
	}

	return nil
}

// GetPeakShavingProtSwitch returns the switch of Omnibattery's peak shaving
func (site *Site) GetPeakShavingProtSwitch() string {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.protSwitch
}

// SetPeakShavingProtSwitch sets the switch of the external peak shaving. A switch evcc turned
// on is turned off first.
func (site *Site) SetPeakShavingProtSwitch(entity string) error {
	return site.setPeakEntity(keys.PeakShavingProtSwitch, entity, &site.peak().protSwitch, switchDomains, site.releaseProt)
}

// GetPeakShavingProtLimit returns the number entity of Omnibattery's peak shaving
// limit
func (site *Site) GetPeakShavingProtLimit() string {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.protLimit
}

// SetPeakShavingProtLimit sets the number entity receiving the allowed grid power. Without it
// the peak shaving is released while the switch is still known.
func (site *Site) SetPeakShavingProtLimit(entity string) error {
	return site.setPeakEntity(keys.PeakShavingProtLimit, entity, &site.peak().protLimit, numberDomains, func() bool {
		if entity == "" && !site.releaseProt() {
			return false
		}

		// the new entity has no sign of life yet
		s := site.peak()
		s.mu.Lock()
		s.limitWritten = time.Time{}
		s.mu.Unlock()

		return true
	})
}

// GetPeakShavingProtSoc returns the number entity of Omnibattery's peak shaving
// soc threshold
func (site *Site) GetPeakShavingProtSoc() string {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.protSoc
}

// SetPeakShavingProtSoc sets the number entity receiving the reserve. Without it the peak
// shaving is released, see SetPeakShavingProtLimit. A threshold the optimizer's hold raised
// goes back on the old entity, see site_peak_omni_hold.go.
func (site *Site) SetPeakShavingProtSoc(entity string) error {
	return site.setPeakEntity(keys.PeakShavingProtSoc, entity, &site.peak().protSoc, numberDomains, func() bool {
		return (entity != "" || site.releaseProt()) && site.restoreOmniThreshold()
	})
}
