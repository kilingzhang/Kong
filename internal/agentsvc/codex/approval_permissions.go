//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package codex

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

func (d *Driver) handlePermissionsApproval(ctx context.Context, params protocol.PermissionsRequestApprovalParams) (protocol.PermissionsRequestApprovalResponse, error) {
	defaultResp := protocol.PermissionsRequestApprovalResponse{
		Permissions: protocol.GrantedPermissionProfile{},
	}
	if d.svc == nil {
		return defaultResp, nil
	}
	sess, _, subagent, ok := d.svc.ResolveApprovalOwnerByThreadID(params.ThreadID)
	if !ok {
		return defaultResp, nil
	}

	req := agentproto.PendingRequest{
		Kind:              agentproto.PendingRequestPermissions,
		SessionID:         sess.ID,
		ThreadID:          params.ThreadID,
		TurnID:            d.svc.ResolveTurnIDForThread(sess, params.ThreadID, params.TurnID),
		ItemID:            params.ItemID,
		Reason:            derefStr(params.Reason),
		Cwd:               params.Cwd,
		Permissions:       summarizeRequestedPermissions(params.Permissions),
		AllowSessionScope: true,
	}
	agentsvc.ApplySubagentAttribution(&req, subagent)

	if dec, aErr := d.svc.EvaluateSchedulerApproval(ctx, sess, agentsvc.ApprovalRequest{
		TurnID: req.TurnID,
		ItemID: req.ItemID,
		Kind:   agentproto.PendingRequestPermissions,
		Cwd:    req.Cwd,
	}); aErr == nil && dec.Action != agentsvc.ApprovalPassThrough {
		switch dec.Action {
		case agentsvc.ApprovalDeny:
			return defaultResp, nil
		case agentsvc.ApprovalAllow:
			scope := protocol.PermissionGrantScopeTurn
			return protocol.PermissionsRequestApprovalResponse{
				Permissions: cloneGrantedPermissionProfile(params.Permissions),
				Scope:       &scope,
			}, nil
		}
	}

	resp, err := d.svc.WaitPendingRequest(ctx, req, defaultResp, func(decision agentproto.RequestDecision) (any, string, error) {
		return mapPermissionsDecision(decision, params.Permissions)
	})
	if err != nil {
		return defaultResp, err
	}
	typed, _ := resp.(protocol.PermissionsRequestApprovalResponse)
	return typed, nil
}

func (d *Driver) handleLegacyExecCommandApproval(ctx context.Context, params protocol.ExecCommandApprovalParams) (protocol.ExecCommandApprovalResponse, error) {
	defaultResp := protocol.ExecCommandApprovalResponse{
		Decision: protocol.ReviewDecisionWrapper{Value: protocol.ReviewDecisionAbort},
	}
	if d.svc == nil {
		return defaultResp, nil
	}
	sess, _, subagent, ok := d.svc.ResolveApprovalOwnerByThreadID(params.ConversationID)
	if !ok {
		return defaultResp, nil
	}

	req := agentproto.PendingRequest{
		Kind:              agentproto.PendingRequestCommandExecution,
		SessionID:         sess.ID,
		ThreadID:          params.ConversationID,
		TurnID:            d.svc.ResolveTurnIDForThread(sess, params.ConversationID, ""),
		ItemID:            params.CallID,
		Command:           agentsvc.UnwrapShellArgv(params.Command),
		Cwd:               params.Cwd,
		Reason:            derefStr(params.Reason),
		AllowSessionScope: true,
	}
	agentsvc.ApplySubagentAttribution(&req, subagent)

	resp, err := d.svc.WaitPendingRequest(ctx, req, defaultResp, func(decision agentproto.RequestDecision) (any, string, error) {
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

func (d *Driver) handleLegacyApplyPatchApproval(ctx context.Context, params protocol.ApplyPatchApprovalParams) (protocol.ApplyPatchApprovalResponse, error) {
	defaultResp := protocol.ApplyPatchApprovalResponse{
		Decision: protocol.ReviewDecisionWrapper{Value: protocol.ReviewDecisionAbort},
	}
	if d.svc == nil {
		return defaultResp, nil
	}
	sess, _, subagent, ok := d.svc.ResolveApprovalOwnerByThreadID(params.ConversationID)
	if !ok {
		return defaultResp, nil
	}

	req := agentproto.PendingRequest{
		Kind:              agentproto.PendingRequestFileChange,
		SessionID:         sess.ID,
		ThreadID:          params.ConversationID,
		TurnID:            d.svc.ResolveTurnIDForThread(sess, params.ConversationID, ""),
		ItemID:            params.CallID,
		GrantRoot:         derefStr(params.GrantRoot),
		Reason:            derefStr(params.Reason),
		Changes:           convertLegacyFileChanges(params.FileChanges),
		AllowSessionScope: true,
	}
	agentsvc.ApplySubagentAttribution(&req, subagent)

	resp, err := d.svc.WaitPendingRequest(ctx, req, defaultResp, func(decision agentproto.RequestDecision) (any, string, error) {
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

func summarizeRequestedPermissions(profile protocol.RequestPermissionProfile) *agentproto.PermissionSummary {
	summary := &agentproto.PermissionSummary{}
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

func mapPermissionsDecision(decision agentproto.RequestDecision, requested protocol.RequestPermissionProfile) (protocol.PermissionsRequestApprovalResponse, string, error) {
	action := strings.TrimSpace(decision.Action)
	switch action {
	case "decline":
		return protocol.PermissionsRequestApprovalResponse{Permissions: protocol.GrantedPermissionProfile{}}, "declined", nil
	case "cancel":
		return protocol.PermissionsRequestApprovalResponse{Permissions: protocol.GrantedPermissionProfile{}}, "cancelled", nil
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

func mapLegacyReviewDecision(decision agentproto.RequestDecision, req agentproto.PendingRequest) (protocol.ReviewDecisionWrapper, string, error) {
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

func convertLegacyFileChanges(changes map[string]protocol.FileChangeWrapper) []agentproto.FileChangeSummary {
	if len(changes) == 0 {
		return nil
	}
	out := make([]agentproto.FileChangeSummary, 0, len(changes))
	for path, ch := range changes {
		meta := agentproto.FileChangeSummary{Path: path, Kind: "update"}
		switch v := ch.Value.(type) {
		case *protocol.AddFileChange:
			if v != nil {
				meta.Kind = "add"
				meta.Diff, meta.Additions, meta.Deletions, _ = agentsvc.NormalizeFileChangeDiffWithLimit("add", v.Content, true, agentsvc.HydrateBudgetBytes())
			}
		case *protocol.DeleteFileChange:
			if v != nil {
				meta.Kind = "delete"
				meta.Diff, meta.Additions, meta.Deletions, _ = agentsvc.NormalizeFileChangeDiffWithLimit("delete", v.Content, true, agentsvc.HydrateBudgetBytes())
			}
		case *protocol.UpdateFileChange:
			if v != nil {
				meta.Kind = "update"
				meta.MovePath = derefStr(v.MovePath)
				meta.Diff, meta.Additions, meta.Deletions, _ = agentsvc.NormalizeFileChangeDiffWithLimit("update", v.UnifiedDiff, false, agentsvc.HydrateBudgetBytes())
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
