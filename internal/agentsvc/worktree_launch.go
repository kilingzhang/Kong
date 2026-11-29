//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
)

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
	s.wt.worktreeLaunchMu.Lock()
	s.wt.worktreeSetupPTY = pty
	s.wt.worktreeLaunchMu.Unlock()
}

// SetOnWorktreeSetupChanged registers a listener for live WorktreeSetupSnapshot updates.
func (s *Service) SetOnWorktreeSetupChanged(cb func(sessionID string, snap *WorktreeSetupSnapshot)) {
	s.wt.worktreeLaunchMu.Lock()
	s.wt.onWorktreeSetupChanged = cb
	s.wt.worktreeLaunchMu.Unlock()
}

// WorktreeSetupSnapshot returns the active or recently-retained worktree setup snapshot for sessionID.
func (s *Service) WorktreeSetupSnapshot(sessionID string) *WorktreeSetupSnapshot {
	if s.wt.worktreeSetupTracker == nil {
		return nil
	}
	return s.wt.worktreeSetupTracker.Get(strings.TrimSpace(sessionID))
}

// FindProject looks up an active project by ID.
func (s *Service) FindProject(projectID string) (Project, bool) {
	if s == nil || s.store == nil {
		return Project{}, false
	}
	return s.store.FindProject(projectID)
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
		s.wt.worktreeLaunchMu.Lock()
		if s.wt.worktreeLaunches == nil {
			s.wt.worktreeLaunches = make(map[string]*worktreeLaunchState)
		}
		s.wt.worktreeLaunches[sess.ID] = st
		s.wt.worktreeLaunchMu.Unlock()

		s.wt.worktreeSetupTracker.Begin(WorktreeSetupBeginInput{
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
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageFetch, WorktreeSetupStatusRunning, "")
	} else {
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageFetch, WorktreeSetupStatusSkipped, "")
	}

	// Stage 2: Checkout (+ Stage 3 Submodules)
	s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageCheckout, WorktreeSetupStatusRunning, "")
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
			s.wt.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseCancelled, "")
			return
		}
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageCheckout, WorktreeSetupStatusFailed, err.Error())
		s.wt.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseFailed, err.Error())
		s.deleteLaunchState(st.sessionID, st)
		return
	}

	if st.strategy.StartFromOrigin {
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageFetch, WorktreeSetupStatusDone, "")
	}
	s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageCheckout, WorktreeSetupStatusDone, "")
	if resolved.WorktreeSubmodules == WorktreeSubmodulesNone {
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSubmodules, WorktreeSetupStatusSkipped, "none")
	} else {
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSubmodules, WorktreeSetupStatusDone, resolved.WorktreeSubmodules)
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
		s.wt.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseCancelled, "")
		return
	}

	wtPath := lease.Path
	wtLeaseID := lease.ID
	wtBranch := lease.Branch
	s.wt.worktreeSetupTracker.Update(st.sessionID, func(snap *WorktreeSetupSnapshot) {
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
					s.wt.worktreeSetupTracker.Update(st.sessionID, func(snap *WorktreeSetupSnapshot) {
						snap.Branch = renamed
					})
					s.syncRenamedBranchAcrossSessions(wtPath, lease.Branch, renamed)
				}
			}
		case <-ctx.Done():
			s.cleanupSetupWorktree(st)
			s.wt.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseCancelled, "")
			return
		}
	}

	// Stage 5: Atomically claim turnDispatched under st.mu BEFORE MarkUncancellable/dispatch
	// so Cancel/WorkLocally can never delete the worktree or double-dispatch the initial turn.
	st.mu.Lock()
	if st.cancelled || st.switchingLocal || st.turnDispatched || ctx.Err() != nil {
		st.mu.Unlock()
		s.cleanupSetupWorktree(st)
		s.wt.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseCancelled, "")
		return
	}
	st.turnDispatched = true
	st.mu.Unlock()

	s.wt.worktreeSetupTracker.MarkUncancellable(st.sessionID)
	s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageAgent, WorktreeSetupStatusRunning, "")

	if strings.TrimSpace(st.initialPrompt) != "" {
		if err := s.dispatchWorktreeInitialTurn(context.Background(), st.sessionID, st.initialPrompt, st.initialTurnOpts); err != nil {
			st.mu.Lock()
			st.turnDispatched = false
			st.mu.Unlock()
			s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageAgent, WorktreeSetupStatusFailed, err.Error())
			s.wt.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseFailed, err.Error())
			return
		}
	}
	s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageAgent, WorktreeSetupStatusDone, "")
	s.wt.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseDone, "")
	s.deleteLaunchState(st.sessionID, st)
}

func (s *Service) runWorktreeSetupScriptStage(ctx context.Context, st *worktreeLaunchState, proj Project, wtPath, wtBranch string) bool {
	script, hasScript := FindWorktreeSetupScript(proj.Scripts)
	s.wt.worktreeLaunchMu.Lock()
	pty := s.wt.worktreeSetupPTY
	s.wt.worktreeLaunchMu.Unlock()
	if !hasScript || pty == nil {
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSetupScript, WorktreeSetupStatusSkipped, "")
		return true
	}

	s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSetupScript, WorktreeSetupStatusRunning, "")
	runner := NewWorktreeSetupScriptRunner(pty)
	run, err := runner.Start(ctx, WorktreeSetupScriptInput{
		SessionID:    st.sessionID,
		ProjectRoot:  proj.RootPath,
		WorktreePath: wtPath,
		Branch:       wtBranch,
		BaseRef:      strings.TrimSpace(st.strategy.BaseRef),
		Script:       script,
		OnOutputLine: func(line string) {
			s.wt.worktreeSetupTracker.AppendTail(st.sessionID, WorktreeSetupStageSetupScript, line)
		},
	})
	if err != nil {
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSetupScript, WorktreeSetupStatusFailed, err.Error())
		if !script.Async {
			st.mu.Lock()
			st.failedSetup = true
			st.mu.Unlock()
			s.wt.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseFailed, err.Error())
			return false
		}
		return true
	}
	st.mu.Lock()
	st.setupTermID = run.TerminalID
	st.mu.Unlock()
	s.wt.worktreeSetupTracker.Update(st.sessionID, func(snap *WorktreeSetupSnapshot) {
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
				s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSetupScript, WorktreeSetupStatusDone, "exited with 0")
			} else {
				detail := "setup script failed"
				if comp.ExitCode != nil {
					detail = fmt.Sprintf("exited with %d", *comp.ExitCode)
				}
				s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSetupScript, WorktreeSetupStatusFailed, detail)
			}
		}()
		return true
	}

	select {
	case comp := <-run.Done:
		if ctx.Err() != nil {
			s.cleanupSetupWorktree(st)
			s.wt.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseCancelled, "")
			return false
		}
		if comp.ExitCode == nil || *comp.ExitCode != 0 {
			detail := "setup script exited unexpectedly"
			if comp.ExitCode != nil {
				detail = fmt.Sprintf("Setup script exited with %d", *comp.ExitCode)
			}
			s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSetupScript, WorktreeSetupStatusFailed, detail)
			st.mu.Lock()
			st.failedSetup = true
			st.mu.Unlock()
			s.wt.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseFailed, detail)
			return false
		}
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, WorktreeSetupStageSetupScript, WorktreeSetupStatusDone, "exited with 0")
		return true
	case <-ctx.Done():
		s.cleanupSetupWorktree(st)
		s.wt.worktreeSetupTracker.Finish(st.sessionID, WorktreeSetupPhaseCancelled, "")
		return false
	}
}
