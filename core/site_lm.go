package core

// Custom extension, kept in its own file to keep the merge surface with upstream
// evcc small. It adds three things:
//
//  1. the home battery participates in load management: its grid charging power
//     counts against circuit limits and is shed when the budget runs out
//  2. soc-based grid charging: a switch plus a start and a stop soc, independent
//     of the price-based grid charge limit
//  3. priority-based shedding across all circuit loads, with the priorities set
//     in the ui, see package core/lm
//
// Upstream touch points are core/site.go (config and state field, restore call,
// batteryGridChargeRequested), core/site_circuits.go (circuitLoads) and
// core/loadpoint.go (the circuit checks in setLimit and the two probes).

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/lm"
	"github.com/evcc-io/evcc/core/loadpoint"
	"github.com/evcc-io/evcc/core/types"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util/config"
	"github.com/evcc-io/evcc/util/grid"
)

const (
	defaultSocChargeStart = 20.0
	defaultSocChargeStop  = 80.0
)

// lmState is the runtime state of the load management extensions
type lmState struct {
	once       sync.Once   // defaults
	m          *lm.Manager // the load management of this site
	warnOnce   sync.Once   // incomplete battery config warning
	orphanWarn sync.Once   // battery circuit gone, see batteryCircuitOrphan
	phasesWarn sync.Once   // battery phases missing, see batteryPhasesMissing
	mu         sync.Mutex

	readMu   sync.Mutex
	lastRead map[string]float64 // last good battery limit and capacity reads, see keepRead

	socChargeEnabled bool    // soc-based grid charging switch
	socChargeStart   float64 // start grid charging at or below this soc
	socChargeStop    float64 // stop grid charging at or above this soc
	socChargeRunning bool    // hysteresis state between start and stop
	gridMode         string  // what grid charging goes by, see site_lm_grid_mode.go

	prios map[string]int // shed priorities set in the ui, by load name

	eventsSaved time.Time // the event log was stored then, see site_lm_events.go

	guardMinutes int             // shed guard, see site_lm_guard.go
	guarded      map[string]bool // loadpoints the shed guard protects, by name

	// advanced settings, see site_lm_advanced.go. Own lock: they are read while
	// the peak shaving state is locked.
	advMu sync.Mutex
	adv   lmAdvanced

	gridDenied        bool           // the circuit refused battery grid charging when it was last asked, see batteryCircuitAllows
	gridShed          bool           // battery grid charging is held back by the circuit, see lmGridChargeShed
	gridOnce          gridChargeOnce // one-time grid charging, see site_lm_once.go
	eeg               feedInEegState // export to the energy community, see site_eeg.go and site_feedin_eeg.go
	importEeg         feedInEegState // import from the energy community, see site_eeg.go and site_import_eeg.go
	batteryCircuit    api.Circuit    // resolved from the assignment
	batteryCircuitRef string         // what batteryCircuit was resolved from
	batteryLoad       *batteryLoad

	// the optimizer's soc floor was raised above the battery's own minimum,
	// see site_optimizer_lm.go
	floorRaised bool

	// the home battery's inputs for the further optimizer passes, see
	// site_optimizer_reserve_pass.go
	plan *lmPlan

	// floorRaised and plan of the request being assembled, taken over by
	// commitLmOptimizerInputs once the optimizer answered: a request that fails
	// (e.g. evcc rejects the demand) keeps those of the plan still applied
	pending            bool
	pendingFloorRaised bool
	pendingPlan        *lmPlan

	// battery identification, see site_battery_ident.go
	identUse bool
	ident    []batteryIdentResult
	identAt  time.Time

	// price of the home battery's energy, see site_battery_price.go
	batteryPrice batteryPriceState
}

// siteCustom is the state of this fork's features, one field in upstream's Site
type siteCustom struct {
	lm           lmState
	peak         peakState
	snow         snowState           // snow on pv, see site_snow.go
	gapFill      gapFillState        // statistics gap after a restart, see site_gapfill.go
	planPower    planPowerState      // limits and home draw for the charge planner, see site_planpower.go
	export       exportForecastState // planned grid export as forecast in Home Assistant, see site_lm_export_forecast.go
	peakCircuit  peakCircuitState    // monthly peak from the main circuit meter, see site_peak_circuit.go
	eegOptimizer eegOptimizerState   // EEG share of the export for the optimizer, see site_optimizer_eeg.go
	trips        tripState           // what is learned for the absences and trips of the vehicles, see site_trips.go
}

// restoreCustom restores the fork's settings, deferred at the start of upstream's
// restoreSettings: evcc's own restore returns on the first step failing, which
// must not leave the fork without its settings (peak shaving off, the battery held
// by evcc never handed back)
func (site *Site) restoreCustom() {
	site.restoreLmSettings()
	site.restoreLmEvents()
	site.restorePeakSettings()
	site.restorePeakReset()
	site.dropOrphanCircuits()
	// restoreLmSettings published the advanced settings before the battery circuit was
	// back, so phasesMissing read false: publish them once more
	site.publishLmAdvanced()
	site.restoreFeedInEeg()
	site.restoreImportEeg()
	site.restoreEegPrices()
	site.restoreBatteryPrice()
	site.restoreLogFile()
	site.restoreSnowCover()
	site.restoreGapFill()
	site.restoreChartColors()
	site.restoreTrips()
}

// updateCustom runs the fork's per cycle work once the meters are read, before
// upstream decides on battery grid charging and the battery mode: peak shaving,
// the energy community (EEG), the battery identification, snow on pv and the
// statistics gap after a restart
func (site *Site) updateCustom(state siteState) {
	site.dropOrphanCircuits()
	site.updatePeakCircuit() // before peak shaving, which takes the reading
	site.updatePeakShaving(state)
	site.updatePlanPower() // after peak shaving, which holds the limit
	site.updateFeedInEeg()
	site.updateImportEeg()
	site.persistEegPrices(time.Now())
	site.updateBatteryPrice()
	site.updateBatteryIdent()
	site.updateSnowCover(time.Now())
	site.updateGapFill(time.Now())
	site.saveLmEvents(false)
}

// lms returns the load management state, applying defaults on first use
func (site *Site) lms() *lmState {
	site.custom.lm.once.Do(func() {
		site.custom.lm.m = lm.New()
		site.custom.lm.socChargeStart = defaultSocChargeStart
		site.custom.lm.socChargeStop = defaultSocChargeStop
	})
	return &site.custom.lm
}

// lmm returns the load management of this site
func (site *Site) lmm() *lm.Manager {
	return site.lms().m
}

// restoreLmSettings restores the persisted load management settings
func (site *Site) restoreLmSettings() {
	s := site.lms()

	s.mu.Lock()
	start, stop := s.socChargeStart, s.socChargeStop
	s.mu.Unlock()
	start, stop = restoreSocPair(site.log, start, stop)
	s.mu.Lock()
	s.socChargeStart, s.socChargeStop = start, stop
	s.mu.Unlock()
	if v, err := settings.Bool(keys.BatterySocGridCharge); err == nil {
		s.mu.Lock()
		s.socChargeEnabled = v
		s.mu.Unlock()
	}
	if v, err := settings.Bool(keys.BatterySocGridChargeRunning); err == nil {
		s.mu.Lock()
		s.socChargeRunning = v
		s.mu.Unlock()
	}

	var prios map[string]int
	if restoreJson(site.log, keys.LmPriorities, &prios) {
		s.mu.Lock()
		s.prios = prios
		s.mu.Unlock()
	}

	site.lmm().SetPriorityLookup(site.lmPriorityLookup)
	site.restoreGridChargeOnce()

	site.restoreLmGuard()
	site.restoreLmAdvanced()
	site.restoreBatteryIdent()
	site.restoreBatteryGridChargeMode()
	site.restoreLmProfiles()

	site.publishLmSettings()

	// the priorities are published by restorePeakSettings, which runs next: the
	// list includes the battery once it is on a circuit, and that assignment is a
	// peak shaving setting
}

// publishLmSettings publishes the soc grid charge settings to the ui
func (site *Site) publishLmSettings() {
	s := site.lms()

	s.mu.Lock()
	enabled, start, stop := s.socChargeEnabled, s.socChargeStart, s.socChargeStop
	s.mu.Unlock()

	site.publish(keys.BatterySocGridCharge, enabled)
	site.publish(keys.BatterySocGridChargeStart, start)
	site.publish(keys.BatterySocGridChargeStop, stop)
}

//
// battery as a load management participant
//

// batteryLoad exposes the home battery as a circuit load so that its grid
// charging power counts against the circuit budget and can be shed
type batteryLoad struct {
	site *Site
}

var (
	_ api.CircuitLoad = (*batteryLoad)(nil)
	_ lm.Load         = (*batteryLoad)(nil)
)

func (b *batteryLoad) GetTitle() string {
	return "battery"
}

// LmPriority is the battery's priority without one set in the ui: shed first,
// the value set in the ui comes through lmPriorityLookup
func (b *batteryLoad) LmPriority() int {
	return 0
}

func (b *batteryLoad) GetCircuit() api.Circuit {
	return b.site.lmBatteryCircuit()
}

// GetChargePower returns the battery's charging power. evcc's sign convention is
// positive for discharging, so only the charging direction is a load here.
// Discharging feeds the circuit and is deliberately not counted as relief.
func (b *batteryLoad) GetChargePower() float64 {
	return max(0, -b.site.state().battery.Power)
}

func (b *batteryLoad) GetMaxPhaseCurrent() float64 {
	return grid.PowerToCurrent(b.GetChargePower(), b.site.lmBatteryPhases())
}

// lmBattery returns the battery's load management participant
func (site *Site) lmBattery() *batteryLoad {
	s := site.lms()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.batteryLoad == nil {
		s.batteryLoad = &batteryLoad{site: site}
	}

	return s.batteryLoad
}

// lmBatteryCircuit returns the circuit the home battery draws from, nil when the
// battery is not part of load management
func (site *Site) lmBatteryCircuit() api.Circuit {
	ref := site.GetPeakShavingCircuit()
	if ref == "" {
		return nil
	}

	s := site.lms()

	s.mu.Lock()
	defer s.mu.Unlock()

	// circuits are configured before the site, so resolve on first use - and
	// again whenever the assignment changes
	if s.batteryCircuitRef != ref {
		s.batteryCircuitRef = ref
		s.batteryCircuit = nil

		if dev, err := config.Circuits().ByName(ref); err == nil {
			s.batteryCircuit = dev.Instance()
		} else {
			site.log.ERROR.Printf("load management: battery circuit %s: %v", ref, err)
		}
	}

	return s.batteryCircuit
}

// lmHoldOff is how long battery grid charging stays off after it had to give way
func (site *Site) lmHoldOff() time.Duration {
	if v := site.advanced().HoldOff; v != nil {
		return time.Duration(*v) * time.Minute
	}
	return lm.DefaultHoldOff
}

// lmBatteryPhases returns the phase count used for the battery's current accounting
func (site *Site) lmBatteryPhases() int {
	if v := site.advanced().Phases; v != nil {
		return int(*v)
	}
	return lm.DefaultPhases
}

// charge power sources, reported to the ui so the assumed value is not invisible
const (
	chargePowerSourceSetting = "setting" // entered in the ui
	chargePowerSourceMeter   = "meter"   // the battery meters' maxchargepower
	chargePowerSourceUnknown = "unknown" // nothing to go by
)

// keepRead returns v, or the last good value of key when the read failed. evcc reads
// battery limits and capacity from the device on every call, a single failed read
// must not count as 0. Without any good read before the bool is false.
func (site *Site) keepRead(key string, v float64, err error) (float64, bool) {
	s := site.lms()
	s.readMu.Lock()
	defer s.readMu.Unlock()

	if err == nil {
		if s.lastRead == nil {
			s.lastRead = make(map[string]float64)
		}
		s.lastRead[key] = v
		return v, true
	}

	last, ok := s.lastRead[key]
	return last, ok
}

// lmBatteryChargePower returns the power the battery is expected to draw while
// grid charging, and where that number came from.
//
// It has to be an assumption: a battery driven by mode scripts is switched on or
// off, so the draw can only be measured once charging already runs - while the
// question "would charging create a peak" has to be answered before it starts.
//
// Note that a meter only reports its limits when both maxchargepower and
// maxdischargepower are set; with just one of them the capability is absent and
// this falls through to unknown.
func (site *Site) lmBatteryChargePower() (float64, string) {
	if p := site.GetPeakShavingChargePower(); p > 0 {
		return p, chargePowerSourceSetting
	}

	var res float64
	for _, dev := range site.batteryMeters {
		if m, ok := api.Cap[api.BatteryPowerLimiter](dev.Instance()); ok {
			charge, _, err := m.GetPowerLimits()
			charge, _ = site.keepRead("charge:"+dev.Config().Name, charge, err)
			res += charge
		}
	}

	if res > 0 {
		return res, chargePowerSourceMeter
	}

	return 0, chargePowerSourceUnknown
}

// circuitLoads returns the circuit participants: the loadpoints plus the home
// battery when it takes part in load management
func (site *Site) circuitLoads() []api.CircuitLoad {
	res := site.loadpointsAsCircuitDevices()

	if site.lmBatteryCircuit() != nil {
		res = append(res, site.lmBattery())
	}

	return res
}

// batteryCircuitAllows reports whether load management leaves enough headroom to
// grid-charge the battery. A battery driven via mode scripts can only be switched
// on or off, so the full expected charge power has to fit to start. A battery that
// charges already only asks for what it draws: it stops when the circuit is over
// limit and the loads below it cannot cover that, like evcc's own check
// (batteryChargeExceedsCircuit) holds it. It restarts once there is room for the
// expected power again, so there is no wait to bridge. Without an expected power
// there is nothing to check, evcc starts the battery then too.
func (site *Site) batteryCircuitAllows() bool {
	c := site.lmBatteryCircuit()
	if c == nil {
		return !site.batteryCircuitOrphan()
	}

	if site.batteryPhasesMissing() {
		return false
	}

	want, _ := site.lmBatteryChargePower()
	if want <= 0 {
		site.setGridDenied(false)
		return true
	}

	if site.GetBatteryMode() == api.BatteryCharge {
		want = site.lmBattery().GetChargePower()
	}

	allowed := site.batteryCircuitBudget(c, want)
	if allowed >= want {
		site.setGridDenied(false)
		return true
	}

	site.log.DEBUG.Printf("battery grid charge: load management allows %.0fW of %.0fW", allowed, want)
	site.setGridDenied(true)

	return false
}

// setGridDenied keeps whether the circuit refused battery grid charging
func (site *Site) setGridDenied(denied bool) {
	s := site.lms()

	s.mu.Lock()
	s.gridDenied = denied
	s.mu.Unlock()
}

// batteryCircuitBudget returns how much of the requested grid charge power the
// circuit grants the battery, checked against its power and its current limits
// alike. It records what the circuit denies, so loads below the battery's
// priority give way.
func (site *Site) batteryCircuitBudget(c api.Circuit, want float64) float64 {
	bat := site.lmBattery()
	phases := site.lmBatteryPhases()

	// a plain request: the battery needs its whole power, a partial budget gets it
	// nothing, see lm.Demand
	allowed := site.lmm().ValidatePower(bat, c, bat.GetChargePower(), want)

	// converted back only when capped, the round trip would otherwise shave off
	// a fraction of a watt and fail the full power check of on/off charging
	wantCurrent := grid.PowerToCurrent(want, phases)
	if current := site.lmm().ValidateCurrent(bat, c, bat.GetMaxPhaseCurrent(), wantCurrent); current < wantCurrent {
		allowed = min(allowed, grid.CurrentToPower(current, phases))
	}

	return allowed
}

//
// soc-based grid charging
//

// batteryGridChargeRequested reports whether the battery should be grid-charged.
// It combines the upstream price-based limit with the soc-based switch. Both give
// way to a running demand peak and are gated on the circuit headroom.
func (site *Site) batteryGridChargeRequested(rate api.Rate) bool {
	// evaluated unconditionally so the hysteresis keeps tracking the soc
	socActive := site.batterySocChargeActive()
	onceActive := site.batteryGridChargeOnceActive()

	// the optimizer in automatic mode decides, its charge request passes the
	// same gate, see site_optimizer_gate.go
	if site.optimizerInControl() {
		return false
	}

	if !socActive && !onceActive && !site.batteryGridChargeActive(rate) {
		site.releaseGridCharge()
		return false
	}

	return site.gridChargeGate()
}

// gridChargeGate clears a grid charge request against a running peak and the
// circuit headroom and writes the charge power setpoint. A denied request
// releases what the battery had reserved.
func (site *Site) gridChargeGate() bool {
	// a running demand peak needs the battery for shaving, not charging
	if site.peakPausesGridCharge() {
		site.releaseGridCharge()
		return false
	}

	want, _ := site.lmBatteryChargePower()

	if !site.chargePowerControlled() {
		ok := site.batteryCircuitAllows()

		var allowed float64
		if ok {
			allowed = want
		}
		site.recordBatteryLimit(want, allowed)
		site.noteBatteryStart(allowed)

		return ok
	}

	power := site.batteryChargeSetpoint()
	site.writeChargeValue(power)
	site.recordBatteryLimit(want, power)
	site.noteBatteryStart(power)

	return power > 0
}

// noteBatteryStart tells load management what the battery was granted: until it
// draws that, the loadpoints leave it the room, as they do for each other (the
// reserve of a starting load). evcc does the same by giving no loadpoint headroom
// in the cycle grid charging starts. 0 ends it.
func (site *Site) noteBatteryStart(power float64) {
	bat := site.lmBattery()

	c := site.lmBatteryCircuit()
	if c == nil || power <= 0 {
		site.lmm().NoteStart(bat, nil, 0, 0)
		return
	}

	site.lmm().NoteStart(bat, c, grid.PowerToCurrent(power, site.lmBatteryPhases()), power)
}

// releaseGridCharge stops grid charging: the charge power goes to 0 and what
// the battery had reserved on the circuit is released, lower priority loads
// would otherwise stay throttled until the reservation expires
func (site *Site) releaseGridCharge() {
	site.setGridDenied(false)
	site.lmm().Forget(site.lmBattery())
	site.writeChargeValue(0)
	site.recordBatteryLimit(0, 0)
}

// releaseGridChargeUnlessShed is releaseGridCharge for the optimizer in control.
// After load management refused its charge request the plan is told that grid
// charging is blocked (lmGridChargeBlocked) and stops asking. Releasing then
// would hand the power back to the loads below, and the request that follows
// would be refused again; so the reservation is renewed for as long as the
// circuit refuses, and the next plan decides once there is room.
func (site *Site) releaseGridChargeUnlessShed() {
	s := site.lms()

	s.mu.Lock()
	denied := s.gridDenied
	s.mu.Unlock()

	c := site.lmBatteryCircuit()
	want, _ := site.lmBatteryChargePower()

	if !denied || c == nil || want <= 0 || site.batteryPhasesMissing() {
		site.releaseGridCharge()
		return
	}

	allowed := site.batteryCircuitBudget(c, want)
	site.setGridDenied(allowed < want)
	site.writeChargeValue(0)
	site.recordBatteryLimit(0, 0)
}

// recordBatteryLimit keeps what the battery may grid-charge with, which load
// management compares with what it draws, see core/lm/follow.go
func (site *Site) recordBatteryLimit(requested, allowed float64) {
	site.lmm().Record(site.lmBattery(), requested, allowed, allowed > 0, time.Now())
}

// minGridChargePower is the smallest grid charge setpoint worth switching the
// battery into charge mode for
const minGridChargePower = 500.0

// batteryChargeSetpoint returns the grid charge power for a battery whose charge
// power is set through an entity: the expected charge power, trimmed to what fits
// below the peak limit and within the circuit. Zero when less than the minimum
// is left.
func (site *Site) batteryChargeSetpoint() float64 {
	if site.batteryCircuitOrphan() || site.batteryPhasesMissing() {
		return 0
	}

	power, _ := site.lmBatteryChargePower()
	if power <= 0 {
		site.lms().warnOnce.Do(func() {
			site.log.WARN.Println("load management: battery grid charge power unknown, set it under peak load management or configure the battery's maxchargepower, setpoint 0")
		})
		return 0
	}

	if headroom, ok := site.peakChargeHeadroom(); ok {
		power = min(power, headroom)
	}

	// records what the circuit denies, so loads below the battery give way
	var refused bool
	if c := site.lmBatteryCircuit(); c != nil {
		allowed := site.batteryCircuitBudget(c, power)
		refused = allowed < power
		power = min(power, allowed)
	}

	power = math.Floor(power)
	if power < minGridChargePower {
		// refused when the circuit's share is what leaves too little
		site.setGridDenied(refused)
		return 0
	}

	site.setGridDenied(false)

	return power
}

// batterySocRead returns the battery soc and whether any battery returned one in
// its last read. Until then the soc is 0 (after the start) or stale (all reads
// fail): no decision may be taken from it.
func (site *Site) batterySocRead() (float64, bool) {
	site.RLock()
	defer site.RUnlock()

	known := slices.ContainsFunc(site.battery.Devices, func(m types.Measurement) bool { return m.Soc != nil })

	return site.battery.Soc, known
}

// batterySocChargeActive implements soc-based grid charging: charging starts at
// or below the start soc and continues until the stop soc is reached. Without a
// read soc the state stays as it was.
func (site *Site) batterySocChargeActive() bool {
	if !site.batteryConfigured() {
		return false
	}

	// read before locking, the site lock is taken
	soc, known := site.batterySocRead()

	s := site.lms()

	s.mu.Lock()
	running := s.socChargeRunning

	switch {
	case !s.socChargeEnabled:
		running = false

	case !known:
		// nothing read yet: keep running as it is

	case s.socChargeStop > 0 && soc >= s.socChargeStop:
		if running {
			site.log.DEBUG.Printf("battery soc grid charge: stop soc reached (%.0f%% >= %.0f%%)", soc, s.socChargeStop)
		}
		running = false

	case soc <= s.socChargeStart:
		if !running {
			site.log.DEBUG.Printf("battery soc grid charge: start soc reached (%.0f%% <= %.0f%%)", soc, s.socChargeStart)
		}
		running = true
	}
	s.mu.Unlock()

	site.setSocChargeRunning(running)

	return running
}

// setSocChargeRunning updates the hysteresis state and persists it, so that a
// restart halfway between start and stop soc carries on charging
func (site *Site) setSocChargeRunning(running bool) {
	s := site.lms()

	s.mu.Lock()
	changed := s.socChargeRunning != running
	s.socChargeRunning = running
	s.mu.Unlock()

	if changed {
		settings.SetBool(keys.BatterySocGridChargeRunning, running)
		site.Optimize() // the plan charges from now on, or no longer, see core/site_optimizer_lm.go
	}
}

//
// api
//

// GetBatterySocGridCharge returns the soc-based grid charging switch
func (site *Site) GetBatterySocGridCharge() bool {
	s := site.lms()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.socChargeEnabled
}

// SetBatterySocGridCharge sets the soc-based grid charging switch
func (site *Site) SetBatterySocGridCharge(val bool) error {
	if val && !site.hasBatteryControl() {
		return ErrBatteryControlNotAvailable
	}

	site.log.DEBUG.Println("set battery soc grid charge:", val)

	s := site.lms()

	s.mu.Lock()
	changed := s.socChargeEnabled != val
	s.socChargeEnabled = val
	s.mu.Unlock()

	if !val {
		site.setSocChargeRunning(false)
	}

	if changed {
		settings.SetBool(keys.BatterySocGridCharge, val)
		site.publish(keys.BatterySocGridCharge, val)
		site.Optimize() // custom: the optimizer inputs changed, see core/site_optimizer_lm.go
	}

	return nil
}

// GetBatterySocGridChargeStart returns the soc at or below which grid charging starts
func (site *Site) GetBatterySocGridChargeStart() float64 {
	s := site.lms()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.socChargeStart
}

// validSocStart and validSocStop check the range of the grid charge thresholds,
// validSocPair that start lies below stop
func validSocStart(soc float64) error {
	if soc < 0 || soc > 100 {
		return fmt.Errorf("invalid soc: %.0f", soc)
	}
	return nil
}

func validSocStop(soc float64) error {
	if soc <= 0 || soc > 100 {
		return fmt.Errorf("invalid soc: %.0f", soc)
	}
	return nil
}

func validSocPair(start, stop float64) error {
	if start >= stop {
		return fmt.Errorf("start soc %.0f must be below stop soc %.0f", start, stop)
	}
	return nil
}

// SetBatterySocGridChargeStart sets the soc at or below which grid charging starts
func (site *Site) SetBatterySocGridChargeStart(soc float64) error {
	if !site.hasBatteryControl() {
		return ErrBatteryControlNotAvailable
	}

	if err := validSocStart(soc); err != nil {
		return err
	}

	s := site.lms()

	s.mu.Lock()
	if err := validSocPair(soc, s.socChargeStop); err != nil {
		s.mu.Unlock()
		return err
	}
	changed := s.socChargeStart != soc
	s.socChargeStart = soc
	s.mu.Unlock()

	if changed {
		site.log.DEBUG.Println("set battery soc grid charge start:", soc)
		settings.SetFloat(keys.BatterySocGridChargeStart, soc)
		site.publish(keys.BatterySocGridChargeStart, soc)
		site.Optimize() // custom: the optimizer inputs changed, see core/site_optimizer_lm.go
	}

	return nil
}

// GetBatterySocGridChargeStop returns the soc at or above which grid charging stops
func (site *Site) GetBatterySocGridChargeStop() float64 {
	s := site.lms()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.socChargeStop
}

// SetBatterySocGridChargeStop sets the soc at or above which grid charging stops
func (site *Site) SetBatterySocGridChargeStop(soc float64) error {
	if !site.hasBatteryControl() {
		return ErrBatteryControlNotAvailable
	}

	if err := validSocStop(soc); err != nil {
		return err
	}

	s := site.lms()

	s.mu.Lock()
	if err := validSocPair(s.socChargeStart, soc); err != nil {
		s.mu.Unlock()
		return err
	}
	changed := s.socChargeStop != soc
	s.socChargeStop = soc
	s.mu.Unlock()

	if changed {
		site.log.DEBUG.Println("set battery soc grid charge stop:", soc)
		settings.SetFloat(keys.BatterySocGridChargeStop, soc)
		site.publish(keys.BatterySocGridChargeStop, soc)
		site.Optimize() // custom: the optimizer inputs changed, see core/site_optimizer_lm.go
	}

	return nil
}

//
// shed priorities
//

const (
	lmBatteryName = "battery" // name the battery's priority is stored under
	lmMaxPriority = 10
)

// lmPriority is a load's shed priority as published to the ui
type lmPriority struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	Priority int    `json:"priority"`
	Battery  bool   `json:"battery,omitempty"`
}

// lmLoadName returns the name a load's priority is stored under: the loadpoint's
// config name, e.g. db:3, or lmBatteryName. Empty for an unknown load.
func (site *Site) lmLoadName(l lm.Load) string {
	switch l := l.(type) {
	case *batteryLoad:
		return lmBatteryName

	case *Loadpoint:
		for _, dev := range config.Loadpoints().Devices() {
			if dev.Instance() == loadpoint.API(l) {
				return dev.Config().Name
			}
		}
	}

	return ""
}

// lmPriorityLookup returns the battery's priority set in the ui. Loadpoints use
// their upstream priority, see site_lm_priority.go; a battery without a ui value
// has the lowest, 0.
func (site *Site) lmPriorityLookup(l lm.Load) (int, bool) {
	name := site.lmLoadName(l)
	if name != lmBatteryName {
		return 0, false
	}

	s := site.lms()

	s.mu.Lock()
	defer s.mu.Unlock()

	prio, ok := s.prios[name]
	return prio, ok
}

// lmPriorities returns the loads that take part in load management, i.e. that
// are on a circuit, with their effective priority
func (site *Site) lmPriorities() []lmPriority {
	res := make([]lmPriority, 0)

	if site.lmBatteryCircuit() != nil {
		res = append(res, lmPriority{
			Name:     lmBatteryName,
			Priority: site.lmm().Priority(site.lmBattery()),
			Battery:  true,
		})
	}

	for _, dev := range config.Loadpoints().Devices() {
		lp, ok := dev.Instance().(*Loadpoint)
		if !ok || lp.GetCircuit() == nil {
			continue
		}

		res = append(res, lmPriority{
			Name:     dev.Config().Name,
			Title:    lp.GetTitle(),
			Priority: site.lmm().Priority(lp),
		})
	}

	return res
}

func (site *Site) publishLmPriorities() {
	site.publish(keys.LmPriorities, site.lmPriorities())
}

// SetLmPriority sets a load's priority, lower is shed first. For a loadpoint
// that is its upstream priority, which also ranks pv surplus and plans.
func (site *Site) SetLmPriority(name string, prio int) error {
	if prio < 0 || prio > lmMaxPriority {
		return fmt.Errorf("priority must be between 0 and %d", lmMaxPriority)
	}

	if name != lmBatteryName {
		dev, err := config.Loadpoints().ByName(name)
		if err != nil {
			return fmt.Errorf("unknown loadpoint: %s", name)
		}
		lp, ok := dev.Instance().(*Loadpoint)
		if !ok {
			return fmt.Errorf("unknown loadpoint: %s", name)
		}

		lp.SetPriority(prio)
		site.publishLmPriorities()

		return nil
	}

	s := site.lms()

	s.mu.Lock()
	if s.prios == nil {
		s.prios = make(map[string]int)
	}
	s.prios[name] = prio
	prios := maps.Clone(s.prios)
	s.mu.Unlock()

	site.log.DEBUG.Printf("set load management priority: %s = %d", name, prio)

	if err := settings.SetJson(keys.LmPriorities, prios); err != nil {
		return err
	}

	site.publishLmPriorities()

	return nil
}
