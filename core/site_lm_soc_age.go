package core

// Custom extension: evcc keeps the last battery soc when a read fails, without a time
// limit. The fork's grid charging stops at a soc, so with an old one it would charge past
// its target. Here the start of the failing reads is noted, and grid charging pauses once
// they last too long.
// Why: wiki fork/grid-charging.md.

import "time"

// batterySocMaxAge is how long grid charging goes by a soc that is no longer read
const batterySocMaxAge = 5 * time.Minute

// trackBatterySoc notes since when the soc reads of battery i fail, err is the last read
func (site *Site) trackBatterySoc(i int, err error) {
	s := site.lms()
	name := site.batteryMeters[i].Config().Name

	s.readMu.Lock()
	defer s.readMu.Unlock()

	if err == nil {
		delete(s.socFailing, name)
		return
	}

	if s.socFailing == nil {
		s.socFailing = make(map[string]time.Time)
	}
	if _, ok := s.socFailing[name]; !ok {
		s.socFailing[name] = time.Now()
	}
}

// batterySocStale reports whether the soc of any battery has not been read for too long.
// One is enough: the total soc is no longer true then.
func (site *Site) batterySocStale() bool {
	s := site.lms()

	s.readMu.Lock()
	defer s.readMu.Unlock()

	// by device, one that was removed no longer counts
	for _, dev := range site.batteryMeters {
		if since, ok := s.socFailing[dev.Config().Name]; ok && time.Since(since) >= batterySocMaxAge {
			return true
		}
	}

	return false
}
