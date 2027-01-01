//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
	"runtime"
	"strings"
	"sync"
)

func mapSessionCapErr(toolName string, err error) error {
	if errors.Is(err, agentsvc.ErrCapabilityDenied) || errors.Is(err, agentsvc.ErrThreadReadDenied) {
		return &ctrlmcp.GatewayError{
			Code:    ctrlmcp.ErrCodeCapabilityDenied,
			Message: err.Error(),
			Tool:    toolName,
		}
	}
	return err
}

func (s *Server) registerSessionCapabilityHandlers() {
	s.registerSessionProposalRPCs()
	if s.sched == nil || s.sched.Gateway == nil || s.agent == nil {
		return
	}
	gw := s.sched.Gateway
	svc := s.agent

	_ = gw.SetToolHandler(ctrlmcp.ToolSessionList, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleSessionListMCP(ctx, caller.SessionID, args)
		return res, mapSessionCapErr(ctrlmcp.ToolSessionList, err)
	})

	for name, run := range s.sessionTools() {
		_ = gw.SetToolHandler(name, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
			res, err := run(ctx, caller.SessionID, args)
			return res, mapSessionCapErr(name, err)
		})
	}

	_ = gw.SetToolHandler(ctrlmcp.ToolSessionTargets, func(ctx context.Context, _ ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		var in struct {
			ProjectRoot string `json:"project_root"`
		}
		if len(args) > 0 {
			_ = json.Unmarshal(args, &in)
		}
		return s.handleSessionTargetsCapability(ctx, strings.TrimSpace(in.ProjectRoot))
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolSessionHandoff, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleSessionHandoffMCP(ctx, caller.SessionID, args)
		return res, mapSessionCapErr(ctrlmcp.ToolSessionHandoff, err)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolTask, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleIssueToolMCP(ctx, caller.SessionID, args)
		return res, mapSessionCapErr(ctrlmcp.ToolTask, err)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolFlow, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleFlowToolMCP(ctx, caller.SessionID, args)
		return res, mapSessionCapErr(ctrlmcp.ToolFlow, err)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolRemoteExec, s.handleRemoteExecCapability)
	_ = gw.SetToolHandler(ctrlmcp.ToolRemoteControl, s.newRemoteControlTool(svc).handle)
	gw.SetBotToolCheck(svc.CheckBotTool)
	gw.SetOwnerForwarder(svc.CallOwnerTool)
	s.registerKongAPITool(gw, svc)
	s.registerAttachedWorkspaceControlHandlers(gw)
}

type sessionTargetInfo struct {
	ServerID                  string                    `json:"server_id"`
	Label                     string                    `json:"label"`
	Local                     bool                      `json:"local"`
	Online                    bool                      `json:"online"`
	OS                        string                    `json:"os,omitempty"`
	Arch                      string                    `json:"arch,omitempty"`
	Hardware                  *kongproto.DeviceHardware `json:"hardware,omitempty"`
	Labels                    []string                  `json:"labels,omitempty"`
	ActiveTurns               int                       `json:"active_turns"`
	AvailableMemoryBytes      uint64                    `json:"available_memory_bytes,omitempty"`
	FreeDiskBytes             uint64                    `json:"free_disk_bytes,omitempty"`
	ProjectAccessible         *bool                     `json:"project_accessible,omitempty"`
	SupportsAttachedWorkspace bool                      `json:"supports_attached_workspace"`
	AttachedWorkspaceStatus   string                    `json:"attached_workspace_status,omitempty"`
	// Agents are the agents installed there, as the device says itself.
	Agents []computerAgent `json:"agents,omitempty"`
}

func (s *Server) handleSessionTargetsCapability(ctx context.Context, projectRoot string) (json.RawMessage, error) {
	s.mu.Lock()
	hostID := s.hostID
	hostLabel := s.currentHostLabelLocked()
	localCard := s.currentNodeCardLocked()
	s.mu.Unlock()

	resources := s.localDeviceResources()
	var accessible *bool
	if projectRoot != "" {
		ok := folderOpens(projectRoot)
		accessible = &ok
		if ok {
			resources.FreeDiskBytes = deviceFreeDisk(projectRoot)
		}
	}

	localOS := runtime.GOOS
	localArch := runtime.GOARCH
	if localCard.Capabilities.OS != "" {
		localOS = localCard.Capabilities.OS
	}
	if localCard.Capabilities.Arch != "" {
		localArch = localCard.Capabilities.Arch
	}

	targets := []sessionTargetInfo{{
		ServerID:                  hostID,
		Label:                     hostLabel,
		Local:                     true,
		Online:                    true,
		OS:                        localOS,
		Arch:                      localArch,
		Hardware:                  localCard.Hardware,
		Labels:                    localCard.Labels,
		ActiveTurns:               resources.ActiveTurns,
		AvailableMemoryBytes:      resources.AvailableMemoryBytes,
		FreeDiskBytes:             resources.FreeDiskBytes,
		ProjectAccessible:         accessible,
		SupportsAttachedWorkspace: localCard.Capabilities.SupportsAttachedWorkspace,
		AttachedWorkspaceStatus:   localCard.Capabilities.AttachedWorkspaceStatus,
	}}

	if s.transports.peerHub != nil {
		for _, peer := range s.transports.peerHub.MeshNodesForBootstrap(true, nil, true) {
			peerID := strings.TrimSpace(peer.HostID)
			if peerID == "" {
				peerID = strings.TrimSpace(peer.ID)
			}
			if peerID == "" || peerID == targets[0].ServerID || peer.IsLocalMachine {
				continue
			}
			info := sessionTargetInfo{
				ServerID: peerID,
				Label:    peer.Label,
				Local:    false,
				Online:   peer.Online,
			}
			if peer.NodeCard != nil {
				info.OS = peer.NodeCard.Capabilities.OS
				info.Arch = peer.NodeCard.Capabilities.Arch
				info.Hardware = peer.NodeCard.Hardware
				info.Labels = peer.NodeCard.Labels
				info.SupportsAttachedWorkspace = peer.NodeCard.Capabilities.SupportsAttachedWorkspace
				info.AttachedWorkspaceStatus = peer.NodeCard.Capabilities.AttachedWorkspaceStatus
			} else if peer.Capabilities != nil {
				info.OS = peer.Capabilities.OS
				info.Arch = peer.Capabilities.Arch
				info.SupportsAttachedWorkspace = peer.Capabilities.SupportsAttachedWorkspace
				info.AttachedWorkspaceStatus = peer.Capabilities.AttachedWorkspaceStatus
			}
			targets = append(targets, info)
		}
	}

	computers := roomComputers{s}
	var asks sync.WaitGroup
	for i := range targets {
		if t := &targets[i]; t.Online {
			asks.Go(func() { t.Agents = computers.listAgents(ctx, t.ServerID) })
		}
	}
	asks.Wait()

	return json.Marshal(map[string]any{
		"targets": targets,
	})
}

func (s *Server) attachUsageLimitsIfRequested(ctx context.Context, rawArgs, rawResp json.RawMessage) json.RawMessage {
	if s.usage == nil || len(rawArgs) == 0 || len(rawResp) == 0 {
		return rawResp
	}
	var in struct {
		View          string `json:"view"`
		IncludeLimits bool   `json:"include_limits"`
	}
	if json.Unmarshal(rawArgs, &in) != nil || !in.IncludeLimits || !strings.EqualFold(strings.TrimSpace(in.View), "summary") {
		return rawResp
	}
	var payload map[string]any
	if json.Unmarshal(rawResp, &payload) != nil || payload == nil {
		return rawResp
	}
	payload["account_limits"] = s.usage.Limits(ctx, false)
	enriched, err := json.Marshal(payload)
	if err != nil {
		return rawResp
	}
	return enriched
}

func (s *Server) registerSessionProposalRPCs() {
	s.RegisterMethod("agent.session.start_proposal", func(ctx context.Context, principal kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(principal) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Starting a session proposal requires authentication.")
		}
		if s.agent == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 503, "Agent service is unavailable.")
		}
		var in struct {
			ProposalID string                            `json:"proposal_id"`
			Choice     *agentproto.SessionProposalChoice `json:"choice"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ProposalID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "proposal_id is required")
		}
		if in.Choice != nil && strings.TrimSpace(in.Choice.Agent) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "choice needs an agent")
		}
		meta, sess, err := s.agent.StartSessionProposal(ctx, in.ProposalID, in.Choice)
		if err != nil {
			if errors.Is(err, agentsvc.ErrSessionProposalNotFound) {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
			}
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return map[string]any{
			"proposal": meta,
			"session":  sess,
		}, nil
	})

	s.RegisterMethod("agent.session.dismiss_proposal", func(_ context.Context, principal kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(principal) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Dismissing a session proposal requires authentication.")
		}
		if s.agent == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 503, "Agent service is unavailable.")
		}
		var in struct {
			ProposalID string `json:"proposal_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ProposalID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "proposal_id is required")
		}
		meta, err := s.agent.DismissSessionProposal(in.ProposalID)
		if err != nil {
			if errors.Is(err, agentsvc.ErrSessionProposalNotFound) {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
			}
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return map[string]any{
			"proposal": meta,
		}, nil
	})
}
