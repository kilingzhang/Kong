//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type providerDriverTurnInput struct {
	drv                 ProviderDriver
	sess                Session
	proj                Project
	cwd                 string
	prompt              string
	opts                TurnOptions
	plan                TurnPlan
	decision            TransitionDecision
	effProfile          ExecutionProfile
	effRuntime          string
	handoff             *HandoffBundle
	mcpEndpoint         string
	mcpToken            string
	visibleTools        []ToolDescriptor
	isScheduledOverride bool
}

func (s *Service) startProviderDriverTurn(ctx context.Context, in providerDriverTurnInput) (Session, string, error) {
	drv, sess, cwd, prompt := in.drv, in.sess, in.cwd, in.prompt
	opts, plan, decision, effProfile, effRuntime := in.opts, in.plan, in.decision, in.effProfile, in.effRuntime
	handoff, mcpEndpoint, mcpToken := in.handoff, in.mcpEndpoint, in.mcpToken
	visibleTools, isScheduledOverride := in.visibleTools, in.isScheduledOverride
	sessionID := sess.ID
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	cleanMedia = s.prepareSessionMediaForSend(sessionID, cleanMedia)
	cleanAttachments = syncAttachmentsFromMedia(cleanMedia)

	s.providers.providerMu.Lock()
	existing := s.providers.providerSessions[sessionID]
	s.providers.providerMu.Unlock()

	var (
		managed *managedProviderSession
		err     error
	)

	caps := CapabilitiesForDriver(drv)
	toolsSig := visibleToolsSignature(visibleTools)
	resourceGroup := EngineForProfile(effProfile)
	localProvider := !strings.EqualFold(strings.TrimSpace(drv.Name()), DriverRemote)

	openFreshOrResume := func(resumeID string) (*managedProviderSession, error) {
		if existing != nil && existing.ps != nil {
			if existing.ps.Alive() {
				if guard, ok := existing.ps.(backgroundTaskGuardSession); ok && guard.HasRunningBackgroundTasks() {
					return nil, errors.New("Claude is still running background agents or commands, and this model or setting change would end them. Wait for them to finish, or press Stop, then send the message again.")
				}
			}
			_ = existing.ps.Close()
		}
		cfg := ProviderSessionConfig{
			SessionID:            sessionID,
			ProviderInstanceID:   effProfile.ProviderInstanceID,
			ServerID:             effProfile.ServerID,
			Cwd:                  cwd,
			RuntimeMode:          effRuntime,
			Profile:              effProfile.Clone(),
			ResumeNativeThreadID: resumeID,
			MCPEndpointURL:       mcpEndpoint,
			MCPBearerToken:       mcpToken,
			DynamicTools:         slices.Clone(visibleTools),
			DelegatedTaskWillWake: func() bool {
				return s.sessionHasDelegatedWake(sessionID)
			},
			OnEvent: func(ev SessionEvent) {
				if localProvider {
					ev.SessionID = sessionID
					s.recordResourceSessionEvent(resourceGroup, ev)
				}
				s.handleDriverSessionEvent(sessionID, ev)
			},
			OnStep: func(step StepEvent) {
				s.observeStep(context.Background(), sessionID, step)
			},
			OnApproval: func(aCtx context.Context, req ApprovalRequest) (RequestDecision, error) {
				return s.handleDriverApproval(aCtx, sessionID, req)
			},
		}
		if prep, ok := drv.(SessionTurnPrepHook); ok {
			prep.BeforeTurnPrepare(ctx, sess, &cfg)
		}
		if localProvider {
			cfg.ResourceEvent = s.resourceEvent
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
			contextWindow:  effProfile.ContextWindow,
			alwaysThinking: cloneOptionalBool(effProfile.AlwaysThinking),
			ultracode:      effProfile.Ultracode,
			mcpAttached:    mcpEndpoint != "" && mcpToken != "",
			mcpEndpoint:    mcpEndpoint,
			mcpToken:       mcpToken,
			toolsSig:       toolsSig,
			caps:           caps,
		}, nil
	}

	attachLiveMCPIfNeeded := func(target *managedProviderSession) bool {
		if target == nil || len(visibleTools) == 0 || mcpEndpoint == "" || mcpToken == "" {
			return true
		}
		s.providers.providerMu.Lock()
		wasAttached := target.mcpAttached
		needsAttach := !wasAttached || target.mcpEndpoint != mcpEndpoint || target.mcpToken != mcpToken || target.toolsSig != toolsSig
		ps := target.ps
		s.providers.providerMu.Unlock()
		if !needsAttach || ps == nil {
			return true
		}
		if attachErr := ps.AttachMCP(ctx, mcpEndpoint, mcpToken); attachErr == nil {
			s.providers.providerMu.Lock()
			target.mcpAttached = true
			target.mcpEndpoint = mcpEndpoint
			target.mcpToken = mcpToken
			target.toolsSig = toolsSig
			s.providers.providerMu.Unlock()
			return true
		} else if !wasAttached || errors.Is(attachErr, ErrDynamicMCPNotSupported) {
			// If a live session (e.g. ACP OpenCode/Grok/Pi/Kimi) started without MCP
			// and does not support in-place session/set_mcp_servers, reopen/reload the
			// session with kong-ctrlmcp attached so goal_complete and scheduler tools work.
			return false
		}
		return true
	}

	switch decision.Kind {
	case TransitionReuse:
		if existing != nil && existing.ps != nil && existing.ps.Alive() && attachLiveMCPIfNeeded(existing) {
			managed = existing
		} else {
			managed, err = openFreshOrResume(decision.ResumeNativeThreadID)
		}

	case TransitionSwitchModelInSession:
		if existing != nil && existing.ps != nil && existing.ps.Alive() {
			var swErr error
			if fullSwitcher, ok := existing.ps.(selectionSwitchingSession); ok {
				swErr = fullSwitcher.SwitchSelectionInSession(ctx, effProfile, effRuntime)
			} else {
				swErr = existing.ps.SwitchModelInSession(ctx, effProfile.Model, effProfile.Effort, effProfile.ServiceTier)
			}
			if swErr == nil && attachLiveMCPIfNeeded(existing) {
				managed = existing
				s.providers.providerMu.Lock()
				managed.model = effProfile.Model
				managed.effort = effProfile.Effort
				managed.serviceTier = effProfile.ServiceTier
				managed.contextWindow = effProfile.ContextWindow
				managed.alwaysThinking = cloneOptionalBool(effProfile.AlwaysThinking)
				managed.ultracode = effProfile.Ultracode
				s.providers.providerMu.Unlock()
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

	if prep, ok := drv.(SessionTurnPrepHook); ok && existing != nil && managed == existing {
		prep.BeforeTurnPrepare(ctx, sess, nil)
	}

	s.providers.providerMu.Lock()
	if s.providers.providerSessions == nil {
		s.providers.providerSessions = make(map[string]*managedProviderSession)
	}
	s.providers.providerSessions[sessionID] = managed
	s.providers.providerMu.Unlock()

	if caps.DriverManagedTurnLifecycle {
		in := managedLifecycleTurnInput{
			ps: managed.ps, sess: sess, prompt: prompt, opts: opts, plan: plan,
			effProfile: effProfile, handoff: handoff, cleanAttachments: cleanAttachments,
			cleanMedia: cleanMedia, cleanSkills: cleanSkills, cleanMentions: cleanMentions,
			mcpEndpoint: mcpEndpoint, mcpToken: mcpToken, toolsSig: toolsSig,
			isScheduledOverride: isScheduledOverride,
		}
		return s.startManagedLifecycleProviderTurn(ctx, in)
	}

	autoTitle := sess.Title
	if strings.TrimSpace(autoTitle) == "" {
		titleSeed := firstNonEmptyString(opts.TitleSeed, opts.titleSeed)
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
		st.LastErrorActionURL = ""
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
	s.setTurnTrackingUserInput(sessionID, cleanAttachments, cleanMedia, cleanSkills, cleanMentions, turnStartedAt)

	turnReq := ProviderTurnRequest{
		SessionID:      sessionID,
		Prompt:         reqPrompt,
		Model:          effProfile.Model,
		Effort:         effProfile.Effort,
		ServiceTier:    effProfile.ServiceTier,
		ContextWindow:  firstNonEmptyString(opts.ContextWindow, effProfile.ContextWindow),
		AlwaysThinking: firstNonNilBool(opts.AlwaysThinking, effProfile.AlwaysThinking),
		Ultracode:      opts.Ultracode || effProfile.Ultracode,
		RuntimeMode:    effRuntime,
		DeveloperInstr: effProfile.AppendPrompt,
		AppendContext:  append(slices.Clone(plan.AppendContext), plan.UserTurnContext...),
		Handoff:        handoff,
		Attachments:    cleanAttachments,
		Media:          cleanMedia,
		Skills:         cleanSkills,
		Mentions:       cleanMentions,
		AllowedTools:   slices.Clone(plan.AllowedTools),
	}

	pending := s.beginTurnStart(sessionID)
	if pending == nil {
		return Session{}, "", ErrResourcePaused
	}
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
	s.emitProviderTurnUserItem(
		sessionID,
		managed.ps,
		updated,
		turnID,
		strings.TrimSpace(managed.ps.NativeThreadID()),
		prompt,
		cleanAttachments,
		cleanMedia,
		cleanSkills,
		cleanMentions,
		turnStartedAt,
	)

	_, turnSnap, err := s.store.UpdateSession(sessionID, func(st *Session) {
		st.MessageCount++
		if !isSlashCmd && handoff != nil {
			st.PendingHandoff = nil
		}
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
						UserTurnContext: action.UserTurnContext,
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

func (s *Service) beginTurnTracking(sessionID, prompt string, profile ExecutionProfile, isSchedulerTurn bool, diagnosisIDs ...string) {
	s.sched.schedMu.Lock()
	if s.sched.turnTrackBySess == nil {
		s.sched.turnTrackBySess = make(map[string]*activeTurnTracking)
	}
	s.sched.turnTrackBySess[sessionID] = &activeTurnTracking{
		prompt:          prompt,
		activeProfile:   profile.Clone(),
		isSchedulerTurn: isSchedulerTurn,
		startedAt:       time.Now(),
	}
	if len(diagnosisIDs) > 0 {
		s.sched.turnTrackBySess[sessionID].resourceDiagnosticID = diagnosisIDs[0]
	}
	s.sched.schedMu.Unlock()
}

func (s *Service) setTurnTrackingID(sessionID, turnID string) {
	if strings.TrimSpace(turnID) == "" {
		return
	}
	s.sched.schedMu.Lock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil {
		tr.turnID = turnID
	}
	s.sched.schedMu.Unlock()
}

func (s *Service) setTurnTrackingUserInput(
	sessionID string,
	attachments []string,
	media []MediaInput,
	skills []SkillInput,
	mentions []MentionInput,
	startedAtMs int64,
) {
	s.sched.schedMu.Lock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil {
		tr.attachments = append([]string(nil), attachments...)
		tr.media = append([]MediaInput(nil), media...)
		tr.skills = append([]SkillInput(nil), skills...)
		tr.mentions = append([]MentionInput(nil), mentions...)
		if startedAtMs > 0 {
			tr.startedAtMs = startedAtMs
		}
	}
	s.sched.schedMu.Unlock()
}

func (s *Service) appendTurnTrackingSteer(sessionID string, item TurnItem) {
	s.sched.schedMu.Lock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil {
		tr.steeredUsers = append(tr.steeredUsers, cloneTurnItem(item))
	}
	s.sched.schedMu.Unlock()
}

func (s *Service) takeTurnTracking(sessionID string) *activeTurnTracking {
	s.sched.schedMu.Lock()
	tr := s.sched.turnTrackBySess[sessionID]
	delete(s.sched.turnTrackBySess, sessionID)
	s.sched.schedMu.Unlock()
	return tr
}

func (s *Service) takeTurnTrackingForCompletion(sessionID, turnID string) *activeTurnTracking {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	tr := s.sched.turnTrackBySess[sessionID]
	if tr != nil && tr.resourceDiagnosticID != "" && tr.turnID != turnID {
		return nil
	}
	delete(s.sched.turnTrackBySess, sessionID)
	return tr
}

func (s *Service) setResourceDiagnosticTrackingID(sessionID, diagnosisID, turnID string) {
	if turnID == "" {
		return
	}
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil && tr.resourceDiagnosticID == diagnosisID && tr.turnID == "" {
		tr.turnID = turnID
	}
}

func (s *Service) resetSchedulerLoopCount(sessionID string) {
	s.sched.schedMu.Lock()
	delete(s.sched.schedLoopCount, sessionID)
	s.sched.schedMu.Unlock()
}

func (s *Service) incSchedulerLoopCount(sessionID string) int {
	s.sched.schedMu.Lock()
	if s.sched.schedLoopCount == nil {
		s.sched.schedLoopCount = make(map[string]int)
	}
	s.sched.schedLoopCount[sessionID]++
	n := s.sched.schedLoopCount[sessionID]
	s.sched.schedMu.Unlock()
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
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return RequestDecision{Action: "decline"}, nil
	}
	if extBridge := s.ExtensionBridge(); extBridge != nil && extBridge.HasActiveExtensions() {
		extBridge.NotifyApprovalRequest(ExtensionApprovalInput{
			SessionID:   sessionID,
			ProjectID:   proj.ID,
			ProjectRoot: proj.RootPath,
			Cwd:         req.Cwd,
			Engine:      sess.EffectiveEngine(),
			Request:     req,
		})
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
		if _, isCtrl := BuiltInControlToolBaseName(req.ToolName); isCtrl {
			// Kong's own control MCP tools (goal_complete, orc_*, swarm_*, kong_thread_read)
			// are already gated by ctrlmcp lock-held capability policy and HookChain; never
			// block autonomous runs with a user permission modal in workspace-write/default mode.
			return RequestDecision{Action: "accept"}, nil
		}
		// Check the live provider session's effective RuntimeMode (not just sess.RuntimeMode) so a
		// restricted planner phase (`plan.RuntimeModeOverride = "read-only"`) on a full-access session
		// is never silently auto-approved.
		effRuntimeMode := NormalizeRuntimeMode(sess.RuntimeMode)
		if livePS := s.activeProviderSession(sess.ID); livePS != nil && strings.TrimSpace(livePS.RuntimeMode()) != "" {
			effRuntimeMode = NormalizeRuntimeMode(livePS.RuntimeMode())
		}
		if effRuntimeMode == RuntimeModeFullAccess && !req.BypassOverride {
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
		Reason:            req.DecisionReason,
		ToolName:          req.ToolName,
		ToolNamespace:     req.ToolNamespace,
		Command:           req.Command,
		Cwd:               req.Cwd,
		ToolArguments:     string(req.Arguments),
		AllowSessionScope: !isUserInput && !req.SuppressAlwaysAllowRule,
	}
	if isUserInput && len(req.Arguments) > 0 {
		pendingReq.Questions = parseApprovalUserQuestions(req.Arguments)
	}
	if kind == PendingRequestMcpElicitation && len(req.Arguments) > 0 {
		var elic struct {
			ServerName      string          `json:"serverName"`
			MCPServerName   string          `json:"mcp_server_name"`
			Message         string          `json:"message"`
			Mode            string          `json:"mode"`
			URL             string          `json:"url"`
			RequestedSchema json.RawMessage `json:"requestedSchema"`
			RequestedSnk    json.RawMessage `json:"requested_schema"`
		}
		if json.Unmarshal(req.Arguments, &elic) == nil {
			pendingReq.ServerName = firstNonEmptyString(strings.TrimSpace(elic.ServerName), strings.TrimSpace(elic.MCPServerName), strings.TrimSpace(req.ToolName))
			pendingReq.Reason = firstNonEmptyString(strings.TrimSpace(elic.Message), strings.TrimSpace(req.Command), strings.TrimSpace(req.DecisionReason))
			pendingReq.ElicitationMode = firstNonEmptyString(strings.TrimSpace(elic.Mode), "form")
			pendingReq.ElicitationURL = strings.TrimSpace(elic.URL)
			schemaRaw := elic.RequestedSchema
			if len(schemaRaw) == 0 {
				schemaRaw = elic.RequestedSnk
			}
			if len(schemaRaw) > 0 {
				pendingReq.ElicitationFields = parseMcpElicitationFields("", nil, schemaRaw)
			}
		}
	}
	if kind == PendingRequestFileChange && len(req.Arguments) > 0 {
		var fc struct {
			FilePath     string `json:"file_path"`
			Path         string `json:"path"`
			NotebookPath string `json:"notebook_path"`
		}
		if json.Unmarshal(req.Arguments, &fc) == nil {
			target := firstNonEmptyString(strings.TrimSpace(fc.FilePath), strings.TrimSpace(fc.Path), strings.TrimSpace(fc.NotebookPath))
			if target != "" {
				changeKind := "update"
				if strings.EqualFold(req.ToolName, "Write") {
					changeKind = "add"
				}
				pendingReq.Changes = []FileChangeMeta{{Path: target, Kind: changeKind}}
			}
		}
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
				Preview     string `json:"preview"`
			} `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(raw, &parsed) != nil || len(parsed.Questions) == 0 {
		return nil
	}
	out := make([]PendingQuestion, 0, len(parsed.Questions))
	for i, q := range parsed.Questions {
		questionText := strings.TrimSpace(q.Question)
		id := strings.TrimSpace(q.ID)
		if id == "" {
			// Match Claude Code AskUserQuestion contract & T3 Code: key answers by exact question text.
			if questionText != "" {
				id = questionText
			} else {
				id = fmt.Sprintf("q-%d", i+1)
			}
		}
		header := strings.TrimSpace(q.Header)
		if header == "" {
			header = fmt.Sprintf("Question %d", i+1)
		}
		opts := make([]PendingQuestionOption, 0, len(q.Options))
		for _, o := range q.Options {
			desc := o.Description
			if strings.TrimSpace(desc) == "" {
				desc = o.Label
			}
			opts = append(opts, PendingQuestionOption{
				Label:       o.Label,
				Description: desc,
				Preview:     o.Preview,
			})
		}
		out = append(out, PendingQuestion{
			ID:            id,
			Header:        header,
			Question:      questionText,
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
		s.sched.schedMu.Lock()
		if tr := s.sched.turnTrackBySess[sid]; tr != nil {
			if step.TokensDelta > 0 {
				tr.tokensUsed += step.TokensDelta
			} else if step.TotalTokens > tr.tokensUsed {
				tr.tokensUsed = step.TotalTokens
			}
		}
		s.sched.schedMu.Unlock()
	}

	sess, proj, ok := s.store.FindSession(sid)
	if !ok {
		return
	}
	if extBridge := s.ExtensionBridge(); extBridge != nil && extBridge.HasActiveExtensions() {
		extBridge.NotifyStepObserved(ExtensionStepInput{
			SessionID:   sid,
			ProjectID:   proj.ID,
			ProjectRoot: proj.RootPath,
			Cwd:         step.Cwd,
			Engine:      sess.EffectiveEngine(),
			Step:        step,
		})
	}
	if allSchedulersNil(&sess) {
		return
	}
	hc := s.HookChain()
	if hc == nil {
		return
	}
	sessCopy := cloneSession(sess)
	_ = hc.RunOnStepObserved(ctx, &sessCopy, step)
}
