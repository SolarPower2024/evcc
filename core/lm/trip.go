package lm

// Absences and trips of a vehicle. An entry says when the vehicle is away
// (once or on weekdays), optionally how far it goes. The distance is turned into
// battery percent with a consumption (km per percent) and becomes a goal at the
// departure: arrival reserve plus the percent of the trip, at most 100. Without
// distance an entry only marks the absence. See core/loadpoint_trip.go and
// core/site_trips.go.

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"time"
)

// Occasions of an entry, a fixed list as in evcc's absence concept
const (
	OccasionWork     = "work"
	OccasionShopping = "shopping"
	OccasionLeisure  = "leisure"
	OccasionTrip     = "trip"
	OccasionOther    = "other"
)

// Sources of the consumption (km per percent), chosen per vehicle
const (
	SourceSessions = "sessions" // learned from the charging sessions (default)
	SourceRange    = "range"    // range and soc the vehicle reports
	SourceFixed    = "fixed"    // consumption in kWh per 100 km entered by hand
)

const (
	// DefaultReserve is the arrival reserve in percent without the vehicle's minimum soc
	DefaultReserve = 20
	// MinDrives is the number of drives the learned consumption needs
	MinDrives = 3
	// LearnWindow is how far back the learned consumption looks
	LearnWindow = 30 * 24 * time.Hour
	// MinKmPerPercent and MaxKmPerPercent bound what a drive may show to count
	MinKmPerPercent = 1.0
	MaxKmPerPercent = 15.0
	// MaxId is the largest number of an entry, so the plan number (loadpoint tripPlanBase + id) stays small
	MaxId = 1000

	// maxKm is the largest distance of an entry
	maxKm = 5000.0

	dateLayout = "2006-01-02"
	timeLayout = "15:04"
)

// Occasions is the list of valid occasions
var Occasions = []string{OccasionWork, OccasionShopping, OccasionLeisure, OccasionTrip, OccasionOther}

// Trip is one entry of the list of a vehicle. A repeating entry has Weekdays,
// Time and EndTime (the return is the next EndTime after the departure, so after
// midnight if it is not later than Time); a single one has Start and End and may
// last days.
type Trip struct {
	Id         int       `json:"id"`
	Occasion   string    `json:"occasion"`
	Active     bool      `json:"active"`
	Weekdays   []int     `json:"weekdays,omitempty"` // time.Weekday, empty = once
	Tz         string    `json:"tz,omitempty"`
	Time       string    `json:"time,omitempty"`    // departure "15:04"
	EndTime    string    `json:"endTime,omitempty"` // return "15:04"
	Start      time.Time `json:"start,omitzero"`    // departure of a single entry
	End        time.Time `json:"end,omitzero"`      // return of a single entry
	Km         float64   `json:"km,omitempty"`
	RoundTrip  bool      `json:"roundTrip"`            // the distance counts twice
	Percent    int       `json:"percent,omitempty"`    // percent entered directly, used without km
	ArrivalSoc int       `json:"arrivalSoc,omitempty"` // reserve on arrival, 0 = default
	SkipDate   string    `json:"skipDate,omitempty"`   // departure date skipped once, "2006-01-02"
}

// Repeating returns whether the entry repeats on weekdays
func (t Trip) Repeating() bool {
	return len(t.Weekdays) > 0
}

// Distance returns the kilometres that count: twice the distance for a round trip
func (t Trip) Distance() float64 {
	if t.RoundTrip {
		return 2 * t.Km
	}
	return t.Km
}

// Validate checks an entry as saved
func (t Trip) Validate() error {
	if !slices.Contains(Occasions, t.Occasion) {
		return fmt.Errorf("unknown occasion: %s", t.Occasion)
	}
	if t.Km < 0 || t.Km > maxKm {
		return fmt.Errorf("distance out of range: %g", t.Km)
	}
	if t.Id < 0 || t.Id > MaxId {
		return fmt.Errorf("number out of range: %d", t.Id)
	}
	if t.Percent < 0 || t.Percent > 100 || t.ArrivalSoc < 0 || t.ArrivalSoc > 100 {
		return errors.New("percent out of range")
	}
	if t.SkipDate != "" {
		if _, err := time.Parse(dateLayout, t.SkipDate); err != nil {
			return fmt.Errorf("invalid skip date: %w", err)
		}
	}

	if !t.Repeating() {
		if t.Start.IsZero() || t.End.IsZero() || !t.End.After(t.Start) {
			return errors.New("departure and return needed, the return after the departure")
		}
		return gridCheck(t.Start, t.End)
	}

	for _, d := range t.Weekdays {
		if d < 0 || d > 6 {
			return fmt.Errorf("weekday out of range: %d", d)
		}
	}
	if _, err := t.location(); err != nil {
		return fmt.Errorf("invalid timezone: %w", err)
	}
	from, err := time.Parse(timeLayout, t.Time)
	if err != nil {
		return fmt.Errorf("invalid departure time: %w", err)
	}
	to, err := time.Parse(timeLayout, t.EndTime)
	if err != nil {
		return fmt.Errorf("invalid return time: %w", err)
	}
	return gridCheck(from, to)
}

// gridCheck requires the 15 minute grid
func gridCheck(ts ...time.Time) error {
	for _, ts := range ts {
		if ts.Minute()%15 != 0 || ts.Second() != 0 {
			return errors.New("times go in steps of 15 minutes")
		}
	}
	return nil
}

func (t Trip) location() (*time.Location, error) {
	if t.Tz == "" {
		return time.Local, nil
	}
	return time.LoadLocation(t.Tz)
}

// Occurrence is one departure and return of an entry
type Occurrence struct {
	Trip   Trip      `json:"-"`
	Depart time.Time `json:"depart"`
	Return time.Time `json:"return"`
}

// Window is a time the vehicle is away
type Window struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// Occurrences returns the occurrences of the entry that have not ended at now and
// depart no later than within horizon of now, one that is on its way included.
// A skipped departure is left out, an inactive entry has none.
func (t Trip) Occurrences(now time.Time, horizon time.Duration) []Occurrence {
	if !t.Active {
		return nil
	}
	return t.occurrences(now, horizon, false)
}

// NextDepart returns the next departure after now without regard to a skip or to
// the entry being off: the date to skip is the one of it
func (t Trip) NextDepart(now time.Time) (time.Time, bool) {
	for _, o := range t.occurrences(now, 15*24*time.Hour, true) {
		if o.Depart.After(now) {
			return o.Depart, true
		}
	}
	return time.Time{}, false
}

// SkipDay returns the date of a departure as the entry counts it, in its time zone
func (t Trip) SkipDay(depart time.Time) string {
	if loc, err := t.location(); err == nil {
		depart = depart.In(loc)
	}
	return depart.Format(dateLayout)
}

func (t Trip) occurrences(now time.Time, horizon time.Duration, ignoreSkip bool) []Occurrence {
	limit := now.Add(horizon)

	if !t.Repeating() {
		if t.Start.IsZero() || !t.End.After(now) || t.Start.After(limit) {
			return nil
		}
		return []Occurrence{{Trip: t, Depart: t.Start, Return: t.End}}
	}

	loc, err := t.location()
	if err != nil {
		return nil
	}
	from, err1 := time.Parse(timeLayout, t.Time)
	to, err2 := time.Parse(timeLayout, t.EndTime)
	if err1 != nil || err2 != nil {
		return nil
	}

	var res []Occurrence

	day := now.In(loc)
	for d := -1; ; d++ {
		depart := time.Date(day.Year(), day.Month(), day.Day()+d, from.Hour(), from.Minute(), 0, 0, loc)
		if depart.After(limit) {
			break
		}
		if !slices.Contains(t.Weekdays, int(depart.Weekday())) {
			continue
		}

		ret := time.Date(day.Year(), day.Month(), day.Day()+d, to.Hour(), to.Minute(), 0, 0, loc)
		if !ret.After(depart) {
			ret = time.Date(day.Year(), day.Month(), day.Day()+d+1, to.Hour(), to.Minute(), 0, 0, loc)
		}

		if !ret.After(now) || (!ignoreSkip && t.SkipDate == depart.Format(dateLayout)) {
			continue
		}
		res = append(res, Occurrence{Trip: t, Depart: depart, Return: ret})
	}

	return res
}

// Occurrences returns the occurrences of all entries sorted by departure
func Occurrences(trips []Trip, now time.Time, horizon time.Duration) []Occurrence {
	var res []Occurrence
	for _, t := range trips {
		res = append(res, t.Occurrences(now, horizon)...)
	}
	sort.SliceStable(res, func(i, j int) bool { return res[i].Depart.Before(res[j].Depart) })
	return res
}

// MergeWindows joins overlapping and adjoining absences into windows
func MergeWindows(occ []Occurrence) []Window {
	list := slices.Clone(occ)
	sort.SliceStable(list, func(i, j int) bool { return list[i].Depart.Before(list[j].Depart) })

	var res []Window
	for _, o := range list {
		if n := len(res); n > 0 && !o.Depart.After(res[n-1].End) {
			if o.Return.After(res[n-1].End) {
				res[n-1].End = o.Return
			}
			continue
		}
		res = append(res, Window{Start: o.Depart, End: o.Return})
	}
	return res
}

// Prune drops what is over: a single entry that has returned and a skip whose day is
// past. It reports whether it changed the list.
func Prune(trips []Trip, now time.Time) ([]Trip, bool) {
	var res []Trip
	changed := false

	for _, t := range trips {
		if !t.Repeating() && !t.End.After(now) {
			changed = true
			continue
		}
		if t.SkipDate != "" {
			// a day of slack for the time zone of the entry
			if day, err := time.Parse(dateLayout, t.SkipDate); err != nil || day.Add(48*time.Hour).Before(now) {
				t.SkipDate, changed = "", true
			}
		}
		res = append(res, t)
	}

	return res, changed
}

// TripSoc returns the battery percent a distance takes at the consumption, rounded up
func TripSoc(km, kmPerPercent float64) int {
	if km <= 0 || kmPerPercent <= 0 {
		return 0
	}
	return int(math.Ceil(km/kmPerPercent - 1e-9))
}

// Need returns the percent the entry takes: its distance at the consumption or
// the percent entered. Without a consumption the percent entered counts, even with a
// distance set; with a distance only there is no answer (false).
func (t Trip) Need(kmPerPercent float64) (int, bool) {
	if t.Km > 0 && kmPerPercent > 0 {
		return min(100, TripSoc(t.Distance(), kmPerPercent)), true
	}
	if t.Percent > 0 || t.Km <= 0 {
		return t.Percent, true
	}
	return 0, false
}

// Reserve returns the arrival reserve of the entry; without one of its own the
// vehicle's minimum soc, without that DefaultReserve
func (t Trip) Reserve(minSoc int) int {
	switch {
	case t.ArrivalSoc > 0:
		return t.ArrivalSoc
	case minSoc > 0:
		return minSoc
	default:
		return DefaultReserve
	}
}

// Goal returns the soc to leave with: the reserve and the percent of the trip, at
// most 100. Without a trip (percent 0) there is no goal.
func Goal(reserve, percent int) int {
	if percent <= 0 {
		return 0
	}
	return min(100, reserve+percent)
}

// SessionPoint is what a charging session tells about the vehicle: when it began, the
// odometer then and the soc at the start and the end. 0 is unknown.
type SessionPoint struct {
	At       time.Time
	Odometer float64
	SocStart float64
	SocEnd   float64
}

// Drive is a stretch between two sessions: kilometres and the percent it took
type Drive struct {
	Km, Percent float64
}

// Drives returns the drives between consecutive sessions that began since: the
// difference of the odometers and the soc left at the end of one session less the
// soc at the start of the next. A pair with a value missing or no distance or no
// percent is no drive.
func Drives(points []SessionPoint, since time.Time) []Drive {
	list := slices.Clone(points)
	sort.SliceStable(list, func(i, j int) bool { return list[i].At.Before(list[j].At) })

	var res []Drive
	for i := 1; i < len(list); i++ {
		a, b := list[i-1], list[i]
		if b.At.Before(since) || a.Odometer <= 0 || b.Odometer <= 0 || a.SocEnd <= 0 || b.SocStart <= 0 {
			continue
		}
		if km, pct := b.Odometer-a.Odometer, a.SocEnd-b.SocStart; km > 0 && pct > 0 {
			res = append(res, Drive{Km: km, Percent: pct})
		}
	}

	return res
}

// LearnedKmPerPercent returns the median of the drives' kilometres per percent and how
// many drives counted. A drive outside MinKmPerPercent..MaxKmPerPercent (charged on
// the way, a lift) does not count. With fewer than MinDrives there is no answer.
func LearnedKmPerPercent(drives []Drive) (float64, int, bool) {
	var ratios []float64
	for _, d := range drives {
		if r := d.Km / d.Percent; r >= MinKmPerPercent && r <= MaxKmPerPercent {
			ratios = append(ratios, r)
		}
	}

	n := len(ratios)
	if n < MinDrives {
		return 0, n, false
	}

	sort.Float64s(ratios)
	if n%2 == 1 {
		return ratios[n/2], n, true
	}
	return (ratios[n/2-1] + ratios[n/2]) / 2, n, true
}

// RangeKmPerPercent returns the kilometres per percent the vehicle's range shows
func RangeKmPerPercent(rangeKm, soc float64) float64 {
	if rangeKm <= 0 || soc <= 0 {
		return 0
	}
	return rangeKm / soc
}

// FixedKmPerPercent returns the kilometres per percent of a consumption in kWh per
// 100 km and the capacity in kWh
func FixedKmPerPercent(kwhPer100, capacity float64) float64 {
	if kwhPer100 <= 0 || capacity <= 0 {
		return 0
	}
	return capacity / kwhPer100
}

// ValidSource checks the choice of the consumption's source
func ValidSource(s string) error {
	switch s {
	case SourceSessions, SourceRange, SourceFixed:
		return nil
	}
	return fmt.Errorf("unknown source: %s", s)
}

// TripDetail is an entry as the optimizer page shows it: the goal at the departure
// is the real one, not the one the optimizer is given
type TripDetail struct {
	Occasion string    `json:"occasion"`
	Depart   time.Time `json:"depart"`
	Return   time.Time `json:"return"`
	Km       float64   `json:"km,omitempty"` // the distance that counts, a round trip twice
	Percent  int       `json:"percent"`
	Reserve  int       `json:"reserve"`
	Goal     int       `json:"goal"` // soc to leave with, 0 = none
}

// TripsDetail is what the optimizer page knows of a vehicle's absences: the
// entries within reach and the energy in Wh by which goals after a return were
// raised (the optimizer does not know the vehicle uses it on the way)
type TripsDetail struct {
	Entries []TripDetail `json:"entries"`
	Raised  float64      `json:"raised,omitempty"`
}
