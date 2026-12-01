//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
	"os"
	"runtime"
	"strings"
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

	_ = gw.SetToolHandler(ctrlmcp.ToolSessionSearch, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleSessionSearchMCP(ctx, caller.SessionID, args)
		return res, mapSessionCapErr(ctrlmcp.ToolSessionSearch, err)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolSessionTargets, func(_ context.Context, _ ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		var in struct {
			ProjectRoot string `json:"project_root"`
		}
		if len(args) > 0 {
			_ = json.Unmarshal(args, &in)
		}
		return s.handleSessionTargetsCapability(strings.TrimSpace(in.ProjectRoot))
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolSessionStart, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleSessionStartMCP(ctx, caller.SessionID, args)
		return res, mapSessionCapErr(ctrlmcp.ToolSessionStart, err)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolSessionSend, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleSessionSendMCP(ctx, caller.SessionID, args)
		return res, mapSessionCapErr(ctrlmcp.ToolSessionSend, err)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolSessionHandoff, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleSessionHandoffMCP(ctx, caller.SessionID, args)
		return res, mapSessionCapErr(ctrlmcp.ToolSessionHandoff, err)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolSessionUpdate, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleSessionUpdateMCP(ctx, caller.SessionID, args)
		return res, mapSessionCapErr(ctrlmcp.ToolSessionUpdate, err)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolSessionDelete, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleSessionDeleteMCP(ctx, caller.SessionID, args)
		return res, mapSessionCapErr(ctrlmcp.ToolSessionDelete, err)
	})
}

type sessionTargetInfo struct {
	ServerID          string `json:"server_id"`
	Label             string `json:"label"`
	Local             bool   `json:"local"`
	Online            bool   `json:"online"`
	OS                string `json:"os,omitempty"`
	Arch              string `json:"arch,omitempty"`
	ActiveTurns       int    `json:"active_turns"`
	ProjectAccessible *bool  `json:"project_accessible,omitempty"`
}

func (s *Server) handleSessionTargetsCapability(projectRoot string) (json.RawMessage, error) {
	s.mu.Lock()
	hostID := s.hostID
	hostLabel := s.currentHostLabelLocked()
	s.mu.Unlock()

	activeTurns := 0
	if s.agent != nil {
		activeTurns = s.agent.ActiveTurnCount()
	}
	var accessible *bool
	if projectRoot != "" {
		info, err := os.Stat(projectRoot)
		ok := err == nil && info.IsDir()
		accessible = &ok
	}

	targets := []sessionTargetInfo{{
		ServerID:          hostID,
		Label:             hostLabel,
		Local:             true,
		Online:            true,
		OS:                runtime.GOOS,
		Arch:              runtime.GOARCH,
		ActiveTurns:       activeTurns,
		ProjectAccessible: accessible,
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
			targets = append(targets, sessionTargetInfo{
				ServerID: peerID,
				Label:    peer.Label,
				Local:    false,
				Online:   peer.Online,
			})
		}
	}

	return json.Marshal(map[string]any{
		"targets": targets,
	})
}

func (s *Server) registerSessionProposalRPCs() {
	s.RegisterMethod("agent.session.start_proposal", "Start a pending session proposal card and return the created session.", true, func(ctx context.Context, principal kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(principal) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Starting a session proposal requires authentication.")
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
		meta, sess, err := s.agent.StartSessionProposal(ctx, in.ProposalID)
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

	s.RegisterMethod("agent.session.dismiss_proposal", "Dismiss a pending session proposal card.", true, func(_ context.Context, principal kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(principal) {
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
