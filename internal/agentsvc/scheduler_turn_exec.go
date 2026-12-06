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
	sess                  agentproto.Session
	proj                  agentproto.Project
	cwd                   string
	plan                  TurnPlan
	effProfile            agentproto.ExecutionProfile
	effRuntime            string
	isScheduledOverride   bool
	pendingExtTraceBlocks []ExtensionContextBlock
	finishExtensionInbox  func(bool)
	abortedEarly          bool
	abortedSess           agentproto.Session
}

func (s *Service) prepareTurnPlanAndProfile(ctx context.Context, sess agentproto.Session, proj agentproto.Project, prompt string, opts agentproto.TurnOptions, finishExtensionInbox func(bool)) (turnSetupPlanResult, error) {
	sessionID := sess.ID
	cwd := s.resolveSessionCwd(sess, proj)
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
				return turnSetupPlanResult{abortedSess: sess, finishExtensionInbox: finishExtensionInbox}, err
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
						return turnSetupPlanResult{abortedEarly: true, abortedSess: updated, finishExtensionInbox: finishExtensionInbox}, nil
					}
					return turnSetupPlanResult{abortedEarly: true, abortedSess: sess, finishExtensionInbox: finishExtensionInbox}, nil
				}
				return turnSetupPlanResult{abortedSess: sess, finishExtensionInbox: finishExtensionInbox}, errors.New(strings.TrimSpace(plan.AbortReason))
			}
			if latest, latestProj, found := s.store.FindSession(sessionID); found {
				sess = latest
				proj = latestProj
				cwd = s.resolveSessionCwd(sess, proj)
			}
		}
	}

	// Attach deferred feedback to this turn's input. For Codex this must
	// stay out of thread-level developer instructions.
	if !opts.ExtensionInboxPrompt {
		var inboxBlocks []string
		inboxBlocks, finishExtensionInbox = s.claimExtensionInboxPrompt(sessionID)
		plan.UserTurnContext = append(plan.UserTurnContext, inboxBlocks...)
	}

	// Execute side-band ExtensionRuntimeBridge hooks ONLY when at least one extension bundle is active
	// (single atomic bool read: zero overhead when no extension bundle is installed/enabled).
	var pendingExtTraceBlocks []ExtensionContextBlock
	if extBridge := s.ExtensionBridge(); extBridge != nil && extBridge.HasActiveExtensions() {
		extBlocks, _ := extBridge.RunBeforeTurnStart(ctx, ExtensionBeforeTurnInput{
			SessionID:       sessionID,
			ProjectID:       proj.ID,
			ProjectRoot:     proj.RootPath,
			Cwd:             cwd,
			Engine:          sess.EffectiveEngine(),
			UserPrompt:      prompt,
			IsSchedulerTurn: opts.IsSchedulerTurn,
			IsFirstTurn:     sess.MessageCount == 0,
		})
		for _, blk := range extBlocks {
			if strings.TrimSpace(blk.Content) != "" {
				// Deliver per-turn / one-shot extension context (bootstrap, mode switches,
				// selection_context) in UserTurnContext so Codex keeps thread-level
				// developerInstructions stable for prompt KV caching.
				plan.UserTurnContext = append(plan.UserTurnContext, blk.Content)
				pendingExtTraceBlocks = append(pendingExtTraceBlocks, blk)
			}
		}
	}

	// Resolve effective profile & RuntimeMode while strictly separating UserSelection / persisted RuntimeMode from TurnOverride.
	persistedRuntime := agentproto.NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))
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
		prevEngine := sess.EffectiveEngine()
		if strings.TrimSpace(opts.Engine) != "" {
			nextEngine := agentproto.NormalizeEngine(opts.Engine)
			drv, inst := agentproto.DriverAndInstanceForEngine(nextEngine)
			effProfile.Driver = drv
			effProfile.ProviderInstanceID = inst
			if nextEngine != prevEngine {
				// Cross-engine switch: never carry the previous engine's model, effort,
				// or service tier slug into the target engine unless explicitly provided.
				effProfile.Model = ""
				effProfile.Effort = ""
				effProfile.ServiceTier = ""
				effProfile.ContextWindow = ""
				effProfile.AlwaysThinking = nil
				effProfile.Ultracode = false
			}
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
	effProfile = preserveTaskDevice(sess, effProfile)
	if plan.ProfileOverride != nil && sess.UserSelection.DeviceRequirements != nil {
		override := effProfile.Clone()
		plan.ProfileOverride = &override
	}
	return turnSetupPlanResult{
		sess:                  sess,
		proj:                  proj,
		cwd:                   cwd,
		plan:                  plan,
		effProfile:            effProfile,
		effRuntime:            effRuntime,
		isScheduledOverride:   isScheduledOverride,
		pendingExtTraceBlocks: pendingExtTraceBlocks,
		finishExtensionInbox:  finishExtensionInbox,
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
			if existingBinding, ok := sess.NativeThreadIDForInstance(effProfile.Driver, effProfile.ProviderInstanceID, effProfile.ServerID); ok {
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
					sess: sess, proj: proj, cwd: cwd, userPrompt: prompt, opts: opts, decision: decision, allowThreadReadHint: targetNeedsThreadRead,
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

	// Lazily attach MCPGateway whenever the session has at least one visible capability tool.
	// On session reuse / in-session model switch, preserve the live Bearer token via TouchToken
	// so long-lived ACP mcp-bridge / Claude HTTP clients never get HTTP 401 on Turn 2+.
	var (
		mcpEndpoint  string
		mcpToken     string
		visibleTools []agentproto.ToolDescriptor
	)
	mcpSess := sess
	mcpSess.OpeningThreadReadTool = &wantTR
	if gw := s.Gateway(); gw != nil {
		visibleTools = gw.VisibleTools(&mcpSess)
		if len(visibleTools) > 0 {
			reused := false
			if reuseEP, reuseTok, ok := s.liveAttachedMCP(sessionID); ok {
				if tokenToucher, ok := gw.(mcpTokenToucher); ok {
					if tokenToucher.TouchToken(sessionID, reuseTok, &mcpSess) {
						mcpEndpoint = reuseEP
						mcpToken = reuseTok
						reused = true
					}
				} else if decision.Kind != TransitionCreateWithHandoff {
					mcpEndpoint = reuseEP
					mcpToken = reuseTok
					if toucher, ok := gw.(mcpSessionToucher); ok {
						toucher.TouchSession(sessionID)
					}
					reused = true
				}
			}
			if !reused {
				ep, tok, err := gw.AttachSession(&mcpSess)
				if err != nil {
					return turnHandoffAndMCPResult{sess: sess}, fmt.Errorf("attach control mcp gateway: %w", err)
				}
				mcpEndpoint = ep
				mcpToken = tok
				s.recordSessionMCPToken(sessionID, ep, tok)
			}
		}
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
	var finishExtensionInbox func(bool)
	var clearPendingWake func()
	if opts.SubagentWake != nil {
		clearPendingWake = s.registerPendingSubagentWake(sessionID, prompt, *opts.SubagentWake)
	}
	defer func() {
		if clearPendingWake != nil {
			clearPendingWake()
		}
		started := retErr == nil && strings.TrimSpace(retTurnID) != ""
		if finishExtensionInbox != nil {
			finishExtensionInbox(started)
		}
		if !started {
			s.releaseTurnSlotIfEpoch(sessionID, slotEpoch)
			return
		}
		if opts.SubagentWake != nil {
			s.recordSubagentWakeTurn(sessionID, retTurnID, *opts.SubagentWake)
		}
		if strings.TrimSpace(opts.ScheduledTaskID) != "" || opts.FreshContext {
			s.RecordScheduledTurnAttribution(sessionID, retTurnID, opts.ScheduledTaskID, opts.FreshContext)
		}
	}()
	if opts.ExtensionInboxPrompt {
		var prompts []string
		prompts, finishExtensionInbox = s.claimExtensionInboxPrompt(sessionID)
		if len(prompts) == 0 {
			return agentproto.Session{}, "", nil
		}
		prompt = strings.Join(prompts, "\n\n")
	}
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
		if updated, snap, uErr := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
			st.ActiveThreadRef = ""
			st.ProviderThreads = []agentproto.ProviderThreadBinding{}
		}); uErr == nil {
			sess = updated
			s.notifyIndexChanged(s.withPendingCounts(snap))
		}
	}

	cwd := s.resolveSessionCwd(sess, proj)
	if _, err := os.Stat(cwd); err != nil {
		s.diagOperationFailure("turn.start_failed", "project_stat", sess, err)
		return agentproto.Session{}, "", fmt.Errorf("project directory unavailable: %w", err)
	}
	if !opts.IsSchedulerTurn {
		opts.Skills = s.ResolveInlinePromptSkills(proj.ID, cwd, prompt, opts.Skills)
	}

	setup, err := s.prepareTurnPlanAndProfile(ctx, sess, proj, prompt, opts, finishExtensionInbox)
	finishExtensionInbox = setup.finishExtensionInbox
	if err != nil {
		return setup.abortedSess, "", err
	}
	if setup.abortedEarly {
		return setup.abortedSess, "", nil
	}
	sess, proj, cwd = setup.sess, setup.proj, setup.cwd

	// Evaluate 4-state ProviderSwitchService transition against live session state.
	liveSnap := s.liveSessionSnapshot(sessionID, sess)
	decision := s.hooks.switcher.Evaluate(sess, liveSnap, TargetTurnConfig{
		Profile:     setup.effProfile,
		Cwd:         cwd,
		RuntimeMode: setup.effRuntime,
	})
	if decision.Kind == TransitionCreateWithHandoff && s.hasBackgroundWorkForSession(sessionID, time.Now()) {
		s.releaseTurnSlot(sessionID)
		return sess, "", errors.New("The previous provider is still running background agents or commands, and switching would end them. Wait for them to finish, or press Stop, then send the message again.")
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

	for _, blk := range setup.pendingExtTraceBlocks {
		s.recordCodexWireRPC(
			sessionID,
			sess.ActiveNativeThreadID(),
			"extension."+blk.Label,
			setup.effProfile.Model,
			setup.effProfile.Effort,
			fmt.Sprintf("Extension %s (%s, %dms)", blk.PluginID, blk.Label, blk.DurationMs),
			blk.Content,
		)
	}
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
		case "goal_complete",
			"plan_exit",
			"plan_enter",
			"swarm_manage",
			"swarm_post",
			"swarm_board",
			"swarm_wait",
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
	case "goal_complete", "plan_exit", "plan_enter", "swarm_manage", "swarm_post", "swarm_board", "swarm_wait":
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
	for _, cand := range []string{reqID, "mcp-elicitation:" + reqID, "user-dialog:" + reqID} {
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
		model          string
		effort         string
		serviceTier    string
		contextWindow  string
		alwaysThinking *bool
		ultracode      bool
	)
	if managed != nil {
		ps = managed.ps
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
			Driver:             ps.Driver(),
			ProviderInstanceID: ps.ProviderInstanceID(),
			ServerID:           ps.ServerID(),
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
						ServerID:           activeBinding.ServerID,
						NativeThreadID:     tid,
						RuntimeMode:        agentproto.NormalizeRuntimeMode(sess.RuntimeMode),
						Model:              sess.UserSelection.Model,
						Effort:             sess.UserSelection.Effort,
						ServiceTier:        sess.UserSelection.ServiceTier,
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
					ServerID:           activeBinding.ServerID,
					NativeThreadID:     tid,
					RuntimeMode:        agentproto.NormalizeRuntimeMode(sess.RuntimeMode),
					Model:              sess.UserSelection.Model,
					Effort:             sess.UserSelection.Effort,
				}
			}
		}
	}
	return LiveSessionSnapshot{Active: false}
}
