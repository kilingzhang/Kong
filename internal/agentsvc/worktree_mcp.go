//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// WorktreeMCPStatusResult is returned by kong_worktree_status.
type WorktreeMCPStatusResult struct {
	InWorktree     bool     `json:"in_worktree"`
	WorktreePath   string   `json:"worktree_path,omitempty"`
	TaskFolderRoot string   `json:"task_folder_root,omitempty"`
	ProjectRoot    string   `json:"project_root,omitempty"`
	Branch         string   `json:"branch,omitempty"`
	IsGitRepo      bool     `json:"is_git_repo"`
	DirtyFiles     []string `json:"dirty_files,omitempty"`
	CanHandoff     bool     `json:"can_handoff"`
	Reason         string   `json:"reason,omitempty"`
}

// WorktreeMCPHandoffArgs is the JSON input accepted by kong_worktree_handoff.
type WorktreeMCPHandoffArgs struct {
	Branch             string   `json:"branch,omitempty"`
	BaseRef            string   `json:"base_ref,omitempty"`
	StartFromOrigin    bool     `json:"start_from_origin,omitempty"`
	RunSetupScript     *bool    `json:"run_setup_script,omitempty"`
	ContinuationPrompt string   `json:"continuation_prompt,omitempty"`
	Repositories       []string `json:"repositories,omitempty"`
}

// WorktreeMCPHandoffResult is returned by kong_worktree_handoff.
type WorktreeMCPHandoffResult struct {
	OK                    bool   `json:"ok"`
	WorktreePath          string `json:"worktree_path,omitempty"`
	TaskFolderRoot        string `json:"task_folder_root,omitempty"`
	Branch                string `json:"branch,omitempty"`
	ContinuationScheduled bool   `json:"continuation_scheduled,omitempty"`
	Message               string `json:"message,omitempty"`
}

// IsSessionEligibleForWorktreeMCP reports whether sess should expose kong_worktree_status
// and kong_worktree_handoff by default. Only ordinary local Git sessions NOT yet in a
// worktree expose them; non-Git, sidechat/subagent, archived, and already-in-worktree
// sessions expose 0 worktree MCP tools and incur 0 loopback HTTP overhead.
func (s *Service) IsSessionEligibleForWorktreeMCP(sess *agentproto.Session) bool {
	if s == nil || sess == nil {
		return false
	}
	if sess.ArchivedAt != nil || sess.Status == "archived" {
		return false
	}
	if strings.TrimSpace(sess.WorktreePath) != "" {
		return false
	}
	if sess.IsHiddenChild() || sess.IsCreation() {
		return false
	}
	if strings.TrimSpace(sess.UserSelection.ServerID) != "" && !strings.EqualFold(strings.TrimSpace(sess.UserSelection.ServerID), "local") {
		return false
	}
	proj, ok := s.store.FindProject(sess.ProjectID)
	if !ok || strings.TrimSpace(proj.RootPath) == "" {
		return false
	}
	return hasLocalGitDirFast(proj.RootPath)
}

func hasLocalGitDirFast(dir string) bool {
	cur := filepath.Clean(strings.TrimSpace(dir))
	if cur == "" {
		return false
	}
	for i := 0; i < 32; i++ {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return false
}

// HandleWorktreeStatusMCP implements the kong_worktree_status control MCP tool.
func (s *Service) HandleWorktreeStatusMCP(ctx context.Context, sessionID string, _ json.RawMessage) (json.RawMessage, error) {
	sess, proj, ok := s.FindSessionAny(sessionID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	inWT := strings.TrimSpace(sess.WorktreePath) != ""
	isGit := hasLocalGitDirFast(proj.RootPath)
	cwd := proj.RootPath
	if inWT {
		cwd = sess.WorktreePath
	}
	branch := strings.TrimSpace(sess.Branch)
	if branch == "" && isGit {
		branch = currentGitBranchQuick(ctx, cwd)
	}
	var dirty []string
	if isGit && cwd != "" {
		cmd := exec.CommandContext(ctx, "git", "status", "--porcelain", "--untracked-files=normal")
		cmd.Dir = cwd
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		if out, err := cmd.Output(); err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if t := strings.TrimSpace(line); t != "" {
					dirty = append(dirty, t)
					if len(dirty) >= 50 {
						break
					}
				}
			}
		}
	}
	canHandoff := !inWT && isGit && sess.ArchivedAt == nil && sess.Status != "archived" && !sess.IsHiddenChild()
	reason := ""
	if inWT {
		reason = "already_in_worktree"
	} else if !isGit {
		reason = "not_a_git_repository"
	}
	res := WorktreeMCPStatusResult{
		InWorktree:     inWT,
		WorktreePath:   sess.WorktreePath,
		TaskFolderRoot: sess.TaskFolderRoot,
		ProjectRoot:    proj.RootPath,
		Branch:         branch,
		IsGitRepo:      isGit,
		DirtyFiles:     dirty,
		CanHandoff:     canHandoff,
		Reason:         reason,
	}
	return json.Marshal(res)
}

// HandleWorktreeHandoffMCP implements kong_worktree_handoff: creates an isolated worktree
// for sessionID, atomically rebinds the session with CAS (rolling back on conflict), runs
// any configured RunOnWorktreeCreate script, hides worktree MCP tools, and dispatches
// continuation_prompt in the new worktree via TransitionCreateWithHandoff.
func (s *Service) HandleWorktreeHandoffMCP(ctx context.Context, sessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, ErrSessionNotFound
	}
	var args WorktreeMCPHandoffArgs
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, fmt.Errorf("invalid kong_worktree_handoff arguments: %w", err)
		}
	}

	// Per-session serialization lock.
	s.wt.worktreeLaunchMu.Lock()
	if s.wt.worktreeHandoffInFlight == nil {
		s.wt.worktreeHandoffInFlight = make(map[string]bool)
	}
	if s.wt.worktreeHandoffInFlight[sid] {
		s.wt.worktreeLaunchMu.Unlock()
		return nil, errors.New("a worktree handoff is already in progress for this session")
	}
	s.wt.worktreeHandoffInFlight[sid] = true
	s.wt.worktreeLaunchMu.Unlock()
	defer func() {
		s.wt.worktreeLaunchMu.Lock()
		delete(s.wt.worktreeHandoffInFlight, sid)
		s.wt.worktreeLaunchMu.Unlock()
	}()

	sess, proj, ok := s.FindSessionAny(sid)
	if !ok {
		return nil, ErrSessionNotFound
	}
	if sess.ArchivedAt != nil || sess.Status == "archived" {
		return nil, errors.New("cannot hand off an archived session to a worktree")
	}
	if strings.TrimSpace(sess.WorktreePath) != "" {
		return nil, errors.New("session is already running in a worktree")
	}
	if !hasLocalGitDirFast(proj.RootPath) {
		return nil, errors.New("project is not a local Git repository")
	}
	wtMgr := s.Worktrees()
	if wtMgr == nil {
		return nil, errors.New("worktree manager is unavailable")
	}

	resolved := s.ResolveWorktreeSettings(proj.ID)
	branch := strings.TrimSpace(args.Branch)
	if branch == "" {
		if strings.TrimSpace(args.ContinuationPrompt) != "" {
			slug := DeterministicBranchSlug(args.ContinuationPrompt, "handoff")
			prefix := strings.TrimSpace(resolved.BranchNamePrefix)
			if prefix != "" && !strings.HasSuffix(prefix, "/") {
				prefix += "/"
			}
			branch = prefix + slug
		} else {
			branch = BuildTemporaryWorktreeBranchName(resolved.BranchNamingMode, resolved.BranchNamePrefix)
		}
	}

	branchExistedBefore := gitBranchExistsLocal(proj.RootPath, branch)
	lease, err := wtMgr.Acquire(ctx, WorktreeAcquireOptions{
		ProjectID:         proj.ID,
		ProjectRoot:       proj.RootPath,
		SessionID:         sid,
		Origin:            agentproto.WorktreeOriginSession,
		Branch:            branch,
		BaseRef:           strings.TrimSpace(args.BaseRef),
		StartFromOrigin:   args.StartFromOrigin,
		UseBranchHashPath: true,
	})
	if err != nil {
		return nil, fmt.Errorf("acquire worktree: %w", err)
	}

	emptyExpected := ""
	wtPath := lease.Path
	wtLeaseID := lease.ID
	wtBranch := lease.Branch
	updated, _, err := s.UpdateSessionWorkspace(sid, agentproto.SessionWorkspacePatch{
		WorktreePath:         &wtPath,
		WorktreeLeaseID:      &wtLeaseID,
		Branch:               &wtBranch,
		ExpectedWorktreePath: &emptyExpected,
	})
	if err != nil {
		_ = wtMgr.Release(context.Background(), lease.ID, true)
		if !branchExistedBefore {
			s.deleteBranchBestEffort(proj.RootPath, lease.Branch)
		}
		return nil, fmt.Errorf("rebind session workspace (rolled back): %w", err)
	}

	// Run optional RunOnWorktreeCreate setup script when requested (default true) and PTY is available.
	shouldRunSetup := args.RunSetupScript == nil || *args.RunSetupScript
	if shouldRunSetup {
		if script, hasScript := FindWorktreeSetupScript(proj.Scripts); hasScript {
			s.wt.worktreeLaunchMu.Lock()
			pty := s.wt.worktreeSetupPTY
			s.wt.worktreeLaunchMu.Unlock()
			if pty != nil {
				runner := NewWorktreeSetupScriptRunner(pty)
				if run, runErr := runner.Start(ctx, WorktreeSetupScriptInput{
					SessionID:    sid,
					ProjectRoot:  proj.RootPath,
					WorktreePath: wtPath,
					Branch:       wtBranch,
					BaseRef:      strings.TrimSpace(args.BaseRef),
					Script:       script,
				}); runErr == nil && !script.Async {
					select {
					case <-run.Done:
					case <-ctx.Done():
					}
				}
			}
		}
	}

	// Update MCP gateway snapshot so kong_worktree_* tools hide in the new worktree session.
	if gw := s.Gateway(); gw != nil {
		if updater, ok := gw.(interface{ UpdateSessionSnapshot(*agentproto.Session) }); ok {
			updater.UpdateSessionSnapshot(&updated)
		}
	}

	contPrompt := strings.TrimSpace(args.ContinuationPrompt)
	contScheduled := contPrompt != ""
	if contScheduled {
		go func(targetSID, prompt string) {
			// Give the tool result a moment to flush cleanly to the active turn, then interrupt
			// any still-running old-cwd turn before dispatching the continuation turn in the new worktree.
			time.Sleep(50 * time.Millisecond)
			if s.hasActiveOrStartingTurn(targetSID) {
				_ = s.InterruptTurn(context.Background(), targetSID)
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) && s.hasActiveOrStartingTurn(targetSID) {
					time.Sleep(25 * time.Millisecond)
				}
			}
			_ = s.dispatchWorktreeInitialTurn(context.Background(), targetSID, prompt, agentproto.TurnOptions{})
		}(sid, contPrompt)
	}

	res := WorktreeMCPHandoffResult{
		OK:                    true,
		WorktreePath:          wtPath,
		Branch:                wtBranch,
		ContinuationScheduled: contScheduled,
		Message:               fmt.Sprintf("Session moved to isolated worktree %s on branch %s.", wtPath, wtBranch),
	}
	return json.Marshal(res)
}
