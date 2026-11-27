//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"kong/internal/redact"
	"slices"
	"strings"
	"time"
)

func (s *Service) registerListeners(client *protocol.Client, profile CodexProtocolProfile) []func() {
	s.bindApprovalHandlers(client, profile)

	unsubs := []func(){
		client.AddTurnStartedListener(s.onCodexTurnStarted),
		client.AddItemStartedListener(s.onCodexItemStarted),
		client.AddReasoningSummaryPartAddedListener(func(n protocol.ReasoningSummaryPartAddedNotification) {
			if sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID); ok {
				s.batcher.Add(SessionEvent{
					Type: "reasoning_summary_part", SessionID: sess.ID, ThreadID: n.ThreadID,
					TurnID: n.TurnID, ItemID: n.ItemID, SummaryIndex: n.SummaryIndex,
				})
			}
		}),
		client.AddReasoningSummaryTextDeltaListener(func(n protocol.ReasoningSummaryTextDeltaNotification) {
			if sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID); ok {
				s.batcher.Add(SessionEvent{
					Type: "reasoning_summary_delta", SessionID: sess.ID, ThreadID: n.ThreadID,
					TurnID: n.TurnID, ItemID: n.ItemID, SummaryIndex: n.SummaryIndex, Delta: n.Delta,
				})
			}
		}),
		client.AddReasoningTextDeltaListener(func(n protocol.ReasoningTextDeltaNotification) {
			if sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID); ok {
				sep := s.noteReasoningContentChunk(sess.ID, n.TurnID, n.ItemID, n.ContentIndex)
				s.batcher.Add(SessionEvent{
					Type: "reasoning_text_delta", SessionID: sess.ID, ThreadID: n.ThreadID,
					TurnID: n.TurnID, ItemID: n.ItemID, Delta: sep + n.Delta,
				})
			}
		}),
		client.AddAgentMessageDeltaListener(s.onCodexAgentMessageDelta),
		client.AddPlanDeltaListener(func(n protocol.PlanDeltaNotification) {
			if sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID); ok {
				s.batcher.Add(SessionEvent{
					Type: "plan_delta", SessionID: sess.ID, ThreadID: n.ThreadID,
					TurnID: n.TurnID, ItemID: n.ItemID, Delta: n.Delta,
				})
			}
		}),
		client.AddCommandExecutionOutputDeltaListener(func(n protocol.CommandExecutionOutputDeltaNotification) {
			if sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID); ok {
				s.batcher.Add(SessionEvent{
					Type: "command_output_delta", SessionID: sess.ID, ThreadID: n.ThreadID,
					TurnID: n.TurnID, ItemID: n.ItemID, Delta: n.Delta,
				})
			}
		}),
		client.AddFileChangePatchUpdatedListener(func(n protocol.FileChangePatchUpdatedNotification) {
			if sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID); ok {
				ti := TurnItem{ID: n.ItemID, Kind: "file_change", Changes: convertFileChanges(n.Changes)}
				s.setLiveFileChanges(sess.ID, n.TurnID, n.ItemID, ti.Changes)
				s.emitEvent(SessionEvent{
					Type: "file_change_updated", SessionID: sess.ID, ThreadID: n.ThreadID,
					TurnID: n.TurnID, ItemID: n.ItemID, Item: &ti,
				})
			}
		}),
		client.AddMcpToolCallProgressListener(func(n protocol.McpToolCallProgressNotification) {
			if sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID); ok {
				s.emitEvent(SessionEvent{
					Type: "mcp_progress", SessionID: sess.ID, ThreadID: n.ThreadID,
					TurnID: n.TurnID, ItemID: n.ItemID, Text: n.Message,
				})
			}
		}),
		client.AddItemCompletedListener(s.onCodexItemCompleted),
		client.AddTurnCompletedListener(s.onCodexTurnCompleted),
		client.AddThreadTokenUsageUpdatedListener(func(n protocol.ThreadTokenUsageUpdatedNotification) {
			s.recordTokenUsage(n.ThreadID, n.TokenUsage)
		}),
		func() func() {
			client.OnAccountRateLimitsUpdated(func(n protocol.AccountRateLimitsUpdatedNotification) {
				s.handleAccountRateLimitsUpdated(n)
			})
			return func() { client.OnAccountRateLimitsUpdated(nil) }
		}(),
		client.AddSkillsChangedListener(func(protocol.SkillsChangedNotification) {
			s.invalidateSkillsCache()
		}),
		client.AddThreadNameUpdatedListener(s.onCodexThreadNameUpdated),
		client.AddErrorListener(func(n protocol.ErrorNotification) {
			if sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID); ok {
				s.emitEvent(SessionEvent{
					Type: "error", SessionID: sess.ID, ThreadID: n.ThreadID,
					TurnID: n.TurnID, Error: n.Error.Message, WillRetry: n.WillRetry,
				})
			}
		}),
	}
	if profile.AcceptLegacyNotifs {
		unsubs = append(unsubs, s.registerCodexLegacyListeners(client)...)
	}
	unsubs = append(unsubs, client.AddNotificationListener(protocol.NotifyItemCompleted, s.onCodexRawItemCompleted))
	unsubs = append(unsubs, s.registerCodexNotificationListeners(client)...)
	return unsubs
}

func (s *Service) onCodexTurnStarted(n protocol.TurnStartedNotification) {
	sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
	if !ok {
		s.registerPendingChildTurn(n.ThreadID, n.Turn.ID)
		return
	}
	s.recordResourceSessionEvent(EngineCodex, SessionEvent{
		Type: "turn_started", SessionID: sess.ID, TurnID: n.Turn.ID,
	})
	if sess.IsSubagent() {
		s.handleChildTurnStarted(sess, n)
		return
	}
	s.clearInterruptedThreadMarker(n.ThreadID)
	wantInterrupt := s.onNotificationTurnStarted(sess.ID, n.Turn.ID)
	var existingOwnTurns []string
	if sess.SideChat != nil {
		existingOwnTurns = sess.SideChat.OwnTurnIDs
	}
	recordOwnTurn := sess.IsSideChat() && n.Turn.ID != "" && !slices.Contains(existingOwnTurns, n.Turn.ID)
	if recordOwnTurn || sess.Status != "running" || sess.HasUnread || sess.LastError != "" || sess.TurnStartedAt == nil || sess.SettledAt != nil {
		if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
			if recordOwnTurn {
				sc := st.EnsureSideChatState()
				if !slices.Contains(sc.OwnTurnIDs, n.Turn.ID) {
					sc.OwnTurnIDs = append(sc.OwnTurnIDs, n.Turn.ID)
				}
			}
			st.Status = "running"
			st.InterruptedByRestart = false
			st.AwaitingInput = false
			st.HasUnread = false
			if st.LastUnreadKey != "" {
				st.AckedUnreadKey = st.LastUnreadKey
			}
			if st.TurnStartedAt == nil {
				v := time.Now().UnixMilli()
				if cycleStart := s.currentTurnCycleStartedAt(sess.ID); cycleStart > 0 {
					v = cycleStart
				}
				st.TurnStartedAt = &v
			}
			st.SettledAt = nil
			st.LastError = ""
		}); err == nil {
			s.notifyIndexChanged(snap)
		}
	}
	s.emitEvent(SessionEvent{
		Type:      "turn_started",
		SessionID: sess.ID,
		ThreadID:  n.ThreadID,
		TurnID:    n.Turn.ID,
		Status:    string(n.Turn.Status),
	})
	if wantInterrupt && n.Turn.ID != "" {
		if curProc, _, ok := s.currentProc(); ok {
			go func(c *protocol.Client, threadID, turnID string) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_, _ = c.Turn.Interrupt(ctx, protocol.TurnInterruptParams{
					ThreadID: threadID,
					TurnID:   turnID,
				})
			}(curProc.Client, n.ThreadID, n.Turn.ID)
		}
	}
}

func (s *Service) onCodexAgentMessageDelta(n protocol.AgentMessageDeltaNotification) {
	sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
	if !ok {
		return
	}
	ev := SessionEvent{
		Type:      "agent_delta",
		SessionID: sess.ID,
		ThreadID:  n.ThreadID,
		TurnID:    n.TurnID,
		ItemID:    n.ItemID,
		Delta:     n.Delta,
	}
	if phase, kind := s.lookupLiveItemPhaseAndKind(sess.ID, n.TurnID, n.ItemID); phase != "" || kind != "" {
		ev.Phase = phase
		ev.Status = kind
	}
	s.batcher.Add(ev)
}

func (s *Service) onCodexThreadNameUpdated(n protocol.ThreadNameUpdatedNotification) {
	if n.ThreadName == nil || strings.TrimSpace(*n.ThreadName) == "" {
		return
	}
	sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
	if !ok {
		return
	}
	newTitle := strings.TrimSpace(*n.ThreadName)
	if sess.IsSubagent() {
		s.updateSubagentTitleAndEmit(sess, newTitle)
		return
	}
	if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
		st.Title = newTitle
		st.TitleAuto = false
		st.TitlePending = false
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
	s.emitEvent(SessionEvent{
		Type:      "thread_name_updated",
		SessionID: sess.ID,
		ThreadID:  n.ThreadID,
		Title:     newTitle,
	})
}

func (s *Service) registerCodexLegacyListeners(client *protocol.Client) []func() {
	return []func(){
		client.AddFileChangeOutputDeltaListener(func(n protocol.FileChangeOutputDeltaNotification) {
			if sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID); ok {
				s.batcher.Add(SessionEvent{
					Type: "file_change_delta", SessionID: sess.ID, ThreadID: n.ThreadID,
					TurnID: n.TurnID, ItemID: n.ItemID, Delta: n.Delta,
				})
			}
		}),
		client.AddContextCompactedListener(func(n protocol.ContextCompactedNotification) {
			if sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID); ok {
				s.emitEvent(SessionEvent{
					Type: "compacted", SessionID: sess.ID, ThreadID: n.ThreadID,
					TurnID: n.TurnID, Status: "completed",
				})
			}
		}),
	}
}

func (s *Service) onCodexRawItemCompleted(_ context.Context, notif protocol.Notification) {
	var raw struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
		Item     struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"item"`
	}
	if err := json.Unmarshal(notif.Params, &raw); err != nil {
		s.diagEvent("agent", "sdk.item_completed_raw", map[string]any{
			"decode_error": redact.Line(err.Error()),
		})
		return
	}
	s.diagEvent("agent", "sdk.item_completed_raw", map[string]any{
		"thread_id": raw.ThreadID,
		"turn_id":   raw.TurnID,
		"item_id":   raw.Item.ID,
		"item_type": raw.Item.Type,
	})
}

//archlint:keep platform-specific helper invoked by package tests
func (s *Service) setActiveTurn(sessionID, turnID string) {
	if turnID == "" {
		return
	}
	s.turnRT.runtimeMu.Lock()
	if p := s.turnRT.startingTurnBySession[sessionID]; p == nil || !p.completedTurnIDs[turnID] {
		s.turnRT.activeTurnBySession[sessionID] = turnID
	}
	s.turnRT.runtimeMu.Unlock()
}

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
	s.turnRT.startingTurnBySession[sessionID] = p
	s.beginTurnStepTimerLocked(sessionID, time.Now())
	cancelJob := s.invalidatePromptSuggestionLocked(sessionID, true)
	s.turnRT.runtimeMu.Unlock()
	s.finishCancelPromptSample(cancelJob)
	return p
}

func (s *Service) runPostTurnWithDeferredRecycle(
	sess Session,
	threadID, turnID string,
	status protocol.TurnStatus,
	willDrainQueue bool,
	restoreItems []json.RawMessage,
) {
	if !s.resourceTurnAllowed(sess.ID, "") {
		return
	}
	_ = s.maybeRecycleDeferredDaemon()
	if !sess.IsSubagent() && status == protocol.TurnStatusCompleted && turnID != "" {
		titleStarted := s.maybeGenerateSessionTitle(sess, threadID, turnID)
		if willDrainQueue {
			if len(restoreItems) > 0 {
				s.restoreCompactedDeveloperContext(sess.ID, threadID, restoreItems)
				restoreItems = nil
			}
			s.drainNextQueuedTurn(sess.ID)
		} else if !titleStarted {
			s.maybeSamplePromptSuggestion(sess, threadID, turnID)
		}
	} else if willDrainQueue {
		if len(restoreItems) > 0 {
			s.restoreCompactedDeveloperContext(sess.ID, threadID, restoreItems)
			restoreItems = nil
		}
		s.drainNextQueuedTurn(sess.ID)
	}
	if len(restoreItems) > 0 {
		s.restoreCompactedDeveloperContext(sess.ID, threadID, restoreItems)
	}
}

func (s *Service) abortTurnStart(sessionID string, p *pendingTurnStart) {
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.startingTurnBySession[sessionID] == p {
		delete(s.turnRT.startingTurnBySession, sessionID)
	}
	turnID := s.turnRT.activeTurnBySession[sessionID]
	delete(s.turnRT.activeTurnBySession, sessionID)
	delete(s.turnRT.stepTimingBySession, sessionID)
	idle := len(s.turnRT.activeTurnBySession) == 0 && len(s.turnRT.startingTurnBySession) == 0
	s.turnRT.runtimeMu.Unlock()
	s.recordClearedResourceTurn(sessionID, turnID)
	if idle && s.resourceTurnAllowed(sessionID, "") {
		s.maybeRecycleDeferredDaemonAsync()
	}
}

func (s *Service) finishTurnStart(sessionID string, p *pendingTurnStart, turnID string) bool {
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
		return false
	}
	if turnID != "" {
		s.turnRT.activeTurnBySession[sessionID] = turnID
		k := turnKey{sessionID: sessionID, turnID: turnID}
		if _, exists := s.turnRT.turnStartedAt[k]; !exists {
			s.turnRT.turnStartedAt[k] = time.Now()
		}
		s.ensureTurnStepTimerLocked(sessionID, time.Now())
	}
	idle := len(s.turnRT.activeTurnBySession) == 0 && len(s.turnRT.startingTurnBySession) == 0
	interrupt := p != nil && p.interruptRequested && turnID != ""
	s.turnRT.runtimeMu.Unlock()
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
	}
	cancelJob := s.invalidatePromptSuggestionLocked(sessionID, true)
	interrupt := false
	if p != nil && p.interruptRequested && !alreadyDone {
		p.interruptRequested = false
		interrupt = true
	}
	s.turnRT.runtimeMu.Unlock()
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
	s.finishCancelPromptSample(cancelJob)
}

func (s *Service) completeTurnRuntime(sessionID, turnID string) int64 {
	return s.completeTurnRuntimeWithEpoch(sessionID, turnID, 0)
}

func (s *Service) completeTurnRuntimeWithEpoch(sessionID, turnID string, slotEpoch uint64) int64 {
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
	if slotEpoch > 0 {
		s.releaseTurnSlotIfEpoch(sessionID, slotEpoch)
	} else {
		s.releaseTurnSlot(sessionID)
	}
	if !ok {
		return 0
	}
	if ms := time.Since(started).Milliseconds(); ms > 0 {
		return ms
	}
	return 1
}
