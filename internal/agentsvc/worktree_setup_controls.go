//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/childproc"
	"os"
	"strings"
	"time"
)

// CancelWorktreeSetup interrupts an in-progress or failed worktree setup, rolls back the created
// worktree & branch, deletes an empty session, and returns the original prompt for draft restore.
func (s *Service) CancelWorktreeSetup(ctx context.Context, sessionID string) (agentproto.CancelWorktreeSetupResult, error) {
	sid := strings.TrimSpace(sessionID)
	s.wt.worktreeLaunchMu.Lock()
	st, ok := s.wt.worktreeLaunches[sid]
	s.wt.worktreeLaunchMu.Unlock()
	if !ok {
		return agentproto.CancelWorktreeSetupResult{Cancelled: false}, nil
	}

	st.mu.Lock()
	if st.turnDispatched || st.cancelled || st.switchingLocal {
		st.mu.Unlock()
		return agentproto.CancelWorktreeSetupResult{Cancelled: false}, nil
	}
	st.cancelled = true
	cancelFn := st.cancelFn
	doneCh := st.doneCh
	prompt := st.initialPrompt
	attachments := append([]string(nil), st.initialTurnOpts.Attachments...)
	st.mu.Unlock()

	if cancelFn != nil {
		cancelFn()
	}
	if doneCh != nil {
		<-doneCh
	}

	st.mu.Lock()
	termID := st.setupTermID
	st.setupTermID = ""
	st.mu.Unlock()
	st.workspace.StopSetup(termID)
	s.cleanupSetupWorktree(st)
	s.wt.worktreeSetupTracker.Finish(sid, agentproto.WorktreeSetupPhaseCancelled, "")

	deleted := false
	if sess, _, found := s.FindSession(sid); found && sess.MessageCount == 0 && len(sess.ProviderThreads) == 0 {
		if _, err := s.DeleteSession(ctx, sid); err == nil {
			deleted = true
		}
	}

	s.deleteLaunchState(sid, st)

	return agentproto.CancelWorktreeSetupResult{
		Cancelled:           true,
		DeletedSession:      deleted,
		RestoredPrompt:      prompt,
		RestoredAttachments: attachments,
	}, nil
}

// SwitchSetupToLocal cancels an active/failed worktree setup, rolls back the worktree,
// atomically rebinds the SAME session_id to local checkout, and dispatches the persisted first prompt.
func (s *Service) SwitchSetupToLocal(ctx context.Context, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	s.wt.worktreeLaunchMu.Lock()
	st, ok := s.wt.worktreeLaunches[sid]
	s.wt.worktreeLaunchMu.Unlock()
	if !ok {
		return errors.New("no active worktree setup for session")
	}

	st.mu.Lock()
	if st.turnDispatched {
		st.mu.Unlock()
		return errors.New("agent turn has already started")
	}
	if st.switchingLocal || st.cancelled {
		st.mu.Unlock()
		return errors.New("worktree setup is already cancelling or switching")
	}
	st.switchingLocal = true
	cancelFn := st.cancelFn
	doneCh := st.doneCh
	prompt := st.initialPrompt
	turnOpts := st.initialTurnOpts
	st.mu.Unlock()

	if cancelFn != nil {
		cancelFn()
	}
	if doneCh != nil {
		<-doneCh
	}

	st.mu.Lock()
	termID := st.setupTermID
	st.setupTermID = ""
	st.mu.Unlock()
	st.workspace.StopSetup(termID)
	s.cleanupSetupWorktree(st)
	s.wt.worktreeSetupTracker.Remove(sid)

	empty := ""
	localBranch, _ := st.workspace.Use(ctx, "")
	if _, _, err := s.UpdateSessionWorkspace(sid, agentproto.SessionWorkspacePatch{
		WorktreePath:    &empty,
		WorktreeLeaseID: &empty,
		TaskFolderRoot:  &empty,
		Branch:          &localBranch,
	}); err != nil {
		return err
	}

	st.mu.Lock()
	st.turnDispatched = true
	st.mu.Unlock()

	s.deleteLaunchState(sid, st)

	if strings.TrimSpace(prompt) != "" {
		return s.dispatchWorktreeInitialTurn(ctx, sid, prompt, turnOpts)
	}
	return nil
}

// RetryWorktreeSetup reruns the failed sync setup script on an already-created worktree.
func (s *Service) RetryWorktreeSetup(ctx context.Context, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	s.wt.worktreeLaunchMu.Lock()
	st, ok := s.wt.worktreeLaunches[sid]
	s.wt.worktreeLaunchMu.Unlock()
	if !ok {
		return errors.New("no worktree setup state for session")
	}
	st.mu.Lock()
	if st.turnDispatched || st.cancelled || st.switchingLocal || !st.failedSetup || st.created.Path == "" {
		st.mu.Unlock()
		return errors.New("worktree setup cannot be retried")
	}
	st.failedSetup = false
	wtPath, wtBranch := st.created.Path, st.created.Branch
	st.mu.Unlock()

	retryCtx, cancel := context.WithCancel(context.Background())
	st.mu.Lock()
	st.cancelFn = cancel
	st.doneCh = make(chan struct{})
	st.mu.Unlock()

	s.wt.worktreeSetupTracker.Begin(WorktreeSetupBeginInput{
		SessionID: sid,
		Branch:    wtBranch,
		BaseRef:   st.strategy.BaseRef,
		Stages:    []string{agentproto.WorktreeSetupStageSetupScript, agentproto.WorktreeSetupStageAgent},
		Cancel:    cancel,
	})
	s.wt.worktreeSetupTracker.Update(sid, func(snap *agentproto.WorktreeSetupSnapshot) {
		snap.WorktreePath = wtPath
	})

	go func() {
		defer close(st.doneCh)
		if !s.runWorktreeSetupScriptStage(retryCtx, st, wtPath, wtBranch) {
			return
		}
		s.wt.worktreeSetupTracker.MarkUncancellable(sid)
		s.wt.worktreeSetupTracker.SetStageStatus(sid, agentproto.WorktreeSetupStageAgent, agentproto.WorktreeSetupStatusRunning, "")
		if strings.TrimSpace(st.initialPrompt) != "" {
			if err := s.dispatchWorktreeInitialTurn(context.Background(), sid, st.initialPrompt, st.initialTurnOpts); err != nil {
				s.wt.worktreeSetupTracker.SetStageStatus(sid, agentproto.WorktreeSetupStageAgent, agentproto.WorktreeSetupStatusFailed, err.Error())
				s.wt.worktreeSetupTracker.Finish(sid, agentproto.WorktreeSetupPhaseFailed, err.Error())
				return
			}
		}
		st.mu.Lock()
		st.turnDispatched = true
		st.mu.Unlock()
		s.wt.worktreeSetupTracker.SetStageStatus(sid, agentproto.WorktreeSetupStageAgent, agentproto.WorktreeSetupStatusDone, "")
		s.wt.worktreeSetupTracker.Finish(sid, agentproto.WorktreeSetupPhaseDone, "")
	}()
	return nil
}

// ContinueAfterSetupFailure starts the pending Agent turn inside the worktree despite a failed sync setup script.
func (s *Service) ContinueAfterSetupFailure(ctx context.Context, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	s.wt.worktreeLaunchMu.Lock()
	st, ok := s.wt.worktreeLaunches[sid]
	s.wt.worktreeLaunchMu.Unlock()
	if !ok {
		return errors.New("no worktree setup state for session")
	}
	st.mu.Lock()
	if st.turnDispatched || !st.failedSetup || st.created.Path == "" {
		st.mu.Unlock()
		return errors.New("setup is not in a resumable failed state")
	}
	st.turnDispatched = true
	st.failedSetup = false
	prompt := st.initialPrompt
	turnOpts := st.initialTurnOpts
	st.mu.Unlock()

	s.wt.worktreeSetupTracker.SetStageStatus(sid, agentproto.WorktreeSetupStageAgent, agentproto.WorktreeSetupStatusRunning, "")
	if strings.TrimSpace(prompt) != "" {
		if err := s.dispatchWorktreeInitialTurn(ctx, sid, prompt, turnOpts); err != nil {
			s.wt.worktreeSetupTracker.SetStageStatus(sid, agentproto.WorktreeSetupStageAgent, agentproto.WorktreeSetupStatusFailed, err.Error())
			s.wt.worktreeSetupTracker.Finish(sid, agentproto.WorktreeSetupPhaseFailed, err.Error())
			return err
		}
	}
	s.wt.worktreeSetupTracker.SetStageStatus(sid, agentproto.WorktreeSetupStageAgent, agentproto.WorktreeSetupStatusDone, "")
	s.wt.worktreeSetupTracker.Finish(sid, agentproto.WorktreeSetupPhaseDone, "")
	s.deleteLaunchState(sid, st)
	return nil
}

func (s *Service) deleteLaunchState(sid string, st *worktreeLaunchState) {
	s.wt.worktreeLaunchMu.Lock()
	if cur, ok := s.wt.worktreeLaunches[sid]; ok && cur == st {
		delete(s.wt.worktreeLaunches, sid)
	}
	s.wt.worktreeLaunchMu.Unlock()
}

// branchCommandTimeout ends a Git command about one branch.
const branchCommandTimeout = 30 * time.Second

func gitBranchExistsLocal(repoRoot, branch string) bool {
	if strings.TrimSpace(repoRoot) == "" || strings.TrimSpace(branch) == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), branchCommandTimeout)
	defer cancel()
	cmd := childproc.Command(ctx, "git", "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	cmd.Dir = repoRoot
	return cmd.Run() == nil
}

// cleanupSetupWorktree removes the worktree this setup made, and its branch
// when the setup made that too. A branch that was there before is never
// deleted.
func (s *Service) cleanupSetupWorktree(st *worktreeLaunchState) {
	st.mu.Lock()
	made := st.created
	st.created = agentproto.CreateWorktreeOutput{}
	stopRecording := st.stopRecording
	st.mu.Unlock()
	if stopRecording != nil {
		stopRecording() // Windows cannot delete a folder that Git still works in
	}
	if made.LeaseID != "" {
		_ = st.workspace.RemoveWorktree(context.Background(), made)
	}
}

func (s *Service) deleteBranchBestEffort(repoRoot, branch string) {
	ctx, cancel := context.WithTimeout(context.Background(), branchCommandTimeout)
	defer cancel()
	cmd := childproc.Command(ctx, "git", "branch", "-D", "--", branch)
	cmd.Dir = repoRoot
	_ = cmd.Run()
}

// SetWorktreeTurnDispatcher registers an optional turn starter hook used when
// LaunchSessionWithWorkspace dispatches an initial turn synchronously or after
// async worktree preparation.
func (s *Service) SetWorktreeTurnDispatcher(fn func(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) error) {
	s.wt.worktreeTurnDispatcher = fn
}

func (s *Service) dispatchWorktreeInitialTurn(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) error {
	if s.wt.worktreeTurnDispatcher != nil {
		return s.wt.worktreeTurnDispatcher(ctx, sessionID, prompt, opts)
	}
	if !opts.IsSchedulerTurn && opts.Translation == agentproto.TranslationUnset {
		opts.Translation = agentproto.TranslationOnStart
	}
	_, _, err := s.StartTurnWithOptions(ctx, sessionID, prompt, opts)
	return err
}

func (s *Service) resolveWorktreeBranchGenerator(cwd string) WorktreeBranchTextGenFunc {
	if s.wt.worktreeBranchGenerator != nil {
		return s.wt.worktreeBranchGenerator
	}
	drv, ok := s.DriverForEngine(agentproto.EngineClaude)
	if !ok {
		return nil
	}
	tg, ok := drv.(TextGeneratorProvider)
	if !ok {
		return nil
	}
	sp, ok := drv.(StatusProvider)
	if !ok {
		return nil
	}
	// Use host Claude fast text-gen when Claude CLI is installed and authenticated.
	status, err := sp.Status(context.Background(), agentproto.ProviderStatusOptions{Cached: true})
	if err != nil || !status.Installed || !status.Authenticated {
		return nil
	}
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		// The folder of a project on another computer is mounted with the
		// first turn. The name comes from the message, not from the folder.
		cwd = os.TempDir()
	}
	return func(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
		res, err := tg.GenerateText(ctx, agentproto.ProviderTextGenRequest{
			Kind:              agentproto.ClaudeTextGenKindBranch,
			Prompt:            systemPrompt + "\n\nUser request:\n" + userPrompt,
			Cwd:               cwd,
			IncludeJSONSchema: true,
		})
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(res.BranchName) != "" {
			return strings.TrimSpace(res.BranchName), nil
		}
		var parsed struct {
			BranchName string `json:"branch_name"`
		}
		if err := json.Unmarshal([]byte(res.Text), &parsed); err == nil && strings.TrimSpace(parsed.BranchName) != "" {
			return parsed.BranchName, nil
		}
		return strings.TrimSpace(res.Text), nil
	}
}

func (s *Service) renameWorktreeBranch(ctx context.Context, worktreePath, oldBranch, newBranch string, exactName bool) (string, error) {
	existing := make(map[string]bool)
	refCmd := childproc.Command(ctx, "git", "for-each-ref", "--format=%(refname:short)", "refs/heads/")
	refCmd.Dir = worktreePath
	if out, err := refCmd.Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if name := strings.TrimSpace(line); name != "" {
				existing[name] = true
			}
		}
	}
	if exactName && existing[newBranch] && newBranch != oldBranch {
		return "", fmt.Errorf("branch %q already exists", newBranch)
	}
	candidate := newBranch
	if !exactName {
		for attempt := 0; attempt < 20; attempt++ {
			cand := newBranch
			if attempt > 0 {
				cand = fmt.Sprintf("%s-%d", newBranch, attempt+1)
			}
			if !existing[cand] || cand == oldBranch {
				candidate = cand
				break
			}
		}
	}
	cmd := childproc.Command(ctx, "git", "branch", "-m", "--", oldBranch, candidate)
	cmd.Dir = worktreePath
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("could not rename branch %q to %q: %s", oldBranch, newBranch, strings.TrimSpace(stderr.String()))
	}
	return candidate, nil
}

func (s *Service) syncRenamedBranchAcrossSessions(worktreePath, oldBranch, newBranch string) {
	sessions := s.store.ListSessionsByWorktreePath(worktreePath, true)
	for _, sess := range sessions {
		if sess.Branch == oldBranch || sess.Branch == "" {
			old := sess.Branch
			wt := sess.WorktreePath
			_, _, _ = s.UpdateSessionWorkspace(sess.ID, agentproto.SessionWorkspacePatch{
				Branch:               &newBranch,
				ExpectedBranch:       &old,
				ExpectedWorktreePath: &wt,
			})
		}
	}
}

func currentGitBranchQuick(ctx context.Context, dir string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := childproc.Command(c, "git", "symbolic-ref", "--quiet", "--short", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
