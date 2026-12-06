package core

// Custom extension: absences and trips of a vehicle. The list of a vehicle, the
// choice where km become battery percent and the values behind it live in
// settings of their own (lm.trips.<vehicle>, lm.tripsource.<vehicle>,
// lm.consumption.<vehicle>, lm.range.<vehicle>), not in evcc's vehicle settings:
// no clash if evcc introduces keys of its own. The plans that follow from the list
// are made in loadpoint_trip.go, the logic is in core/lm/trip.go.

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/lm"
	"github.com/evcc-io/evcc/core/session"
	"github.com/evcc-io/evcc/core/site"
	"github.com/evcc-io/evcc/core/vehicle"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util/config"
)

type (
	apiTrips       = site.Trips
	apiTripView    = site.TripView
	apiTripLearned = site.TripLearned
)

const (
	// tripLearnTTL is how long the learned consumption of a vehicle is kept before the sessions are read again
	tripLearnTTL = 10 * time.Minute
	// tripWindowDays is how many days ahead the absences are shown
	tripWindowDays = 7
	// maxTrips is the number of entries a vehicle may have
	maxTrips = 50
	// maxConsumption is the largest fixed consumption in kWh per 100 km
	maxConsumption = 100.0
)

// tripLearnedEntry is the learned consumption of a vehicle at a time
type tripLearnedEntry struct {
	value  float64
	drives int
	at     time.Time
}

// tripState is the site's cache of what is learned from the sessions
type tripState struct {
	mu      sync.Mutex
	learned map[string]tripLearnedEntry
}

// tripSessions reads the sessions of a vehicle (by title) that began since; replaced in tests
var tripSessions = func(title string, since time.Time) []lm.SessionPoint {
	if db.Instance == nil || title == "" {
		return nil
	}

	var res session.Sessions
	if err := db.Instance.Where("vehicle = ? AND created >= ?", title, since).Order("created").Find(&res).Error; err != nil {
		return nil
	}

	pts := make([]lm.SessionPoint, 0, len(res))
	for _, s := range res {
		p := lm.SessionPoint{At: s.Created}
		if s.Odometer != nil {
			p.Odometer = *s.Odometer
		}
		if s.SocStart != nil {
			p.SocStart = *s.SocStart
		}
		if s.SocEnd != nil {
			p.SocEnd = *s.SocEnd
		}
		pts = append(pts, p)
	}

	return pts
}

func tripsKey(name string) string      { return keys.TripsPrefix + name }
func tripSourceKey(name string) string { return keys.TripSourcePrefix + name }
func tripConsumKey(name string) string { return keys.TripConsumPrefix + name }
func tripRangeKey(name string) string  { return keys.TripRangePrefix + name }

// vehicleConfigName returns the name a vehicle has in the configuration
func vehicleConfigName(v api.Vehicle) (string, bool) {
	for _, dev := range config.Vehicles().Devices() {
		if dev.Instance() == v {
			return dev.Config().Name, true
		}
	}
	return "", false
}

// loadTrips returns the list stored for a vehicle, empty if there is none or it cannot be read
func loadTrips(name string) []lm.Trip {
	var trips []lm.Trip
	if err := settings.Json(tripsKey(name), &trips); err != nil {
		return nil
	}
	return trips
}

// saveTrips stores the list of a vehicle, an empty list deletes it
func saveTrips(name string, trips []lm.Trip) error {
	if len(trips) == 0 {
		return settings.Delete(tripsKey(name))
	}
	return settings.SetJson(tripsKey(name), trips)
}

// tripRates is where km become percent for a vehicle: the chosen source, the value
// of each source (0 = none) and the value of the chosen one
type tripRates struct {
	source  string
	fixed   float64 // kWh per 100 km
	learned float64 // km per percent
	drives  int
	rng     float64
	km      float64 // km per percent of the chosen source, 0 = unknown
}

// learnedKm returns the consumption learned from the sessions of a vehicle, kept for
// tripLearnTTL. Without a state (tests without a site) it reads every time.
func (s *tripState) learnedKm(name, title string, now time.Time) (float64, int) {
	if s != nil {
		s.mu.Lock()
		e, ok := s.learned[name]
		s.mu.Unlock()
		if ok && now.Sub(e.at) < tripLearnTTL && !now.Before(e.at) {
			return e.value, e.drives
		}
	}

	var value float64
	drives := lm.Drives(tripSessions(title, now.Add(-2*lm.LearnWindow)), now.Add(-lm.LearnWindow))
	v, n, ok := lm.LearnedKmPerPercent(drives)
	if ok {
		value = v
	}

	if s != nil {
		s.mu.Lock()
		if s.learned == nil {
			s.learned = make(map[string]tripLearnedEntry)
		}
		s.learned[name] = tripLearnedEntry{value: value, drives: n, at: now}
		s.mu.Unlock()
	}

	return value, n
}

// rates reads where km become percent for a vehicle. rangeKm and soc are what the
// vehicle shows now (0 = not connected or unknown); then the range counts live and
// is kept, with persist, for the time the vehicle is away.
func (s *tripState) rates(name string, v api.Vehicle, rangeKm int64, soc float64, persist bool, now time.Time) tripRates {
	r := tripRates{source: lm.SourceSessions}

	if src, err := settings.String(tripSourceKey(name)); err == nil && lm.ValidSource(src) == nil {
		r.source = src
	}
	r.fixed, _ = settings.Float(tripConsumKey(name))
	r.learned, r.drives = s.learnedKm(name, v.GetTitle(), now)

	stored, _ := settings.Float(tripRangeKey(name))
	r.rng = stored
	if live := lm.RangeKmPerPercent(float64(rangeKm), soc); live > 0 {
		r.rng = live
		if persist && (stored <= 0 || live < stored*0.97 || live > stored*1.03) {
			settings.SetFloat(tripRangeKey(name), live)
		}
	}

	switch r.source {
	case lm.SourceSessions:
		r.km = r.learned
	case lm.SourceRange:
		r.km = r.rng
	case lm.SourceFixed:
		r.km = lm.FixedKmPerPercent(r.fixed, v.Capacity())
	}

	return r
}

// vehicleMinSoc returns the minimum soc set for a vehicle, 0 if none
func (site *Site) vehicleMinSoc(v api.Vehicle) int {
	return vehicle.Settings(site.log, v).GetMinSoc()
}

// tripLoadpoint returns the loadpoint a vehicle is connected to, nil if there is none
func (site *Site) tripLoadpoint(v api.Vehicle) *Loadpoint {
	for _, lp := range site.loadpoints {
		if lp != nil && lp.GetVehicle() == v {
			return lp
		}
	}
	return nil
}

// tripVehicle returns the vehicle of a name
func tripVehicle(name string) (api.Vehicle, error) {
	dev, err := config.Vehicles().ByName(name)
	if err != nil {
		return nil, err
	}
	return dev.Instance(), nil
}

// tripsView builds the answer for a vehicle
func (site *Site) tripsView(name string, v api.Vehicle, now time.Time) apiTrips {
	trips, _ := lm.Prune(loadTrips(name), now)

	var rangeKm int64
	var soc float64
	if lp := site.tripLoadpoint(v); lp != nil {
		rangeKm, soc = lp.tripLive()
	}

	rates := site.custom.trips.rates(name, v, rangeKm, soc, true, now)
	minSoc := site.vehicleMinSoc(v)

	res := apiTrips{
		Trips:        make([]apiTripView, 0, len(trips)),
		Source:       rates.source,
		Consumption:  rates.fixed,
		KmPerPercent: rates.km,
		Range:        rates.rng,
		Reserve:      lm.Trip{}.Reserve(minSoc),
	}
	if rates.learned > 0 {
		res.Learned = &apiTripLearned{KmPerPercent: rates.learned, Drives: rates.drives}
	}

	for _, t := range trips {
		tv := apiTripView{Trip: t, Reserve: t.Reserve(minSoc)}
		tv.Need, tv.NeedKnown = t.Need(rates.km)
		tv.Goal = lm.Goal(tv.Reserve, tv.Need)

		if occ := t.Occurrences(now, 15*24*time.Hour); len(occ) > 0 {
			tv.Next = &lm.Window{Start: occ[0].Depart, End: occ[0].Return}
		}
		if t.Repeating() {
			if d, ok := t.NextDepart(now); ok {
				tv.NextDepart = &d
				tv.Skipped = t.SkipDate == t.SkipDay(d)
			}
		}

		res.Trips = append(res.Trips, tv)
	}

	res.Windows = lm.MergeWindows(lm.Occurrences(trips, now, tripWindowDays*24*time.Hour))
	if res.Windows == nil {
		res.Windows = []lm.Window{}
	}

	return res
}

// tripsChanged lets the loadpoint of the vehicle plan again
func (site *Site) tripsChanged(v api.Vehicle) {
	if vehicle.Owner != nil {
		if lp := vehicle.Owner(v); lp != nil {
			lp.ClearPlanLock()
			lp.RequestUpdate()
		}
	}
}

// GetTrips returns the entries of a vehicle
func (site *Site) GetTrips(name string) (apiTrips, error) {
	v, err := tripVehicle(name)
	if err != nil {
		return apiTrips{}, err
	}
	return site.tripsView(name, v, time.Now()), nil
}

// SetTrips replaces the entries of a vehicle. A new entry (id 0) gets a number; what
// is over (a single entry that has returned) is dropped.
func (site *Site) SetTrips(name string, trips []lm.Trip) (apiTrips, error) {
	v, err := tripVehicle(name)
	if err != nil {
		return apiTrips{}, err
	}

	if len(trips) > maxTrips {
		return apiTrips{}, fmt.Errorf("at most %d entries", maxTrips)
	}

	trips = slices.Clone(trips)
	next := 1
	seen := make(map[int]bool, len(trips))
	for i, t := range trips {
		if err := t.Validate(); err != nil {
			return apiTrips{}, fmt.Errorf("entry %d: %w", i+1, err)
		}
		if t.Id < 0 || (t.Id > 0 && seen[t.Id]) {
			return apiTrips{}, fmt.Errorf("entry %d: number %d used twice", i+1, t.Id)
		}
		seen[t.Id] = true
		next = max(next, t.Id+1)
	}
	for i := range trips {
		if trips[i].Id == 0 {
			if next > lm.MaxId {
				return apiTrips{}, fmt.Errorf("number %d too large, at most %d", next, lm.MaxId)
			}
			trips[i].Id = next
			next++
		}
	}

	now := time.Now()
	trips, _ = lm.Prune(trips, now)

	if err := saveTrips(name, trips); err != nil {
		return apiTrips{}, err
	}
	site.log.DEBUG.Printf("trips of %s: %d entries", name, len(trips))

	site.tripsChanged(v)
	return site.tripsView(name, v, now), nil
}

// SkipTrip skips the next departure of a repeating entry, or takes the skip back
func (site *Site) SkipTrip(name string, id int, skip bool) (apiTrips, error) {
	v, err := tripVehicle(name)
	if err != nil {
		return apiTrips{}, err
	}

	now := time.Now()
	trips := loadTrips(name)

	i := slices.IndexFunc(trips, func(t lm.Trip) bool { return t.Id == id })
	if i < 0 {
		return apiTrips{}, fmt.Errorf("entry %d not found", id)
	}
	if !trips[i].Repeating() {
		return apiTrips{}, errors.New("only a repeating entry can skip its next time")
	}

	if skip {
		d, ok := trips[i].NextDepart(now)
		if !ok {
			return apiTrips{}, errors.New("no next departure")
		}
		trips[i].SkipDate = trips[i].SkipDay(d)
	} else {
		trips[i].SkipDate = ""
	}

	if err := saveTrips(name, trips); err != nil {
		return apiTrips{}, err
	}

	site.tripsChanged(v)
	return site.tripsView(name, v, now), nil
}

// SetTripSource sets where km become percent for a vehicle: sessions, range or a
// fixed consumption in kWh per 100 km (0 clears it)
func (site *Site) SetTripSource(name, source string, consumption float64) (apiTrips, error) {
	v, err := tripVehicle(name)
	if err != nil {
		return apiTrips{}, err
	}

	if err := lm.ValidSource(source); err != nil {
		return apiTrips{}, err
	}
	if consumption < 0 || consumption > maxConsumption {
		return apiTrips{}, fmt.Errorf("consumption out of range: %g", consumption)
	}

	settings.SetString(tripSourceKey(name), source)
	if consumption > 0 {
		settings.SetFloat(tripConsumKey(name), consumption)
	} else if err := settings.Delete(tripConsumKey(name)); err != nil {
		return apiTrips{}, err
	}
	site.log.DEBUG.Printf("trip source of %s: %s", name, source)

	site.tripsChanged(v)
	return site.tripsView(name, v, time.Now()), nil
}

// restoreTrips drops at start what is over in the lists, and a source that is none of the three
func (site *Site) restoreTrips() {
	now := time.Now()

	for _, dev := range config.Vehicles().Devices() {
		name := dev.Config().Name

		var trips []lm.Trip
		if restoreJson(site.log, tripsKey(name), &trips) {
			if kept, changed := lm.Prune(trips, now); changed {
				if err := saveTrips(name, kept); err != nil {
					site.log.ERROR.Printf("restore %s: %v", tripsKey(name), err)
				}
			}
		}

		if src, err := settings.String(tripSourceKey(name)); err == nil {
			if err := lm.ValidSource(src); err != nil {
				dropInvalid(site.log, tripSourceKey(name), err)
			}
		}
	}
}
