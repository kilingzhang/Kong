//go:build !ios && !android

package kongd

import (
	"context"
	"sync/atomic"
	"time"

	"kong/internal/kongproto"
)

const (
	usageLimitsFirstRefresh = 30 * time.Second
	// A check starts the providers' own programs, the most costly thing an
	// idle computer does for Kong. While no agent works here the numbers stand
	// still, so it is made this seldom: often enough that a reading is still
	// good when the next check fails.
	usageLimitsRestingRefresh = 25 * time.Minute
)

// usageLimitsState is what this node knows of its providers' quotas.
type usageLimitsState struct {
	accounts []kongproto.ProviderAccountLimits
	// retime wakes the background check when its interval changes.
	retime chan struct{}
	// used is set by everything that happens in a chat here, and cleared by
	// the check that follows.
	used atomic.Bool
}

// usageLimitsRefreshInterval is the pause between two background quota checks,
// as this node's config sets it.
func (s *Server) usageLimitsRefreshInterval() time.Duration {
	s.docs.configMu.Lock()
	defer s.docs.configMu.Unlock()
	return time.Duration(s.loadNodeConfigLocked().Usage.LimitsRefreshMinutes) * time.Minute
}

// retimeUsageLimitsRefresh makes a waiting refresh loop follow a new interval
// now instead of after its next check.
func (s *Server) retimeUsageLimitsRefresh() {
	s.quotas.used.Store(true) // someone wants to see newer numbers
	select {
	case s.quotas.retime <- struct{}{}:
	default:
	}
}

// startUsageLimitsRefresh reads the providers' quota windows in the background,
// so a screen has recent numbers before anyone asks. interval is asked again
// before every wait; while no agent works here, most of those checks are left
// out. The returned function stops the loop and waits for a read in flight.
func (s *Server) startUsageLimitsRefresh(ctx context.Context, first time.Duration, interval func() time.Duration) func() {
	if s.usage == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTimer(first)
		defer timer.Stop()
		var lastRead time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if s.quotas.used.Swap(false) || time.Since(lastRead) >= usageLimitsRestingRefresh {
					s.refreshUsageLimits(ctx)
					lastRead = time.Now()
				}
				timer.Reset(interval())
			case <-s.quotas.retime:
				// The first check comes soon after start whatever the interval.
				if !lastRead.IsZero() {
					timer.Reset(max(0, interval()-time.Since(lastRead)))
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// refreshUsageLimits reads every account live and pushes it to connected screens.
func (s *Server) refreshUsageLimits(ctx context.Context) {
	snap := s.usage.Limits(ctx, true)
	if ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recordAccountLimitsLocked(snap.Accounts...)
	for _, lim := range snap.Accounts {
		s.broadcastAllLocked("account_rate_limits_updated", lim)
	}
}
