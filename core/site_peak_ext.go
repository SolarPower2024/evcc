package core

// Custom extension: the external peak control, shared by the battery types Marstek
// (Omnibattery) and BYD (the integration evcc Peak Fronius). A controller in Home Assistant
// regulates the discharge, evcc is its input: the soc threshold (the reserve, the maximum
// while the optimizer holds, see site_peak_omni_hold.go), the limit (the grid power allowed
// in the running 15 minute window) and the switch (on while peak shaving runs). evcc keeps
// marks of what it turned on (protOwned) to release it again. Marstek specifics are in
// site_peak_omni.go.

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/evcc-io/evcc/api"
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

// entitiesSet returns whether the entities of the controller are set: without them
// peak shaving cannot be switched on, without a limit it just holds no reserve
func (s *peakState) entitiesSet() bool {
	return s.protSwitch != "" && s.protLimit != "" && s.protSocSet != nil
}

// extName names the battery type in the log
func (site *Site) extName() string {
	if site.omniType() {
		return batteryTypeMarstek
	}

	return batteryTypeBYD
}

// minBydLimit is the lowest limit written to the integration of the battery type
// BYD: it takes 0 for a limit that ran out, see bydLimitRule
const minBydLimit = 100.0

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
// off, but only if evcc turned it on (protOwned). For BYD the limit is checked in every cycle,
// see bydLimitRule. Called with s.out held.
func (site *Site) applyOmniProtection() {
	s := site.peak()

	s.mu.Lock()
	configured := site.batteryConfigured()
	want := s.enabled && s.configured() && configured
	keepAlive := !want && s.signOfLife() && s.protLimit != "" && configured
	owned, raised, sw, limitEntity, socSet := s.protOwned, s.holdSoc > 0, s.protSwitch, s.protLimit, s.protSocSet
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
			if conn, err := site.haConnection(); site.logWrite(site.extName()+" connect", "connect", err) {
				limit, basis, exact := site.extLimit(conn, peakLimit, allowed, running)
				site.omniWriteLimit(conn, limitEntity, limit, basis, true, exact)
			}
		}

		return
	}

	// the maximum while the optimizer holds, see site_peak_omni_hold.go
	threshold, hold, ok := site.omniThreshold(threshold)
	if !ok {
		return
	}

	// threshold and limit first, so the peak shaving never starts with old values
	if !site.omniWriteNumber("peak shaving soc threshold", "%", socSet, threshold) {
		return
	}
	if !hold {
		site.setHoldSoc(0)
	}
	conn, err := site.haConnection()
	if !site.logWrite(site.extName()+" connect", "connect", err) {
		return
	}

	limit, basis, exact := site.extLimit(conn, peakLimit, allowed, running)
	if !site.omniWriteLimit(conn, limitEntity, limit, basis, true, exact) {
		return
	}

	state, _, err := omniRead(conn, sw)
	if !site.logWrite(site.extName()+" peak shaving switch read", "read "+sw, err) {
		return
	}

	if strings.EqualFold(state, "on") {
		// nothing to write, the switch is on: an earlier failed write is over, see peakStatus
		site.logWrite(site.extName()+" peak shaving switch", "switch is on", nil)
	}

	if !strings.EqualFold(state, "on") &&
		!site.logWrite(site.extName()+" peak shaving switch", "switch on", conn.CallSwitchService(sw, true)) {
		return
	}

	// from here evcc drives it with its values, also a switch turned on by hand,
	// so it turns it off afterwards rather than leaving its last limit in place
	site.setProtOwned(true)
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
// the minimum is written. An entity that cannot be read is not written. BYD never gets less
// than minBydLimit, see bydLimitRule. basis says in the log why the limit is what it is.
func (site *Site) omniWriteLimit(conn *homeassistant.Connection, entity string, limit float64, basis string, gated, exact bool) bool {
	r, current, err := numberState(conn, entity)
	if !site.logWrite("peak shaving limit read", "read "+entity, err) {
		return false
	}

	floor, byd, due := site.bydLimitRule()

	limit = r.Fit(math.Floor(max(limit, floor)), false)
	if v, perr := strconv.ParseFloat(current, 64); perr == nil && !(byd && (v == 0 || due)) &&
		(limit == v || !exact && limit > v && (limit < v+minOmniLimitRise || gated && !site.omniRiseNeeded(v))) {
		// nothing to write, the entity shows the limit: an earlier failed write is over, see peakStatus
		site.logWrite("peak shaving limit", "limit in place", nil)
		return true
	}

	if !site.logWrite("peak shaving limit", fmt.Sprintf("write %.0fW", limit), conn.CallNumberService(entity, limit)) {
		return false
	}

	if byd {
		site.setBydWritten()
	}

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

// omniWriteNumber writes a value through set, the setter skips what the entity
// already shows, and reports whether it landed
func (site *Site) omniWriteNumber(name, unit string, set func(float64) error, value float64) bool {
	if !site.logWrite(name, fmt.Sprintf("write %.0f%s", value, unit), set(value)) {
		return false
	}

	site.log.DEBUG.Printf("%s: %.0f%s", name, value, unit)

	return true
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

	if sw != "" && !site.omniSwitchOff(site.extName()+" peak shaving switch", sw) {
		return false
	}

	site.setProtOwned(false)

	return true
}

// omniSwitchOff switches the entity off unless it is already, and reports whether it is.
// An entity not readable is not written to (Home Assistant would answer success and do
// nothing), what evcc holds stays held; only an entity Home Assistant does not know (404)
// counts as off. Why: wiki fork/peak-shaving.md, HA-Wächter.
func (site *Site) omniSwitchOff(name, entity string) bool {
	conn, err := site.haConnection()
	if !site.logWrite(site.extName()+" connect", "connect", err) {
		return false
	}

	state, _, err := omniRead(conn, entity)
	if notFound(err) {
		site.log.WARN.Printf("%s: %s not found, nothing to switch off", name, entity)
		return true
	}

	if !site.logWrite(name+" read", "read "+entity, err) {
		return false
	}

	if strings.EqualFold(state, "off") {
		return true
	}

	return site.logWrite(name, "switch off", conn.CallSwitchService(entity, false))
}

// releaseOutput writes the value that hands an output back, like writeOutput, and reports
// whether it is handed back. An entity Home Assistant does not know (404) counts as handed
// back, any other failure leaves it held and the next cycle tries again.
func (site *Site) releaseOutput(name string, set func(float64) error, value float64) bool {
	if set == nil {
		return false
	}

	return site.writeOutput(name, func(v float64) error {
		err := set(v)

		if notFound(err) {
			site.log.WARN.Printf("%s: %v, nothing to hand back", name, err)
			return nil
		}

		return err
	}, value)
}

// notFound reports whether Home Assistant does not know the entity
func notFound(err error) bool {
	var se *request.StatusError

	return errors.As(err, &se) && se.StatusCode() == http.StatusNotFound
}

// omniRead reads the state and the options of a switch or select entity. An unknown or not
// available entity is reported as api.ErrNotAvailable, as GetState does.
func omniRead(conn *homeassistant.Connection, entity string) (string, []string, error) {
	var res struct {
		State      string `json:"state"`
		Attributes struct {
			Options []string `json:"options"`
		} `json:"attributes"`
	}

	err := conn.GetJSON(fmt.Sprintf("%s/api/states/%s", conn.URI(), url.PathEscape(entity)), &res)
	if err == nil && notAvailable(res.State) {
		err = api.ErrNotAvailable
	}

	return res.State, res.Attributes.Options, err
}

// errProtMissing refuses peak shaving without what it needs
var (
	errProtMissing = errors.New("no peak shaving switch, limit or soc threshold entity configured")
)

// GetPeakShavingProtSwitch returns the switch of Omnibattery's peak shaving
func (site *Site) GetPeakShavingProtSwitch() string {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.protSwitch
}

// SetPeakShavingProtSwitch sets the switch of Omnibattery's peak shaving. A switch
// evcc turned on is turned off first. Without it the battery type Marstek cannot
// shave peaks, so peak shaving is turned off then.
func (site *Site) SetPeakShavingProtSwitch(entity string) error {
	if entity != "" && !strings.HasPrefix(entity, "switch.") && !strings.HasPrefix(entity, "input_boolean.") {
		return fmt.Errorf("must be a switch or input_boolean entity: %s", entity)
	}

	s := site.peak()

	s.mu.Lock()
	changed := s.protSwitch != entity
	s.mu.Unlock()

	if !changed {
		return nil
	}

	// a switch evcc holds is released before it is forgotten
	s.out.Lock()
	if !site.releaseProt() {
		s.out.Unlock()
		return errHandBack
	}
	s.mu.Lock()
	s.protSwitch = entity
	s.mu.Unlock()
	s.out.Unlock()

	site.log.DEBUG.Println("set peak shaving switch:", entity)
	settings.SetString(keys.PeakShavingProtSwitch, entity)
	site.publish(keys.PeakShavingProtSwitch, entity)

	return site.omniProtRemoved(entity)
}

// GetPeakShavingProtLimit returns the number entity of Omnibattery's peak shaving
// limit
func (site *Site) GetPeakShavingProtLimit() string {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.protLimit
}

// SetPeakShavingProtLimit sets the number entity receiving the allowed grid power.
// Without it the battery type Marstek cannot shave peaks, so peak shaving is
// turned off and Omnibattery's peak shaving released then.
func (site *Site) SetPeakShavingProtLimit(entity string) error {
	s := site.peak()

	// written by omniWriteLimit, with its own rule for a rising limit
	return site.setProtNumber(entity, keys.PeakShavingProtLimit, &s.protLimit, nil)
}

// GetPeakShavingProtSoc returns the number entity of Omnibattery's peak shaving
// soc threshold
func (site *Site) GetPeakShavingProtSoc() string {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.protSoc
}

// SetPeakShavingProtSoc sets the number entity receiving the reserve. Without it
// the battery type Marstek cannot shave peaks, see SetPeakShavingProtLimit.
func (site *Site) SetPeakShavingProtSoc(entity string) error {
	s := site.peak()

	return site.setProtNumber(entity, keys.PeakShavingProtSoc, &s.protSoc, &s.protSocSet)
}

// setProtNumber sets one of the two number entities of Omnibattery's peak shaving,
// name points to it in the state. set, if given, receives the setter resolved
// from it, see protSocSetter.
func (site *Site) setProtNumber(entity, key string, name *string, set *func(float64) error) error {
	if entity != "" && !strings.HasPrefix(entity, "number.") && !strings.HasPrefix(entity, "input_number.") {
		return fmt.Errorf("must be a number or input_number entity: %s", entity)
	}

	s := site.peak()

	s.mu.Lock()
	changed := *name != entity
	s.mu.Unlock()

	if !changed {
		return nil
	}

	var setter func(float64) error

	if entity != "" {
		var err error
		if set != nil {
			setter, err = site.protSocSetter(entity)
		} else {
			_, err = site.haConnection()
		}
		if err != nil {
			return err
		}
	}

	// without the entity the peak shaving is turned off: released while the switch
	// is still known
	s.out.Lock()
	if entity == "" && !site.releaseProt() {
		s.out.Unlock()
		return errHandBack
	}
	// a threshold the optimizer's hold raised goes back on the old entity, see
	// site_peak_omni_hold.go
	if set != nil && !site.restoreOmniThreshold() {
		s.out.Unlock()
		return errHandBack
	}
	s.mu.Lock()
	*name = entity
	if set != nil {
		*set = setter
	}
	s.mu.Unlock()
	s.out.Unlock()

	site.log.DEBUG.Println("set", key+":", entity)
	settings.SetString(key, entity)
	site.publish(key, entity)

	return site.omniProtRemoved(entity)
}

// protSocSetter returns the setter of the soc threshold entity. It rounds up to
// the step: the threshold has to cover the reserve.
func (site *Site) protSocSetter(entity string) (func(float64) error, error) {
	return site.numberSetter(entity, true)
}

// rebuildProtSetter resolves the setter of the soc threshold entity
func (site *Site) rebuildProtSetter() error {
	s := site.peak()

	s.mu.Lock()
	soc := s.protSoc
	s.mu.Unlock()

	var set func(float64) error

	if soc != "" {
		var err error
		if set, err = site.protSocSetter(soc); err != nil {
			return err
		}
	}

	s.mu.Lock()
	s.protSocSet = set
	s.mu.Unlock()

	return nil
}

// protMissing reports whether one of the three entities of the external peak
// shaving is missing
func (site *Site) protMissing() bool {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.protSwitch == "" || s.protLimit == "" || s.protSoc == ""
}

// omniProtRemoved turns peak shaving off once it lost one of the entities of the
// external peak shaving: it cannot do anything without
func (site *Site) omniProtRemoved(entity string) error {
	if entity != "" || !site.protMissing() {
		return nil
	}

	return site.SetPeakShaving(false)
}
