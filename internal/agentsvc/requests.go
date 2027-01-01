//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type requestReply struct {
	resp    any
	outcome string
}

// pendingRequestEntry is an open request. A turn waits on replyCh, except for
// a parked one: there the bot goes on, and bots_asks.go keeps the request.
type pendingRequestEntry struct {
	req        agentproto.PendingRequest
	replyCh    chan requestReply
	cancelCh   chan struct{}
	cancelOnce sync.Once
	resolve    func(agentproto.RequestDecision) (any, string, error)
	// byMessage marks a question the agent asked without waiting
	// (message_questions.go). Its answer goes out as the user's message.
	byMessage bool
	// settled takes back what the leading chat was told of such a question.
	settled func()
}

func (e *pendingRequestEntry) cancel() {
	e.cancelOnce.Do(func() {
		close(e.cancelCh)
	})
}

type trackedItemMeta struct {
	status              string
	phase               string
	attachments         []string
	media               []agentproto.MediaInput
	skills              []agentproto.SkillInput
	mentions            []agentproto.MentionInput
	approvalOutcome     string
	handlerAttribution  string
	compactedFromTokens int64
	compactedToTokens   int64
	durationMs          int64
}

type steeredTurnMarker struct {
	turnID      string
	clientID    string
	prompt      string
	attachments []string
	media       []agentproto.MediaInput
	skills      []agentproto.SkillInput
	mentions    []agentproto.MentionInput
}

var requestSeq atomic.Uint64

func nextPendingRequestID() string {
	return fmt.Sprintf("req-%d-%d", time.Now().UnixMilli(), requestSeq.Add(1))
}

func normalizeHandlerAttribution(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "user":
		return "user"
	case "dispatcher":
		return "dispatcher"
	case "rule":
		return "rule"
	case agentproto.HandledByKong:
		return agentproto.HandledByKong
	default:
		return ""
	}
}

func clonePendingRequest(r agentproto.PendingRequest) agentproto.PendingRequest {
	return agentproto.ClonePendingRequest(r)
}

func cloneTokenUsage(u *agentproto.TokenUsageSnapshot) *agentproto.TokenUsageSnapshot {
	return agentproto.CloneTokenUsage(u)
}

type sessionPendingCounts struct {
	total     int
	approvals int
}

func (s *Service) pendingCountsBySession() (map[string]sessionPendingCounts, map[string]*agentproto.PendingRequestSummary) {
	s.reqs.reqMu.Lock()
	defer s.reqs.reqMu.Unlock()
	if len(s.reqs.pendingReqs) == 0 {
		return nil, nil
	}
	counts := make(map[string]sessionPendingCounts, len(s.reqs.pendingReqs))
	earliest := make(map[string]agentproto.PendingRequest, len(s.reqs.pendingReqs))
	for _, entry := range s.reqs.pendingReqs {
		sid := entry.req.SessionID
		if sid == "" {
			continue
		}
		count := counts[sid]
		count.total++
		if !agentproto.PendingRequestIsUserInput(entry.req) {
			count.approvals++
		}
		counts[sid] = count
		if cur, ok := earliest[sid]; !ok ||
			entry.req.CreatedAt < cur.CreatedAt ||
			(entry.req.CreatedAt == cur.CreatedAt && entry.req.ID < cur.ID) {
			earliest[sid] = entry.req
		}
	}
	top := make(map[string]*agentproto.PendingRequestSummary, len(earliest))
	for sid, req := range earliest {
		if sum := agentproto.SummarizePendingRequestForIndex(req); sum != nil {
			top[sid] = sum
		}
	}
	return counts, top
}

func (s *Service) pendingCountForSession(sessionID string) int {
	return s.pendingCountsForSession(sessionID).total
}

// WaitsOnUser reports whether a turn of the session is held up until the user
// answers. A bot's card holds nothing up.
func (s *Service) WaitsOnUser(sessionID string) bool {
	s.reqs.reqMu.Lock()
	defer s.reqs.reqMu.Unlock()
	for _, entry := range s.reqs.pendingReqs {
		if !entry.req.Parked && entry.req.SessionID == sessionID {
			return true
		}
	}
	return false
}

func (s *Service) pendingCountsForSession(sessionID string) sessionPendingCounts {
	var count sessionPendingCounts
	if sessionID == "" {
		return count
	}
	s.reqs.reqMu.Lock()
	defer s.reqs.reqMu.Unlock()
	for _, entry := range s.reqs.pendingReqs {
		if entry.req.SessionID != sessionID {
			continue
		}
		count.total++
		if !agentproto.PendingRequestIsUserInput(entry.req) {
			count.approvals++
		}
	}
	return count
}

func (s *Service) applySessionBackgroundState(sess *agentproto.Session, state sessionBackgroundState) {
	if sess == nil {
		return
	}
	sess.BackgroundTaskCount = state.Count
	sess.BackgroundWakeupPending = state.WakeupPending
	sess.BackgroundTaskItemID = ""
	sess.BackgroundTaskItemIDs = nil
	if state.Count > 0 {
		sess.BackgroundTaskStalledSinceMs = state.StalledSinceMs
		sess.BackgroundTaskItemID = state.ItemID
		if len(state.ItemIDs) > 0 {
			sess.BackgroundTaskItemIDs = append([]string(nil), state.ItemIDs...)
		}
	} else {
		sess.BackgroundTaskStalledSinceMs = 0
	}
	if activeStall := s.stallMonitor.snapshot(sess.ID); activeStall != nil {
		sess.TurnStall = activeStall
	} else if state.Count > 0 && state.Stall != nil {
		sess.TurnStall = agentproto.CloneSessionStallState(state.Stall)
	} else {
		sess.TurnStall = nil
	}
	if state.Count > 0 || state.WakeupPending {
		// Project finite background tasks and post-task wakeup handoffs as "running"
		// across Index, Hydrate, Live Activity, and older remote/iOS clients while
		// keeping the persisted store status untouched on disk.
		if sess.Status == "idle" {
			sess.Status = "running"
		}
		if sess.TurnStartedAt == nil {
			if cycleStart := s.currentTurnCycleStartedAt(sess.ID); cycleStart > 0 {
				sess.TurnStartedAt = &cycleStart
			}
		}
	}
}

func (s *Service) withPendingCounts(snap agentproto.IndexSnapshot) agentproto.IndexSnapshot {
	s.enrichIndexSessions(snap.Sessions)
	return snap
}

func (s *Service) enrichIndexSessions(sessions []agentproto.Session) {
	if len(sessions) == 0 {
		return
	}
	counts, topPending := s.pendingCountsBySession()
	bgStates := s.backgroundTaskStatesBySession()
	flows, doing := s.flowsUnderWay(sessions), s.nodesDoing()
	runningSubagents := s.store.runningSubagentCountsByParent()
	for i := range sessions {
		sess := &sessions[i]
		count := counts[sess.ID]
		sess.PendingCount = count.total
		sess.PendingApprovalCount = count.approvals
		sess.FlowsWaiting, sess.FlowSteps = flows[sess.ID].waiting, flows[sess.ID].steps
		sess.Doing = doing[sess.ID]
		sess.TopPending = agentproto.ClonePendingRequestSummary(topPending[sess.ID])
		s.applySessionBackgroundState(sess, bgStates[sess.ID])
		sess.RunningSubagentCount = runningSubagents[sess.ID]
	}
}

// PendingRequests returns a snapshot of the open requests of sessionID.
func (s *Service) PendingRequests(sessionID string) []agentproto.PendingRequest {
	s.reqs.reqMu.Lock()
	defer s.reqs.reqMu.Unlock()
	if len(s.reqs.pendingReqs) == 0 {
		return nil
	}
	out := make([]agentproto.PendingRequest, 0, len(s.reqs.pendingReqs))
	for _, entry := range s.reqs.pendingReqs {
		if sessionID == "" || entry.req.SessionID == sessionID {
			out = append(out, clonePendingRequest(entry.req))
		}
	}
	// Preserve chronological creation order when multiple requests are active.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && (out[j].CreatedAt < out[j-1].CreatedAt || (out[j].CreatedAt == out[j-1].CreatedAt && out[j].ID < out[j-1].ID)); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// LookupPendingRequest returns a cloned PendingRequest matching requestID (and sessionID if non-empty).
func (s *Service) LookupPendingRequest(sessionID, requestID string) (agentproto.PendingRequest, bool) {
	reqID := strings.TrimSpace(requestID)
	sessID := strings.TrimSpace(sessionID)
	if s == nil || reqID == "" {
		return agentproto.PendingRequest{}, false
	}
	s.reqs.reqMu.Lock()
	defer s.reqs.reqMu.Unlock()
	entry, ok := s.reqs.pendingReqs[reqID]
	if !ok || (sessID != "" && entry.req.SessionID != sessID) {
		return agentproto.PendingRequest{}, false
	}
	return clonePendingRequest(entry.req), true
}

func (s *Service) waitPendingRequest(
	ctx context.Context,
	req agentproto.PendingRequest,
	defaultResp any,
	resolve func(agentproto.RequestDecision) (any, string, error),
) (any, error) {
	if s.closed.Load() {
		return defaultResp, nil
	}

	if req.ID == "" {
		req.ID = nextPendingRequestID()
	}
	if req.CreatedAt == 0 {
		req.CreatedAt = time.Now().UnixMilli()
	}
	if s.isBotSession(ctx, req.SessionID) {
		return s.answerForBot(ctx, req, defaultResp, resolve)
	}
	if !req.OnlyUser {
		if autoResp, autoOK := s.tryAutoApproveByProjectRule(req, resolve); autoOK {
			return autoResp, nil
		}
		defer s.tellLead(&req)()
	}
	entry := &pendingRequestEntry{
		req:      clonePendingRequest(req),
		replyCh:  make(chan requestReply, 1),
		cancelCh: make(chan struct{}),
		resolve:  resolve,
	}

	waitingSubagentID := strings.TrimSpace(req.SubagentSessionID)
	if waitingSubagentID != "" {
		s.setSubagentWaitingState(waitingSubagentID, true)
	}

	s.reqs.reqMu.Lock()
	if s.reqs.reqClosed {
		s.reqs.reqMu.Unlock()
		if waitingSubagentID != "" {
			s.setSubagentWaitingState(waitingSubagentID, false)
		}
		return defaultResp, nil
	}
	s.reqs.pendingReqs[req.ID] = entry
	s.reqs.reqMu.Unlock()
	s.setSessionAwaitingInput(req.SessionID, true)
	if req.SubagentSessionID != "" && req.SubagentSessionID != req.SessionID {
		s.setSessionAwaitingInput(req.SubagentSessionID, true)
	}
	if waitingSubagentID != "" {
		defer s.setSubagentWaitingState(waitingSubagentID, false)
	}
	openedCopy := clonePendingRequest(entry.req)
	s.emitEvent(agentproto.SessionEvent{
		Type:      "request_opened",
		SessionID: openedCopy.SessionID,
		ThreadID:  openedCopy.ThreadID,
		TurnID:    openedCopy.TurnID,
		ItemID:    openedCopy.ItemID,
		RequestID: openedCopy.ID,
		Request:   &openedCopy,
	})
	s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
	s.noteBotSessionChange()

	select {
	case reply := <-entry.replyCh:
		return reply.resp, nil
	case <-entry.cancelCh:
		select {
		case reply := <-entry.replyCh:
			return reply.resp, nil
		default:
			return defaultResp, nil
		}
	case <-ctx.Done():
		s.reqs.reqMu.Lock()
		closing := s.reqs.reqClosed
		_, stillPending := s.reqs.pendingReqs[req.ID]
		if stillPending {
			delete(s.reqs.pendingReqs, req.ID)
		}
		s.reqs.reqMu.Unlock()
		if stillPending {
			if !closing {
				s.refreshSessionAwaitingInput(req.SessionID)
				if req.SubagentSessionID != "" && req.SubagentSessionID != req.SessionID {
					s.refreshSessionAwaitingInput(req.SubagentSessionID)
				}
			}
			if req.ItemID != "" && req.Kind != agentproto.PendingRequestMcpElicitation {
				s.recordItemApproval(req.SessionID, req.ItemID, "cancelled", "")
			}
			s.emitEvent(agentproto.SessionEvent{
				Type:        "request_resolved",
				SessionID:   req.SessionID,
				ThreadID:    req.ThreadID,
				TurnID:      req.TurnID,
				ItemID:      req.ItemID,
				RequestID:   req.ID,
				RequestKind: req.Kind,
				Outcome:     "cancelled",
			})
			s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
		} else {
			select {
			case reply := <-entry.replyCh:
				return reply.resp, nil
			default:
			}
		}
		return defaultResp, nil
	}
}

// RespondRequest submits the user or dispatcher decision for an open PendingRequest.
func (s *Service) RespondRequest(ctx context.Context, sessionID, requestID string, decision agentproto.RequestDecision) error {
	reqID := strings.TrimSpace(requestID)
	if reqID == "" {
		return agentproto.ErrRequestNotFound
	}
	sessID := strings.TrimSpace(sessionID)

	s.reqs.reqMu.Lock()
	entry, ok := s.reqs.pendingReqs[reqID]
	if !ok || (sessID != "" && entry.req.SessionID != sessID) {
		s.reqs.reqMu.Unlock()
		return agentproto.ErrRequestNotFound
	}
	if entry.req.OnlyUser && isAgentCall(ctx) {
		s.reqs.reqMu.Unlock()
		return errOnlyUserAnswers
	}
	if entry.byMessage {
		delete(s.reqs.pendingReqs, reqID)
		req := clonePendingRequest(entry.req)
		s.reqs.reqMu.Unlock()
		if entry.settled != nil {
			entry.settled()
		}
		return s.answerMessageQuestion(ctx, req, decision)
	}
	if entry.req.Parked {
		s.reqs.reqMu.Unlock()
		return s.answerBotAsk(reqID, decision, "", "")
	}
	wireResp, outcome, err := entry.resolve(decision)
	if err != nil {
		s.reqs.reqMu.Unlock()
		return err
	}
	delete(s.reqs.pendingReqs, reqID)
	attr := normalizeHandlerAttribution(decision.HandlerAttribution)
	req := clonePendingRequest(entry.req)
	replyCh := entry.replyCh
	s.reqs.reqMu.Unlock()

	s.maybeSaveProjectApprovalRule(req, decision)
	s.refreshSessionAwaitingInput(req.SessionID)
	if req.SubagentSessionID != "" && req.SubagentSessionID != req.SessionID {
		s.refreshSessionAwaitingInput(req.SubagentSessionID)
	}
	if req.Kind == agentproto.PendingRequestUserInput && outcome == "answered" {
		s.recordAndEmitAnsweredInput(req, decision, attr)
	}
	if req.ItemID != "" && req.Kind != agentproto.PendingRequestMcpElicitation {
		s.recordItemApproval(firstNonEmptyString(req.SubagentSessionID, req.SessionID), req.ItemID, outcome, attr)
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:               "request_resolved",
		SessionID:          req.SessionID,
		ThreadID:           req.ThreadID,
		TurnID:             req.TurnID,
		ItemID:             req.ItemID,
		RequestID:          req.ID,
		RequestKind:        req.Kind,
		Outcome:            outcome,
		HandlerAttribution: attr,
	})
	s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
	// Unblock the provider turn only after recording and emitting the answered-input
	// item so subsequent agent items stay strictly after the Q&A card.
	replyCh <- requestReply{resp: wireResp, outcome: outcome}
	return nil
}

// declineRedirectedApprovals declines the approvals a message was typed next
// to, as T3 Code does, so the agent takes the message instead of waiting on
// them. Questions and cards answered elsewhere stay as they are.
func (s *Service) declineRedirectedApprovals(ctx context.Context, sessionID string, requestIDs []string) error {
	for _, id := range requestIDs {
		s.reqs.reqMu.Lock()
		entry := s.reqs.pendingReqs[id]
		approval := entry != nil && entry.req.SessionID == sessionID && !entry.req.Parked && !agentproto.PendingRequestIsUserInput(entry.req)
		s.reqs.reqMu.Unlock()
		if !approval {
			continue
		}
		err := s.RespondRequest(ctx, sessionID, id, agentproto.RequestDecision{Action: "decline", HandlerAttribution: "user"})
		if err != nil && !errors.Is(err, agentproto.ErrRequestNotFound) {
			return err
		}
	}
	return nil
}

func (s *Service) recordAndEmitAnsweredInput(req agentproto.PendingRequest, decision agentproto.RequestDecision, attr string) {
	if req.TurnID == "" && req.SessionID != "" {
		req.TurnID = s.activeTurn(req.SessionID)
	}
	rec := buildAnsweredInputRecord(req, decision, attr)
	s.recordAnsweredInput(req.SessionID, rec)
	if req.SubagentSessionID != "" && req.SubagentSessionID != req.SessionID {
		s.recordAnsweredInput(req.SubagentSessionID, rec)
	}
	if len(rec.Questions) == 0 {
		return
	}
	answeredItem := buildAnsweredInputTurnItem(req, rec)
	if sess, _, ok := s.store.FindSession(req.SessionID); ok {
		if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
			if obs, ok := drv.(PendingRequestObserver); ok {
				obs.OnAnsweredInputRecorded(req, answeredItem)
			}
		}
	}
	itemCopy := cloneTurnItem(answeredItem)
	s.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: req.SessionID,
		ThreadID:  req.ThreadID,
		TurnID:    req.TurnID,
		ItemID:    answeredItem.ID,
		Status:    "completed",
		Item:      &itemCopy,
	})
}

func (s *Service) cancelPendingRequestsForSession(sessionID, outcome string) {
	if sessionID == "" {
		return
	}
	s.cancelPendingWhere(outcome, false, func(r agentproto.PendingRequest) bool {
		return r.SessionID == sessionID || r.SubagentSessionID == sessionID
	})
}

func (s *Service) cancelPendingRequestsForTurn(sessionID, turnID, outcome string) {
	if sessionID == "" || turnID == "" {
		return
	}
	s.cancelPendingWhere(outcome, false, func(r agentproto.PendingRequest) bool {
		return r.SessionID == sessionID && r.TurnID == turnID
	})
}

func (s *Service) cancelAllPendingRequests(outcome string) {
	// Service shutdown closes agent sessions without recording a user decision.
	// Preserve AwaitingInput on disk so restart recovery does not auto-continue
	// a session that was waiting for approval or input when the process exited.
	s.cancelPendingWhere(outcome, true, func(agentproto.PendingRequest) bool { return true })
}

// cancelPendingRequestsForSessionSet cancels requests owned by the given sessions only,
// keeping the shutdown-style AwaitingInput preservation for an engine process exit.
func (s *Service) cancelPendingRequestsForSessionSet(sessionIDs map[string]struct{}, outcome string) {
	if len(sessionIDs) == 0 {
		return
	}
	s.cancelPendingWhere(outcome, true, func(r agentproto.PendingRequest) bool {
		if _, ok := sessionIDs[r.SessionID]; ok {
			return true
		}
		_, ok := sessionIDs[r.SubagentSessionID]
		return ok
	})
}

// cancelPendingWhere ends the requests that match, because what waited on
// them ended. A bot's card stays: nothing waits on it.
func (s *Service) cancelPendingWhere(outcome string, preserveAwaitingInput bool, pred func(agentproto.PendingRequest) bool) {
	if outcome == "" {
		outcome = "cancelled"
	}
	s.reqs.reqMu.Lock()
	for r := range s.reqs.settling {
		if pred(r.req) {
			r.cancel()
		}
	}
	var cancelled []*pendingRequestEntry
	affected := make(map[string]struct{})
	for id, entry := range s.reqs.pendingReqs {
		if !entry.req.Parked && pred(entry.req) {
			delete(s.reqs.pendingReqs, id)
			entry.cancel()
			cancelled = append(cancelled, entry)
			if entry.req.SessionID != "" {
				affected[entry.req.SessionID] = struct{}{}
			}
			if entry.req.SubagentSessionID != "" {
				affected[entry.req.SubagentSessionID] = struct{}{}
			}
		}
	}
	s.reqs.reqMu.Unlock()

	if len(cancelled) == 0 {
		return
	}
	if !preserveAwaitingInput {
		for sessionID := range affected {
			s.refreshSessionAwaitingInput(sessionID)
		}
	}
	for _, entry := range cancelled {
		if entry.req.ItemID != "" && entry.req.Kind != agentproto.PendingRequestMcpElicitation {
			s.recordItemApproval(firstNonEmptyString(entry.req.SubagentSessionID, entry.req.SessionID), entry.req.ItemID, outcome, "")
		}
		s.emitEvent(agentproto.SessionEvent{
			Type:        "request_resolved",
			SessionID:   entry.req.SessionID,
			ThreadID:    entry.req.ThreadID,
			TurnID:      entry.req.TurnID,
			ItemID:      entry.req.ItemID,
			RequestID:   entry.req.ID,
			RequestKind: entry.req.Kind,
			Outcome:     outcome,
		})
	}
	s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
}

func (s *Service) setSessionAwaitingInput(sessionID string, awaiting bool) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	sess, _, ok := s.store.FindSession(sid)
	if !ok || sess.AwaitingInput == awaiting {
		return
	}
	_, _, _ = s.store.UpdateSession(sid, func(st *agentproto.Session) {
		st.AwaitingInput = awaiting
	})
}

func (s *Service) refreshSessionAwaitingInput(sessionID string) {
	s.setSessionAwaitingInput(sessionID, s.WaitsOnUser(sessionID))
}
