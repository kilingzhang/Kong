//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

func (s *Server) buildAttachedWorkspaceHooks() agentsvc.AttachedWorkspaceHooks {
	return agentsvc.AttachedWorkspaceHooks{
		TakeBack: s.takeBackFolder,
		TurnEnded: func(sessionID string) {
			if client := s.transports.wsfsMounts.clientForSession(sessionID); client != nil {
				client.RenewSoon()
			}
		},
		MountPath:   s.borrowedFolderPath,
		Borrow:      s.borrowFolder,
		FolderThere: s.folderThere,
		GiveBack:    func(sessionID string) { s.transports.wsfsMounts.unmountBySession(sessionID) },
		ProjectOn:   s.projectOnPeer,
		Checkout:    s.checkoutOn,
		Files:       s.filesOn,
		NewWorktree: s.newWorktreeOn,
		CheckLoan:   s.checkLoan,
		ProjectSetup: func(ctx context.Context, sessionID, engine string) (kongproto.ProjectSetup, error) {
			var out kongproto.ProjectSetup
			mountRoot, client, err := s.runnerWorkspace(sessionID)
			if err != nil {
				return out, err
			}
			err = client.Call(ctx, "workspace.setup", func(auth kongproto.WSFSAuth, writeSeq uint64) any {
				return kongproto.ProjectSetupInput{WSFSAuth: auth, Engine: engine, MinWriteSeq: writeSeq, MountRoot: mountRoot}
			}, &out)
			return out, err
		},
		ProjectHook: func(ctx context.Context, sessionID string, in kongproto.ProjectHookInput) (kongproto.ProjectHookOutput, error) {
			var out kongproto.ProjectHookOutput
			mountRoot, client, err := s.runnerWorkspace(sessionID)
			if err != nil {
				return out, err
			}
			if err := client.Call(ctx, "workspace.hook", func(auth kongproto.WSFSAuth, writeSeq uint64) any {
				in.WSFSAuth, in.MinWriteSeq, in.MountRoot = auth, writeSeq, mountRoot
				return in
			}, &out); err != nil {
				return out, err
			}
			client.CommandChanged(out.ChangedPaths, out.WorkspaceGen)
			return out, nil
		},
	}
}

// runnerWorkspace is the folder of another computer that a session here works
// in: where it is mounted, and the client that reaches that computer.
func (s *Server) runnerWorkspace(sessionID string) (mountRoot string, client *wsfsclient.Client, err error) {
	if s.agent == nil {
		return "", nil, fmt.Errorf("agent service unavailable")
	}
	sess, _, ok := s.agent.FindSessionAny(sessionID)
	if !ok || !sess.BorrowsProject() || sess.AttachedWorkspace == nil || sess.AttachedWorkspace.Attachment == nil {
		return "", nil, fmt.Errorf("session %q does not work in a folder of another computer", sessionID)
	}
	client = s.runnerWSFSClient(sess.AttachedWorkspace.Attachment.AttachmentID)
	if client == nil {
		return "", nil, fmt.Errorf("the project's folder is not mounted")
	}
	return sess.MountRoot(), client, nil
}

// projectCallError says what an agent has to know when the computer that has
// its project cannot be reached. Its turn goes on meanwhile, so it is the agent
// that waits and tries again. Other errors stay as they are.
func (s *Server) projectCallError(sessionID string, err error) error {
	if wsfsclient.ClassifyError(err) != wsfsclient.ErrorKindLinkDown {
		return err
	}
	sess, _, _ := s.agent.FindSessionAny(sessionID)
	return fmt.Errorf("%s has the project's files and does not answer right now. Kong keeps trying, and the files come back by themselves. "+
		"Wait a little, look at what is there, and try again. Do not make the files anew somewhere else: %w", s.deviceName(sess.ProjectHost), err)
}

func (s *Server) registerAttachedWorkspaceControlHandlers(gw *ctrlmcp.Gateway) {
	if gw == nil {
		return
	}

	_ = gw.SetToolHandler(ctrlmcp.ToolWorkspaceExec, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		mountRoot, client, err := s.runnerWorkspace(caller.SessionID)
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
		if err := s.agent.AllowProjectCall(ctx, caller.SessionID, ctrlmcp.ToolWorkspaceExec, args); err != nil {
			return nil, err
		}
		env, before := s.agent.ProjectCommandSetup(caller.SessionID)
		if env == nil {
			env = req.Env
		} else {
			maps.Copy(env, req.Env)
		}
		var out kongproto.WorkspaceExecOutput
		if err := client.Call(ctx, "workspace.exec", func(auth kongproto.WSFSAuth, writeSeq uint64) any {
			return kongproto.WorkspaceExecInput{
				WSFSAuth:    auth,
				Command:     req.Command,
				Argv:        req.Argv,
				Cwd:         req.Cwd,
				Env:         env,
				Before:      before,
				TimeoutMs:   req.TimeoutMs,
				MaxBytes:    req.MaxBytes,
				MinWriteSeq: writeSeq,
				MountRoot:   mountRoot,
			}
		}, &out); err != nil {
			return nil, s.projectCallError(caller.SessionID, err)
		}
		client.CommandChanged(out.ChangedPaths, out.WorkspaceGen)
		return json.Marshal(out)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolWorkspaceSearch, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		mountRoot, client, err := s.runnerWorkspace(caller.SessionID)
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
		if err := s.agent.AllowProjectCall(ctx, caller.SessionID, ctrlmcp.ToolWorkspaceSearch, args); err != nil {
			return nil, err
		}
		var out kongproto.WorkspaceSearchOutput
		if err := client.Call(ctx, "workspace.search", func(auth kongproto.WSFSAuth, writeSeq uint64) any {
			return kongproto.WorkspaceSearchInput{
				WSFSAuth:    auth,
				Kind:        req.Kind,
				Query:       req.Query,
				RootAlias:   req.RootAlias,
				Path:        req.Path,
				Glob:        req.Glob,
				MaxResults:  req.MaxResults,
				IgnoreCase:  req.IgnoreCase,
				Regex:       req.Regex,
				MinWriteSeq: writeSeq,
				MountRoot:   mountRoot,
			}
		}, &out); err != nil {
			return nil, s.projectCallError(caller.SessionID, err)
		}
		return json.Marshal(out)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolWorkspaceGit, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		mountRoot, client, err := s.runnerWorkspace(caller.SessionID)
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
		if err := s.agent.AllowProjectCall(ctx, caller.SessionID, ctrlmcp.ToolWorkspaceGit, args); err != nil {
			return nil, err
		}
		var out kongproto.WorkspaceGitOutput
		if err := client.Call(ctx, "workspace.git", func(auth kongproto.WSFSAuth, writeSeq uint64) any {
			return kongproto.WorkspaceGitInput{
				WSFSAuth:    auth,
				Action:      req.Action,
				BaseRef:     req.BaseRef,
				File:        req.File,
				Paths:       req.Paths,
				Message:     req.Message,
				Branch:      req.Branch,
				Create:      req.Create,
				Limit:       req.Limit,
				MinWriteSeq: writeSeq,
				MountRoot:   mountRoot,
			}
		}, &out); err != nil {
			return nil, s.projectCallError(caller.SessionID, err)
		}
		client.CommandChanged(out.ChangedPaths, out.WorkspaceGen)
		return json.Marshal(out)
	})

	gw.SetToolPaths(s.agent)
	gw.SetAttachedCapabilityForwarder(func(ctx context.Context, caller ctrlmcp.CallerIdentity, name string, args json.RawMessage) (json.RawMessage, error) {
		mountRoot, client, err := s.runnerWorkspace(caller.SessionID)
		if err != nil {
			return nil, err
		}
		domain, action, _ := strings.Cut(name, "_")
		var res json.RawMessage
		if err := client.Call(ctx, "workspace.capability", func(auth kongproto.WSFSAuth, writeSeq uint64) any {
			return kongproto.WorkspaceCapabilityInput{
				WSFSAuth:    auth,
				Name:        name,
				Domain:      domain,
				Action:      action,
				Args:        args,
				MinWriteSeq: writeSeq,
				MountRoot:   mountRoot,
			}
		}, &res); err != nil {
			return nil, s.projectCallError(caller.SessionID, err)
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
