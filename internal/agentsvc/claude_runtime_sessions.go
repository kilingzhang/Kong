//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// StartClaudeLoginForInstance launches `claude auth login` scoped to a specific Claude instance.
func (s *Service) StartClaudeLoginForInstance(ctx context.Context, instanceID string) (agentproto.ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	instID := strings.TrimSpace(instanceID)
	if instID == "" {
		s.claude.mu.Lock()
		instID = normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)
		s.claude.mu.Unlock()
	} else {
		instID = normalizeClaudeInstanceID(instID)
	}
	binPath := s.ResolveClaudeBinaryPath(ctx)
	if binPath == "" {
		return s.ClaudeStatusForInstance(ctx, instID), errors.New("Claude Code CLI (`claude`) is not installed.")
	}

	cfg := s.ClaudeConfigForInstance(instID)
	cfgDir := s.ResolveClaudeConfigDirForInstance(instID)

	s.claude.mu.Lock()
	if s.claude.loginFlow != nil && s.claude.loginFlow.cancel != nil {
		s.claude.loginFlow.cancel()
		s.claude.loginFlow = nil
	}
	flowID := fmt.Sprintf("claude-auth-%d", time.Now().UnixNano())
	flowCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	s.claude.loginFlow = &activeClaudeLoginFlow{flowID: flowID, cancel: cancel}
	s.claude.authState = agentproto.ClaudeAuthState{
		Phase:   agentproto.ClaudeAuthPhaseStarting,
		FlowID:  flowID,
		Message: "Starting Claude Code sign-in...",
	}
	s.claude.mu.Unlock()

	s.maybeBroadcastClaudeStatus(ctx)

	baseEnv, _ := s.buildBaseEnvironment(ctx)
	cmd := exec.CommandContext(flowCtx, binPath, "auth", "login")
	hideCmdWindow(cmd)
	cmd.Env = BuildClaudeProbeEnvWithConfigured(baseEnv, cfg.Env, cfgDir, "")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		s.finishClaudeLoginFlow(flowID, agentproto.ClaudeAuthPhaseFailed, "", err.Error())
		return s.maybeBroadcastClaudeStatus(ctx), err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdout.Close()
		s.finishClaudeLoginFlow(flowID, agentproto.ClaudeAuthPhaseFailed, "", err.Error())
		return s.maybeBroadcastClaudeStatus(ctx), err
	}
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		s.finishClaudeLoginFlow(flowID, agentproto.ClaudeAuthPhaseFailed, "", err.Error())
		return s.maybeBroadcastClaudeStatus(ctx), err
	}

	scanPipe := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			if u := claudeAuthURLRE.FindString(line); u != "" {
				s.claude.mu.Lock()
				if s.claude.loginFlow != nil && s.claude.loginFlow.flowID == flowID {
					s.claude.authState = agentproto.ClaudeAuthState{
						Phase:            agentproto.ClaudeAuthPhaseWaiting,
						FlowID:           flowID,
						AuthorizationURL: u,
						Message:          "Complete sign-in in your browser.",
					}
				}
				s.claude.mu.Unlock()
				s.maybeBroadcastClaudeStatus(context.Background())
			}
		}
	}

	go func() {
		donePipes := make(chan struct{}, 2)
		go func() { scanPipe(stdout); donePipes <- struct{}{} }()
		go func() { scanPipe(stderr); donePipes <- struct{}{} }()
		<-donePipes
		<-donePipes
		waitErr := cmd.Wait()
		if flowCtx.Err() == context.Canceled {
			s.finishClaudeLoginFlow(flowID, agentproto.ClaudeAuthPhaseCancelled, "", "Sign-in cancelled.")
			return
		}
		if waitErr != nil {
			s.finishClaudeLoginFlow(flowID, agentproto.ClaudeAuthPhaseFailed, "", waitErr.Error())
			return
		}
		s.finishClaudeLoginFlow(flowID, agentproto.ClaudeAuthPhaseSucceeded, "", "Signed in to Claude Code.")
		s.claude.mu.Lock()
		s.cancelClaudeStatusRefreshLocked(instID)
		s.claude.mu.Unlock()
		_, _ = s.RefreshClaudeStatusForInstance(context.Background(), instID, true)
	}()

	return s.ClaudeStatusForInstance(ctx, instID), nil
}

func (s *Service) finishClaudeLoginFlow(flowID, phase, authURL, msg string) {
	s.claude.mu.Lock()
	if s.claude.loginFlow != nil && s.claude.loginFlow.flowID == flowID {
		s.claude.loginFlow = nil
	}
	s.claude.authState = agentproto.ClaudeAuthState{
		Phase:            phase,
		FlowID:           flowID,
		AuthorizationURL: authURL,
		Message:          msg,
	}
	s.claude.mu.Unlock()
	s.maybeBroadcastClaudeStatus(context.Background())
}

// CancelClaudeLogin cancels an in-flight `claude auth login` process.
func (s *Service) CancelClaudeLogin(ctx context.Context) (agentproto.ClaudeStatus, error) {
	s.claude.mu.Lock()
	flow := s.claude.loginFlow
	s.claude.loginFlow = nil
	s.claude.authState = agentproto.ClaudeAuthState{
		Phase:   agentproto.ClaudeAuthPhaseCancelled,
		Message: "Sign-in cancelled.",
	}
	s.claude.mu.Unlock()
	if flow != nil && flow.cancel != nil {
		flow.cancel()
	}
	return s.maybeBroadcastClaudeStatus(ctx), nil
}

// LogoutClaude runs `claude auth logout`, closes active Claude sessions, and refreshes status.
func (s *Service) LogoutClaude(ctx context.Context) (agentproto.ClaudeStatus, error) {
	return s.LogoutClaudeForInstance(ctx, "")
}

// LogoutClaudeForInstance runs `claude auth logout` scoped to a specific Claude instance.
func (s *Service) LogoutClaudeForInstance(ctx context.Context, instanceID string) (agentproto.ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	instID := strings.TrimSpace(instanceID)
	if instID == "" {
		s.claude.mu.Lock()
		instID = normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)
		s.claude.mu.Unlock()
	} else {
		instID = normalizeClaudeInstanceID(instID)
	}
	binPath := s.ResolveClaudeBinaryPath(ctx)
	cfg := s.ClaudeConfigForInstance(instID)
	cfgDir := s.ResolveClaudeConfigDirForInstance(instID)
	if binPath != "" {
		baseEnv, _ := s.buildBaseEnvironment(ctx)
		cmdCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		cmd := exec.CommandContext(cmdCtx, binPath, "auth", "logout")
		hideCmdWindow(cmd)
		cmd.Env = BuildClaudeProbeEnvWithConfigured(baseEnv, cfg.Env, cfgDir, "")
		_ = cmd.Run()
		cancel()
	}
	s.claude.mu.Lock()
	activeID := normalizeClaudeInstanceID(s.claude.cfg.ActiveInstanceID)
	s.cancelClaudeStatusRefreshLocked(instID)
	delete(s.claude.probesByInstance, instID)
	if instID == activeID {
		s.claude.cachedProbe = nil
		s.claude.probedKey = ""
		s.claude.probedAt = time.Time{}
		s.claude.authState = agentproto.ClaudeAuthState{Phase: agentproto.ClaudeAuthPhaseIdle}
		s.saveClaudeConfigLocked()
	}
	s.claude.mu.Unlock()

	st, _ := s.RefreshClaudeStatusForInstance(ctx, instID, true)
	if instID == activeID {
		return s.maybeBroadcastClaudeStatus(ctx), nil
	}
	return st, nil
}

// ListClaudeSkills returns managed, user, project, plugin, and active extension Claude Code skills discovered for cwd.
func (s *Service) ListClaudeSkills(ctx context.Context, cwd string) ([]agentproto.SkillMeta, error) {
	return s.ListClaudeSkillsForInstance(ctx, "", cwd)
}

// ListClaudeSkillsForInstance discovers Claude Code skills via the registered Claude driver,
// falling back to universal `.agents/skills` and extension skills when running without drivers.
func (s *Service) ListClaudeSkillsForInstance(ctx context.Context, providerInstanceID, cwd string) ([]agentproto.SkillMeta, error) {
	if s == nil {
		return nil, nil
	}
	if drv, ok := s.DriverForEngine(agentproto.EngineClaude); ok {
		if sp, ok := drv.(SkillsForInstanceProvider); ok {
			return sp.ListSkillsForInstance(ctx, providerInstanceID, cwd)
		}
		skills, err := drv.ListSkills(ctx, cwd)
		if err == nil || !errors.Is(err, ErrUnsupportedCapability) {
			return skills, err
		}
	}
	universalSkills := s.ListUniversalAgentsSkills(cwd)
	extSkills := s.ExtensionSkillsForCwd(cwd)
	if len(universalSkills) == 0 && len(extSkills) == 0 {
		return nil, nil
	}
	out := make([]agentproto.SkillMeta, 0, len(universalSkills)+len(extSkills))
	seen := make(map[string]bool, len(universalSkills)+len(extSkills))
	for _, usk := range universalSkills {
		key := strings.ToLower(usk.Name)
		if !seen[key] {
			seen[key] = true
			out = append(out, usk)
		}
	}
	for _, esk := range extSkills {
		key := strings.ToLower(esk.Name)
		if !seen[key] {
			seen[key] = true
			out = append(out, esk)
		}
	}
	return out, nil
}

func (s *Service) invalidateClaudeProbeCacheForExtensions() {
	if s == nil {
		return
	}
	s.claude.mu.Lock()
	for _, entry := range s.claude.probesByInstance {
		if entry != nil {
			entry.probedAt = time.Time{}
		}
	}
	s.claude.mu.Unlock()
}

// --- Claude Session Persistence, Hydration, Compact, Fork, Rollback, and External Import ---

// PrepareClaudeTurnOpen cancels pending Claude idle compaction timers and populates ResumeAtTurnID
// on cfg when resuming an existing native Claude thread.
func (s *Service) PrepareClaudeTurnOpen(sessionID string, cfg *ProviderSessionConfig) {
	s.cancelClaudeIdleCompactionTimer(sessionID)
	if cfg != nil && strings.TrimSpace(cfg.ResumeNativeThreadID) != "" && strings.TrimSpace(cfg.ResumeAtTurnID) == "" {
		hist := s.loadLocalHistory(LocalHistoryNamespaceClaude, sessionID)
		cfg.ResumeAtTurnID = strings.TrimSpace(hist.ResumeSessionAt)
	}
}

// HydrateClaudeDriverSession hydrates a Claude session via the unified HistoryProvider contract.
func (s *Service) HydrateClaudeDriverSession(ctx context.Context, sess agentproto.Session) (agentproto.HydrateResult, error) {
	return s.hydrateLocalSession(ctx, sess, LocalHistoryNamespaceClaude)
}

// LoadClaudeDriverTurns loads persisted Claude turns via the unified HistoryProvider contract.
func (s *Service) LoadClaudeDriverTurns(_ context.Context, sess agentproto.Session) (HistorySnapshot, error) {
	return s.loadLocalHistorySnapshot(LocalHistoryNamespaceClaude, sess, agentproto.EngineClaude), nil
}

// ForkClaudeDriverSession forks a Claude session via the unified SessionForkDriver contract.
func (s *Service) ForkClaudeDriverSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	return s.forkClaudeSession(ctx, sess, proj, opts)
}

// CompactClaudeDriverSession triggers native `/compact` via the unified CompactableDriver contract.
func (s *Service) CompactClaudeDriverSession(ctx context.Context, sess agentproto.Session) error {
	return s.compactClaudeSession(ctx, sess)
}

// compactClaudeSession triggers native `/compact` on Claude Code (matching T3 Code ClaudeAdapterV2.compactThread).
func (s *Service) compactClaudeSession(ctx context.Context, sess agentproto.Session) error {
	s.noteCompactionRequested(sess.ID)
	_, _, err := s.StartTurnWithOptions(ctx, sess.ID, "/compact", agentproto.TurnOptions{
		Engine:          agentproto.EngineClaude,
		Model:           sess.UserSelection.Model,
		ReasoningEffort: sess.UserSelection.Effort,
		RuntimeMode:     sess.RuntimeMode,
		ServiceTier:     sess.UserSelection.ServiceTier,
	})
	if err != nil {
		s.clearPreCompactionTokens(sess.ID)
		return fmt.Errorf("compact claude session: %w", err)
	}
	return nil
}

func (s *Service) forkClaudeSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	effModel := firstNonEmptyString(opts.Model, sess.UserSelection.Model)
	effEffort := firstNonEmptyString(opts.ReasoningEffort, sess.UserSelection.Effort)
	effRuntime := agentproto.NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		title = ForkPlaceholderTitle(sess.Title)
	}

	var forkedTurns []agentproto.HydrateTurn
	srcHist := s.loadLocalHistory(LocalHistoryNamespaceClaude, sess.ID)
	allTurns := srcHist.Turns
	keepCount := len(allTurns)
	lastTurn := strings.TrimSpace(opts.LastTurnID)
	if !opts.ExcludeTurns {
		if lastTurn != "" {
			for i, t := range allTurns {
				if t.TurnID == lastTurn {
					keepCount = i + 1
					break
				}
			}
		}
		forkedTurns = make([]agentproto.HydrateTurn, keepCount)
		for i := 0; i < keepCount; i++ {
			forkedTurns[i] = cloneTurnForBudget(allTurns[i])
		}
	} else {
		keepCount = 0
	}

	newNativeThreadID := ""
	forkHeadUUID := ""
	var fallbackHandoff *agentproto.PendingHandoffState
	srcNativeID := sess.ActiveNativeThreadID()
	instCfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
	if srcNativeID != "" && !opts.ExcludeTurns {
		turnBusy := sess.Status == "running" || s.isTurnActive(sess.ID)
		bgBusy := s.hasBackgroundWorkForSession(sess.ID, time.Now())
		resumeAt := resolveClaudeForkResumeAt(instCfgDir, srcNativeID, srcHist.ResumeSessionAt, lastTurn, keepCount, turnBusy, bgBusy)
		// Native Claude fork spawns an isolated temporary CLI process (`--resume --fork-session`)
		// without closing the source session's live process. While a turn is actively running,
		// require a completed-turn `--resume-session-at` anchor so we never fork mid-turn onto
		// an unmatched tool_use block; otherwise fall back to PendingHandoffState below.
		if !turnBusy || resumeAt != "" {
			if drv, ok := s.Driver(agentproto.DriverClaude); ok {
				ps, openErr := drv.OpenSession(ctx, ProviderSessionConfig{
					SessionID:              sess.ID + "-fork-tmp",
					ProviderInstanceID:     firstNonEmptyString(sess.UserSelection.ProviderInstanceID, "claude:default"),
					ServerID:               sess.UserSelection.ServerID,
					Cwd:                    proj.RootPath,
					RuntimeMode:            effRuntime,
					Profile:                sess.UserSelection.Clone(),
					ForkFromNativeThreadID: srcNativeID,
					ResumeAtTurnID:         resumeAt,
				})
				if openErr == nil {
					cand := strings.TrimSpace(ps.NativeThreadID())
					_ = ps.Close()
					if cand != "" && cand != srcNativeID {
						newNativeThreadID = cand
					}
				}
			}
		}
		if newNativeThreadID != "" {
			if _, heads := ReadClaudeTranscriptTurns(instCfgDir, newNativeThreadID); len(heads) > 0 {
				for i := len(heads) - 1; i >= 0; i-- {
					if strings.TrimSpace(heads[i]) != "" {
						forkHeadUUID = strings.TrimSpace(heads[i])
						break
					}
				}
			}
		} else if len(forkedTurns) > 0 {
			// Native fork skipped, failed, or returned the same session ID: preserve portable
			// conversation context via PendingHandoffState (`full_thread_summary`) instead of
			// silently starting empty.
			fallbackHandoff = &agentproto.PendingHandoffState{
				FromEngine:  agentproto.EngineClaude,
				ToEngine:    agentproto.EngineClaude,
				Strategy:    "full_thread_summary",
				CreatedAtMs: time.Now().UnixMilli(),
			}
		}
	}

	forked, snap, err := s.store.CreateForkedSession(sess, newNativeThreadID, title, effModel, effEffort, effRuntime, titleAuto)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if fallbackHandoff != nil {
		if u, uSnap, uErr := s.store.UpdateSession(forked.ID, func(st *agentproto.Session) {
			st.PendingHandoff = fallbackHandoff
		}); uErr == nil {
			forked = u
			snap = uSnap
		}
	}
	if len(forkedTurns) > 0 || forkHeadUUID != "" {
		s.saveLocalHistory(LocalHistoryNamespaceClaude, forked.ID, persistedSessionHistory{
			SessionID:    forked.ID,
			ThreadID:     newNativeThreadID,
			ForkHeadUUID: forkHeadUUID,
			Turns:        forkedTurns,
		})
	}
	s.notifyIndexChanged(snap)
	return forked, s.withPendingCounts(snap), nil
}

func resolveClaudeForkResumeAt(configDir, nativeSessionID, persistedResumeAt, lastTurn string, keepCount int, turnBusy, bgBusy bool) string {
	if keepCount <= 0 {
		return ""
	}
	if lastTurn != "" || turnBusy || bgBusy {
		_, heads := ReadClaudeTranscriptTurns(configDir, nativeSessionID)
		if turnBusy && len(heads) < keepCount {
			return ""
		}
		return resolveClaudeResumeAtFromHeads(heads, keepCount)
	}
	return strings.TrimSpace(persistedResumeAt)
}

func resolveClaudeResumeAtFromHeads(heads []string, keepTurns int) string {
	if keepTurns <= 0 || len(heads) == 0 {
		return ""
	}
	if keepTurns > len(heads) {
		keepTurns = len(heads)
	}
	for i := keepTurns - 1; i >= 0; i-- {
		if id := strings.TrimSpace(heads[i]); id != "" {
			return id
		}
	}
	return ""
}

func (s *Service) rollbackClaudeSession(ctx context.Context, sess agentproto.Session, numTurns uint32) (agentproto.HydrateResult, error) {
	if s.isTurnActive(sess.ID) {
		return agentproto.HydrateResult{}, errors.New("cannot rollback Claude session while a turn is active")
	}
	if numTurns == 0 {
		numTurns = 1
	}
	hist := s.loadLocalHistory(LocalHistoryNamespaceClaude, sess.ID)
	if len(hist.Turns) == 0 {
		return s.hydrateLocalSession(ctx, sess, LocalHistoryNamespaceClaude)
	}
	keep := len(hist.Turns) - int(numTurns)
	if keep < 0 {
		keep = 0
	}
	return s.applyClaudeRewind(ctx, sess, hist, keep)
}

func (s *Service) revertClaudeSession(ctx context.Context, sess agentproto.Session, beforeTurnID string) (agentproto.HydrateResult, error) {
	if s.isTurnActive(sess.ID) {
		return agentproto.HydrateResult{}, errors.New("cannot revert Claude session while a turn is active")
	}
	hist := s.loadLocalHistory(LocalHistoryNamespaceClaude, sess.ID)
	keep := -1
	for i, t := range hist.Turns {
		if t.TurnID == beforeTurnID {
			keep = i
			break
		}
	}
	if keep < 0 {
		return agentproto.HydrateResult{}, errors.New("turn not found in Claude session history")
	}
	return s.applyClaudeRewind(ctx, sess, hist, keep)
}

func (s *Service) applyClaudeRewind(ctx context.Context, sess agentproto.Session, hist persistedSessionHistory, keep int) (agentproto.HydrateResult, error) {
	s.closeLiveProviderSession(sess.ID)
	s.cancelPendingRequestsForSession(sess.ID, "cancelled")
	s.clearActiveTurn(sess.ID)
	s.clearSessionRuntimeMeta(sess.ID)
	s.clearSessionTurnDiff(sess.ID)

	kept := make([]agentproto.HydrateTurn, keep)
	for i := 0; i < keep; i++ {
		kept[i] = cloneTurnForBudget(hist.Turns[i])
	}
	nativeID := sess.ActiveNativeThreadID()
	instCfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
	resumeAt := ""
	if keep > 0 && nativeID != "" {
		resumeAt = ResolveClaudeResumeSessionAt(instCfgDir, nativeID, keep)
	} else if keep == 0 && strings.TrimSpace(hist.ForkHeadUUID) != "" && nativeID != "" {
		// Rewinding a forked thread to its start anchors at the fork point instead of discarding inherited history.
		resumeAt = strings.TrimSpace(hist.ForkHeadUUID)
	}
	hist.Turns = kept
	hist.ResumeSessionAt = resumeAt
	hist.TurnDiff = ""
	resetThread := keep == 0 && resumeAt == ""
	if resetThread {
		hist.ThreadID = ""
		hist.TokenUsage = nil
	}
	s.saveLocalHistory(LocalHistoryNamespaceClaude, sess.ID, hist)

	updated, snap, err := s.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Status = "idle"
		st.AwaitingInput = false
		st.LastError = ""
		st.MessageCount = keep
		if resetThread {
			st.SetActiveNativeThreadID("")
		}
	})
	if err == nil {
		sess = updated
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
	return s.hydrateLocalSession(ctx, sess, LocalHistoryNamespaceClaude)
}

type externalClaudeScanEntry struct {
	project agentproto.Project
	instID  string
	summary ExternalClaudeThreadSummary
}

func (s *Service) collectExternalClaudeThreads(snap agentproto.IndexSnapshot, projectID string) []externalClaudeScanEntry {
	projects := snap.Projects
	if pid := strings.TrimSpace(projectID); pid != "" {
		var filtered []agentproto.Project
		for _, p := range projects {
			if p.ID == pid {
				filtered = append(filtered, p)
				break
			}
		}
		projects = filtered
	}
	if len(projects) == 0 {
		return nil
	}

	cfgSnap := s.ClaudeConfigSnapshot()
	type scanHome struct {
		instID string
		dir    string
	}
	var homes []scanHome
	seenDirs := make(map[string]bool)
	addHome := func(instID, dir string) {
		key := canonicalPathKey(dir)
		if key == "" || seenDirs[key] {
			return
		}
		seenDirs[key] = true
		homes = append(homes, scanHome{instID: "claude:" + normalizeClaudeInstanceID(instID), dir: filepath.Clean(strings.TrimSpace(dir))})
	}
	addHome(cfgSnap.ActiveInstanceID, s.ResolveClaudeConfigDir())
	for _, inst := range cfgSnap.Instances {
		addHome(inst.ID, s.ResolveClaudeConfigDirForInstance(inst.ID))
	}

	seenIDs := make(map[string]bool)
	var entries []externalClaudeScanEntry
	if len(projects) == 1 {
		proj := projects[0]
		for _, home := range homes {
			summaries := ListExternalClaudeTranscripts(home.dir, proj.RootPath)
			for _, sum := range summaries {
				sid := strings.TrimSpace(sum.SessionID)
				if sid == "" || seenIDs[sid] {
					continue
				}
				seenIDs[sid] = true
				entries = append(entries, externalClaudeScanEntry{
					project: proj,
					instID:  home.instID,
					summary: sum,
				})
			}
		}
		return entries
	}

	byExact := make(map[string]agentproto.Project, len(projects)*2)
	byMainRoot := make(map[string]agentproto.Project, len(projects))
	for _, proj := range projects {
		if k := canonicalPathKey(proj.RootPath); k != "" {
			if _, exists := byExact[k]; !exists {
				byExact[k] = proj
			}
		}
		clean := filepath.Clean(strings.TrimSpace(proj.RootPath))
		if clean != "" && clean != "." {
			if resolved, err := filepath.EvalSymlinks(clean); err == nil {
				clean = resolved
				if k := canonicalPathKey(clean); k != "" {
					if _, exists := byExact[k]; !exists {
						byExact[k] = proj
					}
				}
			}
			if mainKey := canonicalPathKey(pathfmt.MainCheckoutRoot(clean)); mainKey != "" {
				if _, exists := byMainRoot[mainKey]; !exists {
					byMainRoot[mainKey] = proj
				}
			}
		}
	}
	matchProject := func(rawCwd string) (agentproto.Project, bool) {
		if k := canonicalPathKey(rawCwd); k != "" {
			if p, ok := byExact[k]; ok {
				return p, true
			}
		}
		clean := filepath.Clean(strings.TrimSpace(rawCwd))
		if clean != "" && clean != "." {
			if resolved, err := filepath.EvalSymlinks(clean); err == nil {
				clean = resolved
				if k := canonicalPathKey(clean); k != "" {
					if p, ok := byExact[k]; ok {
						return p, true
					}
				}
			}
			if mainKey := canonicalPathKey(pathfmt.MainCheckoutRoot(clean)); mainKey != "" {
				if p, ok := byMainRoot[mainKey]; ok {
					return p, true
				}
			}
		}
		return agentproto.Project{}, false
	}
	for _, home := range homes {
		summaries := ListExternalClaudeTranscripts(home.dir, "")
		for _, sum := range summaries {
			sid := strings.TrimSpace(sum.SessionID)
			if sid == "" || seenIDs[sid] {
				continue
			}
			proj, matched := matchProject(sum.Cwd)
			if !matched {
				continue
			}
			seenIDs[sid] = true
			entries = append(entries, externalClaudeScanEntry{
				project: proj,
				instID:  home.instID,
				summary: sum,
			})
		}
	}
	return entries
}

// ListExternalClaudeThreads lists Claude Code CLI sessions matching tracked Kong project workspaces
// without importing them.
func (s *Service) ListExternalClaudeThreads(ctx context.Context, projectID string) ([]agentproto.ExternalThreadCandidate, error) {
	_ = ctx
	snap := s.store.Snapshot()
	existingByNative := existingNativeThreadSet(snap, agentproto.EngineClaude)
	entries := s.collectExternalClaudeThreads(snap, projectID)
	out := make([]agentproto.ExternalThreadCandidate, 0, len(entries))
	for _, entry := range entries {
		sum := entry.summary
		out = append(out, agentproto.ExternalThreadCandidate{
			ThreadID:        strings.TrimSpace(sum.SessionID),
			Title:           firstNonEmptyString(sum.Title, "Claude Code"),
			Model:           strings.TrimSpace(sum.Model),
			UpdatedAtMs:     sum.UpdatedAtMs,
			AlreadyImported: existingByNative[strings.TrimSpace(sum.SessionID)],
		})
	}
	SortExternalThreadCandidates(out)
	return out, nil
}

// SyncExternalClaudeThreads imports Claude Code CLI sessions from `<CLAUDE_CONFIG_DIR>/projects/`
// that match tracked Kong project workspaces (or one specific projectID).
func (s *Service) SyncExternalClaudeThreads(ctx context.Context, projectID string, includeArchived bool) (int, agentproto.IndexSnapshot, error) {
	return s.SyncExternalClaudeThreadsSelected(ctx, projectID, includeArchived, nil)
}

// refreshExistingImportedClaudeSession updates an already-imported, non-archived, idle Claude session
// in place from its native transcript when the user explicitly selects it in Import History.
func (s *Service) refreshExistingImportedClaudeSession(entry externalClaudeScanEntry, projectID, sid string, nowMs int64) bool {
	existingSess, _, ok := s.store.FindSessionByThreadID(sid)
	if !ok {
		return false
	}
	if pid := strings.TrimSpace(projectID); pid != "" && existingSess.ProjectID != pid {
		return false
	}
	if existingSess.Status == "running" || s.isTurnActive(existingSess.ID) {
		return false
	}
	if existingSess.NativeThreadIDForEngine(agentproto.EngineClaude) != sid {
		return false
	}
	cfgDir := s.ResolveClaudeConfigDirForInstance(entry.instID)
	importedTurns, _ := ReadClaudeTranscriptTurns(cfgDir, sid)
	if len(importedTurns) == 0 {
		return false
	}
	prev := s.loadLocalHistory(LocalHistoryNamespaceClaude, existingSess.ID)
	s.saveLocalHistory(LocalHistoryNamespaceClaude, existingSess.ID, persistedSessionHistory{
		SessionID:    existingSess.ID,
		ThreadID:     sid,
		ForkHeadUUID: prev.ForkHeadUUID,
		Turns:        importedTurns,
		TokenUsage:   prev.TokenUsage,
		TurnDiff:     prev.TurnDiff,
	})
	_, _, _ = s.store.UpdateSession(existingSess.ID, func(st *agentproto.Session) {
		st.MessageCount = len(importedTurns)
		if nowMs > st.UpdatedAt {
			st.UpdatedAt = nowMs
		}
	})
	s.emitEvent(agentproto.SessionEvent{
		Type:      "session_history_refreshed",
		SessionID: existingSess.ID,
		ThreadID:  sid,
	})
	return true
}

// SyncExternalClaudeThreadsSelected imports Claude Code CLI sessions matching tracked project workspaces,
// optionally restricted to threadIDs when threadIDs is non-nil.
func (s *Service) SyncExternalClaudeThreadsSelected(ctx context.Context, projectID string, _ bool, threadIDs []string) (int, agentproto.IndexSnapshot, error) {
	_ = ctx
	snap := s.store.Snapshot()
	filterSet, filtered := ThreadIDFilterSet(threadIDs)
	if filtered && len(filterSet) == 0 {
		return 0, s.withPendingCounts(snap), nil
	}

	// Check BOTH active and archived sessions so archived imported Claude sessions are never re-imported as duplicates.
	existingByNative := existingNativeThreadSet(snap, agentproto.EngineClaude)
	entries := s.collectExternalClaudeThreads(snap, projectID)

	imported := 0
	for _, entry := range entries {
		sum := entry.summary
		sid := strings.TrimSpace(sum.SessionID)
		if sid == "" {
			continue
		}
		if filtered && !filterSet[sid] {
			continue
		}
		nowMs := sum.UpdatedAtMs
		if nowMs <= 0 {
			nowMs = time.Now().UnixMilli()
		}
		if existingByNative[sid] {
			if filtered && s.refreshExistingImportedClaudeSession(entry, projectID, sid, nowMs) {
				imported++
			}
			continue
		}
		sess, _, err := s.store.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   entry.project.ID,
			Title:       firstNonEmptyString(sum.Title, "Claude Code"),
			Engine:      agentproto.EngineClaude,
			Model:       sum.Model,
			RuntimeMode: agentproto.RuntimeModeFullAccess,
		})
		if err != nil {
			continue
		}
		cfgDir := s.ResolveClaudeConfigDirForInstance(entry.instID)
		importedTurns, _ := ReadClaudeTranscriptTurns(cfgDir, sid)
		if len(importedTurns) > 0 {
			s.saveLocalHistory(LocalHistoryNamespaceClaude, sess.ID, persistedSessionHistory{
				SessionID: sess.ID,
				ThreadID:  sid,
				Turns:     importedTurns,
			})
		}
		msgCount := len(importedTurns)
		if msgCount < 1 {
			msgCount = 1
		}
		_, _, _ = s.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
			st.BindProviderThread(agentproto.DriverClaude, entry.instID, "", sid, nowMs)
			st.MessageCount = msgCount
			st.UpdatedAt = nowMs
		})
		existingByNative[sid] = true
		imported++
	}
	latest := s.store.Snapshot()
	if imported > 0 {
		s.notifyIndexChanged(s.withPendingCounts(latest))
	}
	return imported, s.withPendingCounts(latest), nil
}

// ClaudeConfigDirs returns all unique resolved CLAUDE_CONFIG_DIR paths across the active
// and configured Claude account instances (used by usagesvc transcript scanning).
func (s *Service) ClaudeConfigDirs() []string {
	cfg := s.ClaudeConfigSnapshot()
	seen := make(map[string]bool)
	var out []string
	add := func(dir string) {
		key := canonicalPathKey(dir)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, filepath.Clean(strings.TrimSpace(dir)))
	}
	add(s.ResolveClaudeConfigDir())
	for _, inst := range cfg.Instances {
		add(s.ResolveClaudeConfigDirForInstance(inst.ID))
	}
	return out
}

// ClaudeUsageLimitsSnapshots returns all cached Claude account rate-limit snapshots across instances
// without spawning any subprocesses.
func (s *Service) ClaudeUsageLimitsSnapshots() []kongproto.ProviderAccountLimits {
	s.claude.mu.Lock()
	defer s.claude.mu.Unlock()
	seen := make(map[string]bool)
	var out []kongproto.ProviderAccountLimits
	add := func(lim *kongproto.ProviderAccountLimits) {
		if lim == nil {
			return
		}
		key := lim.AccountKey + "\x00" + lim.WorkspaceID
		if seen[key] {
			return
		}
		seen[key] = true
		cp := *lim
		if len(lim.Windows) > 0 {
			cp.Windows = append([]kongproto.LimitWindow(nil), lim.Windows...)
		}
		out = append(out, cp)
	}
	for _, entry := range s.claude.probesByInstance {
		if entry != nil {
			add(entry.status.UsageLimits)
		}
	}
	if s.claude.cachedProbe != nil {
		add(s.claude.cachedProbe.UsageLimits)
	}
	return out
}

// ClaudeConfigSnapshot returns a defensive copy of the current ClaudeCode configuration.
func (s *Service) ClaudeConfigSnapshot() agentproto.ClaudeConfig {
	s.claude.mu.Lock()
	defer s.claude.mu.Unlock()
	return cloneClaudeConfig(s.claude.cfg)
}

// ClaudeConfigForInstance returns the effective ClaudeConfig for a specific named Claude instance
// (e.g. "claude:work", "work", or "default"), falling back to the active instance configuration.
func (s *Service) ClaudeConfigForInstance(providerInstanceID string) agentproto.ClaudeConfig {
	s.claude.mu.Lock()
	defer s.claude.mu.Unlock()
	return cloneClaudeConfig(claudeConfigForInstance(s.claude.cfg, providerInstanceID))
}

func claudeConfigForInstance(cfg agentproto.ClaudeConfig, providerInstanceID string) agentproto.ClaudeConfig {
	targetID := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(providerInstanceID), "claude:"))
	if targetID == "" || targetID == cfg.ActiveInstanceID {
		return cfg
	}
	for _, inst := range cfg.Instances {
		if inst.ID == targetID {
			return agentproto.ClaudeConfig{
				ActiveInstanceID:   inst.ID,
				Instances:          cfg.Instances,
				ConfigDir:          inst.ConfigDir,
				AutoCompactWindow:  inst.AutoCompactWindow,
				DefaultEffort:      inst.DefaultEffort,
				CustomModels:       inst.CustomModels,
				LaunchArgs:         inst.LaunchArgs,
				Env:                inst.Env,
				IdleCompactionMode: inst.IdleCompactionMode,
			}
		}
	}
	return cfg
}

// ResolveClaudeConfigDirForInstance returns the resolved CLAUDE_CONFIG_DIR for a named Claude instance.
func (s *Service) ResolveClaudeConfigDirForInstance(providerInstanceID string) string {
	cfg := s.ClaudeConfigForInstance(providerInstanceID)
	return resolveClaudeConfigDir(cfg.ConfigDir)
}
