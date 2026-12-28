package public

import (
	"sync"
	"time"
)

const cliPollLimiterCapacity = 10000

// cliPollLimiter enforces the CLI polling interval in memory so that polls
// arriving too early are rejected before any database access.
type cliPollLimiter struct {
	mu      sync.Mutex
	entries map[string]*cliPollEntry
}

type cliPollEntry struct {
	next     time.Time
	interval time.Duration
	touched  time.Time
}

var cliPolls = &cliPollLimiter{entries: map[string]*cliPollEntry{}}

// throttle reports whether the poll came before the allowed time. Each early
// poll extends the backoff, bounded by the lifetime of the request.
func (l *cliPollLimiter) throttle(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.entries[key]
	if !ok || !now.Before(entry.next) {
		return false
	}
	entry.interval = min(entry.interval+cliPollInterval*time.Second, cliDeviceLifetime)
	entry.next = now.Add(entry.interval)
	entry.touched = now
	return true
}

// pending records a poll that did not complete, so the next one must wait.
func (l *cliPollLimiter) pending(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.entries[key]
	if !ok {
		l.makeRoom(now)
		entry = &cliPollEntry{interval: cliPollInterval * time.Second}
		l.entries[key] = entry
	}
	entry.next = now.Add(entry.interval)
	entry.touched = now
}

// makeRoom keeps the table bounded: expired entries go first, then an
// arbitrary one.
func (l *cliPollLimiter) makeRoom(now time.Time) {
	if len(l.entries) < cliPollLimiterCapacity {
		return
	}
	for key, entry := range l.entries {
		if now.Sub(entry.touched) > cliDeviceLifetime {
			delete(l.entries, key)
		}
	}
	for key := range l.entries {
		if len(l.entries) < cliPollLimiterCapacity {
			return
		}
		delete(l.entries, key)
	}
}
