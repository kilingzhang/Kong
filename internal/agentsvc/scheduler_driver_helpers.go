//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"kong/internal/agentproto"
)

type driverTurnPreparedInput struct {
	reqPrompt            string
	autoTitle            string
	mergeBackPrefix      string
	deliveredSideContext string
	deliverContext       bool
	restartNote          string
}

func (s *Service) acquireManagedProviderSession(
	ctx context.Context,
	in providerDriverTurnInput,
	caps agentproto.ProviderCapabilities,
	toolsSig string,
	existing *managedProviderSession,
) (*managedProviderSession, error) {
	if err := s.CheckCreationPolicy(in.sess, in.proj); err != nil {
		return nil, err
	}
	drv, sess, cwd, effProfile, effRuntime := in.drv, in.sess, in.cwd, in.effProfile, in.effRuntime
	mcpEndpoint, mcpToken, visibleTools := in.mcpEndpoint, in.mcpToken, in.visibleTools
	sessionID := sess.ID
	resourceGroup := agentproto.EngineForProfile(effProfile)

	openFreshOrResume := func(resumeID string) (*managedProviderSession, error) {
		if existing != nil && existing.ps != nil {
			if !in.opts.ForceSelectionSwitch && s.hasBackgroundWorkForSession(sessionID, time.Now()) {
				return nil, errors.New("The previous provider is still running background agents or commands, and switching would end them. Wait for them to finish, or press Stop, then send the message again.")
			}
			if providerSessionOwnsService(existing.ps) {
				return nil, errors.New("The previous provider is still running a user service. Stop the service before switching agents or restarting the provider.")
			}
			existing.markDetached()
			_ = existing.ps.Close()
		}
		project, err := s.borrowProjectSetup(ctx, sess, resourceGroup)
		if err != nil {
			return nil, err
		}
		detached := &atomic.Bool{}
		cfg := ProviderSessionConfig{
			SessionID:            sessionID,
			ProviderInstanceID:   effProfile.ProviderInstanceID,
			Cwd:                  cwd,
			RuntimeMode:          effRuntime,
			Profile:              effProfile.Clone(),
			ResumeNativeThreadID: resumeID,
			MCPEndpointURL:       mcpEndpoint,
			MCPBearerToken:       mcpToken,
			DynamicTools:         slices.Clone(visibleTools),
			ExtraEnv:             s.resolveSessionExtraEnv(ctx, sess, effProfile),
			AttachedWorkspace:    sess.AttachedWorkspace.ToWire(),
			Project:              project,
			DelegatedTaskWillWake: func() bool {
				return s.sessionHasDelegatedWake(sessionID)
			},
			ResourceEvent: s.resourceEvent,
			OnEvent: func(ev agentproto.SessionEvent) {
				if detached.Load() {
					return
				}
				ev.SessionID = sessionID
				s.recordResourceSessionEvent(resourceGroup, ev)
				s.handleDriverSessionEvent(sessionID, ev)
			},
			OnStep: func(step StepEvent) {
				if detached.Load() {
					return
				}
				s.observeStep(context.Background(), sessionID, step)
			},
			OnApproval: func(aCtx context.Context, req ApprovalRequest) (agentproto.RequestDecision, error) {
				if detached.Load() {
					return agentproto.RequestDecision{Action: "cancel"}, nil
				}
				return s.handleDriverApproval(aCtx, sessionID, req)
			},
		}
		// Without a model of its own the session follows the default. The provider
		// starts on that model, so the first turn has nothing to switch.
		followsDefault := strings.TrimSpace(cfg.Profile.Model) == ""
		if followsDefault {
			cfg.Profile.Model = in.providerModel
		}
		if prep, ok := drv.(SessionTurnPrepHook); ok {
			prep.BeforeTurnPrepare(ctx, sess, &cfg)
		}
		if caps.SupportsDeveloperInstructions {
			cfg.DeveloperInstructions, _ = s.composeCodexDeveloperInstructions(sess, in.proj, in.plan, effProfile)
		} else {
			cfg.DeveloperInstructions = PrependUniqueInstructionBlocks(
				given(s, sess.ID, s.ComposeSessionDeveloperInstructions(sess, in.proj, effProfile.AppendPrompt)), project.Instructions())
		}
		ps, openErr := drv.OpenSession(s.serviceRunCtx(), cfg)
		if openErr != nil {
			detached.Store(true)
			return nil, openErr
		}
		liveModel := firstNonEmptyString(ps.CurrentModel(), effProfile.Model)
		if followsDefault && liveModel == in.providerModel {
			liveModel = ""
		}
		return &managedProviderSession{
			ps:             ps,
			driverName:     agentproto.NormalizeExecutionProfile(effProfile).Driver,
			providerInstID: effProfile.ProviderInstanceID,
			cwd:            cwd,
			runtimeMode:    effRuntime,
			model:          liveModel,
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
			detached:       detached,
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
			return false
		}
		return true
	}

	// An agent whose project changed its hooks starts again to have the new ones.
	stale := s.borrowedProject(sessionID).Changed() && !s.hasBackgroundWorkForSession(sessionID, time.Now())
	switch in.decision.Kind {
	case TransitionReuse:
		if existing != nil && existing.ps != nil && existing.ps.Alive() && !stale && attachLiveMCPIfNeeded(existing) {
			return existing, nil
		}
		return openFreshOrResume(in.decision.ResumeNativeThreadID)
	case TransitionSwitchModelInSession:
		if existing != nil && existing.ps != nil && existing.ps.Alive() && !stale {
			swErr := existing.ps.SwitchModelInSession(ctx, effProfile.Model, effProfile.Effort, effProfile.ServiceTier)
			if swErr == nil && attachLiveMCPIfNeeded(existing) {
				s.providers.providerMu.Lock()
				existing.model = effProfile.Model
				existing.effort = effProfile.Effort
				existing.serviceTier = effProfile.ServiceTier
				existing.contextWindow = effProfile.ContextWindow
				existing.alwaysThinking = cloneOptionalBool(effProfile.AlwaysThinking)
				existing.ultracode = effProfile.Ultracode
				s.providers.providerMu.Unlock()
				return existing, nil
			}
		}
		return openFreshOrResume(in.decision.ResumeNativeThreadID)
	default:
		return openFreshOrResume(in.decision.ResumeNativeThreadID)
	}
}

func (s *Service) prepareDriverTurnPromptAndTitle(
	ctx context.Context,
	sess agentproto.Session,
	prompt string,
	opts agentproto.TurnOptions,
	plan TurnPlan,
	cleanAttachments []string,
	cleanMedia []agentproto.MediaInput,
) (agentproto.Session, driverTurnPreparedInput) {
	sessionID := sess.ID
	autoTitle := sess.Title
	if strings.TrimSpace(autoTitle) == "" {
		titleSeed := firstNonEmptyString(opts.TitleSeed, opts.FallbackTitleSeed)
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
		if updatedSC, _, uErr := s.store.updateSession(sessionID, func(st *agentproto.Session) {
			sc := st.EnsureSideChatState()
			sc.ContextFraming = framing
			sc.ContextDigest = full
		}); uErr == nil {
			sess = updatedSC
		}
	}
	isSlashCmd := isNativeSlashCommandPrompt(reqPrompt)
	restartNote := ""
	if !isSlashCmd {
		restartNote = s.takePendingRestartNote(sessionID)
	}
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
			mergeBackPrefix = agentproto.MakeMergeBackPrefix(sess.SideChat.MergeBackDigest)
			reqPrompt = mergeBackPrefix + agentproto.ConversationContextSeparator + reqPrompt
		}
		if !contextAlreadyDelivered {
			if sideContext := agentproto.SideChatInlineContext(sess); sideContext != "" {
				bounded := s.enforceSessionInlineContextBudget(sess, sideContext, liveBudgetIn)
				if bounded != "" {
					reqPrompt = bounded + agentproto.ConversationContextSeparator + reqPrompt
					deliveredSideContext = bounded
					deliverContext = true
				}
			}
		}
	}
	return sess, driverTurnPreparedInput{
		reqPrompt:            reqPrompt,
		autoTitle:            autoTitle,
		mergeBackPrefix:      mergeBackPrefix,
		deliveredSideContext: deliveredSideContext,
		deliverContext:       deliverContext,
		restartNote:          restartNote,
	}
}

func (s *Service) persistAndDispatchDriverTurn(
	ctx context.Context,
	in providerDriverTurnInput,
	managed *managedProviderSession,
	prep driverTurnPreparedInput,
	cleanInput providerUserItemInput,
) (agentproto.Session, string, error) {
	sess, prompt, opts, plan := in.sess, in.prompt, in.opts, in.plan
	effProfile, effRuntime, isScheduledOverride := in.effProfile, in.effRuntime, in.isScheduledOverride
	sessionID := sess.ID
	nowMs := time.Now().UnixMilli()
	turnStartedAt := s.resolveTurnStartedAt(sessionID, opts.IsSchedulerTurn, nowMs)
	nativeThreadID := strings.TrimSpace(managed.ps.NativeThreadID())

	keepUnread := botTurnKeepsUnread(sess, turnOriginForPrompt(prompt, opts.IsSchedulerTurn))
	updated, uErr := s.updateTurnSession(sessionID, func(st *agentproto.Session) {
		if nativeThreadID != "" {
			st.BindProviderThread(effProfile.Driver, effProfile.ProviderInstanceID, nativeThreadID, nowMs)
		}
		st.Status = "running"
		st.InterruptedByRestart = false
		st.TurnStartPending = true
		st.AwaitingInput = false
		if !keepUnread {
			st.ClearUnread()
		}
		st.TurnStartedAt = &turnStartedAt
		st.SettledAt = nil
		st.ClearErrorState()
		// A Bot's mode is only the user's to set. This turn may have read it
		// before they changed it.
		if strings.TrimSpace(plan.RuntimeModeOverride) == "" && st.BotID == "" {
			st.RuntimeMode = effRuntime
		}
		if kept := workingSelection(in.sess, opts, effProfile); !isScheduledOverride &&
			selectionCommitAllowed(st.EffectiveUserSelection(), in.sess.EffectiveUserSelection(), kept) {
			st.UserSelection = kept.Clone()
			st.PendingSelection = nil
		}
		if st.Title == "" && prep.autoTitle != "" {
			st.Title = prep.autoTitle
			st.TitleAuto = true
		}
		if prep.deliveredSideContext != "" {
			sc := st.EnsureSideChatState()
			if !sc.ForkedFromParent {
				sc.ContextDigest = prep.deliveredSideContext
			}
		}
	})
	if uErr != nil {
		return agentproto.Session{}, "", uErr
	}
	s.toolsFollowMode(sess, updated)
	s.beginTurnTracking(sessionID, prompt, effProfile, opts.IsSchedulerTurn, isScheduledOverride, opts.ResourceDiagnosticID)
	s.setTurnTrackingUserInput(sessionID, cleanInput.attachments, cleanInput.media, cleanInput.skills, cleanInput.mentions, turnStartedAt)
	s.setTurnTrackingSubagentWake(sessionID, cleanInput.isSubagentWake)

	turnReq := s.buildProviderTurnRequest(in, managed, prep, cleanInput)

	recording := time.Now()
	pending := s.beginTurnStart(sessionID, opts.ResourceDiagnosticID)
	if pending == nil {
		return agentproto.Session{}, "", agentproto.ErrResourcePaused
	}
	in.times.files = time.Since(recording)
	s.setPendingTurnClientMessage(sessionID, pending, opts.ClientMessageID)
	turnReq.OnTurnStartSent = func() bool {
		return s.markTurnStartSent(sessionID, pending)
	}
	sending := time.Now()
	turnID, startErr := s.startProviderTurnBounded(ctx, sessionID, managed.ps, turnReq)
	in.times.send = time.Since(sending)
	if startErr != nil {
		s.forgetBotTold(sessionID)
		if IsTurnInProgressError(startErr) {
			s.abandonTurnStart(sessionID, pending)
			return agentproto.Session{}, "", startErr
		}
		if errors.Is(startErr, ErrTurnStartAbortedBeforeSend) {
			s.abortTurnStartWithErr(sessionID, pending, startErr)
			s.releaseTurnSlot(sessionID)
			s.clearTurnCycleStartedAt(sessionID)
			interruptedSess, snap, updErr := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
				st.Status = "interrupted"
				st.TurnStartedAt = nil
				st.ClearErrorState()
			})
			if updErr == nil {
				s.notifyIndexChanged(s.withPendingCounts(snap))
				return interruptedSess, "", startErr
			}
			return updated, "", startErr
		}
		if opts.ResourceDiagnosticID == "" && !s.resourceTurnAllowed(sessionID, "") {
			startErr = errors.Join(startErr, agentproto.ErrResourceTurnStartUnconfirmed, s.markResourceTurnStartUnconfirmed(sessionID))
		}
		s.abortTurnStartWithErr(sessionID, pending, startErr)
		s.releaseTurnSlot(sessionID)
		if opts.ResourceDiagnosticID != "" || errors.Is(startErr, agentproto.ErrResourceTurnStartUnconfirmed) || !s.resourceTurnAllowed(sessionID, "") {
			return agentproto.Session{}, "", startErr
		}
		return s.handleSynchronousStartError(ctx, sessionID, prompt, effProfile, opts.IsSchedulerTurn, in.isScheduledOverride, startErr)
	}

	s.diagTurnStart(sessionID, turnID, in.times, in.translation)
	s.setTurnTrackingID(sessionID, turnID)
	s.recordLastTurnUserPrompt(sessionID, turnID, prompt, len(cleanInput.attachments) > 0 || len(cleanInput.media) > 0, updated)
	if wantInterrupt := s.finishTurnStart(sessionID, pending, turnID); wantInterrupt && turnID != "" {
		intCtx, intCancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = managed.ps.InterruptTurn(intCtx, turnID)
		intCancel()
	}
	cleanInput.ps = managed.ps
	cleanInput.sess = updated
	cleanInput.turnID = turnID
	cleanInput.threadID = strings.TrimSpace(managed.ps.NativeThreadID())
	cleanInput.startedAtMs = turnStartedAt
	s.emitProviderTurnUserItem(cleanInput)

	updated = s.recordDispatchedDriverTurn(updated, in, managed, prep, turnID, turnStartedAt)
	return updated, turnID, nil
}

func (s *Service) buildProviderTurnRequest(
	in providerDriverTurnInput,
	managed *managedProviderSession,
	prep driverTurnPreparedInput,
	cleanInput providerUserItemInput,
) ProviderTurnRequest {
	sess, prompt, opts, plan := in.sess, in.prompt, in.opts, in.plan
	effProfile, effRuntime := in.effProfile, in.effRuntime
	caps := CapabilitiesForDriver(in.drv)
	appendCtx := append(slices.Clone(plan.AppendContext), plan.UserTurnContext...)
	if strings.TrimSpace(prep.restartNote) != "" {
		appendCtx = append([]string{strings.TrimSpace(prep.restartNote)}, appendCtx...)
	}
	var userTurnCtx []string
	if caps.SupportsDeveloperInstructions {
		appendCtx = slices.Clone(plan.AppendContext)
		userTurnCtx = slices.Clone(plan.UserTurnContext)
		// The engine reads developer instructions only when a conversation
		// begins, so news for this turn goes with the message.
		if note := strings.TrimSpace(prep.restartNote); note != "" {
			userTurnCtx = append([]string{note}, userTurnCtx...)
		}
		if news := s.botNewsForTurn(sess, plan.AppendContext); news != "" {
			userTurnCtx = append(userTurnCtx, news)
		}
		// MCP App cards contribute untrusted user-turn context until they
		// clear it or the session starts a fresh context.
		userTurnCtx = append(userTurnCtx, s.mcpAppModelContextNotes(sess.ID)...)
	}
	var profOverride *agentproto.ExecutionProfile
	if plan.ProfileOverride != nil {
		cp := plan.ProfileOverride.Clone()
		profOverride = &cp
	}
	return ProviderTurnRequest{
		SessionID:            sess.ID,
		ClientMessageID:      opts.ClientMessageID,
		Prompt:               prep.reqPrompt,
		RawPrompt:            prompt,
		TitleSeed:            firstNonEmptyString(opts.TitleSeed, opts.FallbackTitleSeed),
		Model:                in.providerModel,
		ForceModel:           in.forceModel,
		Effort:               effProfile.Effort,
		ServiceTier:          firstNonEmptyString(effProfile.ServiceTier, opts.ServiceTier),
		ContextWindow:        firstNonEmptyString(opts.ContextWindow, effProfile.ContextWindow),
		AlwaysThinking:       firstNonNilBool(opts.AlwaysThinking, effProfile.AlwaysThinking),
		Ultracode:            opts.Ultracode || effProfile.Ultracode,
		RuntimeMode:          effRuntime,
		RuntimeModeOverride:  plan.RuntimeModeOverride,
		DeveloperInstr:       effProfile.AppendPrompt,
		AppendPrompt:         effProfile.AppendPrompt,
		PromptPrefix:         plan.PromptPrefix,
		AppendContext:        appendCtx,
		UserTurnContext:      userTurnCtx,
		Handoff:              in.handoff,
		Attachments:          cleanInput.attachments,
		Media:                cleanInput.media,
		Skills:               cleanInput.skills,
		Mentions:             cleanInput.mentions,
		AllowedTools:         slices.Clone(plan.AllowedTools),
		Profile:              effProfile.Clone(),
		ProfileOverride:      profOverride,
		IsSchedulerTurn:      opts.IsSchedulerTurn,
		IsScheduledOverride:  in.isScheduledOverride,
		ResourceDiagnosticID: opts.ResourceDiagnosticID,
		MCPEndpointURL:       in.mcpEndpoint,
		MCPBearerToken:       in.mcpToken,
		ToolsSignature:       managed.toolsSig,
	}
}

func (s *Service) recordDispatchedDriverTurn(
	updated agentproto.Session,
	in providerDriverTurnInput,
	managed *managedProviderSession,
	prep driverTurnPreparedInput,
	turnID string,
	turnStartedAt int64,
) agentproto.Session {
	isSlashCmd := isNativeSlashCommandPrompt(prep.reqPrompt)
	// Read before the store lock: some drivers look their thread ID up in the store.
	nativeThreadID := strings.TrimSpace(managed.ps.NativeThreadID())
	finalSess, err := s.updateTurnSession(in.sess.ID, func(st *agentproto.Session) {
		st.TurnStartPending = false
		st.MessageCount++
		st.Rollback = nil
		if !isSlashCmd && in.handoff != nil {
			st.PendingHandoff = nil
		}
		if nativeThreadID != "" {
			st.BindProviderThread(in.effProfile.Driver, in.effProfile.ProviderInstanceID, nativeThreadID, turnStartedAt)
		}
		if prep.mergeBackPrefix != "" {
			sc := st.EnsureSideChatState()
			sc.MergeBackPending = false
			sc.MergeBackDigest = ""
			sc.MergeBackSourceSessionID = ""
			if sc.MergeBackPrefix != "" && !slices.Contains(sc.MergeBackPrefixes, sc.MergeBackPrefix) {
				sc.MergeBackPrefixes = append(sc.MergeBackPrefixes, sc.MergeBackPrefix)
			}
			sc.MergeBackPrefix = prep.mergeBackPrefix
			if !slices.Contains(sc.MergeBackPrefixes, prep.mergeBackPrefix) {
				sc.MergeBackPrefixes = append(sc.MergeBackPrefixes, prep.mergeBackPrefix)
			}
		}
		if st.IsSideChat() {
			sc := st.EnsureSideChatState()
			if turnID != "" && !slices.Contains(sc.OwnTurnIDs, turnID) {
				sc.OwnTurnIDs = append(sc.OwnTurnIDs, turnID)
			}
			if !isSlashCmd {
				if prep.deliveredSideContext != "" && !sc.ForkedFromParent {
					sc.ContextDigest = prep.deliveredSideContext
				}
				sc.ContextDelivered = true
			}
			sc.ForkPending = false
		} else if prep.deliverContext {
			sc := st.EnsureSideChatState()
			if prep.deliveredSideContext != "" && !sc.ForkedFromParent {
				sc.ContextDigest = prep.deliveredSideContext
			}
			sc.ContextDelivered = true
		}
	})
	if err == nil {
		updated = finalSess
		if in.sess.Rollback != nil {
			s.settleRollback(finalSess)
		}
	}
	return updated
}

func isNativeSlashCommandPrompt(prompt string) bool {
	trimmed := strings.TrimSpace(prompt)
	return strings.HasPrefix(trimmed, "/")
}

// IsNativeSlashCommandPrompt reports whether prompt invokes a native driver slash command.
func IsNativeSlashCommandPrompt(prompt string) bool {
	return isNativeSlashCommandPrompt(prompt)
}
