//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"kong/internal/agentproto"
	"maps"
	"slices"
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
	cfg := agentproto.ArchivePolicyConfig{SettledAfter: agentproto.DefaultAutoArchiveSettledAfter}
	var loaded agentproto.ArchivePolicyConfig
	if s.readConfigJSON(agentArchivePolicyConfigKey, &loaded) {
		cfg = agentproto.NormalizeArchivePolicyConfig(loaded)
	}
	s.archiveSweep.autoArchiveMu.Lock()
	s.archiveSweep.autoArchiveCfg = cfg
	s.archiveSweep.autoArchiveMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), autoArchiveSweepTimeout)
	s.SweepExpiredSettledSessions(ctx)
	cancel()
}

func (s *Service) persistArchivePolicy(cfg agentproto.ArchivePolicyConfig) {
	_ = s.writeConfigJSON(agentArchivePolicyConfigKey, cfg)
}

// ArchivePolicy returns the active persisted auto-archive policy.
func (s *Service) ArchivePolicy() agentproto.ArchivePolicyConfig {
	s.archiveSweep.autoArchiveMu.Lock()
	cfg := s.archiveSweep.autoArchiveCfg
	s.archiveSweep.autoArchiveMu.Unlock()
	return agentproto.NormalizeArchivePolicyConfig(cfg)
}

// ConfigureArchivePolicy persists and applies the auto-archive policy, immediately
// sweeping any settled sessions that now exceed the configured retention window.
func (s *Service) ConfigureArchivePolicy(ctx context.Context, cfg agentproto.ArchivePolicyConfig) agentproto.ArchivePolicyConfig {
	next := agentproto.NormalizeArchivePolicyConfig(cfg)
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

func isAutoArchiveSettledCandidate(sess agentproto.Session) bool {
	if sess.ArchivedAt != nil || sess.SettledAt == nil || *sess.SettledAt <= 0 {
		return false
	}
	if sess.IsHiddenChild() || sess.IsCreation() || sess.IsBotChat() {
		return false
	}
	if sess.PinnedAt != nil {
		return false
	}
	if sess.HasActiveWork() || sess.HasRunningServices() || sess.AwaitingInput || sess.ResourcePaused() {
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
	if !isAutoArchiveSettledCandidate(sess) || s.hasUnfinishedFlow(sessionID) {
		return false
	}
	if s.hasActiveOrStartingTurn(sessionID) {
		return false
	}
	return *sess.SettledAt <= cutoffMs && !s.autoArchiveFamilyHasWork(sessionID)
}

func (s *Service) autoArchiveFamilyHasWork(sessionID string) bool {
	if s == nil || s.store == nil {
		return false
	}
	return s.autoArchiveFamilyHasWorkWithSessions(
		sessionID,
		s.store.activeSessionsForAutoArchive(),
		s.sidebarSessionGroupsSnapshot(),
	)
}

func (s *Service) autoArchiveFamilyHasWorkWithSessions(
	sessionID string,
	activeSessions []agentproto.Session,
	groups map[string]string,
) bool {
	seen := map[string]bool{sessionID: true}
	ids := []string{sessionID}
	addID := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, descID := range s.store.DescendantSessionIDs(sessionID) {
		addID(descID)
	}
	for _, visID := range agentproto.ResolveSessionFamilyActiveChildIDs(activeSessions, groups, sessionID) {
		addID(visID)
		for _, descID := range s.store.DescendantSessionIDs(visID) {
			addID(descID)
		}
	}
	for _, id := range ids {
		sess, _, ok := s.store.FindSession(id)
		if !ok || sess.ArchivedAt != nil {
			continue
		}
		if sess.HasActiveWork() || sess.HasRunningServices() || sess.AwaitingInput || sess.ResourcePaused() ||
			s.pendingCountForSession(id) > 0 || s.hasActiveTurnOrWorkForSession(id) {
			return true
		}
	}
	return false
}

// SetSidebarSessionGroups updates the cached raw-ID folder overrides used when
// checking whether a settled session has active visible children.
func (s *Service) SetSidebarSessionGroups(groups map[string]string) {
	if s == nil {
		return
	}
	next := maps.Clone(groups)
	s.archiveSweep.autoArchiveMu.Lock()
	changed := !maps.Equal(s.archiveSweep.sidebarSessionGroups, next)
	if changed {
		s.archiveSweep.sidebarSessionGroups = next
	}
	s.archiveSweep.autoArchiveMu.Unlock()
	if changed {
		s.rescheduleAutoArchive()
	}
}

func (s *Service) sidebarSessionGroupsSnapshot() map[string]string {
	if s == nil {
		return nil
	}
	s.archiveSweep.autoArchiveMu.Lock()
	groups := maps.Clone(s.archiveSweep.sidebarSessionGroups)
	s.archiveSweep.autoArchiveMu.Unlock()
	return groups
}

func (s *Service) isClosed() bool {
	return s == nil || s.closed.Load()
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

	retention := agentproto.AutoArchiveSettledDuration(s.ArchivePolicy().SettledAfter)
	if retention <= 0 {
		s.stopAutoArchiveTimer()
		return 0
	}

	if ctx == nil {
		ctx = context.Background()
	}

	nowMs := s.currentTime().UnixMilli()
	cutoffMs := nowMs - retention.Milliseconds()

	var dueIDs []string
	for _, sess := range s.autoArchiveCandidates() {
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
	if s == nil || s.store == nil {
		return
	}
	s.rescheduleAutoArchiveSessions(s.autoArchiveCandidates())
}

func (s *Service) autoArchiveCandidates() []agentproto.Session {
	sessions := s.store.settledSessionsForAutoArchive()
	s.enrichIndexSessions(sessions)
	return sessions
}

func (s *Store) activeSessionsForAutoArchive() []agentproto.Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var sessions []agentproto.Session
	for i := range s.sessions {
		if s.sessions[i].ArchivedAt == nil {
			sessions = append(sessions, agentproto.CloneSession(s.sessions[i]))
		}
	}
	return sessions
}

// settledSessionsForAutoArchive copies only rows that could arm the timer. Turn
// updates do not need to clone, sort, or project history from archived sessions.
func (s *Store) settledSessionsForAutoArchive() []agentproto.Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var sessions []agentproto.Session
	for i := range s.sessions {
		sess := &s.sessions[i]
		if sess.SettledAt == nil || sess.ArchivedAt != nil {
			continue
		}
		for j := range s.projects {
			proj := &s.projects[j]
			if proj.ID == sess.ProjectID && proj.ArchivedAt == nil {
				sessions = append(sessions, agentproto.CloneSession(*sess))
				break
			}
		}
	}
	slices.SortFunc(sessions, func(a, b agentproto.Session) int {
		return cmp.Or(cmp.Compare(b.UpdatedAt, a.UpdatedAt), cmp.Compare(a.ID, b.ID))
	})
	return sessions
}

// rescheduleAutoArchiveSessions re-arms the retention timer from already enriched
// sessions, so full index broadcasts do not need a second Store read.
func (s *Service) rescheduleAutoArchiveSessions(sessions []agentproto.Session) {
	if s == nil || s.store == nil {
		return
	}
	if s.isClosed() {
		s.stopAutoArchiveTimer()
		return
	}
	retention := agentproto.AutoArchiveSettledDuration(s.ArchivePolicy().SettledAfter)
	if retention <= 0 {
		s.stopAutoArchiveTimer()
		return
	}

	var earliestSettledMs int64
	var activeSessions []agentproto.Session
	var groups map[string]string
	loadedFamily := false
	for _, sess := range sessions {
		if !isAutoArchiveSettledCandidate(sess) {
			continue
		}
		if !loadedFamily {
			activeSessions = s.store.activeSessionsForAutoArchive()
			groups = s.sidebarSessionGroupsSnapshot()
			loadedFamily = true
		}
		if s.autoArchiveFamilyHasWorkWithSessions(sess.ID, activeSessions, groups) {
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
