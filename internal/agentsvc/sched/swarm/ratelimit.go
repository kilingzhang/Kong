//go:build !ios && !android

package swarm

import (
	"strings"
	"sync"
	"time"
)

// RateLimiter enforces a thread-safe per-member sliding-window message rate limit
// to prevent runaway workers from flooding board.jsonl.
type RateLimiter struct {
	mu      sync.Mutex
	max     int
	window  time.Duration
	nowFn   func() time.Time
	buckets map[string][]time.Time
}

// NewRateLimiter creates a per-member sliding-window RateLimiter.
// Non-positive max or window values fall back to DefaultRateLimitMax and DefaultRateLimitWindow.
func NewRateLimiter(max int, window time.Duration, nowFn func() time.Time) *RateLimiter {
	if max <= 0 {
		max = DefaultRateLimitMax
	}
	if window <= 0 {
		window = DefaultRateLimitWindow
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &RateLimiter{
		max:     max,
		window:  window,
		nowFn:   nowFn,
		buckets: make(map[string][]time.Time),
	}
}

// Allow checks whether member in swarmID may post one message at the current time.
// When permitted, the event timestamp is recorded in the sliding window and true is returned.
func (rl *RateLimiter) Allow(swarmID, member string) bool {
	if rl == nil {
		return true
	}
	key := rateLimitKey(swarmID, member)
	now := rl.nowFn()
	cutoff := now.Add(-rl.window)

	rl.mu.Lock()
	defer rl.mu.Unlock()

	ts := rl.buckets[key]
	pruned := pruneExpired(ts, cutoff)
	if len(pruned) >= rl.max {
		rl.buckets[key] = pruned
		return false
	}
	pruned = append(pruned, now)
	rl.buckets[key] = pruned
	return true
}

// Remaining returns how many posts member in swarmID may still send in the current sliding window.
func (rl *RateLimiter) Remaining(swarmID, member string) int {
	if rl == nil {
		return DefaultRateLimitMax
	}
	key := rateLimitKey(swarmID, member)
	cutoff := rl.nowFn().Add(-rl.window)

	rl.mu.Lock()
	defer rl.mu.Unlock()

	pruned := pruneExpired(rl.buckets[key], cutoff)
	if len(pruned) == 0 {
		delete(rl.buckets, key)
		return rl.max
	}
	rl.buckets[key] = pruned
	rem := rl.max - len(pruned)
	if rem < 0 {
		return 0
	}
	return rem
}

// ResetSwarm removes all sliding-window buckets belonging to swarmID.
func (rl *RateLimiter) ResetSwarm(swarmID string) {
	if rl == nil {
		return
	}
	prefix := strings.ToLower(strings.TrimSpace(swarmID)) + "\x00"
	rl.mu.Lock()
	defer rl.mu.Unlock()
	for k := range rl.buckets {
		if strings.HasPrefix(k, prefix) {
			delete(rl.buckets, k)
		}
	}
}

func rateLimitKey(swarmID, member string) string {
	return strings.ToLower(strings.TrimSpace(swarmID)) + "\x00" + strings.ToLower(strings.TrimSpace(member))
}

func pruneExpired(ts []time.Time, cutoff time.Time) []time.Time {
	if len(ts) == 0 {
		return nil
	}
	idx := 0
	for idx < len(ts) && !ts[idx].After(cutoff) {
		idx++
	}
	if idx == 0 {
		return ts
	}
	if idx >= len(ts) {
		return ts[:0]
	}
	copy(ts, ts[idx:])
	return ts[:len(ts)-idx]
}
