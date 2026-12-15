//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
	"kong/internal/wsfs"
)

func (s *Server) buildAttachedWorkspaceHooks() agentsvc.AttachedWorkspaceHooks {
	return agentsvc.AttachedWorkspaceHooks{
		AttachLease: func(_ context.Context, sessionID, runtimeMode, workRoot, repoName string, extraRoots []kongproto.ExtraRoot) (*kongproto.WorkspaceAttachment, error) {
			lease, err := s.SessionWorkspaceLease(wsfs.CreateLeaseOptions{
				HostDeviceKey: s.hostID,
				SessionID:     sessionID,
				RepoName:      repoName,
				RootPath:      workRoot,
				RuntimeMode:   runtimeMode,
				ExtraRoots:    extraRoots,
			})
			if err != nil {
				return nil, err
			}
			return lease.Wire(), nil
		},
		Mount: func(ctx context.Context, att kongproto.WorkspaceAttachment) (string, error) {
			return s.mountRunnerAttachedWorkspace(ctx, att)
		},
		TurnEnded: func(sessionID string) {
			if s.transports.wsfs != nil {
				s.transports.wsfs.store.TurnEnded(sessionID)
			}
		},
		Unmount: func(sessionID string) {
			s.unmountRunnerAttachedWorkspace(sessionID)
		},
		Release: func(attachmentID string) {
			if s.transports.wsfsMounts != nil {
				s.transports.wsfsMounts.releaseUnused(attachmentID)
			}
		},
	}
}

func (s *Server) runnerAttachmentContext(sessionID string) (kongproto.WorkspaceAttachment, string, uint64, error) {
	if s.agent == nil {
		return kongproto.WorkspaceAttachment{}, "", 0, fmt.Errorf("agent service unavailable")
	}
	sess, proj, ok := s.agent.FindSessionAny(sessionID)
	if !ok || !sess.HasAttachedWorkspace() || sess.AttachedWorkspace == nil || sess.AttachedWorkspace.Attachment == nil {
		return kongproto.WorkspaceAttachment{}, "", 0, fmt.Errorf("session %q is not an attached remote workspace", sessionID)
	}
	att := *sess.AttachedWorkspace.Attachment
	mountRoot := firstNonEmptyString(strings.TrimSpace(sess.WorktreePath), strings.TrimSpace(proj.RootPath))
	var minSeq uint64
	if cli := s.runnerWSFSClient(att.AttachmentID); cli != nil {
		minSeq = cli.MaxWriteSeq()
	}
	return att, mountRoot, minSeq, nil
}

func (s *Server) registerAttachedWorkspaceControlHandlers(gw *ctrlmcp.Gateway) {
	if gw == nil {
		return
	}

	_ = gw.SetToolHandler(ctrlmcp.ToolWorkspaceExec, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		att, mountRoot, minSeq, err := s.runnerAttachmentContext(caller.SessionID)
		if err != nil {
			return nil, err
		}
		var req struct {
			Command   string            `json:"command"`
			Argv      []string          `json:"argv"`
			Cwd       string            `json:"cwd"`
			Env       map[string]string `json:"env"`
			TimeoutMs int               `json:"timeout_ms"`
			MaxBytes  int               `json:"max_bytes"`
		}
		if len(args) > 0 && json.Unmarshal(args, &req) != nil {
			return nil, fmt.Errorf("invalid workspace_exec arguments")
		}
		cli, ok := s.peerClientForAttachedHost(att.HostDeviceKey)
		if !ok {
			return nil, fmt.Errorf("workspace host %q is offline", att.HostDeviceKey)
		}
		var out kongproto.WorkspaceExecOutput
		if err := cli.Call(ctx, "workspace.exec", kongproto.WorkspaceExecInput{
			WSFSAuth: kongproto.WSFSAuth{
				AttachmentID:    att.AttachmentID,
				CapabilityToken: att.CapabilityToken,
			},
			Command:     req.Command,
			Argv:        req.Argv,
			Cwd:         req.Cwd,
			Env:         req.Env,
			TimeoutMs:   req.TimeoutMs,
			MaxBytes:    req.MaxBytes,
			MinWriteSeq: minSeq,
			MountRoot:   mountRoot,
		}, &out); err != nil {
			return nil, err
		}
		if vc := s.runnerWSFSClient(att.AttachmentID); vc != nil {
			vc.InvalidatePaths(out.ChangedPaths)
		}
		return json.Marshal(out)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolWorkspaceSearch, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		att, mountRoot, minSeq, err := s.runnerAttachmentContext(caller.SessionID)
		if err != nil {
			return nil, err
		}
		var req struct {
			Kind       string `json:"kind"`
			Query      string `json:"query"`
			RootAlias  string `json:"root_alias"`
			Path       string `json:"path"`
			Glob       string `json:"glob"`
			MaxResults int    `json:"max_results"`
			IgnoreCase bool   `json:"ignore_case"`
			Regex      bool   `json:"regex"`
		}
		if len(args) > 0 && json.Unmarshal(args, &req) != nil {
			return nil, fmt.Errorf("invalid workspace_search arguments")
		}
		cli, ok := s.peerClientForAttachedHost(att.HostDeviceKey)
		if !ok {
			return nil, fmt.Errorf("workspace host %q is offline", att.HostDeviceKey)
		}
		var out kongproto.WorkspaceSearchOutput
		if err := cli.Call(ctx, "workspace.search", kongproto.WorkspaceSearchInput{
			WSFSAuth: kongproto.WSFSAuth{
				AttachmentID:    att.AttachmentID,
				CapabilityToken: att.CapabilityToken,
			},
			Kind:        req.Kind,
			Query:       req.Query,
			RootAlias:   req.RootAlias,
			Path:        req.Path,
			Glob:        req.Glob,
			MaxResults:  req.MaxResults,
			IgnoreCase:  req.IgnoreCase,
			Regex:       req.Regex,
			MinWriteSeq: minSeq,
			MountRoot:   mountRoot,
		}, &out); err != nil {
			return nil, err
		}
		return json.Marshal(out)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolWorkspaceGit, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		att, _, minSeq, err := s.runnerAttachmentContext(caller.SessionID)
		if err != nil {
			return nil, err
		}
		var req struct {
			Action  string   `json:"action"`
			BaseRef string   `json:"base_ref"`
			File    string   `json:"file"`
			Paths   []string `json:"paths"`
			Message string   `json:"message"`
			Branch  string   `json:"branch"`
			Create  bool     `json:"create"`
			Limit   int      `json:"limit"`
		}
		if len(args) > 0 && json.Unmarshal(args, &req) != nil {
			return nil, fmt.Errorf("invalid workspace_git arguments")
		}
		cli, ok := s.peerClientForAttachedHost(att.HostDeviceKey)
		if !ok {
			return nil, fmt.Errorf("workspace host %q is offline", att.HostDeviceKey)
		}
		var out kongproto.WorkspaceGitOutput
		if err := cli.Call(ctx, "workspace.git", kongproto.WorkspaceGitInput{
			WSFSAuth: kongproto.WSFSAuth{
				AttachmentID:    att.AttachmentID,
				CapabilityToken: att.CapabilityToken,
			},
			Action:      req.Action,
			BaseRef:     req.BaseRef,
			File:        req.File,
			Paths:       req.Paths,
			Message:     req.Message,
			Branch:      req.Branch,
			Create:      req.Create,
			Limit:       req.Limit,
			MinWriteSeq: minSeq,
		}, &out); err != nil {
			return nil, err
		}
		if vc := s.runnerWSFSClient(att.AttachmentID); vc != nil {
			vc.InvalidatePaths(out.ChangedPaths)
		}
		return json.Marshal(out)
	})

	gw.SetAttachedCapabilityForwarder(func(ctx context.Context, caller ctrlmcp.CallerIdentity, name string, args json.RawMessage) (json.RawMessage, error) {
		att, _, minSeq, err := s.runnerAttachmentContext(caller.SessionID)
		if err != nil {
			return nil, err
		}
		cli, ok := s.peerClientForAttachedHost(att.HostDeviceKey)
		if !ok {
			return nil, fmt.Errorf("workspace host %q is offline", att.HostDeviceKey)
		}
		domain, action, _ := strings.Cut(name, "_")
		var res json.RawMessage
		if err := cli.Call(ctx, "workspace.capability", kongproto.WorkspaceCapabilityInput{
			WSFSAuth: kongproto.WSFSAuth{
				AttachmentID:    att.AttachmentID,
				CapabilityToken: att.CapabilityToken,
			},
			Name:        name,
			Domain:      domain,
			Action:      action,
			Args:        args,
			MinWriteSeq: minSeq,
		}, &res); err != nil {
			return nil, err
		}
		return res, nil
	})
}

func (s *Server) peerClientForAttachedHost(hostKey string) (interface {
	Call(ctx context.Context, method string, in, out any) error
}, bool) {
	if s.transports.peerHub == nil {
		return nil, false
	}
	return s.transports.peerHub.PeerClient(hostKey)
}
