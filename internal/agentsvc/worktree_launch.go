//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	WorkspaceStrategyLocal            = "local"
	WorkspaceStrategyExistingWorktree = "existing_worktree"
	WorkspaceStrategyWorktree         = "worktree"
)

// WorkspaceStrategy selects how a new session's working directory is provisioned.
type WorkspaceStrategy struct {
	Type            string   `json:"type"` // "local" | "existing_worktree" | "worktree"
	BaseRef         string   `json:"base_ref,omitempty"`
	Branch          string   `json:"branch,omitempty"`
	WorktreePath    string   `json:"worktree_path,omitempty"`
	StartFromOrigin bool     `json:"start_from_origin,omitempty"`
	Repositories    []string `json:"repositories,omitempty"`
}

// LaunchSessionWithWorkspaceOptions creates a session and optionally provisions a worktree asynchronously.
type LaunchSessionWithWorkspaceOptions struct {
	Create          CreateSessionOptions
	Strategy        WorkspaceStrategy
	InitialPrompt   string
	InitialTurnOpts TurnOptions
}

// CancelWorktreeSetupResult returns draft data so the UI can restore the user's input on Cancel.
type CancelWorktreeSetupResult struct {
	Cancelled           bool     `json:"cancelled"`
	DeletedSession      bool     `json:"deleted_session"`
	RestoredPrompt      string   `json:"restored_prompt,omitempty"`
	RestoredAttachments []string `json:"restored_attachments,omitempty"`
}

type worktreeLaunchState struct {
	mu              sync.Mutex
	sessionID       string
	projectID       string
	projectRoot     string
	strategy        WorkspaceStrategy
	initialPrompt   string
	initialTurnOpts TurnOptions

	cancelFn       context.CancelFunc
	doneCh         chan struct{}
	switchingLocal bool
	cancelled      bool

	createdLeaseID   string
	createdPath      string
	createdBranch    string
	createdNewBranch bool
	setupTermID      string
	turnDispatched   bool
	failedSetup      bool
}

type worktreeLeaseBranchUpdater interface {
	UpdateLeaseBranch(leaseID, newBranch string)
}

type worktreeManagedPathChecker interface {
	IsManagedPath(targetPath string) bool
}

type worktreeSettingsHolder interface {
	WorktreeSettingsSnapshot() WorktreeSettings
	UpdateWorktreeSettingsSnapshot(WorktreeSettings) (WorktreeSettings, error)
	ResolveWorktreeSettingsForProject(projectID string) ResolvedWorktreeSettings
}

// SessionWorkspacePatch atomically updates workspace/branch fields on a persisted Session.
type SessionWorkspacePatch struct {
	WorktreePath         *string
	WorktreeLeaseID      *string
	TaskFolderRoot       *string
	Branch               *string
	ExpectedWorktreePath *string
	ExpectedBranch       *string
}

// ErrWorkspaceConflict is returned when an optimistic CAS workspace update detects a concurrent change.
var ErrWorkspaceConflict = errors.New("session workspace changed concurrently")

// UpdateSessionWorkspace updates worktree/branch fields on sessionID atomically with optional CAS checks.
func (s *Store) UpdateSessionWorkspace(sessionID string, patch SessionWorkspacePatch) (Session, IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sid := strings.TrimSpace(sessionID)
	idx := -1
	for i := range s.sessions {
		if s.sessions[i].ID == sid {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}
	target := &s.sessions[idx]

	if patch.ExpectedWorktreePath != nil && strings.TrimSpace(target.WorktreePath) != strings.TrimSpace(*patch.ExpectedWorktreePath) {
		return Session{}, IndexSnapshot{}, ErrWorkspaceConflict
	}
	if patch.ExpectedBranch != nil && strings.TrimSpace(target.Branch) != strings.TrimSpace(*patch.ExpectedBranch) {
		return Session{}, IndexSnapshot{}, ErrWorkspaceConflict
	}

	prev := cloneSession(*target)
	if patch.WorktreePath != nil {
		target.WorktreePath = strings.TrimSpace(*patch.WorktreePath)
	}
	if patch.WorktreeLeaseID != nil {
		target.WorktreeLeaseID = strings.TrimSpace(*patch.WorktreeLeaseID)
	}
	if patch.TaskFolderRoot != nil {
		target.TaskFolderRoot = strings.TrimSpace(*patch.TaskFolderRoot)
	}
	if patch.Branch != nil {
		target.Branch = strings.TrimSpace(*patch.Branch)
	}
	target.UpdatedAt = s.now().UnixMilli()
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions[idx] = prev
		s.revision--
		return Session{}, IndexSnapshot{}, err
	}
	return cloneSession(*target), s.snapshotLocked(), nil
}

// ListSessionsByWorktreePath returns all sessions (optionally including archived) bound to worktreePath.
func (s *Store) ListSessionsByWorktreePath(worktreePath string, includeArchived bool) []Session {
	want := normalizeWorktreePathKey(worktreePath)
	if want == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Session
	for _, sess := range s.sessions {
		isArchived := sess.ArchivedAt != nil || sess.Status == "archived"
		if isArchived && !includeArchived {
			continue
		}
		if normalizeWorktreePathKey(sess.WorktreePath) == want {
			out = append(out, cloneSession(sess))
		}
	}
	return out
}

func normalizeWorktreePathKey(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	cleaned := filepath.Clean(trimmed)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		cleaned = filepath.Clean(resolved)
	}
	return cleaned
}

// SetWorktreeSetupPTY injects the persistent PTY adapter used to execute worktree setup scripts.
func (s *Service) SetWorktreeSetupPTY(pty SetupScriptPTY) {
	s.worktreeLaunchMu.Lock()
	s.worktreeSetupPTY = pty
	s.worktreeLaunchMu.Unlock()
}

// SetOnWorktreeSetupChanged registers a listener for live WorktreeSetupSnapshot updates.
func (s *Service) SetOnWorktreeSetupChanged(cb func(sessionID string, snap *WorktreeSetupSnapshot)) {
	s.worktreeLaunchMu.Lock()
	s.onWorktreeSetupChanged = cb
	s.worktreeLaunchMu.Unlock()
}

// WorktreeSetupSnapshot returns the active or recently-retained worktree setup snapshot for sessionID.
func (s *Service) WorktreeSetupSnapshot(sessionID string) *WorktreeSetupSnapshot {
	if s.worktreeSetupTracker == nil {
		return nil
	}
	return s.worktreeSetupTracker.Get(strings.TrimSpace(sessionID))
}

// FindProject looks up an active project by ID.
func (s *Service) FindProject(projectID string) (Project, bool) {
	if s == nil || s.store == nil {
		return Project{}, false
	}
	return s.store.FindProject(projectID)
}

// SetProjectWorktreeConfig persists multi-repo tracked repositories and custom layout command on projectID.
func (s *Service) SetProjectWorktreeConfig(projectID string, trackedRepos []string, layoutCmd string) (Project, IndexSnapshot, error) {
	proj, snap, err := s.store.SetProjectWorktreeConfig(projectID, trackedRepos, layoutCmd)
	if err != nil {
		return Project{}, IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return proj, snap, nil
}

// UpdateSessionWorkspace atomically updates a session's workspace/branch fields and broadcasts the index snapshot.
func (s *Service) UpdateSessionWorkspace(sessionID string, patch SessionWorkspacePatch) (Session, IndexSnapshot, error) {
	sess, snap, err := s.store.UpdateSessionWorkspace(sessionID, patch)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return sess, snap, nil
}

// WorktreeOccupantSessionIDs returns all session IDs (active + archived) currently bound to worktreePath.
func (s *Service) WorktreeOccupantSessionIDs(worktreePath string) []string {
	sessions := s.store.ListSessionsByWorktreePath(worktreePath, true)
	out := make([]string, 0, len(sessions))
	for _, sess := range sessions {
		out = append(out, sess.ID)
	}
	return out
}

// ResolveWorktreeSettings resolves effective WorktreeSettings for projectID.
func (s *Service) ResolveWorktreeSettings(projectID string) ResolvedWorktreeSettings {
	if mgr := s.Worktrees(); mgr != nil {
		if holder, ok := mgr.(worktreeSettingsHolder); ok {
			return holder.ResolveWorktreeSettingsForProject(projectID)
		}
	}
	def := DefaultWorktreeSettings()
	return ResolvedWorktreeSettings{
		WorktreesDirectory:          def.WorktreesDirectory,
		FastCheckout:                def.FastCheckout,
		NewWorktreesStartFromOrigin: def.NewWorktreesStartFromOrigin,
		WorktreeSubmodules:          def.WorktreeSubmodules,
		BranchNamingMode:            def.BranchNamingMode,
		BranchNamePrefix:            def.BranchNamePrefix,
		BranchNameInstructions:      def.BranchNameInstructions,
		Cleanup:                     def.Cleanup,
	}
}

// WorktreeSettings returns the host-wide WorktreeSettings.
func (s *Service) WorktreeSettings() WorktreeSettings {
	if mgr := s.Worktrees(); mgr != nil {
		if holder, ok := mgr.(worktreeSettingsHolder); ok {
			return holder.WorktreeSettingsSnapshot()
		}
	}
	return DefaultWorktreeSettings()
}

// UpdateWorktreeSettings persists host-wide WorktreeSettings.
func (s *Service) UpdateWorktreeSettings(next WorktreeSettings) (WorktreeSettings, error) {
	if mgr := s.Worktrees(); mgr != nil {
		if holder, ok := mgr.(worktreeSettingsHolder); ok {
			return holder.UpdateWorktreeSettingsSnapshot(next)
		}
	}
	return next, errors.New("worktree manager does not support persisted settings")
}

// LaunchSessionWithWorkspace creates a session and starts its workspace setup according to opts.Strategy.
func (s *Service) LaunchSessionWithWorkspace(ctx context.Context, opts LaunchSessionWithWorkspaceOptions) (Session, IndexSnapshot, error) {
	strategy := opts.Strategy
	if strategy.Type == "" {
		strategy.Type = WorkspaceStrategyLocal
	}

	createOpts := opts.Create
	if strategy.Type == WorkspaceStrategyExistingWorktree && strings.TrimSpace(strategy.WorktreePath) != "" {
		createOpts.WorktreePath = strings.TrimSpace(strategy.WorktreePath)
	}
	sess, snap, err := s.CreateSessionWithOptions(createOpts)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	proj, ok := s.store.FindProject(sess.ProjectID)
	if !ok {
		return sess, snap, ErrProjectNotFound
	}

	switch strategy.Type {
	case WorkspaceStrategyLocal:
		if b := currentGitBranchQuick(ctx, proj.RootPath); b != "" {
			sess, snap, _ = s.UpdateSessionWorkspace(sess.ID, SessionWorkspacePatch{Branch: &b})
		}
		if strings.TrimSpace(opts.InitialPrompt) != "" {
			if err := s.dispatchWorktreeInitialTurn(ctx, sess.ID, opts.InitialPrompt, opts.InitialTurnOpts); err != nil {
				return sess, snap, err
			}
		}
		return sess, snap, nil

	case WorkspaceStrategyExistingWorktree:
		wtPath := strings.TrimSpace(strategy.WorktreePath)
		br := strings.TrimSpace(strategy.Branch)
		if br == "" && wtPath != "" {
			br = currentGitBranchQuick(ctx, wtPath)
		}
		if wtPath != "" || br != "" {
			sess, snap, _ = s.UpdateSessionWorkspace(sess.ID, SessionWorkspacePatch{
				WorktreePath: &wtPath,
				Branch:       &br,
			})
		}
		if strings.TrimSpace(opts.InitialPrompt) != "" {
			if err := s.dispatchWorktreeInitialTurn(ctx, sess.ID, opts.InitialPrompt, opts.InitialTurnOpts); err != nil {
				return sess, snap, err
			}
		}
		return sess, snap, nil

	case WorkspaceStrategyWorktree:
		if s.Worktrees() == nil {
			return sess, snap, errors.New("worktree manager is unavailable")
		}
		prepCtx, cancel := context.WithCancel(context.Background())
		st := &worktreeLaunchState{
			sessionID:       sess.ID,
			projectID:       proj.ID,
			projectRoot:     proj.RootPath,
			strategy:        strategy,
			initialPrompt:   opts.InitialPrompt,
			initialTurnOpts: opts.InitialTurnOpts,
			cancelFn:        cancel,
			doneCh:          make(chan struct{}),
		}
		s.worktreeLaunchMu.Lock()
		if s.worktreeLaunches == nil {
			s.worktreeLaunches = make(map[string]*worktreeLaunchState)
		}
		s.worktreeLaunches[sess.ID] = st
		s.worktreeLaunchMu.Unlock()

		s.worktreeSetupTracker.Begin(WorktreeSetupBeginInput{
			SessionID: sess.ID,
			Branch:    strings.TrimSpace(strategy.Branch),
			BaseRef:   strings.TrimSpace(strategy.BaseRef),
			Stages:    WorktreeSetupStageOrder,
			Cancel:    cancel,
		})

		go s.runAsyncWorktreeSetup(prepCtx, st, proj)
		return sess, snap, nil

	default:
		return sess, snap, fmt.Errorf("unsupported workspace strategy %q", strategy.Type)
	}
}

func (s *Service) runAsyncWorktreeSetup(ctx context.Context, st *worktreeLaunchState, proj Project) {
	defer close(st.doneCh)

	resolved := s.ResolveWorktreeSettings(proj.ID)
	explicitBranch := strings.TrimSpace(st.strategy.Branch)
	branch := explicitBranch
	generatedTemp := false
	if branch == "" {
		branch = BuildTemporaryWorktreeBranchName(resolved.BranchNamingMode, resolved.BranchNamePrefix)
		generatedTemp = true
	}

	// Start parallel branch naming immediately so it overlaps fetch, checkout, and setup script.
	type branchNameOut struct {
		res WorktreeBranchNamingResult
		err error
	}
	var branchNameCh chan branchNameOut
	if generatedTemp && strings.TrimSpace(st.initialPrompt) != "" {
		branchNameCh = make(chan branchNameOut, 1)
		genFn := s.resolveWorktreeBranchGenerator(proj.RootPath)
		go func() {
			res, err := GenerateWorktreeBranchName(ctx, WorktreeBranchNamingInput{
				Mode:         resolved.BranchNamingMode,
				Prefix:       resolved.BranchNamePrefix,
				Instructions: resolved.BranchNameInstructions,
				Message:      st.initialPrompt,
				Generator:    genFn,
			})
			branchNameCh <- branchNameOut{res: res, err: err}
		}()
	}

	// Stage 1: Fetch
	if st.strategy.StartFromOrigin {
		s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageFetch, WorktreeSetupStatusRunning, "")
	} else {
		s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageFetch, WorktreeSetupStatusSkipped, "")
	}

	// Stage 2: Checkout (+ Stage 3 Submodules)
	s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageCheckout, WorktreeSetupStatusRunning, "")
	wtMgr := s.Worktrees()
	branchExistedBefore := gitBranchExistsLocal(proj.RootPath, branch)
	lease, err := wtMgr.Acquire(ctx, WorktreeAcquireOptions{
		ProjectID:         proj.ID,
		ProjectRoot:       proj.RootPath,
		SessionID:         st.sessionID,
		Origin:            WorktreeOriginSession,
		Branch:            branch,
		BaseRef:           strings.TrimSpace(st.strategy.BaseRef),
		StartFromOrigin:   st.strategy.StartFromOrigin,
		UseBranchHashPath: true,
	})
	if err != nil {
		if ctx.Err() != nil {
			s.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseCancelled, "")
			return
		}
		s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageCheckout, WorktreeSetupStatusFailed, err.Error())
		s.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseFailed, err.Error())
		s.deleteLaunchState(st.sessionID, st)
		return
	}

	if st.strategy.StartFromOrigin {
		s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageFetch, WorktreeSetupStatusDone, "")
	}
	s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageCheckout, WorktreeSetupStatusDone, "")
	if resolved.WorktreeSubmodules == WorktreeSubmodulesNone {
		s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSubmodules, WorktreeSetupStatusSkipped, "none")
	} else {
		s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSubmodules, WorktreeSetupStatusDone, resolved.WorktreeSubmodules)
	}

	st.mu.Lock()
	st.createdLeaseID = lease.ID
	st.createdPath = lease.Path
	st.createdBranch = lease.Branch
	st.createdNewBranch = !branchExistedBefore
	aborted := st.cancelled || st.switchingLocal || ctx.Err() != nil
	st.mu.Unlock()
	if aborted {
		s.cleanupSetupWorktree(st)
		s.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseCancelled, "")
		return
	}

	wtPath := lease.Path
	wtLeaseID := lease.ID
	wtBranch := lease.Branch
	s.worktreeSetupTracker.Update(st.sessionID, func(snap *WorktreeSetupSnapshot) {
		snap.WorktreePath = wtPath
		snap.Branch = wtBranch
	})
	_, _, _ = s.UpdateSessionWorkspace(st.sessionID, SessionWorkspacePatch{
		WorktreePath:    &wtPath,
		WorktreeLeaseID: &wtLeaseID,
		Branch:          &wtBranch,
	})

	// Stage 4: Setup Script (in persistent PTY bound to session)
	if ok := s.runWorktreeSetupScriptStage(ctx, st, proj, wtPath, wtBranch); !ok {
		return
	}

	// Wait for parallel branch naming & rename branch before releasing agent turn.
	if branchNameCh != nil {
		select {
		case out := <-branchNameCh:
			if out.err == nil && out.res.Branch != "" && out.res.Branch != wtBranch {
				if renamed, rErr := s.renameWorktreeBranch(ctx, wtPath, wtBranch, out.res.Branch, out.res.ExactName); rErr == nil {
					wtBranch = renamed
					st.mu.Lock()
					st.createdBranch = renamed
					st.mu.Unlock()
					if updater, ok := wtMgr.(worktreeLeaseBranchUpdater); ok {
						updater.UpdateLeaseBranch(lease.ID, renamed)
					}
					s.worktreeSetupTracker.Update(st.sessionID, func(snap *WorktreeSetupSnapshot) {
						snap.Branch = renamed
					})
					s.syncRenamedBranchAcrossSessions(wtPath, lease.Branch, renamed)
				}
			}
		case <-ctx.Done():
			s.cleanupSetupWorktree(st)
			s.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseCancelled, "")
			return
		}
	}

	// Stage 5: Atomically claim turnDispatched under st.mu BEFORE MarkUncancellable/dispatch
	// so Cancel/WorkLocally can never delete the worktree or double-dispatch the initial turn.
	st.mu.Lock()
	if st.cancelled || st.switchingLocal || st.turnDispatched || ctx.Err() != nil {
		st.mu.Unlock()
		s.cleanupSetupWorktree(st)
		s.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseCancelled, "")
		return
	}
	st.turnDispatched = true
	st.mu.Unlock()

	s.worktreeSetupTracker.MarkUncancellable(st.sessionID)
	s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageAgent, WorktreeSetupStatusRunning, "")

	if strings.TrimSpace(st.initialPrompt) != "" {
		if err := s.dispatchWorktreeInitialTurn(context.Background(), st.sessionID, st.initialPrompt, st.initialTurnOpts); err != nil {
			st.mu.Lock()
			st.turnDispatched = false
			st.mu.Unlock()
			s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageAgent, WorktreeSetupStatusFailed, err.Error())
			s.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseFailed, err.Error())
			return
		}
	}
	s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageAgent, WorktreeSetupStatusDone, "")
	s.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseDone, "")
	s.deleteLaunchState(st.sessionID, st)
}

func (s *Service) runWorktreeSetupScriptStage(ctx context.Context, st *worktreeLaunchState, proj Project, wtPath, wtBranch string) bool {
	script, hasScript := FindWorktreeSetupScript(proj.Scripts)
	s.worktreeLaunchMu.Lock()
	pty := s.worktreeSetupPTY
	s.worktreeLaunchMu.Unlock()
	if !hasScript || pty == nil {
		s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSetupScript, WorktreeSetupStatusSkipped, "")
		return true
	}

	s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSetupScript, WorktreeSetupStatusRunning, "")
	runner := NewWorktreeSetupScriptRunner(pty)
	run, err := runner.Start(ctx, WorktreeSetupScriptInput{
		SessionID:    st.sessionID,
		ProjectRoot:  proj.RootPath,
		WorktreePath: wtPath,
		Branch:       wtBranch,
		BaseRef:      strings.TrimSpace(st.strategy.BaseRef),
		Script:       script,
		OnOutputLine: func(line string) {
			s.worktreeSetupTracker.AppendTail(st.sessionID, WorktreeSetupStageSetupScript, line)
		},
	})
	if err != nil {
		s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSetupScript, WorktreeSetupStatusFailed, err.Error())
		if !script.Async {
			st.mu.Lock()
			st.failedSetup = true
			st.mu.Unlock()
			s.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseFailed, err.Error())
			return false
		}
		return true
	}
	st.mu.Lock()
	st.setupTermID = run.TerminalID
	st.mu.Unlock()
	s.worktreeSetupTracker.Update(st.sessionID, func(snap *WorktreeSetupSnapshot) {
		snap.SetupScript = &WorktreeSetupScriptMeta{
			Name:       run.ScriptName,
			Command:    run.Command,
			TerminalID: run.TerminalID,
			Async:      run.Async,
		}
	})

	if run.Async {
		go func() {
			comp := <-run.Done
			if comp.ExitCode != nil && *comp.ExitCode == 0 {
				s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSetupScript, WorktreeSetupStatusDone, "exited with 0")
			} else {
				detail := "setup script failed"
				if comp.ExitCode != nil {
					detail = fmt.Sprintf("exited with %d", *comp.ExitCode)
				}
				s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSetupScript, WorktreeSetupStatusFailed, detail)
			}
		}()
		return true
	}

	select {
	case comp := <-run.Done:
		if ctx.Err() != nil {
			s.cleanupSetupWorktree(st)
			s.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseCancelled, "")
			return false
		}
		if comp.ExitCode == nil || *comp.ExitCode != 0 {
			detail := "setup script exited unexpectedly"
			if comp.ExitCode != nil {
				detail = fmt.Sprintf("Setup script exited with %d", *comp.ExitCode)
			}
			s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSetupScript, WorktreeSetupStatusFailed, detail)
			st.mu.Lock()
			st.failedSetup = true
			st.mu.Unlock()
			s.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseFailed, detail)
			return false
		}
		s.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSetupScript, WorktreeSetupStatusDone, "exited with 0")
		return true
	case <-ctx.Done():
		s.cleanupSetupWorktree(st)
		s.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseCancelled, "")
		return false
	}
}

// CancelWorktreeSetup interrupts an in-progress or failed worktree setup, rolls back the created
// worktree & branch, deletes an empty session, and returns the original prompt for draft restore.
func (s *Service) CancelWorktreeSetup(ctx context.Context, sessionID string) (CancelWorktreeSetupResult, error) {
	sid := strings.TrimSpace(sessionID)
	s.worktreeLaunchMu.Lock()
	st, ok := s.worktreeLaunches[sid]
	s.worktreeLaunchMu.Unlock()
	if !ok {
		return CancelWorktreeSetupResult{Cancelled: false}, nil
	}

	st.mu.Lock()
	if st.turnDispatched || st.cancelled || st.switchingLocal {
		st.mu.Unlock()
		return CancelWorktreeSetupResult{Cancelled: false}, nil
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
	if termID != "" {
		s.worktreeLaunchMu.Lock()
		pty := s.worktreeSetupPTY
		s.worktreeLaunchMu.Unlock()
		if pty != nil {
			pty.Close(termID)
		}
	}
	s.cleanupSetupWorktree(st)
	s.worktreeSetupTracker.Finish(sid, WorktreeSetupPhaseCancelled, "")

	deleted := false
	if sess, _, found := s.FindSession(sid); found && sess.MessageCount == 0 && len(sess.ProviderThreads) == 0 {
		if _, err := s.DeleteSession(ctx, sid); err == nil {
			deleted = true
		}
	}

	s.deleteLaunchState(sid, st)

	return CancelWorktreeSetupResult{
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
	s.worktreeLaunchMu.Lock()
	st, ok := s.worktreeLaunches[sid]
	s.worktreeLaunchMu.Unlock()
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
	projectRoot := st.projectRoot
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
	if termID != "" {
		s.worktreeLaunchMu.Lock()
		pty := s.worktreeSetupPTY
		s.worktreeLaunchMu.Unlock()
		if pty != nil {
			pty.Close(termID)
		}
	}
	s.cleanupSetupWorktree(st)
	s.worktreeSetupTracker.Remove(sid)

	empty := ""
	localBranch := currentGitBranchQuick(ctx, projectRoot)
	if _, _, err := s.UpdateSessionWorkspace(sid, SessionWorkspacePatch{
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
	s.worktreeLaunchMu.Lock()
	st, ok := s.worktreeLaunches[sid]
	s.worktreeLaunchMu.Unlock()
	if !ok {
		return errors.New("no worktree setup state for session")
	}
	st.mu.Lock()
	if st.turnDispatched || st.cancelled || st.switchingLocal || !st.failedSetup || st.createdPath == "" {
		st.mu.Unlock()
		return errors.New("worktree setup cannot be retried")
	}
	st.failedSetup = false
	wtPath := st.createdPath
	wtBranch := st.createdBranch
	projID := st.projectID
	st.mu.Unlock()

	proj, found := s.store.FindProject(projID)
	if !found {
		return ErrProjectNotFound
	}
	retryCtx, cancel := context.WithCancel(context.Background())
	st.mu.Lock()
	st.cancelFn = cancel
	st.doneCh = make(chan struct{})
	st.mu.Unlock()

	s.worktreeSetupTracker.Begin(WorktreeSetupBeginInput{
		SessionID: sid,
		Branch:    wtBranch,
		BaseRef:   st.strategy.BaseRef,
		Stages:    []string{WorktreeSetupStageSetupScript, WorktreeSetupStageAgent},
		Cancel:    cancel,
	})
	s.worktreeSetupTracker.Update(sid, func(snap *WorktreeSetupSnapshot) {
		snap.WorktreePath = wtPath
	})

	go func() {
		defer close(st.doneCh)
		if !s.runWorktreeSetupScriptStage(retryCtx, st, proj, wtPath, wtBranch) {
			return
		}
		s.worktreeSetupTracker.MarkUncancellable(sid)
		s.worktreeSetupTracker.SetStageStatus(sid, WorktreeSetupStageAgent, WorktreeSetupStatusRunning, "")
		if strings.TrimSpace(st.initialPrompt) != "" {
			if err := s.dispatchWorktreeInitialTurn(context.Background(), sid, st.initialPrompt, st.initialTurnOpts); err != nil {
				s.worktreeSetupTracker.SetStageStatus(sid, WorktreeSetupStageAgent, WorktreeSetupStatusFailed, err.Error())
				s.worktreeSetupTracker.Finish(sid, WorktreeSetupPhaseFailed, err.Error())
				return
			}
		}
		st.mu.Lock()
		st.turnDispatched = true
		st.mu.Unlock()
		s.worktreeSetupTracker.SetStageStatus(sid, WorktreeSetupStageAgent, WorktreeSetupStatusDone, "")
		s.worktreeSetupTracker.Finish(sid, WorktreeSetupPhaseDone, "")
	}()
	return nil
}

// ContinueAfterSetupFailure starts the pending Agent turn inside the worktree despite a failed sync setup script.
func (s *Service) ContinueAfterSetupFailure(ctx context.Context, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	s.worktreeLaunchMu.Lock()
	st, ok := s.worktreeLaunches[sid]
	s.worktreeLaunchMu.Unlock()
	if !ok {
		return errors.New("no worktree setup state for session")
	}
	st.mu.Lock()
	if st.turnDispatched || !st.failedSetup || st.createdPath == "" {
		st.mu.Unlock()
		return errors.New("setup is not in a resumable failed state")
	}
	st.turnDispatched = true
	st.failedSetup = false
	prompt := st.initialPrompt
	turnOpts := st.initialTurnOpts
	st.mu.Unlock()

	s.worktreeSetupTracker.SetStageStatus(sid, WorktreeSetupStageAgent, WorktreeSetupStatusRunning, "")
	if strings.TrimSpace(prompt) != "" {
		if err := s.dispatchWorktreeInitialTurn(ctx, sid, prompt, turnOpts); err != nil {
			s.worktreeSetupTracker.SetStageStatus(sid, WorktreeSetupStageAgent, WorktreeSetupStatusFailed, err.Error())
			s.worktreeSetupTracker.Finish(sid, WorktreeSetupPhaseFailed, err.Error())
			return err
		}
	}
	s.worktreeSetupTracker.SetStageStatus(sid, WorktreeSetupStageAgent, WorktreeSetupStatusDone, "")
	s.worktreeSetupTracker.Finish(sid, WorktreeSetupPhaseDone, "")
	s.deleteLaunchState(sid, st)
	return nil
}

func (s *Service) deleteLaunchState(sid string, st *worktreeLaunchState) {
	s.worktreeLaunchMu.Lock()
	if cur, ok := s.worktreeLaunches[sid]; ok && cur == st {
		delete(s.worktreeLaunches, sid)
	}
	s.worktreeLaunchMu.Unlock()
}

func gitBranchExistsLocal(repoRoot, branch string) bool {
	if strings.TrimSpace(repoRoot) == "" || strings.TrimSpace(branch) == "" {
		return false
	}
	cmd := exec.Command("git", "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	cmd.Dir = repoRoot
	return cmd.Run() == nil
}

func (s *Service) cleanupSetupWorktree(st *worktreeLaunchState) {
	st.mu.Lock()
	leaseID := st.createdLeaseID
	branch := st.createdBranch
	createdNewBranch := st.createdNewBranch
	projectRoot := st.projectRoot
	st.createdLeaseID = ""
	st.createdPath = ""
	st.createdNewBranch = false
	st.mu.Unlock()

	if leaseID != "" && s.Worktrees() != nil {
		_ = s.Worktrees().Release(context.Background(), leaseID, true)
	}
	// Only delete the branch if this setup actually created it; NEVER delete pre-existing user branches!
	if createdNewBranch && branch != "" && projectRoot != "" {
		s.deleteBranchBestEffort(projectRoot, branch)
	}
}

func (s *Service) deleteBranchBestEffort(repoRoot, branch string) {
	cmd := exec.Command("git", "branch", "-D", "--", branch)
	cmd.Dir = repoRoot
	_ = cmd.Run()
}

func (s *Service) dispatchWorktreeInitialTurn(ctx context.Context, sessionID, prompt string, opts TurnOptions) error {
	if s.worktreeTurnDispatcher != nil {
		return s.worktreeTurnDispatcher(ctx, sessionID, prompt, opts)
	}
	_, _, err := s.StartTurnWithOptions(ctx, sessionID, prompt, opts)
	return err
}

func (s *Service) resolveWorktreeBranchGenerator(cwd string) WorktreeBranchTextGenFunc {
	if s.worktreeBranchGenerator != nil {
		return s.worktreeBranchGenerator
	}
	// Use host Claude fast text-gen when Claude CLI is installed and authenticated.
	status := s.ClaudeStatus(context.Background())
	if !status.Installed || status.AuthStatus != "authenticated" {
		return nil
	}
	return func(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
		res, err := s.GenerateClaudeText(ctx, ClaudeTextGenRequest{
			Kind:              ClaudeTextGenKindBranch,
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
	candidate := newBranch
	for attempt := 0; attempt < 20; attempt++ {
		if attempt > 0 {
			if exactName {
				return "", fmt.Errorf("branch %q already exists", newBranch)
			}
			candidate = fmt.Sprintf("%s-%d", newBranch, attempt+1)
		}
		cmd := exec.CommandContext(ctx, "git", "branch", "-m", "--", oldBranch, candidate)
		cmd.Dir = worktreePath
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err == nil {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("could not rename branch %q to %q", oldBranch, newBranch)
}

func (s *Service) syncRenamedBranchAcrossSessions(worktreePath, oldBranch, newBranch string) {
	sessions := s.store.ListSessionsByWorktreePath(worktreePath, true)
	for _, sess := range sessions {
		if sess.Branch == oldBranch || sess.Branch == "" {
			old := sess.Branch
			wt := sess.WorktreePath
			_, _, _ = s.UpdateSessionWorkspace(sess.ID, SessionWorkspacePatch{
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
	cmd := exec.CommandContext(c, "git", "symbolic-ref", "--quiet", "--short", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
