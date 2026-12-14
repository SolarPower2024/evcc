package core

import (
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/lm"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const tripVehicleName = "tripcar"

// tripFixture is a loadpoint with a vehicle of 84 kWh at a quiet Saturday 12:00 in Vienna
type tripFixture struct {
	lp  *Loadpoint
	v   *api.MockVehicle
	clk *clock.Mock
	loc *time.Location
}

func newTripFixture(t *testing.T) tripFixture {
	t.Helper()
	noSettingsDB(t)

	config.Reset()
	t.Cleanup(config.Reset)

	loc, err := time.LoadLocation("Europe/Vienna")
	require.NoError(t, err)

	// the entries are read in the time zone of the instance
	local := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = local })

	ctrl := gomock.NewController(t)
	v := api.NewMockVehicle(ctrl)
	v.EXPECT().Capacity().Return(84.0).AnyTimes()
	v.EXPECT().Features().Return(nil).AnyTimes()
	v.EXPECT().GetTitle().Return("Trip car").AnyTimes()
	v.EXPECT().Phases().Return(0).AnyTimes()

	require.NoError(t, config.Vehicles().Add(
		config.NewStaticDevice(config.Named{Name: tripVehicleName}, api.Vehicle(v)),
	))

	for _, key := range []string{tripsKey(tripVehicleName), tripSourceKey(tripVehicleName), tripConsumKey(tripVehicleName), tripRangeKey(tripVehicleName), "vehicle." + tripVehicleName + "." + keys.RepeatingPlans, "vehicle." + tripVehicleName + "." + keys.MinSoc, "vehicle." + tripVehicleName + "." + keys.PlanTime, "vehicle." + tripVehicleName + "." + keys.PlanSoc} {
		_ = settings.Delete(key)
		t.Cleanup(func() { _ = settings.Delete(key) })
	}

	clk := clock.NewMock()
	clk.Set(time.Date(2026, 12, 5, 12, 0, 0, 0, loc)) // Saturday

	lp := NewLoadpoint(util.NewLogger("foo"), nil)
	lp.clock = clk
	lp.vehicle = v
	lp.vehicleSoc = 50

	return tripFixture{lp: lp, v: v, clk: clk, loc: loc}
}

// workdays is a repeating entry Mo-Fr 07:30 - 17:30
func (f tripFixture) workdays(km float64, roundTrip bool) lm.Trip {
	return lm.Trip{Id: 1, Occasion: lm.OccasionWork, Active: true, Weekdays: []int{1, 2, 3, 4, 5},
		Time: "07:30", EndTime: "17:30", Km: km, RoundTrip: roundTrip}
}

func (f tripFixture) setup(t *testing.T, source string, trips ...lm.Trip) {
	t.Helper()
	require.NoError(t, saveTrips(tripVehicleName, trips))
	if source != "" {
		settings.SetString(tripSourceKey(tripVehicleName), source)
	}
}

// withSessions makes the sessions of the vehicle those given
func withSessions(t *testing.T, pts []lm.SessionPoint) {
	t.Helper()
	old := tripSessions
	tripSessions = func(string, time.Time) []lm.SessionPoint { return pts }
	t.Cleanup(func() { tripSessions = old })
}

// 28 kWh per 100 km in a car of 84 kWh is 3 km per percent
func (f tripFixture) fixed3() {
	settings.SetFloat(tripConsumKey(tripVehicleName), 28)
}

func TestTripPlansWithoutEntriesChangeNothing(t *testing.T) {
	f := newTripFixture(t)

	// evcc's own plans only, and the hook neither adds nor moves nor asks the vehicle for more
	require.NoError(t, settings.SetJson("vehicle."+tripVehicleName+"."+keys.RepeatingPlans, []api.RepeatingPlan{
		{Weekdays: []int{1}, Time: "07:00", Soc: 60, Active: true},
	}))

	// evcc reads its repeating plans against the loadpoint's clock in the site's time zone
	next, err := util.NextOccurrences(f.lp.clock.Now(), []int{1}, "07:00", 1)
	require.NoError(t, err)
	require.NotEmpty(t, next)

	plans := f.lp.vehiclePlans(f.v, 1)
	require.Len(t, plans, 1)
	assert.Equal(t, plan{Id: 2, Soc: 60, End: next[0]}, plans[0])

	in := []plan{{Id: 1, Soc: 80, End: f.clk.Now().Add(time.Hour)}}
	assert.Equal(t, in, f.lp.tripPlans(f.v, 1, in), "the plans as they came")

	// a list that is empty or unreadable is no list
	require.NoError(t, settings.SetJson(tripsKey(tripVehicleName), []lm.Trip{}))
	assert.Equal(t, in, f.lp.tripPlans(f.v, 1, in))
	settings.SetString(tripsKey(tripVehicleName), "not json")
	assert.Equal(t, in, f.lp.tripPlans(f.v, 1, in))
}

func TestTripGoalAtDeparture(t *testing.T) {
	f := newTripFixture(t)
	f.fixed3()
	// 60 km at 3 km per percent is 20 %, reserve 20 %: leave with 40 %
	f.setup(t, lm.SourceFixed, f.workdays(60, false))

	plans := f.lp.vehiclePlans(f.v, 1)
	require.Len(t, plans, 1)
	assert.Equal(t, plan{Id: tripPlanBase + 1, Soc: 40, End: time.Date(2026, 12, 7, 7, 30, 0, 0, f.loc)}, plans[0])

	// the plan goals of the optimizer see it, too
	goals := f.lp.GetSocPlanGoals()
	require.NotEmpty(t, goals)
	assert.Equal(t, 40, goals[0].Soc)
	assert.Equal(t, time.Date(2026, 12, 7, 7, 30, 0, 0, f.loc), goals[0].Time)

	// and evcc picks it as the next plan while the vehicle is below it
	f.lp.vehicleSoc = 30
	next := f.lp.nextActivePlan(1e4, plans)
	require.NotNil(t, next)
	assert.Equal(t, 40, next.Soc)
	assert.Equal(t, tripPlanBase+1, next.Id)

	f.lp.vehicleSoc = 45
	assert.Nil(t, f.lp.nextActivePlan(1e4, plans), "reached: nothing to charge")
}

func TestTripGoalRoundTripReserveAndCap(t *testing.T) {
	f := newTripFixture(t)
	f.fixed3()

	// 25 km there and back = 50 km = 17 %; the vehicle's minimum soc 25 % is the reserve
	settings.SetInt("vehicle."+tripVehicleName+"."+keys.MinSoc, 25)
	f.setup(t, lm.SourceFixed, f.workdays(25, true))
	plans := f.lp.vehiclePlans(f.v, 1)
	require.Len(t, plans, 1)
	assert.Equal(t, 42, plans[0].Soc)

	// an own reserve wins
	trip := f.workdays(25, true)
	trip.ArrivalSoc = 30
	f.setup(t, lm.SourceFixed, trip)
	assert.Equal(t, 47, f.lp.vehiclePlans(f.v, 1)[0].Soc)

	// at most 100 %
	f.setup(t, lm.SourceFixed, f.workdays(300, false))
	assert.Equal(t, 100, f.lp.vehiclePlans(f.v, 1)[0].Soc)
}

func TestTripWithoutKmIsNoGoal(t *testing.T) {
	f := newTripFixture(t)
	f.setup(t, "", f.workdays(0, true))

	assert.Empty(t, f.lp.vehiclePlans(f.v, 1), "an absence alone sets no goal")

	// percent entered directly
	trip := f.workdays(0, true)
	trip.Percent = 15
	f.setup(t, "", trip)
	plans := f.lp.vehiclePlans(f.v, 1)
	require.Len(t, plans, 1)
	assert.Equal(t, 35, plans[0].Soc)
}

func TestTripWithoutConsumptionHasNoGoal(t *testing.T) {
	f := newTripFixture(t)
	withSessions(t, nil)

	// default source: sessions, none learned, no choice made by the entry's km
	f.setup(t, "", f.workdays(60, false))
	assert.Empty(t, f.lp.vehiclePlans(f.v, 1), "no consumption known: no goal and no silent switch to another source")

	// the range is there but the source is not
	f.lp.vehicleRange, f.lp.vehicleSoc = 150, 50
	assert.Empty(t, f.lp.vehiclePlans(f.v, 1))

	// now the source is the range: 3 km per percent
	f.setup(t, lm.SourceRange, f.workdays(60, false))
	plans := f.lp.vehiclePlans(f.v, 1)
	require.Len(t, plans, 1)
	assert.Equal(t, 40, plans[0].Soc)

	// the range is kept for the time the vehicle is away
	f.lp.vehicleRange, f.lp.vehicleSoc = 0, 0
	plans = f.lp.vehiclePlans(f.v, 1)
	require.Len(t, plans, 1)
	assert.Equal(t, 40, plans[0].Soc)
}

func TestTripLearnedFromSessions(t *testing.T) {
	f := newTripFixture(t)

	// charging sessions as seen live: about 3 km per percent, one charge on the way
	now := f.clk.Now()
	pts := []lm.SessionPoint{{At: now.AddDate(0, 0, -20), Odometer: 10000, SocStart: 20, SocEnd: 90}}
	odo := 10000.0
	for i, r := range []float64{3.0, 2.6, 3.8, 3.0, 2.9, 3.1} {
		odo += r * 40
		pts = append(pts, lm.SessionPoint{At: now.AddDate(0, 0, -19+3*i), Odometer: odo, SocStart: 50, SocEnd: 90})
	}
	pts = append(pts, lm.SessionPoint{At: now.AddDate(0, 0, -1), Odometer: odo + 1210, SocStart: 28, SocEnd: 90})
	withSessions(t, pts)

	f.setup(t, "", f.workdays(60, false)) // the default source is sessions
	plans := f.lp.vehiclePlans(f.v, 1)
	require.Len(t, plans, 1)
	assert.InDelta(t, 40, plans[0].Soc, 1, "about 3 km per percent: 60 km = 20 %, plus the reserve")

	rates := (*tripState)(nil).rates(tripVehicleName, f.v, 0, 0, false, now)
	assert.InDelta(t, 3.0, rates.learned, 0.1)
	assert.Equal(t, 6, rates.drives, "the 1210 km do not count")
}

func TestTripPlanInAbsenceMovesToDeparture(t *testing.T) {
	f := newTripFixture(t)
	f.setup(t, "", f.workdays(0, true)) // Mo-Fr 07:30 - 17:30, no distance

	at := func(h, m int) time.Time { return time.Date(2026, 12, 7, h, m, 0, 0, f.loc) }
	in := []plan{
		{Id: 2, Soc: 80, End: at(7, 0)},   // before the departure
		{Id: 3, Soc: 70, End: at(9, 0)},   // inside
		{Id: 4, Soc: 60, End: at(18, 0)},  // after the return
		{Id: 1, Soc: 50, End: at(17, 30)}, // at the return: the vehicle is back
		{Id: 5, Soc: 40, End: at(7, 30)},  // at the departure
	}

	got := f.lp.tripPlans(f.v, 1, in)
	require.Len(t, got, 5, "an absence alone adds no plan")

	end := map[int]time.Time{}
	for _, p := range got {
		end[p.Soc] = p.End
	}
	assert.Equal(t, at(7, 0), end[80], "before the departure: stays")
	assert.Equal(t, at(7, 30), end[70], "in the absence: to the departure")
	assert.Equal(t, at(18, 0), end[60], "after the return: stays")
	assert.Equal(t, at(17, 30), end[50], "at the return: stays")
	assert.Equal(t, at(7, 30), end[40], "at the departure: stays")
}

func TestTripPlanInAbsenceExample(t *testing.T) {
	f := newTripFixture(t)

	// plan 80 % at 07:00, absence from 06:30: 80 % at 06:30
	trip := f.workdays(0, true)
	trip.Time = "06:30"
	f.setup(t, "", trip)

	got := f.lp.tripPlans(f.v, 1, []plan{{Id: 2, Soc: 80, End: time.Date(2026, 12, 7, 7, 0, 0, 0, f.loc)}})
	require.Len(t, got, 1)
	assert.Equal(t, time.Date(2026, 12, 7, 6, 30, 0, 0, f.loc), got[0].End)
	assert.Equal(t, 80, got[0].Soc)
}

func TestTripBegunAbsenceChangesNothing(t *testing.T) {
	f := newTripFixture(t)
	f.fixed3()
	f.setup(t, lm.SourceFixed, f.workdays(60, false))

	// Monday 08:00: the vehicle should be away since 07:30 but is plugged in: the normal plan
	f.clk.Set(time.Date(2026, 12, 7, 8, 0, 0, 0, f.loc))
	plain := plan{Id: 2, Soc: 70, End: time.Date(2026, 12, 7, 9, 0, 0, 0, f.loc)}
	got := f.lp.tripPlans(f.v, 1, []plan{plain})

	require.Equal(t, plain, got[0], "stays")
	for _, p := range got {
		assert.True(t, p.End.After(f.clk.Now()), "no goal of the departure that has passed: %v", p)
	}
	require.Len(t, got, 2, "the next departure, tomorrow, has its goal")
	assert.Equal(t, time.Date(2026, 12, 8, 7, 30, 0, 0, f.loc), got[1].End)
}

func TestTripSkipNextAndInactive(t *testing.T) {
	f := newTripFixture(t)
	f.fixed3()

	trip := f.workdays(60, false)
	trip.SkipDate = "2026-12-07"
	f.setup(t, lm.SourceFixed, trip)

	plans := f.lp.vehiclePlans(f.v, 1)
	require.Len(t, plans, 1)
	assert.Equal(t, time.Date(2026, 12, 8, 7, 30, 0, 0, f.loc), plans[0].End, "Monday is skipped, Tuesday is the next")

	trip.Active = false
	f.setup(t, lm.SourceFixed, trip)
	assert.Empty(t, f.lp.vehiclePlans(f.v, 1), "off")
}

func TestTripSeveralWithinDays(t *testing.T) {
	f := newTripFixture(t)
	f.fixed3()
	f.setup(t, lm.SourceFixed, f.workdays(60, false))

	plans := f.lp.vehiclePlans(f.v, 7)
	assert.Len(t, plans, 5, "Mo-Fr of the next days")
	for _, p := range plans {
		assert.Equal(t, 40, p.Soc)
		assert.GreaterOrEqual(t, p.Id, tripPlanBase)
	}
}

func TestTripOccurrencesForOptimizer(t *testing.T) {
	f := newTripFixture(t)
	f.fixed3()
	f.setup(t, lm.SourceFixed, f.workdays(60, false))

	occ := f.lp.tripOccurrences(f.v, 1)
	require.Len(t, occ, 1)
	assert.Equal(t, 20, occ[0].Percent)
	assert.Equal(t, 20, occ[0].Reserve)
	assert.Equal(t, 40, occ[0].Goal)
	assert.Equal(t, time.Date(2026, 12, 7, 17, 30, 0, 0, f.loc), occ[0].Return)
}

// TestTripPlanIsRepeatingForEvcc: evcc keeps a plan with an id above 1 when it is over (finishPlan
// only deletes the single plan), which the plans of the entries rely on
func TestTripPlanIsRepeatingForEvcc(t *testing.T) {
	f := newTripFixture(t)
	f.lp.lockPlanGoal(f.clk.Now().Add(time.Hour), 40, tripPlanBase+1)

	assert.Equal(t, tripPlanBase+1, f.lp.getPlanId())
	assert.True(t, f.lp.repeatingPlanning(), "an entry's plan is not deleted when it is over")
}
