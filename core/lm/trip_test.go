package lm

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func vienna(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Vienna")
	require.NoError(t, err)

	// the entries are read in the time zone of the instance
	local := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = local })

	return loc
}

func weekly(days ...int) Trip {
	return Trip{Id: 1, Occasion: OccasionWork, Active: true, Weekdays: days, Time: "07:30", EndTime: "17:30"}
}

func TestTripSoc(t *testing.T) {
	assert.Equal(t, 20, TripSoc(60, 3))
	assert.Equal(t, 17, TripSoc(50, 3), "rounded up")
	assert.Equal(t, 0, TripSoc(0, 3))
	assert.Equal(t, 0, TripSoc(60, 0), "no consumption")
}

func TestTripNeed(t *testing.T) {
	trip := Trip{Km: 25, RoundTrip: true}
	pct, ok := trip.Need(3)
	assert.True(t, ok)
	assert.Equal(t, 17, pct, "round trip counts twice")

	trip.RoundTrip = false
	pct, _ = trip.Need(3)
	assert.Equal(t, 9, pct)

	_, ok = trip.Need(0)
	assert.False(t, ok, "a distance needs a consumption")

	pct, ok = Trip{Percent: 15}.Need(0)
	assert.True(t, ok)
	assert.Equal(t, 15, pct, "percent entered directly")

	pct, ok = Trip{Km: 1000}.Need(1)
	assert.True(t, ok)
	assert.Equal(t, 100, pct, "capped")
}

func TestTripGoal(t *testing.T) {
	// 60 km at 3 km per percent is 20 %, reserve 20 %: leave with 40 %
	assert.Equal(t, 40, Goal(20, TripSoc(60, 3)))
	assert.Equal(t, 100, Goal(80, 50), "at most 100")
	assert.Equal(t, 0, Goal(20, 0), "an absence without km has no goal")

	assert.Equal(t, 35, Trip{ArrivalSoc: 35}.Reserve(25))
	assert.Equal(t, 25, Trip{}.Reserve(25), "the vehicle's minimum soc")
	assert.Equal(t, DefaultReserve, Trip{}.Reserve(0))
}

func TestOccurrencesWeekly(t *testing.T) {
	loc := vienna(t)
	trip := weekly(1, 2, 3, 4, 5) // Mo-Fr

	// Saturday 2026-12-05 12:00
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, loc)
	occ := trip.Occurrences(now, 24*time.Hour)
	require.Empty(t, occ, "Sunday is not a day")

	occ = trip.Occurrences(now, 48*time.Hour)
	require.Len(t, occ, 1)
	assert.Equal(t, time.Date(2026, 12, 7, 7, 30, 0, 0, loc), occ[0].Depart)
	assert.Equal(t, time.Date(2026, 12, 7, 17, 30, 0, 0, loc), occ[0].Return)

	// on its way: Monday 10:00 still shows the running one
	now = time.Date(2026, 12, 7, 10, 0, 0, 0, loc)
	occ = trip.Occurrences(now, 0)
	require.Len(t, occ, 1)
	assert.False(t, occ[0].Depart.After(now))

	// after the return it is gone
	now = time.Date(2026, 12, 7, 18, 0, 0, 0, loc)
	assert.Empty(t, trip.Occurrences(now, 0))
}

func TestOccurrencesReturnAfterMidnight(t *testing.T) {
	loc := vienna(t)
	trip := weekly(5) // Friday
	trip.Time, trip.EndTime = "20:00", "01:30"

	now := time.Date(2026, 12, 4, 12, 0, 0, 0, loc) // Friday
	occ := trip.Occurrences(now, 24*time.Hour)
	require.Len(t, occ, 1)
	assert.Equal(t, time.Date(2026, 12, 4, 20, 0, 0, 0, loc), occ[0].Depart)
	assert.Equal(t, time.Date(2026, 12, 5, 1, 30, 0, 0, loc), occ[0].Return, "the return is the next 01:30")

	// Saturday 00:30: the Friday trip is still away
	now = time.Date(2026, 12, 5, 0, 30, 0, 0, loc)
	assert.Len(t, trip.Occurrences(now, 0), 1)
}

func TestOccurrencesDaylightSaving(t *testing.T) {
	loc := vienna(t)
	trip := weekly(0, 1, 2, 3, 4, 5, 6)

	// the clocks go forward on 2027-03-28 at 02:00: 07:30 stays 07:30 on the wall clock,
	// the day is one hour shorter
	now := time.Date(2027, 3, 27, 12, 0, 0, 0, loc)
	occ := trip.Occurrences(now, 36*time.Hour)
	require.Len(t, occ, 2)
	assert.Equal(t, time.Date(2027, 3, 27, 7, 30, 0, 0, loc), occ[0].Depart)
	assert.Equal(t, time.Date(2027, 3, 28, 7, 30, 0, 0, loc), occ[1].Depart)
	assert.Equal(t, 23*time.Hour, occ[1].Depart.Sub(occ[0].Depart))
}

func TestOccurrencesSingleMultiDay(t *testing.T) {
	loc := vienna(t)
	trip := Trip{Id: 2, Occasion: OccasionTrip, Active: true,
		Start: time.Date(2026, 12, 20, 8, 0, 0, 0, loc), End: time.Date(2026, 12, 27, 18, 0, 0, 0, loc)}

	assert.Empty(t, trip.Occurrences(time.Date(2026, 12, 1, 0, 0, 0, 0, loc), 24*time.Hour), "too far ahead")
	assert.Len(t, trip.Occurrences(time.Date(2026, 12, 19, 12, 0, 0, 0, loc), 24*time.Hour), 1)
	assert.Len(t, trip.Occurrences(time.Date(2026, 12, 23, 12, 0, 0, 0, loc), 0), 1, "on its way")
	assert.Empty(t, trip.Occurrences(time.Date(2026, 12, 28, 0, 0, 0, 0, loc), 24*time.Hour), "expired")

	trip.Active = false
	assert.Empty(t, trip.Occurrences(time.Date(2026, 12, 19, 12, 0, 0, 0, loc), 24*time.Hour), "off")
}

func TestSkipNext(t *testing.T) {
	loc := vienna(t)
	trip := weekly(1, 2, 3, 4, 5)
	now := time.Date(2026, 12, 7, 6, 0, 0, 0, loc) // Monday before the departure

	next, ok := trip.NextDepart(now)
	require.True(t, ok)
	assert.Equal(t, time.Date(2026, 12, 7, 7, 30, 0, 0, loc), next)

	trip.SkipDate = trip.SkipDay(next)
	assert.Equal(t, "2026-12-07", trip.SkipDate)

	occ := trip.Occurrences(now, 48*time.Hour)
	require.Len(t, occ, 1, "only the next time is out")
	assert.Equal(t, time.Date(2026, 12, 8, 7, 30, 0, 0, loc), occ[0].Depart)

	// next time: the skip date is past and is dropped
	list, changed := Prune([]Trip{trip}, time.Date(2026, 12, 10, 0, 0, 0, 0, loc))
	assert.True(t, changed)
	assert.Empty(t, list[0].SkipDate)

	list, changed = Prune([]Trip{trip}, now)
	assert.False(t, changed)
	assert.Equal(t, "2026-12-07", list[0].SkipDate)
}

func TestMergeWindows(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 12, 7, h, 0, 0, 0, time.UTC) }
	occ := []Occurrence{
		{Depart: at(14), Return: at(18)},
		{Depart: at(8), Return: at(10)},
		{Depart: at(9), Return: at(12)},  // overlaps the one before
		{Depart: at(18), Return: at(19)}, // adjoins
		{Depart: at(21), Return: at(22)},
	}

	assert.Equal(t, []Window{
		{Start: at(8), End: at(12)},
		{Start: at(14), End: at(19)},
		{Start: at(21), End: at(22)},
	}, MergeWindows(occ))
	assert.Empty(t, MergeWindows(nil))
}

func TestPruneExpired(t *testing.T) {
	loc := vienna(t)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, loc)
	old := Trip{Id: 1, Occasion: OccasionTrip, Active: true, Start: now.Add(-48 * time.Hour), End: now.Add(-24 * time.Hour)}
	keep := Trip{Id: 2, Occasion: OccasionTrip, Active: true, Start: now.Add(24 * time.Hour), End: now.Add(48 * time.Hour)}

	list, changed := Prune([]Trip{old, weekly(1), keep}, now)
	assert.True(t, changed)
	require.Len(t, list, 2)
	assert.Equal(t, 1, list[0].Id) // the weekly one
	assert.Equal(t, 2, list[1].Id)

	_, changed = Prune(list, now)
	assert.False(t, changed)
}

func TestValidate(t *testing.T) {
	loc := vienna(t)
	ok := weekly(1)
	assert.NoError(t, ok.Validate())

	for name, mod := range map[string]func(*Trip){
		"occasion":   func(t *Trip) { t.Occasion = "party" },
		"weekday":    func(t *Trip) { t.Weekdays = []int{7} },
		"time":       func(t *Trip) { t.Time = "7:3x" },
		"grid":       func(t *Trip) { t.Time = "07:10" },
		"km":         func(t *Trip) { t.Km = -1 },
		"percent":    func(t *Trip) { t.Percent = 101 },
		"skip":       func(t *Trip) { t.SkipDate = "nope" },
		"return":     func(t *Trip) { t.EndTime = "" },
		"arrivalSoc": func(t *Trip) { t.ArrivalSoc = 120 },
	} {
		tr := weekly(1)
		mod(&tr)
		assert.Error(t, tr.Validate(), name)
	}

	once := Trip{Occasion: OccasionTrip, Start: time.Date(2026, 12, 20, 8, 0, 0, 0, loc), End: time.Date(2026, 12, 21, 8, 0, 0, 0, loc)}
	assert.NoError(t, once.Validate())
	once.End = once.Start
	assert.Error(t, once.Validate(), "return after departure")
	once.End = once.Start.Add(time.Hour + 7*time.Minute)
	assert.Error(t, once.Validate(), "grid")
}

func TestKmPerPercentLearned(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	day := func(d int) time.Time { return now.AddDate(0, 0, -d) }

	// eleven drives as seen live: 2.6 to 3.8 km per percent around 3.0 and one charge on the way
	pts := []SessionPoint{{At: day(30), Odometer: 10000, SocStart: 20, SocEnd: 90}}
	odo, ratios := 10000.0, []float64{3.0, 2.6, 3.8, 3.0, 2.9, 3.1, 3.3, 2.8, 3.0, 3.2}
	for i, r := range ratios {
		pct := 40.0
		odo += r * pct
		pts = append(pts, SessionPoint{At: day(29 - 2*i), Odometer: odo, SocStart: 90 - pct, SocEnd: 90})
	}
	// 1210 km with 62 %: charged on the way, 19.5 km per percent, out
	pts = append(pts, SessionPoint{At: day(3), Odometer: odo + 1210, SocStart: 28, SocEnd: 90})

	drives := Drives(pts, now.Add(-LearnWindow))
	require.Len(t, drives, 11)

	v, n, ok := LearnedKmPerPercent(drives)
	require.True(t, ok)
	assert.Equal(t, 10, n, "the outlier does not count")
	assert.InDelta(t, 3.0, v, 0.11)
}

func TestKmPerPercentLearnedLimits(t *testing.T) {
	_, n, ok := LearnedKmPerPercent([]Drive{{Km: 60, Percent: 20}, {Km: 30, Percent: 10}})
	assert.False(t, ok, "fewer than three drives")
	assert.Equal(t, 2, n)

	_, _, ok = LearnedKmPerPercent([]Drive{{Km: 60, Percent: 20}, {Km: 30, Percent: 10}, {Km: 5, Percent: 20}})
	assert.False(t, ok, "5 km for 20 %: 0.25 km per percent is out of bounds")

	v, _, ok := LearnedKmPerPercent([]Drive{{Km: 60, Percent: 20}, {Km: 30, Percent: 10}, {Km: 90, Percent: 20}, {Km: 40, Percent: 10}})
	require.True(t, ok)
	assert.InDelta(t, 3.5, v, 1e-9, "even count: mean of the middle two (3 and 4)")
}

func TestDrivesIgnoreIncompleteAndOld(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	pts := []SessionPoint{
		{At: now.AddDate(0, 0, -50), Odometer: 100, SocEnd: 90},
		{At: now.AddDate(0, 0, -45), Odometer: 160, SocStart: 70, SocEnd: 90}, // too old
		{At: now.AddDate(0, 0, -10), SocStart: 60, SocEnd: 90},                // no odometer
		{At: now.AddDate(0, 0, -9), Odometer: 400, SocStart: 60, SocEnd: 90},  // pair before has none
		{At: now.AddDate(0, 0, -8), Odometer: 350, SocStart: 60, SocEnd: 90},  // odometer went back
		{At: now.AddDate(0, 0, -7), Odometer: 450, SocStart: 95, SocEnd: 99},  // soc rose: no drive
		{At: now.AddDate(0, 0, -6), Odometer: 510, SocStart: 79, SocEnd: 90},  // 60 km, 99-79 = 20
	}

	got := Drives(pts, now.Add(-LearnWindow))
	assert.Equal(t, []Drive{{Km: 60, Percent: 20}}, got)
}

func TestKmPerPercentRangeAndFixed(t *testing.T) {
	assert.InDelta(t, 3.49, RangeKmPerPercent(150, 43), 0.01)
	assert.Zero(t, RangeKmPerPercent(0, 43))
	assert.Zero(t, RangeKmPerPercent(150, 0))

	// 83.9 kWh at 28 kWh per 100 km is 3.0 km per percent
	assert.InDelta(t, 3.0, FixedKmPerPercent(28, 83.9), 0.01)
	assert.Zero(t, FixedKmPerPercent(0, 83.9))
	assert.Zero(t, FixedKmPerPercent(28, 0))
}

func TestValidSource(t *testing.T) {
	for _, s := range []string{SourceSessions, SourceRange, SourceFixed} {
		assert.NoError(t, ValidSource(s))
	}
	assert.Error(t, ValidSource("auto"))
}

// without a consumption the percent entered counts, also with a distance set
func TestTripNeedPercentWithDistanceWithoutConsumption(t *testing.T) {
	pct, ok := Trip{Km: 50, Percent: 30, RoundTrip: true}.Need(0)
	assert.True(t, ok)
	assert.Equal(t, 30, pct)

	_, ok = Trip{Km: 50}.Need(0)
	assert.False(t, ok, "a distance alone has no answer")

	pct, _ = Trip{Km: 50, Percent: 30}.Need(5)
	assert.Equal(t, 10, pct, "with a consumption the distance wins")
}

func TestValidateId(t *testing.T) {
	tr := weekly(1)
	tr.Id = MaxId
	assert.NoError(t, tr.Validate())
	tr.Id = MaxId + 1
	assert.Error(t, tr.Validate())
	tr.Id = -1
	assert.Error(t, tr.Validate())
}
