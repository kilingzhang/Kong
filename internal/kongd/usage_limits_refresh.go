//go:build !ios && !android

package kongd

import (
	"context"
	"time"
)

const (
	usageLimitsFirstRefresh    = 30 * time.Second
	usageLimitsRefreshInterval = 5 * time.Minute
)

// startUsageLimitsRefresh reads the providers' quota windows in the background,
// so a screen has recent numbers before anyone asks. The returned function
// stops the loop and waits for a read in flight.
func (s *Server) startUsageLimitsRefresh(ctx context.Context, first, interval time.Duration) func() {
	if s.usage == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTimer(first)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				s.refreshUsageLimits(ctx)
				timer.Reset(interval)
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
