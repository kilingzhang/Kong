//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"slices"
	"strings"
	"time"
)

type turnSetupPlanResult struct {
	sess                agentproto.Session
	proj                agentproto.Project
	cwd                 string
	plan                TurnPlan
	effProfile          agentproto.ExecutionProfile
	effRuntime          string
	isScheduledOverride bool
	abortedEarly        bool
	abortedSess         agentproto.Session
}

func (s *Service) prepareTurnPlanAndProfile(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.TurnOptions) (turnSetupPlanResult, error) {
	sessionID := sess.ID
	cwd := s.resolveSessionCwd(sess, proj)
	schedActive := !allSchedulersNil(&sess)

	// Fresh user turns reset P3 watermarks when schedulers are active.
	if !opts.IsSchedulerTurn {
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
	if len(opts.UserTurnContext) > 0 {
		plan.UserTurnContext = append(plan.UserTurnContext, opts.UserTurnContext...)
	}
	if len(opts.AllowedTools) > 0 {
		plan.AllowedTools = append(plan.AllowedTools, opts.AllowedTools...)
	}

	if schedActive {
		if hc := s.HookChain(); hc != nil {
			sessCopy := agentproto.CloneSession(sess)
			if err := hc.RunBeforeTurnStart(ctx, &sessCopy, &plan); err != nil {
				return turnSetupPlanResult{abortedSess: sess}, err
			}
			if strings.TrimSpace(plan.AbortReason) != "" {
				if plan.AbortAsPaused {
					s.clearTurnCycleStartedAt(sessionID)
					updated, snap, uErr := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
						st.Status = "idle"
						st.TurnStartedAt = nil
					})
					if uErr == nil {
						s.notifyIndexChanged(s.withPendingCounts(snap))
						return turnSetupPlanResult{abortedEarly: true, abortedSess: updated}, nil
					}
					return turnSetupPlanResult{abortedEarly: true, abortedSess: sess}, nil
				}
				return turnSetupPlanResult{abortedSess: sess}, errors.New(strings.TrimSpace(plan.AbortReason))
			}
			if latest, latestProj, found := s.store.FindSession(sessionID); found {
				sess = latest
				proj = latestProj
				cwd = s.resolveSessionCwd(sess, proj)
			}
		}
	}

	// A bot's chat carries who the bot is and its files on every turn, and a
	// session it started carries its AGENTS.md.
	if sess.IsBotChat() && sess.BotHost == "" {
		s.noteTalkerTurnBegan(sess)
	}
	if blk, ok := s.botTurnBlock(sess); ok {
		if character := s.botCharacterApart(sess); character != "" {
			plan.AppendContext = append(plan.AppendContext, character)
		}
		plan.AppendContext = append(plan.AppendContext, blk)
	} else if blk, ok := s.botWorkBlock(ctx, sess); ok {
		plan.AppendContext = append(plan.AppendContext, blk)
	}

	// Resolve effective profile & RuntimeMode while strictly separating UserSelection / persisted RuntimeMode from TurnOverride.
	// A Bot on a computer it may not use by itself has its engine ask Kong.
	if strings.TrimSpace(plan.RuntimeModeOverride) == "" && s.botMustAsk(ctx, sess) {
		plan.RuntimeModeOverride = agentproto.RuntimeModeReviewed
	}
	persistedRuntime := sess.RuntimeModeFor(opts.RuntimeMode)
	effRuntime := persistedRuntime
	if strings.TrimSpace(plan.RuntimeModeOverride) != "" {
		effRuntime = agentproto.NormalizeRuntimeMode(plan.RuntimeModeOverride)
	}
	isScheduledOverride := plan.ProfileOverride != nil

	var effProfile agentproto.ExecutionProfile
	if isScheduledOverride {
		effProfile = agentproto.NormalizeExecutionProfile(*plan.ProfileOverride)
	} else {
		effProfile = sess.UserSelection.Clone()
		if sess.PendingSelection != nil {
			effProfile = sess.PendingSelection.Clone()
		}
		selectProfileEngine(&effProfile, opts.Engine)
		if opts.ForceModel || strings.TrimSpace(opts.Model) != "" {
			effProfile.Model = strings.TrimSpace(opts.Model)
		}
		if strings.TrimSpace(opts.ReasoningEffort) != "" {
			effProfile.Effort = strings.TrimSpace(opts.ReasoningEffort)
		}
		if strings.TrimSpace(opts.ServiceTier) != "" {
			effProfile.ServiceTier = strings.TrimSpace(opts.ServiceTier)
		}
		if strings.TrimSpace(opts.ContextWindow) != "" {
			effProfile.ContextWindow = strings.TrimSpace(opts.ContextWindow)
		}
		if opts.AlwaysThinking != nil {
			v := *opts.AlwaysThinking
			effProfile.AlwaysThinking = &v
		}
		if opts.Ultracode {
			effProfile.Ultracode = true
		}
		effProfile = agentproto.NormalizeExecutionProfile(effProfile)
	}
	// A bot talks with little effort, so that its first words come fast; what
	// is hard goes to a helper, which works with the bot's full effort.
	if sess.IsBotChat() && sess.BotHost == "" {
		effProfile = s.talkingSelection(sess, effProfile)
	}
	return turnSetupPlanResult{
		sess:                sess,
		proj:                proj,
		cwd:                 cwd,
		plan:                plan,
		effProfile:          effProfile,
		effRuntime:          effRuntime,
		isScheduledOverride: isScheduledOverride,
	}, nil
}

type turnHandoffAndMCPResult struct {
	sess              agentproto.Session
	handoff           *agentproto.HandoffBundle
	mcpEndpoint       string
	mcpToken          string
	visibleTools      []agentproto.ToolDescriptor
	emitSwitchNotice  bool
	switchNoticeStrat string
	prevEngine        string
	targetEngine      string
	switchAtMs        int64
}

type turnHandoffResolveArgs struct {
	sess                agentproto.Session
	proj                agentproto.Project
	cwd                 string
	prompt              string
	opts                agentproto.TurnOptions
	decision            TransitionDecision
	effProfile          agentproto.ExecutionProfile
	isScheduledOverride bool
}

func (s *Service) resolveTurnHandoffAndMCP(
	ctx context.Context, args turnHandoffResolveArgs,
) (turnHandoffAndMCPResult, error) {
	sess, proj, cwd, prompt, opts, decision, effProfile, isScheduledOverride :=
		args.sess, args.proj, args.cwd, args.prompt, args.opts, args.decision, args.effProfile, args.isScheduledOverride
	sessionID := sess.ID
	prevEngine := sess.EffectiveEngine()
	targetEngine := agentproto.EngineForProfile(effProfile)
	isSlashCmd := isNativeSlashCommandPrompt(prompt)
	switchAtMs := time.Now().UnixMilli()
	switchNoticeStrategy := ""
	hasConversation := sess.HasConversationHistory()
	if hasConversation && sess.ContextClearedAtMs > 0 && decision.Kind == TransitionCreateWithHandoff {
		// After a clear only the turns since it count, so the first turn after it opens fresh.
		since, _ := s.collectSessionTurnsForHandoff(ctx, sess, proj, targetEngine, false)
		hasConversation = len(since) > 0
	}
	emitProviderSwitchNotice := !isScheduledOverride &&
		decision.Kind == TransitionCreateWithHandoff &&
		prevEngine != targetEngine &&
		hasConversation

	// Pin session_read exposure per native thread at thread creation time so resuming an
	// existing thread (in Orchestration mode or manual A -> B -> A switching) never mutates its
	// MCP tool catalog or invalidates its prompt KV cache mid-thread.
	targetNeedsThreadRead := sess.SessionAlwaysNeedsThreadReadTool()
	if !targetNeedsThreadRead {
		if strings.TrimSpace(decision.ResumeNativeThreadID) != "" {
			if existingBinding, ok := sess.NativeThreadIDForInstance(effProfile.Driver, effProfile.ProviderInstanceID); ok {
				targetNeedsThreadRead = existingBinding.ThreadReadToolAttached
			}
		} else if !isScheduledOverride && decision.Kind == TransitionCreateWithHandoff && hasConversation {
			targetNeedsThreadRead = true
		}
	}
	wantTR := targetNeedsThreadRead
	s.store.SetOpeningThreadReadTool(sessionID, &wantTR)
	sess.OpeningThreadReadTool = &wantTR

	handoff := opts.Handoff
	if decision.Kind == TransitionCreateWithHandoff {
		switch {
		case handoff == nil && !hasConversation:
			// The first turn was rewound, so there is nothing to carry. Open the newly
			// selected agent as a fresh session without a synthetic context handoff.
		case handoff == nil && s.sessionHasDeferredNativeFork(sess):
			// The provider branches this session natively from its parent on this turn (and
			// summarizes the history itself when the parent transcript is gone), so the context
			// must not be injected a second time as a handoff.
		case handoff == nil:
			if isSlashCmd {
				// Native slash commands (e.g. /compact, /clear) must open the provider prompt
				// unprefixed; defer cross-engine context handoff to the next regular message.
				pendingState := &agentproto.PendingHandoffState{
					FromEngine:          prevEngine,
					ToEngine:            targetEngine,
					ReturningToExisting: strings.TrimSpace(decision.ResumeNativeThreadID) != "",
					Strategy:            "full_thread_summary",
					CreatedAtMs:         switchAtMs,
				}
				if pendingState.ReturningToExisting {
					pendingState.Strategy = "delta_since_target_last_seen"
				}
				if updatedPending, _, uErr := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
					st.PendingHandoff = pendingState
				}); uErr == nil {
					sess = updatedPending
				}
				switchNoticeStrategy = "deferred_slash"
			} else {
				hb, strat := s.buildSwitchHandoffWithStrategy(ctx, switchHandoffInput{
					sess: sess, proj: proj, cwd: cwd, userPrompt: prompt, opts: opts, decision: decision,
					allowThreadReadHint: targetNeedsThreadRead,
				})
				handoff = &hb
				switchNoticeStrategy = strat
			}
		default:
			switchNoticeStrategy = firstNonEmptyString(handoff.Kind, "user_switch")
		}
	} else if !isSlashCmd && handoff == nil && sess.PendingHandoff != nil && agentproto.NormalizeEngine(sess.PendingHandoff.ToEngine) == targetEngine {
		// Deliver a cross-engine handoff that was deferred across an earlier native slash command.
		diff, cmds, files := s.SessionDiffAndCommands(sess.ID)
		hb, _ := s.buildDeterministicSwitchHandoff(ctx, switchHandoffInput{
			sess: sess, proj: proj, userPrompt: prompt, opts: opts, targetEngine: targetEngine,
			returningToExisting: sess.PendingHandoff.ReturningToExisting, allowThreadReadHint: targetNeedsThreadRead,
			diff: diff, cmds: cmds, files: files,
		})
		handoff = &hb
	} else if decision.ResumeNativeThreadID != "" {
		// Reusing or hot-switching models on the same native thread (reuse, switch_model_in_session,
		// or same-vendor restart_and_resume) already preserves full conversation history in the thread.
		// Never re-inject HandoffBundle into the user prompt on same-thread transitions.
		handoff = nil
	}

	mcpSess := sess
	mcpSess.OpeningThreadReadTool = &wantTR
	mcpEndpoint, mcpToken, visibleTools, err := s.attachTools(&mcpSess, decision.Kind != TransitionCreateWithHandoff)
	if err != nil {
		return turnHandoffAndMCPResult{sess: sess}, err
	}
	return turnHandoffAndMCPResult{
		sess:              sess,
		handoff:           handoff,
		mcpEndpoint:       mcpEndpoint,
		mcpToken:          mcpToken,
		visibleTools:      visibleTools,
		emitSwitchNotice:  emitProviderSwitchNotice,
		switchNoticeStrat: switchNoticeStrategy,
		prevEngine:        prevEngine,
		targetEngine:      targetEngine,
		switchAtMs:        switchAtMs,
	}, nil
}

func (s *Service) executeScheduledOrDirectTurnWithEpoch(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions, slotEpoch uint64) (retSess agentproto.Session, retTurnID string, retErr error) {
	if err := s.checkSessionCreationPolicy(sessionID); err != nil {
		s.releaseTurnSlotIfEpoch(sessionID, slotEpoch)
		return agentproto.Session{}, "", err
	}
	var clearPendingWake func()
	if opts.SubagentWake != nil {
		clearPendingWake = s.registerPendingSubagentWake(sessionID, prompt, *opts.SubagentWake)
	}
	defer func() {
		if clearPendingWake != nil {
			clearPendingWake()
		}
		started := retErr == nil && strings.TrimSpace(retTurnID) != ""
		s.issueTurnBegan(sessionID, started)
		if !started {
			s.releaseTurnSlotIfEpoch(sessionID, slotEpoch)
			retErr = s.noteTurnNotStarted(ctx, sessionID, retErr)
			return
		}
		if opts.SubagentWake != nil {
			s.recordSubagentWakeTurn(sessionID, retTurnID, *opts.SubagentWake)
		}
		if strings.TrimSpace(opts.ScheduledTaskID) != "" || opts.FreshContext {
			s.RecordScheduledTurnAttribution(sessionID, retTurnID, opts.ScheduledTaskID, opts.FreshContext)
		}
	}()
	trimmedPrompt := strings.TrimSpace(prompt)
	_, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	if trimmedPrompt == "" && len(cleanMedia) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0 {
		s.diagOperationFailure("turn.start_failed", "empty_input", agentproto.Session{}, nil)
		return agentproto.Session{}, "", errors.New("prompt must not be empty")
	}
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		s.diagOperationFailure("turn.start_failed", "find_session", agentproto.Session{}, ErrSessionNotFound)
		return agentproto.Session{}, "", ErrSessionNotFound
	}
	if !s.resourceTurnAllowed(sessionID, opts.ResourceDiagnosticID) {
		return sess, "", agentproto.ErrResourcePaused
	}
	if opts.ResourceDiagnosticID != "" {
		return s.launchResourceDiagnostic(ctx, sess, proj, prompt, opts)
	}
	if sess.IsProviderNativeSubagent() {
		err := errors.New("provider-native subagents run on their own")
		s.diagOperationFailure("turn.start_failed", "provider_native_subagent", sess, err)
		return agentproto.Session{}, "", err
	}
	if !sess.IsSubagent() {
		s.clearInterruptedThreadMarker(sess.ActiveNativeThreadID())
	}
	if opts.FreshContext {
		if s.hasBackgroundWorkForSession(sessionID, time.Now()) {
			return sess, "", errors.New("The previous provider is still running background agents or commands, and switching would end them. Wait for them to finish, or press Stop, then send the message again.")
		}
		s.closeLiveProviderSession(sessionID)
		s.ClearMcpAppModelContext(sessionID)
		if updated, snap, uErr := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
			st.ActiveThreadRef = ""
			st.ProviderThreads = []agentproto.ProviderThreadBinding{}
		}); uErr == nil {
			sess = updated
			s.notifyIndexChanged(s.withPendingCounts(snap))
		}
	}

	times := turnStartTimes{began: time.Now()}
	translation := s.startPromptTranslation(ctx, sessionID, prompt, opts)
	defer translation.stop()
	s.recordFilesEarly(sessionID)

	var err error
	if sess.ProjectHost != "" {
		if sess, proj, err = s.lendFolder(ctx, sess, sess.RuntimeModeFor(opts.RuntimeMode)); err != nil {
			s.diagOperationFailure("turn.start_failed", "project_folder", sess, err)
			return agentproto.Session{}, "", err
		}
	}
	cwd := s.resolveSessionCwd(sess, proj)
	if !sess.BorrowsProject() { // Its computer has just lent the folder.
		if _, err := os.Stat(cwd); err != nil {
			s.diagOperationFailure("turn.start_failed", "project_stat", sess, err)
			return agentproto.Session{}, "", fmt.Errorf("project directory unavailable: %w", err)
		}
	}
	if !opts.IsSchedulerTurn {
		opts.Skills = s.ResolveInlinePromptSkills(cwd, prompt, opts.Skills)
	}

	setup, err := s.prepareTurnPlanAndProfile(ctx, sess, proj, opts)
	if err != nil {
		return setup.abortedSess, "", err
	}
	if setup.abortedEarly {
		return setup.abortedSess, "", nil
	}
	sess, proj, cwd = setup.sess, setup.proj, setup.cwd
	setup.plan.UserTurnContext = slices.Concat(setup.plan.UserTurnContext, s.issueForTurn(ctx, sess, prompt, agentproto.EngineForProfile(setup.effProfile), opts), s.flowNotes(sess.ID), s.talkNotes(sess))
	if sess, err = s.attachSessionWorkspace(ctx, sess, setup.effRuntime); err != nil {
		if isFolderSilent(err) && waitsForFolder(sess) {
			return sess, "", err
		}
		if tErr := translation.apply(&prompt, &opts); tErr != nil {
			return sess, "", tErr
		}
		s.releaseTurnSlot(sessionID)
		return s.handleSynchronousStartError(ctx, sessionID, prompt, setup.effProfile, opts.IsSchedulerTurn, setup.isScheduledOverride, err)
	}

	// Evaluate 4-state ProviderSwitchService transition against live session state.
	liveSnap := s.liveSessionSnapshot(sessionID, sess)
	decision := s.hooks.switcher.Evaluate(sess, liveSnap, TargetTurnConfig{
		Profile:     setup.effProfile,
		Cwd:         cwd,
		RuntimeMode: setup.effRuntime,
	})
	if decision.Kind == TransitionCreateWithHandoff && !opts.ForceSelectionSwitch && s.hasBackgroundWorkForSession(sessionID, time.Now()) {
		s.releaseTurnSlot(sessionID)
		return sess, "", errors.New("The previous provider is still running background agents or commands, and switching would end them. Wait for them to finish, or press Stop, then send the message again.")
	}

	if s.translateBeforeOpening(sess, decision) {
		waiting := time.Now()
		if err := translation.apply(&prompt, &opts); err != nil {
			return sess, "", err
		}
		times.waited = time.Since(waiting)
	}

	defer s.store.SetOpeningThreadReadTool(sessionID, nil)
	resolved, err := s.resolveTurnHandoffAndMCP(ctx, turnHandoffResolveArgs{
		sess: sess, proj: proj, cwd: cwd, prompt: prompt, opts: opts,
		decision: decision, effProfile: setup.effProfile, isScheduledOverride: setup.isScheduledOverride,
	})
	if err != nil {
		return resolved.sess, "", err
	}
	sess = resolved.sess

	drv, hasDrv := s.DriverForProfile(setup.effProfile)
	if !hasDrv || drv == nil {
		return sess, "", fmt.Errorf("provider driver %q is not registered", setup.effProfile.Driver)
	}

	resSess, resTurnID, resErr := s.startProviderDriverTurn(ctx, providerDriverTurnInput{
		drv:                 drv,
		sess:                sess,
		proj:                proj,
		cwd:                 cwd,
		prompt:              prompt,
		opts:                opts,
		plan:                setup.plan,
		decision:            decision,
		effProfile:          setup.effProfile,
		effRuntime:          setup.effRuntime,
		handoff:             resolved.handoff,
		mcpEndpoint:         resolved.mcpEndpoint,
		mcpToken:            resolved.mcpToken,
		visibleTools:        resolved.visibleTools,
		isScheduledOverride: setup.isScheduledOverride,
		translation:         translation,
		times:               times,
	})
	if resErr == nil && resTurnID != "" && resolved.emitSwitchNotice {
		s.EmitSchedulerEvent(sessionID, agentproto.SchedulerEventMeta{
			Module:       "switch",
			EventKind:    agentproto.EventKindProviderSwitch,
			ReasonCode:   resolved.switchNoticeStrat,
			FromPhase:    resolved.prevEngine,
			ToPhase:      resolved.targetEngine,
			ToSlot:       setup.effProfile.Model,
			TargetTurnID: resTurnID,
			CreatedAtMs:  resolved.switchAtMs,
		})
	}
	return resSess, resTurnID, resErr
}

type sharedMCPThreadKey struct {
	sessionID string
	threadID  string
}

type sharedMCPToken struct {
	endpoint string
	token    string
}

type sharedMCPAttachment struct {
	endpoint string
	token    string
	threadID string
	toolsSig string
}

func VisibleToolsSignature(tools []agentproto.ToolDescriptor) string {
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

func (s *Service) recordSessionMCPToken(sessionID, endpoint, token string) {
	sid := strings.TrimSpace(sessionID)
	ep := strings.TrimSpace(endpoint)
	tok := strings.TrimSpace(token)
	if sid == "" || ep == "" || tok == "" {
		return
	}
	s.codex.mcp.mu.Lock()
	if s.codex.mcp.tokenBySession == nil {
		s.codex.mcp.tokenBySession = make(map[string]sharedMCPToken)
	}
	s.codex.mcp.tokenBySession[sid] = sharedMCPToken{endpoint: ep, token: tok}
	s.codex.mcp.mu.Unlock()
}

func (s *Service) recordSharedMCPAttachment(sessionID, threadID, endpoint, token, toolsSig string) {
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(threadID)
	ep := strings.TrimSpace(endpoint)
	tok := strings.TrimSpace(token)
	if sid == "" || tid == "" || ep == "" || tok == "" {
		return
	}
	s.codex.mcp.mu.Lock()
	if s.codex.mcp.sharedBySession == nil {
		s.codex.mcp.sharedBySession = make(map[sharedMCPThreadKey]sharedMCPAttachment)
	}
	s.codex.mcp.sharedBySession[sharedMCPThreadKey{sessionID: sid, threadID: tid}] = sharedMCPAttachment{
		endpoint: ep,
		token:    tok,
		threadID: tid,
		toolsSig: strings.TrimSpace(toolsSig),
	}
	if s.codex.mcp.tokenBySession == nil {
		s.codex.mcp.tokenBySession = make(map[string]sharedMCPToken)
	}
	s.codex.mcp.tokenBySession[sid] = sharedMCPToken{endpoint: ep, token: tok}
	s.codex.mcp.mu.Unlock()
}

func (s *Service) clearSharedMCPAttachment(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	s.codex.mcp.mu.Lock()
	for k := range s.codex.mcp.sharedBySession {
		if k.sessionID == sid {
			delete(s.codex.mcp.sharedBySession, k)
		}
	}
	delete(s.codex.mcp.tokenBySession, sid)
	s.codex.mcp.mu.Unlock()
}

func (s *Service) isSharedMCPAttached(sessionID, threadID, endpoint, token, toolsSig string) bool {
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(threadID)
	if sid == "" {
		return true
	}
	s.codex.mcp.mu.Lock()
	att, ok := s.codex.mcp.sharedBySession[sharedMCPThreadKey{sessionID: sid, threadID: tid}]
	s.codex.mcp.mu.Unlock()
	if strings.TrimSpace(endpoint) == "" {
		return !ok
	}
	if !ok {
		return false
	}
	return att.threadID == tid &&
		att.endpoint == strings.TrimSpace(endpoint) &&
		att.token == strings.TrimSpace(token) &&
		att.toolsSig == strings.TrimSpace(toolsSig)
}

// BuiltInControlToolBaseName normalizes bare and MCP-prefixed Kong internal control tool names
// (e.g. "goal_complete", "mcp__kong-ctrlmcp__goal_complete", "mcp_kong-ctrlmcp_<hash>_goal_complete",
// "kong-ctrlmcp:goal_complete", "kong-ctrlmcp/goal_complete") to their canonical tool name.
func BuiltInControlToolBaseName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", false
	}
	lower := strings.ToLower(name)
	canonical := func(s string) (string, bool) {
		switch s {
		case agentproto.CtrlMCPToolTask:
			// Bare, it is an agent's own tool for its subagents.
			return s, s != lower
		case "goal_complete",
			agentproto.CtrlMCPToolBotSay,
			agentproto.CtrlMCPToolBotWork,
			agentproto.CtrlMCPToolBotGlance,
			agentproto.CtrlMCPToolBotRecall,
			agentproto.CtrlMCPToolBotKeep,
			"bot_offer",
			"bot_react",
			"bot_progress",
			"bot_memory",
			"bot_life",
			"bot_photo",
			"bot_voice",
			"routine",
			"apps",
			"app_call",
			"secret_request",
			"secret_run",
			"personal_apps",
			"browser",
			"hand_over",
			"kong_api",
			"plan_exit",
			"plan_enter",
			"room_open",
			"room_invite",
			"room_say",
			"room_task",
			"room_read",
			agentproto.CtrlMCPToolFlow,
			"session_list",
			"session_read",
			"session_search",
			"session_targets",
			"session_start",
			"session_send",
			"session_handoff",
			"session_update",
			"session_delete",
			"worktree_status",
			"worktree_handoff",
			"schedule_list",
			"schedule_save",
			"schedule_run",
			"schedule_delete",
			"device_list",
			"device_open",
			"device_screenshot",
			"device_close":
			return s, true
		default:
			return "", false
		}
	}
	if base, ok := canonical(lower); ok {
		return base, true
	}
	for _, pfx := range []string{"mcp__kong__", "mcp__kong-ctrlmcp__", "kong-ctrlmcp:", "kong-ctrlmcp/", "kong-ctrlmcp."} {
		if strings.HasPrefix(lower, pfx) {
			return canonical(strings.TrimPrefix(lower, pfx))
		}
	}
	if strings.HasPrefix(lower, "mcp_kong-ctrlmcp_") {
		rest := strings.TrimPrefix(lower, "mcp_kong-ctrlmcp_")
		if base, ok := canonical(rest); ok {
			return base, true
		}
		if idx := strings.IndexByte(rest, '_'); idx >= 0 && idx+1 < len(rest) {
			return canonical(rest[idx+1:])
		}
	}
	return "", false
}

func isBuiltInControlToolName(name string) bool {
	base, ok := BuiltInControlToolBaseName(name)
	if !ok {
		return false
	}
	switch base {
	case "goal_complete", agentproto.CtrlMCPToolBotSay, "plan_exit", "plan_enter":
		return true
	default:
		return false
	}
}

func firstNonNilBool(a, b *bool) *bool {
	if a != nil {
		v := *a
		return &v
	}
	if b != nil {
		v := *b
		return &v
	}
	return nil
}

func cloneOptionalBool(b *bool) *bool {
	if b == nil {
		return nil
	}
	v := *b
	return &v
}

// DismissPendingRequest cancels one pending approval/question/elicitation when Claude CLI sends
// `control_cancel_request`, dismissing stale blocking UI modals immediately.
func (s *Service) DismissPendingRequest(sessionID, requestID string) {
	reqID := strings.TrimSpace(requestID)
	if reqID == "" {
		return
	}
	for _, cand := range []string{reqID, "mcp-elicitation:" + reqID, EngineDialogPrefix + reqID} {
		_ = s.RespondRequest(context.Background(), sessionID, cand, agentproto.RequestDecision{Action: "cancel"})
	}
}

// HasActiveTurn reports whether sessionID currently has an active in-flight turn.
func (s *Service) HasActiveTurn(sessionID string) bool {
	return s.isTurnActive(sessionID)
}

type mcpSessionToucher interface {
	TouchSession(sessionID string)
}

type mcpTokenToucher interface {
	TouchToken(sessionID, rawToken string, sess *agentproto.Session) bool
}

// attachTools gives the agent of sess Kong's tools, when it may use any: where
// it finds them, and the key it shows there. An agent that has a key keeps it,
// so that its open connections go on; a gateway that cannot check the key takes
// the word of keep for it.
func (s *Service) attachTools(sess *agentproto.Session, keep bool) (endpoint, token string, tools []agentproto.ToolDescriptor, err error) {
	gw := s.Gateway()
	if gw == nil {
		return "", "", nil, nil
	}
	if tools = gw.VisibleTools(sess); len(tools) == 0 {
		return "", "", tools, nil
	}
	if endpoint, token, ok := s.liveAttachedMCP(sess.ID); ok {
		if toucher, checks := gw.(mcpTokenToucher); checks {
			if toucher.TouchToken(sess.ID, token, sess) {
				return endpoint, token, tools, nil
			}
		} else if keep {
			if toucher, ok := gw.(mcpSessionToucher); ok {
				toucher.TouchSession(sess.ID)
			}
			return endpoint, token, tools, nil
		}
	}
	endpoint, token, err = gw.AttachSession(sess)
	if err != nil {
		return "", "", nil, fmt.Errorf("attach control mcp gateway: %w", err)
	}
	s.recordSessionMCPToken(sess.ID, endpoint, token)
	return endpoint, token, tools, nil
}

// SessionTools is attachTools for work an agent does outside a turn. A thread
// that has the tools keeps them as they are.
func (s *Service) SessionTools(sess agentproto.Session, threadID string) (endpoint, token, toolsSig string, err error) {
	s.codex.mcp.mu.Lock()
	att, ok := s.codex.mcp.sharedBySession[sharedMCPThreadKey{sessionID: sess.ID, threadID: threadID}]
	s.codex.mcp.mu.Unlock()
	if toucher, checks := s.Gateway().(mcpTokenToucher); ok && (!checks || toucher.TouchToken(sess.ID, att.token, &sess)) {
		return att.endpoint, att.token, att.toolsSig, nil
	}
	endpoint, token, tools, err := s.attachTools(&sess, true)
	return endpoint, token, VisibleToolsSignature(tools), err
}

func (s *Service) liveAttachedMCP(sessionID string) (endpoint, token string, ok bool) {
	s.providers.providerMu.Lock()
	managed := s.providers.providerSessions[sessionID]
	var ps ProviderSession
	if managed != nil && managed.mcpAttached && managed.mcpEndpoint != "" && managed.mcpToken != "" {
		ps = managed.ps
		endpoint = managed.mcpEndpoint
		token = managed.mcpToken
	}
	s.providers.providerMu.Unlock()
	if ps != nil && ps.Alive() {
		return endpoint, token, true
	}
	s.codex.mcp.mu.Lock()
	tok, tokOK := s.codex.mcp.tokenBySession[strings.TrimSpace(sessionID)]
	s.codex.mcp.mu.Unlock()
	if tokOK && tok.endpoint != "" && tok.token != "" {
		return tok.endpoint, tok.token, true
	}
	return "", "", false
}

func (s *Service) liveSessionSnapshot(sessionID string, sess agentproto.Session) LiveSessionSnapshot {
	s.providers.providerMu.Lock()
	managed := s.providers.providerSessions[sessionID]
	var (
		ps             ProviderSession
		driverName     string
		model          string
		effort         string
		serviceTier    string
		contextWindow  string
		alwaysThinking *bool
		ultracode      bool
	)
	if managed != nil {
		ps = managed.ps
		driverName = managed.driverName
		model = managed.model
		effort = managed.effort
		serviceTier = managed.serviceTier
		contextWindow = managed.contextWindow
		alwaysThinking = cloneOptionalBool(managed.alwaysThinking)
		ultracode = managed.ultracode
	}
	s.providers.providerMu.Unlock()
	if ps != nil && ps.Alive() {
		return LiveSessionSnapshot{
			Active:             true,
			Driver:             firstNonEmptyString(driverName, ps.Driver()),
			ProviderInstanceID: ps.ProviderInstanceID(),
			NativeThreadID:     ps.NativeThreadID(),
			Cwd:                ps.Cwd(),
			RuntimeMode:        ps.RuntimeMode(),
			Model:              firstNonEmptyString(ps.CurrentModel(), model),
			Effort:             firstNonEmptyString(ps.CurrentEffort(), effort),
			ServiceTier:        serviceTier,
			ContextWindow:      contextWindow,
			AlwaysThinking:     alwaysThinking,
			Ultracode:          ultracode,
		}
	}
	// Recognize shared Codex and shared Antigravity ACP threads loaded in Service so Evaluate
	// accurately reports reuse / switch_model_in_session on in-session phase switches.
	if activeBinding, hasActive := sess.ActiveThread(); hasActive && activeBinding.NativeThreadID != "" {
		effective := sess.EffectiveUserSelection()
		tid := strings.TrimSpace(activeBinding.NativeThreadID)
		drv := strings.ToLower(strings.TrimSpace(activeBinding.Driver))
		switch drv {
		case agentproto.DriverCodex:
			if codexDrv, ok := s.DriverForEngine(agentproto.EngineCodex); ok && codexDrv != nil {
				if ds, ok := codexDrv.(DaemonStatusProvider); ok && ds.IsThreadLoaded(tid) {
					return LiveSessionSnapshot{
						Active:             true,
						Driver:             activeBinding.Driver,
						ProviderInstanceID: activeBinding.ProviderInstanceID,
						NativeThreadID:     tid,
						RuntimeMode:        agentproto.NormalizeRuntimeMode(sess.RuntimeMode),
						Model:              effective.Model,
						Effort:             effective.Effort,
						ServiceTier:        effective.ServiceTier,
						ContextWindow:      effective.ContextWindow,
						AlwaysThinking:     cloneOptionalBool(effective.AlwaysThinking),
						Ultracode:          effective.Ultracode,
					}
				}
			}
		case agentproto.DriverACP:
			loaded := false
			if agyDrv, ok := s.DriverForEngine(agentproto.EngineAntigravity); ok && agyDrv != nil {
				if lc, ok := agyDrv.(ThreadLoadedChecker); ok {
					loaded = lc.IsThreadLoaded(tid)
				}
			}
			if loaded {
				return LiveSessionSnapshot{
					Active:             true,
					Driver:             activeBinding.Driver,
					ProviderInstanceID: activeBinding.ProviderInstanceID,
					NativeThreadID:     tid,
					RuntimeMode:        agentproto.NormalizeRuntimeMode(sess.RuntimeMode),
					Model:              effective.Model,
					Effort:             effective.Effort,
					ServiceTier:        effective.ServiceTier,
					ContextWindow:      effective.ContextWindow,
					AlwaysThinking:     cloneOptionalBool(effective.AlwaysThinking),
					Ultracode:          effective.Ultracode,
				}
			}
		}
	}
	return LiveSessionSnapshot{Active: false}
}

// selectProfileEngine moves profile to engine. Another engine's model, effort,
// service tier and Claude settings never carry over. Empty engine keeps profile.
func selectProfileEngine(profile *agentproto.ExecutionProfile, engine string) {
	if strings.TrimSpace(engine) == "" {
		return
	}
	next := agentproto.NormalizeEngine(engine)
	drv, inst := agentproto.DriverAndInstanceForEngine(next)
	if next == agentproto.EngineForProfile(*profile) {
		profile.Driver = drv
		if strings.TrimSpace(profile.ProviderInstanceID) == "" {
			profile.ProviderInstanceID = inst
		}
		return
	}
	profile.Driver = drv
	profile.ProviderInstanceID = inst
	profile.Model = ""
	profile.Effort = ""
	profile.ServiceTier = ""
	profile.ContextWindow = ""
	profile.AlwaysThinking = nil
	profile.Ultracode = false
}
