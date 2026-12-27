//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// The server's part of the session directory (docs/specs/chat-home.md 7): the
// user's other computers with their sessions, and the call that has one of
// them run a session tool.

func (s *Server) sessionDirectory() agentsvc.SessionDirectory {
	return agentsvc.SessionDirectory{
		Self:      s.hostID,
		Computers: s.transports.peerHub.sessionComputers,
		Call: func(ctx context.Context, device string, in agentproto.SessionToolInput) (json.RawMessage, error) {
			return s.callSessionTool(ctx, device, "session.tool", in)
		},
		OwnerTool: func(ctx context.Context, device string, in agentproto.SessionToolInput) (json.RawMessage, error) {
			return s.callSessionTool(ctx, device, "session.owner_tool", in)
		},
		OwnerTurn: func(ctx context.Context, device string, in agentproto.OwnerTurnInput) (out agentproto.OwnerTurnOutput, err error) {
			cli, ok := s.peerClientForAttachedHost(device)
			if !ok {
				return out, agentsvc.ErrPeerOffline
			}
			err = cli.Call(ctx, "session.owner_turn", in, &out)
			return out, err
		},
		RoomStart: func(ctx context.Context, device string, in agentproto.RoomMemberStart) (out agentproto.Session, err error) {
			cli, ok := s.peerClientForAttachedHost(device)
			if !ok {
				return out, agentsvc.ErrPeerOffline
			}
			err = cli.Call(ctx, "session.room_start", in, &out)
			return out, err
		},
		RoomState: func(ctx context.Context, device string, in agentproto.RoomChat) (out agentproto.RoomChatState, err error) {
			cli, ok := s.peerClientForAttachedHost(device)
			if !ok {
				return out, agentsvc.ErrPeerOffline
			}
			err = cli.Call(ctx, "session.room_state", in, &out)
			return out, err
		},
		FlowStart: func(ctx context.Context, device string, in agentproto.FlowChatStart) (out agentproto.Session, err error) {
			cli, ok := s.peerClientForAttachedHost(device)
			if !ok {
				return out, agentsvc.ErrPeerOffline
			}
			err = cli.Call(ctx, "session.flow_start", in, &out)
			return out, err
		},
		AgentAPI: func(ctx context.Context, device, method string, in, out any) error {
			cli, ok := s.peerClientForAttachedHost(device)
			if !ok {
				return agentsvc.ErrPeerOffline
			}
			return cli.Call(ctx, method, in, out)
		},
		ScheduledRun: func(ctx context.Context, device string, in agentproto.ScheduledRun) (out agentproto.ScheduledRunStarted, err error) {
			cli, ok := s.peerClientForAttachedHost(device)
			if !ok {
				return out, agentsvc.ErrPeerOffline
			}
			method := "session.scheduled_run"
			if in.Task.Flow != nil {
				method = "session.scheduled_flow" // an older Kong would start a chat
			}
			err = cli.Call(ctx, method, in, &out)
			return out, err
		},
		Device: s.deviceNamed,
		Agents: roomComputers{s},
		ReadFile: func(ctx context.Context, device, path string, offset int64) ([]byte, int64, error) {
			cli, ok := s.peerClientForAttachedHost(device)
			if !ok {
				return nil, 0, agentsvc.ErrPeerOffline
			}
			var out kongrpc.FSReadOutput
			if err := cli.Call(ctx, "fs.read", kongrpc.FSReadInput{Path: path, Offset: offset, Limit: maxFSReadLimit}, &out); err != nil {
				return nil, 0, err
			}
			if out.Encoding != "base64" {
				return []byte(out.Content), out.Size, nil
			}
			data, err := base64.StdEncoding.DecodeString(out.Content)
			return data, out.Size, err
		},
	}
}

// deviceNamed returns the ID of the computer that name means. One that has not
// connected yet keeps its name.
func (s *Server) deviceNamed(name string) string {
	if s.IsLocalNodeID(name) {
		return s.hostID
	}
	if s.transports.peerHub == nil {
		return name
	}
	p := s.transports.peerHub.resolveDirectPeer(name)
	if p == nil {
		return name
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return firstNonEmptyString(p.hostID, name)
}

// sessionComputers lists the user's other computers with their sessions, as
// this server holds them.
func (h *peerHub) sessionComputers() []agentsvc.SessionComputer {
	var out []agentsvc.SessionComputer
	for _, c := range h.otherComputers() {
		out = append(out, agentsvc.SessionComputer{HostID: c.hostID, Name: c.name, Online: c.cli != nil, Sessions: c.sessions, Projects: c.projects})
	}
	return out
}

// callSessionTool has device run a tool for a chat or the user here.
func (s *Server) callSessionTool(ctx context.Context, device, method string, in agentproto.SessionToolInput) (json.RawMessage, error) {
	cli, ok := s.peerClientForAttachedHost(device)
	if !ok {
		return nil, agentsvc.ErrPeerOffline
	}
	var out json.RawMessage
	err := cli.Call(ctx, method, in, &out)
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) && apiErr.Code == kongproto.ErrCodeRefused {
		err = fmt.Errorf("%w: %s", agentsvc.ErrCapabilityDenied, strings.TrimPrefix(apiErr.Message, agentsvc.ErrCapabilityDenied.Error()+": "))
	}
	return out, err
}

type sessionTool func(ctx context.Context, callerSessionID string, args json.RawMessage) (json.RawMessage, error)

// sessionTools are the tools that work on a session, a scheduled task, or a
// Workflow run by its ID. Another computer may have them run here for a session
// or the user there.
func (s *Server) sessionTools() map[string]sessionTool {
	svc := s.agent
	return map[string]sessionTool{
		ctrlmcp.ToolSessionRead: func(ctx context.Context, callerSessionID string, args json.RawMessage) (json.RawMessage, error) {
			res, err := svc.HandleSessionReadMCP(ctx, callerSessionID, args)
			if err != nil {
				return nil, err
			}
			return s.attachUsageLimitsIfRequested(ctx, args, res), nil
		},
		ctrlmcp.ToolSessionSearch:  svc.HandleSessionSearchMCP,
		ctrlmcp.ToolSessionStart:   svc.HandleSessionStartMCP,
		ctrlmcp.ToolSessionSend:    svc.HandleSessionSendMCP,
		ctrlmcp.ToolSessionUpdate:  svc.HandleSessionUpdateMCP,
		ctrlmcp.ToolSessionDelete:  svc.HandleSessionDeleteMCP,
		ctrlmcp.ToolWorktreeStatus: svc.HandleWorktreeStatusMCP,
		ctrlmcp.ToolScheduleList:   svc.HandleListScheduledTasksMCP,
		ctrlmcp.ToolScheduleSave:   svc.HandleScheduleTaskMCP,
		ctrlmcp.ToolScheduleRun:    svc.HandleRunScheduledTaskNowMCP,
		ctrlmcp.ToolScheduleDelete: svc.HandleDeleteScheduledTaskMCP,
		ctrlmcp.ToolFlow:           svc.HandleFlowToolMCP,
	}
}

// runSessionTool runs a session tool for a caller on another computer.
func (s *Server) runSessionTool(ctx context.Context, in agentproto.SessionToolInput) (json.RawMessage, error) {
	tool := s.sessionTools()[in.Tool]
	if tool == nil {
		return nil, kongproto.ErrUnsupportedByPeer(in.Tool)
	}
	ctx = agentsvc.WithCallerElsewhere(ctx, in.Caller)
	if in.Approved {
		ctx = agentsvc.WithPreconfirmedCapability(ctx)
	}
	out, err := tool(ctx, "", in.Args)
	return out, refusedForPeer(err)
}

// runOwnerTool runs a tool of a Bot, a hive, or a Workflow run here for a chat
// of it on another computer.
func (s *Server) runOwnerTool(ctx context.Context, in agentproto.SessionToolInput) (json.RawMessage, error) {
	gw := s.sched.Gateway
	if in.Caller.Session == nil || gw == nil {
		return nil, kongproto.ErrUnsupportedByPeer(in.Tool)
	}
	args, err := s.agent.FetchToolFiles(ctx, in)
	if err != nil {
		return nil, err
	}
	out, err := gw.CallForChatElsewhere(agentsvc.WithCallerElsewhere(ctx, in.Caller), in.Caller.Session, in.Tool, args)
	if ctrlmcp.IsRoomTool(in.Tool) {
		out = s.agent.RoomToolAnswer(in.Caller.Session.ID, out)
	}
	return out, refusedForPeer(err)
}

// refusedForPeer keeps a refusal a refusal on the way to another computer.
func refusedForPeer(err error) error {
	var denied *ctrlmcp.GatewayError
	if errors.Is(err, agentsvc.ErrCapabilityDenied) || errors.Is(err, agentsvc.ErrScheduledTaskPermissionDenied) || errors.As(err, &denied) {
		return kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, err.Error())
	}
	return err
}
