package core

// Custom extension: the two Home Assistant energy counters of an energy community
// (EEG), export and import, each recorded per 15 minute slot by a collector of
// group "meter" (in no balance). The export counter meters the part sold at the
// EEG price, the standard part is derived from the persisted slots, see
// core/metrics/feedin_eeg_custom.go; the import counter is described in
// site_import_eeg.go. Only counters are involved; without one nothing here runs.
// Why: wiki fork/eeg-feedin.md, „Aufzeichnung“.

import (
	"fmt"
	"time"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/db/settings"
)

type feedInEegState struct {
	haReader                     // the energy counter, kWh
	collector *metrics.Collector // records the counter per slot
	price     *float64           // price per kWh, nil = not set
	priceSlot time.Time          // last slot whose price was persisted (export state only)
	readings  []eegReading       // recent counter readings, for the power (import state only)
}

func (site *Site) eeg() *feedInEegState {
	return &site.lms().eeg
}

// restoreFeedInEeg restores the counter of the EEG export
func (site *Site) restoreFeedInEeg() {
	site.restoreEegCounter(site.eeg())
}

// updateFeedInEeg records the counter of the EEG export, see updateEegCounter
func (site *Site) updateFeedInEeg() {
	site.updateEegCounter(site.eeg())
}

// eegNames returns what tells the two counters apart: the name in the log, the
// setting of the entity and the meter it is recorded as
func (site *Site) eegNames(s *feedInEegState) (label, key, meter string) {
	if s == site.importEeg() {
		return "import eeg", keys.ImportEegEntity, metrics.ImportEeg
	}
	return "feed-in eeg", keys.FeedInEegEntity, metrics.FeedInEeg
}

// restoreEegCounter resolves the persisted counter. It is not validated against
// Home Assistant here, so an unreachable instance at boot does not drop it.
func (site *Site) restoreEegCounter(s *feedInEegState) {
	label, key, _ := site.eegNames(s)
	if entity, err := settings.String(key); err == nil && entity != "" {
		if err := site.applyEegCounter(s, entity, false); err != nil {
			site.log.ERROR.Printf("%s: %v", label, err)
		}
	}
}

// setEegCounter sets the Home Assistant energy counter of the EEG export or
// import, in kWh, Wh or MWh. Empty turns it off.
func (site *Site) setEegCounter(s *feedInEegState, entity string) error {
	if cur, _ := eegPair(s); entity == cur {
		return nil
	}

	if err := site.applyEegCounter(s, entity, true); err != nil {
		return err
	}

	label, key, _ := site.eegNames(s)
	site.log.DEBUG.Println("set "+label+" entity:", entity)
	settings.SetString(key, entity)

	return nil
}

// checkEegEntity checks a Home Assistant energy counter of an EEG setting, in
// kWh, Wh or MWh, see checkHAEntity
func (site *Site) checkEegEntity(entity string) error {
	return site.checkHAEntity(entity, func(unit string) error {
		if unit != "kWh" && unit != "Wh" && unit != "MWh" {
			return fmt.Errorf("must be an energy counter in kWh or Wh, not %q", unit)
		}
		return nil
	})
}

// applyEegCounter resolves the counter. A changed counter starts a fresh
// recording without the previous counter's reading, so the difference between
// the two is not taken as energy. The running slot is dropped then.
func (site *Site) applyEegCounter(s *feedInEegState, entity string, changed bool) error {
	var get func() (float64, error)

	if entity != "" {
		conn, err := site.haConnection()
		if err != nil {
			// keep the name, so the ui shows what is configured, as for the peak entities
			s.mu.Lock()
			s.entity, s.get = entity, nil
			s.mu.Unlock()
			return err
		}
		// GetFloatState converts Wh and MWh to kWh
		get = func() (float64, error) { return conn.GetFloatState(entity) }
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if (s.collector == nil || changed) && db.Instance != nil {
		var opt []func(*metrics.Accumulator)
		if s.clock != nil {
			opt = append(opt, metrics.WithClock(s.clock))
		}

		// titled with its name, so the energy page can leave it out of its meters
		_, _, meter := site.eegNames(s)
		c, err := metrics.NewCollector(metrics.Meter, meter, meter, opt...)
		if err != nil {
			return err
		}

		// drops the reading restored from the database
		if changed {
			if err := c.SetCapabilities(false, false); err != nil {
				return err
			}
		}

		s.collector = c
	}

	s.entity, s.get, s.failing = entity, get, false
	s.readings = nil // a counter of its own, its readings do not follow the previous one

	return nil
}

// updateEegCounter records the counter. Called every cycle, does nothing without
// a counter.
func (site *Site) updateEegCounter(s *feedInEegState) {
	label, _, _ := site.eegNames(s)
	now := s.now()

	// taken together with get, so a reading is never recorded as another counter's
	var c *metrics.Collector
	entity, get := s.open(site, label, now,
		func(entity string) error { return site.applyEegCounter(s, entity, false) },
		func() { c = s.collector })
	if get == nil || c == nil {
		return
	}

	v, err := s.read(site, label, entity, now, get)
	if err != nil {
		return
	}

	// only the import has a power, see importEegPower
	if s == site.importEeg() {
		s.mu.Lock()
		s.readings = addEegReading(s.readings, now, v)
		s.mu.Unlock()
	}

	if err := c.SetEnergyMeterTotal(v); err != nil {
		site.log.ERROR.Printf("%s: %v", label, err)
	}
}
