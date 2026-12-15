package core

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/lm"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util"
	optimizer "github.com/evcc-io/optimizer/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// staticPlan sets evcc's single plan of the vehicle
func (f tripFixture) staticPlan(soc int, at time.Time) {
	settings.SetTime("vehicle."+tripVehicleName+"."+keys.PlanTime, at)
	settings.SetInt("vehicle."+tripVehicleName+"."+keys.PlanSoc, int64(soc))
}

// tripOptimizer is a vehicle battery as optimizerRequest builds it: the plan goals of the
// loadpoint set at their slots
func (f tripFixture) tripOptimizer(t *testing.T) (*Site, []optimizerBattery, int) {
	t.Helper()

	const minLen = 96
	idx := 0
	site := &Site{log: util.NewLogger("trips"), loadpoints: []*Loadpoint{f.lp}}

	bat := optimizer.BatteryConfig{SCapacity: 84000, SInitial: float32(socToWh(84, 50)), SMax: 84000}
	now := f.clk.Now()
	for _, g := range f.lp.GetSocPlanGoals() {
		if slot := planSlot(now, g.Time); slot >= 0 && slot < minLen {
			setPlanGoal(&bat, minLen, slot, socToWh(84, float64(g.Soc)))
		}
	}

	return site, []optimizerBattery{{cfg: bat, detail: batteryDetail{Type: batteryTypeVehicle, loadpoint: &idx}}}, minLen
}

// TestTripOptimizerRaisesGoalAfterReturn is the example of the issue: 12:00 at 50 %, a
// trip from 14:00 to 18:00 takes 20 %, the plan wants 45 % at 07:00. The optimizer is given
// 65 % at 07:00 so it may charge at noon, and 40 % (20 reserve + 20) at the departure.
func TestTripOptimizerRaisesGoalAfterReturn(t *testing.T) {
	f := newTripFixture(t)
	f.clk.Set(time.Date(2026, 12, 5, 12, 0, 0, 0, f.loc))

	trip := lm.Trip{Id: 1, Occasion: lm.OccasionShopping, Active: true, Percent: 20,
		Start: time.Date(2026, 12, 5, 14, 0, 0, 0, f.loc), End: time.Date(2026, 12, 5, 18, 0, 0, 0, f.loc)}
	f.setup(t, "", trip)
	f.staticPlan(45, time.Date(2026, 12, 6, 7, 0, 0, 0, f.loc))

	site, batteries, minLen := f.tripOptimizer(t)
	now := f.clk.Now()
	depart := planSlot(now, time.Date(2026, 12, 5, 14, 0, 0, 0, f.loc))
	morning := planSlot(now, time.Date(2026, 12, 6, 7, 0, 0, 0, f.loc))

	bat := batteries[0].cfg
	require.Equal(t, float32(socToWh(84, 40)), bat.SGoal[depart], "before: the goal at the departure")
	require.Equal(t, float32(socToWh(84, 45)), bat.SGoal[morning], "before: the plan")

	site.applyTripInputs(batteries, now)

	got := batteries[0].cfg
	assert.Len(t, got.SGoal, minLen)
	assert.InDelta(t, socToWh(84, 40), got.SGoal[depart], 1, "the departure is not raised")
	assert.InDelta(t, socToWh(84, 65), got.SGoal[morning], 1, "45 % + the 20 % of the trip")
	assert.GreaterOrEqual(t, got.SMax, got.SGoal[morning])

	// the page shows the real goals and the energy added to the goals after the return
	detail := batteries[0].detail.Trips
	require.NotNil(t, detail)
	require.Len(t, detail.Entries, 1)
	assert.Equal(t, 40, detail.Entries[0].Goal)
	assert.Equal(t, 20, detail.Entries[0].Percent)
	assert.Equal(t, 20, detail.Entries[0].Reserve)
	assert.InDelta(t, socToWh(84, 20), detail.Raised, 1)
}

func TestTripOptimizerGoalBeforeReturnStays(t *testing.T) {
	f := newTripFixture(t)

	// a plan goal at 16:00 lies inside the trip (14:00 to 18:00): it moves to the departure
	// in the plans, so no goal is left in it and nothing is raised there
	trip := lm.Trip{Id: 1, Occasion: lm.OccasionShopping, Active: true, Percent: 20,
		Start: time.Date(2026, 12, 5, 14, 0, 0, 0, f.loc), End: time.Date(2026, 12, 5, 18, 0, 0, 0, f.loc)}
	f.setup(t, "", trip)
	f.staticPlan(70, time.Date(2026, 12, 5, 16, 0, 0, 0, f.loc))

	site, batteries, _ := f.tripOptimizer(t)
	now := f.clk.Now()
	depart := planSlot(now, trip.Start)
	assert.InDelta(t, socToWh(84, 70), batteries[0].cfg.SGoal[depart], 1, "the plan is at the departure")

	site.applyTripInputs(batteries, now)
	assert.InDelta(t, socToWh(84, 70), batteries[0].cfg.SGoal[depart], 1, "not raised: the vehicle is not back yet")
}

func TestTripOptimizerWithoutEntriesChangesNothing(t *testing.T) {
	f := newTripFixture(t)
	f.staticPlan(45, time.Date(2026, 12, 6, 7, 0, 0, 0, f.loc))

	site, batteries, _ := f.tripOptimizer(t)
	before := append([]float32(nil), batteries[0].cfg.SGoal...)
	smax := batteries[0].cfg.SMax

	site.applyTripInputs(batteries, f.clk.Now())

	assert.Equal(t, before, batteries[0].cfg.SGoal)
	assert.Equal(t, smax, batteries[0].cfg.SMax)
	assert.Nil(t, batteries[0].detail.Trips)

	// other batteries and a vehicle without its loadpoint are left alone
	none := 5
	other := []optimizerBattery{
		{detail: batteryDetail{Type: batteryTypeBattery, Name: "bat"}},
		{detail: batteryDetail{Type: batteryTypeVehicle, loadpoint: &none}},
		{detail: batteryDetail{Type: batteryTypeVehicle}},
	}
	site.applyTripInputs(other, f.clk.Now())
	for _, b := range other {
		assert.Nil(t, b.detail.Trips)
	}
}

// TestTripOptimizerHookRuns: the fork's hook in the request calls it
func TestTripOptimizerHookRuns(t *testing.T) {
	f := newTripFixture(t)
	f.clk.Set(time.Now().Truncate(time.Hour))

	trip := lm.Trip{Id: 1, Occasion: lm.OccasionTrip, Active: true, Percent: 20,
		Start: f.clk.Now().Add(2 * time.Hour), End: f.clk.Now().Add(6 * time.Hour)}
	f.setup(t, "", trip)

	site, batteries, _ := f.tripOptimizer(t)
	req := optimizer.OptimizationInput{}
	site.applyLmOptimizerInputs(&req, batteries)

	require.NotNil(t, batteries[0].detail.Trips)
}

// raiseFixture is a vehicle battery of 60 kWh with goals at the given slots (percent)
func raiseFixture(goals map[int]float64) optimizer.BatteryConfig {
	bat := optimizer.BatteryConfig{SCapacity: 60000, SMax: 60000}
	for slot, soc := range goals {
		setPlanGoal(&bat, 96, slot, socToWh(60, soc))
	}
	return bat
}

func raiseOcc(now time.Time, depart, ret int, percent int) tripOccurrence {
	slot := 15 * time.Minute
	eos := now.Truncate(slot).Add(slot)
	return tripOccurrence{
		Occurrence: lm.Occurrence{Depart: eos.Add(time.Duration(depart) * slot), Return: eos.Add(time.Duration(ret) * slot)},
		Percent:    percent,
	}
}

// a trip under way or past is not counted again: its energy is already out of the battery
func TestRaiseGoalsIgnoresTripsThatBegan(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	for name, o := range map[string]tripOccurrence{
		"under way": {Occurrence: lm.Occurrence{Depart: now.Add(-time.Hour), Return: now.Add(2 * time.Hour)}, Percent: 20},
		"past":      {Occurrence: lm.Occurrence{Depart: now.Add(-5 * time.Hour), Return: now.Add(-time.Hour)}, Percent: 20},
	} {
		bat := raiseFixture(map[int]float64{40: 50})
		raised := raiseGoalsAfterTrips(&bat, []tripOccurrence{o}, 60, now)
		assert.Zero(t, raised, name)
		assert.InDelta(t, socToWh(60, 50), bat.SGoal[40], 1, name)
	}

	// one that has not begun does
	bat := raiseFixture(map[int]float64{40: 50})
	raised := raiseGoalsAfterTrips(&bat, []tripOccurrence{raiseOcc(now, 4, 12, 20)}, 60, now)
	assert.InDelta(t, socToWh(60, 20), raised, 1)
	assert.InDelta(t, socToWh(60, 70), bat.SGoal[40], 1)
}

// Monday and Tuesday: the departure of the second trip is raised by the first, the first
// departure stays
func TestRaiseGoalsDepartureOfNextTripRaised(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	bat := raiseFixture(map[int]float64{4: 40, 40: 40, 44: 80})
	occ := []tripOccurrence{raiseOcc(now, 4, 12, 20), raiseOcc(now, 40, 48, 20)}
	raised := raiseGoalsAfterTrips(&bat, occ, 60, now)

	assert.InDelta(t, socToWh(60, 40), bat.SGoal[4], 1, "the first departure is its own")
	assert.InDelta(t, socToWh(60, 60), bat.SGoal[40], 1, "the second departure carries the first trip")
	assert.InDelta(t, socToWh(60, 100), bat.SGoal[44], 1, "80 + both trips, capped at 100")
	assert.InDelta(t, socToWh(60, 20), raised, 1, "the first trip took 20 %, the second nothing more at 100 %")
}

// 90 % and a trip of 40 %: no more than the battery holds, s_max stays within the capacity
func TestRaiseGoalsCapsAtCapacity(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	bat := raiseFixture(map[int]float64{40: 90})
	raised := raiseGoalsAfterTrips(&bat, []tripOccurrence{raiseOcc(now, 4, 12, 40)}, 60, now)

	assert.InDelta(t, 60000, bat.SGoal[40], 1)
	assert.LessOrEqual(t, bat.SMax, float32(60000))
	assert.InDelta(t, socToWh(60, 10), raised, 1, "only what was added")
}

// TestRaiseGoalsRaisesCaps: evcc caps the state at an earlier plan below the goal of a later
// one. The cap rises with the goal in its slot, else the optimizer keeps the cap and leaves
// out the energy of the trip. Caps before the return and slots without a cap (0) stay.
func TestRaiseGoalsRaisesCaps(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	bat := raiseFixture(map[int]float64{40: 80, 90: 100})
	setPlanCap(&bat, 96, 2, socToWh(60, 50))
	setPlanCap(&bat, 96, 40, socToWh(60, 80))
	raiseGoalsAfterTrips(&bat, []tripOccurrence{raiseOcc(now, 4, 12, 15)}, 60, now)

	assert.InDelta(t, socToWh(60, 95), bat.SGoal[40], 1)
	assert.InDelta(t, bat.SGoal[40], bat.SCap[40], 1, "the cap leaves room for the goal")
	assert.InDelta(t, socToWh(60, 50), bat.SCap[2], 1, "before the return")
	assert.Zero(t, bat.SCap[41], "no cap stays no cap")

	// a cap without any goal, and no more than the battery holds
	only := optimizer.BatteryConfig{SCapacity: 60000, SMax: 60000}
	setPlanCap(&only, 96, 40, socToWh(60, 90))
	assert.Zero(t, raiseGoalsAfterTrips(&only, []tripOccurrence{raiseOcc(now, 4, 12, 15)}, 60, now))
	assert.InDelta(t, 60000, only.SCap[40], 1)
}
