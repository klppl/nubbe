package webadmin

import (
	"sync"
	"time"
)

const (
	defaultLoginLimit     = 10
	defaultLoginWindow    = 5 * time.Minute
	maxRateLimitKeys      = 4096
	maxLoginUsernameBytes = 256
	maxConcurrentLogins   = 4
)

// rateLimiter tracks sliding-window attempt timestamps per key.
type rateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	now     func() time.Time
	entries map[string][]time.Time
}

func newRateLimiter(limit int, window time.Duration, now func() time.Time) *rateLimiter {
	if now == nil {
		now = time.Now
	}
	return &rateLimiter{
		limit:   limit,
		window:  window,
		now:     now,
		entries: make(map[string][]time.Time),
	}
}

// reserve records an admitted login attempt before authentication starts.
func (rl *rateLimiter) reserve(key string) bool {
	if key == "" {
		return true
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := rl.now()
	cutoff := now.Add(-rl.window)
	ts := pruneTimestamps(rl.entries[key], cutoff)
	if len(ts) >= rl.limit {
		rl.entries[key] = ts
		return false
	}
	if len(ts) == 0 && len(rl.entries) >= maxRateLimitKeys {
		for k, v := range rl.entries {
			pruned := pruneTimestamps(v, cutoff)
			if len(pruned) == 0 {
				delete(rl.entries, k)
			} else {
				rl.entries[k] = pruned
			}
		}
		if len(rl.entries) >= maxRateLimitKeys {
			return false
		}
	}
	rl.entries[key] = append(ts, now)
	return true
}

func pruneTimestamps(ts []time.Time, cutoff time.Time) []time.Time {
	i := 0
	for i < len(ts) && !ts[i].After(cutoff) {
		i++
	}
	if i == 0 {
		return ts
	}
	if i >= len(ts) {
		return nil
	}
	return append([]time.Time(nil), ts[i:]...)
}
