//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"path/filepath"
	"strings"
	"sync"
)

type worktreeLaunchState struct {
	mu              sync.Mutex
	sessionID       string
	projectID       string
	projectRoot     string
	strategy        agentproto.WorkspaceStrategy
	initialPrompt   string
	initialTurnOpts agentproto.TurnOptions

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
	WorktreeSettingsSnapshot() agentproto.WorktreeSettings
	UpdateWorktreeSettingsSnapshot(agentproto.WorktreeSettings) (agentproto.WorktreeSettings, error)
	ResolveWorktreeSettingsForProject(projectID string) agentproto.ResolvedWorktreeSettings
}

// ErrWorkspaceConflict is returned when an optimistic CAS workspace update detects a concurrent change.
var ErrWorkspaceConflict = errors.New("session workspace changed concurrently")

func (s *Store) updateSessionWorkspace(sessionID string, patch agentproto.SessionWorkspacePatch, leasePath func(string) string) (agentproto.Session, agentproto.IndexSnapshot, error) {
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
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	target := &s.sessions[idx]

	if patch.ExpectedWorktreePath != nil && strings.TrimSpace(target.WorktreePath) != strings.TrimSpace(*patch.ExpectedWorktreePath) {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrWorkspaceConflict
	}
	if patch.ExpectedBranch != nil && strings.TrimSpace(target.Branch) != strings.TrimSpace(*patch.ExpectedBranch) {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrWorkspaceConflict
	}

	prev := agentproto.CloneSession(*target)
	if patch.WorktreePath != nil {
		previousPath := target.WorktreePath
		if leasePath != nil && target.WorktreeLeaseID != "" {
			if resolved := leasePath(target.WorktreeLeaseID); resolved != "" {
				previousPath = resolved
			}
		}
		if normalizeWorktreePathKey(previousPath) != normalizeWorktreePathKey(*patch.WorktreePath) {
			if patch.WorktreeLeaseID == nil {
				target.WorktreeLeaseID = ""
			}
			if patch.TaskFolderRoot == nil {
				target.TaskFolderRoot = ""
			}
		}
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
	if err := s.saveSessionLocked(idx); err != nil {
		s.sessions[idx] = prev
		s.revision--
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	return agentproto.CloneSession(*target), s.snapshotLocked(), nil
}

// ListSessionsByWorktreePath returns all sessions (optionally including archived) bound to worktreePath.
func (s *Store) ListSessionsByWorktreePath(worktreePath string, includeArchived bool) []agentproto.Session {
	want := normalizeWorktreePathKey(worktreePath)
	if want == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []agentproto.Session
	for _, sess := range s.sessions {
		isArchived := sess.ArchivedAt != nil || sess.Status == "archived"
		if isArchived && !includeArchived {
			continue
		}
		if normalizeWorktreePathKey(sess.WorktreePath) == want {
			out = append(out, agentproto.CloneSession(sess))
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
func (s *Service) SetOnWorktreeSetupChanged(cb func(sessionID string, snap *agentproto.WorktreeSetupSnapshot)) {
	s.wt.worktreeLaunchMu.Lock()
	s.wt.onWorktreeSetupChanged = cb
	s.wt.worktreeLaunchMu.Unlock()
}

// WorktreeSetupSnapshot returns the active or recently-retained worktree setup snapshot for sessionID.
func (s *Service) WorktreeSetupSnapshot(sessionID string) *agentproto.WorktreeSetupSnapshot {
	if s.wt.worktreeSetupTracker == nil {
		return nil
	}
	return s.wt.worktreeSetupTracker.Get(strings.TrimSpace(sessionID))
}

// FindProject looks up an active project by ID.
func (s *Service) FindProject(projectID string) (agentproto.Project, bool) {
	if s == nil || s.store == nil {
		return agentproto.Project{}, false
	}
	return s.store.FindProject(projectID)
}

// UpdateSessionWorkspace atomically updates a session's workspace/branch fields and broadcasts the index snapshot.
func (s *Service) UpdateSessionWorkspace(sessionID string, patch agentproto.SessionWorkspacePatch) (agentproto.Session, agentproto.IndexSnapshot, error) {
	sess, snap, err := s.store.updateSessionWorkspace(sessionID, patch, func(leaseID string) string {
		if manager := s.Worktrees(); manager != nil {
			if lease, ok := manager.Get(leaseID); ok {
				return strings.TrimSpace(lease.Path)
			}
		}
		return ""
	})
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return sess, snap, nil
}

// ResolveWorktreeSettings resolves effective WorktreeSettings for projectID.
func (s *Service) ResolveWorktreeSettings(projectID string) agentproto.ResolvedWorktreeSettings {
	if mgr := s.Worktrees(); mgr != nil {
		if holder, ok := mgr.(worktreeSettingsHolder); ok {
			return holder.ResolveWorktreeSettingsForProject(projectID)
		}
	}
	def := agentproto.DefaultWorktreeSettings()
	return agentproto.ResolvedWorktreeSettings{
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
func (s *Service) WorktreeSettings() agentproto.WorktreeSettings {
	if mgr := s.Worktrees(); mgr != nil {
		if holder, ok := mgr.(worktreeSettingsHolder); ok {
			return holder.WorktreeSettingsSnapshot()
		}
	}
	return agentproto.DefaultWorktreeSettings()
}

// UpdateWorktreeSettings persists host-wide WorktreeSettings.
func (s *Service) UpdateWorktreeSettings(next agentproto.WorktreeSettings) (agentproto.WorktreeSettings, error) {
	if mgr := s.Worktrees(); mgr != nil {
		if holder, ok := mgr.(worktreeSettingsHolder); ok {
			return holder.UpdateWorktreeSettingsSnapshot(next)
		}
	}
	return next, errors.New("worktree manager does not support persisted settings")
}

// LaunchSessionWithWorkspace creates a session and starts its workspace setup according to opts.Strategy.
func (s *Service) LaunchSessionWithWorkspace(ctx context.Context, opts agentproto.LaunchSessionWithWorkspaceOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	strategy := opts.Strategy
	if strategy.Type == "" {
		strategy.Type = agentproto.WorkspaceStrategyLocal
	}

	createOpts := opts.Create
	if strategy.Type == agentproto.WorkspaceStrategyExistingWorktree && automaticTaskSelection(createOpts) && strings.TrimSpace(strategy.WorktreePath) == "" {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("checkout path is required")
	}
	var preparedLease *WorktreeLease
	if strategy.Type == agentproto.WorkspaceStrategyWorktree && automaticTaskSelection(createOpts) {
		var err error
		createOpts, preparedLease, err = s.prepareTaskWorktree(ctx, createOpts, strategy)
		if err != nil {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, err
		}
		strategy.Type = agentproto.WorkspaceStrategyExistingWorktree
		strategy.WorktreePath = preparedLease.Path
		strategy.Branch = preparedLease.Branch
	}
	if strategy.Type == agentproto.WorkspaceStrategyExistingWorktree && strings.TrimSpace(strategy.WorktreePath) != "" {
		createOpts.WorktreePath = strings.TrimSpace(strategy.WorktreePath)
	}
	sess, snap, err := s.CreateSessionWithContext(ctx, createOpts)
	if err != nil {
		if preparedLease != nil {
			_ = s.ReleaseWorktree(ctx, preparedLease.ID, true)
		}
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	proj, ok := s.store.FindProject(sess.ProjectID)
	if !ok {
		return sess, snap, ErrProjectNotFound
	}
	if preparedLease != nil {
		st := &worktreeLaunchState{sessionID: sess.ID, projectID: proj.ID, projectRoot: proj.RootPath, strategy: opts.Strategy}
		s.wt.worktreeSetupTracker.Begin(WorktreeSetupBeginInput{SessionID: sess.ID, Branch: preparedLease.Branch, Stages: []string{agentproto.WorktreeSetupStageSetupScript}})
		if !s.runWorktreeSetupScriptStage(ctx, st, proj, preparedLease.Path, preparedLease.Branch) {
			return sess, snap, errors.New("task worktree setup failed")
		}
		s.wt.worktreeSetupTracker.Finish(sess.ID, agentproto.WorktreeSetupPhaseDone, "")
	}

	switch strategy.Type {
	case agentproto.WorkspaceStrategyLocal:
		if b := currentGitBranchQuick(ctx, proj.RootPath); b != "" {
			sess, snap, _ = s.UpdateSessionWorkspace(sess.ID, agentproto.SessionWorkspacePatch{Branch: &b})
		}
		if strings.TrimSpace(opts.InitialPrompt) != "" {
			if err := s.dispatchWorktreeInitialTurn(ctx, sess.ID, opts.InitialPrompt, opts.InitialTurnOpts); err != nil {
				return sess, snap, err
			}
		}
		return sess, snap, nil

	case agentproto.WorkspaceStrategyExistingWorktree:
		wtPath := strings.TrimSpace(strategy.WorktreePath)
		br := strings.TrimSpace(strategy.Branch)
		if br == "" && wtPath != "" {
			br = currentGitBranchQuick(ctx, wtPath)
		}
		if wtPath != "" || br != "" {
			sess, snap, _ = s.UpdateSessionWorkspace(sess.ID, agentproto.SessionWorkspacePatch{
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

	case agentproto.WorkspaceStrategyWorktree:
		return s.beginAsyncWorktreeSetup(sess, snap, proj, strategy, opts.InitialPrompt, opts.InitialTurnOpts)

	default:
		return sess, snap, fmt.Errorf("unsupported workspace strategy %q", strategy.Type)
	}
}

func (s *Service) beginAsyncWorktreeSetup(
	sess agentproto.Session,
	snap agentproto.IndexSnapshot,
	proj agentproto.Project,
	strategy agentproto.WorkspaceStrategy,
	initialPrompt string,
	initialTurnOpts agentproto.TurnOptions,
) (agentproto.Session, agentproto.IndexSnapshot, error) {
	if s.Worktrees() == nil {
		return sess, snap, errors.New("worktree manager is unavailable")
	}
	prepCtx, cancel := context.WithCancel(context.Background())
	st := &worktreeLaunchState{
		sessionID:       sess.ID,
		projectID:       proj.ID,
		projectRoot:     proj.RootPath,
		strategy:        strategy,
		initialPrompt:   initialPrompt,
		initialTurnOpts: initialTurnOpts,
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
		Stages:    agentproto.WorktreeSetupStageOrder,
		Cancel:    cancel,
	})

	go s.runAsyncWorktreeSetup(prepCtx, st, proj)
	return sess, snap, nil
}

func (s *Service) runAsyncWorktreeSetup(ctx context.Context, st *worktreeLaunchState, proj agentproto.Project) {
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
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageFetch, agentproto.WorktreeSetupStatusRunning, "")
	} else {
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageFetch, agentproto.WorktreeSetupStatusSkipped, "")
	}

	// Stage 2: Checkout (+ Stage 3 Submodules)
	s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageCheckout, agentproto.WorktreeSetupStatusRunning, "")
	wtMgr := s.Worktrees()
	branchExistedBefore := gitBranchExistsLocal(proj.RootPath, branch)
	lease, err := wtMgr.Acquire(ctx, WorktreeAcquireOptions{
		ProjectID:         proj.ID,
		ProjectRoot:       proj.RootPath,
		SessionID:         st.sessionID,
		Origin:            agentproto.WorktreeOriginSession,
		Branch:            branch,
		BaseRef:           strings.TrimSpace(st.strategy.BaseRef),
		StartFromOrigin:   st.strategy.StartFromOrigin,
		UseBranchHashPath: true,
	})
	if err != nil {
		if ctx.Err() != nil {
			s.wt.worktreeSetupTracker.Finish(st.sessionID, agentproto.WorktreeSetupPhaseCancelled, "")
			if !s.closed.Load() {
				s.triggerSessionWakeOnDone(st.sessionID, "interrupted", "Worktree setup cancelled.")
			}
			return
		}
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageCheckout, agentproto.WorktreeSetupStatusFailed, err.Error())
		s.wt.worktreeSetupTracker.Finish(st.sessionID, agentproto.WorktreeSetupPhaseFailed, err.Error())
		s.deleteLaunchState(st.sessionID, st)
		s.triggerSessionWakeOnDone(st.sessionID, "failed", err.Error())
		return
	}

	if st.strategy.StartFromOrigin {
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageFetch, agentproto.WorktreeSetupStatusDone, "")
	}
	s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageCheckout, agentproto.WorktreeSetupStatusDone, "")
	if resolved.WorktreeSubmodules == agentproto.WorktreeSubmodulesNone {
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageSubmodules, agentproto.WorktreeSetupStatusSkipped, "none")
	} else {
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageSubmodules, agentproto.WorktreeSetupStatusDone, resolved.WorktreeSubmodules)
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
		s.wt.worktreeSetupTracker.Finish(st.sessionID, agentproto.WorktreeSetupPhaseCancelled, "")
		if !s.closed.Load() {
			s.triggerSessionWakeOnDone(st.sessionID, "interrupted", "Worktree setup cancelled.")
		}
		return
	}

	wtPath := lease.Path
	wtLeaseID := lease.ID
	wtBranch := lease.Branch
	s.wt.worktreeSetupTracker.Update(st.sessionID, func(snap *agentproto.WorktreeSetupSnapshot) {
		snap.WorktreePath = wtPath
		snap.Branch = wtBranch
	})
	_, _, _ = s.UpdateSessionWorkspace(st.sessionID, agentproto.SessionWorkspacePatch{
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
					s.wt.worktreeSetupTracker.Update(st.sessionID, func(snap *agentproto.WorktreeSetupSnapshot) {
						snap.Branch = renamed
					})
					s.syncRenamedBranchAcrossSessions(wtPath, lease.Branch, renamed)
				}
			}
		case <-ctx.Done():
			s.cleanupSetupWorktree(st)
			s.wt.worktreeSetupTracker.Finish(st.sessionID, agentproto.WorktreeSetupPhaseCancelled, "")
			if !s.closed.Load() {
				s.triggerSessionWakeOnDone(st.sessionID, "interrupted", "Worktree setup cancelled.")
			}
			return
		}
	}

	// Stage 5: Atomically claim turnDispatched under st.mu BEFORE MarkUncancellable/dispatch
	// so Cancel/WorkLocally can never delete the worktree or double-dispatch the initial turn.
	st.mu.Lock()
	if st.cancelled || st.switchingLocal || st.turnDispatched || ctx.Err() != nil {
		st.mu.Unlock()
		s.cleanupSetupWorktree(st)
		s.wt.worktreeSetupTracker.Finish(st.sessionID, agentproto.WorktreeSetupPhaseCancelled, "")
		if !s.closed.Load() {
			s.triggerSessionWakeOnDone(st.sessionID, "interrupted", "Worktree setup cancelled.")
		}
		return
	}
	st.turnDispatched = true
	st.mu.Unlock()

	s.wt.worktreeSetupTracker.MarkUncancellable(st.sessionID)
	s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageAgent, agentproto.WorktreeSetupStatusRunning, "")

	if strings.TrimSpace(st.initialPrompt) != "" {
		if err := s.dispatchWorktreeInitialTurn(context.Background(), st.sessionID, st.initialPrompt, st.initialTurnOpts); err != nil {
			st.mu.Lock()
			st.turnDispatched = false
			st.mu.Unlock()
			s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageAgent, agentproto.WorktreeSetupStatusFailed, err.Error())
			s.wt.worktreeSetupTracker.Finish(st.sessionID, agentproto.WorktreeSetupPhaseFailed, err.Error())
			s.triggerSessionWakeOnDone(st.sessionID, "failed", err.Error())
			return
		}
	}
	s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageAgent, agentproto.WorktreeSetupStatusDone, "")
	s.wt.worktreeSetupTracker.Finish(st.sessionID, agentproto.WorktreeSetupPhaseDone, "")
	s.deleteLaunchState(st.sessionID, st)
}

func (s *Service) runWorktreeSetupScriptStage(ctx context.Context, st *worktreeLaunchState, proj agentproto.Project, wtPath, wtBranch string) bool {
	script, hasScript := FindWorktreeSetupScript(proj.Scripts)
	s.wt.worktreeLaunchMu.Lock()
	pty := s.wt.worktreeSetupPTY
	s.wt.worktreeLaunchMu.Unlock()
	if !hasScript || pty == nil {
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageSetupScript, agentproto.WorktreeSetupStatusSkipped, "")
		return true
	}

	s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageSetupScript, agentproto.WorktreeSetupStatusRunning, "")
	runner := NewWorktreeSetupScriptRunner(pty)
	run, err := runner.Start(ctx, WorktreeSetupScriptInput{
		SessionID:    st.sessionID,
		ProjectRoot:  proj.RootPath,
		WorktreePath: wtPath,
		Branch:       wtBranch,
		BaseRef:      strings.TrimSpace(st.strategy.BaseRef),
		Script:       script,
		OnOutputLine: func(line string) {
			s.wt.worktreeSetupTracker.AppendTail(st.sessionID, agentproto.WorktreeSetupStageSetupScript, line)
		},
	})
	if err != nil {
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageSetupScript, agentproto.WorktreeSetupStatusFailed, err.Error())
		if !script.Async {
			st.mu.Lock()
			st.failedSetup = true
			st.mu.Unlock()
			s.wt.worktreeSetupTracker.Finish(st.sessionID, agentproto.WorktreeSetupPhaseFailed, err.Error())
			s.triggerSessionWakeOnDone(st.sessionID, "failed", err.Error())
			return false
		}
		return true
	}
	st.mu.Lock()
	st.setupTermID = run.TerminalID
	st.mu.Unlock()
	s.wt.worktreeSetupTracker.Update(st.sessionID, func(snap *agentproto.WorktreeSetupSnapshot) {
		snap.SetupScript = &agentproto.WorktreeSetupScriptMeta{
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
				s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageSetupScript, agentproto.WorktreeSetupStatusDone, "exited with 0")
			} else {
				detail := "setup script failed"
				if comp.ExitCode != nil {
					detail = fmt.Sprintf("exited with %d", *comp.ExitCode)
				}
				s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageSetupScript, agentproto.WorktreeSetupStatusFailed, detail)
			}
		}()
		return true
	}

	select {
	case comp := <-run.Done:
		if ctx.Err() != nil {
			s.cleanupSetupWorktree(st)
			s.wt.worktreeSetupTracker.Finish(st.sessionID, agentproto.WorktreeSetupPhaseCancelled, "")
			if !s.closed.Load() {
				s.triggerSessionWakeOnDone(st.sessionID, "interrupted", "Worktree setup cancelled.")
			}
			return false
		}
		if comp.ExitCode == nil || *comp.ExitCode != 0 {
			detail := "setup script exited unexpectedly"
			if comp.ExitCode != nil {
				detail = fmt.Sprintf("Setup script exited with %d", *comp.ExitCode)
			}
			s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageSetupScript, agentproto.WorktreeSetupStatusFailed, detail)
			st.mu.Lock()
			st.failedSetup = true
			st.mu.Unlock()
			s.wt.worktreeSetupTracker.Finish(st.sessionID, agentproto.WorktreeSetupPhaseFailed, detail)
			s.triggerSessionWakeOnDone(st.sessionID, "failed", detail)
			return false
		}
		s.wt.worktreeSetupTracker.SetStageStatus(st.sessionID, agentproto.WorktreeSetupStageSetupScript, agentproto.WorktreeSetupStatusDone, "exited with 0")
		return true
	case <-ctx.Done():
		s.cleanupSetupWorktree(st)
		s.wt.worktreeSetupTracker.Finish(st.sessionID, agentproto.WorktreeSetupPhaseCancelled, "")
		if !s.closed.Load() {
			s.triggerSessionWakeOnDone(st.sessionID, "interrupted", "Worktree setup cancelled.")
		}
		return false
	}
}
