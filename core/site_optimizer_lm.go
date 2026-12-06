package core

// Custom extension: the fork's settings as optimizer inputs, see
// site_optimizer_gate.go for the gate the automatic mode passes.
//
// Inputs, not overrides: what the optimizer has to respect goes into its
// request, so its plan already contains it, in the advisory as well as in the
// automatic mode:
//
//   - peak shaving: the peak limit as hard grid import limit, the reserve as
//     the home battery's minimum soc; below it the battery only covers peaks,
//     see site_optimizer_reserve_pass.go
//   - soc-based grid charging: the start soc as minimum soc; while charging
//     runs the stop soc as goal once charged, with peak shaving only with the
//     room below the limit; where it starts later see site_optimizer_soc_pass.go
//   - grid charging the load management currently refuses is not offered
//     (charge_from_grid off)
//   - load management: a loadpoint plans with at most its circuits' power and
//     current, and the priorities rank the batteries (c_priority)
//   - snow on pv: no solar yield, see site_snow.go
//   - a price tariff set as planner tariff is the grid price the optimizer
//     plans with, statistics keep the grid tariff
//
// Without circuits, peak shaving, soc-based grid charging and snow on pv the request is
// unchanged.

import (
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/util/config"
	"github.com/evcc-io/evcc/util/grid"
	optimizer "github.com/evcc-io/optimizer/client"
)

// defaultGridChargeWindow is how long the optimizer may take to reach the stop
// soc of running soc-based grid charging
const defaultGridChargeWindow = 3 * time.Hour

// gridChargeWindow returns the grid charge window
func (site *Site) gridChargeWindow() time.Duration {
	if v := site.advanced().GridChargeWindow; v != nil {
		return time.Duration(*v * float64(time.Hour))
	}
	return defaultGridChargeWindow
}

// optimizerPriority maps a priority 0-10 onto the optimizer's 0-2
func optimizerPriority(prio int) int {
	switch {
	case prio >= 7:
		return 2
	case prio >= 4:
		return 1
	default:
		return 0
	}
}

// optimizerGridTariff returns the tariff the optimizer plans the grid price
// with: a price tariff set as planner tariff that has rates, else the grid
// tariff as upstream.
// Lets a fixed planning price above the real one make discharging pay where the
// real prices are too close to the feed-in price.
func (site *Site) optimizerGridTariff() api.Tariff {
	site.RLock()
	defer site.RUnlock()

	if site.tariffs == nil {
		return nil
	}

	if t := site.tariffs.Planner; t != nil {
		switch t.Type() {
		case api.TariffTypePriceStatic, api.TariffTypePriceDynamic, api.TariffTypePriceForecast:
			// without rates the optimizer would fail on too few slots
			if len(currentRates(t)) > 0 {
				return t
			}
			site.log.DEBUG.Println("optimizer: planner tariff has no rates, using the grid tariff")
		}
	}

	return site.tariffs.Get(api.TariffUsageGrid)
}

// lmPrecondition caps the late charging window evcc adds to the home draw at what
// the circuits of the loadpoint let it charge, like its demand below. It returns
// the remaining window per slot in Wh: the vehicle's own charging, not home draw.
func (site *Site) lmPrecondition(req *optimizer.OptimizationInput, batteries []optimizerBattery, lmActive bool) []float32 {
	ts := &req.TimeSeries
	res := make([]float32, len(ts.Gt))
	if len(ts.Dt) == 0 {
		return res
	}
	first := time.Duration(ts.Dt[0]) * time.Second

	for _, b := range batteries {
		if b.detail.precondition == nil || b.detail.loadpoint == nil || *b.detail.loadpoint >= len(site.loadpoints) {
			continue
		}

		var power float64
		if lp := site.loadpoints[*b.detail.loadpoint]; lmActive && lp != nil {
			power = circuitPower(lp.GetCircuit(), lp.MaxActivePhases())
		}

		for j, v := range prorate(b.detail.precondition, first) {
			if j >= len(res) || j >= len(ts.Dt) {
				break
			}
			if c := float32(power) * float32(ts.Dt[j]) / 3600; power > 0 && v > c {
				ts.Gt[j] -= v - c
				v = c
			}
			res[j] += v
		}
	}

	return res
}

// applyLmOptimizerInputs adds the fork's settings to the optimizer request
func (site *Site) applyLmOptimizerInputs(req *optimizer.OptimizationInput, batteries []optimizerBattery) {
	site.applySnowCover(req)
	site.applyTripInputs(batteries, time.Now())

	lmActive := len(config.Circuits().Devices()) > 0
	precondition := site.lmPrecondition(req, batteries, lmActive)
	site.setPlanHomeForecast(*req, site.planPower().now(), precondition) // the home draw the charge planner expects, see site_planpower.go
	peakOn, limit, reserve := site.peakShavingConfigured()

	s := site.lms()
	s.mu.Lock()
	s.pending = true
	s.pendingFloorRaised = false
	s.pendingPlan = nil
	s.mu.Unlock()

	if peakOn && limit > 0 && (req.Grid.PMaxImp == 0 || float32(limit) < req.Grid.PMaxImp) {
		req.Grid.PMaxImp = float32(limit)
	}

	// several home batteries share the grid charge power by capacity
	var total float32
	for i := range batteries {
		if b := &batteries[i]; b.detail.Type == batteryTypeBattery {
			site.applyBatteryIdent(&b.cfg, &b.detail)
			total += max(b.cfg.SCapacity, 0)
		}
	}

	for i := range batteries {
		b := &batteries[i]

		switch b.detail.Type {
		case batteryTypeBattery:
			share := float32(1)
			if total > 0 && b.cfg.SCapacity > 0 {
				share = b.cfg.SCapacity / total
			}
			site.applyLmBatteryInputs(&b.cfg, req, peakOn, limit, reserve, share)

			if lmActive && site.lmBatteryCircuit() != nil {
				b.cfg.CPriority = optimizerPriority(site.lmm().Priority(site.lmBattery()))
			}

		case batteryTypeLoadpoint, batteryTypeVehicle:
			if !lmActive || b.detail.loadpoint == nil || *b.detail.loadpoint >= len(site.loadpoints) {
				continue
			}

			lp := site.loadpoints[*b.detail.loadpoint]
			if lp == nil {
				continue
			}

			if power := circuitPower(lp.GetCircuit(), lp.MaxActivePhases()); power > 0 && float32(power) < b.cfg.CMax {
				// below the minimum the circuit cannot charge it at all
				if float32(power) < b.cfg.CMin {
					b.cfg.CMin, b.cfg.CMax = 0, 0
					b.cfg.PDemand = nil
				} else {
					b.cfg.CMax = float32(power)
					// a planned fixed demand cannot exceed what the circuit lets it charge
					for j, dt := range req.TimeSeries.Dt {
						if j < len(b.cfg.PDemand) {
							b.cfg.PDemand[j] = min(b.cfg.PDemand[j], b.cfg.CMax*float32(dt)/3600)
						}
					}
				}
			}

			b.cfg.CPriority = optimizerPriority(site.lmm().Priority(lp))
		}
	}
}

// circuitPower returns the lowest power limit of a circuit and its parents, 0
// without any. A current limit counts with the phases the loadpoint charges on.
func circuitPower(c api.Circuit, phases int) float64 {
	var res float64
	for ; c != nil; c = c.GetParent() {
		if p := circuitLimit(c, phases); p > 0 && (res == 0 || p < res) {
			res = p
		}
	}
	return res
}

// circuitLimit returns the limit of one circuit, its power or its current on the
// given phases, whichever is lower, 0 without any
func circuitLimit(c api.Circuit, phases int) float64 {
	p := c.GetMaxPower()
	if i := c.GetMaxCurrent(); i > 0 && phases > 0 && grid.Voltage > 0 {
		if pi := grid.CurrentToPower(i, phases); p <= 0 || pi < p {
			p = pi
		}
	}
	return p
}

// applyLmBatteryInputs sets the home battery's minimum soc and grid charge goals,
// share is its part of the capacity of all home batteries
func (site *Site) applyLmBatteryInputs(bat *optimizer.BatteryConfig, req *optimizer.OptimizationInput, peakOn bool, limit, reserve float64, share float32) {
	if bat.SCapacity <= 0 {
		return
	}

	dt := req.TimeSeries.Dt
	top := bat.SMax // upstream sets it to the capacity when there are no soc limits

	wh := func(soc float64) float32 { return bat.SCapacity * float32(soc) / 100 }

	plan := site.newLmPlan(*bat, share)
	if req.EtaC > 0 {
		plan.etaC = req.EtaC
	}
	if req.EtaD > 0 {
		plan.etaD = req.EtaD
	}
	var floor float32
	if peakOn {
		floor = wh(reserve)
		plan.reserve, plan.limit = floor, float32(limit)
	}

	s := site.lms()

	s.mu.Lock()
	socOn, start, stop, running := s.socChargeEnabled, s.socChargeStart, s.socChargeStop, s.socChargeRunning
	s.mu.Unlock()

	if site.lmGridChargeBlocked() {
		bat.ChargeFromGrid = false
	}

	// the optimizer binds a goal from step 1 on and ignores one in step 0, so a
	// goal the battery reaches within the current step is set for step 1
	setGoal := func(i int, goal float32) {
		if i = max(i, firstGoalStep); i >= len(dt) {
			return
		}
		if len(bat.SGoal) != len(dt) {
			bat.SGoal = make([]float32, len(dt))
		}
		bat.SGoal[i] = max(bat.SGoal[i], goal)
		plan.grid = append(plan.grid, lmGridGoal{slot: i, level: goal})
	}

	if socOn && bat.ChargeFromGrid {
		floor = max(floor, wh(start))

		// while it runs the charge as the fork does it, slot by slot up to the
		// stop soc, so the plan charges now as well; where it starts later is
		// found by a second pass, see site_optimizer_soc_pass.go
		if goal := min(wh(stop), top); running && goal > bat.SInitial {
			if levels, i := plan.chargeLevels(req.TimeSeries, *bat, 0, bat.SInitial, goal, nil); i >= 0 {
				if plan.limit <= 0 {
					i = min(i, slotAfter(dt, site.gridChargeWindow()))
					levels = capLevels(levels, 0, i, goal)
				}
				for j, v := range levels[:len(levels)-1] {
					bat.SGoal = setLevel(bat.SGoal, len(dt), j, v)
				}
				setGoal(i, goal)
			}
		}
	}

	// one-time grid charging: the target by the chosen time, or as early as
	// the charge power can reach it, see site_lm_once.go. With peak shaving
	// only what the room below the limit allows.
	if o := site.gridChargeOnce(); o.Target > 0 && bat.ChargeFromGrid {
		if goal := min(wh(o.Target), top); goal > bat.SInitial {
			// right away, also once the time has passed
			rightAway := o.Until.IsZero() || time.Until(o.Until) <= 0
			d := time.Until(o.Until)
			if o.Until.IsZero() {
				d = site.onceRequiredDuration(o.Target, float64(bat.SInitial/bat.SCapacity*100))
				// unknown grid charge power: the battery's maximum charge power
				if d <= 0 && bat.CMax > 0 {
					d = time.Duration(float64(goal-bat.SInitial) / (float64(bat.CMax) * float64(plan.etaC)) * float64(time.Hour))
				}
			}
			i := max(slotAfter(dt, max(d, 0)), firstGoalStep)
			if plan.limit > 0 {
				if rightAway {
					if j := plan.chargeSlot(req.TimeSeries, *bat, 0, bat.SInitial, goal, nil); j >= 0 {
						i = max(i, j)
					} else {
						i = len(dt) - 1
						goal = min(goal, plan.chargeBy(req.TimeSeries, *bat, bat.SInitial, i))
					}
				} else {
					goal = min(goal, plan.chargeBy(req.TimeSeries, *bat, bat.SInitial, i))
				}
			}
			if goal > bat.SInitial {
				setGoal(i, goal)
			}
		}
	}

	plan.target = min(floor, top)

	// never above the current soc, the optimizer cannot start below its minimum
	if floor = min(floor, bat.SInitial); floor > bat.SMin {
		bat.SMin = floor

		s.mu.Lock()
		s.pending, s.pendingFloorRaised = true, true
		s.mu.Unlock()
	}
	plan.floor0 = bat.SMin

	s.mu.Lock()
	s.pending, s.pendingPlan = true, &plan
	s.mu.Unlock()
}

// commitLmOptimizerInputs takes over floorRaised and plan of the request the
// optimizer just answered, see applyLmOptimizerInputs
func (site *Site) commitLmOptimizerInputs() {
	s := site.lms()
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.pending {
		s.floorRaised, s.plan = s.pendingFloorRaised, s.pendingPlan
		s.pending, s.pendingPlan = false, nil
	}
}

// lmForecastLowest keeps the forecast from calling the battery empty when it
// only reaches the floor set here (reserve, start soc), see
// batteryForecastSocExtremes
func (site *Site) lmForecastLowest(low *batteryForecastSlot) *batteryForecastSlot {
	s := site.lms()

	s.mu.Lock()
	raised := s.floorRaised
	s.mu.Unlock()

	if low != nil && low.limit && raised {
		low.limit = false
	}
	return low
}

// setLevel raises the goal of slot i to v, the goals sized to n steps
func setLevel(goals []float32, n, i int, v float32) []float32 {
	if len(goals) != n {
		goals = make([]float32, n)
	}
	if i < n {
		goals[i] = max(goals[i], v)
	}
	return goals
}

// firstGoalStep is the first time step the optimizer binds a goal soc in
const firstGoalStep = 1

// slotAfter returns the index of the time step in which d has passed
func slotAfter(dt []int, d time.Duration) int {
	var elapsed time.Duration
	for i, s := range dt {
		elapsed += time.Duration(s) * time.Second
		if elapsed >= d {
			return i
		}
	}
	return max(0, len(dt)-1)
}

// peakShavingConfigured returns whether peak shaving is on and set up, with
// its limit and reserve soc
func (site *Site) peakShavingConfigured() (bool, float64, float64) {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.enabled && s.configured(), s.limit, s.effectiveReserve()
}

// lmGridChargeBlocked reports without side effects whether grid charging is
// currently refused: held off after load management shed it, or without a
// known charge power on a circuit, without the phases a current limit needs or
// on a circuit that is gone. A peak pausing it is not: that holds only
// while the demand exceeds the limit, which the import limit already plans.
func (site *Site) lmGridChargeBlocked() bool {
	// refused every cycle until the user sets the phases or the name is removed
	if site.circuitOrphan() || site.phasesMissing() {
		return true
	}

	if site.lmBatteryCircuit() == nil {
		return false
	}

	if power, _ := site.lmBatteryChargePower(); power <= 0 {
		return true
	}

	s := site.lms()
	s.mu.Lock()
	shedUntil := s.batteryShedUntil
	s.mu.Unlock()

	return time.Now().Before(shedUntil)
}
