//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

func (d *Driver) requestDecisionForThread(ctx context.Context, threadID string, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
	sess, _ := d.resolveSessionByThreadID(threadID)
	if sess == nil || sess.onApproval == nil {
		return agentproto.RequestDecision{Action: "decline"}, nil
	}
	return sess.onApproval(ctx, req)
}

func (d *Driver) buildApprovalHandlers(acceptLegacy bool) protocol.ApprovalHandlers {
	h := protocol.ApprovalHandlers{
		OnCommandExecutionRequestApproval: d.handleCommandApproval,
		OnFileChangeRequestApproval:       d.handleFileChangeApproval,
		OnPermissionsRequestApproval:      d.handlePermissionsApproval,
		OnToolRequestUserInput:            d.handleUserInputRequest,
		OnMcpServerElicitationRequest:     d.handleMcpElicitation,
		OnDynamicToolCall:                 d.handleDynamicToolCall,
		OnChatgptAuthTokensRefresh:        d.handleChatgptAuthTokensRefresh,
	}
	if acceptLegacy {
		h.OnExecCommandApproval = d.handleLegacyExecCommandApproval
		h.OnApplyPatchApproval = d.handleLegacyApplyPatchApproval
	}
	return h
}

func (d *Driver) handleCommandApproval(ctx context.Context, params protocol.CommandExecutionRequestApprovalParams) (protocol.CommandExecutionRequestApprovalResponse, error) {
	declined := protocol.CommandExecutionRequestApprovalResponse{
		Decision: protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionDecline},
	}
	if d.svc == nil {
		cmd := agentproto.UnwrapShellCommand(derefStr(params.Command))
		cwd := derefStr(params.Cwd)
		req := agentsvc.ApprovalRequest{
			RequestID:      derefStr(params.ApprovalID),
			TurnID:         params.TurnID,
			ItemID:         params.ItemID,
			Kind:           agentproto.PendingRequestCommandExecution,
			Command:        cmd,
			Cwd:            cwd,
			DecisionReason: derefStr(params.Reason),
			PushHooks:      agentsvc.DetectGitPushRepoHooks(cwd, cmd),
		}
		if req.RequestID == "" {
			req.RequestID = params.ItemID
		}
		dec, err := d.requestDecisionForThread(ctx, params.ThreadID, req)
		if err != nil {
			return protocol.CommandExecutionRequestApprovalResponse{
				Decision: protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionCancel},
			}, nil
		}
		mapped, _, mapErr := mapCommandExecutionDecision(dec, params.Kind, nil, nil)
		if mapErr != nil {
			return declined, nil
		}
		return protocol.CommandExecutionRequestApprovalResponse{Decision: mapped}, nil
	}

	sess, _, subagent, ok := d.svc.ResolveApprovalOwnerByThreadID(params.ThreadID)
	if !ok {
		return declined, nil
	}
	cmd := agentproto.UnwrapShellCommand(derefStr(params.Command))
	cwd := derefStr(params.Cwd)
	reason := derefStr(params.Reason)
	turnID := d.svc.ResolveTurnIDForThread(sess, params.ThreadID, params.TurnID)
	var execAmendment []string
	var netAmendment *agentproto.NetworkPolicyRule
	if params.Kind != protocol.CommandExecutionApprovalKindHumanCommand {
		if params.ProposedExecpolicyAmendment != nil {
			execAmendment = append([]string(nil), (*params.ProposedExecpolicyAmendment)...)
		}
		if params.ProposedNetworkPolicyAmendments != nil && len(*params.ProposedNetworkPolicyAmendments) > 0 {
			first := (*params.ProposedNetworkPolicyAmendments)[0]
			netAmendment = &agentproto.NetworkPolicyRule{
				Action: string(first.Action),
				Host:   first.Host,
			}
		}
	}

	pushHooks := agentsvc.DetectGitPushRepoHooks(cwd, cmd)
	if dec, aErr := d.svc.EvaluateSchedulerApproval(ctx, sess, agentsvc.ApprovalRequest{
		RequestID:      derefStr(params.ApprovalID),
		TurnID:         turnID,
		ItemID:         params.ItemID,
		Kind:           agentproto.PendingRequestCommandExecution,
		Command:        cmd,
		Cwd:            cwd,
		DecisionReason: reason,
		PushHooks:      pushHooks,
	}); aErr == nil && dec.Action != agentsvc.ApprovalPassThrough {
		if dec.Action == agentsvc.ApprovalDeny {
			d.svc.RecordItemApproval(agentsvc.FirstNonEmptyTrimmed(subagentSessionID(subagent), sess.ID), params.ItemID, "declined", dec.HandledBy)
			return declined, nil
		}
		if dec.Action == agentsvc.ApprovalAllow {
			d.svc.RecordItemApproval(agentsvc.FirstNonEmptyTrimmed(subagentSessionID(subagent), sess.ID), params.ItemID, "accepted", dec.HandledBy)
			return protocol.CommandExecutionRequestApprovalResponse{
				Decision: protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionAccept},
			}, nil
		}
	}

	req := agentproto.PendingRequest{
		Kind:                   agentproto.PendingRequestCommandExecution,
		SessionID:              sess.ID,
		ThreadID:               params.ThreadID,
		TurnID:                 turnID,
		ItemID:                 params.ItemID,
		Command:                cmd,
		Cwd:                    cwd,
		Reason:                 reason,
		PushHooks:              pushHooks,
		AllowSessionScope:      params.Kind != protocol.CommandExecutionApprovalKindHumanCommand,
		ExecpolicyAmendment:    execAmendment,
		NetworkPolicyAmendment: netAmendment,
	}
	if params.NetworkApprovalContext != nil {
		req.NetworkHost = params.NetworkApprovalContext.Host
		req.NetworkProtocol = string(params.NetworkApprovalContext.Protocol)
	}
	agentsvc.ApplySubagentAttribution(&req, subagent)

	cancelled := protocol.CommandExecutionRequestApprovalResponse{
		Decision: protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionCancel},
	}
	resp, err := d.svc.WaitPendingRequest(ctx, req, cancelled, func(decision agentproto.RequestDecision) (any, string, error) {
		mapped, outcome, mapErr := mapCommandExecutionDecision(decision, params.Kind, execAmendment, netAmendment)
		if mapErr != nil {
			return nil, "", mapErr
		}
		return protocol.CommandExecutionRequestApprovalResponse{Decision: mapped}, outcome, nil
	})
	if err != nil {
		return cancelled, err
	}
	typed, _ := resp.(protocol.CommandExecutionRequestApprovalResponse)
	return typed, nil
}

func (d *Driver) handleFileChangeApproval(ctx context.Context, params protocol.FileChangeRequestApprovalParams) (protocol.FileChangeRequestApprovalResponse, error) {
	declined := protocol.FileChangeRequestApprovalResponse{Decision: protocol.FileChangeApprovalDecisionDecline}
	if d.svc == nil {
		req := agentsvc.ApprovalRequest{
			TurnID:         params.TurnID,
			ItemID:         params.ItemID,
			Kind:           agentproto.PendingRequestFileChange,
			DecisionReason: derefStr(params.Reason),
		}
		dec, err := d.requestDecisionForThread(ctx, params.ThreadID, req)
		if err != nil {
			return protocol.FileChangeRequestApprovalResponse{Decision: protocol.FileChangeApprovalDecisionCancel}, nil
		}
		mapped, _, mapErr := mapFileChangeDecision(dec)
		if mapErr != nil {
			return declined, nil
		}
		return protocol.FileChangeRequestApprovalResponse{Decision: mapped}, nil
	}

	sess, _, subagent, ok := d.svc.ResolveApprovalOwnerByThreadID(params.ThreadID)
	if !ok {
		return declined, nil
	}
	reason := derefStr(params.Reason)
	turnID := d.svc.ResolveTurnIDForThread(sess, params.ThreadID, params.TurnID)

	var liveChanges []agentproto.FileChangeMeta
	if sObj := d.resolveSessionByIDOrThread(sess.ID, params.ThreadID); sObj != nil {
		liveChanges = sObj.lookupFileChanges(turnID, params.ItemID)
	}
	if len(liveChanges) == 0 {
		liveChanges = d.svc.LookupLiveFileChanges(sess.ID, turnID, params.ItemID)
	}
	var summaries []agentproto.FileChangeSummary
	for _, ch := range liveChanges {
		summaries = append(summaries, agentproto.FileChangeSummary{
			Path:      ch.Path,
			Kind:      ch.Kind,
			MovePath:  ch.MovePath,
			Additions: ch.Additions,
			Deletions: ch.Deletions,
			Diff:      ch.Diff,
		})
	}

	if dec, aErr := d.svc.EvaluateSchedulerApproval(ctx, sess, agentsvc.ApprovalRequest{
		TurnID:         turnID,
		ItemID:         params.ItemID,
		Kind:           agentproto.PendingRequestFileChange,
		Changes:        liveChanges,
		DecisionReason: reason,
	}); aErr == nil && dec.Action != agentsvc.ApprovalPassThrough {
		if dec.Action == agentsvc.ApprovalDeny {
			d.svc.RecordItemApproval(agentsvc.FirstNonEmptyTrimmed(subagentSessionID(subagent), sess.ID), params.ItemID, "declined", dec.HandledBy)
			return declined, nil
		}
		if dec.Action == agentsvc.ApprovalAllow {
			d.svc.RecordItemApproval(agentsvc.FirstNonEmptyTrimmed(subagentSessionID(subagent), sess.ID), params.ItemID, "accepted", dec.HandledBy)
			return protocol.FileChangeRequestApprovalResponse{Decision: protocol.FileChangeApprovalDecisionAccept}, nil
		}
	}

	req := agentproto.PendingRequest{
		Kind:              agentproto.PendingRequestFileChange,
		SessionID:         sess.ID,
		ThreadID:          params.ThreadID,
		TurnID:            turnID,
		ItemID:            params.ItemID,
		GrantRoot:         derefStr(params.GrantRoot),
		Reason:            reason,
		Changes:           summaries,
		AllowSessionScope: true,
	}
	agentsvc.ApplySubagentAttribution(&req, subagent)

	cancelled := protocol.FileChangeRequestApprovalResponse{Decision: protocol.FileChangeApprovalDecisionCancel}
	resp, err := d.svc.WaitPendingRequest(ctx, req, cancelled, func(decision agentproto.RequestDecision) (any, string, error) {
		mapped, outcome, mapErr := mapFileChangeDecision(decision)
		if mapErr != nil {
			return nil, "", mapErr
		}
		return protocol.FileChangeRequestApprovalResponse{Decision: mapped}, outcome, nil
	})
	if err != nil {
		return cancelled, err
	}
	typed, _ := resp.(protocol.FileChangeRequestApprovalResponse)
	return typed, nil
}

func (d *Driver) handleUserInputRequest(ctx context.Context, params protocol.ToolRequestUserInputParams) (protocol.ToolRequestUserInputResponse, error) {
	if d.svc != nil {
		return d.handleToolRequestUserInputHost(ctx, params)
	}
	ans := emptyAnswers(params.Questions)
	rawQuestions, _ := json.Marshal(map[string]any{"questions": params.Questions})
	dec, err := d.requestDecisionForThread(ctx, params.ThreadID, agentsvc.ApprovalRequest{
		TurnID:      params.TurnID,
		ItemID:      params.ItemID,
		Kind:        agentproto.PendingRequestUserInput,
		Arguments:   rawQuestions,
		IsUserInput: true,
	})
	if err == nil {
		for k, vals := range dec.Answers {
			ans[k] = protocol.ToolRequestUserInputAnswer{Answers: vals}
		}
	}
	return protocol.ToolRequestUserInputResponse{Answers: ans}, nil
}

func (d *Driver) handleMcpElicitation(ctx context.Context, params protocol.McpServerElicitationRequestParams) (protocol.McpServerElicitationRequestResponse, error) {
	if d.svc != nil {
		return d.handleMcpElicitationHost(ctx, params)
	}
	dec, err := d.requestDecisionForThread(ctx, params.ThreadID, agentsvc.ApprovalRequest{
		TurnID:         derefStr(params.TurnID),
		Kind:           agentproto.PendingRequestMcpElicitation,
		ToolName:       params.ServerName,
		DecisionReason: params.Message,
	})
	if err != nil || strings.EqualFold(dec.Action, "decline") || strings.EqualFold(dec.Action, "deny") {
		return protocol.McpServerElicitationRequestResponse{Action: protocol.McpServerElicitationActionDecline}, nil
	}
	if strings.EqualFold(dec.Action, "cancel") {
		return protocol.McpServerElicitationRequestResponse{Action: protocol.McpServerElicitationActionCancel}, nil
	}
	return protocol.McpServerElicitationRequestResponse{Action: protocol.McpServerElicitationActionAccept}, nil
}

func mapCommandExecutionDecision(
	decision agentproto.RequestDecision,
	kind protocol.CommandExecutionApprovalKind,
	execAmendment []string,
	netAmendment *agentproto.NetworkPolicyRule,
) (protocol.CommandExecutionApprovalDecisionWrapper, string, error) {
	action := strings.TrimSpace(decision.Action)
	if action == "" {
		action = "decline"
	}
	oneTimeOnly := kind == protocol.CommandExecutionApprovalKindHumanCommand
	switch action {
	case "accept", "allow":
		if !oneTimeOnly && strings.EqualFold(strings.TrimSpace(decision.GrantScope), "session") {
			return protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionAcceptForSession}, "acceptedForSession", nil
		}
		return protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionAccept}, "accepted", nil
	case "acceptForSession":
		if oneTimeOnly {
			return protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionAccept}, "accepted", nil
		}
		return protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionAcceptForSession}, "acceptedForSession", nil
	case "acceptWithExecpolicyAmendment":
		if oneTimeOnly {
			return protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionAccept}, "accepted", nil
		}
		if len(execAmendment) > 0 {
			return protocol.CommandExecutionApprovalDecisionWrapper{
				Value: protocol.AcceptWithExecpolicyAmendmentDecision{
					ExecpolicyAmendment: append([]string(nil), execAmendment...),
				},
			}, "acceptedWithRule", nil
		}
		return protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionAcceptForSession}, "acceptedForSession", nil
	case "applyNetworkPolicyAmendment":
		if oneTimeOnly {
			return protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionAccept}, "accepted", nil
		}
		if netAmendment != nil && strings.TrimSpace(netAmendment.Host) != "" {
			ruleAction := protocol.NetworkPolicyRuleAction(netAmendment.Action)
			if ruleAction == "" {
				ruleAction = protocol.NetworkPolicyRuleActionAllow
			}
			return protocol.CommandExecutionApprovalDecisionWrapper{
				Value: protocol.ApplyNetworkPolicyAmendmentDecision{
					NetworkPolicyAmendment: protocol.NetworkPolicyAmendment{
						Action: ruleAction,
						Host:   strings.TrimSpace(netAmendment.Host),
					},
				},
			}, "acceptedWithRule", nil
		}
		return protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionAcceptForSession}, "acceptedForSession", nil
	case "decline", "deny":
		return protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionDecline}, "declined", nil
	case "cancel":
		return protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionCancel}, "cancelled", nil
	default:
		return protocol.CommandExecutionApprovalDecisionWrapper{}, "", errors.New(fmt.Sprintf("invalid command approval action %q", decision.Action))
	}
}

func mapFileChangeDecision(decision agentproto.RequestDecision) (protocol.FileChangeApprovalDecision, string, error) {
	action := strings.TrimSpace(decision.Action)
	if action == "" {
		action = "decline"
	}
	switch action {
	case "accept", "allow":
		if strings.EqualFold(strings.TrimSpace(decision.GrantScope), "session") {
			return protocol.FileChangeApprovalDecisionAcceptForSession, "acceptedForSession", nil
		}
		return protocol.FileChangeApprovalDecisionAccept, "accepted", nil
	case "acceptForSession":
		return protocol.FileChangeApprovalDecisionAcceptForSession, "acceptedForSession", nil
	case "decline", "deny":
		return protocol.FileChangeApprovalDecisionDecline, "declined", nil
	case "cancel":
		return protocol.FileChangeApprovalDecisionCancel, "cancelled", nil
	default:
		return "", "", fmt.Errorf("invalid file change approval action %q", decision.Action)
	}
}

func emptyAnswers(questions []protocol.ToolRequestUserInputQuestion) map[string]protocol.ToolRequestUserInputAnswer {
	out := make(map[string]protocol.ToolRequestUserInputAnswer, len(questions))
	for _, q := range questions {
		out[q.ID] = protocol.ToolRequestUserInputAnswer{Answers: []string{}}
	}
	return out
}

func subagentSessionID(sub *agentproto.Session) string {
	if sub == nil {
		return ""
	}
	return sub.ID
}
