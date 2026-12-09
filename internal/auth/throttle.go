package auth

import (
	"strings"
	"sync"
	"time"
)

// maxEntries bounds memory when failures arrive for many distinct names.
const maxEntries = 10000

type throttleEntry struct {
	fails int
	last  time.Time
	until time.Time
}

// Throttle locks a user name for a while after repeated failed logins.
type Throttle struct {
	mu      sync.Mutex
	max     int
	lock    time.Duration
	now     func() time.Time
	entries map[string]*throttleEntry
}

// NewThrottle locks a name for lock after max consecutive failures.
func NewThrottle(max int, lock time.Duration, now func() time.Time) *Throttle {
	return &Throttle{max: max, lock: lock, now: now, entries: map[string]*throttleEntry{}}
}

// Locked reports whether logins for name are currently refused.
func (t *Throttle) Locked(name string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.entries[strings.ToLower(name)]
	return e != nil && t.now().Before(e.until)
}

// Fail records a failed login for name.
func (t *Throttle) Fail(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	key := strings.ToLower(name)
	e := t.entries[key]
	if e == nil {
		if len(t.entries) >= maxEntries {
			t.prune(now)
		}
		e = &throttleEntry{}
		t.entries[key] = e
	}
	e.fails++
	e.last = now
	if e.fails >= t.max {
		e.fails = 0
		e.until = now.Add(t.lock)
	}
}

// Reset forgets failures for name after a successful login.
func (t *Throttle) Reset(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.entries, strings.ToLower(name))
}

// prune drops entries that are neither locked nor recently failed; if that frees
// nothing, it drops everything rather than grow without bound.
func (t *Throttle) prune(now time.Time) {
	for k, e := range t.entries {
		if now.After(e.until) && now.Sub(e.last) > t.lock {
			delete(t.entries, k)
		}
	}
	if len(t.entries) >= maxEntries {
		t.entries = map[string]*throttleEntry{}
	}
}
