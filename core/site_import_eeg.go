package core

// Custom extension: the import from an energy community (EEG) in the grid chart.
//
// The grid meter of such a plant often shows the supplier's import only, the
// part from the energy community is counted as pv ("PV Papa"). A Home Assistant
// energy counter meters the import from the community. It is recorded like any
// other meter, per 15 minute slot, by a collector of group "meter" (title
// "import-eeg"), which upstream keeps out of every balance, and shown as a green
// bar of its own in the grid chart of the energy page (route feedinsplit).
//
// The counter is also the truth for the power drawn from the community (importEegPower),
// which prices the charging sessions (site_eeg_price.go), and its slots are the EEG
// import of the summary and the costs per consumer of the energy page
// (core/metrics/eeg_summary_custom.go, eeg_flow_custom.go). Balances,
// self-sufficiency and every control stay as they are. Without a counter nothing
// here runs.

import (
	"errors"
	"slices"
	"time"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/db/settings"
)

func (site *Site) importEeg() *feedInEegState {
	return &site.lms().importEeg
}

// restoreImportEeg resolves the persisted counter. It is not validated against
// Home Assistant here, so an unreachable instance at boot does not drop it.
func (site *Site) restoreImportEeg() {
	if entity, err := settings.String(keys.ImportEegEntity); err == nil && entity != "" {
		if err := site.applyImportEegEntity(entity, false); err != nil {
			site.log.ERROR.Printf("import eeg: %v", err)
		}
	}

}

// GetImportEegEntity returns the Home Assistant counter of the EEG import
func (site *Site) GetImportEegEntity() string {
	s := site.importEeg()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.entity
}

// SetImportEegEntity sets the Home Assistant energy counter of the EEG import,
// in kWh, Wh or MWh. Empty turns the display off.
func (site *Site) SetImportEegEntity(entity string) error {
	if entity == site.GetImportEegEntity() {
		return nil
	}

	if err := site.applyImportEegEntity(entity, true); err != nil {
		return err
	}

	site.log.DEBUG.Println("set import eeg entity:", entity)
	settings.SetString(keys.ImportEegEntity, entity)

	return nil
}

// applyImportEegEntity resolves the counter. A changed counter starts a fresh
// recording without the previous counter's reading, so the difference between
// the two is not taken as import. The running slot is dropped then.
func (site *Site) applyImportEegEntity(entity string, changed bool) error {
	var get func() (float64, error)

	if entity != "" {
		conn, err := site.haConnection()
		if err != nil {
			// keep the name, so the ui shows what is configured, as for the peak entities
			s := site.importEeg()
			s.mu.Lock()
			s.entity, s.get = entity, nil
			s.mu.Unlock()
			return err
		}
		// GetFloatState converts Wh and MWh to kWh
		get = func() (float64, error) { return conn.GetFloatState(entity) }
	}

	s := site.importEeg()

	s.mu.Lock()
	defer s.mu.Unlock()

	if (s.collector == nil || changed) && db.Instance != nil {
		var opt []func(*metrics.Accumulator)
		if s.clock != nil {
			opt = append(opt, metrics.WithClock(s.clock))
		}

		// titled with its name, so the energy page can leave it out of its meters
		c, err := metrics.NewCollector(metrics.Meter, metrics.ImportEeg, metrics.ImportEeg, opt...)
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

// updateImportEeg records the EEG import counter. Called every cycle, does
// nothing without a counter.
func (site *Site) updateImportEeg() {
	s := site.importEeg()

	now := time.Now()
	if s.clock != nil {
		now = s.clock.Now()
	}

	s.mu.Lock()
	entity, get, c, wait := s.entity, s.get, s.collector, now.Before(s.retryAt)
	s.mu.Unlock()

	// Home Assistant was not reachable when the counter was resolved: resolve again, at
	// most once per retry period
	if entity != "" && get == nil && !wait {
		if err := site.applyImportEegEntity(entity, false); err != nil {
			s.mu.Lock()
			warn := !s.failing
			s.failing, s.retryAt = true, now.Add(eegRetry)
			s.mu.Unlock()
			if warn {
				site.log.WARN.Printf("import eeg: %s: %v", entity, err)
			}
			return
		}
		s.mu.Lock()
		get, c = s.get, s.collector
		s.mu.Unlock()
	}

	if get == nil || c == nil || wait {
		return
	}

	v, err := get()

	// refused after a call timed out in this cycle, that call logged the cause
	if errors.Is(err, errHAHung) {
		return
	}

	s.mu.Lock()
	warn, recovered := err != nil && !s.failing, err == nil && s.failing
	s.failing = err != nil
	if err != nil && isTimeout(err) {
		s.retryAt = now.Add(eegRetry)
	}
	s.mu.Unlock()

	switch {
	case warn:
		site.log.WARN.Printf("import eeg: %s: %v", entity, err)
	case recovered:
		site.log.INFO.Printf("import eeg: %s readable again", entity)
	}

	if err != nil {
		return
	}

	s.mu.Lock()
	s.readings = addEegReading(s.readings, now, v)
	s.mu.Unlock()

	if err := c.SetEnergyMeterTotal(v); err != nil {
		site.log.ERROR.Printf("import eeg: %v", err)
	}
}

const (
	// eegPowerWindow is the span of the counter readings the power is taken from
	eegPowerWindow = 5 * time.Minute
	// eegPowerMinSpan is the least span between the first and the last reading
	eegPowerMinSpan = time.Minute
	// eegPowerStale is how old the last reading may be, older gives no power
	eegPowerStale = 10 * time.Minute
)

// eegReading is a reading of the EEG import counter, kWh
type eegReading struct {
	at  time.Time
	kwh float64
}

// addEegReading appends a reading and drops those out of the window. A counter
// that went back (reset, replaced) starts the window anew.
func addEegReading(list []eegReading, now time.Time, kwh float64) []eegReading {
	if n := len(list); n > 0 && kwh < list[n-1].kwh {
		list = nil
	}

	list = append(list, eegReading{now, kwh})

	i := 0
	for i < len(list)-1 && now.Sub(list[i].at) > eegPowerWindow {
		i++
	}
	return slices.Clone(list[i:])
}

// eegPowerOf is the mean power in W between the first and the last reading of
// the window, 0 without two readings a minute apart or with a last reading that
// is too old
func eegPowerOf(list []eegReading, now time.Time) float64 {
	if len(list) < 2 {
		return 0
	}

	first, last := list[0], list[len(list)-1]
	span := last.at.Sub(first.at)
	if span < eegPowerMinSpan || now.Sub(last.at) > eegPowerStale {
		return 0
	}

	return max(0, (last.kwh-first.kwh)*1000/span.Hours())
}

// importEegPower is the power in W the plant takes from the energy community
// now: the difference of the counter over a window of 5 minutes. The counter is
// the truth (the power of the pv system it is set up as is the available one, not
// the one drawn), so over a charging session the sum is right, only the moment
// lags by up to the window. 0 without a complete pair.
func (site *Site) importEegPower() float64 {
	s := site.importEeg()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.entity == "" || s.price == nil {
		return 0
	}

	now := time.Now()
	if s.clock != nil {
		now = s.clock.Now()
	}

	return eegPowerOf(s.readings, now)
}
