package auth

import (
	"strings"
	"sync"
	"time"
)

const (
	// maxEntries bounds memory when failures arrive for many distinct names.
	maxEntries = 10000
	// maxNameBytes is the longest name worth tracking. Account names are at most 64
	// bytes, so a longer name cannot belong to anyone and is never stored.
	maxNameBytes = 64
)

type throttleEntry struct {
	fails int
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
	if len(name) > maxNameBytes {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	key := strings.ToLower(name)
	e := t.entries[key]
	if e == nil {
		if len(t.entries) >= maxEntries && !t.makeRoom(now) {
			return // every tracked name is locked; nothing may be evicted
		}
		e = &throttleEntry{}
		t.entries[key] = e
	}
	e.fails++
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

// makeRoom evicts names that are not locked right now and reports whether any were.
// Locks in force are never evicted, so flooding the table cannot release one; the
// cost is that a flood can make other names lose their count of earlier failures.
func (t *Throttle) makeRoom(now time.Time) bool {
	freed := false
	for k, e := range t.entries {
		if !now.Before(e.until) {
			delete(t.entries, k)
			freed = true
		}
	}
	return freed
}
