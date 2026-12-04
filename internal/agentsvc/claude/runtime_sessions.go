//go:build !ios && !android

package claude

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// StartClaudeLoginForInstance launches `claude auth login` scoped to a specific Claude instance.
func (d *Driver) StartClaudeLoginForInstance(ctx context.Context, instanceID string) (agentproto.ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	instID := strings.TrimSpace(instanceID)
	if instID == "" {
		d.rt.mu.Lock()
		instID = normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)
		d.rt.mu.Unlock()
	} else {
		instID = normalizeClaudeInstanceID(instID)
	}
	binPath := d.ResolveClaudeBinaryPath(ctx)
	if binPath == "" {
		return d.ClaudeStatusForInstance(ctx, instID), errors.New("Claude Code CLI (`claude`) is not installed.")
	}

	cfg := d.ClaudeConfigForInstance(instID)
	cfgDir := d.ResolveClaudeConfigDirForInstance(instID)

	d.rt.mu.Lock()
	if d.rt.loginFlow != nil && d.rt.loginFlow.cancel != nil {
		d.rt.loginFlow.cancel()
		d.rt.loginFlow = nil
	}
	flowID := fmt.Sprintf("claude-auth-%d", time.Now().UnixNano())
	flowCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	d.rt.loginFlow = &activeClaudeLoginFlow{flowID: flowID, cancel: cancel}
	d.rt.authState = agentproto.ClaudeAuthState{
		Phase:   agentproto.ClaudeAuthPhaseStarting,
		FlowID:  flowID,
		Message: "Starting Claude Code sign-in...",
	}
	d.rt.mu.Unlock()

	d.maybeBroadcastClaudeStatus(ctx)

	baseEnv, _ := d.svc.BuildBaseEnvironment(ctx)
	cmd := exec.CommandContext(flowCtx, binPath, "auth", "login")
	agentsvc.HideCmdWindow(cmd)
	cmd.Env = BuildClaudeProbeEnvWithConfigured(baseEnv, cfg.Env, cfgDir, "")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		d.finishClaudeLoginFlow(flowID, agentproto.ClaudeAuthPhaseFailed, "", err.Error())
		return d.maybeBroadcastClaudeStatus(ctx), err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdout.Close()
		d.finishClaudeLoginFlow(flowID, agentproto.ClaudeAuthPhaseFailed, "", err.Error())
		return d.maybeBroadcastClaudeStatus(ctx), err
	}
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		d.finishClaudeLoginFlow(flowID, agentproto.ClaudeAuthPhaseFailed, "", err.Error())
		return d.maybeBroadcastClaudeStatus(ctx), err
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
				d.rt.mu.Lock()
				if d.rt.loginFlow != nil && d.rt.loginFlow.flowID == flowID {
					d.rt.authState = agentproto.ClaudeAuthState{
						Phase:            agentproto.ClaudeAuthPhaseWaiting,
						FlowID:           flowID,
						AuthorizationURL: u,
						Message:          "Complete sign-in in your browser.",
					}
				}
				d.rt.mu.Unlock()
				d.maybeBroadcastClaudeStatus(context.Background())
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
			d.finishClaudeLoginFlow(flowID, agentproto.ClaudeAuthPhaseCancelled, "", "Sign-in cancelled.")
			return
		}
		if waitErr != nil {
			d.finishClaudeLoginFlow(flowID, agentproto.ClaudeAuthPhaseFailed, "", waitErr.Error())
			return
		}
		d.finishClaudeLoginFlow(flowID, agentproto.ClaudeAuthPhaseSucceeded, "", "Signed in to Claude Code.")
		d.rt.mu.Lock()
		d.cancelClaudeStatusRefreshLocked(instID)
		d.rt.mu.Unlock()
		_, _ = d.RefreshClaudeStatusForInstance(context.Background(), instID, true)
	}()

	return d.ClaudeStatusForInstance(ctx, instID), nil
}

func (d *Driver) finishClaudeLoginFlow(flowID, phase, authURL, msg string) {
	d.rt.mu.Lock()
	if d.rt.loginFlow != nil && d.rt.loginFlow.flowID == flowID {
		d.rt.loginFlow = nil
	}
	d.rt.authState = agentproto.ClaudeAuthState{
		Phase:            phase,
		FlowID:           flowID,
		AuthorizationURL: authURL,
		Message:          msg,
	}
	d.rt.mu.Unlock()
	d.maybeBroadcastClaudeStatus(context.Background())
}

// CancelClaudeLogin cancels an in-flight `claude auth login` process.
func (d *Driver) CancelClaudeLogin(ctx context.Context) (agentproto.ClaudeStatus, error) {
	d.rt.mu.Lock()
	flow := d.rt.loginFlow
	d.rt.loginFlow = nil
	d.rt.authState = agentproto.ClaudeAuthState{
		Phase:   agentproto.ClaudeAuthPhaseCancelled,
		Message: "Sign-in cancelled.",
	}
	d.rt.mu.Unlock()
	if flow != nil && flow.cancel != nil {
		flow.cancel()
	}
	return d.maybeBroadcastClaudeStatus(ctx), nil
}

// LogoutClaude runs `claude auth logout`, closes active Claude sessions, and refreshes status.
func (d *Driver) LogoutClaude(ctx context.Context) (agentproto.ClaudeStatus, error) {
	return d.LogoutClaudeForInstance(ctx, "")
}

// LogoutClaudeForInstance runs `claude auth logout` scoped to a specific Claude instance.
func (d *Driver) LogoutClaudeForInstance(ctx context.Context, instanceID string) (agentproto.ClaudeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	instID := strings.TrimSpace(instanceID)
	if instID == "" {
		d.rt.mu.Lock()
		instID = normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)
		d.rt.mu.Unlock()
	} else {
		instID = normalizeClaudeInstanceID(instID)
	}
	binPath := d.ResolveClaudeBinaryPath(ctx)
	cfg := d.ClaudeConfigForInstance(instID)
	cfgDir := d.ResolveClaudeConfigDirForInstance(instID)
	if binPath != "" {
		baseEnv, _ := d.svc.BuildBaseEnvironment(ctx)
		cmdCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		cmd := exec.CommandContext(cmdCtx, binPath, "auth", "logout")
		agentsvc.HideCmdWindow(cmd)
		cmd.Env = BuildClaudeProbeEnvWithConfigured(baseEnv, cfg.Env, cfgDir, "")
		_ = cmd.Run()
		cancel()
	}
	d.rt.mu.Lock()
	activeID := normalizeClaudeInstanceID(d.rt.cfg.ActiveInstanceID)
	d.cancelClaudeStatusRefreshLocked(instID)
	delete(d.rt.probesByInstance, instID)
	if instID == activeID {
		d.rt.cachedProbe = nil
		d.rt.probedKey = ""
		d.rt.probedAt = time.Time{}
		d.rt.authState = agentproto.ClaudeAuthState{Phase: agentproto.ClaudeAuthPhaseIdle}
		d.saveClaudeConfigLocked()
	}
	d.rt.mu.Unlock()

	st, _ := d.RefreshClaudeStatusForInstance(ctx, instID, true)
	if instID == activeID {
		return d.maybeBroadcastClaudeStatus(ctx), nil
	}
	return st, nil
}

// ListClaudeSkills returns managed, user, project, plugin, and active extension Claude Code skills discovered for cwd.
func (d *Driver) ListClaudeSkills(ctx context.Context, cwd string) ([]agentproto.SkillMeta, error) {
	return d.ListClaudeSkillsForInstance(ctx, "", cwd)
}

// ListClaudeSkillsForInstance discovers Claude Code skills via the registered Claude driver,
// falling back to universal `.agents/skills` and extension skills when running without drivers.
func (d *Driver) ListClaudeSkillsForInstance(ctx context.Context, providerInstanceID, cwd string) ([]agentproto.SkillMeta, error) {
	if d == nil {
		return nil, nil
	}
	return listDriverSkillsForInstance(d, providerInstanceID, cwd), nil
}

func (d *Driver) invalidateClaudeProbeCacheForExtensions() {
	if d == nil {
		return
	}
	d.rt.mu.Lock()
	for _, entry := range d.rt.probesByInstance {
		if entry != nil {
			entry.probedAt = time.Time{}
		}
	}
	d.rt.mu.Unlock()
}

// --- Claude Session Persistence, Hydration, Compact, Fork, Rollback, and External Import ---

// PrepareClaudeTurnOpen cancels pending Claude idle compaction timers and populates ResumeAtTurnID
// on cfg when resuming an existing native Claude thread.
func (d *Driver) PrepareClaudeTurnOpen(sessionID string, cfg *agentsvc.ProviderSessionConfig) {
	d.cancelClaudeIdleCompactionTimer(sessionID)
	if cfg != nil && strings.TrimSpace(cfg.ResumeNativeThreadID) != "" && strings.TrimSpace(cfg.ResumeAtTurnID) == "" {
		hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sessionID)
		cfg.ResumeAtTurnID = strings.TrimSpace(hist.ResumeSessionAt)
	}
}

// HydrateClaudeDriverSession hydrates a Claude session via the unified HistoryProvider contract.
func (d *Driver) HydrateClaudeDriverSession(ctx context.Context, sess agentproto.Session) (agentproto.HydrateResult, error) {
	return d.svc.HydrateLocalSession(ctx, sess, agentsvc.LocalHistoryNamespaceClaude)
}

// LoadClaudeDriverTurns loads persisted Claude turns via the unified HistoryProvider contract.
func (d *Driver) LoadClaudeDriverTurns(_ context.Context, sess agentproto.Session) (agentsvc.HistorySnapshot, error) {
	return d.svc.LoadLocalHistorySnapshot(agentsvc.LocalHistoryNamespaceClaude, sess, agentproto.EngineClaude), nil
}

// ForkClaudeDriverSession forks a Claude session via the unified SessionForkDriver contract.
func (d *Driver) ForkClaudeDriverSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	return d.forkClaudeSession(ctx, sess, proj, opts)
}

// CompactClaudeDriverSession triggers native `/compact` via the unified CompactableDriver contract.
func (d *Driver) CompactClaudeDriverSession(ctx context.Context, sess agentproto.Session) error {
	return d.compactClaudeSession(ctx, sess)
}

// compactClaudeSession triggers native `/compact` on Claude Code (matching T3 Code ClaudeAdapterV2.compactThread).
func (d *Driver) compactClaudeSession(ctx context.Context, sess agentproto.Session) error {
	d.svc.NoteCompactionRequested(sess.ID)
	_, _, err := d.svc.StartTurnWithOptions(ctx, sess.ID, "/compact", agentproto.TurnOptions{
		Engine:          agentproto.EngineClaude,
		Model:           sess.UserSelection.Model,
		ReasoningEffort: sess.UserSelection.Effort,
		RuntimeMode:     sess.RuntimeMode,
		ServiceTier:     sess.UserSelection.ServiceTier,
	})
	if err != nil {
		d.svc.ClearPreCompactionTokens(sess.ID)
		return fmt.Errorf("compact claude session: %w", err)
	}
	return nil
}

func (d *Driver) forkClaudeSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	effModel := agentsvc.FirstNonEmptyString(opts.Model, sess.UserSelection.Model)
	effEffort := agentsvc.FirstNonEmptyString(opts.ReasoningEffort, sess.UserSelection.Effort)
	effRuntime := agentproto.NormalizeRuntimeMode(agentsvc.FirstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		title = agentsvc.ForkPlaceholderTitle(sess.Title)
	}

	var forkedTurns []agentproto.HydrateTurn
	srcHist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID)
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
			forkedTurns[i] = agentsvc.CloneTurnForBudget(allTurns[i])
		}
	} else {
		keepCount = 0
	}

	newNativeThreadID := ""
	forkHeadUUID := ""
	var fallbackHandoff *agentproto.PendingHandoffState
	srcNativeID := sess.ActiveNativeThreadID()
	instCfgDir := d.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
	if srcNativeID != "" && !opts.ExcludeTurns {
		turnBusy := sess.Status == "running" || d.svc.IsTurnActive(sess.ID)
		bgBusy := d.svc.HasBackgroundWorkForSession(sess.ID, time.Now())
		resumeAt := resolveClaudeForkResumeAt(instCfgDir, srcNativeID, srcHist.ResumeSessionAt, lastTurn, keepCount, turnBusy, bgBusy)
		// Native Claude fork spawns an isolated temporary CLI process (`--resume --fork-session`)
		// without closing the source session's live process. While a turn is actively running,
		// require a completed-turn `--resume-session-at` anchor so we never fork mid-turn onto
		// an unmatched tool_use block; otherwise fall back to PendingHandoffState below.
		if !turnBusy || resumeAt != "" {
			if drv, ok := d.svc.Driver(agentproto.DriverClaude); ok {
				ps, openErr := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
					SessionID:              sess.ID + "-fork-tmp",
					ProviderInstanceID:     agentsvc.FirstNonEmptyString(sess.UserSelection.ProviderInstanceID, "claude:default"),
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

	forked, snap, err := d.svc.CreateForkedSession(sess, newNativeThreadID, title, effModel, effEffort, effRuntime, titleAuto)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if fallbackHandoff != nil {
		if u, uSnap, uErr := d.svc.UpdateSessionWithIndex(forked.ID, func(st *agentproto.Session) {
			st.PendingHandoff = fallbackHandoff
		}); uErr == nil {
			forked = u
			snap = uSnap
		}
	}
	if len(forkedTurns) > 0 || forkHeadUUID != "" {
		d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, forked.ID, agentsvc.PersistedSessionHistory{
			SessionID:    forked.ID,
			ThreadID:     newNativeThreadID,
			ForkHeadUUID: forkHeadUUID,
			Turns:        forkedTurns,
		})
	}
	d.svc.NotifyIndexChanged(snap)
	return forked, d.svc.WithPendingCounts(snap), nil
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

func (d *Driver) rollbackClaudeSession(ctx context.Context, sess agentproto.Session, numTurns uint32) (agentproto.HydrateResult, error) {
	if d.svc.IsTurnActive(sess.ID) {
		return agentproto.HydrateResult{}, errors.New("cannot rollback Claude session while a turn is active")
	}
	if numTurns == 0 {
		numTurns = 1
	}
	hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID)
	if len(hist.Turns) == 0 {
		return d.svc.HydrateLocalSession(ctx, sess, agentsvc.LocalHistoryNamespaceClaude)
	}
	keep := len(hist.Turns) - int(numTurns)
	if keep < 0 {
		keep = 0
	}
	return d.applyClaudeRewind(ctx, sess, hist, keep)
}

func (d *Driver) revertClaudeSession(ctx context.Context, sess agentproto.Session, beforeTurnID string) (agentproto.HydrateResult, error) {
	if d.svc.IsTurnActive(sess.ID) {
		return agentproto.HydrateResult{}, errors.New("cannot revert Claude session while a turn is active")
	}
	hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID)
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
	return d.applyClaudeRewind(ctx, sess, hist, keep)
}

func (d *Driver) applyClaudeRewind(ctx context.Context, sess agentproto.Session, hist agentsvc.PersistedSessionHistory, keep int) (agentproto.HydrateResult, error) {
	d.svc.ResetSessionRuntimeForRewind(sess.ID)
	dropped := append([]agentproto.HydrateTurn(nil), hist.Turns[keep:]...)
	d.svc.PrunePersistedSchedulerEventsForTurns(sess.ID, dropped)

	kept := make([]agentproto.HydrateTurn, keep)
	for i := 0; i < keep; i++ {
		kept[i] = agentsvc.CloneTurnForBudget(hist.Turns[i])
	}
	nativeID := sess.ActiveNativeThreadID()
	instCfgDir := d.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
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
	resetThread := resumeAt == ""
	var rewindDigest string
	if resetThread {
		hist.ThreadID = ""
		hist.ResumeSessionAt = ""
		if keep == 0 {
			hist.TokenUsage = nil
		} else {
			rewindDigest = agentsvc.BuildPortableHistoryHandoff(
				"rewind_history",
				sess.ID,
				kept,
				agentsvc.HandoffBudgetInput{
					TokenCap:           agentsvc.ResolveHandoffTokenCap(),
					ModelContextWindow: d.svc.ResolveSessionModelContextWindow(sess.ID),
				},
			)
		}
	}
	d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID, hist)

	updated, snap, err := d.svc.UpdateSessionWithIndex(sess.ID, func(st *agentproto.Session) {
		st.Status = "idle"
		st.TurnStartedAt = nil
		st.AwaitingInput = false
		st.LastError = ""
		st.LastErrorActionURL = ""
		st.PendingHandoff = nil
		st.MessageCount = keep
		if resetThread {
			st.ClearActiveProviderThread()
			if strings.TrimSpace(rewindDigest) != "" {
				sc := st.EnsureSideChatState()
				sc.ContextFraming = "Conversation rewound to an earlier point. Use the kept history below as context."
				sc.ContextDigest = rewindDigest
				sc.ContextDelivered = false
			} else if st.SideChat != nil {
				st.SideChat.ContextFraming = ""
				st.SideChat.ContextDigest = ""
				st.SideChat.ContextDelivered = false
			}
		} else if !st.IsSideChat() && st.SideChat != nil {
			st.SideChat.ContextFraming = ""
			st.SideChat.ContextDigest = ""
			st.SideChat.ContextDelivered = false
		}
		agentsvc.SyncSideChatAfterRewind(st, kept, false)
	})
	if err == nil {
		sess = updated
		d.svc.NotifyIndexChanged(d.svc.WithPendingCounts(snap))
	}
	d.svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "thread_reverted",
		SessionID: sess.ID,
		ThreadID:  nativeID,
	})
	return d.svc.HydrateLocalSession(ctx, sess, agentsvc.LocalHistoryNamespaceClaude)
}

type externalClaudeScanEntry struct {
	project agentproto.Project
	instID  string
	summary ExternalClaudeThreadSummary
}

func (d *Driver) collectExternalClaudeThreads(snap agentproto.IndexSnapshot, projectID string) []externalClaudeScanEntry {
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

	cfgSnap := d.ClaudeConfigSnapshot()
	type scanHome struct {
		instID string
		dir    string
	}
	var homes []scanHome
	seenDirs := make(map[string]bool)
	addHome := func(instID, dir string) {
		key := agentsvc.CanonicalPathKey(dir)
		if key == "" || seenDirs[key] {
			return
		}
		seenDirs[key] = true
		homes = append(homes, scanHome{instID: "claude:" + normalizeClaudeInstanceID(instID), dir: filepath.Clean(strings.TrimSpace(dir))})
	}
	addHome(cfgSnap.ActiveInstanceID, d.ResolveClaudeConfigDir())
	for _, inst := range cfgSnap.Instances {
		addHome(inst.ID, d.ResolveClaudeConfigDirForInstance(inst.ID))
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
		if k := agentsvc.CanonicalPathKey(proj.RootPath); k != "" {
			if _, exists := byExact[k]; !exists {
				byExact[k] = proj
			}
		}
		clean := filepath.Clean(strings.TrimSpace(proj.RootPath))
		if clean != "" && clean != "." {
			if resolved, err := filepath.EvalSymlinks(clean); err == nil {
				clean = resolved
				if k := agentsvc.CanonicalPathKey(clean); k != "" {
					if _, exists := byExact[k]; !exists {
						byExact[k] = proj
					}
				}
			}
			if mainKey := agentsvc.CanonicalPathKey(pathfmt.MainCheckoutRoot(clean)); mainKey != "" {
				if _, exists := byMainRoot[mainKey]; !exists {
					byMainRoot[mainKey] = proj
				}
			}
		}
	}
	matchProject := func(rawCwd string) (agentproto.Project, bool) {
		if k := agentsvc.CanonicalPathKey(rawCwd); k != "" {
			if p, ok := byExact[k]; ok {
				return p, true
			}
		}
		clean := filepath.Clean(strings.TrimSpace(rawCwd))
		if clean != "" && clean != "." {
			if resolved, err := filepath.EvalSymlinks(clean); err == nil {
				clean = resolved
				if k := agentsvc.CanonicalPathKey(clean); k != "" {
					if p, ok := byExact[k]; ok {
						return p, true
					}
				}
			}
			if mainKey := agentsvc.CanonicalPathKey(pathfmt.MainCheckoutRoot(clean)); mainKey != "" {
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
func (d *Driver) ListExternalClaudeThreads(ctx context.Context, projectID string) ([]agentproto.ExternalThreadCandidate, error) {
	_ = ctx
	snap := d.svc.StoreSnapshot()
	existingByNative := agentsvc.ExistingNativeThreadSet(snap, agentproto.EngineClaude)
	entries := d.collectExternalClaudeThreads(snap, projectID)
	out := make([]agentproto.ExternalThreadCandidate, 0, len(entries))
	for _, entry := range entries {
		sum := entry.summary
		out = append(out, agentproto.ExternalThreadCandidate{
			ThreadID:        strings.TrimSpace(sum.SessionID),
			Title:           agentsvc.FirstNonEmptyString(sum.Title, "Claude Code"),
			Model:           strings.TrimSpace(sum.Model),
			UpdatedAtMs:     sum.UpdatedAtMs,
			AlreadyImported: existingByNative[strings.TrimSpace(sum.SessionID)],
		})
	}
	agentsvc.SortExternalThreadCandidates(out)
	return out, nil
}

// SyncExternalClaudeThreads imports Claude Code CLI sessions from `<CLAUDE_CONFIG_DIR>/projects/`
// that match tracked Kong project workspaces (or one specific projectID).
func (d *Driver) SyncExternalClaudeThreads(ctx context.Context, projectID string, includeArchived bool) (int, agentproto.IndexSnapshot, error) {
	return d.SyncExternalClaudeThreadsSelected(ctx, projectID, includeArchived, nil)
}

// refreshExistingImportedClaudeSession updates an already-imported, non-archived, idle Claude session
// in place from its native transcript when the user explicitly selects it in Import History.
func (d *Driver) refreshExistingImportedClaudeSession(entry externalClaudeScanEntry, projectID, sid string, nowMs int64) bool {
	existingSess, _, ok := d.svc.FindSessionByThreadID(sid)
	if !ok {
		return false
	}
	if pid := strings.TrimSpace(projectID); pid != "" && existingSess.ProjectID != pid {
		return false
	}
	if existingSess.Status == "running" || d.svc.IsTurnActive(existingSess.ID) {
		return false
	}
	if existingSess.NativeThreadIDForEngine(agentproto.EngineClaude) != sid {
		return false
	}
	cfgDir := d.ResolveClaudeConfigDirForInstance(entry.instID)
	importedTurns, _ := ReadClaudeTranscriptTurns(cfgDir, sid)
	if len(importedTurns) == 0 {
		return false
	}
	prev := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, existingSess.ID)
	d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, existingSess.ID, agentsvc.PersistedSessionHistory{
		SessionID:    existingSess.ID,
		ThreadID:     sid,
		ForkHeadUUID: prev.ForkHeadUUID,
		Turns:        importedTurns,
		TokenUsage:   prev.TokenUsage,
		TurnDiff:     prev.TurnDiff,
	})
	_, _, _ = d.svc.UpdateSessionWithIndex(existingSess.ID, func(st *agentproto.Session) {
		st.MessageCount = len(importedTurns)
		if nowMs > st.UpdatedAt {
			st.UpdatedAt = nowMs
		}
	})
	d.svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "session_history_refreshed",
		SessionID: existingSess.ID,
		ThreadID:  sid,
	})
	return true
}

// SyncExternalClaudeThreadsSelected imports Claude Code CLI sessions matching tracked project workspaces,
// optionally restricted to threadIDs when threadIDs is non-nil.
func (d *Driver) SyncExternalClaudeThreadsSelected(ctx context.Context, projectID string, _ bool, threadIDs []string) (int, agentproto.IndexSnapshot, error) {
	_ = ctx
	snap := d.svc.StoreSnapshot()
	filterSet, filtered := agentsvc.ThreadIDFilterSet(threadIDs)
	if filtered && len(filterSet) == 0 {
		return 0, d.svc.WithPendingCounts(snap), nil
	}

	// Check BOTH active and archived sessions so archived imported Claude sessions are never re-imported as duplicates.
	existingByNative := agentsvc.ExistingNativeThreadSet(snap, agentproto.EngineClaude)
	entries := d.collectExternalClaudeThreads(snap, projectID)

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
			if filtered && d.refreshExistingImportedClaudeSession(entry, projectID, sid, nowMs) {
				imported++
			}
			continue
		}
		sess, _, err := d.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   entry.project.ID,
			Title:       agentsvc.FirstNonEmptyString(sum.Title, "Claude Code"),
			Engine:      agentproto.EngineClaude,
			Model:       sum.Model,
			RuntimeMode: agentproto.RuntimeModeFullAccess,
		})
		if err != nil {
			continue
		}
		cfgDir := d.ResolveClaudeConfigDirForInstance(entry.instID)
		importedTurns, _ := ReadClaudeTranscriptTurns(cfgDir, sid)
		if len(importedTurns) > 0 {
			d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID, agentsvc.PersistedSessionHistory{
				SessionID: sess.ID,
				ThreadID:  sid,
				Turns:     importedTurns,
			})
		}
		msgCount := len(importedTurns)
		if msgCount < 1 {
			msgCount = 1
		}
		_, _, _ = d.svc.UpdateSessionWithIndex(sess.ID, func(st *agentproto.Session) {
			st.BindProviderThread(agentproto.DriverClaude, entry.instID, "", sid, nowMs)
			st.MessageCount = msgCount
			st.UpdatedAt = nowMs
		})
		existingByNative[sid] = true
		imported++
	}
	latest := d.svc.StoreSnapshot()
	if imported > 0 {
		d.svc.NotifyIndexChanged(d.svc.WithPendingCounts(latest))
	}
	return imported, d.svc.WithPendingCounts(latest), nil
}

// ClaudeConfigDirs returns all unique resolved CLAUDE_CONFIG_DIR paths across the active
// and configured Claude account instances (used by usagesvc transcript scanning).
func (d *Driver) ClaudeConfigDirs() []string {
	cfg := d.ClaudeConfigSnapshot()
	seen := make(map[string]bool)
	var out []string
	add := func(dir string) {
		key := agentsvc.CanonicalPathKey(dir)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, filepath.Clean(strings.TrimSpace(dir)))
	}
	add(d.ResolveClaudeConfigDir())
	for _, inst := range cfg.Instances {
		add(d.ResolveClaudeConfigDirForInstance(inst.ID))
	}
	return out
}

// ClaudeUsageLimitsSnapshots returns all cached Claude account rate-limit snapshots across instances
// without spawning any subprocesses.
func (d *Driver) ClaudeUsageLimitsSnapshots() []kongproto.ProviderAccountLimits {
	d.rt.mu.Lock()
	defer d.rt.mu.Unlock()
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
	for _, entry := range d.rt.probesByInstance {
		if entry != nil {
			add(entry.status.UsageLimits)
		}
	}
	if d.rt.cachedProbe != nil {
		add(d.rt.cachedProbe.UsageLimits)
	}
	return out
}

// ClaudeConfigSnapshot returns a defensive copy of the current ClaudeCode configuration.
func (d *Driver) ClaudeConfigSnapshot() agentproto.ClaudeConfig {
	d.rt.mu.Lock()
	defer d.rt.mu.Unlock()
	return cloneClaudeConfig(d.rt.cfg)
}

// ClaudeConfigForInstance returns the effective ClaudeConfig for a specific named Claude instance
// (e.g. "claude:work", "work", or "default"), falling back to the active instance configuration.
func (d *Driver) ClaudeConfigForInstance(providerInstanceID string) agentproto.ClaudeConfig {
	d.rt.mu.Lock()
	defer d.rt.mu.Unlock()
	return cloneClaudeConfig(claudeConfigForInstance(d.rt.cfg, providerInstanceID))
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
func (d *Driver) ResolveClaudeConfigDirForInstance(providerInstanceID string) string {
	cfg := d.ClaudeConfigForInstance(providerInstanceID)
	return resolveClaudeConfigDir(cfg.ConfigDir)
}
