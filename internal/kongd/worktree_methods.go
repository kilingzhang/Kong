//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/termsvc"
)

type termsvcSetupPTYAdapter struct {
	terms *termsvc.Service

	mu     sync.Mutex
	unsubs map[string]func()
}

func newTermsvcSetupPTYAdapter(terms *termsvc.Service) *termsvcSetupPTYAdapter {
	return &termsvcSetupPTYAdapter{
		terms:  terms,
		unsubs: make(map[string]func()),
	}
}

func (a *termsvcSetupPTYAdapter) CreateAndBind(terminalID, sessionID, cwd, title string, env map[string]string, onOutput func([]byte)) error {
	if a == nil || a.terms == nil {
		return fmt.Errorf("terminal service unavailable")
	}
	var envSlice []string
	if len(env) > 0 {
		keys := make([]string, 0, len(env))
		for k := range env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		envSlice = make([]string, 0, len(keys))
		for _, k := range keys {
			envSlice = append(envSlice, k+"="+env[k])
		}
	}
	_, err := a.terms.Create(kongproto.CreateParams{
		ID:             terminalID,
		AgentSessionID: sessionID,
		Cwd:            cwd,
		Env:            envSlice,
		Cols:           120,
		Rows:           32,
	})
	if err != nil {
		return err
	}
	unsub, err := a.terms.SubscribeRawOutput(terminalID, onOutput)
	if err != nil {
		a.terms.CloseSession(terminalID)
		return err
	}
	a.mu.Lock()
	a.unsubs[terminalID] = unsub
	a.mu.Unlock()
	return nil
}

func (a *termsvcSetupPTYAdapter) Write(terminalID string, data []byte) error {
	if a == nil || a.terms == nil {
		return fmt.Errorf("terminal service unavailable")
	}
	return a.terms.WriteInput(terminalID, data)
}

func (a *termsvcSetupPTYAdapter) DetachOutput(terminalID string) {
	a.mu.Lock()
	unsub := a.unsubs[terminalID]
	delete(a.unsubs, terminalID)
	a.mu.Unlock()
	if unsub != nil {
		unsub()
	}
}

func (a *termsvcSetupPTYAdapter) Close(terminalID string) {
	a.DetachOutput(terminalID)
	if a.terms != nil {
		a.terms.CloseSession(terminalID)
	}
}

func (s *Server) wireWorktreeRuntime() {
	if s.agent == nil {
		return
	}
	if s.terms != nil {
		s.agent.SetWorktreeSetupPTY(newTermsvcSetupPTYAdapter(s.terms))
	}
	s.agent.SetOnWorktreeSetupChanged(func(sessionID string, snap *agentproto.WorktreeSetupSnapshot) {
		s.mu.Lock()
		s.broadcastAllLocked("worktree_setup_changed", map[string]any{
			"session_id": sessionID,
			"snapshot":   snap,
		})
		s.mu.Unlock()
	})
	agentsvc.NewWorktreeCleanupService(s.agent).ScheduleNextCleanup()
}

func (s *Server) dispatchWorktreeAgentMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if s.agent == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "agent service unavailable")
	}
	switch method {
	case "agent.worktree.setup.cancel":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		res, err := s.agent.CancelWorktreeSetup(ctx, in.SessionID)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
		}
		return marshalResp(res)

	case "agent.worktree.setup.work_locally":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.agent.SwitchSetupToLocal(ctx, in.SessionID); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
		}
		return marshalResp(map[string]any{"ok": true, "session_id": strings.TrimSpace(in.SessionID)})

	case "agent.worktree.setup.retry":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.agent.RetryWorktreeSetup(ctx, in.SessionID); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
		}
		return marshalResp(map[string]any{"ok": true, "session_id": strings.TrimSpace(in.SessionID)})

	case "agent.worktree.setup.continue":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.agent.ContinueAfterSetupFailure(ctx, in.SessionID); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
		}
		return marshalResp(map[string]any{"ok": true, "session_id": strings.TrimSpace(in.SessionID)})

	case "agent.worktree.rebind":
		var in struct {
			SessionID    string `json:"session_id"`
			WorktreePath string `json:"worktree_path"`
			Branch       string `json:"branch"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" || strings.TrimSpace(in.WorktreePath) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id and worktree_path are required")
		}
		if sess, _, ok := s.agent.FindSession(in.SessionID); ok && sess.HasActiveWork() {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "cannot switch worktree while a turn is running")
		}
		wt := strings.TrimSpace(in.WorktreePath)
		br := strings.TrimSpace(in.Branch)
		if br == "" {
			if out, _, err := runGitWithTimeout(ctx, 2*time.Second, wt, "", "branch", "--show-current"); err == nil {
				br = strings.TrimSpace(out)
			}
		}
		updated, snap, err := s.agent.UpdateSessionWorkspace(in.SessionID, agentproto.SessionWorkspacePatch{
			WorktreePath: &wt,
			Branch:       &br,
		})
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{
			"session": updated,
			"index":   snap,
		})

	default:
		return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, fmt.Sprintf("unknown method %q", method))
	}
}

func (s *Server) assertCheckoutIdle(ctx context.Context, path string) *kongproto.APIError {
	if s.agent == nil {
		return nil
	}
	root, _, ok := findGitRepoRoot(ctx, path)
	if !ok {
		root = path
	}
	if busy, isBusy := s.agent.HasActiveTurnInCheckout(root); isBusy {
		label := strings.TrimSpace(busy.Title)
		if label == "" {
			label = busy.ID
		}
		return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, fmt.Sprintf("cannot switch branch while session %q has an active turn in this checkout", label))
	}
	return nil
}

func (s *Server) registerWorktreeMethods() {
	s.RegisterMethod("worktree.settings.get", "Fetch global and per-project Git worktree settings.", false, func(_ context.Context, _ kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if s.agent == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "agent service unavailable")
		}
		return s.agent.WorktreeSettings(), nil
	})

	s.RegisterMethod("worktree.settings.update", "Persist global and per-project Git worktree settings.", false, func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if s.agent == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "agent service unavailable")
		}
		var wrapped struct {
			Settings *agentproto.WorktreeSettings `json:"settings"`
		}
		var next agentproto.WorktreeSettings
		if err := json.Unmarshal(payload, &wrapped); err == nil && wrapped.Settings != nil {
			next = *wrapped.Settings
		} else if err := json.Unmarshal(payload, &next); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		updated, err := s.agent.UpdateWorktreeSettings(next)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		s.mu.Lock()
		s.broadcastAllLocked("worktree_settings_changed", updated)
		s.mu.Unlock()
		agentsvc.NewWorktreeCleanupService(s.agent).ScheduleNextCleanup()
		return updated, nil
	})

	s.RegisterMethod("worktree.cleanup.run", "Run a Git worktree cleanup sweep according to configured retention and dirty-file rules.", true, func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if s.agent == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "agent service unavailable")
		}
		var in struct {
			ProjectID string `json:"project_id"`
			DryRun    bool   `json:"dry_run"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		cleaner := agentsvc.NewWorktreeCleanupService(s.agent)
		return cleaner.RunNow(ctx, agentproto.WorktreeCleanupRunOptions{
			ProjectID: strings.TrimSpace(in.ProjectID),
			DryRun:    in.DryRun,
		}), nil
	})

	s.RegisterMethod("worktree.remove", "Remove a linked Git worktree directory safely.", true, func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if s.agent == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "agent service unavailable")
		}
		var in struct {
			WorktreePath string `json:"worktree_path"`
			ProjectRoot  string `json:"project_root"`
			Force        bool   `json:"force"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.WorktreePath) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "worktree_path is required")
		}
		cleaner := agentsvc.NewWorktreeCleanupService(s.agent)
		if err := cleaner.RemoveWorktree(ctx, in.WorktreePath, in.ProjectRoot, in.Force); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
		}
		return map[string]any{"ok": true, "worktree_path": strings.TrimSpace(in.WorktreePath)}, nil
	})
}
