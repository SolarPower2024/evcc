package core

// Custom extension: snow on the pv modules. With a switch in the ui the user
// says "snow lies": the optimizer then plans without solar yield, as the
// forecast shows a yield the modules do not deliver. The switch turns itself
// off once the system produces near the forecast again; the detection, on by
// default, also turns it on (weather and measurement), see site_snow_auto.go.
// The ui only notes that snow is on; setting it by hand and the detection
// switch are in the debug dialog. See the README for the rules.

import (
	"sync"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/tariff"
	optimizer "github.com/evcc-io/optimizer/client"
)

const (
	// a completed slot counts as free when the pv energy is at least this share of the forecast
	snowClearRatio = 0.7
	// the switch turns off after this many free slots in a row
	snowClearSlots = 4
	// slots with less forecast energy (Wh) say nothing: night, dawn, overcast
	snowMinForecastWh = 100
	// a completed slot counts as covered when the pv energy is below this share of the forecast
	snowCoveredRatio = 0.2
	// the measurement turns the switch on after this many covered slots in a row
	snowCoveredSlots = 4
	// ... at this air temperature in °C or below (last value of the weather data)
	snowCoveredMaxTemp = 3.0
	// the last value of the weather data counts this long
	snowTempMaxAge = 2 * time.Hour
	// from this battery soc in % the pv may be curtailed (zero export): a slot
	// says nothing about snow
	snowCurtailSoc = 95.0
)

// snowState is the state of snow on pv
type snowState struct {
	mu    sync.Mutex
	cover bool      // the switch
	clear int       // free slots in a row, memory only
	low   int       // covered slots in a row, memory only
	slot  time.Time // start of the last slot rated, memory only

	// the real forecast energy (kWh) of the running and the completed slot,
	// memory only: the collector holds 0 while the switch is on
	fcSlot, fcPrevSlot time.Time
	fcCur, fcPrev      float64

	// detection from the weather, see site_snow_auto.go
	autoOff  bool      // the setting: the detection is off, on by default
	byAuto   bool      // the switch was turned on by the detection
	seen     time.Time // end of the last snow slot counted
	fetchAt  time.Time // last attempt, memory only
	fetching bool      // an attempt is running, memory only
	failed   bool      // the last attempt failed, memory only

	// the measurement as second way on: armed by snowfall at the location until
	// the roof is reported free (fall after free)
	fall   time.Time // end of the last quarter hour of snowfall
	free   time.Time // the roof was last reported free
	temp   float64   // air temperature of the last quarter hour of the weather data, memory only
	tempAt time.Time // its end, memory only
}

// snow returns the snow on pv state
func (site *Site) snow() *snowState {
	return &site.custom.snow
}

// restoreSnowCover applies the persisted switch
func (site *Site) restoreSnowCover() {
	s := site.snow()

	s.mu.Lock()
	if v, err := settings.Bool(keys.SnowCover); err == nil {
		s.cover = v
	}
	if v, err := settings.Bool(keys.SnowCoverAuto); err == nil {
		s.byAuto = v && s.cover
	}
	if v, err := settings.Bool(keys.SnowAutoOff); err == nil {
		s.autoOff = v
	}
	if v, err := settings.Time(keys.SnowSeen); err == nil {
		s.seen = v
	}
	if v, err := settings.Time(keys.SnowFall); err == nil {
		s.fall = v
	}
	if v, err := settings.Time(keys.SnowFree); err == nil {
		s.free = v
	}
	cover, byAuto, autoOff := s.cover, s.byAuto, s.autoOff
	s.mu.Unlock()

	site.publish(keys.SnowCover, cover)
	site.publish(keys.SnowCoverAuto, byAuto)
	site.publish(keys.SnowAutoOff, autoOff)
	site.updateSnowAvailable()
}

// GetSnowCover returns the snow on pv switch
func (site *Site) GetSnowCover() bool {
	s := site.snow()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.cover
}

// SetSnowCover switches snow on pv by hand. The optimizer runs again at once,
// as for upstream's adjusted forecast. Off by hand also says the roof is free:
// the measurement does not turn it on again until it has snowed anew.
func (site *Site) SetSnowCover(val bool) error {
	if !val {
		site.snowFree(time.Now())
	}

	if site.setSnowCover(val, false) {
		site.log.INFO.Println("pv snow cover", snowOnOff(val)+": by hand")
	}

	return nil
}

// snowOnOff is the word for the switch in the log
func snowOnOff(val bool) string {
	if val {
		return "on"
	}
	return "off"
}

// setSnowCover switches snow on pv, byAuto when the detection turns it on, and
// returns whether the switch changed
func (site *Site) setSnowCover(val, byAuto bool) bool {
	s := site.snow()

	s.mu.Lock()
	changed := s.cover != val
	if changed {
		s.cover = val
		s.byAuto = val && byAuto
	}
	s.clear, s.low = 0, 0
	s.slot = time.Time{}
	s.mu.Unlock()

	if !changed {
		return false
	}

	site.log.DEBUG.Println("set snow on pv:", val, "automatic:", val && byAuto)
	settings.SetBool(keys.SnowCover, val)
	settings.SetBool(keys.SnowCoverAuto, val && byAuto)
	site.publish(keys.SnowCover, val)
	site.publish(keys.SnowCoverAuto, val && byAuto)

	site.optimizerTrigger(true)

	return true
}

// snowArmed returns whether it has snowed at the location since the roof was
// last reported free: the measurement may then turn the switch on
func (s *snowState) armed() bool {
	return s.fall.After(s.free)
}

// snowFree says the roof is free as of now: the measurement is not armed
// until it has snowed anew
func (site *Site) snowFree(now time.Time) {
	s := site.snow()

	s.mu.Lock()
	s.free = now
	s.mu.Unlock()

	settings.SetTime(keys.SnowFree, now)
}

// snowClearStep rates a completed slot: the new count of free slots in a row
// and whether the switch turns off. A slot with too little forecast energy
// leaves the count as it is.
func snowClearStep(count int, pv, fcst float64) (int, bool) {
	if fcst < snowMinForecastWh {
		return count, false
	}

	if pv/fcst >= snowClearRatio {
		count++
	} else {
		count = 0
	}

	return count, count >= snowClearSlots
}

// snowCoveredStep rates a completed slot the other way: the new count of
// covered slots in a row (pv under a fifth of the forecast) and whether the
// measurement turns the switch on. A slot with too little forecast energy
// leaves the count as it is.
func snowCoveredStep(count int, pv, fcst float64) (int, bool) {
	if fcst < snowMinForecastWh {
		return count, false
	}

	if pv/fcst < snowCoveredRatio {
		count++
	} else {
		count = 0
	}

	return count, count >= snowCoveredSlots
}

// snowSolarForecast is the forecast energy of the running slot for the forecast
// collector (hook in solarDetails), with one clock reading for slot and value.
func (site *Site) snowSolarForecast(solar api.Rates) float64 {
	now := time.Now()
	return site.snowForecastEnergy(forecastSlotEnergy(solar, now), now)
}

// snowForecastEnergy returns the forecast energy in kWh of the running slot the
// collector stores: 0 while the switch is on, so the energy view counts no
// forecast for snow days. The real value is kept for the rating of the slot,
// see snowForecastSlot.
func (site *Site) snowForecastEnergy(e float64, now time.Time) float64 {
	s := site.snow()

	s.mu.Lock()
	defer s.mu.Unlock()

	if slot := now.Truncate(tariff.SlotDuration); !slot.Equal(s.fcSlot) {
		if slot.Equal(s.fcSlot.Add(tariff.SlotDuration)) {
			s.fcPrevSlot, s.fcPrev = s.fcSlot, s.fcCur
		} else {
			// a gap: the completed slot is not known
			s.fcPrevSlot = time.Time{}
		}
		s.fcSlot = slot
	}
	s.fcCur = e

	if s.cover {
		return 0
	}
	return e
}

// snowForecastSlot returns the real forecast energy in Wh of the completed
// slot starting at slot, false when it was not seen (restart, gap)
func (site *Site) snowForecastSlot(slot time.Time) (float64, bool) {
	s := site.snow()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.fcPrevSlot.IsZero() || !s.fcPrevSlot.Equal(slot) {
		return 0, false
	}
	return s.fcPrev * 1e3, true
}

// snowSlotEnergy returns the summed energy in Wh of the last completed metrics
// slot of the collectors, false until all of them have it
func (site *Site) snowSlotEnergy(refs ...string) (float64, bool) {
	if len(refs) == 0 {
		return 0, false
	}

	var sum float64
	for _, ref := range refs {
		c, ok := site.collectors[ref]
		if !ok {
			return 0, false
		}

		v, ok := c.LastSlotEnergy()
		if !ok {
			return 0, false
		}
		sum += v
	}

	return sum * 1e3, true
}

// updateSnowCover rates every completed slot once while the switch is on or the
// roof is not reported free after snowfall, called with the clock's time each
// cycle. The switch turns off after enough free slots; after snowfall it turns
// on after enough covered slots in a mild air (second way besides the weather,
// see site_snow_auto.go).
func (site *Site) updateSnowCover(now time.Time) {
	site.updateSnowAuto(now)

	s := site.snow()

	s.mu.Lock()
	on, armed, count, low, last := s.cover, s.armed(), s.clear, s.low, s.slot
	s.mu.Unlock()
	was := on

	// the slot the collectors report as completed
	slot := now.Truncate(tariff.SlotDuration).Add(-tariff.SlotDuration)

	if !(on || armed) || slot.Equal(last) {
		return
	}

	// the same energies upstream's blend of the first slots uses, the forecast
	// unscaled but the real one, not the 0 stored while the switch is on; until
	// the slot is there it is tried again next cycle
	pv, ok := site.snowSlotEnergy(site.Meters.PVMetersRef...)
	if !ok {
		return
	}
	fcst, ok := site.snowForecastSlot(slot)
	if !ok {
		return
	}

	count, free := snowClearStep(count, pv, fcst)
	covered := false
	if !site.snowCurtailed() {
		low, covered = snowCoveredStep(low, pv, fcst)
	}

	s.mu.Lock()
	if s.cover != was || !s.slot.Equal(last) {
		// switched meanwhile, the counts were reset: rate the next slot
		s.mu.Unlock()
		return
	}
	on, armed = s.cover, s.armed()
	// snow the detection counted is still to come, e.g. tonight's snow found on a
	// sunny afternoon: the free modules of now say nothing about tomorrow
	if free && on && s.seen.After(now) {
		free, count = false, 0
	}
	temp, tempOk := s.temp, !s.autoOff && now.Sub(s.tempAt) <= snowTempMaxAge
	s.clear, s.low, s.slot = count, low, slot
	s.mu.Unlock()

	switch {
	case free:
		// the roof is free, also while the switch is off
		site.snowFree(now)
		if site.setSnowCover(false, false) {
			site.log.INFO.Println("pv snow cover off: production back to 70 % of the forecast for 1 h")
		}
	case covered && !on && armed && tempOk && temp <= snowCoveredMaxTemp:
		if site.setSnowCover(true, true) {
			site.log.INFO.Printf("pv snow cover on: production under 20 %% of the forecast for 1 h after snowfall at %.0f °C", temp)
		}
	}
}

// snowCurtailed returns whether the pv may be curtailed: a full battery (zero
// export) or a HEMS curtailment. Low production then says nothing about snow,
// the measurement does not turn the switch on.
func (site *Site) snowCurtailed() bool {
	site.RLock()
	curtail := site.curtailPercent
	site.RUnlock()

	if curtail != nil && *curtail < 100 {
		return true
	}

	if !site.batteryConfigured() {
		return false
	}

	soc, known := site.batterySocRead()

	return !known || soc >= snowCurtailSoc
}

// applySnowCover takes the solar yield out of the optimizer request while the
// switch is on, after upstream has built the series
func (site *Site) applySnowCover(req *optimizer.OptimizationInput) {
	if !site.GetSnowCover() {
		return
	}

	clear(req.TimeSeries.Ft)
}
