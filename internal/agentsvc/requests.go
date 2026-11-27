//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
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
	req        PendingRequest
	replyCh    chan requestReply
	cancelCh   chan struct{}
	cancelOnce sync.Once
	resolve    func(RequestDecision) (any, string, error)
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
	media               []MediaInput
	skills              []SkillInput
	mentions            []MentionInput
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
	media       []MediaInput
	skills      []SkillInput
	mentions    []MentionInput
}

var requestSeq atomic.Uint64

func nextPendingRequestID() string {
	return fmt.Sprintf("req-%d-%d", time.Now().UnixMilli(), requestSeq.Add(1))
}

func derefString(ptr *string) string {
	if ptr == nil {
		return ""
	}
	return *ptr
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

func clonePendingRequest(r PendingRequest) PendingRequest {
	return ClonePendingRequest(r)
}

func cloneTokenUsage(u *TokenUsageSnapshot) *TokenUsageSnapshot {
	return CloneTokenUsage(u)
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
		if entry.req.Kind != PendingRequestUserInput {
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

func (s *Service) applySessionBackgroundState(sess *Session, state sessionBackgroundState) {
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

func (s *Service) withPendingCounts(snap IndexSnapshot) IndexSnapshot {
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
func (s *Service) PendingRequests(sessionID string) []PendingRequest {
	s.reqs.reqMu.Lock()
	defer s.reqs.reqMu.Unlock()
	if len(s.reqs.pendingReqs) == 0 {
		return nil
	}
	out := make([]PendingRequest, 0, len(s.reqs.pendingReqs))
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

func (s *Service) bindApprovalHandlers(client *protocol.Client, profile CodexProtocolProfile) {
	handlers := protocol.ApprovalHandlers{
		OnCommandExecutionRequestApproval: s.handleCommandExecutionApproval,
		OnFileChangeRequestApproval:       s.handleFileChangeApproval,
		OnPermissionsRequestApproval:      s.handlePermissionsApproval,
		OnToolRequestUserInput:            s.handleToolRequestUserInput,
		OnMcpServerElicitationRequest:     s.handleMcpElicitationRequest,
		OnDynamicToolCall:                 s.handleDynamicToolCall,
		OnChatgptAuthTokensRefresh:        s.handleChatgptAuthTokensRefresh,
		OnAttestationGenerate:             s.handleAttestationGenerate,
	}
	if profile.AcceptLegacyApprovals {
		handlers.OnExecCommandApproval = s.handleLegacyExecCommandApproval
		handlers.OnApplyPatchApproval = s.handleLegacyApplyPatchApproval
	}
	client.SetApprovalHandlers(handlers)
}

func (s *Service) waitPendingRequest(
	ctx context.Context,
	req PendingRequest,
	defaultResp any,
	resolve func(RequestDecision) (any, string, error),
) (any, error) {
	s.codex.proc.mu.Lock()
	closed := s.closed
	s.codex.proc.mu.Unlock()
	if closed {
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
	s.emitEvent(SessionEvent{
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
			if req.ItemID != "" && req.Kind != PendingRequestMcpElicitation {
				s.recordItemApproval(req.SessionID, req.ItemID, "cancelled", "")
			}
			s.emitEvent(SessionEvent{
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
func (s *Service) RespondRequest(ctx context.Context, sessionID, requestID string, decision RequestDecision) error {
	_ = ctx
	reqID := strings.TrimSpace(requestID)
	if reqID == "" {
		return ErrRequestNotFound
	}
	sessID := strings.TrimSpace(sessionID)

	s.reqs.reqMu.Lock()
	entry, ok := s.reqs.pendingReqs[reqID]
	if !ok || (sessID != "" && entry.req.SessionID != sessID) {
		s.reqs.reqMu.Unlock()
		return ErrRequestNotFound
	}
	wireResp, outcome, err := entry.resolve(decision)
	if err != nil {
		s.reqs.reqMu.Unlock()
		return err
	}
	delete(s.reqs.pendingReqs, reqID)
	attr := normalizeHandlerAttribution(decision.HandlerAttribution)
	entry.replyCh <- requestReply{resp: wireResp, outcome: outcome}
	s.reqs.reqMu.Unlock()
	s.refreshSessionAwaitingInput(entry.req.SessionID)
	if entry.req.SubagentSessionID != "" && entry.req.SubagentSessionID != entry.req.SessionID {
		s.refreshSessionAwaitingInput(entry.req.SubagentSessionID)
	}
	if entry.req.Kind == PendingRequestUserInput && outcome == "answered" {
		s.recordAnsweredInput(entry.req.SessionID, buildAnsweredInputRecord(entry.req, decision, attr))
	}
	if entry.req.ItemID != "" && entry.req.Kind != PendingRequestMcpElicitation {
		s.recordItemApproval(firstNonEmptyString(entry.req.SubagentSessionID, entry.req.SessionID), entry.req.ItemID, outcome, attr)
	}
	s.emitEvent(SessionEvent{
		Type:               "request_resolved",
		SessionID:          entry.req.SessionID,
		ThreadID:           entry.req.ThreadID,
		TurnID:             entry.req.TurnID,
		ItemID:             entry.req.ItemID,
		RequestID:          entry.req.ID,
		RequestKind:        entry.req.Kind,
		Outcome:            outcome,
		HandlerAttribution: attr,
	})
	s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
	return nil
}

func (s *Service) cancelPendingRequestsForSession(sessionID, outcome string) {
	if sessionID == "" {
		return
	}
	s.cancelPendingWhere(outcome, false, func(r PendingRequest) bool {
		return r.SessionID == sessionID || r.SubagentSessionID == sessionID
	})
}

func (s *Service) cancelPendingRequestsForTurn(sessionID, turnID, outcome string) {
	if sessionID == "" || turnID == "" {
		return
	}
	s.cancelPendingWhere(outcome, false, func(r PendingRequest) bool {
		return r.SessionID == sessionID && r.TurnID == turnID
	})
}

func (s *Service) cancelAllPendingRequests(outcome string) {
	// Service shutdown closes agent sessions without recording a user decision.
	// Preserve AwaitingInput on disk so restart recovery does not auto-continue
	// a session that was waiting for approval or input when the process exited.
	s.cancelPendingWhere(outcome, true, func(PendingRequest) bool { return true })
}

func (s *Service) cancelPendingWhere(outcome string, preserveAwaitingInput bool, pred func(PendingRequest) bool) {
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
		if entry.req.ItemID != "" && entry.req.Kind != PendingRequestMcpElicitation {
			s.recordItemApproval(firstNonEmptyString(entry.req.SubagentSessionID, entry.req.SessionID), entry.req.ItemID, outcome, "")
		}
		s.emitEvent(SessionEvent{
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
	_, _, _ = s.store.UpdateSession(sid, func(st *Session) {
		st.AwaitingInput = awaiting
	})
}

func (s *Service) refreshSessionAwaitingInput(sessionID string) {
	s.setSessionAwaitingInput(sessionID, s.pendingCountForSession(sessionID) > 0)
}

func (s *Service) handleCommandExecutionApproval(ctx context.Context, params protocol.CommandExecutionRequestApprovalParams) (protocol.CommandExecutionRequestApprovalResponse, error) {
	defaultResp := protocol.CommandExecutionRequestApprovalResponse{
		Decision: protocol.CommandExecutionApprovalDecisionWrapper{
			Value: protocol.CommandExecutionApprovalDecisionCancel,
		},
	}
	sess, _, subagent, ok := s.resolveApprovalOwnerByThreadID(params.ThreadID)
	if !ok {
		return protocol.CommandExecutionRequestApprovalResponse{
			Decision: protocol.CommandExecutionApprovalDecisionWrapper{
				Value: protocol.CommandExecutionApprovalDecisionDecline,
			},
		}, nil
	}

	allowSession := params.Kind != protocol.CommandExecutionApprovalKindHumanCommand
	req := PendingRequest{
		Kind:              PendingRequestCommandExecution,
		SessionID:         sess.ID,
		ThreadID:          params.ThreadID,
		TurnID:            s.resolveTurnIDForThread(sess, params.ThreadID, params.TurnID),
		ItemID:            params.ItemID,
		Reason:            derefString(params.Reason),
		Command:           unwrapShellCommand(derefString(params.Command)),
		Cwd:               derefString(params.Cwd),
		AllowSessionScope: allowSession,
	}
	applySubagentAttribution(&req, subagent)
	if allowSession {
		if params.ProposedExecpolicyAmendment != nil && len(*params.ProposedExecpolicyAmendment) > 0 {
			hasToken := false
			for _, tok := range *params.ProposedExecpolicyAmendment {
				if strings.TrimSpace(tok) != "" {
					hasToken = true
					break
				}
			}
			if hasToken {
				req.ExecpolicyAmendment = append([]string(nil), (*params.ProposedExecpolicyAmendment)...)
			}
		}
		if params.ProposedNetworkPolicyAmendments != nil && len(*params.ProposedNetworkPolicyAmendments) > 0 {
			for _, np := range *params.ProposedNetworkPolicyAmendments {
				host := strings.TrimSpace(np.Host)
				if host == "" {
					continue
				}
				if np.Action == protocol.NetworkPolicyRuleActionAllow || req.NetworkPolicyAmendment == nil {
					req.NetworkPolicyAmendment = &NetworkPolicyRule{
						Action: string(np.Action),
						Host:   host,
					}
					if np.Action == protocol.NetworkPolicyRuleActionAllow {
						break
					}
				}
			}
		}
	}
	if params.NetworkApprovalContext != nil {
		req.NetworkHost = params.NetworkApprovalContext.Host
		req.NetworkProtocol = string(params.NetworkApprovalContext.Protocol)
	}

	if dec, aErr := s.evaluateSchedulerApproval(ctx, sess, ApprovalRequest{
		TurnID:  req.TurnID,
		ItemID:  req.ItemID,
		Kind:    PendingRequestCommandExecution,
		Command: req.Command,
		Cwd:     req.Cwd,
	}); aErr == nil {
		switch dec.Action {
		case ApprovalDeny:
			return protocol.CommandExecutionRequestApprovalResponse{
				Decision: protocol.CommandExecutionApprovalDecisionWrapper{
					Value: protocol.CommandExecutionApprovalDecisionDecline,
				},
			}, nil
		case ApprovalAllow:
			return protocol.CommandExecutionRequestApprovalResponse{
				Decision: protocol.CommandExecutionApprovalDecisionWrapper{
					Value: protocol.CommandExecutionApprovalDecisionAccept,
				},
			}, nil
		}
	}

	resp, err := s.waitPendingRequest(ctx, req, defaultResp, func(decision RequestDecision) (any, string, error) {
		wireDecision, outcome, mapErr := mapCommandExecutionDecision(decision, req, allowSession)
		if mapErr != nil {
			return nil, "", mapErr
		}
		return protocol.CommandExecutionRequestApprovalResponse{
			Decision: protocol.CommandExecutionApprovalDecisionWrapper{Value: wireDecision},
		}, outcome, nil
	})
	if err != nil {
		return defaultResp, err
	}
	typed, _ := resp.(protocol.CommandExecutionRequestApprovalResponse)
	return typed, nil
}

func mapCommandExecutionDecision(decision RequestDecision, req PendingRequest, allowSession bool) (any, string, error) {
	action := strings.TrimSpace(decision.Action)
	grantSession := action == "acceptForSession" || (action == "accept" && strings.EqualFold(strings.TrimSpace(decision.GrantScope), "session"))
	switch action {
	case "accept", "acceptForSession":
		if grantSession && allowSession {
			return protocol.CommandExecutionApprovalDecisionAcceptForSession, "acceptedForSession", nil
		}
		// Codex protocol rejects acceptForSession on humanCommand approvals; coerce cleanly to one-time accept.
		return protocol.CommandExecutionApprovalDecisionAccept, "accepted", nil
	case "acceptWithExecpolicyAmendment":
		if !allowSession {
			return protocol.CommandExecutionApprovalDecisionAccept, "accepted", nil
		}
		if len(req.ExecpolicyAmendment) > 0 {
			return protocol.AcceptWithExecpolicyAmendmentDecision{
				ExecpolicyAmendment: append([]string(nil), req.ExecpolicyAmendment...),
			}, "acceptedWithRule", nil
		}
		if req.NetworkPolicyAmendment != nil && strings.TrimSpace(req.NetworkPolicyAmendment.Host) != "" {
			ruleAction := protocol.NetworkPolicyRuleAction(req.NetworkPolicyAmendment.Action)
			if ruleAction == "" {
				ruleAction = protocol.NetworkPolicyRuleActionAllow
			}
			return protocol.ApplyNetworkPolicyAmendmentDecision{
				NetworkPolicyAmendment: protocol.NetworkPolicyAmendment{
					Action: ruleAction,
					Host:   strings.TrimSpace(req.NetworkPolicyAmendment.Host),
				},
			}, "acceptedWithRule", nil
		}
		return protocol.CommandExecutionApprovalDecisionAcceptForSession, "acceptedForSession", nil
	case "applyNetworkPolicyAmendment":
		if !allowSession {
			return protocol.CommandExecutionApprovalDecisionAccept, "accepted", nil
		}
		if req.NetworkPolicyAmendment != nil && strings.TrimSpace(req.NetworkPolicyAmendment.Host) != "" {
			ruleAction := protocol.NetworkPolicyRuleAction(req.NetworkPolicyAmendment.Action)
			if ruleAction == "" {
				ruleAction = protocol.NetworkPolicyRuleActionAllow
			}
			return protocol.ApplyNetworkPolicyAmendmentDecision{
				NetworkPolicyAmendment: protocol.NetworkPolicyAmendment{
					Action: ruleAction,
					Host:   strings.TrimSpace(req.NetworkPolicyAmendment.Host),
				},
			}, "acceptedWithRule", nil
		}
		return protocol.CommandExecutionApprovalDecisionAcceptForSession, "acceptedForSession", nil
	case "decline":
		return protocol.CommandExecutionApprovalDecisionDecline, "declined", nil
	case "cancel":
		return protocol.CommandExecutionApprovalDecisionCancel, "cancelled", nil
	default:
		return nil, "", fmt.Errorf("invalid command approval action %q", decision.Action)
	}
}

func (s *Service) handleFileChangeApproval(ctx context.Context, params protocol.FileChangeRequestApprovalParams) (protocol.FileChangeRequestApprovalResponse, error) {
	defaultResp := protocol.FileChangeRequestApprovalResponse{
		Decision: protocol.FileChangeApprovalDecisionCancel,
	}
	sess, _, subagent, ok := s.resolveApprovalOwnerByThreadID(params.ThreadID)
	if !ok {
		return protocol.FileChangeRequestApprovalResponse{
			Decision: protocol.FileChangeApprovalDecisionDecline,
		}, nil
	}

	effTurnID := s.resolveTurnIDForThread(sess, params.ThreadID, params.TurnID)
	grantRoot := derefString(params.GrantRoot)
	changes := s.lookupLiveFileChanges(sess.ID, effTurnID, params.ItemID)
	if len(changes) == 0 && subagent != nil {
		changes = s.lookupLiveFileChanges(subagent.ID, params.TurnID, params.ItemID)
	}
	req := PendingRequest{
		Kind:              PendingRequestFileChange,
		SessionID:         sess.ID,
		ThreadID:          params.ThreadID,
		TurnID:            effTurnID,
		ItemID:            params.ItemID,
		GrantRoot:         grantRoot,
		Reason:            derefString(params.Reason),
		Changes:           changes,
		AllowSessionScope: true,
	}
	applySubagentAttribution(&req, subagent)

	if dec, aErr := s.evaluateSchedulerApproval(ctx, sess, ApprovalRequest{
		TurnID:  req.TurnID,
		ItemID:  req.ItemID,
		Kind:    PendingRequestFileChange,
		Changes: changes,
	}); aErr == nil {
		switch dec.Action {
		case ApprovalDeny:
			return protocol.FileChangeRequestApprovalResponse{
				Decision: protocol.FileChangeApprovalDecisionDecline,
			}, nil
		case ApprovalAllow:
			return protocol.FileChangeRequestApprovalResponse{
				Decision: protocol.FileChangeApprovalDecisionAccept,
			}, nil
		}
	}

	resp, err := s.waitPendingRequest(ctx, req, defaultResp, func(decision RequestDecision) (any, string, error) {
		wireDecision, outcome, mapErr := mapFileChangeDecision(decision)
		if mapErr != nil {
			return nil, "", mapErr
		}
		return protocol.FileChangeRequestApprovalResponse{Decision: wireDecision}, outcome, nil
	})
	if err != nil {
		return defaultResp, err
	}
	typed, _ := resp.(protocol.FileChangeRequestApprovalResponse)
	return typed, nil
}

func mapFileChangeDecision(decision RequestDecision) (protocol.FileChangeApprovalDecision, string, error) {
	action := strings.TrimSpace(decision.Action)
	switch action {
	case "accept":
		if strings.EqualFold(strings.TrimSpace(decision.GrantScope), "session") {
			return protocol.FileChangeApprovalDecisionAcceptForSession, "acceptedForSession", nil
		}
		return protocol.FileChangeApprovalDecisionAccept, "accepted", nil
	case "acceptForSession":
		return protocol.FileChangeApprovalDecisionAcceptForSession, "acceptedForSession", nil
	case "decline":
		return protocol.FileChangeApprovalDecisionDecline, "declined", nil
	case "cancel":
		return protocol.FileChangeApprovalDecisionCancel, "cancelled", nil
	default:
		return "", "", fmt.Errorf("invalid file change approval action %q", decision.Action)
	}
}
