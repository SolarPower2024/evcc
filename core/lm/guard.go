package lm

// Shed guard: a load that load management shed stays off for a while. Which loads
// are protected and for how long is set in the ui, see core/site_lm_guard.go.
// Why: wiki fork/lm-priorities.md, Abwurfschutz.

import (
	"sync"
	"time"
)

// guard is the Manager's shed guard state
type guard struct {
	guardMu     sync.Mutex
	guardLookup func(Load) time.Duration
	shedAt      map[Load]time.Time
	shedSince   map[Load]time.Time // when a load was shed, until it runs again, whatever the guard
}

// SetGuardLookup installs the lookup for how long a load stays off after a shed,
// 0 = not protected.
func (m *Manager) SetGuardLookup(f func(Load) time.Duration) {
	m.guardMu.Lock()
	defer m.guardMu.Unlock()
	m.guardLookup = f
}

// guardDuration is called without holding guardMu, the lookup may take locks.
func (m *Manager) guardDuration(l Load) time.Duration {
	m.guardMu.Lock()
	f := m.guardLookup
	m.guardMu.Unlock()

	if f == nil {
		return 0
	}
	return f(l)
}

// Shed records that load management switched l off at now and returns how long
// it stays off, 0 if it is not protected
func (m *Manager) Shed(l Load, now time.Time) time.Duration {
	d := m.guardDuration(l)

	m.guardMu.Lock()
	defer m.guardMu.Unlock()

	m.shedSince[l] = now

	if d <= 0 {
		return 0
	}

	m.shedAt[l] = now

	return d
}

// Guarded returns how long l stays off at now, 0 once it may run again. The
// duration is looked up on every call, so ui changes apply to a running guard.
func (m *Manager) Guarded(l Load, now time.Time) time.Duration {
	m.guardMu.Lock()
	at, ok := m.shedAt[l]
	m.guardMu.Unlock()

	if !ok {
		return 0
	}

	if left := at.Add(m.guardDuration(l)).Sub(now); left > 0 {
		return left
	}

	m.guardMu.Lock()
	delete(m.shedAt, l)
	m.guardMu.Unlock()

	return 0
}

// Resumed returns how long l was off when it runs again after a shed. It answers
// once per shed.
func (m *Manager) Resumed(l Load, now time.Time) (time.Duration, bool) {
	m.guardMu.Lock()
	defer m.guardMu.Unlock()

	at, ok := m.shedSince[l]
	if !ok {
		return 0, false
	}

	delete(m.shedSince, l)

	return now.Sub(at), true
}

// GuardedCount returns how many loads are held off at now
func (m *Manager) GuardedCount(now time.Time) int {
	m.guardMu.Lock()
	shed := make(map[Load]time.Time, len(m.shedAt))
	for l, at := range m.shedAt {
		shed[l] = at
	}
	m.guardMu.Unlock()

	var n int
	for l, at := range shed {
		if at.Add(m.guardDuration(l)).After(now) {
			n++
		}
	}

	return n
}

// ReleaseGuards lets every held-off load start again with the next cycle and
// returns how many were held off. The shed record for the event stays.
func (m *Manager) ReleaseGuards(now time.Time) int {
	n := m.GuardedCount(now)

	m.guardMu.Lock()
	clear(m.shedAt)
	m.guardMu.Unlock()

	return n
}

// ForgetShed drops the mark of a shed of l without an event: the load does not
// want to run any more, so what runs later is a new start.
func (m *Manager) ForgetShed(l Load) {
	m.guardMu.Lock()
	defer m.guardMu.Unlock()

	delete(m.shedSince, l)
}

// forgetAllShed drops all marks, see ClearEvents
func (m *Manager) forgetAllShed() {
	m.guardMu.Lock()
	defer m.guardMu.Unlock()

	clear(m.shedSince)
}
