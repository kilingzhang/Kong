//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"kong/internal/redact"
	"kong/internal/usagesvc"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// StartTurnWithOptions starts a turn with optional service tier, file/image/audio attachments, skills, and mentions.
func (s *Service) StartTurnWithOptions(ctx context.Context, sessionID, prompt string, opts TurnOptions) (Session, string, error) {
	if !s.resourceTurnAllowed(sessionID, opts.resourceDiagnosticID) {
		return Session{}, "", ErrResourcePaused
	}
	s.consumeRestartInterruption(sessionID)
	return s.startTurnWithScheduling(ctx, sessionID, prompt, opts)
}

// consumeRestartInterruption clears the one-shot restart marker as soon as any
// new turn is requested, including a manual Continue that fails before start.
func (s *Service) consumeRestartInterruption(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	sess, _, ok := s.store.FindSession(sid)
	if !ok || !sess.InterruptedByRestart {
		return
	}
	if _, snap, err := s.store.UpdateSession(sid, func(st *Session) {
		st.InterruptedByRestart = false
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
}

func (s *Service) startTurnWithOptionsRaw(ctx context.Context, sessionID, prompt string, opts TurnOptions) (Session, string, error) {
	return s.executeScheduledOrDirectTurn(ctx, sessionID, prompt, opts)
}

type codexTurnStartInput struct {
	sess                Session
	proj                Project
	cwd                 string
	prompt              string
	opts                TurnOptions
	plan                TurnPlan
	effProfile          ExecutionProfile
	effRuntime          string
	handoff             *HandoffBundle
	mcpEndpoint         string
	mcpToken            string
	toolsSig            string
	isScheduledOverride bool
}

type codexTurnStartPersistOpts struct {
	sessionID           string
	threadID            string
	autoTitle           string
	resolvedModel       string
	resolvedEffort      string
	effModel            string
	effReasoning        string
	effRuntime          string
	effProfile          ExecutionProfile
	prompt              string
	isScheduledOverride bool
	persistRuntimeMode  bool
	isSchedulerTurn     bool
	handoff             *HandoffBundle
}

type codexTurnParamsBuildInput struct {
	proc          *appserver.Process
	updated       Session
	threadID      string
	cwd           string
	prompt        string
	effModel      string
	effReasoning  string
	effRuntime    string
	effProfile    ExecutionProfile
	plan          TurnPlan
	handoff       *HandoffBundle
	opts          TurnOptions
	cleanMedia    []MediaInput
	cleanSkills   []SkillInput
	cleanMentions []MentionInput
}

type codexTurnFinalizeInput struct {
	sessionID       string
	threadID        string
	turnID          string
	mergeBackPrefix string
	updated         Session
	appliedFast     bool
	tierPresent     bool
}

func (s *Service) startCodexTurn(ctx context.Context, in codexTurnStartInput) (Session, string, error) {
	sess, proj, cwd, prompt := in.sess, in.proj, in.cwd, in.prompt
	opts, plan, effProfile, effRuntime := in.opts, in.plan, in.effProfile, in.effRuntime
	handoff, isScheduledOverride := in.handoff, in.isScheduledOverride
	mcpEndpoint, mcpToken, toolsSig := in.mcpEndpoint, in.mcpToken, in.toolsSig
	sessionID := sess.ID
	trimmedPrompt := strings.TrimSpace(prompt)
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	if cwd == "" {
		cwd = proj.RootPath
	}

	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		s.diagOperationFailure("turn.start_failed", "appserver", sess, err)
		_, snap, _ := s.store.UpdateSession(sessionID, func(st *Session) {
			st.Status = "error"
			st.LastError = err.Error()
		})
		s.notifyIndexChanged(snap)
		return Session{}, "", err
	}

	effModel := strings.TrimSpace(effProfile.Model)
	if effModel == "" && sess.EffectiveEngine() == EngineCodex {
		effModel = sess.UserSelection.Model
	}
	effReasoning := strings.TrimSpace(effProfile.Effort)
	if effReasoning == "" && sess.EffectiveEngine() == EngineCodex {
		effReasoning = sess.UserSelection.Effort
	}
	effRuntime = NormalizeRuntimeMode(effRuntime)

	codexProj := proj
	codexProj.RootPath = cwd

	rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	defer cancel()

	devInstr, hasScheduledDevInstr := s.composeCodexDeveloperInstructions(sess, codexProj, plan, effProfile)
	keepExistingDevInstr := !hasScheduledDevInstr && hasActiveSchedulerReusingDevInstr(sess)

	threadID, resolvedModel, resolvedEffort, err := s.ensureThreadForSessionWithMCP(rpcCtx, codexThreadEnsureParams{
		proc:                 proc,
		sess:                 sess,
		proj:                 codexProj,
		model:                effModel,
		effort:               effReasoning,
		runtimeMode:          effRuntime,
		mcpEndpoint:          mcpEndpoint,
		mcpToken:             mcpToken,
		toolsSig:             toolsSig,
		devInstr:             devInstr,
		keepExistingDevInstr: keepExistingDevInstr,
	})
	if err != nil {
		_, snap, _ := s.store.UpdateSession(sessionID, func(st *Session) {
			st.Status = "error"
			st.LastError = err.Error()
		})
		s.notifyIndexChanged(snap)
		return Session{}, "", err
	}
	if opts.resourceDiagnosticID != "" && threadID != sess.ActiveNativeThreadID() {
		return Session{}, "", errors.New("Codex resumed a different native thread")
	}
	// Reload sess if ensureThreadForSession updated side-chat state (e.g. ForkedFromParent / ContextDigest).
	if latestSess, _, ok := s.store.FindSession(sessionID); ok {
		sess = latestSess
	}

	cleanMedia = s.prepareSessionMediaForSend(sessionID, cleanMedia)
	cleanAttachments = syncAttachmentsFromMedia(cleanMedia)
	_ = cleanAttachments

	autoTitle := deriveCodexTurnAutoTitle(sess, trimmedPrompt, cleanMedia, cleanMentions, cleanSkills, opts)
	updated, err := s.persistCodexTurnStart(sess, codexTurnStartPersistOpts{
		sessionID:           sessionID,
		threadID:            threadID,
		autoTitle:           autoTitle,
		resolvedModel:       resolvedModel,
		resolvedEffort:      resolvedEffort,
		effModel:            effModel,
		effReasoning:        effReasoning,
		effRuntime:          effRuntime,
		effProfile:          effProfile,
		prompt:              prompt,
		isScheduledOverride: isScheduledOverride,
		persistRuntimeMode:  strings.TrimSpace(plan.RuntimeModeOverride) == "",
		isSchedulerTurn:     opts.IsSchedulerTurn,
		handoff:             handoff,
	})
	if err != nil {
		return Session{}, "", err
	}

	params, mergeBackPrefix, providerPrompt, appliedFast := s.buildCodexTurnStartParams(rpcCtx, codexTurnParamsBuildInput{
		proc:          proc,
		updated:       updated,
		threadID:      threadID,
		cwd:           cwd,
		prompt:        prompt,
		effModel:      effModel,
		effReasoning:  effReasoning,
		effRuntime:    effRuntime,
		effProfile:    effProfile,
		plan:          plan,
		handoff:       handoff,
		opts:          opts,
		cleanMedia:    cleanMedia,
		cleanSkills:   cleanSkills,
		cleanMentions: cleanMentions,
	})

	pending := s.beginTurnStart(sessionID, opts.resourceDiagnosticID)
	if pending == nil {
		return Session{}, "", ErrResourcePaused
	}
	s.recordCodexWireRPC(sessionID, threadID, "turn/start", firstNonEmptyString(effModel, updated.UserSelection.Model), firstNonEmptyString(effReasoning, updated.UserSelection.Effort), "turn/start", providerPrompt)
	turnResp, err := proc.Client.Turn.Start(rpcCtx, params)
	if err != nil {
		s.diagOperationFailure("turn.start_failed", "turn/start", updated, err)
		if opts.resourceDiagnosticID == "" && !s.resourceTurnAllowed(sessionID, "") {
			err = errors.Join(err, errResourceTurnStartUnconfirmed, s.markResourceTurnStartUnconfirmed(sessionID))
		}
		s.abortTurnStart(sessionID, pending)
		if opts.resourceDiagnosticID != "" || errors.Is(err, errResourceTurnStartUnconfirmed) || !s.resourceTurnAllowed(sessionID, "") {
			return Session{}, "", err
		}
		return s.handleSynchronousStartError(ctx, sessionID, prompt, effProfile, opts.IsSchedulerTurn, err)
	}
	s.setTurnTrackingID(sessionID, turnResp.Turn.ID)

	if wantInterrupt := s.finishTurnStart(sessionID, pending, turnResp.Turn.ID); wantInterrupt && threadID != "" && turnResp.Turn.ID != "" {
		intCtx, intCancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, _ = proc.Client.Turn.Interrupt(intCtx, protocol.TurnInterruptParams{
			ThreadID: threadID,
			TurnID:   turnResp.Turn.ID,
		})
		intCancel()
	}
	s.finalizeStartedCodexTurn(codexTurnFinalizeInput{
		sessionID:       sessionID,
		threadID:        threadID,
		turnID:          turnResp.Turn.ID,
		mergeBackPrefix: mergeBackPrefix,
		updated:         updated,
		appliedFast:     appliedFast,
		tierPresent:     params.ServiceTier.Present,
	})
	return updated, turnResp.Turn.ID, nil
}

func deriveCodexTurnAutoTitle(sess Session, trimmedPrompt string, cleanMedia []MediaInput, cleanMentions []MentionInput, cleanSkills []SkillInput, opts TurnOptions) string {
	autoTitle := sess.Title
	if strings.TrimSpace(autoTitle) != "" {
		return autoTitle
	}
	titleSeed := firstNonEmptyString(opts.TitleSeed, opts.titleSeed)
	if titleSeed == "" {
		titleSeed = trimmedPrompt
	}
	if titleSeed == "" && len(cleanMedia) > 0 {
		basePath := ""
		if cleanMedia[0].Path != "" {
			basePath = filepath.Base(cleanMedia[0].Path)
		}
		titleSeed = firstNonEmptyString(cleanMedia[0].Name, basePath, cleanMedia[0].URL, cleanMedia[0].FileID)
	} else if titleSeed == "" && len(cleanMentions) > 0 {
		titleSeed = cleanMentions[0].Name
	} else if titleSeed == "" && len(cleanSkills) > 0 {
		titleSeed = cleanSkills[0].Name
	}
	return deriveSessionTitle(titleSeed)
}

func (s *Service) persistCodexTurnStart(sess Session, o codexTurnStartPersistOpts) (Session, error) {
	nowMs := time.Now().UnixMilli()
	turnStartedAt := s.resolveTurnStartedAt(o.sessionID, o.isSchedulerTurn, nowMs)
	persistUserModel := !o.isScheduledOverride
	updated, snap, err := s.store.UpdateSession(o.sessionID, func(st *Session) {
		st.BindProviderThread(DriverCodex, firstNonEmptyString(o.effProfile.ProviderInstanceID, "codex:default"), o.effProfile.ServerID, o.threadID, nowMs)
		st.Status = "running"
		st.InterruptedByRestart = false
		st.AwaitingInput = false
		st.ClearUnread()
		st.TurnStartedAt = &turnStartedAt
		st.SettledAt = nil
		st.LastError = ""
		st.LastErrorActionURL = ""
		if o.persistRuntimeMode {
			st.RuntimeMode = o.effRuntime
		}
		if persistUserModel {
			engineChanged := st.EffectiveEngine() != EngineCodex
			st.UserSelection.Driver = DriverCodex
			st.UserSelection.ProviderInstanceID = firstNonEmptyString(o.effProfile.ProviderInstanceID, "codex:default")
			if o.resolvedModel != "" {
				st.UserSelection.Model = o.resolvedModel
			} else if o.effModel != "" || engineChanged {
				st.UserSelection.Model = o.effModel
			}
			if o.resolvedEffort != "" {
				st.UserSelection.Effort = o.resolvedEffort
			} else if o.effReasoning != "" || engineChanged {
				st.UserSelection.Effort = o.effReasoning
			}
			if strings.TrimSpace(o.effProfile.ServiceTier) != "" || engineChanged {
				st.UserSelection.ServiceTier = strings.TrimSpace(o.effProfile.ServiceTier)
			}
		}
		if st.Title == "" && o.autoTitle != "" {
			st.Title = o.autoTitle
			st.TitleAuto = true
		}
		if o.handoff != nil && !isNativeSlashCommandPrompt(o.prompt) {
			st.PendingHandoff = nil
		}
	})
	if err != nil {
		s.diagOperationFailure("turn.start_failed", "persist_start", sess, err)
		return Session{}, err
	}
	updated.PendingCount = s.pendingCountForSession(o.sessionID)
	s.notifyIndexChanged(snap)
	return updated, nil
}

func (s *Service) buildCodexTurnStartParams(rpcCtx context.Context, in codexTurnParamsBuildInput) (protocol.TurnStartParams, string, string, bool) {
	// Persistent scheduler context (plan.AppendContext) and effProfile.AppendPrompt were already
	// delivered via ThreadStart/ThreadResume DeveloperInstructions (role: developer). Single-turn
	// guidance (plan.UserTurnContext, e.g. plan_review) stays in the user turn input so Codex keeps
	// its thread-level DeveloperInstructions stable across plan <-> plan_review cycles (matching
	// Claude/Antigravity and preserving prompt KV cache).
	promptPlan := in.plan
	promptPlan.AppendContext = slices.Clone(in.plan.UserTurnContext)
	providerPrompt := buildScheduledPrompt(in.prompt, promptPlan, in.handoff)
	mergeBackPrefix := ""
	if in.updated.SideChat != nil && in.updated.SideChat.MergeBackPending && strings.TrimSpace(in.updated.SideChat.MergeBackDigest) != "" {
		mergeBackPrefix = makeMergeBackPrefix(in.updated.SideChat.MergeBackDigest)
		providerPrompt = mergeBackPrefix + conversationContextSeparator + providerPrompt
	}
	if in.updated.IsSideChat() && (in.updated.SideChat == nil || !in.updated.SideChat.ContextDelivered) {
		if sideContext := sideChatInlineContext(in.updated); sideContext != "" {
			providerPrompt = sideContext + conversationContextSeparator + providerPrompt
		}
	}

	_, sandboxPolicy, approvalPolicy := protocolSandboxConfig(in.effRuntime)
	summaryMode := protocol.ReasoningSummaryModeAuto
	inputs := buildTurnInputs(providerPrompt, in.cleanMedia, in.cleanSkills, in.cleanMentions)
	params := protocol.TurnStartParams{
		ThreadID:       in.threadID,
		Cwd:            protocol.Ptr(in.cwd),
		ApprovalPolicy: &approvalPolicy,
		SandboxPolicy:  &sandboxPolicy,
		Summary:        &protocol.ReasoningSummaryWrapper{Value: summaryMode},
		Input:          inputs,
	}
	turnModel := firstNonEmptyString(in.effModel, in.updated.UserSelection.Model)
	turnEffort := firstNonEmptyString(in.effReasoning, in.updated.UserSelection.Effort)
	if turnModel != "" {
		params.Model = protocol.Ptr(turnModel)
	}
	if turnEffort != "" {
		re := protocol.ReasoningEffort(turnEffort)
		params.Effort = &re
	}
	appliedFast := false
	effTier := firstNonEmptyString(in.effProfile.ServiceTier, in.opts.ServiceTier)
	switch strings.ToLower(strings.TrimSpace(effTier)) {
	case string(protocol.ServiceTierFast), "priority":
		if s.agentModelSupportsFast(rpcCtx, in.proc, turnModel) {
			st := protocol.ServiceTierFast
			params.ServiceTier = protocol.OptionalNullable[protocol.ServiceTier]{Present: true, Value: &st}
			appliedFast = true
		} else {
			params.ServiceTier = protocol.OptionalNullable[protocol.ServiceTier]{Present: true}
		}
	case "default", "standard", "none":
		params.ServiceTier = protocol.OptionalNullable[protocol.ServiceTier]{Present: true}
	}
	return params, mergeBackPrefix, providerPrompt, appliedFast
}

func (s *Service) finalizeStartedCodexTurn(in codexTurnFinalizeInput) {
	if in.appliedFast {
		s.recordTurnSpeed(in.sessionID, in.turnID, usagesvc.SpeedFast)
	} else if in.tierPresent {
		s.recordTurnSpeed(in.sessionID, in.turnID, usagesvc.SpeedStandard)
	}
	_, turnSnap, turnSnapErr := s.store.UpdateSession(in.sessionID, func(st *Session) {
		st.MessageCount++
		if in.mergeBackPrefix != "" {
			sc := st.EnsureSideChatState()
			if in.updated.SideChat != nil && sc.MergeBackSourceSessionID == in.updated.SideChat.MergeBackSourceSessionID && sc.MergeBackDigest == in.updated.SideChat.MergeBackDigest {
				sc.MergeBackPending = false
				sc.MergeBackDigest = ""
				sc.MergeBackSourceSessionID = ""
			}
			if sc.MergeBackPrefix != "" && !slices.Contains(sc.MergeBackPrefixes, sc.MergeBackPrefix) {
				sc.MergeBackPrefixes = append(sc.MergeBackPrefixes, sc.MergeBackPrefix)
			}
			sc.MergeBackPrefix = in.mergeBackPrefix
			if !slices.Contains(sc.MergeBackPrefixes, in.mergeBackPrefix) {
				sc.MergeBackPrefixes = append(sc.MergeBackPrefixes, in.mergeBackPrefix)
			}
		}
		if st.IsSideChat() {
			sc := st.EnsureSideChatState()
			if in.turnID != "" && !slices.Contains(sc.OwnTurnIDs, in.turnID) {
				sc.OwnTurnIDs = append(sc.OwnTurnIDs, in.turnID)
			}
			sc.ContextDelivered = true
			sc.ForkPending = false
		}
	})
	if turnSnapErr == nil {
		s.notifyIndexChanged(turnSnap)
	} else {
		s.diagOperationFailure("turn.persistence_failed", "commit_started_turn", in.updated, turnSnapErr)
	}
}

// InterruptTurn cancels the currently running turn and any open blocking requests for sessionID, if any.
func (s *Service) InterruptTurn(ctx context.Context, sessionID string) error {
	return s.interruptTurn(ctx, sessionID, true)
}

func (s *Service) interruptTurn(ctx context.Context, sessionID string, pauseGoal bool) error {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	if sess.ResourcePaused() {
		return ErrResourcePaused
	}
	if sess.IsSubagent() {
		return s.interruptSubagentChild(ctx, sess)
	}
	pauseActiveGoal := func() {
		if !pauseGoal {
			return
		}
		if sess.Schedulers.Goal == nil || NormalizeThreadGoalStatus(sess.Schedulers.Goal.Status) != "active" {
			return
		}
		if s.hasRegisteredSlashHandlers() || s.hasLiveProviderSession(sessionID) {
			if updated, snap, err := s.store.UpdateSession(sessionID, func(st *Session) {
				if st.Schedulers.Goal != nil && NormalizeThreadGoalStatus(st.Schedulers.Goal.Status) == "active" {
					st.Schedulers.Goal.Status = "paused"
					st.Schedulers.Goal.UpdatedAt = time.Now().Unix()
				}
			}); err == nil {
				s.notifyIndexChanged(s.withPendingCounts(snap))
				s.NotifyToolsChanged(sessionID)
				s.EmitGoalState(sessionID, updated.Schedulers.Goal)
			}
			return
		}
		if _, err := s.SetThreadGoal(ctx, ThreadGoalSetOptions{
			SessionID: sessionID,
			Status:    "paused",
		}); err != nil {
			s.diagEvent("agent", "goal.pause_failed", map[string]any{
				"session_id": sessionID,
				"error":      redact.Line(err.Error()),
			})
		}
	}
	if handled, err := s.interruptLiveProviderSession(ctx, sessionID); handled {
		pauseActiveGoal()
		return err
	}
	if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
		if idrv, ok := drv.(SessionInterruptDriver); ok {
			err := idrv.InterruptSession(ctx, sess)
			pauseActiveGoal()
			return err
		}
	}
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	pauseActiveGoal()
	return nil
}

type sessionDiskFileStamp struct {
	modTimeUnixNano int64
	size            int64
}

const maxCachedSessionDiskHistories = 64

type hydrateFlight struct {
	done chan struct{}
	res  HydrateResult
	err  error
}

func cloneHydrateResult(src HydrateResult) HydrateResult {
	cp := src
	cp.SupplementalItems = slices.Clone(src.SupplementalItems)
	for i := range cp.SupplementalItems {
		cp.SupplementalItems[i].Item = cloneTurnItem(cp.SupplementalItems[i].Item)
	}
	if len(src.Turns) > 0 {
		cp.Turns = make([]HydrateTurn, len(src.Turns))
		for i, t := range src.Turns {
			cp.Turns[i] = cloneTurnForBudget(t)
		}
	}
	if len(src.PendingRequests) > 0 {
		cp.PendingRequests = make([]PendingRequest, len(src.PendingRequests))
		for i, r := range src.PendingRequests {
			cp.PendingRequests[i] = clonePendingRequest(r)
		}
	}
	if len(src.AnsweredInputs) > 0 {
		cp.AnsweredInputs = append([]AnsweredInputRecord(nil), src.AnsweredInputs...)
	}
	if len(src.QueuedTurns) > 0 {
		cp.QueuedTurns = append([]QueuedTurn(nil), src.QueuedTurns...)
	}
	if src.TokenUsage != nil {
		cp.TokenUsage = cloneTokenUsage(src.TokenUsage)
	}
	if src.Goal != nil {
		cp.Goal = cloneGoal(src.Goal)
	}
	if len(src.Warnings) > 0 {
		cp.Warnings = append([]string(nil), src.Warnings...)
	}
	if src.HasEarlierTurns != nil {
		v := *src.HasEarlierTurns
		cp.HasEarlierTurns = &v
	}
	if src.PromptSuggestion != nil {
		ps := *src.PromptSuggestion
		cp.PromptSuggestion = &ps
	}
	if len(src.ReplayedEvents) > 0 {
		cp.ReplayedEvents = make([]SessionEvent, len(src.ReplayedEvents))
		for i, ev := range src.ReplayedEvents {
			cp.ReplayedEvents[i] = cloneSessionEventForReplay(ev)
		}
	}
	return cp
}

// HydrateSession loads bounded turn history, open requests, and token usage for a session via Codex thread/read.
// Concurrent hydrates for the same session share one in-flight execution so rapid switches or multi-client
// refreshes do not duplicate provider RPCs or rollout disk scans.
func (s *Service) HydrateSession(ctx context.Context, sessionID string) (HydrateResult, error) {
	if strings.TrimSpace(sessionID) == "" {
		return HydrateResult{}, ErrSessionNotFound
	}
	s.providers.hydrateFlightsMu.Lock()
	if s.providers.hydrateFlights == nil {
		s.providers.hydrateFlights = make(map[string]*hydrateFlight)
	}
	if flight, ok := s.providers.hydrateFlights[sessionID]; ok {
		s.providers.hydrateFlightsMu.Unlock()
		select {
		case <-flight.done:
			if flight.err != nil {
				return HydrateResult{}, flight.err
			}
			return cloneHydrateResult(flight.res), nil
		case <-ctx.Done():
			return HydrateResult{}, ctx.Err()
		}
	}
	flight := &hydrateFlight{done: make(chan struct{})}
	s.providers.hydrateFlights[sessionID] = flight
	s.providers.hydrateFlightsMu.Unlock()

	// Run the shared hydration with a detached bounded context so one caller
	// disconnecting mid-flight cannot abort a shared hydrate for another waiter.
	flightCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	go func() {
		defer cancel()
		res, err := s.hydrateSessionOnce(flightCtx, sessionID, nil)
		if err == nil {
			s.DecorateHydrateResultAttribution(&res)
		}
		flight.res = res
		flight.err = err
		s.providers.hydrateFlightsMu.Lock()
		if s.providers.hydrateFlights[sessionID] == flight {
			delete(s.providers.hydrateFlights, sessionID)
		}
		s.providers.hydrateFlightsMu.Unlock()
		close(flight.done)
	}()

	select {
	case <-flight.done:
		if flight.err != nil {
			return HydrateResult{}, flight.err
		}
		return cloneHydrateResult(flight.res), nil
	case <-ctx.Done():
		return HydrateResult{}, ctx.Err()
	}
}

// HydrateSessionWithKnownTurns hydrates a session while skipping already-known
// settled historical turns. For paginated Codex threads, known turns are pushed
// down into pagination so the server avoids unnecessary thread/items/list RPCs;
// other engines reuse singleflight + in-memory validated history caches and trim
// the wire payload via TrimHydrateResultForKnownTurns.
func (s *Service) HydrateSessionWithKnownTurns(ctx context.Context, sessionID string, known []KnownTurnFingerprint) (HydrateResult, error) {
	return s.HydrateSessionWithKnownTurnsAndOverlays(ctx, sessionID, known, false, nil)
}

// HydrateSessionWithKnownTurnsAndOverlays hydrates sessionID, invokes
// hydrateOverlays on any returned turns before applying known_turns prefix
// trimming, and can bypass paginated provider prefix skipping when an overlay
// store has updates newer than the client's cached overlay versions.
func (s *Service) HydrateSessionWithKnownTurnsAndOverlays(
	ctx context.Context,
	sessionID string,
	known []KnownTurnFingerprint,
	skipPaginatedPrefix bool,
	hydrateOverlays func([]HydrateTurn),
) (HydrateResult, error) {
	if len(known) == 0 {
		res, err := s.HydrateSession(ctx, sessionID)
		if err == nil && hydrateOverlays != nil {
			hydrateOverlays(res.Turns)
		}
		return res, err
	}
	if !skipPaginatedPrefix {
		if sess, _, ok := s.store.FindSession(sessionID); ok &&
			sess.EffectiveEngine() == EngineCodex &&
			len(sess.DistinctProviderEngines()) <= 1 &&
			!sess.IsSideChat() &&
			!s.hasExternalLiveProviderSession(sessionID) &&
			sess.NativeThreadIDForEngine(EngineCodex) != "" &&
			s.ProtocolProfile().UsePaginatedHydration {
			res, err := s.hydrateSessionOnce(ctx, sessionID, known)
			if err != nil {
				return HydrateResult{}, err
			}
			s.DecorateHydrateResultAttribution(&res)
			if hydrateOverlays != nil {
				hydrateOverlays(res.Turns)
			}
			if res.IncrementalPrefixTurns == 0 {
				TrimHydrateResultForKnownTurns(&res, known)
			}
			return res, nil
		}
	}
	res, err := s.HydrateSession(ctx, sessionID)
	if err != nil {
		return HydrateResult{}, err
	}
	if hydrateOverlays != nil {
		hydrateOverlays(res.Turns)
	}
	TrimHydrateResultForKnownTurns(&res, known)
	return res, nil
}

// hydrateWithoutProviderHistory keeps the authoritative Turns field empty for
// older clients. The additive field carries recent durable cards within the
// normal attach budget and does not create provider paging cursors.
func (s *Service) hydrateWithoutProviderHistory(res HydrateResult) HydrateResult {
	res.SupplementalItems = []SupplementalHistoryItem{}
	trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	records := s.loadPersistedSchedulerEvents(res.Session.ID)
	if len(records) == 0 {
		return res
	}
	baseSize, _ := fullHydrateResultSize(&res)
	remaining := hydrateBudgetBytes - baseSize
	for i := len(records) - 1; i >= 0; i-- {
		rec := records[i]
		if rec.Item == nil || (rec.Item.ArtifactCard == nil && rec.Item.ExtensionEvent == nil && rec.Meta.Module != "resource_protection") {
			continue
		}
		entry := SupplementalHistoryItem{TurnID: rec.TurnID, Item: *rec.Item}
		data, err := json.Marshal(entry)
		if err != nil || len(data) > hydrateBudgetBytes-baseSize {
			continue
		}
		if len(data)+1 > remaining {
			break
		}
		remaining -= len(data) + 1
		entry.Item = cloneTurnItem(entry.Item)
		res.SupplementalItems = append(res.SupplementalItems, entry)
	}
	slices.Reverse(res.SupplementalItems)
	return res
}

func (s *Service) hydrateSessionOnce(ctx context.Context, sessionID string, known []KnownTurnFingerprint) (HydrateResult, error) {
	s.FlushSession(sessionID)
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return HydrateResult{}, ErrSessionNotFound
	}
	if len(sess.DistinctProviderEngines()) > 1 {
		return s.hydrateMultiEngineSession(ctx, sess, proj)
	}
	if drv, hasDrv := s.DriverForProfile(sess.UserSelection); hasDrv && drv != nil {
		if hp, ok := drv.(HistoryProvider); ok {
			res, err := hp.HydrateSession(ctx, sess, proj, known)
			if err == nil || !errors.Is(err, ErrUnsupportedCapability) {
				return res, err
			}
		}
	}
	if ns, ok := s.localHistoryNamespaceForSession(sess); ok {
		return s.hydrateLocalSession(ctx, sess, ns)
	}
	sess.PendingCount = s.pendingCountForSession(sessionID)
	res := HydrateResult{
		Session:         sess,
		ActiveTurnID:    s.activeTurn(sessionID),
		PendingRequests: s.PendingRequests(sessionID),
		AnsweredInputs:  s.answeredInputsForSession(sessionID),
		QueuedTurns:     s.QueuedTurns(sessionID),
		TokenUsage:      s.tokenUsageForSession(sessionID),
		Goal:            cloneGoal(sess.Schedulers.Goal),
		LastSeq:         s.SessionLastSeq(sessionID),
	}
	return s.hydrateWithoutProviderHistory(res), nil
}

// Close shuts down the delta batcher, pending requests, binary operations, and shared codex app-server child process cleanly.
func (s *Service) Close() error {
	s.reqs.reqMu.Lock()
	s.reqs.reqClosed = true
	s.reqs.reqMu.Unlock()
	s.checkpointBackgroundWork(true)
	s.closeBinaryManager()
	s.closeAntigravityBinaryManager()
	s.closeAntigravityRuntime()
	s.closeClaudeRuntime()
	s.closeExternalCLIManager()
	s.cancelAllPromptSuggestions()
	s.cancelAllSessionTitleSamples()
	s.codex.proc.mu.Lock()
	if s.closed {
		s.codex.proc.mu.Unlock()
		return nil
	}
	s.closed = true
	proc := s.codex.proc.proc
	unsubs := s.codex.proc.unsubs
	s.codex.proc.proc = nil
	s.codex.proc.needsRecycle = false
	s.codex.proc.forceRecycle = false
	s.codex.proc.unsubs = nil
	s.codex.proc.loadedThreads = make(map[string]bool)
	s.codex.proc.sharedMCPBySession = make(map[sharedMCPThreadKey]sharedMCPAttachment)
	s.codex.proc.sessionMCPTokenBySess = make(map[string]sharedMCPToken)
	s.codex.proc.devInstrBySession = make(map[string]codexDevInstrAttachment)
	s.codex.proc.mu.Unlock()
	if s.resourceMarkers != nil {
		s.agy.rt.spawnMu.Lock()
		if profileDir := s.antigravityProfileRootDir(); profileDir != "" {
			_ = updateAntigravityResourceHook(profileDir, false)
		}
		s.agy.rt.spawnMu.Unlock()
	}
	s.closeAutoArchiveManager()
	s.closeScheduledTasksManager()
	s.clearCachedCodexModels()
	s.resetThreadToolConfigs()

	s.cancelAllPendingRequests("cancelled")

	for _, unsub := range unsubs {
		if unsub != nil {
			unsub()
		}
	}
	s.closeSchedulerRuntime()
	s.batcher.Close()
	if s.drafts != nil {
		_ = s.drafts.Close()
	}
	if closer, ok := s.hooks.worktreeMgr.(interface{ Close() error }); ok && closer != nil {
		_ = closer.Close()
	}
	_ = s.store.Close()
	if s.db != nil {
		_ = s.db.Close()
	}
	if proc != nil {
		return proc.Close()
	}
	return nil
}

func (s *Service) readConfigJSON(key string, out any) bool {
	if s == nil || s.db == nil {
		return false
	}
	_, ok, err := s.db.GetConfigJSON(key, out)
	return err == nil && ok
}

func (s *Service) writeConfigJSON(key string, val any) error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.PutConfigJSON(key, 1, "", s.currentTime().UnixMilli(), val)
}

func (s *Service) deleteConfigKey(key string) {
	if s == nil || s.db == nil {
		return
	}
	_ = s.db.DeleteConfig(key)
}

func (s *Service) currentProc() (*appserver.Process, string, bool) {
	s.codex.proc.mu.Lock()
	defer s.codex.proc.mu.Unlock()
	if s.closed || s.codex.proc.proc == nil {
		return nil, s.codex.proc.codexPath, false
	}
	return s.codex.proc.proc, s.codex.proc.codexPath, true
}
