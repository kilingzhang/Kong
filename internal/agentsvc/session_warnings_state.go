//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package agentsvc

import (
	"kong/internal/agentproto"
	"strings"
)

func (s *Service) setSessionTurnDiff(sessionID, diff string) (string, bool) {
	if sessionID == "" {
		return "", false
	}
	capped := truncateHeadTailUTF8Bytes(diff, maxTurnDiffBytes)
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	if s.turnRT.turnDiffBySession == nil {
		s.turnRT.turnDiffBySession = make(map[string]string)
	}
	if s.turnRT.turnDiffBySession[sessionID] == capped {
		return capped, false
	}
	if capped == "" {
		delete(s.turnRT.turnDiffBySession, sessionID)
	} else {
		s.turnRT.turnDiffBySession[sessionID] = capped
	}
	return capped, true
}

func (s *Service) sessionTurnDiff(sessionID string) string {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	return s.turnRT.turnDiffBySession[sessionID]
}

// TurnDiffForSession returns the latest recorded cumulative diff for sessionID.
func (s *Service) TurnDiffForSession(sessionID string) string {
	return s.sessionTurnDiff(sessionID)
}

func (s *Service) clearSessionTurnDiff(sessionID string) {
	s.turnRT.runtimeMu.Lock()
	delete(s.turnRT.turnDiffBySession, sessionID)
	s.turnRT.runtimeMu.Unlock()
}

func isExpectedOrchestratorModelResumeWarning(msg string) bool {
	low := strings.ToLower(strings.TrimSpace(msg))
	return strings.Contains(low, "this session was recorded with model") &&
		strings.Contains(low, "but is resuming with")
}

func (s *Service) appendSessionWarning(sessionID, msg string) bool {
	clean := strings.TrimSpace(msg)
	if sessionID == "" || clean == "" {
		return false
	}
	if isExpectedOrchestratorModelResumeWarning(clean) && s.store != nil {
		if sess, _, ok := s.store.FindSession(sessionID); ok &&
			sess.Schedulers.Orchestrator != nil && sess.Schedulers.Orchestrator.Enabled {
			return false
		}
	}
	key := agentproto.SessionWarningKey(clean)
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	if s.turnRT.warningsBySession == nil {
		s.turnRT.warningsBySession = make(map[string][]string)
	}
	if s.dismissedWarnings[key] || s.turnRT.dismissedWarnBySess[sessionID][key] {
		return false
	}
	list := s.turnRT.warningsBySession[sessionID]
	for _, existing := range list {
		if agentproto.SessionWarningKey(existing) == key {
			return false
		}
	}
	list = append(list, clean)
	if len(list) > 8 {
		list = list[len(list)-8:]
	}
	s.turnRT.warningsBySession[sessionID] = list
	return true
}

// persistentWarningKey reports whether dismissing this warning should apply to
// every session and survive restarts. Only stable configuration advisories
// belong here; transient provider and guardian warnings must be able to
// surface again in later work.
func persistentWarningKey(key string) bool {
	return key == "codex.project_doc_max_bytes"
}

// DismissSessionWarning removes a warning class from the session. Stable
// configuration advisories are persisted and removed from every session;
// transient warnings stay hidden only for this session. Hydration returns the
// service's warning list to every connected client, so a frontend-only
// dismissal would come back on the next hydrate.
func (s *Service) DismissSessionWarning(sessionID, msg string) bool {
	sessionID = strings.TrimSpace(sessionID)
	clean := strings.TrimSpace(msg)
	if sessionID == "" || clean == "" {
		return false
	}
	key := agentproto.SessionWarningKey(clean)
	persistent := persistentWarningKey(key)
	if persistent && s.store != nil {
		if _, err := s.store.AddDismissedWarning(key); err != nil {
			s.diagEvent("agent", "warnings.dismiss_persist_error", map[string]any{
				"key":   key,
				"error": err.Error(),
			})
		}
	}
	s.turnRT.runtimeMu.Lock()
	if s.dismissedWarnings == nil {
		s.dismissedWarnings = make(map[string]bool)
	}
	if s.turnRT.dismissedWarnBySess == nil {
		s.turnRT.dismissedWarnBySess = make(map[string]map[string]bool)
	}
	if s.turnRT.dismissedWarnBySess[sessionID] == nil {
		s.turnRT.dismissedWarnBySess[sessionID] = make(map[string]bool)
	}
	s.turnRT.dismissedWarnBySess[sessionID][key] = true
	if persistent {
		s.dismissedWarnings[key] = true
	}
	affected := make(map[string]bool)
	if persistent {
		for sid, list := range s.turnRT.warningsBySession {
			kept := make([]string, 0, len(list))
			for _, existing := range list {
				if agentproto.SessionWarningKey(existing) == key {
					affected[sid] = true
					continue
				}
				kept = append(kept, existing)
			}
			if len(kept) == 0 {
				delete(s.turnRT.warningsBySession, sid)
			} else {
				s.turnRT.warningsBySession[sid] = kept
			}
		}
	} else {
		list := s.turnRT.warningsBySession[sessionID]
		kept := make([]string, 0, len(list))
		for _, existing := range list {
			if agentproto.SessionWarningKey(existing) == key {
				continue
			}
			kept = append(kept, existing)
		}
		if len(kept) == 0 {
			delete(s.turnRT.warningsBySession, sessionID)
		} else {
			s.turnRT.warningsBySession[sessionID] = kept
		}
	}
	s.turnRT.runtimeMu.Unlock()

	affected[sessionID] = true
	for sid := range affected {
		threadID := ""
		if s.store != nil {
			if sess, _, ok := s.store.FindSessionAny(sid); ok {
				threadID = sess.ActiveNativeThreadID()
			}
		}
		s.emitEvent(agentproto.SessionEvent{
			Type:       "warning_dismissed",
			SessionID:  sid,
			ThreadID:   threadID,
			Text:       clean,
			WarningKey: key,
		})
	}
	return true
}

func (s *Service) sessionWarnings(sessionID string) []string {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	src := s.turnRT.warningsBySession[sessionID]
	if len(src) == 0 {
		return nil
	}
	return append([]string(nil), src...)
}

// WarningsForSession returns a copy of active non-dismissed session warnings.
func (s *Service) WarningsForSession(sessionID string) []string {
	return s.sessionWarnings(sessionID)
}

func (s *Service) clearSessionWarnings(sessionID string) {
	s.turnRT.runtimeMu.Lock()
	delete(s.turnRT.warningsBySession, sessionID)
	delete(s.turnRT.dismissedWarnBySess, sessionID)
	s.turnRT.runtimeMu.Unlock()
}

func (s *Service) broadcastGlobalWarning(evType, msg string) {
	snap := s.store.Snapshot()
	for _, sess := range snap.Sessions {
		if sess.EffectiveEngine() != agentproto.EngineCodex {
			continue
		}
		if !s.appendSessionWarning(sess.ID, msg) {
			continue
		}
		s.emitEvent(agentproto.SessionEvent{
			Type:      evType,
			SessionID: sess.ID,
			ThreadID:  sess.ActiveNativeThreadID(),
			Text:      msg,
		})
	}
}

func (s *Service) setSessionModelReroute(sessionID, desc string) bool {
	clean := strings.TrimSpace(desc)
	if sessionID == "" || clean == "" {
		return false
	}
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	if s.turnRT.modelRerouteBySession == nil {
		s.turnRT.modelRerouteBySession = make(map[string]string)
	}
	if s.turnRT.modelRerouteBySession[sessionID] == clean {
		return false
	}
	s.turnRT.modelRerouteBySession[sessionID] = clean
	return true
}

func (s *Service) sessionModelReroute(sessionID string) string {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	return s.turnRT.modelRerouteBySession[sessionID]
}

// ModelRerouteForSession returns any active model reroute description for sessionID.
func (s *Service) ModelRerouteForSession(sessionID string) string {
	return s.sessionModelReroute(sessionID)
}

func (s *Service) clearSessionExtraRuntime(sessionID string) {
	if sessionID == "" {
		return
	}
	var cancelJob cancelPromptSampleJob
	s.turnRT.runtimeMu.Lock()
	delete(s.turnRT.turnDiffBySession, sessionID)
	delete(s.turnRT.warningsBySession, sessionID)
	delete(s.turnRT.dismissedWarnBySess, sessionID)
	delete(s.turnRT.modelRerouteBySession, sessionID)
	cancelJob = s.invalidatePromptSuggestionLocked(sessionID, true)
	s.turnRT.runtimeMu.Unlock()
	s.finishCancelPromptSample(cancelJob)
	s.clearSessionQueue(sessionID)
}
