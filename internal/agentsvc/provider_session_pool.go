//go:build !ios && !android

package agentsvc

import "strings"

type backgroundTaskGuardSession interface {
	HasRunningBackgroundTasks() bool
}

type backgroundTaskCountSession interface {
	RunningBackgroundTaskCount() int
}

type backgroundWakeupPendingSession interface {
	HasPendingBackgroundWakeup() bool
}

func providerSessionBackgroundState(ps ProviderSession) sessionBackgroundState {
	if ps == nil {
		return sessionBackgroundState{}
	}
	var st sessionBackgroundState
	if cs, ok := ps.(backgroundTaskCountSession); ok {
		st.count = cs.RunningBackgroundTaskCount()
	} else if guard, ok := ps.(backgroundTaskGuardSession); ok && guard.HasRunningBackgroundTasks() {
		st.count = 1
	}
	if wp, ok := ps.(backgroundWakeupPendingSession); ok && wp.HasPendingBackgroundWakeup() {
		st.wakeupPending = true
	}
	return st
}

func (s *Service) providerBackgroundStatesBySession() map[string]sessionBackgroundState {
	s.providers.providerMu.Lock()
	defer s.providers.providerMu.Unlock()
	if len(s.providers.providerSessions) == 0 {
		return nil
	}
	var states map[string]sessionBackgroundState
	for sid, managed := range s.providers.providerSessions {
		if managed == nil || managed.ps == nil || sid == "" {
			continue
		}
		st := providerSessionBackgroundState(managed.ps)
		if st.count > 0 || st.wakeupPending {
			if states == nil {
				states = make(map[string]sessionBackgroundState, 2)
			}
			states[sid] = st
		}
	}
	return states
}

func (s *Service) providerBackgroundState(sessionID string) sessionBackgroundState {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return sessionBackgroundState{}
	}
	return providerSessionBackgroundState(s.activeProviderSession(sid))
}

func (s *Service) activeProviderSession(sessionID string) ProviderSession {
	s.providers.providerMu.Lock()
	defer s.providers.providerMu.Unlock()
	if m := s.providers.providerSessions[strings.TrimSpace(sessionID)]; m != nil {
		return m.ps
	}
	return nil
}
