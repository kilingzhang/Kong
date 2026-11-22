//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	defaultMaxSchedulerContinuations = 64
	schedulerContextOpenTag          = "<kong_scheduler_context>"
	schedulerContextCloseTag         = "</kong_scheduler_context>"
)

type sharedCodexProcessDriver interface {
	UsesSharedServiceProcess() bool
}

type managedProviderSession struct {
	ps             ProviderSession
	driverName     string
	providerInstID string
	serverID       string
	cwd            string
	runtimeMode    string
	model          string
	effort         string
	serviceTier    string
	mcpAttached    bool
	mcpEndpoint    string
	mcpToken       string
	toolsSig       string
}

type activeTurnTracking struct {
	turnID           string
	prompt           string
	activeProfile    ExecutionProfile
	isSchedulerTurn  bool
	assistantText    strings.Builder
	tokensUsed       int64
	startedAt        time.Time
	controlSignal    string
	controlPayload   json.RawMessage
	goalCompleted    bool
	lastError        string
	isRateLimited    bool
	isTransientFault bool
}

// RegisterSlashCommandHandler installs an all-engine slash command router (/goal, /orchestrator, /orc, /swarm).
func (s *Service) RegisterSlashCommandHandler(fn SlashCommandHandler) {
	if fn == nil {
		return
	}
	s.hookMu.Lock()
	s.slashHandlers = append(s.slashHandlers, fn)
	s.hookMu.Unlock()
}

// RegisterUserInterjectionHandler installs a callback invoked when a user sends a follow-up message
// while a session is actively executing (e.g. Orchestrator execute phase soft-gate handback).
func (s *Service) RegisterUserInterjectionHandler(fn UserInterjectionHandler) {
	if fn == nil {
		return
	}
	s.hookMu.Lock()
	s.interjectionHandlers = append(s.interjectionHandlers, fn)
	s.hookMu.Unlock()
}

// NotifyUserInterjection notifies registered interjection handlers that the user sent text mid-run.
func (s *Service) NotifyUserInterjection(sessionID, text string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	s.hookMu.RLock()
	handlers := slices.Clone(s.interjectionHandlers)
	s.hookMu.RUnlock()
	for _, fn := range handlers {
		if fn != nil {
			fn(sid, text)
		}
	}
}

// SetMaxSchedulerContinuations overrides the loop-protection ceiling for automatic OnTurnSettled continuations.
func (s *Service) SetMaxSchedulerContinuations(limit int) {
	s.hookMu.Lock()
	if limit > 0 {
		s.maxSchedContinuations = limit
	} else {
		s.maxSchedContinuations = defaultMaxSchedulerContinuations
	}
	s.hookMu.Unlock()
}

func (s *Service) maxSchedulerContinuations() int {
	s.hookMu.RLock()
	limit := s.maxSchedContinuations
	s.hookMu.RUnlock()
	if limit <= 0 {
		return defaultMaxSchedulerContinuations
	}
	return limit
}

// RecordControlSignal records an internal control tool invocation (goal_complete, orc_exit_plan_mode,
// orc_enter_plan_mode, swarm_wait) onto the active turn outcome tracker so OnTurnSettled receives it.
func (s *Service) RecordControlSignal(sessionID, toolName string, args json.RawMessage) {
	sid := strings.TrimSpace(sessionID)
	name := strings.TrimSpace(toolName)
	if sid == "" || name == "" {
		return
	}
	s.schedMu.Lock()
	tr := s.turnTrackBySess[sid]
	if tr == nil {
		tr = &activeTurnTracking{startedAt: time.Now()}
		s.turnTrackBySess[sid] = tr
	}
	tr.controlSignal = name
	if len(args) > 0 {
		tr.controlPayload = append(json.RawMessage(nil), args...)
	}
	if name == "goal_complete" {
		tr.goalCompleted = true
	}
	s.schedMu.Unlock()
}

// ActiveProfileRegistry returns the active ExecutionProfile registry (alias for ProfileRegistry).
func (s *Service) ActiveProfileRegistry() *ProfileRegistry {
	return s.ProfileRegistry()
}

// SendTurn starts a turn on sessionID with explicit TurnOptions (SchedulerHost convenience wrapper).
func (s *Service) SendTurn(ctx context.Context, sessionID, prompt string, opts TurnOptions) (Session, string, error) {
	return s.StartTurnWithOptions(ctx, sessionID, prompt, opts)
}

// ReleaseWorktree releases leaseID via the attached WorktreeManager if configured.
func (s *Service) ReleaseWorktree(ctx context.Context, leaseID string, force bool) error {
	wt := s.Worktrees()
	if wt == nil || strings.TrimSpace(leaseID) == "" {
		return nil
	}
	return wt.Release(ctx, strings.TrimSpace(leaseID), force)
}

// NotifyToolsChanged pushes an MCP notifications/tools/list_changed event for sessionID.
func (s *Service) NotifyToolsChanged(sessionID string) {
	if gw := s.Gateway(); gw != nil {
		gw.NotifyToolsChanged(sessionID)
	}
}

// EmitGoalState broadcasts a thread_goal_updated or thread_goal_cleared event for UI synchronization.
func (s *Service) EmitGoalState(sessionID string, goal *GoalState) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return
	}
	if goal == nil {
		s.emitEvent(SessionEvent{
			Type:      "thread_goal_cleared",
			SessionID: sess.ID,
			ThreadID:  sess.ActiveNativeThreadID(),
		})
		return
	}
	s.emitEvent(SessionEvent{
		Type:      "thread_goal_updated",
		SessionID: sess.ID,
		ThreadID:  sess.ActiveNativeThreadID(),
		Goal:      cloneGoal(goal),
	})
}

func (s *Service) resolveSessionCwd(sess Session, proj Project) string {
	if leaseID := strings.TrimSpace(sess.WorktreeLeaseID); leaseID != "" {
		if wt := s.Worktrees(); wt != nil {
			if lease, ok := wt.Get(leaseID); ok && strings.TrimSpace(lease.Path) != "" {
				return strings.TrimSpace(lease.Path)
			}
		}
	}
	return strings.TrimSpace(proj.RootPath)
}

func (s *Service) hasRegisteredSlashHandlers() bool {
	s.hookMu.RLock()
	n := len(s.slashHandlers)
	s.hookMu.RUnlock()
	return n > 0
}

func (s *Service) dispatchSlashCommand(ctx context.Context, sessionID, prompt string, hasNonText bool) (SlashCommandResult, error) {
	s.hookMu.RLock()
	handlers := slices.Clone(s.slashHandlers)
	s.hookMu.RUnlock()
	for _, fn := range handlers {
		if fn == nil {
			continue
		}
		res, err := fn(ctx, sessionID, prompt, hasNonText)
		if err != nil {
			return SlashCommandResult{Handled: true}, err
		}
		if res.Handled {
			return res, nil
		}
	}
	return SlashCommandResult{}, nil
}

// startTurnWithScheduling is the unified multi-engine, scheduler-aware entry point for StartTurnWithOptions.
func (s *Service) startTurnWithScheduling(ctx context.Context, sessionID, prompt string, opts TurnOptions) (Session, string, error) {
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	hasNonText := len(cleanAttachments) > 0 || len(cleanMedia) > 0 || len(cleanSkills) > 0 || len(cleanMentions) > 0

	if !opts.IsSchedulerTurn {
		if s.hasRegisteredSlashHandlers() {
			cmdRes, err := s.dispatchSlashCommand(ctx, sessionID, prompt, hasNonText)
			if err != nil {
				sess, _, _ := s.store.FindSession(sessionID)
				return sess, "", err
			}
			if cmdRes.Handled {
				if cmdRes.StopActiveRun {
					_ = s.interruptTurn(ctx, sessionID, false)
				}
				if strings.TrimSpace(cmdRes.StartPrompt) != "" {
					nextOpts := opts
					nextOpts.IsSchedulerTurn = true
					if strings.TrimSpace(cmdRes.TitleSeed) != "" {
						nextOpts.titleSeed = strings.TrimSpace(cmdRes.TitleSeed)
					}
					return s.executeScheduledOrDirectTurn(ctx, sessionID, cmdRes.StartPrompt, nextOpts)
				}
				return cmdRes.Session, "", nil
			}
		} else {
			// Legacy Codex /goal fallback when no external scheduler slash handlers are attached.
			command := ParseGoalCommand(prompt, hasNonText)
			if command != nil {
				return s.startGoalCommand(ctx, sessionID, *command, opts)
			}
		}
	}

	return s.executeScheduledOrDirectTurn(ctx, sessionID, prompt, opts)
}

func (s *Service) serviceRunCtx() context.Context {
	if s.schedCtx != nil {
		return s.schedCtx
	}
	return context.Background()
}

func (s *Service) tryReserveTurnSlot(sessionID string, expectedEpoch uint64, checkEpoch bool) (uint64, bool) {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	if s.turnActiveBySess == nil {
		s.turnActiveBySess = make(map[string]bool)
	}
	if s.turnEpochBySess == nil {
		s.turnEpochBySess = make(map[string]uint64)
	}
	if s.turnActiveBySess[sessionID] {
		return 0, false
	}
	if checkEpoch && s.turnEpochBySess[sessionID] != expectedEpoch {
		return 0, false
	}
	s.turnEpochBySess[sessionID]++
	s.turnActiveBySess[sessionID] = true
	return s.turnEpochBySess[sessionID], true
}

func (s *Service) markTurnSlotActive(sessionID string) uint64 {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	if s.turnActiveBySess == nil {
		s.turnActiveBySess = make(map[string]bool)
	}
	if s.turnEpochBySess == nil {
		s.turnEpochBySess = make(map[string]uint64)
	}
	s.turnEpochBySess[sessionID]++
	s.turnActiveBySess[sessionID] = true
	return s.turnEpochBySess[sessionID]
}

func (s *Service) releaseTurnSlot(sessionID string) {
	s.schedMu.Lock()
	delete(s.turnActiveBySess, sessionID)
	s.schedMu.Unlock()
}

func (s *Service) releaseTurnSlotIfEpoch(sessionID string, epoch uint64) {
	s.schedMu.Lock()
	if s.turnEpochBySess[sessionID] == epoch {
		delete(s.turnActiveBySess, sessionID)
	}
	s.schedMu.Unlock()
}

func (s *Service) clearTurnSlotState(sessionID string) {
	s.schedMu.Lock()
	delete(s.turnActiveBySess, sessionID)
	delete(s.turnEpochBySess, sessionID)
	delete(s.cycleStartedAtBySess, sessionID)
	delete(s.heldCompletionBySess, sessionID)
	s.schedMu.Unlock()
}

type turnCompletionState struct {
	sessionID      string
	turnID         string
	turnStatus     string
	terminalStatus string
	errMsg         string
	suppressUnread bool
	skipUnread     bool
	markSideChat   bool
}

type heldTurnCompletion struct {
	epoch uint64
	state turnCompletionState
}

func (s *Service) applyTurnCompletionState(cfg turnCompletionState, holdRunning bool) {
	if s == nil || cfg.sessionID == "" {
		return
	}
	nowMs := time.Now().UnixMilli()
	if _, snap, err := s.store.UpdateSession(cfg.sessionID, func(st *Session) {
		if holdRunning {
			st.Status = "running"
			if st.TurnStartedAt == nil {
				t := nowMs
				st.TurnStartedAt = &t
			}
		} else {
			st.Status = cfg.terminalStatus
			st.TurnStartedAt = nil
		}
		st.LastError = cfg.errMsg
		if !cfg.skipUnread {
			turnKey := ""
			if cfg.turnID != "" {
				turnKey = "turn:" + cfg.turnID
			}
			if holdRunning || cfg.suppressUnread || st.IsHiddenChild() {
				st.HasUnread = false
				if !holdRunning {
					if cfg.turnStatus == "interrupted" && turnKey != "" {
						st.LastUnreadKey = turnKey
						st.AckedUnreadKey = turnKey
					} else if st.LastUnreadKey != "" {
						st.AckedUnreadKey = st.LastUnreadKey
					}
				}
			} else {
				st.HasUnread = true
				if turnKey != "" {
					st.LastUnreadKey = turnKey
					if st.AckedUnreadKey == turnKey {
						st.AckedUnreadKey = ""
					}
				}
			}
		}
		if cfg.markSideChat && st.IsSideChat() && cfg.turnID != "" {
			st.EnsureSideChatState().CompletedTurnID = cfg.turnID
		}
	}); err == nil {
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
}

// beginPostTurnSettlement commits turn-end store state while keeping Status="running"
// across immediate queue drains or scheduler post-turn evaluation so the sidebar
// never flickers to Recents before the continuation turn starts.
func (s *Service) beginPostTurnSettlement(cfg turnCompletionState, willDrainQueue, schedHandlesPostTurn bool) bool {
	holdRunning := willDrainQueue || schedHandlesPostTurn
	if holdRunning {
		s.schedMu.Lock()
		if s.heldCompletionBySess == nil {
			s.heldCompletionBySess = make(map[string]heldTurnCompletion)
		}
		s.heldCompletionBySess[cfg.sessionID] = heldTurnCompletion{
			epoch: s.turnEpochBySess[cfg.sessionID],
			state: cfg,
		}
		s.schedMu.Unlock()
	} else {
		s.clearHeldTurnCompletion(cfg.sessionID)
	}
	s.applyTurnCompletionState(cfg, holdRunning)
	return holdRunning
}

func (s *Service) clearHeldTurnCompletion(sessionID string) {
	if s == nil || sessionID == "" {
		return
	}
	s.schedMu.Lock()
	delete(s.heldCompletionBySess, sessionID)
	s.schedMu.Unlock()
}

func (s *Service) hasHeldTurnCompletion(sessionID string) bool {
	if s == nil || sessionID == "" {
		return false
	}
	s.schedMu.Lock()
	_, ok := s.heldCompletionBySess[sessionID]
	s.schedMu.Unlock()
	return ok
}

func (s *Service) releaseHeldTurnCompletion(sessionID string, expectedEpoch uint64, checkEpoch bool, overrideStatus, overrideErr string) {
	if s == nil || sessionID == "" {
		return
	}
	if s.hasActiveOrStartingTurn(sessionID) || s.hasAntigravityBackgroundWorkForSession(sessionID, time.Now()) {
		return
	}
	s.schedMu.Lock()
	held, ok := s.heldCompletionBySess[sessionID]
	if !ok || (checkEpoch && held.epoch != expectedEpoch) || s.turnActiveBySess[sessionID] {
		s.schedMu.Unlock()
		return
	}
	delete(s.heldCompletionBySess, sessionID)
	s.schedMu.Unlock()

	if overrideStatus != "" {
		held.state.terminalStatus = overrideStatus
	}
	if overrideErr != "" {
		held.state.errMsg = overrideErr
	}
	s.applyTurnCompletionState(held.state, false)
}

// resolveTurnStartedAt returns the cycle start timestamp for sessionID.
// A user-initiated turn starts a new cycle at nowMs; automatic scheduler
// continuations (IsSchedulerTurn) preserve the originating user turn's start
// time so live elapsed timers do not reset across phase handoffs.
func (s *Service) resolveTurnStartedAt(sessionID string, isSchedulerTurn bool, nowMs int64) int64 {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	delete(s.heldCompletionBySess, sessionID)
	if s.cycleStartedAtBySess == nil {
		s.cycleStartedAtBySess = make(map[string]int64)
	}
	if isSchedulerTurn {
		if prev := s.cycleStartedAtBySess[sessionID]; prev > 0 {
			return prev
		}
	}
	s.cycleStartedAtBySess[sessionID] = nowMs
	return nowMs
}

func (s *Service) currentTurnCycleStartedAt(sessionID string) int64 {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	return s.cycleStartedAtBySess[sessionID]
}

func (s *Service) clearTurnCycleStartedAt(sessionID string) {
	s.schedMu.Lock()
	delete(s.cycleStartedAtBySess, sessionID)
	s.schedMu.Unlock()
}

func (s *Service) isTurnActive(sessionID string) bool {
	s.schedMu.Lock()
	active := s.turnActiveBySess[sessionID]
	s.schedMu.Unlock()
	return active
}

func (s *Service) sessionTurnEpoch(sessionID string) uint64 {
	s.schedMu.Lock()
	epoch := s.turnEpochBySess[sessionID]
	s.schedMu.Unlock()
	return epoch
}

func (s *Service) executeScheduledOrDirectTurn(ctx context.Context, sessionID, prompt string, opts TurnOptions) (Session, string, error) {
	epoch := s.markTurnSlotActive(sessionID)
	return s.executeScheduledOrDirectTurnWithEpoch(ctx, sessionID, prompt, opts, epoch)
}

func (s *Service) executeScheduledOrDirectTurnWithEpoch(ctx context.Context, sessionID, prompt string, opts TurnOptions, slotEpoch uint64) (retSess Session, retTurnID string, retErr error) {
	defer func() {
		if retErr != nil || strings.TrimSpace(retTurnID) == "" {
			s.releaseTurnSlotIfEpoch(sessionID, slotEpoch)
		}
	}()
	trimmedPrompt := strings.TrimSpace(prompt)
	_, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	if trimmedPrompt == "" && len(cleanMedia) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0 {
		s.diagOperationFailure("turn.start_failed", "empty_input", Session{}, nil)
		return Session{}, "", errors.New("prompt must not be empty")
	}
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		s.diagOperationFailure("turn.start_failed", "find_session", Session{}, ErrSessionNotFound)
		return Session{}, "", ErrSessionNotFound
	}
	if sess.IsProviderNativeSubagent() {
		err := errors.New("provider-native subagents run on their own")
		s.diagOperationFailure("turn.start_failed", "provider_native_subagent", sess, err)
		return Session{}, "", err
	}
	if !sess.IsSubagent() {
		s.clearInterruptedThreadMarker(sess.ActiveNativeThreadID())
	}

	cwd := s.resolveSessionCwd(sess, proj)
	if _, err := os.Stat(cwd); err != nil {
		s.diagOperationFailure("turn.start_failed", "project_stat", sess, err)
		return Session{}, "", fmt.Errorf("project directory unavailable: %w", err)
	}

	schedActive := !allSchedulersNil(&sess)

	// Fresh user turns reset continuation loop counters and (only when schedulers are active) P3 watermarks.
	if !opts.IsSchedulerTurn {
		s.resetSchedulerLoopCount(sessionID)
		if schedActive {
			if hc := s.HookChain(); hc != nil {
				hc.ResetSessionWatermarks(sessionID)
			}
		}
	}

	// Build initial TurnPlan and execute BeforeTurnStart ONLY when schedulers are active (0 hook calls in default mode).
	plan := TurnPlan{
		IsSchedulerTurn: opts.IsSchedulerTurn,
	}
	if opts.ProfileOverride != nil {
		cp := opts.ProfileOverride.Clone()
		plan.ProfileOverride = &cp
	}
	if len(opts.AppendContext) > 0 {
		plan.AppendContext = append(plan.AppendContext, opts.AppendContext...)
	}
	if len(opts.AllowedTools) > 0 {
		plan.AllowedTools = append(plan.AllowedTools, opts.AllowedTools...)
	}

	if schedActive {
		if hc := s.HookChain(); hc != nil {
			sessCopy := cloneSession(sess)
			if err := hc.RunBeforeTurnStart(ctx, &sessCopy, &plan); err != nil {
				return sess, "", err
			}
			if strings.TrimSpace(plan.AbortReason) != "" {
				if plan.AbortAsPaused {
					s.clearTurnCycleStartedAt(sessionID)
					updated, snap, uErr := s.store.UpdateSession(sessionID, func(st *Session) {
						st.Status = "idle"
						st.TurnStartedAt = nil
					})
					if uErr == nil {
						s.notifyIndexChanged(s.withPendingCounts(snap))
						return updated, "", nil
					}
					return sess, "", nil
				}
				return sess, "", errors.New(strings.TrimSpace(plan.AbortReason))
			}
			if latest, latestProj, found := s.store.FindSession(sessionID); found {
				sess = latest
				proj = latestProj
				cwd = s.resolveSessionCwd(sess, proj)
			}
		}
	}

	// Resolve effective profile & RuntimeMode while strictly separating UserSelection / persisted RuntimeMode from TurnOverride.
	persistedRuntime := NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))
	effRuntime := persistedRuntime
	if strings.TrimSpace(plan.RuntimeModeOverride) != "" {
		effRuntime = NormalizeRuntimeMode(plan.RuntimeModeOverride)
	}
	isScheduledOverride := plan.ProfileOverride != nil

	var effProfile ExecutionProfile
	if isScheduledOverride {
		effProfile = NormalizeExecutionProfile(*plan.ProfileOverride)
	} else {
		effProfile = sess.UserSelection.Clone()
		if strings.TrimSpace(opts.Engine) != "" {
			drv, inst := DriverAndInstanceForEngine(opts.Engine)
			effProfile.Driver = drv
			effProfile.ProviderInstanceID = inst
		}
		if strings.TrimSpace(opts.Model) != "" {
			effProfile.Model = strings.TrimSpace(opts.Model)
		}
		if strings.TrimSpace(opts.ReasoningEffort) != "" {
			effProfile.Effort = strings.TrimSpace(opts.ReasoningEffort)
		}
		if strings.TrimSpace(opts.ServiceTier) != "" {
			effProfile.ServiceTier = strings.TrimSpace(opts.ServiceTier)
		}
		effProfile = NormalizeExecutionProfile(effProfile)
	}

	// Evaluate 4-state ProviderSwitchService transition against live session state.
	liveSnap := s.liveSessionSnapshot(sessionID, sess)
	decision := s.switcher.Evaluate(sess, liveSnap, TargetTurnConfig{
		Profile:     effProfile,
		Cwd:         cwd,
		RuntimeMode: effRuntime,
	})

	handoff := opts.Handoff
	if decision.Kind == TransitionCreateWithHandoff {
		if handoff == nil {
			hb := s.buildWarmOrFallbackHandoff(ctx, sess, proj, cwd)
			handoff = &hb
		}
	} else if decision.ResumeNativeThreadID != "" {
		// Reusing or hot-switching models on the same native thread (reuse, switch_model_in_session,
		// or same-vendor restart_and_resume) already preserves full conversation history in the thread.
		// Never re-inject HandoffBundle into the user prompt on same-thread transitions.
		handoff = nil
	}

	// Lazily attach MCPGateway ONLY when schedulers are active AND at least one control tool is visible.
	// On session reuse / in-session model switch, preserve the live Bearer token via TouchSession so
	// long-lived ACP mcp-bridge / Claude HTTP clients never get HTTP 401 from token revocation on Turn 2+.
	var (
		mcpEndpoint  string
		mcpToken     string
		visibleTools []ToolDescriptor
	)
	if !allSchedulersNil(&sess) || sess.NeedsThreadReadTool() {
		if gw := s.Gateway(); gw != nil {
			visibleTools = gw.VisibleTools(&sess)
			if len(visibleTools) > 0 {
				reusableTransition := decision.Kind != TransitionCreateWithHandoff
				if reuseEP, reuseTok, ok := s.liveAttachedMCP(sessionID); reusableTransition && ok {
					mcpEndpoint = reuseEP
					mcpToken = reuseTok
					if toucher, ok := gw.(mcpSessionToucher); ok {
						toucher.TouchSession(sessionID)
					}
				} else {
					ep, tok, err := gw.AttachSession(&sess)
					if err != nil {
						return sess, "", fmt.Errorf("attach control mcp gateway: %w", err)
					}
					mcpEndpoint = ep
					mcpToken = tok
				}
			}
		}
	}

	// Determine target driver key.
	driverKey := strings.ToLower(strings.TrimSpace(effProfile.Driver))
	if srvID := strings.TrimSpace(effProfile.ServerID); srvID != "" && !strings.EqualFold(srvID, "local") {
		driverKey = DriverRemote
	}

	drv, hasDrv := s.Driver(driverKey)

	toolsSig := visibleToolsSignature(visibleTools)

	// Dedicated Antigravity ACP runtime: provides managed/custom agy binary resolution,
	// isolated GEMINI_HOME/settings.json, OAuth/keyring auth, T3 Code wire parity, and MCP negotiation.
	// Custom test ProviderDrivers (or acp.Driver with an explicit TransportFactory) still use ProviderDriver.
	if driverKey == DriverACP && EngineForProfile(effProfile) == EngineAntigravity && (s.agyConnFactory != nil || !hasDrv || isSharedAntigravityDriver(drv)) {
		s.closeLiveProviderSession(sessionID)
		s.beginTurnTracking(sessionID, prompt, effProfile, opts.IsSchedulerTurn)
		agyOpts := opts
		if plan.ProfileOverride != nil {
			cp := plan.ProfileOverride.Clone()
			agyOpts.ProfileOverride = &cp
		}
		if strings.TrimSpace(effProfile.Model) != "" {
			agyOpts.Model = strings.TrimSpace(effProfile.Model)
		}
		if strings.TrimSpace(effProfile.Effort) != "" {
			agyOpts.ReasoningEffort = strings.TrimSpace(effProfile.Effort)
		}
		if strings.TrimSpace(plan.RuntimeModeOverride) != "" {
			agyOpts.runtimeModeOverride = effRuntime
		}
		if ap := strings.TrimSpace(effProfile.AppendPrompt); ap != "" {
			agyOpts.appendPrompt = ap
		}
		agyOpts.AppendContext = slices.Clone(plan.AppendContext)
		agyOpts.Handoff = handoff
		agyPrompt := prompt
		if prefix := strings.TrimSpace(plan.PromptPrefix); prefix != "" {
			agyPrompt = prefix + "\n\n" + agyPrompt
		}
		return s.startAntigravityTurn(ctx, sess, proj, agyPrompt, agyOpts, mcpEndpoint, mcpToken, toolsSig)
	}

	// Use ProviderDriver path for claude, acp, remote, or any non-shared/custom codex ProviderDriver.
	if hasDrv && (driverKey != DriverCodex || !isSharedCodexDriver(drv)) {
		return s.startProviderDriverTurn(
			ctx,
			drv,
			sess,
			proj,
			cwd,
			prompt,
			opts,
			plan,
			decision,
			effProfile,
			effRuntime,
			handoff,
			mcpEndpoint,
			mcpToken,
			visibleTools,
			isScheduledOverride,
		)
	}

	// Built-in shared Codex app-server path: close any previous non-Codex ProviderSession first.
	s.closeLiveProviderSession(sessionID)
	s.beginTurnTracking(sessionID, prompt, effProfile, opts.IsSchedulerTurn)
	return s.startCodexTurn(ctx, sess, proj, cwd, prompt, opts, plan, effProfile, effRuntime, handoff, isScheduledOverride, mcpEndpoint, mcpToken, toolsSig)
}

type sharedMCPAttachment struct {
	endpoint string
	token    string
	threadID string
	toolsSig string
}

func visibleToolsSignature(tools []ToolDescriptor) string {
	if len(tools) == 0 {
		return ""
	}
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		if n := strings.TrimSpace(t.Name); n != "" {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	return strings.Join(names, ",")
}

func (s *Service) recordSharedMCPAttachment(sessionID, threadID, endpoint, token, toolsSig string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || strings.TrimSpace(endpoint) == "" || strings.TrimSpace(token) == "" {
		return
	}
	s.procMu.Lock()
	if s.sharedMCPBySession == nil {
		s.sharedMCPBySession = make(map[string]sharedMCPAttachment)
	}
	s.sharedMCPBySession[sid] = sharedMCPAttachment{
		endpoint: strings.TrimSpace(endpoint),
		token:    strings.TrimSpace(token),
		threadID: strings.TrimSpace(threadID),
		toolsSig: strings.TrimSpace(toolsSig),
	}
	s.procMu.Unlock()
}

func (s *Service) clearSharedMCPAttachment(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	s.procMu.Lock()
	delete(s.sharedMCPBySession, sid)
	s.procMu.Unlock()
}

func (s *Service) isSharedMCPAttached(sessionID, threadID, endpoint, token, toolsSig string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return true
	}
	s.procMu.Lock()
	att, ok := s.sharedMCPBySession[sid]
	s.procMu.Unlock()
	if strings.TrimSpace(endpoint) == "" {
		return !ok || att.threadID != strings.TrimSpace(threadID)
	}
	if !ok {
		return false
	}
	return att.threadID == strings.TrimSpace(threadID) &&
		att.endpoint == strings.TrimSpace(endpoint) &&
		att.token == strings.TrimSpace(token) &&
		att.toolsSig == strings.TrimSpace(toolsSig)
}

func isBuiltInControlToolName(name string) bool {
	switch strings.TrimSpace(name) {
	case "goal_complete",
		"orc_exit_plan_mode",
		"orc_enter_plan_mode",
		"swarm_manage",
		"swarm_post_message",
		"swarm_read_board",
		"swarm_wait":
		return true
	default:
		return false
	}
}

func isSharedCodexDriver(drv ProviderDriver) bool {
	if drv == nil {
		return false
	}
	sc, ok := drv.(sharedCodexProcessDriver)
	return ok && sc.UsesSharedServiceProcess()
}

type sharedAntigravityProcessDriver interface {
	UsesSharedAntigravityRuntime() bool
}

func isSharedAntigravityDriver(drv ProviderDriver) bool {
	if drv == nil {
		return false
	}
	sa, ok := drv.(sharedAntigravityProcessDriver)
	return ok && sa.UsesSharedAntigravityRuntime()
}

type mcpSessionToucher interface {
	TouchSession(sessionID string)
}

func (s *Service) liveAttachedMCP(sessionID string) (endpoint, token string, ok bool) {
	s.providerMu.Lock()
	managed := s.providerSessions[sessionID]
	var ps ProviderSession
	if managed != nil && managed.mcpAttached && managed.mcpEndpoint != "" && managed.mcpToken != "" {
		ps = managed.ps
		endpoint = managed.mcpEndpoint
		token = managed.mcpToken
	}
	s.providerMu.Unlock()
	if ps != nil && ps.Alive() {
		return endpoint, token, true
	}
	s.procMu.Lock()
	att, sharedOK := s.sharedMCPBySession[strings.TrimSpace(sessionID)]
	s.procMu.Unlock()
	if sharedOK && att.endpoint != "" && att.token != "" {
		return att.endpoint, att.token, true
	}
	return "", "", false
}

func (s *Service) liveSessionSnapshot(sessionID string, sess Session) LiveSessionSnapshot {
	s.providerMu.Lock()
	managed := s.providerSessions[sessionID]
	var (
		ps          ProviderSession
		model       string
		effort      string
		serviceTier string
	)
	if managed != nil {
		ps = managed.ps
		model = managed.model
		effort = managed.effort
		serviceTier = managed.serviceTier
	}
	s.providerMu.Unlock()
	if ps != nil && ps.Alive() {
		return LiveSessionSnapshot{
			Active:             true,
			Driver:             ps.Driver(),
			ProviderInstanceID: ps.ProviderInstanceID(),
			ServerID:           ps.ServerID(),
			NativeThreadID:     ps.NativeThreadID(),
			Cwd:                ps.Cwd(),
			RuntimeMode:        ps.RuntimeMode(),
			Model:              firstNonEmptyString(ps.CurrentModel(), model),
			Effort:             firstNonEmptyString(ps.CurrentEffort(), effort),
			ServiceTier:        serviceTier,
		}
	}
	// Recognize shared Codex and shared Antigravity ACP threads loaded in Service so Evaluate
	// accurately reports reuse / switch_model_in_session on in-session phase switches.
	if activeBinding, hasActive := sess.ActiveThread(); hasActive && activeBinding.NativeThreadID != "" {
		tid := strings.TrimSpace(activeBinding.NativeThreadID)
		drv := strings.ToLower(strings.TrimSpace(activeBinding.Driver))
		switch drv {
		case DriverCodex:
			if s.isThreadLoaded(tid) {
				return LiveSessionSnapshot{
					Active:             true,
					Driver:             activeBinding.Driver,
					ProviderInstanceID: activeBinding.ProviderInstanceID,
					ServerID:           activeBinding.ServerID,
					NativeThreadID:     tid,
					RuntimeMode:        NormalizeRuntimeMode(sess.RuntimeMode),
					Model:              sess.UserSelection.Model,
					Effort:             sess.UserSelection.Effort,
					ServiceTier:        sess.UserSelection.ServiceTier,
				}
			}
		case DriverACP:
			s.agyRuntimeMu.Lock()
			_, loaded := s.agyLoadedSessions[tid]
			s.agyRuntimeMu.Unlock()
			if loaded {
				return LiveSessionSnapshot{
					Active:             true,
					Driver:             activeBinding.Driver,
					ProviderInstanceID: activeBinding.ProviderInstanceID,
					ServerID:           activeBinding.ServerID,
					NativeThreadID:     tid,
					RuntimeMode:        NormalizeRuntimeMode(sess.RuntimeMode),
					Model:              sess.UserSelection.Model,
					Effort:             sess.UserSelection.Effort,
				}
			}
		}
	}
	return LiveSessionSnapshot{Active: false}
}

func (s *Service) startProviderDriverTurn(
	ctx context.Context,
	drv ProviderDriver,
	sess Session,
	proj Project,
	cwd string,
	prompt string,
	opts TurnOptions,
	plan TurnPlan,
	decision TransitionDecision,
	effProfile ExecutionProfile,
	effRuntime string,
	handoff *HandoffBundle,
	mcpEndpoint string,
	mcpToken string,
	visibleTools []ToolDescriptor,
	isScheduledOverride bool,
) (Session, string, error) {
	sessionID := sess.ID
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	cleanMedia = s.prepareSessionMediaForSend(sessionID, cleanMedia)
	cleanAttachments = syncAttachmentsFromMedia(cleanMedia)

	s.cancelClaudeIdleCompactionTimer(sessionID)
	s.providerMu.Lock()
	existing := s.providerSessions[sessionID]
	s.providerMu.Unlock()

	var (
		managed *managedProviderSession
		err     error
	)

	toolsSig := visibleToolsSignature(visibleTools)

	openFreshOrResume := func(resumeID string) (*managedProviderSession, error) {
		if existing != nil && existing.ps != nil {
			if existing.ps.Alive() {
				if guard, ok := existing.ps.(backgroundTaskGuardSession); ok && guard.HasRunningBackgroundTasks() {
					return nil, errors.New("Claude is still running background agents or commands, and this model or setting change would end them. Wait for them to finish, or press Stop, then send the message again.")
				}
			}
			_ = existing.ps.Close()
		}
		resumeAtTurnID := ""
		if strings.EqualFold(strings.TrimSpace(drv.Name()), DriverClaude) && resumeID != "" {
			hist := s.loadClaudeSessionData(sessionID)
			resumeAtTurnID = strings.TrimSpace(hist.ResumeSessionAt)
		}
		cfg := ProviderSessionConfig{
			SessionID:            sessionID,
			ProviderInstanceID:   effProfile.ProviderInstanceID,
			ServerID:             effProfile.ServerID,
			Cwd:                  cwd,
			RuntimeMode:          effRuntime,
			Profile:              effProfile.Clone(),
			ResumeNativeThreadID: resumeID,
			ResumeAtTurnID:       resumeAtTurnID,
			MCPEndpointURL:       mcpEndpoint,
			MCPBearerToken:       mcpToken,
			DynamicTools:         slices.Clone(visibleTools),
			DelegatedTaskWillWake: func() bool {
				return s.sessionHasDelegatedWake(sessionID)
			},
			OnEvent: func(ev SessionEvent) {
				s.handleDriverSessionEvent(sessionID, ev)
			},
			OnStep: func(step StepEvent) {
				s.observeStep(context.Background(), sessionID, step)
			},
			OnApproval: func(aCtx context.Context, req ApprovalRequest) (RequestDecision, error) {
				return s.handleDriverApproval(aCtx, sessionID, req)
			},
		}
		if effProfile.AppendPrompt != "" {
			cfg.DeveloperInstructions = effProfile.AppendPrompt
		}
		ps, openErr := drv.OpenSession(s.serviceRunCtx(), cfg)
		if openErr != nil {
			return nil, openErr
		}
		return &managedProviderSession{
			ps:             ps,
			driverName:     strings.ToLower(strings.TrimSpace(drv.Name())),
			providerInstID: effProfile.ProviderInstanceID,
			serverID:       effProfile.ServerID,
			cwd:            cwd,
			runtimeMode:    effRuntime,
			model:          firstNonEmptyString(ps.CurrentModel(), effProfile.Model),
			effort:         firstNonEmptyString(ps.CurrentEffort(), effProfile.Effort),
			serviceTier:    effProfile.ServiceTier,
			mcpAttached:    mcpEndpoint != "" && mcpToken != "",
			mcpEndpoint:    mcpEndpoint,
			mcpToken:       mcpToken,
			toolsSig:       toolsSig,
		}, nil
	}

	attachLiveMCPIfNeeded := func(target *managedProviderSession) {
		if target == nil || len(visibleTools) == 0 || mcpEndpoint == "" || mcpToken == "" {
			return
		}
		s.providerMu.Lock()
		needsAttach := !target.mcpAttached || target.mcpEndpoint != mcpEndpoint || target.mcpToken != mcpToken || target.toolsSig != toolsSig
		ps := target.ps
		s.providerMu.Unlock()
		if !needsAttach || ps == nil {
			return
		}
		if attachErr := ps.AttachMCP(ctx, mcpEndpoint, mcpToken); attachErr == nil {
			s.providerMu.Lock()
			target.mcpAttached = true
			target.mcpEndpoint = mcpEndpoint
			target.mcpToken = mcpToken
			target.toolsSig = toolsSig
			s.providerMu.Unlock()
		}
	}

	switch decision.Kind {
	case TransitionReuse:
		if existing != nil && existing.ps != nil && existing.ps.Alive() {
			managed = existing
			attachLiveMCPIfNeeded(managed)
		} else {
			managed, err = openFreshOrResume(decision.ResumeNativeThreadID)
		}

	case TransitionSwitchModelInSession:
		if existing != nil && existing.ps != nil && existing.ps.Alive() {
			if swErr := existing.ps.SwitchModelInSession(ctx, effProfile.Model, effProfile.Effort, effProfile.ServiceTier); swErr == nil {
				managed = existing
				s.providerMu.Lock()
				managed.model = effProfile.Model
				managed.effort = effProfile.Effort
				managed.serviceTier = effProfile.ServiceTier
				s.providerMu.Unlock()
				attachLiveMCPIfNeeded(managed)
			} else {
				managed, err = openFreshOrResume(decision.ResumeNativeThreadID)
			}
		} else {
			managed, err = openFreshOrResume(decision.ResumeNativeThreadID)
		}

	case TransitionRestartAndResume, TransitionCreateWithHandoff:
		managed, err = openFreshOrResume(decision.ResumeNativeThreadID)

	default:
		managed, err = openFreshOrResume(decision.ResumeNativeThreadID)
	}

	if err != nil {
		s.releaseTurnSlot(sessionID)
		return s.handleSynchronousStartError(ctx, sessionID, prompt, effProfile, opts.IsSchedulerTurn, err)
	}

	s.providerMu.Lock()
	if s.providerSessions == nil {
		s.providerSessions = make(map[string]*managedProviderSession)
	}
	s.providerSessions[sessionID] = managed
	s.providerMu.Unlock()

	autoTitle := sess.Title
	if strings.TrimSpace(autoTitle) == "" {
		titleSeed := strings.TrimSpace(opts.titleSeed)
		if titleSeed == "" {
			titleSeed = strings.TrimSpace(prompt)
		}
		if titleSeed == "" && len(cleanMedia) > 0 {
			basePath := ""
			if cleanMedia[0].Path != "" {
				basePath = filepath.Base(cleanMedia[0].Path)
			}
			titleSeed = firstNonEmptyString(cleanMedia[0].Name, basePath, cleanMedia[0].URL, cleanMedia[0].FileID)
		}
		autoTitle = deriveSessionTitle(titleSeed)
	}

	reqPrompt := prompt
	if prefix := strings.TrimSpace(plan.PromptPrefix); prefix != "" {
		reqPrompt = prefix + "\n\n" + reqPrompt
	}
	if sess.IsSideChat() && (sess.SideChat == nil || (!sess.SideChat.ContextDelivered && strings.TrimSpace(sess.SideChat.ContextFraming) == "" && strings.TrimSpace(sess.SideChat.ContextDigest) == "")) {
		framing, full := s.buildSideChatContext(ctx, sess)
		if updatedSC, _, uErr := s.store.UpdateSession(sessionID, func(st *Session) {
			sc := st.EnsureSideChatState()
			sc.ContextFraming = framing
			sc.ContextDigest = full
		}); uErr == nil {
			sess = updatedSC
		}
	}
	isSlashCmd := isNativeSlashCommandPrompt(reqPrompt)
	mergeBackPrefix := ""
	deliveredSideContext := ""
	deliverContext := false
	contextAlreadyDelivered := sess.SideChat != nil && sess.SideChat.ContextDelivered
	if !isSlashCmd {
		liveBudgetIn := HandoffBudgetInput{
			TokenCap:           ResolveHandoffTokenCap(),
			UserText:           reqPrompt,
			Media:              cleanMedia,
			Attachments:        cleanAttachments,
			ModelContextWindow: s.resolveSessionModelContextWindow(sessionID),
		}
		if sess.SideChat != nil && sess.SideChat.MergeBackPending && strings.TrimSpace(sess.SideChat.MergeBackDigest) != "" {
			mergeBackPrefix = makeMergeBackPrefix(sess.SideChat.MergeBackDigest)
			reqPrompt = mergeBackPrefix + conversationContextSeparator + reqPrompt
		}
		if !contextAlreadyDelivered {
			if sideContext := sideChatInlineContext(sess); sideContext != "" {
				bounded := s.enforceSessionInlineContextBudget(sess, sideContext, liveBudgetIn)
				if bounded != "" {
					reqPrompt = bounded + conversationContextSeparator + reqPrompt
					deliveredSideContext = bounded
					deliverContext = true
				}
			}
		}
	}

	nowMs := time.Now().UnixMilli()
	turnStartedAt := s.resolveTurnStartedAt(sessionID, opts.IsSchedulerTurn, nowMs)
	nativeThreadID := strings.TrimSpace(managed.ps.NativeThreadID())
	updated, snap, uErr := s.store.UpdateSession(sessionID, func(st *Session) {
		if nativeThreadID != "" {
			st.BindProviderThread(effProfile.Driver, effProfile.ProviderInstanceID, effProfile.ServerID, nativeThreadID, nowMs)
		}
		st.Status = "running"
		st.InterruptedByRestart = false
		st.AwaitingInput = false
		st.HasUnread = false
		if st.LastUnreadKey != "" {
			st.AckedUnreadKey = st.LastUnreadKey
		}
		st.TurnStartedAt = &turnStartedAt
		st.SettledAt = nil
		st.LastError = ""
		if strings.TrimSpace(plan.RuntimeModeOverride) == "" {
			st.RuntimeMode = effRuntime
		}
		if !isScheduledOverride {
			st.UserSelection = effProfile.Clone()
		}
		if st.Title == "" && autoTitle != "" {
			st.Title = autoTitle
			st.TitleAuto = true
		}
		if deliveredSideContext != "" {
			sc := st.EnsureSideChatState()
			if !sc.ForkedFromParent {
				sc.ContextDigest = deliveredSideContext
			}
		}
	})
	if uErr != nil {
		return Session{}, "", uErr
	}
	updated.PendingCount = s.pendingCountForSession(sessionID)
	s.notifyIndexChanged(s.withPendingCounts(snap))

	s.beginTurnTracking(sessionID, prompt, effProfile, opts.IsSchedulerTurn)

	turnReq := ProviderTurnRequest{
		SessionID:      sessionID,
		Prompt:         reqPrompt,
		Model:          effProfile.Model,
		Effort:         effProfile.Effort,
		ServiceTier:    effProfile.ServiceTier,
		RuntimeMode:    effRuntime,
		DeveloperInstr: effProfile.AppendPrompt,
		AppendContext:  slices.Clone(plan.AppendContext),
		Handoff:        handoff,
		Attachments:    cleanAttachments,
		Media:          cleanMedia,
		Skills:         cleanSkills,
		Mentions:       cleanMentions,
		AllowedTools:   slices.Clone(plan.AllowedTools),
	}

	pending := s.beginTurnStart(sessionID)
	turnID, startErr := managed.ps.StartTurn(ctx, turnReq)
	if startErr != nil {
		s.abortTurnStart(sessionID, pending)
		s.releaseTurnSlot(sessionID)
		return s.handleSynchronousStartError(ctx, sessionID, prompt, effProfile, opts.IsSchedulerTurn, startErr)
	}

	s.setTurnTrackingID(sessionID, turnID)
	if wantInterrupt := s.finishTurnStart(sessionID, pending, turnID); wantInterrupt && turnID != "" {
		intCtx, intCancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = managed.ps.InterruptTurn(intCtx, turnID)
		intCancel()
	}

	_, turnSnap, err := s.store.UpdateSession(sessionID, func(st *Session) {
		st.MessageCount++
		if tid := strings.TrimSpace(managed.ps.NativeThreadID()); tid != "" {
			st.BindProviderThread(effProfile.Driver, effProfile.ProviderInstanceID, effProfile.ServerID, tid, turnStartedAt)
		}
		if mergeBackPrefix != "" {
			sc := st.EnsureSideChatState()
			sc.MergeBackPending = false
			sc.MergeBackDigest = ""
			sc.MergeBackSourceSessionID = ""
			if sc.MergeBackPrefix != "" && !slices.Contains(sc.MergeBackPrefixes, sc.MergeBackPrefix) {
				sc.MergeBackPrefixes = append(sc.MergeBackPrefixes, sc.MergeBackPrefix)
			}
			sc.MergeBackPrefix = mergeBackPrefix
			if !slices.Contains(sc.MergeBackPrefixes, mergeBackPrefix) {
				sc.MergeBackPrefixes = append(sc.MergeBackPrefixes, mergeBackPrefix)
			}
		}
		if st.IsSideChat() {
			sc := st.EnsureSideChatState()
			if turnID != "" && !slices.Contains(sc.OwnTurnIDs, turnID) {
				sc.OwnTurnIDs = append(sc.OwnTurnIDs, turnID)
			}
			if !isSlashCmd {
				if deliveredSideContext != "" && !sc.ForkedFromParent {
					sc.ContextDigest = deliveredSideContext
				}
				sc.ContextDelivered = true
			}
			sc.ForkPending = false
		} else if deliverContext {
			sc := st.EnsureSideChatState()
			if deliveredSideContext != "" && !sc.ForkedFromParent {
				sc.ContextDigest = deliveredSideContext
			}
			sc.ContextDelivered = true
		}
	})
	if err == nil {
		s.notifyIndexChanged(s.withPendingCounts(turnSnap))
	}

	return updated, turnID, nil
}

func (s *Service) handleSynchronousStartError(
	ctx context.Context,
	sessionID string,
	prompt string,
	effProfile ExecutionProfile,
	isSchedulerTurn bool,
	startErr error,
) (Session, string, error) {
	isRL, isTrans := classifyFaultError(startErr.Error())
	if (isRL || isTrans) && s.HookChain() != nil {
		if latest, _, ok := s.store.FindSession(sessionID); ok {
			diff, cmds, files := s.SessionDiffAndCommands(sessionID)
			outcome := TurnOutcome{
				Status:           "failed",
				UnifiedDiff:      diff,
				RecentCommands:   cmds,
				TouchedFiles:     files,
				ActiveProfile:    effProfile.Clone(),
				ErrorText:        startErr.Error(),
				IsRateLimited:    isRL,
				IsTransientFault: isTrans,
			}
			sessCopy := cloneSession(latest)
			action, hcErr := s.HookChain().RunOnTurnSettled(ctx, &sessCopy, outcome)
			if hcErr == nil && action.Kind == SettledRetryWithFailover && action.ProfileOverride != nil {
				if s.incSchedulerLoopCount(sessionID) <= s.maxSchedulerContinuations() {
					if action.TimelineEvent != nil {
						s.EmitSchedulerEvent(sessionID, *action.TimelineEvent)
					}
					nextOpts := TurnOptions{
						RuntimeMode:     latest.RuntimeMode,
						ProfileOverride: action.ProfileOverride,
						Handoff:         action.Handoff,
						AppendContext:   action.AppendContext,
						IsSchedulerTurn: true,
					}
					nextPrompt := strings.TrimSpace(action.NextPrompt)
					if nextPrompt == "" {
						nextPrompt = prompt
					}
					return s.executeScheduledOrDirectTurn(ctx, sessionID, nextPrompt, nextOpts)
				}
			}
		}
	}

	s.clearTurnCycleStartedAt(sessionID)
	failed, failSnap, _ := s.store.UpdateSession(sessionID, func(st *Session) {
		st.Status = "error"
		st.TurnStartedAt = nil
		st.LastError = startErr.Error()
		if !st.IsSideChat() {
			st.HasUnread = true
		}
	})
	s.notifyIndexChanged(s.withPendingCounts(failSnap))
	_ = isSchedulerTurn
	return failed, "", startErr
}

func (s *Service) beginTurnTracking(sessionID, prompt string, profile ExecutionProfile, isSchedulerTurn bool) {
	s.schedMu.Lock()
	if s.turnTrackBySess == nil {
		s.turnTrackBySess = make(map[string]*activeTurnTracking)
	}
	s.turnTrackBySess[sessionID] = &activeTurnTracking{
		prompt:          prompt,
		activeProfile:   profile.Clone(),
		isSchedulerTurn: isSchedulerTurn,
		startedAt:       time.Now(),
	}
	s.schedMu.Unlock()
}

func (s *Service) setTurnTrackingID(sessionID, turnID string) {
	if strings.TrimSpace(turnID) == "" {
		return
	}
	s.schedMu.Lock()
	if tr := s.turnTrackBySess[sessionID]; tr != nil {
		tr.turnID = turnID
	}
	s.schedMu.Unlock()
}

func (s *Service) takeTurnTracking(sessionID string) *activeTurnTracking {
	s.schedMu.Lock()
	tr := s.turnTrackBySess[sessionID]
	delete(s.turnTrackBySess, sessionID)
	s.schedMu.Unlock()
	return tr
}

func (s *Service) resetSchedulerLoopCount(sessionID string) {
	s.schedMu.Lock()
	delete(s.schedLoopCount, sessionID)
	s.schedMu.Unlock()
}

func (s *Service) incSchedulerLoopCount(sessionID string) int {
	s.schedMu.Lock()
	if s.schedLoopCount == nil {
		s.schedLoopCount = make(map[string]int)
	}
	s.schedLoopCount[sessionID]++
	n := s.schedLoopCount[sessionID]
	s.schedMu.Unlock()
	return n
}

func (s *Service) sessionHasDelegatedWake(sessionID string) bool {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return false
	}
	if hc := s.HookChain(); hc != nil {
		for _, mod := range hc.Modules() {
			if insp, ok := mod.(SwarmPendingInspector); ok && insp.HasPendingWork(&sess) {
				return true
			}
		}
	}
	return false
}

// evaluateSchedulerApproval runs HookChain.RunOnApprovalRequest synchronously before enqueueing pendingReqs.
// Interactive user-input requests (AskUserQuestion / PendingRequestUserInput / IsUserInput) are NEVER blocked.
func (s *Service) evaluateSchedulerApproval(ctx context.Context, sess Session, req ApprovalRequest) (ApprovalDecision, error) {
	if req.IsUserInput || req.Kind == PendingRequestUserInput || strings.EqualFold(strings.TrimSpace(req.ToolName), "AskUserQuestion") {
		return ApprovalDecision{Action: ApprovalPassThrough}, nil
	}
	if allSchedulersNil(&sess) {
		return ApprovalDecision{Action: ApprovalPassThrough}, nil
	}
	hc := s.HookChain()
	if hc == nil {
		return ApprovalDecision{Action: ApprovalPassThrough}, nil
	}
	sessCopy := cloneSession(sess)
	return hc.RunOnApprovalRequest(ctx, &sessCopy, req)
}

func (s *Service) handleDriverApproval(ctx context.Context, sessionID string, req ApprovalRequest) (RequestDecision, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return RequestDecision{Action: "decline"}, nil
	}

	isUserInput := req.IsUserInput || req.Kind == PendingRequestUserInput || strings.EqualFold(strings.TrimSpace(req.ToolName), "AskUserQuestion")
	if !isUserInput {
		dec, err := s.evaluateSchedulerApproval(ctx, sess, req)
		if err != nil {
			return RequestDecision{Action: "decline"}, err
		}
		switch dec.Action {
		case ApprovalDeny:
			return RequestDecision{
				Action:             "decline",
				HandlerAttribution: dec.HandledBy,
				Answers:            map[string][]string{"reason": {dec.Reason}},
			}, nil
		case ApprovalAllow:
			return RequestDecision{
				Action:             "accept",
				HandlerAttribution: dec.HandledBy,
			}, nil
		}
		if NormalizeRuntimeMode(sess.RuntimeMode) == RuntimeModeFullAccess {
			return RequestDecision{Action: "accept"}, nil
		}
	}

	kind := req.Kind
	if isUserInput {
		kind = PendingRequestUserInput
	} else if kind == "" {
		kind = PendingRequestDynamicToolCall
	}
	pendingReq := PendingRequest{
		ID:                req.RequestID,
		Kind:              kind,
		SessionID:         sess.ID,
		ThreadID:          sess.ActiveNativeThreadID(),
		TurnID:            firstNonEmptyString(req.TurnID, s.activeTurn(sess.ID)),
		ItemID:            req.ItemID,
		ToolName:          req.ToolName,
		ToolNamespace:     req.ToolNamespace,
		Command:           req.Command,
		Cwd:               req.Cwd,
		ToolArguments:     string(req.Arguments),
		AllowSessionScope: !isUserInput,
	}
	if isUserInput && len(req.Arguments) > 0 {
		pendingReq.Questions = parseApprovalUserQuestions(req.Arguments)
	}
	defaultResp := RequestDecision{Action: "cancel"}
	rawResp, err := s.waitPendingRequest(ctx, pendingReq, defaultResp, func(decision RequestDecision) (any, string, error) {
		outcome := strings.TrimSpace(decision.Action)
		if outcome == "" {
			if isUserInput {
				outcome = "answered"
			} else {
				outcome = "accepted"
			}
		}
		return decision, outcome, nil
	})
	if err != nil {
		return defaultResp, err
	}
	if dec, ok := rawResp.(RequestDecision); ok {
		return dec, nil
	}
	return defaultResp, nil
}

func parseApprovalUserQuestions(raw json.RawMessage) []PendingQuestion {
	var parsed struct {
		Questions []struct {
			ID          string `json:"id"`
			Header      string `json:"header"`
			Question    string `json:"question"`
			MultiSelect bool   `json:"multiSelect"`
			Options     []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(raw, &parsed) != nil || len(parsed.Questions) == 0 {
		return nil
	}
	out := make([]PendingQuestion, 0, len(parsed.Questions))
	for i, q := range parsed.Questions {
		id := strings.TrimSpace(q.ID)
		if id == "" {
			id = fmt.Sprintf("q-%d", i+1)
		}
		opts := make([]PendingQuestionOption, 0, len(q.Options))
		for _, o := range q.Options {
			opts = append(opts, PendingQuestionOption{
				Label:       o.Label,
				Description: o.Description,
			})
		}
		out = append(out, PendingQuestion{
			ID:            id,
			Header:        q.Header,
			Question:      q.Question,
			IsMultiSelect: q.MultiSelect,
			Options:       opts,
		})
	}
	return out
}

// observeStep records command/file summaries for HandoffBundle and fans out StepEvents to HookChain.
func (s *Service) observeStep(ctx context.Context, sessionID string, step StepEvent) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if step.Kind == StepKindCommand && step.ExitCode != nil {
		s.RecordSessionCommand(sid, CommandSummary{
			Command:    strings.TrimSpace(step.Command),
			Cwd:        strings.TrimSpace(step.Cwd),
			ExitCode:   int(*step.ExitCode),
			DurationMs: step.DurationMs,
			StderrTail: firstNonEmptyString(step.StderrTail, step.Output),
		})
	}
	if len(step.Changes) > 0 {
		files := make([]string, 0, len(step.Changes))
		for _, ch := range step.Changes {
			if p := strings.TrimSpace(ch.Path); p != "" {
				files = append(files, p)
			}
		}
		if len(files) > 0 {
			s.RecordSessionCommand(sid, CommandSummary{}, files...)
		}
	}
	if step.TokensDelta > 0 || step.TotalTokens > 0 {
		s.schedMu.Lock()
		if tr := s.turnTrackBySess[sid]; tr != nil {
			if step.TokensDelta > 0 {
				tr.tokensUsed += step.TokensDelta
			} else if step.TotalTokens > tr.tokensUsed {
				tr.tokensUsed = step.TotalTokens
			}
		}
		s.schedMu.Unlock()
	}

	sess, _, ok := s.store.FindSession(sid)
	if !ok || allSchedulersNil(&sess) {
		return
	}
	hc := s.HookChain()
	if hc == nil {
		return
	}
	sessCopy := cloneSession(sess)
	_ = hc.RunOnStepObserved(ctx, &sessCopy, step)
}

func (s *Service) handleDriverSessionEvent(sessionID string, ev SessionEvent) {
	ev.SessionID = sessionID
	if ev.ThreadID == "" {
		if sess, _, ok := s.store.FindSession(sessionID); ok {
			ev.ThreadID = sess.ActiveNativeThreadID()
		}
	}

	switch ev.Type {
	case "turn_started":
		if ev.TurnID != "" {
			s.onNotificationTurnStarted(sessionID, ev.TurnID)
			s.setTurnTrackingID(sessionID, ev.TurnID)
		}
		s.emitEvent(ev)
		return

	case "agent_delta":
		if ev.Delta != "" {
			s.noteOutputDelta(sessionID, outputDeltaText, len(ev.Delta), time.Now())
			s.schedMu.Lock()
			if tr := s.turnTrackBySess[sessionID]; tr != nil {
				tr.assistantText.WriteString(ev.Delta)
			}
			s.schedMu.Unlock()
		}
		s.batcher.Add(ev)
		return

	case "reasoning_summary_delta", "reasoning_text_delta":
		if ev.Delta != "" {
			s.noteOutputDelta(sessionID, outputDeltaReasoning, len(ev.Delta), time.Now())
		}
		s.batcher.Add(ev)
		return

	case "plan_delta", "command_output_delta", "file_change_delta":
		s.batcher.Add(ev)
		return

	case "item_started":
		if ev.Item != nil {
			switch ev.Item.Kind {
			case "command", "file_change", "mcp_tool", "web_search", "subagent":
				s.closeDecodeWindowAtToolStart(sessionID, time.Now())
			}
		}
		s.emitEvent(ev)
		return

	case "turn_diff_updated":
		s.runtimeMu.Lock()
		s.turnDiffBySession[sessionID] = ev.Text
		s.runtimeMu.Unlock()
		s.emitEvent(ev)
		return

	case "token_usage_updated":
		if ev.TokenUsage != nil {
			incoming := *cloneTokenUsage(ev.TokenUsage)
			var measuredRate float64
			if incoming.TokensPerSecond <= 0 && incoming.LastOutputTokens > 0 {
				if tokens, decodeDur := s.consumeOutputRateWindow(sessionID, incoming.LastOutputTokens, incoming.LastReasoningOutputTokens, time.Now()); tokens > 0 {
					measuredRate = computeRoundedTokensPerSec(tokens, decodeDur)
				}
			}
			s.tokenMu.Lock()
			prev, hasPrev := s.tokenUsageBySession[sessionID]
			if incoming.ModelContextWindow == nil && hasPrev && prev.ModelContextWindow != nil {
				v := *prev.ModelContextWindow
				incoming.ModelContextWindow = &v
			}
			if measuredRate > 0 {
				incoming.TokensPerSecond = measuredRate
			} else if incoming.TokensPerSecond <= 0 && hasPrev && prev.TokensPerSecond > 0 {
				incoming.TokensPerSecond = prev.TokensPerSecond
			}
			nextUsed := s.notePreCompactionFromUsageLocked(sessionID, hasPrev, prev, incoming)
			if s.tokenUsageBySession == nil {
				s.tokenUsageBySession = make(map[string]TokenUsageSnapshot)
			}
			s.tokenUsageBySession[sessionID] = incoming
			s.tokenMu.Unlock()
			s.fillPendingCompactionToTokens(sessionID, nextUsed)
			ev.TokenUsage = cloneTokenUsage(&incoming)

			tok := incoming.LastTurnTotalTokens
			if tok <= 0 {
				tok = incoming.TotalTokens
			}
			if tok > 0 {
				s.observeStep(context.Background(), sessionID, StepEvent{
					TurnID:      firstNonEmptyString(ev.TurnID, s.activeTurn(sessionID)),
					Kind:        StepKindTokenUsage,
					TotalTokens: tok,
				})
			}
		}
		s.emitEvent(ev)
		return

	case "error":
		if strings.TrimSpace(ev.Error) != "" {
			isRL, isTrans := classifyFaultError(ev.Error)
			s.schedMu.Lock()
			if tr := s.turnTrackBySess[sessionID]; tr != nil {
				tr.lastError = ev.Error
				if isRL {
					tr.isRateLimited = true
				}
				if isTrans || ev.WillRetry {
					tr.isTransientFault = true
				}
			}
			s.schedMu.Unlock()
		}
		s.emitEvent(ev)
		return

	case "item_completed":
		if ev.Item != nil {
			if ev.Item.Kind == "user" {
				raw := strings.TrimSpace(ev.Item.Text)
				cleaned := StripHandoffContext(ev.Item.Text)
				if sess, _, ok := s.store.FindSession(sessionID); ok {
					cleaned = StripConversationContext(ev.Item.Text, sess)
				}
				if strings.HasPrefix(raw, schedulerContextOpenTag) &&
					strings.TrimSpace(cleaned) == "" &&
					len(ev.Item.Media) == 0 &&
					len(ev.Item.Attachments) == 0 &&
					len(ev.Item.Skills) == 0 &&
					len(ev.Item.Mentions) == 0 {
					return
				}
				itemCopy := cloneTurnItem(*ev.Item)
				itemCopy.Text = cleaned
				ev.Item = &itemCopy
				ev.Text = cleaned
			}
			if (ev.Item.Kind == "assistant" || ev.Item.Kind == "commentary") && ev.Item.Text != "" {
				s.schedMu.Lock()
				if tr := s.turnTrackBySess[sessionID]; tr != nil && tr.assistantText.Len() == 0 {
					tr.assistantText.WriteString(ev.Item.Text)
				}
				s.schedMu.Unlock()
			}
			if ev.Item.Kind == "compaction" && strings.EqualFold(strings.TrimSpace(ev.Item.Status), "completed") {
				s.observeStep(context.Background(), sessionID, StepEvent{
					TurnID: firstNonEmptyString(ev.TurnID, s.activeTurn(sessionID)),
					ItemID: ev.Item.ID,
					Kind:   StepKindCompaction,
				})
			}
			switch ev.Item.Kind {
			case "command", "file_change", "mcp_tool", "web_search", "subagent":
				s.resetDecodeWindowAfterTool(sessionID, time.Now())
			}
		}
		s.emitEvent(ev)
		return

	case "turn_completed":
		s.finishDriverTurn(sessionID, ev)
		return

	default:
		s.emitEvent(ev)
	}
}

func (s *Service) finishDriverTurn(sessionID string, ev SessionEvent) {
	s.batcher.FlushTurn(sessionID, ev.TurnID)
	s.cancelPendingRequestsForTurn(sessionID, ev.TurnID, "cancelled")
	elapsedMs := s.completeTurnRuntime(sessionID, ev.TurnID)
	durMs := ev.DurationMs
	if durMs <= 0 {
		durMs = elapsedMs
	}

	status := strings.ToLower(strings.TrimSpace(ev.Status))
	if status == "" {
		if strings.TrimSpace(ev.Error) != "" {
			status = "failed"
		} else {
			status = "completed"
		}
	}
	nextStatus := "idle"
	switch status {
	case "failed", "error":
		status = "failed"
		nextStatus = "error"
	case "interrupted", "cancelled":
		status = "interrupted"
		nextStatus = "interrupted"
	default:
		status = "completed"
		nextStatus = "idle"
	}

	errMsg := strings.TrimSpace(ev.Error)
	tr := s.takeTurnTracking(sessionID)
	if errMsg == "" && tr != nil {
		errMsg = strings.TrimSpace(tr.lastError)
	}

	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return
	}
	willDrainQueue := s.hasQueuedTurns(sessionID) &&
		(status == "completed" || (status == "interrupted" && s.hasQueuedPriorityTurn(sessionID)))

	outcome := s.buildTurnOutcome(sessionID, ev.TurnID, status, errMsg, durMs, tr, sess)
	promptToRetry := ""
	if tr != nil {
		promptToRetry = tr.prompt
	}
	schedHandlesPostTurn := s.HookChain() != nil && (!allSchedulersNil(&sess) || outcome.IsRateLimited || outcome.IsTransientFault)
	holdRunning := s.beginPostTurnSettlement(turnCompletionState{
		sessionID:      sessionID,
		turnID:         ev.TurnID,
		turnStatus:     status,
		terminalStatus: nextStatus,
		errMsg:         errMsg,
		suppressUnread: status == "interrupted" || willDrainQueue || sess.IsHiddenChild(),
		markSideChat:   status == "completed",
	}, willDrainQueue, schedHandlesPostTurn)

	ev.Status = status
	ev.DurationMs = durMs
	ev.Error = errMsg
	ev.WillContinue = holdRunning
	s.persistACPTurnSnapshot(sessionID, sess, ev, promptToRetry)
	s.emitEvent(ev)
	s.persistClaudeTurnSnapshot(sessionID, sess)
	if sess.EffectiveEngine() == EngineClaude && strings.EqualFold(strings.TrimSpace(status), "completed") {
		s.scheduleClaudeIdleCompactionTimer(sessionID)
	}

	s.scheduleTurnSettled(sessionID, outcome, promptToRetry, willDrainQueue)
}

func (s *Service) buildTurnOutcome(
	sessionID, turnID, status, errMsg string,
	durMs int64,
	tr *activeTurnTracking,
	sess Session,
) TurnOutcome {
	diff, cmds, files := s.SessionDiffAndCommands(sessionID)
	outcome := TurnOutcome{
		TurnID:         turnID,
		Status:         status,
		UnifiedDiff:    diff,
		TouchedFiles:   files,
		RecentCommands: cmds,
		DurationMs:     durMs,
		ActiveProfile:  sess.UserSelection.Clone(),
		ErrorText:      errMsg,
	}
	if tr != nil {
		if strings.TrimSpace(tr.activeProfile.Driver) != "" || strings.TrimSpace(tr.activeProfile.ID) != "" {
			outcome.ActiveProfile = tr.activeProfile.Clone()
		}
		outcome.AssistantText = tr.assistantText.String()
		outcome.TokensUsed = tr.tokensUsed
		outcome.ControlSignal = tr.controlSignal
		outcome.ControlPayload = tr.controlPayload
		outcome.GoalCompleted = tr.goalCompleted
		outcome.IsRateLimited = tr.isRateLimited
		outcome.IsTransientFault = tr.isTransientFault
		if outcome.DurationMs <= 0 && !tr.startedAt.IsZero() {
			outcome.DurationMs = time.Since(tr.startedAt).Milliseconds()
		}
	}
	if status == "failed" && errMsg != "" {
		isRL, isTrans := classifyFaultError(errMsg)
		if isRL {
			outcome.IsRateLimited = true
		}
		if isTrans {
			outcome.IsTransientFault = true
		}
	}
	return outcome
}

func (s *Service) scheduleTurnSettled(sessionID string, outcome TurnOutcome, retryPrompt string, willDrainQueue bool) {
	s.procMu.Lock()
	closed := s.closed
	s.procMu.Unlock()
	if closed {
		return
	}

	settledEpoch := s.sessionTurnEpoch(sessionID)
	s.schedWG.Add(1)
	go func() {
		defer s.schedWG.Done()
		s.runTurnSettled(sessionID, settledEpoch, outcome, retryPrompt, willDrainQueue)
	}()
}

func (s *Service) runTurnSettled(sessionID string, settledEpoch uint64, outcome TurnOutcome, retryPrompt string, willDrainQueue bool) {
	ctx := s.schedCtx
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		s.releaseHeldTurnCompletion(sessionID, settledEpoch, true, "", "")
		return
	}
	// If a newer turn has already started on sessionID (e.g., via Swarm doorbell WakeSession
	// or an explicit user turn), skip stale settlement hooks to avoid duplicate overlapping turns.
	if s.sessionTurnEpoch(sessionID) != settledEpoch || s.isTurnActive(sessionID) {
		return
	}

	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		s.clearHeldTurnCompletion(sessionID)
		return
	}

	// Zero overhead on default single-model direct chat unless P1 fault recovery applies.
	if hc := s.HookChain(); hc != nil && (!allSchedulersNil(&sess) || outcome.IsRateLimited || outcome.IsTransientFault) {
		sessCopy := cloneSession(sess)
		action, err := hc.RunOnTurnSettled(ctx, &sessCopy, outcome)
		if err != nil {
			s.diagEvent("agent", "scheduler.settled_error", map[string]any{
				"session_id": sessionID,
				"error":      err.Error(),
			})
		} else {
			if action.TimelineEvent != nil && !moduleEmitsOwnSettledEvent(action.TimelineEvent.Module) {
				s.EmitSchedulerEvent(sessionID, *action.TimelineEvent)
			}
			switch action.Kind {
			case SettledContinueTurn, SettledRetryWithFailover:
				nextEpoch, reserved := s.tryReserveTurnSlot(sessionID, settledEpoch, true)
				if !reserved {
					// Another turn won admission while OnTurnSettled was evaluating; do not duplicate.
					return
				}
				if s.incSchedulerLoopCount(sessionID) > s.maxSchedulerContinuations() {
					s.releaseTurnSlotIfEpoch(sessionID, nextEpoch)
					s.clearTurnCycleStartedAt(sessionID)
					s.EmitSchedulerEvent(sessionID, SchedulerEventMeta{
						Module:       "kernel",
						EventKind:    "loop_guard",
						Title:        "Scheduler continuation loop limit reached",
						Detail:       fmt.Sprintf("Stopped after %d consecutive automatic turns.", s.maxSchedulerContinuations()),
						TargetTurnID: outcome.TurnID,
						CreatedAtMs:  time.Now().UnixMilli(),
					})
					s.releaseHeldTurnCompletion(sessionID, settledEpoch, true, "", "")
					return
				}
				nextPrompt := strings.TrimSpace(action.NextPrompt)
				if nextPrompt == "" {
					nextPrompt = strings.TrimSpace(retryPrompt)
				}
				if nextPrompt == "" {
					nextPrompt = "Continue executing the active task."
				}
				nextOpts := TurnOptions{
					RuntimeMode:     sess.RuntimeMode,
					ProfileOverride: action.ProfileOverride,
					Handoff:         action.Handoff,
					AppendContext:   action.AppendContext,
					IsSchedulerTurn: true,
				}
				if _, _, startErr := s.executeScheduledOrDirectTurnWithEpoch(ctx, sessionID, nextPrompt, nextOpts, nextEpoch); startErr != nil {
					s.clearTurnCycleStartedAt(sessionID)
					s.diagEvent("agent", "scheduler.continue_failed", map[string]any{
						"session_id": sessionID,
						"kind":       string(action.Kind),
						"error":      startErr.Error(),
					})
					s.releaseHeldTurnCompletion(sessionID, settledEpoch, true, "error", startErr.Error())
				}
				return

			case SettledDeferredToSwarm:
				// Coordinator sleeps cleanly at zero token cost while Swarm workers remain in flight.
				s.clearTurnCycleStartedAt(sessionID)
				s.releaseHeldTurnCompletion(sessionID, settledEpoch, true, "", "")
				return
			}
		}
	}

	if s.sessionTurnEpoch(sessionID) == settledEpoch && !s.isTurnActive(sessionID) {
		s.clearTurnCycleStartedAt(sessionID)
		if s.hasPendingDaemonRecycle() {
			_ = s.maybeRecycleDeferredDaemon()
		}
		latestSess, _, found := s.store.FindSession(sessionID)
		if found {
			sess = latestSess
		}
		threadID := sess.ActiveNativeThreadID()
		completedOK := strings.EqualFold(strings.TrimSpace(outcome.Status), "completed")
		if !sess.IsSubagent() && completedOK && outcome.TurnID != "" {
			titleStarted := s.maybeGenerateSessionTitle(sess, threadID, outcome.TurnID)
			if willDrainQueue && ctx.Err() == nil && s.sessionTurnEpoch(sessionID) == settledEpoch && !s.isTurnActive(sessionID) {
				s.invalidatePromptSuggestion(sessionID)
				s.drainNextQueuedTurn(sessionID)
				return
			}
			if !titleStarted && !willDrainQueue {
				s.maybeSamplePromptSuggestion(sess, threadID, outcome.TurnID)
			}
			s.releaseHeldTurnCompletion(sessionID, settledEpoch, true, "", "")
			return
		}
		if willDrainQueue && ctx.Err() == nil && s.sessionTurnEpoch(sessionID) == settledEpoch && !s.isTurnActive(sessionID) {
			s.drainNextQueuedTurn(sessionID)
			return
		}
		s.invalidatePromptSuggestion(sessionID)
		s.releaseHeldTurnCompletion(sessionID, settledEpoch, true, "", "")
		return
	}
	if willDrainQueue && ctx.Err() == nil && s.sessionTurnEpoch(sessionID) == settledEpoch && !s.isTurnActive(sessionID) {
		s.drainNextQueuedTurn(sessionID)
		return
	}
	s.releaseHeldTurnCompletion(sessionID, settledEpoch, true, "", "")
}

func moduleEmitsOwnSettledEvent(module string) bool {
	switch strings.ToLower(strings.TrimSpace(module)) {
	case "goal", "orchestrator", "swarm":
		return true
	default:
		return false
	}
}

func classifyFaultError(errText string) (isRateLimited bool, isTransient bool) {
	low := strings.ToLower(strings.TrimSpace(errText))
	if low == "" {
		return false, false
	}
	rateTokens := []string{"429", "rate limit", "rate_limit", "ratelimit", "too many requests", "quota exceeded", "usage limit"}
	for _, tok := range rateTokens {
		if strings.Contains(low, tok) {
			return true, false
		}
	}
	transientTokens := []string{"502", "503", "504", "overloaded", "temporarily unavailable", "service unavailable", "transient", "connection reset", "eof"}
	for _, tok := range transientTokens {
		if strings.Contains(low, tok) {
			return false, true
		}
	}
	return false, false
}

func buildScheduledPrompt(prompt string, plan TurnPlan, handoff *HandoffBundle) string {
	var parts []string
	if handoff != nil {
		parts = append(parts, FormatHandoffContext(*handoff))
	}
	if len(plan.AppendContext) > 0 {
		var ctxBlocks []string
		for _, blk := range plan.AppendContext {
			if t := strings.TrimSpace(blk); t != "" && !slices.Contains(ctxBlocks, t) {
				ctxBlocks = append(ctxBlocks, t)
			}
		}
		if len(ctxBlocks) > 0 {
			parts = append(parts, schedulerContextOpenTag+"\n"+strings.Join(ctxBlocks, "\n\n")+"\n"+schedulerContextCloseTag)
		}
	}
	userText := prompt
	if prefix := strings.TrimSpace(plan.PromptPrefix); prefix != "" {
		userText = prefix + "\n\n" + userText
	}
	if len(parts) == 0 {
		return userText
	}
	return strings.Join(parts, "\n\n") + conversationContextSeparator + userText
}

func (s *Service) hasLiveProviderSession(sessionID string) bool {
	s.providerMu.Lock()
	managed := s.providerSessions[sessionID]
	s.providerMu.Unlock()
	return managed != nil && managed.ps != nil && managed.ps.Alive()
}

func (s *Service) closeLiveProviderSession(sessionID string) {
	s.providerMu.Lock()
	managed := s.providerSessions[sessionID]
	delete(s.providerSessions, sessionID)
	s.providerMu.Unlock()
	if managed != nil && managed.ps != nil {
		_ = managed.ps.Close()
	}
}

func (s *Service) interruptLiveProviderSession(ctx context.Context, sessionID string) (handled bool, err error) {
	s.providerMu.Lock()
	managed := s.providerSessions[sessionID]
	s.providerMu.Unlock()
	if managed == nil || managed.ps == nil {
		return false, nil
	}
	turnID, queued := s.activeOrRequestInterrupt(sessionID)
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	if queued || turnID == "" {
		return true, nil
	}
	return true, managed.ps.InterruptTurn(ctx, turnID)
}

func (s *Service) steerLiveProviderSession(ctx context.Context, sess Session, opts StartTurnOptions) (Session, string, bool, bool, error) {
	s.providerMu.Lock()
	managed := s.providerSessions[sess.ID]
	var (
		ps          ProviderSession
		model       string
		effort      string
		serviceTier string
	)
	if managed != nil {
		ps = managed.ps
		model = managed.model
		effort = managed.effort
		serviceTier = managed.serviceTier
	}
	s.providerMu.Unlock()
	if ps == nil || !ps.Alive() {
		return Session{}, "", false, false, nil
	}
	expectedTurnID := s.activeTurn(sess.ID)
	if sess.Status != "running" || expectedTurnID == "" {
		return Session{}, "", false, false, nil
	}
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	cleanMedia = s.prepareSessionMediaForSend(sess.ID, cleanMedia)
	cleanAttachments = syncAttachmentsFromMedia(cleanMedia)

	req := ProviderTurnRequest{
		SessionID:   sess.ID,
		TurnIDHint:  expectedTurnID,
		Prompt:      orchestratorExecuteSteerDirective(sess, opts.Prompt),
		Model:       firstNonEmptyString(opts.Model, model),
		Effort:      firstNonEmptyString(opts.ReasoningEffort, effort),
		ServiceTier: firstNonEmptyString(opts.ServiceTier, serviceTier),
		RuntimeMode: NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode)),
		Attachments: cleanAttachments,
		Media:       cleanMedia,
		Skills:      cleanSkills,
		Mentions:    cleanMentions,
	}
	turnID, steered, err := ps.SteerTurn(ctx, req)
	if err != nil {
		return Session{}, "", false, true, err
	}
	if turnID == "" {
		turnID = expectedTurnID
	}
	return sess, turnID, steered, true, nil
}

// closeSchedulerRuntime shuts down in-flight settled hooks, live ProviderSessions, MCPGateway,
// registered ProviderDrivers, and releases clean worktrees while preserving dirty ones.
func (s *Service) closeSchedulerRuntime() {
	if s.schedCancel != nil {
		s.schedCancel()
	}

	// Wait boundedly for any in-flight OnTurnSettled goroutines to exit.
	done := make(chan struct{})
	go func() {
		s.schedWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}

	// Close all live ProviderSessions.
	s.providerMu.Lock()
	liveSessions := make([]*managedProviderSession, 0, len(s.providerSessions))
	for id, managed := range s.providerSessions {
		if managed != nil {
			liveSessions = append(liveSessions, managed)
		}
		delete(s.providerSessions, id)
	}
	s.providerMu.Unlock()
	for _, managed := range liveSessions {
		if managed.ps != nil {
			_ = managed.ps.Close()
		}
	}

	// Snapshot gateway, drivers, and worktree manager before tearing down outside locks.
	s.hookMu.Lock()
	gw := s.mcpGateway
	wtMgr := s.worktreeMgr
	drivers := make([]ProviderDriver, 0, len(s.drivers))
	for _, drv := range s.drivers {
		if drv != nil {
			drivers = append(drivers, drv)
		}
	}
	s.hookMu.Unlock()

	// Close MCPGateway (revoking all Bearer tokens and stopping its HTTP listener if started).
	if gw != nil {
		for _, sess := range s.store.Snapshot().Sessions {
			gw.RevokeSession(sess.ID)
		}
		if closer, ok := gw.(io.Closer); ok {
			_ = closer.Close()
		}
	}

	// Close all registered ProviderDrivers cleanly.
	for _, drv := range drivers {
		_ = drv.Close()
	}

	// Release clean worktrees while preserving any dirty worktrees with uncommitted changes.
	if wtMgr != nil {
		relCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		snap := s.store.Snapshot()
		seenProjects := make(map[string]bool, len(snap.Projects))
		for _, proj := range snap.Projects {
			if proj.ID == "" || seenProjects[proj.ID] {
				continue
			}
			seenProjects[proj.ID] = true
			leases := wtMgr.ListByProject(proj.ID)
			if len(leases) == 0 {
				continue
			}
			statuses, _ := wtMgr.SampleStatuses(relCtx, proj.ID)
			for _, lease := range leases {
				if st, ok := statuses[lease.ID]; ok && st.Dirty {
					continue
				}
				_ = wtMgr.Release(relCtx, lease.ID, false)
			}
		}
	}
}
