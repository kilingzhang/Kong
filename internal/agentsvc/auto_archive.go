//go:build !ios && !android

package agentsvc

import (
	"context"
	"time"
)

const (
	agentArchivePolicyConfigKey = "agent_archive_policy"
	maxAutoArchiveTimerStep     = time.Hour
	autoArchiveSweepTimeout     = 15 * time.Second
)

func (s *Service) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Service) initAutoArchivePolicy() {
	cfg := ArchivePolicyConfig{SettledAfter: DefaultAutoArchiveSettledAfter}
	var loaded ArchivePolicyConfig
	if s.readConfigJSON(agentArchivePolicyConfigKey, &loaded) {
		cfg = NormalizeArchivePolicyConfig(loaded)
	}
	s.archiveSweep.autoArchiveMu.Lock()
	s.archiveSweep.autoArchiveCfg = cfg
	s.archiveSweep.autoArchiveMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), autoArchiveSweepTimeout)
	s.SweepExpiredSettledSessions(ctx)
	cancel()
}

func (s *Service) persistArchivePolicy(cfg ArchivePolicyConfig) {
	_ = s.writeConfigJSON(agentArchivePolicyConfigKey, cfg)
}

// ArchivePolicy returns the active persisted auto-archive policy.
func (s *Service) ArchivePolicy() ArchivePolicyConfig {
	s.archiveSweep.autoArchiveMu.Lock()
	cfg := s.archiveSweep.autoArchiveCfg
	s.archiveSweep.autoArchiveMu.Unlock()
	return NormalizeArchivePolicyConfig(cfg)
}

// ConfigureArchivePolicy persists and applies the auto-archive policy, immediately
// sweeping any settled sessions that now exceed the configured retention window.
func (s *Service) ConfigureArchivePolicy(ctx context.Context, cfg ArchivePolicyConfig) ArchivePolicyConfig {
	next := NormalizeArchivePolicyConfig(cfg)
	s.archiveSweep.autoArchiveMu.Lock()
	s.archiveSweep.autoArchiveCfg = next
	s.archiveSweep.autoArchiveMu.Unlock()
	s.persistArchivePolicy(next)

	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), autoArchiveSweepTimeout)
		defer cancel()
	}
	s.SweepExpiredSettledSessions(ctx)
	return next
}

func isAutoArchiveSettledCandidate(sess Session) bool {
	if sess.ArchivedAt != nil || sess.SettledAt == nil || *sess.SettledAt <= 0 {
		return false
	}
	if sess.IsHiddenChild() || sess.IsCreation() {
		return false
	}
	if sess.PinnedAt != nil {
		return false
	}
	if sess.HasActiveWork() || sess.AwaitingInput || sess.ResourcePaused() {
		return false
	}
	if sess.PendingCount > 0 || sess.PendingApprovalCount > 0 {
		return false
	}
	return true
}

func (s *Service) canAutoArchiveSettledSession(sessionID string, cutoffMs int64) bool {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return false
	}
	sess.PendingCount = s.pendingCountForSession(sessionID)
	s.applySessionBackgroundState(&sess, s.backgroundTaskStateForSession(sessionID))
	if !isAutoArchiveSettledCandidate(sess) {
		return false
	}
	if s.hasActiveOrStartingTurn(sessionID) {
		return false
	}
	return *sess.SettledAt <= cutoffMs
}

func (s *Service) isClosed() bool {
	s.codex.proc.mu.Lock()
	closed := s.closed
	s.codex.proc.mu.Unlock()
	return closed
}

// SweepExpiredSettledSessions archives settled sessions whose SettledAt is at or past
// the configured retention duration, then schedules the next wake only if eligible
// settled sessions remain.
func (s *Service) SweepExpiredSettledSessions(ctx context.Context) int {
	if s == nil || s.isClosed() {
		return 0
	}
	s.archiveSweep.autoArchiveSweepMu.Lock()
	defer s.archiveSweep.autoArchiveSweepMu.Unlock()

	if s.isClosed() {
		return 0
	}

	retention := AutoArchiveSettledDuration(s.ArchivePolicy().SettledAfter)
	if retention <= 0 {
		s.stopAutoArchiveTimer()
		return 0
	}

	if ctx == nil {
		ctx = context.Background()
	}

	nowMs := s.currentTime().UnixMilli()
	cutoffMs := nowMs - retention.Milliseconds()

	snap := s.withPendingCounts(s.store.Snapshot())
	var dueIDs []string
	for _, sess := range snap.Sessions {
		if isAutoArchiveSettledCandidate(sess) && *sess.SettledAt <= cutoffMs {
			dueIDs = append(dueIDs, sess.ID)
		}
	}

	archived := 0
	for _, id := range dueIDs {
		if s.isClosed() || ctx.Err() != nil {
			break
		}
		if !s.canAutoArchiveSettledSession(id, cutoffMs) {
			continue
		}
		if _, err := s.ArchiveSession(ctx, id); err == nil {
			archived++
		}
	}

	s.rescheduleAutoArchive()
	return archived
}

func (s *Service) stopAutoArchiveTimer() {
	s.archiveSweep.autoArchiveMu.Lock()
	if s.archiveSweep.autoArchiveTimer != nil {
		s.archiveSweep.autoArchiveTimer.Stop()
		s.archiveSweep.autoArchiveTimer = nil
	}
	s.archiveSweep.autoArchiveMu.Unlock()
}

func (s *Service) rescheduleAutoArchive() {
	if s == nil {
		return
	}
	if s.isClosed() {
		s.stopAutoArchiveTimer()
		return
	}
	retention := AutoArchiveSettledDuration(s.ArchivePolicy().SettledAfter)
	if retention <= 0 {
		s.stopAutoArchiveTimer()
		return
	}

	snap := s.withPendingCounts(s.store.Snapshot())
	var earliestSettledMs int64
	for _, sess := range snap.Sessions {
		if !isAutoArchiveSettledCandidate(sess) {
			continue
		}
		if earliestSettledMs == 0 || *sess.SettledAt < earliestSettledMs {
			earliestSettledMs = *sess.SettledAt
		}
	}
	if earliestSettledMs == 0 {
		// No settled sessions waiting to expire -> zero background timers.
		s.stopAutoArchiveTimer()
		return
	}

	now := s.currentTime()
	nextDue := time.UnixMilli(earliestSettledMs).Add(retention)
	delay := nextDue.Sub(now)
	if delay < 0 {
		delay = 0
	}
	// Cap timer wait so macOS system sleep (which pauses Go's monotonic clock)
	// still catches wall-clock expirations within one hour of wake.
	if delay > maxAutoArchiveTimerStep {
		delay = maxAutoArchiveTimerStep
	}

	s.archiveSweep.autoArchiveMu.Lock()
	if s.archiveSweep.autoArchiveTimer != nil {
		s.archiveSweep.autoArchiveTimer.Stop()
		s.archiveSweep.autoArchiveTimer = nil
	}
	if !s.isClosed() {
		s.archiveSweep.autoArchiveTimer = time.AfterFunc(delay, s.runScheduledAutoArchive)
	}
	s.archiveSweep.autoArchiveMu.Unlock()
}

func (s *Service) runScheduledAutoArchive() {
	if s == nil || s.isClosed() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), autoArchiveSweepTimeout)
	defer cancel()
	s.SweepExpiredSettledSessions(ctx)
}

func (s *Service) closeAutoArchiveManager() {
	s.stopAutoArchiveTimer()
}
