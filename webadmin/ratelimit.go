package webadmin

import (
	"sync"
	"time"
)

const (
	defaultLoginLimit  = 10
	defaultLoginWindow = 5 * time.Minute
	maxRateLimitKeys   = 4096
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

// allowed reports whether key is currently below the rate limit without
// recording a new attempt.
func (rl *rateLimiter) allowed(key string) bool {
	if key == "" {
		return true
	}
	now := rl.now()
	cutoff := now.Add(-rl.window)

	rl.mu.Lock()
	defer rl.mu.Unlock()

	ts := pruneTimestamps(rl.entries[key], cutoff)
	if len(ts) == 0 {
		delete(rl.entries, key)
		return true
	}
	rl.entries[key] = ts
	return len(ts) < rl.limit
}

// record logs a failed attempt for key.
func (rl *rateLimiter) record(key string) {
	if key == "" {
		return
	}
	now := rl.now()
	cutoff := now.Add(-rl.window)

	rl.mu.Lock()
	defer rl.mu.Unlock()

	if len(rl.entries) >= maxRateLimitKeys {
		for k, v := range rl.entries {
			pruned := pruneTimestamps(v, cutoff)
			if len(pruned) == 0 {
				delete(rl.entries, k)
			} else {
				rl.entries[k] = pruned
			}
		}
		// If still at cap, evict an arbitrary stale-or-oldest bucket to bound memory.
		if len(rl.entries) >= maxRateLimitKeys {
			for k := range rl.entries {
				if k != key {
					delete(rl.entries, k)
					break
				}
			}
		}
	}

	ts := pruneTimestamps(rl.entries[key], cutoff)
	rl.entries[key] = append(ts, now)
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
