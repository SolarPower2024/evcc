package core

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/core/lm"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func weeklyTrip(km float64) lm.Trip {
	return lm.Trip{Occasion: lm.OccasionWork, Active: true, Weekdays: []int{1, 2, 3, 4, 5}, Tz: "Europe/Vienna",
		Time: "07:30", EndTime: "17:30", Km: km, RoundTrip: true}
}

func TestSetTripsAssignsIdsAndStores(t *testing.T) {
	newTripFixture(t)
	site := NewSite()

	res, err := site.SetTrips(tripVehicleName, []lm.Trip{weeklyTrip(25), {Id: 5, Occasion: lm.OccasionShopping, Active: true,
		Weekdays: []int{6}, Tz: "Europe/Vienna", Time: "10:00", EndTime: "12:00"}, weeklyTrip(10)})
	require.NoError(t, err)
	require.Len(t, res.Trips, 3)
	assert.Equal(t, []int{6, 5, 7}, []int{res.Trips[0].Id, res.Trips[1].Id, res.Trips[2].Id}, "new entries are numbered after the highest")

	// stored and read back
	got, err := site.GetTrips(tripVehicleName)
	require.NoError(t, err)
	assert.Len(t, got.Trips, 3)
	assert.Len(t, loadTrips(tripVehicleName), 3)

	// removing all of them deletes the key
	_, err = site.SetTrips(tripVehicleName, nil)
	require.NoError(t, err)
	assert.False(t, settings.Exists(tripsKey(tripVehicleName)))
}

func TestSetTripsRefusesWrongEntries(t *testing.T) {
	newTripFixture(t)
	site := NewSite()

	bad := weeklyTrip(25)
	bad.Time = "07:10"

	for name, trips := range map[string][]lm.Trip{
		"grid":     {bad},
		"twice":    {{Id: 1, Occasion: lm.OccasionWork, Active: true, Weekdays: []int{1}, Time: "07:00", EndTime: "08:00"}, {Id: 1, Occasion: lm.OccasionWork, Active: true, Weekdays: []int{1}, Time: "07:00", EndTime: "08:00"}},
		"occasion": {{Occasion: "party", Active: true, Weekdays: []int{1}, Time: "07:00", EndTime: "08:00"}},
		"negative": {{Id: -1, Occasion: lm.OccasionWork, Active: true, Weekdays: []int{1}, Time: "07:00", EndTime: "08:00"}},
	} {
		_, err := site.SetTrips(tripVehicleName, trips)
		assert.Error(t, err, name)
	}
	assert.Empty(t, loadTrips(tripVehicleName), "a refused list stores nothing")

	_, err := site.SetTrips("unknown", []lm.Trip{weeklyTrip(1)})
	assert.Error(t, err, "no such vehicle")
	_, err = site.GetTrips("unknown")
	assert.Error(t, err)
}

func TestSetTripsDropsExpired(t *testing.T) {
	newTripFixture(t)
	site := NewSite()

	over := lm.Trip{Occasion: lm.OccasionTrip, Active: true, Start: time.Now().Add(-48 * time.Hour).Truncate(time.Hour), End: time.Now().Add(-24 * time.Hour).Truncate(time.Hour)}
	res, err := site.SetTrips(tripVehicleName, []lm.Trip{over, weeklyTrip(10)})
	require.NoError(t, err)
	assert.Len(t, res.Trips, 1, "the single entry that has returned is gone")
}

func TestTripsViewNeedGoalAndNext(t *testing.T) {
	f := newTripFixture(t)
	f.fixed3()
	site := NewSite()

	_, err := site.SetTrips(tripVehicleName, []lm.Trip{weeklyTrip(25)})
	require.NoError(t, err)
	_, err = site.SetTripSource(tripVehicleName, lm.SourceFixed, 28)
	require.NoError(t, err)

	res := site.tripsView(tripVehicleName, f.v, f.clk.Now())
	assert.Equal(t, lm.SourceFixed, res.Source)
	assert.InDelta(t, 3.0, res.KmPerPercent, 0.01)
	assert.Equal(t, lm.DefaultReserve, res.Reserve)

	require.Len(t, res.Trips, 1)
	tv := res.Trips[0]
	assert.Equal(t, 17, tv.Need, "50 km")
	assert.True(t, tv.NeedKnown)
	assert.Equal(t, 37, tv.Goal)
	require.NotNil(t, tv.Next)
	assert.Equal(t, time.Date(2026, 12, 7, 7, 30, 0, 0, f.loc), tv.Next.Start.In(f.loc))
	require.NotNil(t, tv.NextDepart)
	assert.False(t, tv.Skipped)
	require.NotEmpty(t, res.Windows)
}

func TestTripsViewUnknownConsumption(t *testing.T) {
	f := newTripFixture(t)
	withSessions(t, nil)
	site := NewSite()

	_, err := site.SetTrips(tripVehicleName, []lm.Trip{weeklyTrip(25)})
	require.NoError(t, err)

	res := site.tripsView(tripVehicleName, f.v, f.clk.Now())
	assert.Equal(t, lm.SourceSessions, res.Source, "default")
	assert.Zero(t, res.KmPerPercent)
	assert.Nil(t, res.Learned)
	assert.False(t, res.Trips[0].NeedKnown, "a distance without a consumption has no percent")
	assert.Zero(t, res.Trips[0].Goal)
}

func TestSkipTrip(t *testing.T) {
	f := newTripFixture(t)
	site := NewSite()

	_, err := site.SetTrips(tripVehicleName, []lm.Trip{weeklyTrip(0)})
	require.NoError(t, err)

	// the skip takes the next departure of the entry; the clock of the site is the real one,
	// so the day is whatever the next one is
	res, err := site.SkipTrip(tripVehicleName, 1, true)
	require.NoError(t, err)
	require.NotNil(t, res.Trips[0].NextDepart)
	assert.NotEmpty(t, res.Trips[0].SkipDate)

	next, _ := res.Trips[0].Trip.NextDepart(time.Now())
	assert.Equal(t, res.Trips[0].SkipDate, res.Trips[0].SkipDay(next), "the skipped day is the next departure")
	assert.True(t, res.Trips[0].Skipped)

	res, err = site.SkipTrip(tripVehicleName, 1, false)
	require.NoError(t, err)
	assert.Empty(t, res.Trips[0].SkipDate)

	_, err = site.SkipTrip(tripVehicleName, 9, true)
	assert.Error(t, err, "no such entry")

	once := lm.Trip{Occasion: lm.OccasionTrip, Active: true, Start: time.Now().Add(24 * time.Hour).Truncate(time.Hour), End: time.Now().Add(48 * time.Hour).Truncate(time.Hour)}
	_, err = site.SetTrips(tripVehicleName, []lm.Trip{once})
	require.NoError(t, err)
	_, err = site.SkipTrip(tripVehicleName, 1, true)
	assert.Error(t, err, "a single entry has no next time")
	_ = f
}

func TestSetTripSource(t *testing.T) {
	f := newTripFixture(t)
	site := NewSite()

	res, err := site.SetTripSource(tripVehicleName, lm.SourceFixed, 28)
	require.NoError(t, err)
	assert.Equal(t, 28.0, res.Consumption)
	assert.InDelta(t, 3.0, res.KmPerPercent, 0.01)

	_, err = site.SetTripSource(tripVehicleName, "auto", 0)
	assert.Error(t, err)
	_, err = site.SetTripSource(tripVehicleName, lm.SourceFixed, 500)
	assert.Error(t, err)
	_, err = site.SetTripSource("unknown", lm.SourceFixed, 28)
	assert.Error(t, err)

	// the source is not switched on its own when it has no value
	res, err = site.SetTripSource(tripVehicleName, lm.SourceRange, 0)
	require.NoError(t, err)
	assert.Equal(t, lm.SourceRange, res.Source)
	assert.Zero(t, res.KmPerPercent)

	// the live range of a connected vehicle is used and kept
	f.lp.vehicleRange, f.lp.vehicleSoc = 150, 50
	r := (&tripState{}).rates(tripVehicleName, f.v, 150, 50, true, f.clk.Now())
	assert.InDelta(t, 3.0, r.km, 0.001)
	stored, err := settings.Float(tripRangeKey(tripVehicleName))
	require.NoError(t, err)
	assert.InDelta(t, 3.0, stored, 0.001)
}

// TestRestoreTripsAfterRestart: the entries and the choice come back; what is over is dropped at the start
func TestRestoreTripsAfterRestart(t *testing.T) {
	newTripFixture(t)
	site := NewSite()

	now := time.Now().Truncate(time.Hour)
	over := lm.Trip{Id: 1, Occasion: lm.OccasionTrip, Active: true, Start: now.Add(-48 * time.Hour), End: now.Add(-24 * time.Hour)}
	keep := weeklyTrip(25)
	keep.Id = 2
	keep.SkipDate = "2020-01-01" // long past

	// stored as an older run left it
	require.NoError(t, saveTrips(tripVehicleName, []lm.Trip{over, keep}))
	_, err := site.SetTripSource(tripVehicleName, lm.SourceFixed, 28)
	require.NoError(t, err)
	require.NoError(t, saveTrips(tripVehicleName, []lm.Trip{over, keep}))

	restarted := NewSite()
	restarted.restoreTrips()

	got := loadTrips(tripVehicleName)
	require.Len(t, got, 1, "the entry that has returned is gone")
	assert.Equal(t, 2, got[0].Id)
	assert.Empty(t, got[0].SkipDate, "a skip that is past is gone")

	res, err := restarted.GetTrips(tripVehicleName)
	require.NoError(t, err)
	assert.Equal(t, lm.SourceFixed, res.Source)
	assert.Equal(t, 28.0, res.Consumption)
}

func TestRestoreTripsKeepsUnreadable(t *testing.T) {
	newTripFixture(t)

	settings.SetString(tripsKey(tripVehicleName), "{not a list")
	NewSite().restoreTrips()

	raw, err := settings.String(tripsKey(tripVehicleName) + invalidSuffix)
	require.NoError(t, err)
	assert.Equal(t, "{not a list", raw)
	t.Cleanup(func() { _ = settings.Delete(tripsKey(tripVehicleName) + invalidSuffix) })

	settings.SetString(tripSourceKey(tripVehicleName), "magic")
	NewSite().restoreTrips()
	assert.False(t, settings.Exists(tripSourceKey(tripVehicleName)), "an unknown source is dropped")
}

func TestSetTripsRefusesTooLargeNumber(t *testing.T) {
	newTripFixture(t)
	site := NewSite()

	withId := func(id int) lm.Trip {
		tr := weeklyTrip(25)
		tr.Id = id
		return tr
	}
	fresh := weeklyTrip(25)

	_, err := site.SetTrips(tripVehicleName, []lm.Trip{withId(lm.MaxId + 1)})
	assert.Error(t, err, "number too large")

	// the last number is taken, a new entry after it has none left
	_, err = site.SetTrips(tripVehicleName, []lm.Trip{withId(lm.MaxId), fresh})
	assert.Error(t, err)
	_, err = site.SetTrips(tripVehicleName, []lm.Trip{withId(lm.MaxId)})
	assert.NoError(t, err)
}
