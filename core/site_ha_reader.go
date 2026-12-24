package core

// Custom extension: one value from Home Assistant, read every cycle. Used by the
// two counters of the energy community (site_feedin_eeg.go) and the battery
// price (site_battery_price.go).

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/benbjohnson/clock"
)

// eegRetry is how long an entity is not read after a read timed out, Home
// Assistant does not answer then, see haGuard
const eegRetry = time.Minute

// haReader is an entity and what reads it. The mutex also guards the fields of
// the state it is embedded in.
type haReader struct {
	mu      sync.Mutex
	entity  string                  // Home Assistant entity, empty = off
	get     func() (float64, error) // resolved from entity
	failing bool                    // a failing read was logged
	retryAt time.Time               // no read before, after a timeout
	clock   clock.Clock             // for tests, nil = real time
}

func (r *haReader) now() time.Time {
	if r.clock != nil {
		return r.clock.Now()
	}
	return time.Now()
}

// open returns the entity and what reads it, nil while there is nothing to read:
// without an entity or in the wait after a failure. An entity that could not be
// resolved at the start (Home Assistant not reachable) is resolved again, at most
// once per retry period. taken runs under the lock together with taking the two.
func (r *haReader) open(site *Site, label string, now time.Time, resolve func(entity string) error, taken func()) (string, func() (float64, error)) {
	take := func() (string, func() (float64, error), bool) {
		r.mu.Lock()
		defer r.mu.Unlock()

		taken()
		return r.entity, r.get, now.Before(r.retryAt)
	}

	entity, get, wait := take()
	if wait {
		return entity, nil
	}
	if entity == "" || get != nil {
		return entity, get
	}

	if err := resolve(entity); err != nil {
		r.mu.Lock()
		warn := !r.failing
		r.failing, r.retryAt = true, now.Add(eegRetry)
		r.mu.Unlock()
		if warn {
			site.log.WARN.Printf("%s: %s: %v", label, entity, err)
		}
		return entity, nil
	}

	_, get, _ = take()
	return entity, get
}

// read reads the value. A failure is warned about once, the return is logged once,
// after a timeout there is no read for eegRetry. errHAHung changes and logs
// nothing: the call that timed out in this cycle logged the cause.
func (r *haReader) read(site *Site, label, entity string, now time.Time, get func() (float64, error)) (float64, error) {
	v, err := get()
	if errors.Is(err, errHAHung) {
		return 0, err
	}

	r.mu.Lock()
	warn, recovered := err != nil && !r.failing, err == nil && r.failing
	r.failing = err != nil
	if err != nil && isTimeout(err) {
		r.retryAt = now.Add(eegRetry)
	}
	r.mu.Unlock()

	switch {
	case warn:
		site.log.WARN.Printf("%s: %s: %v", label, entity, err)
	case recovered:
		site.log.INFO.Printf("%s: %s readable again", label, entity)
	}

	return v, err
}

// checkHAEntity checks the entity of an EEG setting: a sensor or input_number
// that Home Assistant knows, with a unit checkUnit takes. Empty is fine, it turns
// the setting off. The value may be missing now, it is read every cycle.
func (site *Site) checkHAEntity(entity string, checkUnit func(unit string) error) error {
	if entity == "" {
		return nil
	}

	if !strings.HasPrefix(entity, "sensor.") && !strings.HasPrefix(entity, "input_number.") {
		return fmt.Errorf("must be a sensor or input_number entity: %s", entity)
	}

	conn, err := site.haConnection()
	if err != nil {
		return err
	}
	state, err := conn.GetState(entity)
	if err != nil {
		return fmt.Errorf("%s: %w", entity, err)
	}
	if err := checkUnit(state.Attributes.UnitOfMeasurement); err != nil {
		return fmt.Errorf("%s %w", entity, err)
	}

	return nil
}
