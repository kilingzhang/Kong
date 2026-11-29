//go:build !ios && !android

package agentsvc

import (
	"context"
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

type pendingRequestEntry struct {
	req        agentproto.PendingRequest
	replyCh    chan requestReply
	cancelCh   chan struct{}
	cancelOnce sync.Once
	resolve    func(agentproto.RequestDecision) (any, string, error)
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

func (s *Service) pendingCountsBySession() map[string]sessionPendingCounts {
	s.reqs.reqMu.Lock()
	defer s.reqs.reqMu.Unlock()
	if len(s.reqs.pendingReqs) == 0 {
		return nil
	}
	counts := make(map[string]sessionPendingCounts, len(s.reqs.pendingReqs))
	for _, entry := range s.reqs.pendingReqs {
		if entry.req.SessionID == "" {
			continue
		}
		count := counts[entry.req.SessionID]
		count.total++
		if entry.req.Kind != agentproto.PendingRequestUserInput {
			count.approvals++
		}
		counts[entry.req.SessionID] = count
	}
	return counts
}

func (s *Service) pendingCountForSession(sessionID string) int {
	if sessionID == "" {
		return 0
	}
	s.reqs.reqMu.Lock()
	defer s.reqs.reqMu.Unlock()
	count := 0
	for _, entry := range s.reqs.pendingReqs {
		if entry.req.SessionID == sessionID {
			count++
		}
	}
	return count
}

func (s *Service) applySessionBackgroundState(sess *agentproto.Session, state sessionBackgroundState) {
	if sess == nil {
		return
	}
	sess.BackgroundTaskCount = state.count
	sess.BackgroundWakeupPending = state.wakeupPending
	if state.count > 0 {
		sess.BackgroundTaskStalledSinceMs = state.stalledSinceMs
	} else {
		sess.BackgroundTaskStalledSinceMs = 0
	}
	if activeStall := s.stallMonitor.snapshot(sess.ID); activeStall != nil {
		sess.TurnStall = activeStall
	} else if state.count > 0 && state.stall != nil {
		sess.TurnStall = agentproto.CloneSessionStallState(state.stall)
	} else {
		sess.TurnStall = nil
	}
	if state.count > 0 || state.wakeupPending {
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
	counts := s.pendingCountsBySession()
	bgStates := s.backgroundTaskStatesBySession()
	for i := range snap.Sessions {
		count := counts[snap.Sessions[i].ID]
		snap.Sessions[i].PendingCount = count.total
		snap.Sessions[i].PendingApprovalCount = count.approvals
		s.applySessionBackgroundState(&snap.Sessions[i], bgStates[snap.Sessions[i].ID])
	}
	return snap
}

// PendingRequests returns a snapshot of currently active blocking requests for sessionID.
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
	_ = ctx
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

func (s *Service) recordAndEmitAnsweredInput(req agentproto.PendingRequest, decision agentproto.RequestDecision, attr string) {
	if req.TurnID == "" && req.SessionID != "" {
		req.TurnID = s.activeTurn(req.SessionID)
	}
	rec := buildAnsweredInputRecord(req, decision, attr)
	s.recordAnsweredInput(req.SessionID, rec)
	if len(rec.Questions) == 0 {
		return
	}
	answeredItem := buildAnsweredInputTurnItem(req, rec)
	s.appendAntigravityAnsweredInputItem(req, answeredItem)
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

func (s *Service) appendAntigravityAnsweredInputItem(req agentproto.PendingRequest, item agentproto.TurnItem) {
	s.agy.rt.mu.Lock()
	var ts *agyActiveTurnState
	if req.ThreadID != "" {
		ts = s.agy.rt.activeTurns[req.ThreadID]
	}
	if ts == nil && req.SessionID != "" {
		for _, cand := range s.agy.rt.activeTurns {
			if cand != nil && cand.sessionID == req.SessionID && (req.TurnID == "" || cand.turnID == req.TurnID) {
				ts = cand
				break
			}
		}
	}
	s.agy.rt.mu.Unlock()
	if ts == nil {
		return
	}

	var preClose *agentproto.SessionEvent
	ts.mu.Lock()
	if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
		preClose = &ev
	}
	replaced := false
	for i := range ts.items {
		if ts.items[i].ID == item.ID {
			ts.items[i] = cloneTurnItem(item)
			replaced = true
			break
		}
	}
	if !replaced {
		ts.items = append(ts.items, cloneTurnItem(item))
	}
	ts.mu.Unlock()

	if preClose != nil {
		if s.batcher != nil {
			s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		}
		s.emitEvent(*preClose)
	}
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

func (s *Service) cancelPendingWhere(outcome string, preserveAwaitingInput bool, pred func(agentproto.PendingRequest) bool) {
	if outcome == "" {
		outcome = "cancelled"
	}
	s.reqs.reqMu.Lock()
	var cancelled []*pendingRequestEntry
	affected := make(map[string]struct{})
	for id, entry := range s.reqs.pendingReqs {
		if pred(entry.req) {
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
	s.setSessionAwaitingInput(sessionID, s.pendingCountForSession(sessionID) > 0)
}
