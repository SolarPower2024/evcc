package core

// Custom extension: hand the battery back when evcc stops, see releasePeak. Best effort
// within peakShutdownBudget; after a crash or kill the stored peakShavingOwned makes the
// first cycle after the next start hand back.
// Why: wiki fork/peak-shaving.md, Zurückgeben, was evcc hielt.

import (
	"time"

	"github.com/evcc-io/evcc/cmd/shutdown"
)

// peakShutdownBudget is how long the shutdown function may take: the supervisor stops the
// add-on after 30 s, evcc waits max(interval, 5 s) for the shutdown functions.
var peakShutdownBudget = 8 * time.Second

// registerShutdown is evcc's registration of a shutdown function, replaced in tests
var registerShutdown = shutdown.Register

// registerPeakShutdown registers the hand back with evcc's shutdown functions, once
func (site *Site) registerPeakShutdown() {
	s := site.peak()

	s.shutdownOnce.Do(func() { registerShutdown(site.releasePeakOnShutdown) })
}

// peakStopped reports whether evcc is stopping: the cycle writes nothing any more
func (site *Site) peakStopped() bool {
	s := site.peak()

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.stopped
}

// releasePeakOnShutdown stops the cycle's writes and hands back what the fork
// holds, within peakShutdownBudget
func (site *Site) releasePeakOnShutdown() {
	s := site.peak()

	// the shutdown functions run beside a cycle that may still be running
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()

	// a call that timed out in that cycle would have every call of the hand back
	// refused until the cycle ends, see site_ha_guard.go
	site.haStop()

	site.saveLmEvents(true)

	done := make(chan struct{})

	go func() {
		defer close(done)
		site.releasePeak()
	}()

	select {
	case <-done:
	case <-time.After(peakShutdownBudget):
		site.log.WARN.Printf("peak shaving: handing back took longer than %s, stopping anyway", peakShutdownBudget)
	}
}

// releasePeak hands back what the fork holds (grid charge power, manual control, limit and
// switch of the peak shaving), see wiki fork/peak-marstek-omnibattery.md. What does not
// land stays marked as held.
func (site *Site) releasePeak() {
	s := site.peak()

	// a running cycle finishes its call first
	s.out.Lock()
	defer s.out.Unlock()

	s.mu.Lock()
	typ, limit, limitEntity, protOwned := s.batteryType, s.limit, s.protLimit, s.protOwned
	chargeSet, charging := s.chargeSet, s.chargeSetpoint > 0
	s.mu.Unlock()

	if typ == batteryTypeMarstek {
		if site.omniRequestMode() && !site.releaseRequest() {
			// no limit either: it would renew the sign of life of the request left
			site.log.INFO.Println("peak shaving: the request stays, the controller lets go without the sign of life")
			return
		}

		if !site.releaseOmni() {
			site.log.INFO.Println("peak shaving: the manual control stays on, released with the next start")
		}

		site.restoreOmniThreshold()

		if protOwned && limitEntity != "" && limit > 0 {
			if conn, err := site.haConnection(); err == nil {
				site.omniWriteLimit(conn, limitEntity, limit, omniLimitBasis(limitBasisNoWindow, limit), false, false)
			}
		}

		return
	}

	if charging && chargeSet != nil {
		site.releaseOutput("grid charge power", chargeSet, 0)
	}

	site.releaseProt()

	// the limit 0 tells the integration evcc is gone: it lets the battery go at once
	if limitEntity != "" {
		if conn, err := site.haConnection(); err == nil {
			site.logWrite("byd peak shaving limit", "write 0W", conn.CallNumberService(limitEntity, 0))
		}
	}
}
