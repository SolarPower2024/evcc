package core

// Custom extension: detect snow from the weather. The detection is on unless
// it is switched off in the debug dialog. The weather forecast of Open-Meteo is
// fetched every 30 minutes for the location of the Open-Meteo solar forecast.
// Enough new snow in the last 24 hours or before the next sunrise turns the
// switch of site_snow.go on, so the plan for the first snow day already runs
// without solar yield. Snowfall seen at the location also arms the measurement
// there as a second way on (little yield after snowfall, until the roof was
// reported free). Turning off stays with the measurement there. Without the
// detection, or without an Open-Meteo solar forecast, nothing happens. See the
// README for the rules.

import (
	"fmt"
	"sort"
	"time"

	"github.com/evcc-io/evcc/api/globalconfig"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util/config"
	"github.com/evcc-io/evcc/util/request"
	"github.com/evcc-io/evcc/util/templates"
	"github.com/spf13/cast"
)

const (
	// the weather is fetched this often, a failed attempt is repeated after it as well
	snowAutoInterval = 30 * time.Minute
	// snow in cm within snowAutoWindow turns the switch on
	snowAutoMinCm = 1.0
	// only snow at this air temperature in °C or below lies on the modules
	snowAutoMaxTemp = 1.0
	// window of the snow amount, looking back as far as it is long
	snowAutoWindow = 24 * time.Hour
	// the template of the solar forecast the location is taken from
	snowAutoTemplate = "open-meteo"
)

// snowAutoURI is the Open-Meteo forecast, a variable for the tests
var snowAutoURI = "https://api.open-meteo.com/v1/forecast"

// snowSlot is a quarter hour of the weather forecast
type snowSlot struct {
	End  time.Time // the amounts are those of the quarter hour before
	Cm   float64   // snowfall in cm
	Temp float64   // air temperature in °C
}

// snowWeather is the weather data of Open-Meteo
type snowWeather struct {
	Slots    []snowSlot
	Sunrises []time.Time
}

// snowResponse is the part of Open-Meteo's answer that is used
type snowResponse struct {
	Minutely15 struct {
		Time     []int64    `json:"time"`
		Snowfall []*float64 `json:"snowfall"`
		Temp     []*float64 `json:"temperature_2m"`
	} `json:"minutely_15"`
	Daily struct {
		Sunrise []int64 `json:"sunrise"`
	} `json:"daily"`
}

// weather converts the answer, quarter hours without a value are left out
func (r snowResponse) weather() snowWeather {
	var res snowWeather

	m := r.Minutely15
	for i, t := range m.Time {
		if i >= len(m.Snowfall) || i >= len(m.Temp) || m.Snowfall[i] == nil || m.Temp[i] == nil {
			continue
		}
		res.Slots = append(res.Slots, snowSlot{time.Unix(t, 0).UTC(), *m.Snowfall[i], *m.Temp[i]})
	}

	for _, t := range r.Daily.Sunrise {
		res.Sunrises = append(res.Sunrises, time.Unix(t, 0).UTC())
	}

	return res
}

// snowUntil returns the end of the forecast that counts: the next sunrise,
// the snow of the day after is looked at again then. Without a sunrise in the
// data it is the length of the window.
func snowUntil(sunrises []time.Time, now time.Time) time.Time {
	for _, t := range sunrises {
		if t.After(now) {
			return t
		}
	}

	return now.Add(snowAutoWindow)
}

// snowFall returns the snow in cm the slots hold in the most snowy 24 hours,
// the end of the last snowy slot and whether the amount turns the switch on.
// Counted are the slots at or below the temperature limit from the last 24 hours
// until the end, that end after seen: snow counted before does not count again.
func snowFall(slots []snowSlot, now, until, seen time.Time) (cm float64, last time.Time, ok bool) {
	var snow []snowSlot
	for _, s := range slots {
		if s.Cm > 0 && s.Temp <= snowAutoMaxTemp && s.End.After(now.Add(-snowAutoWindow)) && !s.End.After(until) && s.End.After(seen) {
			snow = append(snow, s)
		}
	}

	sort.Slice(snow, func(i, j int) bool { return snow[i].End.Before(snow[j].End) })

	for i, from := range snow {
		var sum float64
		for _, s := range snow[i:] {
			if !s.End.Before(from.End.Add(snowAutoWindow)) {
				break
			}
			sum += s.Cm
		}
		cm = max(cm, sum)
	}

	if len(snow) > 0 {
		last = snow[len(snow)-1].End
	}

	// the sum of the quarter hours is not exact
	return cm, last, cm+1e-9 >= snowAutoMinCm
}

// snowCoordinates returns the location of the first Open-Meteo solar forecast
// of the tariffs set up in the ui
func snowCoordinates() (lat, lon float64, ok bool) {
	if db.Instance == nil {
		return 0, 0, false
	}

	var refs globalconfig.TariffRefs
	if err := settings.Json(keys.TariffRefs, &refs); err != nil {
		return 0, 0, false
	}

	for _, ref := range refs.Solar {
		id, err := config.IDForName(ref)
		if err != nil {
			continue
		}

		conf, err := config.ConfigByID(id)
		if err != nil || conf.Class != templates.Tariff || conf.Disable || conf.Data["template"] != snowAutoTemplate {
			continue
		}

		lat, errLat := cast.ToFloat64E(conf.Data["lat"])
		lon, errLon := cast.ToFloat64E(conf.Data["lon"])
		if errLat != nil || errLon != nil || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
			continue
		}

		return lat, lon, true
	}

	return 0, 0, false
}

// snowFetch gets the weather of the location
func (site *Site) snowFetch(lat, lon float64) (snowWeather, error) {
	uri := fmt.Sprintf("%s?latitude=%v&longitude=%v&minutely_15=snowfall,temperature_2m&daily=sunrise&past_days=1&forecast_days=2&timezone=GMT&timeformat=unixtime", snowAutoURI, lat, lon)

	var res snowResponse
	if err := request.NewHelper(site.log).GetJSON(uri, &res); err != nil {
		return snowWeather{}, err
	}

	w := res.weather()
	if len(w.Slots) == 0 {
		return snowWeather{}, fmt.Errorf("no weather data for %v, %v", lat, lon)
	}

	return w, nil
}

// updateSnowAvailable looks up the location and publishes whether an
// Open-Meteo solar forecast gives one
func (site *Site) updateSnowAvailable() (lat, lon float64, ok bool) {
	lat, lon, ok = snowCoordinates()
	site.publish(keys.SnowAutoAvailable, ok)

	return lat, lon, ok
}

// snowFallEnd returns the end of the last quarter hour up to now with snowfall
// at an air temperature at or below the limit, zero without one
func snowFallEnd(slots []snowSlot, now time.Time) (last time.Time) {
	for _, s := range slots {
		if s.Cm > 0 && s.Temp <= snowAutoMaxTemp && !s.End.After(now) && s.End.After(last) {
			last = s.End
		}
	}

	return last
}

// snowTempNow returns the air temperature of the last quarter hour up to now
// and its end, false without one
func snowTempNow(slots []snowSlot, now time.Time) (temp float64, end time.Time, ok bool) {
	for _, s := range slots {
		if !s.End.After(now) && s.End.After(end) {
			temp, end, ok = s.Temp, s.End, true
		}
	}

	return temp, end, ok
}

// GetSnowAuto returns whether snow is detected from the weather
func (site *Site) GetSnowAuto() bool {
	s := site.snow()

	s.mu.Lock()
	defer s.mu.Unlock()

	return !s.autoOff
}

// SetSnowAuto sets whether snow is detected from the weather, on by default
func (site *Site) SetSnowAuto(val bool) error {
	s := site.snow()

	s.mu.Lock()
	changed := s.autoOff == val
	s.autoOff = !val
	// the weather is fetched at the next cycle
	s.fetchAt = time.Time{}
	// snow set by hand goes off: from now on the detection decides
	byHand := changed && val && s.cover && !s.byAuto
	s.mu.Unlock()

	if !changed {
		return nil
	}

	site.log.DEBUG.Println("set snow detection:", val)
	settings.SetBool(keys.SnowAutoOff, !val)
	site.publish(keys.SnowAutoOff, !val)

	if byHand {
		site.setSnowCover(false, false)
	}

	return nil
}

// updateSnowAuto fetches the weather every 30 minutes while the detection is
// on, in the background as the request can take its time
func (site *Site) updateSnowAuto(now time.Time) {
	s := site.snow()

	s.mu.Lock()
	due := !s.autoOff && !s.fetching && (s.fetchAt.IsZero() || now.Sub(s.fetchAt) >= snowAutoInterval)
	if due {
		s.fetching = true
		s.fetchAt = now
	}
	s.mu.Unlock()

	if !due {
		return
	}

	// the location is read here, not in the background: the settings and the
	// database are not touched after the cycle
	lat, lon, ok := site.updateSnowAvailable()
	if !ok {
		s.mu.Lock()
		s.fetching = false
		s.mu.Unlock()
		return
	}

	go func() {
		defer func() {
			s.mu.Lock()
			s.fetching = false
			s.mu.Unlock()
		}()

		site.snowAutoFetch(now, lat, lon)
	}()
}

// snowAutoRun fetches the weather and turns the switch on for enough new snow
func (site *Site) snowAutoRun(now time.Time) {
	if !site.GetSnowAuto() {
		return
	}

	lat, lon, ok := site.updateSnowAvailable()
	if !ok {
		return
	}

	site.snowAutoFetch(now, lat, lon)
}

// snowAutoFetch fetches the weather for the location and turns the switch on
// for enough new snow
func (site *Site) snowAutoFetch(now time.Time, lat, lon float64) {
	if !site.GetSnowAuto() {
		return
	}

	s := site.snow()

	w, err := site.snowFetch(lat, lon)

	s.mu.Lock()
	failed := s.failed
	s.failed = err != nil
	auto, seen := !s.autoOff, s.seen
	s.mu.Unlock()

	if err != nil {
		// once per series of failures, the next attempts come every 30 minutes
		if !failed {
			site.log.WARN.Printf("snow detection: weather data not available: %v", err)
		} else {
			site.log.DEBUG.Printf("snow detection: weather data not available: %v", err)
		}
		return
	}
	if failed {
		site.log.INFO.Println("snow detection: weather data available again")
	}

	if !auto {
		// switched off meanwhile
		return
	}

	site.snowArm(w.Slots, now)

	cm, last, ok := snowFall(w.Slots, now, snowUntil(w.Sunrises, now), seen)
	if !ok {
		site.log.TRACE.Printf("snow detection: %.2f cm of snow, below %.0f cm", cm, snowAutoMinCm)
		return
	}

	// the snow is counted: it does not turn the switch on again, also not after
	// the switch went off by the measurement or by hand
	s.mu.Lock()
	s.seen = last
	on := s.cover
	s.mu.Unlock()
	settings.SetTime(keys.SnowSeen, last)

	if on {
		return
	}

	if site.setSnowCover(true, true) {
		site.log.INFO.Printf("pv snow cover on: weather, %.1f cm of snow at up to %.0f °C until %s", cm, snowAutoMaxTemp, last.Local().Format("2006-01-02 15:04"))
	}
}

// snowArm takes what the measurement needs from the weather data: the air
// temperature of now and the snowfall seen at the location, which arms the
// measurement as second way on until the roof is reported free
func (site *Site) snowArm(slots []snowSlot, now time.Time) {
	s := site.snow()

	fall := snowFallEnd(slots, now)
	temp, end, ok := snowTempNow(slots, now)

	s.mu.Lock()
	if ok {
		s.temp, s.tempAt = temp, end
	}
	armed := fall.After(s.fall)
	if armed {
		s.fall = fall
	}
	s.mu.Unlock()

	if armed {
		settings.SetTime(keys.SnowFall, fall)
	}
}
