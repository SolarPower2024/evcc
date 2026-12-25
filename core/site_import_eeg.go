package core

// Custom extension: the import from an energy community (EEG) in the grid chart.
// A Home Assistant energy counter meters it, recorded per 15 minute slot by a
// collector of group "meter" (title "import-eeg", in no balance), shown as a
// bar of its own in the grid chart (route feedinsplit). It also gives the power
// drawn from the community (importEegPower) for the session prices and the EEG
// import of the energy page. Without a counter nothing here runs.
// Reading and recording the counter is shared with the export counter, see
// site_feedin_eeg.go.
// Why: wiki fork/eeg-feedin.md, „Aufzeichnung“.

import (
	"slices"
	"time"
)

func (site *Site) importEeg() *feedInEegState {
	return &site.lms().importEeg
}

// restoreImportEeg restores the counter of the EEG import
func (site *Site) restoreImportEeg() {
	site.restoreEegCounter(site.importEeg())
}

// updateImportEeg records the counter of the EEG import, see updateEegCounter
func (site *Site) updateImportEeg() {
	site.updateEegCounter(site.importEeg())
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

	return eegPowerOf(s.readings, s.now())
}
