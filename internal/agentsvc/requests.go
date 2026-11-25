//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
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
	cp := r
	if len(r.ExecpolicyAmendment) > 0 {
		cp.ExecpolicyAmendment = append([]string(nil), r.ExecpolicyAmendment...)
	}
	if r.NetworkPolicyAmendment != nil {
		nr := *r.NetworkPolicyAmendment
		cp.NetworkPolicyAmendment = &nr
	}
	if len(r.Changes) > 0 {
		cp.Changes = append([]FileChangeSummary(nil), r.Changes...)
	}
	if r.Permissions != nil {
		p := *r.Permissions
		p.ReadRoots = append([]string(nil), p.ReadRoots...)
		p.WriteRoots = append([]string(nil), p.WriteRoots...)
		p.NetworkHosts = append([]string(nil), p.NetworkHosts...)
		p.MacOSSummary = append([]string(nil), p.MacOSSummary...)
		cp.Permissions = &p
	}
	if len(r.Questions) > 0 {
		qs := make([]PendingQuestion, len(r.Questions))
		for i, q := range r.Questions {
			qc := q
			if len(q.Options) > 0 {
				qc.Options = append([]PendingQuestionOption(nil), q.Options...)
			}
			qs[i] = qc
		}
		cp.Questions = qs
	}
	if len(r.ElicitationFields) > 0 {
		fs := make([]ElicitationField, len(r.ElicitationFields))
		for i, f := range r.ElicitationFields {
			fc := f
			if len(f.Options) > 0 {
				fc.Options = append([]ElicitationOption(nil), f.Options...)
			}
			if len(f.Default) > 0 {
				fc.Default = append([]string(nil), f.Default...)
			}
			if f.MinValue != nil {
				v := *f.MinValue
				fc.MinValue = &v
			}
			if f.MaxValue != nil {
				v := *f.MaxValue
				fc.MaxValue = &v
			}
			if f.MinLength != nil {
				v := *f.MinLength
				fc.MinLength = &v
			}
			if f.MaxLength != nil {
				v := *f.MaxLength
				fc.MaxLength = &v
			}
			if f.MinItems != nil {
				v := *f.MinItems
				fc.MinItems = &v
			}
			if f.MaxItems != nil {
				v := *f.MaxItems
				fc.MaxItems = &v
			}
			fs[i] = fc
		}
		cp.ElicitationFields = fs
	}
	return cp
}

func cloneTokenUsage(u *TokenUsageSnapshot) *TokenUsageSnapshot {
	if u == nil {
		return nil
	}
	cp := *u
	if u.ModelContextWindow != nil {
		v := *u.ModelContextWindow
		cp.ModelContextWindow = &v
	}
	return &cp
}

type sessionPendingCounts struct {
	total     int
	approvals int
}

func (s *Service) pendingCountsBySession() map[string]sessionPendingCounts {
	s.reqMu.Lock()
	defer s.reqMu.Unlock()
	if len(s.pendingReqs) == 0 {
		return nil
	}
	counts := make(map[string]sessionPendingCounts, len(s.pendingReqs))
	for _, entry := range s.pendingReqs {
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
	s.reqMu.Lock()
	defer s.reqMu.Unlock()
	count := 0
	for _, entry := range s.pendingReqs {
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
	s.reqMu.Lock()
	defer s.reqMu.Unlock()
	if len(s.pendingReqs) == 0 {
		return nil
	}
	out := make([]PendingRequest, 0, len(s.pendingReqs))
	for _, entry := range s.pendingReqs {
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
	s.procMu.Lock()
	closed := s.closed
	s.procMu.Unlock()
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

	s.reqMu.Lock()
	if s.reqClosed {
		s.reqMu.Unlock()
		if waitingSubagentID != "" {
			s.setSubagentWaitingState(waitingSubagentID, false)
		}
		return defaultResp, nil
	}
	s.pendingReqs[req.ID] = entry
	s.reqMu.Unlock()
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
	s.notifyIndexChanged(s.store.Snapshot())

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
		s.reqMu.Lock()
		closing := s.reqClosed
		_, stillPending := s.pendingReqs[req.ID]
		if stillPending {
			delete(s.pendingReqs, req.ID)
		}
		s.reqMu.Unlock()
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
			s.notifyIndexChanged(s.store.Snapshot())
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

	s.reqMu.Lock()
	entry, ok := s.pendingReqs[reqID]
	if !ok || (sessID != "" && entry.req.SessionID != sessID) {
		s.reqMu.Unlock()
		return ErrRequestNotFound
	}
	wireResp, outcome, err := entry.resolve(decision)
	if err != nil {
		s.reqMu.Unlock()
		return err
	}
	delete(s.pendingReqs, reqID)
	attr := normalizeHandlerAttribution(decision.HandlerAttribution)
	entry.replyCh <- requestReply{resp: wireResp, outcome: outcome}
	s.reqMu.Unlock()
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
	s.notifyIndexChanged(s.store.Snapshot())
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
	s.reqMu.Lock()
	var cancelled []*pendingRequestEntry
	affected := make(map[string]struct{})
	for id, entry := range s.pendingReqs {
		if pred(entry.req) {
			delete(s.pendingReqs, id)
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
	s.reqMu.Unlock()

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
	s.notifyIndexChanged(s.store.Snapshot())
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

func (s *Service) handlePermissionsApproval(ctx context.Context, params protocol.PermissionsRequestApprovalParams) (protocol.PermissionsRequestApprovalResponse, error) {
	defaultResp := protocol.PermissionsRequestApprovalResponse{
		Permissions: protocol.GrantedPermissionProfile{},
		Scope:       nil,
	}
	sess, _, subagent, ok := s.resolveApprovalOwnerByThreadID(params.ThreadID)
	if !ok {
		return defaultResp, nil
	}

	req := PendingRequest{
		Kind:              PendingRequestPermissions,
		SessionID:         sess.ID,
		ThreadID:          params.ThreadID,
		TurnID:            s.resolveTurnIDForThread(sess, params.ThreadID, params.TurnID),
		ItemID:            params.ItemID,
		Cwd:               params.Cwd,
		Reason:            derefString(params.Reason),
		AllowSessionScope: true,
		Permissions:       summarizeRequestedPermissions(params.Permissions),
	}
	applySubagentAttribution(&req, subagent)

	if dec, aErr := s.evaluateSchedulerApproval(ctx, sess, ApprovalRequest{
		TurnID: req.TurnID,
		ItemID: req.ItemID,
		Kind:   PendingRequestPermissions,
		Cwd:    req.Cwd,
	}); aErr == nil {
		switch dec.Action {
		case ApprovalDeny:
			return protocol.PermissionsRequestApprovalResponse{
				Permissions: protocol.GrantedPermissionProfile{},
			}, nil
		case ApprovalAllow:
			scope := protocol.PermissionGrantScopeTurn
			return protocol.PermissionsRequestApprovalResponse{
				Permissions: cloneGrantedPermissionProfile(params.Permissions),
				Scope:       &scope,
			}, nil
		}
	}

	resp, err := s.waitPendingRequest(ctx, req, defaultResp, func(decision RequestDecision) (any, string, error) {
		return mapPermissionsDecision(decision, params.Permissions)
	})
	if err != nil {
		return defaultResp, err
	}
	typed, _ := resp.(protocol.PermissionsRequestApprovalResponse)
	return typed, nil
}

func summarizeRequestedPermissions(profile protocol.RequestPermissionProfile) *PermissionSummary {
	summary := &PermissionSummary{}
	if profile.FileSystem != nil {
		if len(profile.FileSystem.Read) > 0 {
			summary.ReadRoots = append(summary.ReadRoots, profile.FileSystem.Read...)
		}
		if len(profile.FileSystem.Write) > 0 {
			summary.WriteRoots = append(summary.WriteRoots, profile.FileSystem.Write...)
		}
		if profile.FileSystem.Entries != nil {
			for _, entry := range *profile.FileSystem.Entries {
				desc := describeFileSystemPath(entry.Path)
				if desc == "" {
					continue
				}
				switch entry.Access {
				case protocol.FileSystemAccessModeRead:
					summary.ReadRoots = append(summary.ReadRoots, desc)
				case protocol.FileSystemAccessModeWrite:
					summary.WriteRoots = append(summary.WriteRoots, desc)
				case protocol.FileSystemAccessModeDeny:
					summary.MacOSSummary = append(summary.MacOSSummary, "deny: "+desc)
				}
			}
		}
	}
	if profile.Network != nil && profile.Network.Enabled != nil && *profile.Network.Enabled {
		summary.NetworkHosts = append(summary.NetworkHosts, "*")
	}
	return summary
}

func describeFileSystemPath(w protocol.FileSystemPathWrapper) string {
	switch p := w.Value.(type) {
	case *protocol.PathFileSystemPath:
		if p != nil {
			return p.Path
		}
	case protocol.PathFileSystemPath:
		return p.Path
	case *protocol.GlobPatternFileSystemPath:
		if p != nil {
			return p.Pattern
		}
	case protocol.GlobPatternFileSystemPath:
		return p.Pattern
	case *protocol.SpecialFileSystemPath:
		if p != nil {
			return describeSpecialFileSystemPath(p.Value)
		}
	case protocol.SpecialFileSystemPath:
		return describeSpecialFileSystemPath(p.Value)
	}
	return ""
}

func describeSpecialFileSystemPath(w protocol.FileSystemSpecialPathWrapper) string {
	switch sp := w.Value.(type) {
	case *protocol.RootFileSystemSpecialPath, protocol.RootFileSystemSpecialPath:
		return "root"
	case *protocol.MinimalFileSystemSpecialPath, protocol.MinimalFileSystemSpecialPath:
		return "minimal"
	case *protocol.ProjectRootsFileSystemSpecialPath:
		if sp != nil && sp.Subpath != nil && *sp.Subpath != "" {
			return "project:" + *sp.Subpath
		}
		return "projectRoots"
	case protocol.ProjectRootsFileSystemSpecialPath:
		if sp.Subpath != nil && *sp.Subpath != "" {
			return "project:" + *sp.Subpath
		}
		return "projectRoots"
	case *protocol.TmpdirFileSystemSpecialPath, protocol.TmpdirFileSystemSpecialPath:
		return "tmpdir"
	case *protocol.SlashTmpFileSystemSpecialPath, protocol.SlashTmpFileSystemSpecialPath:
		return "/tmp"
	case *protocol.UnknownFileSystemSpecialPath:
		if sp != nil {
			if sp.Subpath != nil && *sp.Subpath != "" {
				return sp.Path + ":" + *sp.Subpath
			}
			return sp.Path
		}
	case protocol.UnknownFileSystemSpecialPath:
		if sp.Subpath != nil && *sp.Subpath != "" {
			return sp.Path + ":" + *sp.Subpath
		}
		return sp.Path
	}
	return ""
}

func cloneGrantedPermissionProfile(in protocol.RequestPermissionProfile) protocol.GrantedPermissionProfile {
	var out protocol.GrantedPermissionProfile
	if in.FileSystem != nil {
		fs := *in.FileSystem
		if in.FileSystem.Read != nil {
			fs.Read = append([]string(nil), in.FileSystem.Read...)
		}
		if in.FileSystem.Write != nil {
			fs.Write = append([]string(nil), in.FileSystem.Write...)
		}
		if in.FileSystem.Entries != nil {
			entries := append([]protocol.FileSystemSandboxEntry(nil), *in.FileSystem.Entries...)
			fs.Entries = &entries
		}
		if in.FileSystem.GlobScanMaxDepth != nil {
			d := *in.FileSystem.GlobScanMaxDepth
			fs.GlobScanMaxDepth = &d
		}
		out.FileSystem = &fs
	}
	if in.Network != nil {
		netPerm := *in.Network
		if in.Network.Enabled != nil {
			v := *in.Network.Enabled
			netPerm.Enabled = &v
		}
		out.Network = &netPerm
	}
	return out
}

func mapPermissionsDecision(decision RequestDecision, requested protocol.RequestPermissionProfile) (protocol.PermissionsRequestApprovalResponse, string, error) {
	action := strings.TrimSpace(decision.Action)
	switch action {
	case "decline":
		return protocol.PermissionsRequestApprovalResponse{
			Permissions: protocol.GrantedPermissionProfile{},
			Scope:       nil,
		}, "declined", nil
	case "cancel":
		return protocol.PermissionsRequestApprovalResponse{
			Permissions: protocol.GrantedPermissionProfile{},
			Scope:       nil,
		}, "cancelled", nil
	case "accept", "acceptForSession":
		scope := protocol.PermissionGrantScopeTurn
		outcome := "accepted"
		if action == "acceptForSession" || strings.EqualFold(strings.TrimSpace(decision.GrantScope), "session") {
			scope = protocol.PermissionGrantScopeSession
			outcome = "acceptedForSession"
		}
		return protocol.PermissionsRequestApprovalResponse{
			Permissions: cloneGrantedPermissionProfile(requested),
			Scope:       &scope,
		}, outcome, nil
	default:
		return protocol.PermissionsRequestApprovalResponse{}, "", fmt.Errorf("invalid permissions approval action %q", decision.Action)
	}
}

func (s *Service) handleToolRequestUserInput(ctx context.Context, params protocol.ToolRequestUserInputParams) (protocol.ToolRequestUserInputResponse, error) {
	defaultResp := protocol.ToolRequestUserInputResponse{
		Answers: buildEmptyUserInputAnswers(params.Questions),
	}
	sess, _, subagent, ok := s.resolveApprovalOwnerByThreadID(params.ThreadID)
	if !ok {
		return defaultResp, nil
	}

	questions := make([]PendingQuestion, 0, len(params.Questions))
	for _, q := range params.Questions {
		pq := PendingQuestion{
			ID:       q.ID,
			Header:   q.Header,
			Question: q.Question,
			IsOther:  q.IsOther,
			IsSecret: q.IsSecret,
		}
		if q.Options != nil && len(*q.Options) > 0 {
			pq.Options = make([]PendingQuestionOption, 0, len(*q.Options))
			for _, opt := range *q.Options {
				pq.Options = append(pq.Options, PendingQuestionOption{
					Label:       opt.Label,
					Description: opt.Description,
				})
			}
		}
		questions = append(questions, pq)
	}

	req := PendingRequest{
		Kind:      PendingRequestUserInput,
		SessionID: sess.ID,
		ThreadID:  params.ThreadID,
		TurnID:    s.resolveTurnIDForThread(sess, params.ThreadID, params.TurnID),
		ItemID:    params.ItemID,
		Questions: questions,
	}
	applySubagentAttribution(&req, subagent)

	resp, err := s.waitPendingRequest(ctx, req, defaultResp, func(decision RequestDecision) (any, string, error) {
		return mapUserInputDecision(decision, params.Questions)
	})
	if err != nil {
		return defaultResp, err
	}
	typed, _ := resp.(protocol.ToolRequestUserInputResponse)
	if typed.Answers == nil {
		typed.Answers = make(map[string]protocol.ToolRequestUserInputAnswer)
	}
	return typed, nil
}

func buildEmptyUserInputAnswers(questions []protocol.ToolRequestUserInputQuestion) map[string]protocol.ToolRequestUserInputAnswer {
	answers := make(map[string]protocol.ToolRequestUserInputAnswer, len(questions))
	for _, q := range questions {
		answers[q.ID] = protocol.ToolRequestUserInputAnswer{
			Answers: []string{},
		}
	}
	return answers
}

func mapUserInputDecision(decision RequestDecision, questions []protocol.ToolRequestUserInputQuestion) (protocol.ToolRequestUserInputResponse, string, error) {
	action := strings.TrimSpace(decision.Action)
	switch action {
	case "decline":
		return protocol.ToolRequestUserInputResponse{
			Answers: buildEmptyUserInputAnswers(questions),
		}, "declined", nil
	case "cancel":
		return protocol.ToolRequestUserInputResponse{
			Answers: buildEmptyUserInputAnswers(questions),
		}, "cancelled", nil
	case "", "accept", "answer", "answered":
		answers := make(map[string]protocol.ToolRequestUserInputAnswer, len(questions)+len(decision.Answers))
		for _, q := range questions {
			vals := decision.Answers[q.ID]
			cp := make([]string, len(vals))
			copy(cp, vals)
			answers[q.ID] = protocol.ToolRequestUserInputAnswer{Answers: cp}
		}
		for qid, vals := range decision.Answers {
			if _, exists := answers[qid]; exists {
				continue
			}
			cp := make([]string, len(vals))
			copy(cp, vals)
			answers[qid] = protocol.ToolRequestUserInputAnswer{Answers: cp}
		}
		return protocol.ToolRequestUserInputResponse{Answers: answers}, "answered", nil
	default:
		return protocol.ToolRequestUserInputResponse{}, "", fmt.Errorf("invalid user input action %q", decision.Action)
	}
}

func (s *Service) handleMcpElicitationRequest(ctx context.Context, params protocol.McpServerElicitationRequestParams) (protocol.McpServerElicitationRequestResponse, error) {
	defaultResp := protocol.McpServerElicitationRequestResponse{
		Action: protocol.McpServerElicitationActionCancel,
	}
	sess, _, subagent, ok := s.resolveApprovalOwnerByThreadID(params.ThreadID)
	if !ok {
		return protocol.McpServerElicitationRequestResponse{
			Action: protocol.McpServerElicitationActionDecline,
		}, nil
	}

	req := PendingRequest{
		Kind:              PendingRequestMcpElicitation,
		SessionID:         sess.ID,
		ThreadID:          params.ThreadID,
		TurnID:            s.resolveTurnIDForThread(sess, params.ThreadID, derefString(params.TurnID)),
		ItemID:            derefString(params.ElicitationID),
		Reason:            params.Message,
		ServerName:        params.ServerName,
		ElicitationMode:   string(params.Mode),
		ElicitationURL:    derefString(params.URL),
		ElicitationFields: parseMcpElicitationFields(params.Mode, params.RequestedSchema, params.OpenAIRequestedSchema),
	}
	applySubagentAttribution(&req, subagent)

	resp, err := s.waitPendingRequest(ctx, req, defaultResp, func(decision RequestDecision) (any, string, error) {
		switch strings.TrimSpace(decision.Action) {
		case "accept":
			out := protocol.McpServerElicitationRequestResponse{
				Action: protocol.McpServerElicitationActionAccept,
			}
			if len(req.ElicitationFields) > 0 || len(decision.Answers) > 0 {
				content := coerceMcpElicitationContent(req.ElicitationFields, decision.Answers)
				if len(content) > 0 || len(req.ElicitationFields) > 0 {
					if content == nil {
						content = map[string]any{}
					}
					out.Content = content
				}
			}
			return out, "accepted", nil
		case "decline":
			return protocol.McpServerElicitationRequestResponse{
				Action: protocol.McpServerElicitationActionDecline,
			}, "declined", nil
		case "cancel":
			return protocol.McpServerElicitationRequestResponse{
				Action: protocol.McpServerElicitationActionCancel,
			}, "cancelled", nil
		default:
			return nil, "", fmt.Errorf("invalid elicitation action %q", decision.Action)
		}
	})
	if err != nil {
		return defaultResp, err
	}
	typed, _ := resp.(protocol.McpServerElicitationRequestResponse)
	return typed, nil
}

func (s *Service) handleLegacyExecCommandApproval(ctx context.Context, params protocol.ExecCommandApprovalParams) (protocol.ExecCommandApprovalResponse, error) {
	defaultResp := protocol.ExecCommandApprovalResponse{
		Decision: protocol.ReviewDecisionWrapper{Value: protocol.ReviewDecisionAbort},
	}
	sess, _, subagent, ok := s.resolveApprovalOwnerByThreadID(params.ConversationID)
	if !ok {
		return defaultResp, nil
	}

	req := PendingRequest{
		Kind:              PendingRequestCommandExecution,
		SessionID:         sess.ID,
		ThreadID:          params.ConversationID,
		TurnID:            s.resolveTurnIDForThread(sess, params.ConversationID, ""),
		ItemID:            params.CallID,
		Command:           unwrapShellArgv(params.Command),
		Cwd:               params.Cwd,
		Reason:            derefString(params.Reason),
		AllowSessionScope: true,
	}
	applySubagentAttribution(&req, subagent)

	resp, err := s.waitPendingRequest(ctx, req, defaultResp, func(decision RequestDecision) (any, string, error) {
		rev, outcome, mapErr := mapLegacyReviewDecision(decision, req)
		if mapErr != nil {
			return nil, "", mapErr
		}
		return protocol.ExecCommandApprovalResponse{Decision: rev}, outcome, nil
	})
	if err != nil {
		return defaultResp, err
	}
	typed, _ := resp.(protocol.ExecCommandApprovalResponse)
	return typed, nil
}

func (s *Service) handleLegacyApplyPatchApproval(ctx context.Context, params protocol.ApplyPatchApprovalParams) (protocol.ApplyPatchApprovalResponse, error) {
	defaultResp := protocol.ApplyPatchApprovalResponse{
		Decision: protocol.ReviewDecisionWrapper{Value: protocol.ReviewDecisionAbort},
	}
	sess, _, subagent, ok := s.resolveApprovalOwnerByThreadID(params.ConversationID)
	if !ok {
		return defaultResp, nil
	}

	req := PendingRequest{
		Kind:              PendingRequestFileChange,
		SessionID:         sess.ID,
		ThreadID:          params.ConversationID,
		TurnID:            s.resolveTurnIDForThread(sess, params.ConversationID, ""),
		ItemID:            params.CallID,
		GrantRoot:         derefString(params.GrantRoot),
		Reason:            derefString(params.Reason),
		Changes:           convertLegacyFileChanges(params.FileChanges),
		AllowSessionScope: true,
	}
	applySubagentAttribution(&req, subagent)

	resp, err := s.waitPendingRequest(ctx, req, defaultResp, func(decision RequestDecision) (any, string, error) {
		rev, outcome, mapErr := mapLegacyReviewDecision(decision, req)
		if mapErr != nil {
			return nil, "", mapErr
		}
		return protocol.ApplyPatchApprovalResponse{Decision: rev}, outcome, nil
	})
	if err != nil {
		return defaultResp, err
	}
	typed, _ := resp.(protocol.ApplyPatchApprovalResponse)
	return typed, nil
}

func mapLegacyReviewDecision(decision RequestDecision, req PendingRequest) (protocol.ReviewDecisionWrapper, string, error) {
	switch strings.TrimSpace(decision.Action) {
	case "accept":
		if strings.EqualFold(strings.TrimSpace(decision.GrantScope), "session") {
			return protocol.ReviewDecisionWrapper{Value: protocol.ReviewDecisionApprovedForSession}, "acceptedForSession", nil
		}
		return protocol.ReviewDecisionWrapper{Value: protocol.ReviewDecisionApproved}, "accepted", nil
	case "acceptForSession":
		return protocol.ReviewDecisionWrapper{Value: protocol.ReviewDecisionApprovedForSession}, "acceptedForSession", nil
	case "acceptWithExecpolicyAmendment":
		if len(req.ExecpolicyAmendment) > 0 {
			return protocol.ReviewDecisionWrapper{
				Value: protocol.ApprovedExecpolicyAmendmentDecision{
					ProposedExecpolicyAmendment: append([]string(nil), req.ExecpolicyAmendment...),
				},
			}, "acceptedWithRule", nil
		}
		return protocol.ReviewDecisionWrapper{Value: protocol.ReviewDecisionApprovedForSession}, "acceptedForSession", nil
	case "applyNetworkPolicyAmendment":
		if req.NetworkPolicyAmendment != nil && strings.TrimSpace(req.NetworkPolicyAmendment.Host) != "" {
			ruleAction := protocol.NetworkPolicyRuleAction(req.NetworkPolicyAmendment.Action)
			if ruleAction == "" {
				ruleAction = protocol.NetworkPolicyRuleActionAllow
			}
			return protocol.ReviewDecisionWrapper{
				Value: protocol.NetworkPolicyAmendmentDecision{
					NetworkPolicyAmendment: protocol.NetworkPolicyAmendment{
						Action: ruleAction,
						Host:   strings.TrimSpace(req.NetworkPolicyAmendment.Host),
					},
				},
			}, "acceptedWithRule", nil
		}
		return protocol.ReviewDecisionWrapper{Value: protocol.ReviewDecisionApprovedForSession}, "acceptedForSession", nil
	case "decline":
		return protocol.ReviewDecisionWrapper{Value: protocol.DeniedReviewDecision{Rejection: "declined"}}, "declined", nil
	case "cancel":
		return protocol.ReviewDecisionWrapper{Value: protocol.ReviewDecisionAbort}, "cancelled", nil
	default:
		return protocol.ReviewDecisionWrapper{}, "", fmt.Errorf("invalid approval action %q", decision.Action)
	}
}

func convertLegacyFileChanges(changes map[string]protocol.FileChangeWrapper) []FileChangeSummary {
	if len(changes) == 0 {
		return nil
	}
	out := make([]FileChangeSummary, 0, len(changes))
	for path, ch := range changes {
		meta := FileChangeSummary{Path: path, Kind: "update"}
		switch v := ch.Value.(type) {
		case *protocol.AddFileChange:
			if v != nil {
				meta.Kind = "add"
				meta.Diff, meta.Additions, meta.Deletions = normalizeFileChangeDiff("add", v.Content, true)
			}
		case *protocol.DeleteFileChange:
			if v != nil {
				meta.Kind = "delete"
				meta.Diff, meta.Additions, meta.Deletions = normalizeFileChangeDiff("delete", v.Content, true)
			}
		case *protocol.UpdateFileChange:
			if v != nil {
				meta.Kind = "update"
				meta.MovePath = derefString(v.MovePath)
				meta.Diff, meta.Additions, meta.Deletions = normalizeFileChangeDiff("update", v.UnifiedDiff, false)
			}
		}
		out = append(out, meta)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Path < out[j-1].Path; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func computeRoundedTokensPerSec(outputTokens int64, dur time.Duration) float64 {
	if outputTokens <= 0 || dur < 50*time.Millisecond {
		return 0
	}
	tps := math.Round((float64(outputTokens)/dur.Seconds())*10) / 10
	if tps < 0.1 {
		tps = 0.1
	} else if tps > maxDecodeSpeed {
		tps = maxDecodeSpeed
	}
	return tps
}

func (s *Service) recordTokenUsage(threadID string, usage protocol.ThreadTokenUsage) {
	sess, _, ok := s.store.FindSessionByThreadID(threadID)
	if !ok {
		return
	}
	snap := TokenUsageSnapshot{
		TotalTokens:               usage.Total.TotalTokens,
		InputTokens:               usage.Total.InputTokens,
		CachedInputTokens:         usage.Total.CachedInputTokens,
		OutputTokens:              usage.Total.OutputTokens,
		ReasoningOutputTokens:     usage.Total.ReasoningOutputTokens,
		LastTurnTotalTokens:       usage.Last.TotalTokens,
		LastInputTokens:           usage.Last.InputTokens,
		LastCachedInputTokens:     usage.Last.CachedInputTokens,
		LastOutputTokens:          usage.Last.OutputTokens,
		LastReasoningOutputTokens: usage.Last.ReasoningOutputTokens,
	}
	if usage.ModelContextWindow != nil {
		v := *usage.ModelContextWindow
		snap.ModelContextWindow = &v
	}

	// Output rate is measured over the streamed token window of this response.
	// Whole-turn timing includes input prefill and time-to-first-token, which
	// dominates long contexts and made the rate read far below real decode speed.
	tokens, decodeDur := s.consumeOutputRateWindow(sess.ID, snap.LastOutputTokens, snap.LastReasoningOutputTokens, time.Now())

	s.tokenMu.Lock()
	prev, hasPrev := s.tokenUsageBySession[sess.ID]
	nextUsed := s.notePreCompactionFromUsageLocked(sess.ID, hasPrev, prev, snap)
	if tokens > 0 {
		snap.TokensPerSecond = computeRoundedTokensPerSec(tokens, decodeDur)
	} else if hasPrev {
		// A zero rate means this response could not be measured (compaction,
		// burst reply, or time-to-first-token). Keep the session's last
		// measured rate instead of blanking the display.
		snap.TokensPerSecond = prev.TokensPerSecond
	}
	s.tokenUsageBySession[sess.ID] = snap
	s.tokenMu.Unlock()
	s.fillPendingCompactionToTokens(sess.ID, nextUsed)

	evSnap := cloneTokenUsage(&snap)
	s.emitEvent(SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  sess.ID,
		ThreadID:   threadID,
		TokenUsage: evSnap,
	})
	tok := snap.LastTurnTotalTokens
	if tok <= 0 {
		tok = snap.TotalTokens
	}
	if tok > 0 {
		s.observeStep(context.Background(), sess.ID, StepEvent{
			TurnID:      s.activeTurn(sess.ID),
			Kind:        StepKindTokenUsage,
			TotalTokens: tok,
		})
	}
}

const (
	rolloutScanChunkSize = 64 * 1024
	rolloutMaxScanBytes  = 4 * 1024 * 1024
)

type rolloutTokenBreakdown struct {
	InputTokens           int64 `json:"input_tokens"`
	CachedInputTokens     int64 `json:"cached_input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
	ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
	TotalTokens           int64 `json:"total_tokens"`
}

func parseRolloutTokenCountLine(line []byte) *TokenUsageSnapshot {
	if len(line) == 0 || !bytes.Contains(line, []byte(`"token_count"`)) {
		return nil
	}
	var env struct {
		Type    string `json:"type"`
		Payload struct {
			Type string `json:"type"`
			Info *struct {
				Total              rolloutTokenBreakdown `json:"total_token_usage"`
				Last               rolloutTokenBreakdown `json:"last_token_usage"`
				ModelContextWindow *int64                `json:"model_context_window"`
			} `json:"info"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(line, &env); err != nil {
		return nil
	}
	if env.Type != "event_msg" || env.Payload.Type != "token_count" || env.Payload.Info == nil {
		return nil
	}
	info := env.Payload.Info
	snap := TokenUsageSnapshot{
		TotalTokens:               info.Total.TotalTokens,
		InputTokens:               info.Total.InputTokens,
		CachedInputTokens:         info.Total.CachedInputTokens,
		OutputTokens:              info.Total.OutputTokens,
		ReasoningOutputTokens:     info.Total.ReasoningOutputTokens,
		LastTurnTotalTokens:       info.Last.TotalTokens,
		LastInputTokens:           info.Last.InputTokens,
		LastCachedInputTokens:     info.Last.CachedInputTokens,
		LastOutputTokens:          info.Last.OutputTokens,
		LastReasoningOutputTokens: info.Last.ReasoningOutputTokens,
	}
	if info.ModelContextWindow != nil && *info.ModelContextWindow > 0 {
		v := *info.ModelContextWindow
		snap.ModelContextWindow = &v
	}
	return &snap
}

// readRolloutLatestTokenUsage recovers the newest token counters recorded in a
// rollout file. The rollout carries no per-token stream timestamps, so output
// rate cannot be reconstructed from it; callers leave TokensPerSecond unset
// rather than dividing output by turn wall time, which includes input prefill.
func readRolloutLatestTokenUsage(rolloutPath string) *TokenUsageSnapshot {
	rolloutPath = strings.TrimSpace(rolloutPath)
	if rolloutPath == "" {
		return nil
	}
	f, err := os.Open(rolloutPath)
	if err != nil {
		return nil
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || st.Size() <= 0 {
		return nil
	}

	var (
		offset        = st.Size()
		scanned       int64
		carry         []byte
		lookbackLimit = int64(rolloutMaxScanBytes)
	)
	for offset > 0 && scanned < lookbackLimit {
		readSize := int64(rolloutScanChunkSize)
		if readSize > offset {
			readSize = offset
		}
		if remaining := lookbackLimit - scanned; readSize > remaining {
			readSize = remaining
		}
		start := offset - readSize
		buf := make([]byte, readSize)
		n, err := f.ReadAt(buf, start)
		if n <= 0 {
			break
		}
		buf = buf[:n]
		if len(carry) > 0 {
			buf = append(buf, carry...)
		}

		scanStart := 0
		var nextCarry []byte
		if start > 0 {
			if nl := bytes.IndexByte(buf, '\n'); nl >= 0 {
				nextCarry = append([]byte(nil), buf[:nl]...)
				scanStart = nl + 1
			} else {
				carry = buf
				offset = start
				scanned += int64(n)
				continue
			}
		}

		end := len(buf)
		for end > scanStart {
			nl := bytes.LastIndexByte(buf[:end], '\n')
			var line []byte
			if nl >= scanStart {
				line = buf[nl+1 : end]
				end = nl
			} else {
				line = buf[scanStart:end]
				end = scanStart
			}
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				continue
			}
			if snap := parseRolloutTokenCountLine(line); snap != nil {
				return snap
			}
		}

		carry = nextCarry
		offset = start
		scanned += int64(n)
		if err != nil && err != io.EOF {
			break
		}
	}
	return nil
}

func (s *Service) hydrateTokenUsageFromRollout(sessionID, rolloutPath string) {
	if sessionID == "" || strings.TrimSpace(rolloutPath) == "" || s.tokenUsageForSession(sessionID) != nil {
		return
	}
	snap := readRolloutLatestTokenUsage(rolloutPath)
	if snap == nil {
		return
	}
	s.tokenMu.Lock()
	if _, exists := s.tokenUsageBySession[sessionID]; !exists {
		s.tokenUsageBySession[sessionID] = *snap
	}
	s.tokenMu.Unlock()
}

func (s *Service) tokenUsageForSession(sessionID string) *TokenUsageSnapshot {
	if sessionID == "" {
		return nil
	}
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	u, ok := s.tokenUsageBySession[sessionID]
	if !ok {
		return nil
	}
	return cloneTokenUsage(&u)
}

func (s *Service) recordItemApproval(sessionID, itemID, outcome, attribution string) {
	if sessionID == "" || itemID == "" {
		return
	}
	s.itemMetaMu.Lock()
	defer s.itemMetaMu.Unlock()
	byItem := s.itemMetaBySess[sessionID]
	if byItem == nil {
		byItem = make(map[string]trackedItemMeta)
		s.itemMetaBySess[sessionID] = byItem
	}
	meta := byItem[itemID]
	meta.approvalOutcome = outcome
	meta.handlerAttribution = attribution
	byItem[itemID] = meta
}

func (s *Service) recordSteeredTurnItem(sessionID string, marker steeredTurnMarker) {
	if sessionID == "" {
		return
	}
	s.itemMetaMu.Lock()
	defer s.itemMetaMu.Unlock()
	if marker.clientID != "" {
		byItem := s.itemMetaBySess[sessionID]
		if byItem == nil {
			byItem = make(map[string]trackedItemMeta)
			s.itemMetaBySess[sessionID] = byItem
		}
		byItem[marker.clientID] = trackedItemMeta{
			phase:       "steer",
			attachments: append([]string(nil), marker.attachments...),
			media:       append([]MediaInput(nil), marker.media...),
			skills:      append([]SkillInput(nil), marker.skills...),
			mentions:    append([]MentionInput(nil), marker.mentions...),
		}
	}
	s.steeredMarkers[sessionID] = append(s.steeredMarkers[sessionID], marker)
}

func (s *Service) removeSteeredTurnItem(sessionID, clientID string) {
	if sessionID == "" || clientID == "" {
		return
	}
	s.itemMetaMu.Lock()
	defer s.itemMetaMu.Unlock()
	if byItem := s.itemMetaBySess[sessionID]; byItem != nil {
		delete(byItem, clientID)
	}
	markers := s.steeredMarkers[sessionID]
	if len(markers) == 0 {
		return
	}
	kept := markers[:0]
	for _, m := range markers {
		if m.clientID == clientID {
			continue
		}
		kept = append(kept, m)
	}
	s.steeredMarkers[sessionID] = kept
}

func (s *Service) updateSteeredTurnItemTurnID(sessionID, clientID, turnID string) {
	if sessionID == "" || clientID == "" || turnID == "" {
		return
	}
	s.itemMetaMu.Lock()
	defer s.itemMetaMu.Unlock()
	markers := s.steeredMarkers[sessionID]
	for i := range markers {
		if markers[i].clientID == clientID {
			markers[i].turnID = turnID
		}
	}
}

func mediaMatchesRef(a, b MediaInput) bool {
	if a.Path != "" && b.Path != "" && a.Path == b.Path {
		return true
	}
	if a.Kind != b.Kind {
		return false
	}
	if a.URL != "" && b.URL != "" && a.URL == b.URL {
		return true
	}
	if a.FileID != "" && b.FileID != "" && a.FileID == b.FileID {
		return true
	}
	return false
}

func mediaSliceHasOverlap(a, b []MediaInput) bool {
	for _, x := range a {
		for _, y := range b {
			if mediaMatchesRef(x, y) {
				return true
			}
		}
	}
	return false
}

func mergeTrackedMedia(dst, tracked []MediaInput) []MediaInput {
	if len(tracked) == 0 {
		return dst
	}
	if len(dst) == 0 {
		return append([]MediaInput(nil), tracked...)
	}
	out := make([]MediaInput, len(dst))
	copy(out, dst)
	for i := range out {
		for _, t := range tracked {
			if !mediaMatchesRef(out[i], t) {
				continue
			}
			if out[i].Name == "" && t.Name != "" {
				out[i].Name = t.Name
			}
			if out[i].Detail == "" && t.Detail != "" {
				out[i].Detail = t.Detail
			}
			if out[i].DurationMs == 0 && t.DurationMs > 0 {
				out[i].DurationMs = t.DurationMs
			}
			if out[i].MimeType == "" && t.MimeType != "" {
				out[i].MimeType = t.MimeType
			}
			break
		}
	}
	return out
}

func (s *Service) applyTrackedItemMeta(sessionID, turnID, clientID string, ti *TurnItem) {
	if sessionID == "" || ti == nil {
		return
	}
	s.itemMetaMu.Lock()
	defer s.itemMetaMu.Unlock()
	byItem := s.itemMetaBySess[sessionID]
	if byItem != nil {
		for _, key := range []string{ti.ID, clientID} {
			if key == "" {
				continue
			}
			if meta, ok := byItem[key]; ok {
				if meta.status != "" {
					ti.Status = meta.status
				}
				if meta.phase != "" && ti.Phase == "" {
					ti.Phase = meta.phase
				}
				if len(meta.attachments) > 0 && len(ti.Attachments) == 0 {
					ti.Attachments = append([]string(nil), meta.attachments...)
				}
				if len(meta.media) > 0 {
					ti.Media = mergeTrackedMedia(ti.Media, meta.media)
				}
				if len(meta.skills) > 0 && len(ti.Skills) == 0 {
					ti.Skills = append([]SkillInput(nil), meta.skills...)
				}
				if len(meta.mentions) > 0 && len(ti.Mentions) == 0 {
					ti.Mentions = append([]MentionInput(nil), meta.mentions...)
				}
				if meta.approvalOutcome != "" {
					ti.ApprovalOutcome = meta.approvalOutcome
				}
				if meta.handlerAttribution != "" {
					ti.HandlerAttribution = meta.handlerAttribution
				}
				if meta.compactedFromTokens > 0 && ti.CompactedFromTokens <= 0 {
					ti.CompactedFromTokens = meta.compactedFromTokens
				}
				if meta.compactedToTokens > 0 && ti.CompactedToTokens <= 0 {
					ti.CompactedToTokens = meta.compactedToTokens
				}
				if meta.durationMs > 0 && ti.DurationMs <= 0 {
					ti.DurationMs = meta.durationMs
				}
			}
		}
	}
	if ti.Kind == "user" && ti.Phase == "" {
		trimmed := strings.TrimSpace(ti.Text)
		for _, m := range s.steeredMarkers[sessionID] {
			promptMatch := trimmed != "" && strings.TrimSpace(m.prompt) == trimmed
			mediaOnlyMatch := trimmed == "" && strings.TrimSpace(m.prompt) == "" && len(m.media) > 0 && len(ti.Media) > 0 && mediaSliceHasOverlap(m.media, ti.Media)
			if (clientID != "" && m.clientID == clientID) ||
				(turnID != "" && m.turnID == turnID && (promptMatch || mediaOnlyMatch)) {
				ti.Phase = "steer"
				if len(m.attachments) > 0 && len(ti.Attachments) == 0 {
					ti.Attachments = append([]string(nil), m.attachments...)
				}
				if len(m.media) > 0 {
					ti.Media = mergeTrackedMedia(ti.Media, m.media)
				}
				if len(m.skills) > 0 && len(ti.Skills) == 0 {
					ti.Skills = append([]SkillInput(nil), m.skills...)
				}
				if len(m.mentions) > 0 && len(ti.Mentions) == 0 {
					ti.Mentions = append([]MentionInput(nil), m.mentions...)
				}
				break
			}
		}
	}
}

func (s *Service) clearSessionRuntimeMeta(sessionID string) {
	if sessionID == "" {
		return
	}
	s.clearSubagentRuntimeForSession(sessionID)
	s.tokenMu.Lock()
	delete(s.tokenUsageBySession, sessionID)
	delete(s.preCompactTokensBySession, sessionID)
	s.tokenMu.Unlock()

	s.itemMetaMu.Lock()
	delete(s.itemMetaBySess, sessionID)
	delete(s.pendingCompactToItemBySess, sessionID)
	delete(s.injectedDevItemsBySess, sessionID)
	delete(s.awaitingContextRestore, sessionID)
	delete(s.steeredMarkers, sessionID)
	delete(s.answeredInputsBySess, sessionID)
	s.itemMetaMu.Unlock()
}

func userMessageClientID(raw protocol.ThreadItem) string {
	u, ok := raw.(*protocol.UserMessageThreadItem)
	if !ok || u == nil || u.ClientID == nil {
		return ""
	}
	return *u.ClientID
}

func (s *Service) isSteeredClientID(sessionID, clientID string) bool {
	if sessionID == "" || clientID == "" {
		return false
	}
	s.itemMetaMu.Lock()
	defer s.itemMetaMu.Unlock()
	for _, m := range s.steeredMarkers[sessionID] {
		if m.clientID == clientID {
			return true
		}
	}
	return false
}

func (s *Service) overlayHydratedTurnMeta(sessionID string, rawTurns []protocol.Turn, turns []HydrateTurn) {
	if sessionID == "" || len(turns) == 0 {
		return
	}
	clientIDByItemID := make(map[string]string)
	for _, rt := range rawTurns {
		for _, w := range rt.Items {
			if cid := userMessageClientID(w.Value); cid != "" {
				if id := threadItemID(w.Value); id != "" {
					clientIDByItemID[id] = cid
				}
			}
		}
	}
	for i := range turns {
		turnID := turns[i].TurnID
		for j := range turns[i].Items {
			item := &turns[i].Items[j]
			s.applyTrackedItemMeta(sessionID, turnID, clientIDByItemID[item.ID], item)
			if item.Kind == "compaction" && s.isCompactionItemRunning(sessionID, turnID, item.ID) {
				item.Status = "running"
			}
		}
	}
}

func parseMcpElicitationFields(mode protocol.McpServerElicitationMode, std *protocol.McpElicitationSchema, openAIRaw json.RawMessage) []ElicitationField {
	var (
		props        map[string]any
		requiredList []string
		orderedKeys  []string
	)

	if std != nil && len(std.Properties) > 0 {
		props = std.Properties
		requiredList = append([]string(nil), std.Required...)
	} else if trimmed := bytes.TrimSpace(openAIRaw); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		var root map[string]any
		if err := dec.Decode(&root); err != nil {
			return nil
		}
		if rawProps, ok := root["properties"].(map[string]any); ok {
			props = rawProps
		}
		requiredList = schemaStringSlice(root["required"])
		orderedKeys = orderedObjectKeysFromRaw(trimmed, "properties")
	}
	if len(props) == 0 {
		return nil
	}

	reqSet := make(map[string]bool, len(requiredList))
	for _, k := range requiredList {
		reqSet[k] = true
	}

	seen := make(map[string]bool, len(props))
	if len(orderedKeys) == 0 {
		for _, k := range requiredList {
			if _, ok := props[k]; ok && !seen[k] {
				seen[k] = true
				orderedKeys = append(orderedKeys, k)
			}
		}
	} else {
		validOrder := make([]string, 0, len(orderedKeys))
		for _, k := range orderedKeys {
			if _, ok := props[k]; ok && !seen[k] {
				seen[k] = true
				validOrder = append(validOrder, k)
			}
		}
		orderedKeys = validOrder
	}
	if len(orderedKeys) < len(props) {
		rest := make([]string, 0, len(props)-len(orderedKeys))
		for k := range props {
			if !seen[k] {
				rest = append(rest, k)
			}
		}
		sort.Strings(rest)
		orderedKeys = append(orderedKeys, rest...)
	}

	_ = mode
	fields := make([]ElicitationField, 0, len(orderedKeys))
	for _, name := range orderedKeys {
		f, ok := parseMcpPropertyField(name, reqSet[name], props[name])
		if ok {
			fields = append(fields, f)
		}
	}
	return fields
}

func parseMcpPropertyField(name string, required bool, raw any) (ElicitationField, bool) {
	prop, ok := raw.(map[string]any)
	if !ok || prop == nil {
		return ElicitationField{}, false
	}

	fieldType := extractSchemaType(prop["type"])
	title, _ := schemaString(prop["title"])
	desc, _ := schemaString(prop["description"])
	format, _ := schemaString(prop["format"])
	writeOnly, _ := schemaBool(prop["writeOnly"])

	options := parseSchemaOptions(prop)
	if fieldType == "array" && len(options) == 0 {
		if itemsMap, ok := prop["items"].(map[string]any); ok {
			options = parseSchemaOptions(itemsMap)
		}
	}
	if fieldType == "" {
		if prop["items"] != nil {
			fieldType = "array"
		} else {
			fieldType = "string"
		}
	}

	var defVals []string
	if defRaw, exists := prop["default"]; exists && defRaw != nil {
		if arr, ok := defRaw.([]any); ok {
			for _, el := range arr {
				if s, ok := schemaScalarString(fieldType, el); ok && s != "" {
					defVals = append(defVals, s)
				}
			}
		} else if s, ok := schemaScalarString(fieldType, defRaw); ok {
			defVals = []string{s}
		}
	}

	var minVal, maxVal *float64
	if v, ok := schemaNumber(prop["minimum"]); ok {
		minVal = &v
	}
	if v, ok := schemaNumber(prop["maximum"]); ok {
		maxVal = &v
	}
	var minLen, maxLen *int
	if v, ok := schemaInt(prop["minLength"]); ok {
		minLen = &v
	}
	if v, ok := schemaInt(prop["maxLength"]); ok {
		maxLen = &v
	}
	var minItems, maxItems *int
	if v, ok := schemaInt(prop["minItems"]); ok {
		minItems = &v
	}
	if v, ok := schemaInt(prop["maxItems"]); ok {
		maxItems = &v
	}

	isSecret := fieldType == "string" && len(options) == 0 &&
		(strings.EqualFold(format, "password") || writeOnly || isSecretElicitationFieldName(name))

	return ElicitationField{
		Name:        name,
		Title:       title,
		Description: desc,
		Type:        fieldType,
		Format:      format,
		Required:    required,
		IsSecret:    isSecret,
		Options:     options,
		Default:     defVals,
		MinValue:    minVal,
		MaxValue:    maxVal,
		MinLength:   minLen,
		MaxLength:   maxLen,
		MinItems:    minItems,
		MaxItems:    maxItems,
	}, true
}

func parseSchemaOptions(m map[string]any) []ElicitationOption {
	if m == nil {
		return nil
	}
	if enumRaw, ok := m["enum"].([]any); ok && len(enumRaw) > 0 {
		enumNames, _ := m["enumNames"].([]any)
		opts := make([]ElicitationOption, 0, len(enumRaw))
		for i, item := range enumRaw {
			val, ok := schemaScalarString("string", item)
			if !ok {
				continue
			}
			label := val
			if i < len(enumNames) {
				if lbl, ok := schemaString(enumNames[i]); ok && strings.TrimSpace(lbl) != "" {
					label = lbl
				}
			}
			opts = append(opts, ElicitationOption{Value: val, Label: label})
		}
		if len(opts) > 0 {
			return opts
		}
	}
	for _, key := range []string{"oneOf", "anyOf"} {
		if list, ok := m[key].([]any); ok && len(list) > 0 {
			opts := make([]ElicitationOption, 0, len(list))
			for _, item := range list {
				obj, ok := item.(map[string]any)
				if !ok {
					continue
				}
				val, ok := schemaScalarString("string", obj["const"])
				if !ok {
					continue
				}
				lbl, _ := schemaString(obj["title"])
				if strings.TrimSpace(lbl) == "" {
					lbl = val
				}
				opts = append(opts, ElicitationOption{Value: val, Label: lbl})
			}
			if len(opts) > 0 {
				return opts
			}
		}
	}
	return nil
}

func extractSchemaType(v any) string {
	if s, ok := schemaString(v); ok {
		return strings.ToLower(strings.TrimSpace(s))
	}
	if arr, ok := v.([]any); ok {
		for _, item := range arr {
			if s, ok := schemaString(item); ok {
				norm := strings.ToLower(strings.TrimSpace(s))
				if norm != "" && norm != "null" {
					return norm
				}
			}
		}
	}
	return ""
}

func isSecretElicitationFieldName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	for _, tok := range []string{"password", "passwd", "secret", "apikey", "api_key", "access_token", "auth_token", "private_key", "bearer_token"} {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return lower == "token" || strings.HasSuffix(lower, "_token")
}

func orderedObjectKeysFromRaw(raw json.RawMessage, targetField string) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil
	}
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			return nil
		}
		key, _ := kTok.(string)
		if key == targetField {
			openTok, err := dec.Token()
			if err != nil || openTok != json.Delim('{') {
				return nil
			}
			var keys []string
			for dec.More() {
				fkTok, err := dec.Token()
				if err != nil {
					return keys
				}
				if fk, ok := fkTok.(string); ok {
					keys = append(keys, fk)
				}
				var discard json.RawMessage
				if err := dec.Decode(&discard); err != nil {
					return keys
				}
			}
			_, _ = dec.Token()
			return keys
		}
		var discard json.RawMessage
		if err := dec.Decode(&discard); err != nil && err != io.EOF {
			return nil
		}
	}
	return nil
}

func schemaString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func schemaBool(v any) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}

func schemaStringSlice(v any) []string {
	switch src := v.(type) {
	case []string:
		return append([]string(nil), src...)
	case []any:
		out := make([]string, 0, len(src))
		for _, item := range src {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func schemaNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return n, true
	case float32:
		f := float64(n)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func schemaInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case uint64:
		return int(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return int(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
		if f, err := n.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return int(f), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func schemaScalarString(fieldType string, v any) (string, bool) {
	switch val := v.(type) {
	case string:
		return val, true
	case bool:
		return strconv.FormatBool(val), true
	case json.Number:
		return val.String(), true
	case float64:
		if fieldType == "integer" && !math.IsNaN(val) && !math.IsInf(val, 0) && val == math.Trunc(val) {
			return strconv.FormatInt(int64(val), 10), true
		}
		return strconv.FormatFloat(val, 'g', -1, 64), true
	case int:
		return strconv.Itoa(val), true
	case int64:
		return strconv.FormatInt(val, 10), true
	default:
		return "", false
	}
}

func coerceMcpElicitationContent(fields []ElicitationField, answers map[string][]string) map[string]any {
	if len(fields) == 0 {
		if len(answers) == 0 {
			return nil
		}
		content := make(map[string]any, len(answers))
		for k, v := range answers {
			if len(v) == 1 {
				content[k] = v[0]
			} else if len(v) > 1 {
				content[k] = append([]string(nil), v...)
			}
		}
		return content
	}

	content := make(map[string]any, len(fields))
	handled := make(map[string]bool, len(fields))
	for _, f := range fields {
		handled[f.Name] = true
		vals, hasKey := answers[f.Name]
		switch f.Type {
		case "boolean":
			effective := vals
			if !hasKey && len(f.Default) > 0 {
				effective = f.Default
			}
			if len(effective) == 0 {
				if f.Required {
					content[f.Name] = false
				}
				continue
			}
			s := strings.TrimSpace(effective[0])
			content[f.Name] = strings.EqualFold(s, "true") || s == "1"
		case "integer":
			raw := ""
			if len(vals) > 0 {
				raw = strings.TrimSpace(vals[0])
			} else if !hasKey && len(f.Default) > 0 {
				raw = strings.TrimSpace(f.Default[0])
			}
			if raw == "" {
				continue
			}
			if iv, err := strconv.ParseInt(raw, 10, 64); err == nil {
				content[f.Name] = iv
			} else if fv, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(fv) && !math.IsInf(fv, 0) && fv == math.Trunc(fv) {
				content[f.Name] = int64(fv)
			}
		case "number":
			raw := ""
			if len(vals) > 0 {
				raw = strings.TrimSpace(vals[0])
			} else if !hasKey && len(f.Default) > 0 {
				raw = strings.TrimSpace(f.Default[0])
			}
			if raw == "" {
				continue
			}
			if fv, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(fv) && !math.IsInf(fv, 0) {
				content[f.Name] = fv
			}
		case "array":
			src := vals
			if !hasKey && len(f.Default) > 0 {
				src = f.Default
			}
			var items []string
			if len(f.Options) == 0 && len(src) == 1 && strings.Contains(src[0], ",") {
				for _, part := range strings.Split(src[0], ",") {
					if trimmed := strings.TrimSpace(part); trimmed != "" {
						items = append(items, trimmed)
					}
				}
			} else {
				for _, s := range src {
					if strings.TrimSpace(s) != "" {
						items = append(items, s)
					}
				}
			}
			if len(items) > 0 {
				content[f.Name] = items
			} else if f.Required {
				content[f.Name] = []string{}
			}
		default:
			raw := ""
			if len(vals) > 0 {
				raw = vals[0]
				if !f.IsSecret {
					raw = strings.TrimSpace(raw)
				}
			} else if !hasKey && len(f.Default) > 0 {
				raw = f.Default[0]
			}
			if raw == "" && !f.Required {
				continue
			}
			content[f.Name] = raw
		}
	}
	for k, v := range answers {
		if handled[k] {
			continue
		}
		if len(v) == 1 {
			content[k] = v[0]
		} else if len(v) > 1 {
			content[k] = append([]string(nil), v...)
		}
	}
	return content
}
