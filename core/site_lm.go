package core

// Custom extension, kept in its own file to keep the merge surface with upstream
// evcc small. It adds three things:
//  1. the gate grid charging of the home battery passes: a demand peak, the charge
//     power setpoint and evcc's circuit check
//  2. soc-based grid charging: a switch plus a start and a stop soc
//  3. priority-based shedding across the loadpoints, see package core/lm
// The upstream touch points are listed in core/lm/README.md.

import (
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/lm"
	"github.com/evcc-io/evcc/core/loadpoint"
	"github.com/evcc-io/evcc/core/logfile"
	"github.com/evcc-io/evcc/core/types"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/hems/hems"
	"github.com/evcc-io/evcc/util/config"
	"github.com/evcc-io/evcc/util/grid"
)

const (
	defaultSocChargeStart = 20.0
	defaultSocChargeStop  = 80.0
)

// lmState is the runtime state of the load management extensions
type lmState struct {
	once     sync.Once   // defaults
	m        *lm.Manager // the load management of this site
	warnOnce sync.Once   // incomplete battery config warning
	mu       sync.Mutex

	readMu     sync.Mutex
	lastRead   map[string]float64   // last good battery limit and capacity reads, see keepRead
	socFailing map[string]time.Time // since when the soc reads of a battery fail, see site_lm_soc_age.go

	socChargeEnabled bool    // soc-based grid charging switch
	socChargeStart   float64 // start grid charging at or below this soc
	socChargeStop    float64 // stop grid charging at or above this soc
	socChargeRunning bool    // hysteresis state between start and stop
	gridMode         string  // what grid charging goes by, see site_lm_grid_mode.go

	eventsSaved time.Time // the event log was stored then, see site_lm_events.go

	guardMinutes int             // shed guard, see site_lm_guard.go
	guarded      map[string]bool // loadpoints the shed guard protects, by name

	// advanced settings, see site_lm_advanced.go. Own lock: they are read while
	// the peak shaving state is locked.
	advMu sync.Mutex
	adv   lmAdvanced

	gridOnce  gridChargeOnce // one-time grid charging, see site_lm_once.go
	eeg       feedInEegState // export to the energy community, see site_eeg.go and site_feedin_eeg.go
	importEeg feedInEegState // import from the energy community, see site_eeg.go and site_import_eeg.go

	// the optimizer's soc floor was raised above the battery's own minimum,
	// see site_optimizer_lm.go
	floorRaised bool

	// the home battery's inputs for the further optimizer passes, see
	// site_optimizer_reserve_pass.go
	plan *lmPlan

	// floorRaised of the request being assembled, taken over by lmOptimizerPasses
	// once the optimizer answered; a failed request keeps that of the plan still applied
	pendingFloorRaised bool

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
// restoreSettings so a failing step of evcc's restore does not leave the fork
// without its settings.
func (site *Site) restoreCustom() {
	site.restoreLmSettings()
	site.restoreLmEvents()
	site.restorePeakSettings()
	site.restorePeakReset()
	site.restoreFeedInEeg()
	site.restoreImportEeg()
	site.restoreEegPrices()
	site.restoreBatteryPrice()
	logfile.Restore()
	site.restoreSnowCover()
	site.restoreChartColors()
	site.restoreTrips()
}

// updateCustom runs the fork's per cycle work once the meters are read, before
// upstream decides on battery grid charging and mode.
func (site *Site) updateCustom(state siteState) {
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

	// nothing in this block takes s.mu itself
	s.mu.Lock()
	s.socChargeStart, s.socChargeStop = restoreSocPair(site.log, s.socChargeStart, s.socChargeStop)
	if v, err := settings.Bool(keys.BatterySocGridCharge); err == nil {
		s.socChargeEnabled = v
	}
	if v, err := settings.Bool(keys.BatterySocGridChargeRunning); err == nil {
		s.socChargeRunning = v
	}
	s.mu.Unlock()

	site.restoreGridChargeOnce()

	site.restoreLmGuard()
	site.restoreLmAdvanced()
	site.restoreBatteryIdent()
	site.restoreBatteryGridChargeMode()
	site.restoreLmProfiles()

	site.publishLmSettings()
	site.publishLmPriorities()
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
// battery grid charge power
//

// lmHoldOff is how long battery grid charging stays off after a demand peak
func (site *Site) lmHoldOff() time.Duration {
	if v := site.advanced().HoldOff; v != nil {
		return time.Duration(*v) * time.Minute
	}
	return lm.DefaultHoldOff
}

// lmBatteryPhases returns the phases evcc's circuit check counts the battery on
func (site *Site) lmBatteryPhases() int {
	if v := site.advanced().Phases; v != nil {
		return int(*v)
	}
	return lm.DefaultPhases
}

// keepRead returns v, or the last good value of key when the read failed, so a
// single failed read does not count as 0. The bool is false without a good read.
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

// lmBatteryChargePower returns the power the batteries are expected to draw while grid
// charging, 0 = unknown: per battery evcc's grid charge power, else its charge power limit
// (a meter only reports limits when both maxchargepower and maxdischargepower are set).
// evcc's batteryGridChargePower leaves out exempt batteries, the setpoint needs them too.
func (site *Site) lmBatteryChargePower() float64 {
	var res float64
	for _, dev := range site.batteryMeters {
		var power float64
		var err error
		if m, ok := api.Cap[api.BatteryGridChargeLimiter](dev.Instance()); ok {
			power, err = m.GetGridChargePower()
		} else if m, ok := api.Cap[api.BatteryPowerLimiter](dev.Instance()); ok {
			power, _, err = m.GetPowerLimits()
		} else {
			continue
		}
		power, _ = site.keepRead("charge:"+dev.Config().Name, power, err)
		res += max(power, 0)
	}

	return res
}

//
// soc-based grid charging
//

// batteryGridChargeRequested reports whether the battery should be grid-charged:
// the upstream price-based limit combined with the soc-based switch, both gated
// on a running demand peak. The circuit is checked by evcc, see
// batteryChargeExceedsCircuit.
func (site *Site) batteryGridChargeRequested(rate api.Rate) (charge bool) {
	// only of the cycle the gate lowers the setpoint in
	p := site.peak()
	p.mu.Lock()
	p.chargeGiveWay = 0
	p.mu.Unlock()

	// evaluated unconditionally so the hysteresis keeps tracking the soc
	socActive := site.batterySocChargeActive()
	onceActive := site.batteryGridChargeOnceActive()
	socStale := site.batterySocStale()

	defer func() { site.publishGridChargeBlocked(socActive, onceActive, charge) }()

	// the optimizer in automatic mode decides, its charge request passes the
	// same gate, see site_optimizer_gate.go
	if site.optimizerInControl() {
		return false
	}

	// both stop at a soc: paused while there is no current one, evcc's price limit has none
	bySoc := (socActive || onceActive) && !socStale

	if !bySoc && !site.batteryGridChargeActive(rate) {
		site.releaseGridCharge()
		return false
	}

	return site.gridChargeGate()
}

// gridChargeGate clears a grid charge request against a running peak and writes the
// charge power setpoint. With evcc's circuit check refusing, the setpoint is 0 and the
// request still passes, so evcc holds the battery.
func (site *Site) gridChargeGate() bool {
	// a running demand peak needs the battery for shaving, not charging
	if site.peakPausesGridCharge() {
		site.releaseGridCharge()
		return false
	}

	if !site.chargePowerControlled() {
		return true
	}

	power := site.batteryChargeSetpoint()

	s := site.peak()
	s.mu.Lock()
	if power > 0 {
		s.chargeGiveWay = max(0, s.chargeSetpoint-power)
	}
	s.mu.Unlock()

	if power <= 0 || site.batteryChargeHeld() {
		site.releaseGridCharge()
	} else {
		site.writeChargeValue(power)
	}

	return power > 0
}

// batteryChargeHeld reports whether evcc holds the battery against a charge request:
// a mode set through the api, hems dimming or the circuit, see updateBatteryMode
func (site *Site) batteryChargeHeld() bool {
	if ext := site.GetBatteryModeExternal(); ext != api.BatteryUnknown && ext != api.BatteryCharge {
		return true
	}

	if dimmed := hems.Dimmed(site.hems); dimmed != nil && *dimmed {
		return true
	}

	return site.batteryChargeExceedsCircuit() || site.batteryChargeWaits()
}

// batteryChargePending reports whether charge mode is requested but reached no battery yet:
// the write failed or the battery waits for headroom, see applyBatteryMode
func (site *Site) batteryChargePending() bool {
	if site.GetBatteryMode() != api.BatteryCharge || !site.batteryModePending() {
		return false
	}

	return !slices.ContainsFunc(site.batteryMeters, func(dev config.Device[api.Meter]) bool {
		return site.batteryModeApplied[dev.Config().Name] == api.BatteryCharge
	})
}

// batteryChargeWaits reports whether evcc holds the pending battery for want of circuit
// headroom. With another one charging already the setpoint stays, it is shared.
func (site *Site) batteryChargeWaits() bool {
	if !site.batteryChargePending() || !site.batteryCircuitManaged() {
		return false
	}

	power, err := site.batteryGridChargePower()
	return err != nil || !site.batteryChargeHeadroom(power)
}

// batteryGiveWay takes what this cycle's setpoint lowers off the circuit's power and
// current, so a charging battery is throttled before evcc stops it. A battery that does
// not follow stops a cycle later, the setpoint does not fall again then.
func (site *Site) batteryGiveWay(power, current float64) (float64, float64) {
	if site.GetBatteryMode() != api.BatteryCharge {
		return power, current
	}

	s := site.peak()
	s.mu.Lock()
	defer s.mu.Unlock()

	return power - s.chargeGiveWay, current - grid.PowerToCurrent(s.chargeGiveWay, site.lmBatteryPhases())
}

// batteryCircuitOver reports whether the circuit the battery charges on is over its limit.
// The battery gives way in this cycle, the loadpoints do not have to as well.
func (site *Site) batteryCircuitOver() bool {
	if !site.batteryCircuitManaged() {
		return false
	}

	maxPower, maxCurrent := site.circuit.EffectiveMaxPower(), site.circuit.GetMaxCurrent()
	if site.chargePowerControlled() {
		// the setpoint follows the budget of the running quarter hour too, see batteryChargeSetpoint
		maxPower = lm.MaxPower(site.circuit)
	}

	return maxPower > 0 && site.circuit.GetChargePower() > maxPower ||
		maxCurrent > 0 && site.circuit.GetMaxPhaseCurrent() > maxCurrent
}

// releaseGridCharge stops grid charging through the entity
func (site *Site) releaseGridCharge() {
	site.writeChargeValue(0)
}

// minGridChargePower is the smallest grid charge setpoint worth switching the
// battery into charge mode for, the ui has the same (gridChargeMode.ts)
const minGridChargePower = 500.0

// peakChargeMargin keeps the trimmed setpoint below the peak limit, as evcc's circuit
// check stops charging at the first watt above it
const peakChargeMargin = 100.0

// batteryStartPower is the charge power evcc's circuit check needs room for: the setpoint
// trimmed to the peak limit with an entity, at most evcc's power (the batteries that are
// not exempt), else evcc's power.
func (site *Site) batteryStartPower(power float64) float64 {
	if site.chargePowerControlled() {
		if p := site.batteryChargeSetpoint(); p > 0 {
			return min(p, power)
		}
	}

	return power
}

// batteryChargeSetpoint returns the grid charge power for a battery whose charge
// power is set through an entity: the expected charge power, trimmed to what fits
// below the peak limit, the fork's and the one in evcc's circuit check; 0 when less than the minimum is left.
func (site *Site) batteryChargeSetpoint() float64 {
	power := site.lmBatteryChargePower()
	if power <= 0 {
		site.lms().warnOnce.Do(func() {
			site.log.WARN.Println("battery grid charge: power unknown, set the battery's grid charge power (or its maximum charge and discharge power) - grid charging stays off until then")
		})
		return 0
	}

	if headroom, ok := site.peakChargeHeadroom(); ok {
		power = min(power, headroom)
	}

	// the same limit in evcc's circuit check with the quarter hour's budget, on the circuit's meter
	if target := site.getGridPeakLimit(); target > 0 && site.batteryCircuitManaged() {
		others := site.circuit.GetChargePower() + site.state().battery.Power // without the battery
		power = min(power, target-others-peakChargeMargin)
	}

	power = math.Floor(power)
	if power < minGridChargePower {
		return 0
	}

	return power
}

// batterySocRead returns the battery soc and whether any battery returned one in
// its last read; without one no decision may be taken from it.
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
	s := site.lms()
	return site.setSocGridCharge(keys.BatterySocGridChargeStart, "start", &s.socChargeStart, soc, validSocStart,
		func() error { return validSocPair(soc, s.socChargeStop) })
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
	s := site.lms()
	return site.setSocGridCharge(keys.BatterySocGridChargeStop, "stop", &s.socChargeStop, soc, validSocStop,
		func() error { return validSocPair(s.socChargeStart, soc) })
}

// setSocGridCharge sets one of the two thresholds, field. pair checks it against
// the other one and runs under the lock.
func (site *Site) setSocGridCharge(key, name string, field *float64, soc float64, valid func(float64) error, pair func() error) error {
	if !site.hasBatteryControl() {
		return ErrBatteryControlNotAvailable
	}

	if err := valid(soc); err != nil {
		return err
	}

	s := site.lms()

	s.mu.Lock()
	if err := pair(); err != nil {
		s.mu.Unlock()
		return err
	}
	changed := *field != soc
	*field = soc
	s.mu.Unlock()

	if changed {
		site.log.DEBUG.Println("set battery soc grid charge "+name+":", soc)
		settings.SetFloat(key, soc)
		site.publish(key, soc)
		site.Optimize() // custom: the optimizer inputs changed, see core/site_optimizer_lm.go
	}

	return nil
}

//
// shed priorities
//

const lmMaxPriority = 10

// lmPriority is a load's shed priority as published to the ui
type lmPriority struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	Priority int    `json:"priority"`
}

// lmLoadName returns the loadpoint's config name, e.g. db:3, empty for an unknown load
func (site *Site) lmLoadName(l lm.Load) string {
	if lp, ok := l.(*Loadpoint); ok {
		for _, dev := range config.Loadpoints().Devices() {
			if dev.Instance() == loadpoint.API(lp) {
				return dev.Config().Name
			}
		}
	}

	return ""
}

// lmPriorities returns the loadpoints on a circuit with their effective priority
func (site *Site) lmPriorities() []lmPriority {
	res := make([]lmPriority, 0)

	for _, dev := range config.Loadpoints().Devices() {
		lp, ok := dev.Instance().(*Loadpoint)
		if !ok || lp.GetCircuit() == nil {
			continue
		}

		res = append(res, lmPriority{
			Name:     dev.Config().Name,
			Title:    lp.GetTitle(),
			Priority: lp.LmPriority(),
		})
	}

	return res
}

func (site *Site) publishLmPriorities() {
	site.publish(keys.LmPriorities, site.lmPriorities())
}

// SetLmPriority sets a loadpoint's upstream priority, which also ranks pv surplus
// and plans. Lower is shed first.
func (site *Site) SetLmPriority(name string, prio int) error {
	if prio < 0 || prio > lmMaxPriority {
		return fmt.Errorf("priority must be between 0 and %d", lmMaxPriority)
	}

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
