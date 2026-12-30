//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"
)

type sessionBackgroundState = SessionBackgroundSnapshot

type backgroundTaskGuardSession interface {
	HasRunningBackgroundTasks() bool
}

type backgroundTaskCountSession interface {
	RunningBackgroundTaskCount() int
}

type backgroundWakeupPendingSession interface {
	HasPendingBackgroundWakeup() bool
}

type backgroundTaskStallSession interface {
	BackgroundTaskStallState() (int64, *agentproto.SessionStallState)
}

type backgroundTaskItemSession interface {
	BackgroundTaskItemID() string
}

type backgroundTaskItemsSession interface {
	BackgroundTaskItemIDs() []string
}

type backgroundTaskExtendSession interface {
	ExtendBackgroundTasks(now time.Time, dur time.Duration) bool
}

func providerSessionBackgroundState(ps ProviderSession) SessionBackgroundSnapshot {
	if ps == nil {
		return SessionBackgroundSnapshot{}
	}
	var st SessionBackgroundSnapshot
	if cs, ok := ps.(backgroundTaskCountSession); ok {
		st.Count = cs.RunningBackgroundTaskCount()
	} else if guard, ok := ps.(backgroundTaskGuardSession); ok && guard.HasRunningBackgroundTasks() {
		st.Count = 1
	}
	if wp, ok := ps.(backgroundWakeupPendingSession); ok && wp.HasPendingBackgroundWakeup() {
		st.WakeupPending = true
	}
	if st.Count > 0 {
		if ss, ok := ps.(backgroundTaskStallSession); ok {
			st.StalledSinceMs, st.Stall = ss.BackgroundTaskStallState()
		}
		if is, ok := ps.(backgroundTaskItemSession); ok {
			st.ItemID = is.BackgroundTaskItemID()
		}
		if itemsSess, ok := ps.(backgroundTaskItemsSession); ok {
			st.ItemIDs = itemsSess.BackgroundTaskItemIDs()
		} else if st.ItemID != "" {
			st.ItemIDs = []string{st.ItemID}
		}
	}
	return st
}

// mergeSessionBackgroundState folds a driver-owned background state into acc,
// keeping the earlier stall and the step it names as the reveal target.
func mergeSessionBackgroundState(acc, st SessionBackgroundSnapshot) SessionBackgroundSnapshot {
	acc.Count += st.Count
	acc.WakeupPending = acc.WakeupPending || st.WakeupPending
	if st.StalledSinceMs > 0 && (acc.StalledSinceMs == 0 || st.StalledSinceMs < acc.StalledSinceMs) {
		acc.StalledSinceMs = st.StalledSinceMs
	}
	acc.Stall = pickEarlierSessionStall(acc.Stall, st.Stall)
	if acc.ItemID == "" {
		acc.ItemID = st.ItemID
	}
	if len(st.ItemIDs) > 0 {
		seen := make(map[string]bool, len(acc.ItemIDs)+len(st.ItemIDs))
		merged := make([]string, 0, len(acc.ItemIDs)+len(st.ItemIDs))
		for _, id := range acc.ItemIDs {
			if id != "" && !seen[id] {
				seen[id] = true
				merged = append(merged, id)
			}
		}
		for _, id := range st.ItemIDs {
			if id != "" && !seen[id] {
				seen[id] = true
				merged = append(merged, id)
			}
		}
		slices.Sort(merged)
		acc.ItemIDs = merged
	}
	return acc
}

// revealItemID returns the timeline step a merged background state reveals: the
// stalled step while a stall is active, otherwise the provider's earliest task.
func revealItemID(st SessionBackgroundSnapshot) string {
	if st.Stall != nil && st.Stall.ItemID != "" {
		return st.Stall.ItemID
	}
	return st.ItemID
}

func (s *Service) providerBackgroundStatesBySession() map[string]SessionBackgroundSnapshot {
	s.providers.providerMu.Lock()
	defer s.providers.providerMu.Unlock()
	if len(s.providers.providerSessions) == 0 {
		return nil
	}
	var states map[string]SessionBackgroundSnapshot
	for sid, managed := range s.providers.providerSessions {
		if managed == nil || managed.ps == nil || sid == "" {
			continue
		}
		st := providerSessionBackgroundState(managed.ps)
		if st.Count > 0 || st.WakeupPending {
			if states == nil {
				states = make(map[string]SessionBackgroundSnapshot, 2)
			}
			states[sid] = st
		}
	}
	return states
}

func (s *Service) providerBackgroundState(sessionID string) SessionBackgroundSnapshot {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return SessionBackgroundSnapshot{}
	}
	return providerSessionBackgroundState(s.activeProviderSession(sid))
}

func (s *Service) registeredBackgroundWorkProviders() []BackgroundWorkProvider {
	if s == nil {
		return nil
	}
	s.hooks.hookMu.RLock()
	var out []BackgroundWorkProvider
	for _, drv := range s.hooks.drivers {
		if bg, ok := drv.(BackgroundWorkProvider); ok && bg != nil {
			out = append(out, bg)
		}
	}
	s.hooks.hookMu.RUnlock()
	return out
}

func (s *Service) backgroundTaskStatesBySession() map[string]SessionBackgroundSnapshot {
	var states map[string]SessionBackgroundSnapshot
	if provStates := s.providerBackgroundStatesBySession(); len(provStates) > 0 {
		states = make(map[string]SessionBackgroundSnapshot, len(provStates))
		for sid, pst := range provStates {
			states[sid] = pst
		}
	}
	for _, bg := range s.registeredBackgroundWorkProviders() {
		for sid, st := range bg.BackgroundStatesBySession() {
			if states == nil {
				states = make(map[string]SessionBackgroundSnapshot, 1)
			}
			cur := states[sid]
			cur = mergeSessionBackgroundState(cur, st)
			cur.ItemID = revealItemID(cur)
			states[sid] = cur
		}
	}
	return states
}

func (s *Service) backgroundTaskStateForSession(sessionID string) SessionBackgroundSnapshot {
	if s == nil || sessionID == "" {
		return SessionBackgroundSnapshot{}
	}
	st := s.providerBackgroundState(sessionID)
	now := time.Now()
	for _, bg := range s.registeredBackgroundWorkProviders() {
		dst := bg.BackgroundStateForSession(sessionID, now)
		st = mergeSessionBackgroundState(st, dst)
	}
	st.ItemID = revealItemID(st)
	return st
}

func (s *Service) hasBackgroundWorkForSession(sessionID string, now time.Time) bool {
	if pSt := s.providerBackgroundState(sessionID); pSt.Count > 0 || pSt.WakeupPending {
		return true
	}
	for _, bg := range s.registeredBackgroundWorkProviders() {
		if bg.HasBackgroundWorkForSession(sessionID, now) {
			return true
		}
	}
	return false
}

func (s *Service) addDriverActiveSessions(seen map[string]struct{}, now time.Time) map[string]struct{} {
	for _, bg := range s.registeredBackgroundWorkProviders() {
		for _, sid := range bg.ActiveSessions(now) {
			if seen == nil {
				seen = make(map[string]struct{}, 1)
			}
			seen[sid] = struct{}{}
		}
	}
	return seen
}

func (s *Service) ensureDriverPendingWakeupQueueWatchers(sessionID string) {
	for _, bg := range s.registeredBackgroundWorkProviders() {
		bg.EnsurePendingWakeupQueueWatcher(sessionID)
	}
}

func (s *Service) activeProviderSession(sessionID string) ProviderSession {
	s.providers.providerMu.Lock()
	defer s.providers.providerMu.Unlock()
	if m := s.providers.providerSessions[strings.TrimSpace(sessionID)]; m != nil {
		return m.ps
	}
	return nil
}

// takeProviderAtRest takes the engine away from a session without a turn, for
// the caller to close, and reports whether the session was at rest. A turn takes
// its slot before it looks for the engine, and here both are looked at in one
// step. Otherwise a turn that is just starting would run in an engine Kong no
// longer listens to, and never end.
func (s *Service) takeProviderAtRest(sessionID string) (*managedProviderSession, bool) {
	s.providers.providerMu.Lock()
	defer s.providers.providerMu.Unlock()
	if s.isTurnActive(sessionID) {
		return nil, false
	}
	managed := s.providers.providerSessions[sessionID]
	delete(s.providers.providerSessions, sessionID)
	return managed, true
}

// closeTakenProvider closes an engine that no session has any more.
func (s *Service) closeTakenProvider(managed *managedProviderSession) {
	if managed == nil || managed.ps == nil {
		return
	}
	managed.markDetached()
	s.checkpointBackgroundWork(false)
	_ = managed.ps.Close()
}
