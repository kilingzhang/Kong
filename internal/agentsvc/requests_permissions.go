//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"strings"
)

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
