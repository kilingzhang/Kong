//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

const (
	agentArchivePolicyFile  = "agent_archive_policy.json"
	maxAutoArchiveTimerStep = time.Hour
	autoArchiveSweepTimeout = 15 * time.Second
)

func (s *Service) archivePolicyPath() string {
	if s == nil || s.stateDir == "" {
		return ""
	}
	return filepath.Join(s.stateDir, agentArchivePolicyFile)
}

func (s *Service) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Service) initAutoArchivePolicy() {
	cfg := ArchivePolicyConfig{SettledAfter: DefaultAutoArchiveSettledAfter}
	if path := s.archivePolicyPath(); path != "" {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			var loaded ArchivePolicyConfig
			if json.Unmarshal(data, &loaded) == nil {
				cfg = NormalizeArchivePolicyConfig(loaded)
			}
		}
	}
	s.autoArchiveMu.Lock()
	s.autoArchiveCfg = cfg
	s.autoArchiveMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), autoArchiveSweepTimeout)
	s.SweepExpiredSettledSessions(ctx)
	cancel()
}

func (s *Service) persistArchivePolicy(cfg ArchivePolicyConfig) {
	path := s.archivePolicyPath()
	if path == "" {
		return
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".agent-archive-policy-*")
	if err != nil {
		return
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.Write(append(data, '\n')); err != nil {
		_ = f.Close()
		return
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return
	}
	if err := f.Close(); err != nil {
		return
	}
	_ = os.Rename(name, path)
}

// ArchivePolicy returns the active persisted auto-archive policy.
func (s *Service) ArchivePolicy() ArchivePolicyConfig {
	s.autoArchiveMu.Lock()
	cfg := s.autoArchiveCfg
	s.autoArchiveMu.Unlock()
	return NormalizeArchivePolicyConfig(cfg)
}

// ConfigureArchivePolicy persists and applies the auto-archive policy, immediately
// sweeping any settled sessions that now exceed the configured retention window.
func (s *Service) ConfigureArchivePolicy(ctx context.Context, cfg ArchivePolicyConfig) ArchivePolicyConfig {
	next := NormalizeArchivePolicyConfig(cfg)
	s.autoArchiveMu.Lock()
	s.autoArchiveCfg = next
	s.autoArchiveMu.Unlock()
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
	s.procMu.Lock()
	closed := s.closed
	s.procMu.Unlock()
	return closed
}

// SweepExpiredSettledSessions archives settled sessions whose SettledAt is at or past
// the configured retention duration, then schedules the next wake only if eligible
// settled sessions remain.
func (s *Service) SweepExpiredSettledSessions(ctx context.Context) int {
	if s == nil || s.isClosed() {
		return 0
	}
	s.autoArchiveSweepMu.Lock()
	defer s.autoArchiveSweepMu.Unlock()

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
	s.autoArchiveMu.Lock()
	if s.autoArchiveTimer != nil {
		s.autoArchiveTimer.Stop()
		s.autoArchiveTimer = nil
	}
	s.autoArchiveMu.Unlock()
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

	s.autoArchiveMu.Lock()
	if s.autoArchiveTimer != nil {
		s.autoArchiveTimer.Stop()
		s.autoArchiveTimer = nil
	}
	if !s.isClosed() {
		s.autoArchiveTimer = time.AfterFunc(delay, s.runScheduledAutoArchive)
	}
	s.autoArchiveMu.Unlock()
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
