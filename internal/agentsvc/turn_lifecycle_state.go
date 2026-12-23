//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"time"

	"kong/internal/agentproto"
)

func (s *Service) beginTurnStart(sessionID string, diagnosisIDs ...string) *pendingTurnStart {
	p := &pendingTurnStart{completedTurnIDs: make(map[string]bool)}
	diagnosisID := ""
	if len(diagnosisIDs) > 0 {
		diagnosisID = diagnosisIDs[0]
	}
	p.diagnosisID = diagnosisID
	s.turnRT.runtimeMu.Lock()
	if !s.resourceTurnAllowed(sessionID, diagnosisID) {
		s.turnRT.runtimeMu.Unlock()
		return nil
	}
	delete(s.turnRT.abortedStartInterrupt, sessionID)
	p.priorActiveTurnID = s.turnRT.activeTurnBySession[sessionID]
	if p.priorActiveTurnID != "" {
		if startedAt, ok := s.turnRT.turnStartedAt[turnKey{sessionID: sessionID, turnID: p.priorActiveTurnID}]; ok {
			ms := startedAt.UnixMilli()
			p.priorTurnStartedAt = &ms
		}
	}
	s.turnRT.startingTurnBySession[sessionID] = p
	s.beginTurnStepTimerLocked(sessionID, time.Now())
	cancelJob := s.invalidatePromptSuggestionLocked(sessionID, true)
	s.turnRT.runtimeMu.Unlock()
	s.stallMonitor.noteTurnStarted(sessionID, "")
	s.finishCancelPromptSample(cancelJob)
	s.beginFileTurn(sessionID, "")
	return p
}

func (s *Service) markTurnStartSent(sessionID string, p *pendingTurnStart) bool {
	if s == nil || p == nil {
		return true
	}
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	if p.interruptRequested {
		return false
	}
	p.startSent = true
	return true
}

func (s *Service) consumeAbortedStartInterrupt(sessionID string) bool {
	if s == nil || sessionID == "" {
		return false
	}
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	exp, ok := s.turnRT.abortedStartInterrupt[sessionID]
	if !ok {
		return false
	}
	delete(s.turnRT.abortedStartInterrupt, sessionID)
	return !exp.IsZero() && time.Now().Before(exp)
}

func (s *Service) abortTurnStart(sessionID string, p *pendingTurnStart) {
	s.abortTurnStartWithErr(sessionID, p, nil)
}

// abandonTurnStart drops a start the provider rejected because another turn
// is already active. Unlike abortTurnStartWithErr, it never deletes the live
// turn or records an error: the rejected request lost a race with a turn that
// is still running.
func (s *Service) abandonTurnStart(sessionID string, p *pendingTurnStart) {
	if s == nil || p == nil {
		return
	}
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.startingTurnBySession[sessionID] == p {
		delete(s.turnRT.startingTurnBySession, sessionID)
	}
	if p.priorActiveTurnID != "" && s.turnRT.activeTurnBySession[sessionID] == "" {
		s.turnRT.activeTurnBySession[sessionID] = p.priorActiveTurnID
		if p.priorTurnStartedAt != nil {
			s.turnRT.turnStartedAt[turnKey{sessionID: sessionID, turnID: p.priorActiveTurnID}] = time.UnixMilli(*p.priorTurnStartedAt)
		}
	}
	startedAt := p.priorTurnStartedAt
	if startedAt == nil {
		if turnID := s.turnRT.activeTurnBySession[sessionID]; turnID != "" {
			if at, ok := s.turnRT.turnStartedAt[turnKey{sessionID: sessionID, turnID: turnID}]; ok {
				ms := at.UnixMilli()
				startedAt = &ms
			}
		}
	}
	s.turnRT.runtimeMu.Unlock()

	_, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		st.Status = "running"
		st.TurnStartPending = false
		st.TurnStartedAt = startedAt
		st.ClearErrorState()
	})
	if err == nil {
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
}

func (s *Service) abortTurnStartWithErr(sessionID string, p *pendingTurnStart, startErr error) {
	defer s.rescheduleAutoArchive()
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.startingTurnBySession[sessionID] == p {
		delete(s.turnRT.startingTurnBySession, sessionID)
	}
	if p != nil && p.startSent && (p.interruptRequested || errors.Is(startErr, context.Canceled) || errors.Is(startErr, context.DeadlineExceeded)) {
		if s.turnRT.abortedStartInterrupt == nil {
			s.turnRT.abortedStartInterrupt = make(map[string]time.Time)
		}
		s.turnRT.abortedStartInterrupt[sessionID] = time.Now().Add(30 * time.Second)
	}
	turnID := s.turnRT.activeTurnBySession[sessionID]
	delete(s.turnRT.activeTurnBySession, sessionID)
	delete(s.turnRT.stepTimingBySession, sessionID)
	idle := len(s.turnRT.activeTurnBySession) == 0 && len(s.turnRT.startingTurnBySession) == 0
	s.turnRT.runtimeMu.Unlock()
	s.stallMonitor.noteTurnEnded(sessionID, turnID)
	s.endFileTurn(sessionID, "")
	s.recordClearedResourceTurn(sessionID, turnID)
	if idle && s.resourceTurnAllowed(sessionID, "") {
		s.maybeRecycleDeferredDaemonAsync()
	}
}

func (s *Service) finishTurnStart(sessionID string, p *pendingTurnStart, turnID string) bool {
	defer s.rescheduleAutoArchive()
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.startingTurnBySession[sessionID] == p {
		delete(s.turnRT.startingTurnBySession, sessionID)
	}
	if p != nil && turnID != "" && p.completedTurnIDs[turnID] {
		idle := len(s.turnRT.activeTurnBySession) == 0 && len(s.turnRT.startingTurnBySession) == 0
		s.turnRT.runtimeMu.Unlock()
		if idle && s.resourceTurnAllowed(sessionID, "") {
			s.maybeRecycleDeferredDaemonAsync()
		}
		s.nameFileTurn(sessionID, turnID)
		s.endFileTurn(sessionID, turnID)
		return false
	}
	if turnID != "" {
		s.turnRT.activeTurnBySession[sessionID] = turnID
		k := turnKey{sessionID: sessionID, turnID: turnID}
		if _, exists := s.turnRT.turnStartedAt[k]; !exists {
			s.turnRT.turnStartedAt[k] = time.Now()
		}
		s.ensureTurnStepTimerLocked(sessionID, time.Now())
		if p != nil {
			s.rememberClientTurnStartLocked(sessionID, p.clientMessageID, turnID)
			s.rememberTurnClientMessage(sessionID, turnID, p.clientMessageID)
		}
	}
	idle := len(s.turnRT.activeTurnBySession) == 0 && len(s.turnRT.startingTurnBySession) == 0
	interrupt := p != nil && p.interruptRequested && turnID != ""
	s.turnRT.runtimeMu.Unlock()
	s.nameFileTurn(sessionID, turnID)
	if turnID != "" && !(p != nil && p.completedTurnIDs[turnID]) {
		s.stallMonitor.noteTurnStarted(sessionID, turnID)
	}
	if idle && s.resourceTurnAllowed(sessionID, "") {
		s.maybeRecycleDeferredDaemonAsync()
	}
	return interrupt
}

func (s *Service) activeOrRequestInterrupt(sessionID string) (turnID string, queued bool) {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	if tid := s.turnRT.activeTurnBySession[sessionID]; tid != "" {
		return tid, false
	}
	if p := s.turnRT.startingTurnBySession[sessionID]; p != nil {
		p.interruptRequested = true
		return "", true
	}
	return "", false
}

func (s *Service) onNotificationTurnStarted(sessionID, turnID string) bool {
	s.turnRT.runtimeMu.Lock()
	p := s.turnRT.startingTurnBySession[sessionID]
	diagnosisID := ""
	if p != nil {
		diagnosisID = p.diagnosisID
	}
	alreadyDone := p != nil && turnID != "" && p.completedTurnIDs[turnID]
	if turnID != "" && !alreadyDone {
		s.turnRT.activeTurnBySession[sessionID] = turnID
		k := turnKey{sessionID: sessionID, turnID: turnID}
		if _, exists := s.turnRT.turnStartedAt[k]; !exists {
			s.turnRT.turnStartedAt[k] = time.Now()
		}
		s.ensureTurnStepTimerLocked(sessionID, time.Now())
		if p != nil {
			s.rememberClientTurnStartLocked(sessionID, p.clientMessageID, turnID)
			s.rememberTurnClientMessage(sessionID, turnID, p.clientMessageID)
		}
	}
	cancelJob := s.invalidatePromptSuggestionLocked(sessionID, true)
	interrupt := false
	if p != nil && p.interruptRequested && !alreadyDone {
		p.interruptRequested = false
		interrupt = true
	}
	s.turnRT.runtimeMu.Unlock()
	if turnID != "" && !alreadyDone {
		s.stallMonitor.noteTurnStarted(sessionID, turnID)
	}
	if diagnosisID != "" && !alreadyDone {
		s.setResourceDiagnosticTrackingID(sessionID, diagnosisID, turnID)
	}
	s.finishCancelPromptSample(cancelJob)
	return interrupt
}

func (s *Service) hasActiveOrStartingTurn(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	return s.turnRT.activeTurnBySession[sessionID] != "" || s.turnRT.startingTurnBySession[sessionID] != nil
}

func (s *Service) startOutOfTurnRuntime(sessionID, turnID string) {
	if sessionID == "" || turnID == "" {
		return
	}
	now := time.Now()
	s.turnRT.runtimeMu.Lock()
	s.turnRT.activeTurnBySession[sessionID] = turnID
	k := turnKey{sessionID: sessionID, turnID: turnID}
	if _, exists := s.turnRT.turnStartedAt[k]; !exists {
		s.turnRT.turnStartedAt[k] = now
	}
	s.beginTurnStepTimerLocked(sessionID, now)
	cancelJob := s.invalidatePromptSuggestionLocked(sessionID, true)
	s.turnRT.runtimeMu.Unlock()
	s.stallMonitor.noteTurnStarted(sessionID, turnID)
	s.finishCancelPromptSample(cancelJob)
	s.beginFileTurn(sessionID, turnID)
}

func (s *Service) completeTurnRuntime(sessionID, turnID string) int64 {
	return s.completeTurnRuntimeWithEpoch(sessionID, turnID, 0)
}

func (s *Service) completeTurnRuntimeWithEpoch(sessionID, turnID string, slotEpoch uint64) int64 {
	s.forgetKnownAnswers(sessionID)
	s.turnRT.runtimeMu.Lock()
	if p := s.turnRT.startingTurnBySession[sessionID]; p != nil && turnID != "" {
		p.completedTurnIDs[turnID] = true
		p.interruptRequested = false
	}
	if s.turnRT.activeTurnBySession[sessionID] == turnID {
		delete(s.turnRT.activeTurnBySession, sessionID)
	}
	delete(s.turnRT.stepTimingBySession, sessionID)
	k := turnKey{sessionID: sessionID, turnID: turnID}
	started, ok := s.turnRT.turnStartedAt[k]
	delete(s.turnRT.turnStartedAt, k)
	for tk := range s.turnRT.turnStartedAt {
		if tk.sessionID == sessionID && (turnID == "" || tk.turnID == turnID) {
			delete(s.turnRT.turnStartedAt, tk)
		}
	}
	for ik := range s.turnRT.thoughtStartedAt {
		if ik.sessionID == sessionID && (turnID == "" || ik.turnID == turnID) {
			delete(s.turnRT.thoughtStartedAt, ik)
		}
	}
	for ik := range s.turnRT.liveFileChanges {
		if ik.sessionID == sessionID && (turnID == "" || ik.turnID == turnID) {
			delete(s.turnRT.liveFileChanges, ik)
		}
	}
	s.turnRT.runtimeMu.Unlock()
	s.stallMonitor.noteTurnEnded(sessionID, turnID)
	if slotEpoch > 0 {
		s.releaseTurnSlotIfEpoch(sessionID, slotEpoch)
	} else {
		s.releaseTurnSlot(sessionID)
	}
	if turnID != "" {
		s.endFileTurn(sessionID, turnID)
	}
	if !ok {
		return 0
	}
	if ms := time.Since(started).Milliseconds(); ms > 0 {
		return ms
	}
	return 1
}
