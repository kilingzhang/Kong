package main

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"math"
	"strings"
	"time"

	"kong/internal/client/agentchat"
	outboxui "kong/internal/ui/chat/outbox"
)

type agentTurnSubmitRequest struct {
	SessionID       string
	ProjectID       string
	BlockID         string
	Prompt          string
	Engine          string
	Model           string
	Effort          string
	SandboxMode     string
	ServiceTier     string
	Attachments     []string
	Media           []agentproto.MediaInput
	Skills          []agentproto.SkillInput
	Mentions        []agentproto.MentionInput
	PrebuiltOpt     *agentRenderItem
	PreserveDraft   bool
	SkipTranslation bool
	OnStart         func(error)
}

type agentCreatedSessionBind struct {
	Session         agentproto.Session
	Index           *agentproto.IndexSnapshot
	AlreadyAttached bool
	LastSeq         uint64
	PrebuiltOpt     *agentRenderItem
	TurnStarted     bool
	StartedTurnID   string
}

type submittedTurnOutcome struct {
	req           agentTurnSubmitRequest
	sid           string
	sv            *agentSessionView
	optID         string
	gen           uint64
	atts          []string
	cleanMedia    []agentproto.MediaInput
	cleanSkills   []agentproto.SkillInput
	cleanMentions []agentproto.MentionInput
	outSession    agentproto.Session
	outTurnID     string
	err           error
}

func (a *app) submitAgentTurn(req agentTurnSubmitRequest) {
	sessionID, blockID, prompt := req.SessionID, req.BlockID, req.Prompt
	trimmed := strings.TrimSpace(prompt)
	providerPrompt := citation.ExpandForProvider(a.canonicalizeSessionReferences(prompt))
	cleanMedia, atts := agentNormalizeMediaAndAttachments(req.Media, req.Attachments)
	cleanSkills := agentchat.CleanSkills(req.Skills)
	cleanMentions := agentchat.PruneMentions(prompt, req.Mentions)
	engine := strings.TrimSpace(req.Engine)
	req.Engine = engine
	if sessionID == "" || (trimmed == "" && len(cleanMedia) == 0 && len(atts) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0) {
		if req.OnStart != nil {
			req.OnStart(context.Canceled)
		}
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sess, ok := a.agentFindSession(sessionID); ok && sess.HasActiveWork() {
		if req.OnStart != nil {
			req.OnStart(context.Canceled)
			return
		}
		a.agentEnqueueTurnWithEngine(agentTurnEnqueueReq{
			blockID: blockID, sessionID: sessionID, prompt: prompt, engine: engine,
			model: req.Model, effort: req.Effort, sandboxMode: req.SandboxMode, serviceTier: req.ServiceTier,
			attachments: atts, media: cleanMedia, skills: cleanSkills, mentions: cleanMentions,
			skipTranslation: req.SkipTranslation,
		})
		return
	}

	sv.clearTurnError()
	sv.hydration.hydrateError = false
	sv.hydration.hydrateAttempt = 0
	sv.interrupted = false
	sv.status = "running"
	optItem := req.PrebuiltOpt
	if optItem == nil {
		optItem = a.newOptimisticAgentUserItem(prompt, trimmed, atts, cleanMedia, cleanSkills, cleanMentions)
	}
	if optItem.ExtensionOverlays != nil && optItem.ExtensionOverlays[translationPluginID] != nil {
		ov := optItem.ExtensionOverlays[translationPluginID]
		a.persistTranslationOverlayAsync(sessionID, "", a.userOverlayContentHash(ov, prompt), *ov)
	} else {
		a.attachAndPersistPendingUserOverlay(sessionID, blockID, prompt, optItem)
	}
	extraCtx := a.consumePendingExtraContext(sessionID, blockID)
	optID := optItem.uiKey
	if optID == "" {
		optID = optItem.ID
	}
	sv.items = append(sv.items, optItem)
	sv.indexRenderItem(optItem)
	sv.contentSeq++

	if pv := a.agent.panes[blockID]; pv != nil {
		pv.creating.pinnedBottom = true
		pv.scrollAnchor.holdScrollFrames = 0
		pv.scroll.Y = math.MaxFloat32
		if !req.PreserveDraft {
			pv.attachments = nil
			pv.media = nil
			pv.selectedSkills = nil
			pv.mentions = nil
			pv.resetComposerTransientState()
		}
	}

	a.setAgentSessionStatus(sessionID, "running", "")
	a.invalidateAllWindows()

	var (
		ctxWindow      string
		alwaysThinking *bool
		ultracode      bool
	)
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
		if pv := a.agent.panes[blockID]; pv != nil {
			ctxWindow, alwaysThinking, ultracode, _ = a.agentResolvePaneClaudeExtras(blk, pv)
		}
	}
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	a.syncAgentAttachments()
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		stageCtx, stageCancel := context.WithTimeout(context.Background(), a.remoteAttachmentStageTimeout(sid, atts, cleanMedia))
		wireAtts, wireMedia, stageErr := a.stageRemoteTurnAttachments(stageCtx, sid, atts, cleanMedia)
		stageCancel()
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		var out agentchat.StartTurnResult
		err := stageErr
		if err == nil {
			runtimeMode := ""
			if req.SandboxMode != "" {
				runtimeMode = agentproto.NormalizeRuntimeMode(req.SandboxMode)
			}
			startReq := agentchat.StartTurnRequest{
				SessionID:       req.SessionID,
				Prompt:          providerPrompt,
				Engine:          req.Engine,
				Model:           req.Model,
				ReasoningEffort: req.Effort,
				RuntimeMode:     runtimeMode,
				ServiceTier:     req.ServiceTier,
				ContextWindow:   ctxWindow,
				AlwaysThinking:  alwaysThinking,
				Ultracode:       ultracode,
				Attachments:     wireAtts,
				Media:           wireMedia,
				Skills:          cleanSkills,
				Mentions:        cleanMentions,
				ExtraContext:    extraCtx,
				SkipTranslation: req.SkipTranslation,
			}
			var sentGen uint64
			out, sentGen, err = a.chatPort().StartTurn(ctx, sid, startReq)
			if sid != localServerID {
				gen = sentGen
			}
		}
		outcome := submittedTurnOutcome{
			req: req, sid: sid, sv: sv, optID: optID, gen: gen,
			atts: atts, cleanMedia: cleanMedia, cleanSkills: cleanSkills, cleanMentions: cleanMentions,
			outSession: out.Session, outTurnID: out.TurnID, err: err,
		}
		a.agentRunMain(func() {
			a.finishSubmittedTurnOnMain(outcome)
		})
	})
}

func (a *app) finishSubmittedTurnOnMain(o submittedTurnOutcome) {
	req, sv := o.req, o.sv
	sessionID, blockID, prompt := req.SessionID, req.BlockID, req.Prompt
	if !a.canApplyAgentRPCResult(o.sid, sessionID, sv, o.gen, o.err) {
		if o.err != nil && !req.PreserveDraft && a.agent.sessions[sessionID] == sv {
			if removeUnacceptedOptimisticAgentItem(sv, o.optID) {
				a.restoreAgentTurnDraftOnError(sessionID, blockID, prompt, o.atts, o.cleanMedia, o.cleanSkills, o.cleanMentions)
			}
		}
		if req.OnStart != nil {
			req.OnStart(context.Canceled)
		}
		return
	}
	if req.OnStart != nil {
		defer req.OnStart(o.err)
	}
	if o.err != nil {
		if agentGoalCommandErrorIsTooLong(o.err) {
			a.finishAgentGoalCommandNotice(sessionID, a.msg().AgentGoalTooLong(), sv)
			a.invalidateAllWindows()
			return
		}
		if agentGoalCommandErrorIsNoGoal(o.err) {
			a.finishAgentGoalCommandNoGoal(sessionID, sv)
			a.invalidateAllWindows()
			return
		}
		if a.outbox().Enabled() && req.OnStart == nil && !isTranslationSendError(o.err) && outboxui.IsRetryableNetErr(o.err) {
			removeUnacceptedOptimisticAgentItem(sv, o.optID)
			sv.clearTurnError()
			sv.status = "idle"
			a.setAgentSessionStatus(sessionID, "idle", "")
			a.outbox().Enqueue(outboxui.EnqueueRequest{
				SessionID: sessionID, BlockID: blockID, Prompt: prompt, Engine: req.Engine,
				Model: req.Model, Effort: req.Effort, SandboxMode: req.SandboxMode, ServiceTier: req.ServiceTier,
				Attachments: o.atts, Media: o.cleanMedia, Skills: o.cleanSkills, Mentions: o.cleanMentions,
				SkipTranslation: req.SkipTranslation,
			})
			return
		}
		if removeUnacceptedOptimisticAgentItem(sv, o.optID) && !req.PreserveDraft {
			a.restoreAgentTurnDraftOnError(sessionID, blockID, prompt, o.atts, o.cleanMedia, o.cleanSkills, o.cleanMentions)
		}
		if msg, isTransErr := translationSendErrorMessage(o.err); isTransErr {
			sv.clearTurnError()
			sv.status = "idle"
			sv.contentSeq++
			a.setAgentSessionStatus(sessionID, "idle", "")
			if !req.PreserveDraft {
				a.recordComposerTranslationSendFailure(blockID, prompt, false, msg)
			}
			a.invalidateAllWindows()
			return
		}
		sv.setTurnError(a.formatAppError(o.err), "", "")
		sv.status = "error"
		sv.contentSeq++
		a.setAgentSessionStatus(sessionID, "error", sv.turnError)
	} else if o.outTurnID != "" {
		if !sv.isTurnSettled(o.outTurnID) {
			sv.activeTurnID = o.outTurnID
		}
		if it := findAgentItemByOptKey(sv, o.optID); it != nil && it.TurnID == "" {
			it.TurnID = o.outTurnID
			sv.indexRenderItem(it)
		}
		if o.outSession.ID != "" {
			a.mutateAgentIndexSession(sessionID, func(s *agentproto.Session) bool {
				s.UserSelection = o.outSession.UserSelection
				s.ProviderThreads = o.outSession.ProviderThreads
				s.ActiveThreadRef = o.outSession.ActiveThreadRef
				return true
			})
			a.reconcilePaneSelectionAfterSessionUpdate(blockID, o.outSession)
		}
	} else {
		a.finishAgentGoalCommand(sessionID, prompt, sv)
	}
	a.invalidateAllWindows()
}

type createSessionTurnPlan struct {
	req               agentTurnSubmitRequest
	sid               string
	gen               uint64
	effEngine         string
	initTitle         string
	providerPrompt    string
	ctxWindow         string
	alwaysThinking    *bool
	ultracode         bool
	atomicInitialTurn bool
	launchStrategy    *agentproto.WorkspaceStrategy
	atts              []string
	cleanMedia        []agentproto.MediaInput
	cleanSkills       []agentproto.SkillInput
	cleanMentions     []agentproto.MentionInput
	clearCreatingPane func() *agentRenderItem
	restoreOnError    func()
}

func (a *app) createAndSubmitAgentTurn(req agentTurnSubmitRequest) {
	projectID, blockID, prompt := req.ProjectID, req.BlockID, req.Prompt
	trimmed := strings.TrimSpace(prompt)
	cleanMedia, atts := agentNormalizeMediaAndAttachments(req.Media, req.Attachments)
	cleanSkills := agentchat.CleanSkills(req.Skills)
	cleanMentions := agentchat.PruneMentions(prompt, req.Mentions)
	if projectID == "" || (trimmed == "" && len(cleanMedia) == 0 && len(atts) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0) {
		return
	}
	var blk *UIBlock
	var pv *agentPaneView
	if blockID != "" {
		blk = a.ensureLayout().Blocks[blockID]
		pv = a.agent.ensurePaneView(blockID)
		if pv.creating.creatingSession {
			return
		}
		if pv.draft == prompt {
			pv.draft = ""
		}
		pv.attachments = nil
		pv.media = nil
		pv.selectedSkills = nil
		pv.mentions = nil
		pv.resetComposerTransientState()
	}
	a.clearPersistedComposerDraftByKey(agentchat.UnboundDraftKey(projectID))
	effEngine := a.effectivePaneEngine(blk, pv)
	delete(a.agent.collapsedProjects, projectID)
	initTitle := derivePromptSessionTitle(trimmed)
	if initTitle == "" {
		initTitle = agentOptimisticMediaLabel("", cleanMedia, atts)
	}

	restoreOnError := func() {
		if blockID != "" {
			if curBlk := a.ensureLayout().Blocks[blockID]; curBlk != nil && curBlk.SessionID == "" {
				a.restoreAgentPaneDraftOnError(blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
				return
			}
		}
		var tmp agentPaneView
		restoreAgentFailedDraft(&tmp, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
		key := agentchat.UnboundDraftKey(projectID)
		if entry, ok := buildPersistedComposerDraftFromPane(key, "", projectID, &tmp, a.composerDraftsNow().UnixMilli()); ok {
			if a.setPersistedComposerDraft(key, entry, true) {
				a.flushComposerDraftsNow()
			}
		}
	}

	var (
		ctxWindow      string
		alwaysThinking *bool
		ultracode      bool
	)
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
		ctxWindow, alwaysThinking, ultracode, _ = a.agentResolvePaneClaudeExtras(blk, pv)
	}
	sid, _ := splitServerEntityID(projectID)

	var prebuiltOpt *agentRenderItem
	if pv != nil {
		prebuiltOpt = a.newOptimisticAgentUserItem(prompt, trimmed, atts, cleanMedia, cleanSkills, cleanMentions)
		if uOv := a.consumePendingUserOverlay("", blockID, prompt); uOv != nil {
			prebuiltOpt.ExtensionOverlays = map[string]*agentproto.TurnItemOverlay{translationPluginID: uOv}
		}
		creatingSV := newAgentSessionView()
		creatingSV.hydration.hydrated = true
		creatingSV.status = "running"
		creatingSV.items = append(creatingSV.items, prebuiltOpt)
		creatingSV.indexRenderItem(prebuiltOpt)
		creatingSV.contentSeq = 1

		pv.creating.creatingSession = true
		pv.creating.creatingProjectID = projectID
		pv.creating.creatingModel = req.Model
		pv.creating.creatingEffort = req.Effort
		pv.creating.creatingSandbox = req.SandboxMode
		pv.creating.creatingOptItem = prebuiltOpt
		pv.creating.creatingSessionView = creatingSV
		pv.creating.pinnedBottom = true
		pv.scrollAnchor.holdScrollFrames = 0
		pv.scroll.Y = math.MaxFloat32
		a.invalidateAllWindows()
	}
	clearCreatingPane := func() *agentRenderItem {
		if pv == nil {
			return prebuiltOpt
		}
		handed := pv.creating.creatingOptItem
		pv.creating.creatingSession = false
		pv.creating.creatingProjectID = ""
		pv.creating.creatingModel = ""
		pv.creating.creatingEffort = ""
		pv.creating.creatingSandbox = ""
		pv.creating.creatingOptItem = nil
		pv.creating.creatingSessionView = nil
		return handed
	}
	pendingOrch := ""
	var launchStrategy *agentproto.WorkspaceStrategy
	if pv != nil {
		pendingOrch = pv.pendingOrchestrationID
		st := pv.effectiveWorktreeStrategy(a.resolvedWorktreeSettingsForProject(projectID))
		if st.Type != "" && st.Type != agentproto.WorkspaceStrategyLocal {
			launchStrategy = &st
		}
	}
	a.ensureServerReadyForAction(sid)
	plan := createSessionTurnPlan{
		req: req, sid: sid, gen: a.serverGenFor(sid), effEngine: effEngine, initTitle: initTitle,
		providerPrompt: citation.ExpandForProvider(a.canonicalizeSessionReferences(prompt)),
		ctxWindow:      ctxWindow, alwaysThinking: alwaysThinking, ultracode: ultracode,
		atomicInitialTurn: pendingOrch != orchestrationIDOrchestrator, launchStrategy: launchStrategy,
		atts: atts, cleanMedia: cleanMedia, cleanSkills: cleanSkills, cleanMentions: cleanMentions,
		clearCreatingPane: clearCreatingPane, restoreOnError: restoreOnError,
	}
	a.runAgentRPC(func() {
		a.runCreateSessionAndTurnRPC(plan)
	})
}

func (a *app) runCreateSessionAndTurnRPC(plan createSessionTurnPlan) {
	req := plan.req
	var wireAtts []string
	var wireMedia []agentproto.MediaInput
	var stageErr error
	if plan.atomicInitialTurn {
		stageCtx, stageCancel := context.WithTimeout(context.Background(), a.remoteAttachmentStageTimeout(plan.sid, plan.atts, plan.cleanMedia))
		wireAtts, wireMedia, stageErr = a.stageRemoteTurnAttachments(stageCtx, plan.sid, plan.atts, plan.cleanMedia)
		stageCancel()
	}
	rpcTimeout := 10 * time.Second
	if plan.atomicInitialTurn {
		rpcTimeout = 35 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	var out struct {
		Session       agentproto.Session                `json:"session"`
		Index         *agentproto.IndexSnapshot         `json:"index,omitempty"`
		Attached      bool                              `json:"attached"`
		LastSeq       uint64                            `json:"last_seq"`
		TurnStarted   bool                              `json:"turn_started"`
		TurnID        string                            `json:"turn_id"`
		SetupSnapshot *agentproto.WorktreeSetupSnapshot `json:"setup_snapshot"`
	}
	err := stageErr
	gen := plan.gen
	if err == nil {
		params := map[string]any{"project_id": req.ProjectID, "attach": true}
		if plan.launchStrategy != nil {
			params["workspace_strategy"] = plan.launchStrategy
		}
		if plan.effEngine != "" && plan.effEngine != agentproto.EngineCodex {
			params["engine"] = plan.effEngine
		}
		if plan.initTitle != "" {
			params["title"] = plan.initTitle
			params["auto_title"] = true
		}
		applyCreateTurnSelectionFields(params, req, plan.ctxWindow, plan.alwaysThinking, plan.ultracode)
		if plan.atomicInitialTurn {
			extraCtx := a.consumePendingExtraContext("", req.BlockID)
			initialTurn := map[string]any{
				"prompt":           plan.providerPrompt,
				"model":            req.Model,
				"reasoning_effort": req.Effort,
			}
			applyCreateTurnSelectionFields(initialTurn, req, plan.ctxWindow, plan.alwaysThinking, plan.ultracode)
			if len(wireAtts) > 0 {
				initialTurn["attachments"] = wireAtts
			}
			if len(wireMedia) > 0 {
				initialTurn["media"] = wireMedia
			}
			if len(plan.cleanSkills) > 0 {
				initialTurn["skills"] = plan.cleanSkills
			}
			if len(plan.cleanMentions) > 0 {
				initialTurn["mentions"] = plan.cleanMentions
			}
			if extraCtx != "" {
				initialTurn["extra_context"] = extraCtx
			}
			if req.SkipTranslation {
				initialTurn["skip_translation"] = true
			}
			params["initial_turn"] = initialTurn
		}
		var sentGen uint64
		_, sentGen, err = a.callAgentRPCWithGeneration(ctx, plan.sid, "agent.session.create", params, &out)
		if plan.sid != localServerID {
			gen = sentGen
		}
	}
	a.agentRunMain(func() {
		if !a.canApplyAgentCreateResult(plan.sid, gen, err) {
			_ = plan.clearCreatingPane()
			if err != nil {
				plan.restoreOnError()
				a.invalidateAllWindows()
			}
			return
		}
		handedOpt := plan.clearCreatingPane()
		if err != nil {
			plan.restoreOnError()
			if msg, isTransErr := translationSendErrorMessage(err); isTransErr {
				a.recordComposerTranslationSendFailure(req.BlockID, req.Prompt, false, msg)
			} else {
				a.agent.providerStat.daemonErr = a.formatAppError(err)
			}
			a.invalidateAllWindows()
			return
		}
		a.agent.providerStat.daemonErr = ""
		if out.SetupSnapshot != nil && out.Session.ID != "" {
			a.setAgentWorktreeSetupSnapshot(out.Session.ID, out.SetupSnapshot)
		}
		if out.Session.WorktreePath != "" {
			a.recordLastWorktreeForProject(req.ProjectID, out.Session.WorktreePath, out.Session.Branch)
		}
		turnStarted := out.TurnStarted || (plan.atomicInitialTurn && plan.launchStrategy != nil && plan.launchStrategy.Type == agentproto.WorkspaceStrategyWorktree)
		bindReq := req
		bindReq.Attachments = plan.atts
		bindReq.Media = plan.cleanMedia
		bindReq.Skills = plan.cleanSkills
		bindReq.Mentions = plan.cleanMentions
		a.bindCreatedAgentSession(bindReq, agentCreatedSessionBind{
			Session: out.Session, Index: out.Index, AlreadyAttached: out.Attached,
			LastSeq: out.LastSeq, PrebuiltOpt: handedOpt, TurnStarted: turnStarted, StartedTurnID: out.TurnID,
		})
	})
}

func applyCreateTurnSelectionFields(dst map[string]any, req agentTurnSubmitRequest, ctxWindow string, alwaysThinking *bool, ultracode bool) {
	if req.Model != "" {
		dst["model"] = req.Model
	}
	if req.Effort != "" {
		dst["reasoning_effort"] = req.Effort
	}
	if req.SandboxMode != "" {
		dst["runtime_mode"] = agentproto.NormalizeRuntimeMode(req.SandboxMode)
	}
	if req.ServiceTier != "" {
		dst["service_tier"] = req.ServiceTier
	}
	if ctxWindow != "" {
		dst["context_window"] = ctxWindow
	}
	if alwaysThinking != nil {
		dst["always_thinking"] = *alwaysThinking
	}
	if ultracode {
		dst["ultracode"] = true
	}
}

func (a *app) agentSteerTurnWithOptions(req agentTurnEnqueueReq) {
	blockID, sessionID, prompt, model, effort, sandboxMode, serviceTier, attachments, media, skills, mentions :=
		req.blockID, req.sessionID, req.prompt, req.model, req.effort, req.sandboxMode, req.serviceTier, req.attachments, req.media, req.skills, req.mentions
	trimmed := strings.TrimSpace(prompt)
	providerPrompt := citation.ExpandForProvider(a.canonicalizeSessionReferences(prompt))
	cleanMedia, atts := agentNormalizeMediaAndAttachments(media, attachments)
	cleanSkills := agentchat.CleanSkills(skills)
	cleanMentions := agentchat.PruneMentions(prompt, mentions)
	if sessionID == "" || (trimmed == "" && len(cleanMedia) == 0 && len(atts) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0) {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)

	var steerEngine string
	var steerCtxWin string
	var steerAlwaysThink *bool
	var steerUltra bool
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
		if pv := a.agent.panes[blockID]; pv != nil {
			steerEngine = a.effectivePaneEngine(blk, pv)
			steerCtxWin, steerAlwaysThink, steerUltra, _ = a.agentResolvePaneClaudeExtras(blk, pv)
		}
	}
	sess, hasSess := a.agentFindSession(sessionID)
	isCrossEngine := strings.TrimSpace(steerEngine) != "" && hasSess &&
		agentproto.NormalizeEngine(steerEngine) != sess.EffectiveEngine()

	optText := prompt
	if trimmed == "" {
		if label := agentOptimisticMediaLabel(trimmed, cleanMedia, atts); label != "" {
			optText = label
		}
	}

	a.agent.localOptimistic++
	optID := fmt.Sprintf("optimistic-steer-%d", a.agent.localOptimistic)
	sv.clearTurnError()
	optTurnID := sv.activeTurnID
	optPhase := "steer"
	if isCrossEngine {
		optTurnID = ""
		optPhase = ""
	}
	optItem := &agentRenderItem{
		ID:          optID,
		uiKey:       optID,
		TurnID:      optTurnID,
		Kind:        "user",
		Phase:       optPhase,
		Text:        optText,
		Status:      "completed",
		Completed:   true,
		SentAtMs:    time.Now().UnixMilli(),
		Attachments: cloneAgentStrings(atts),
		Media:       cloneAgentMedia(cleanMedia),
		Skills:      cloneAgentSkills(cleanSkills),
		Mentions:    cloneAgentMentions(cleanMentions),
		optimistic:  true,
	}
	a.attachAndPersistPendingUserOverlay(sessionID, blockID, prompt, optItem)
	steerExtraCtx := a.consumePendingExtraContext(sessionID, blockID)
	sv.items = append(sv.items, optItem)
	sv.indexRenderItem(optItem)
	sv.contentSeq++

	if pv := a.agent.panes[blockID]; pv != nil {
		pv.draft = ""
		pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
		pv.attachments = nil
		pv.media = nil
		pv.selectedSkills = nil
		pv.mentions = nil
		pv.resetComposerTransientState()
		pv.creating.pinnedBottom = true
		pv.scrollAnchor.holdScrollFrames = 0
		pv.scroll.Y = math.MaxFloat32
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
			a.clearPersistedComposerDraftForPane(blk, pv)
		} else {
			a.clearPersistedComposerDraftByKey(agentchat.SessionDraftKey(sessionID))
		}
	} else {
		a.clearPersistedComposerDraftByKey(agentchat.SessionDraftKey(sessionID))
	}
	a.invalidateAllWindows()

	opts := agentproto.StartTurnOptions{
		SessionID:       sessionID,
		Prompt:          providerPrompt,
		Engine:          steerEngine,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     sandboxMode,
		ServiceTier:     serviceTier,
		ContextWindow:   steerCtxWin,
		AlwaysThinking:  steerAlwaysThink,
		Ultracode:       steerUltra,
		ExtraContext:    steerExtraCtx,
		Attachments:     atts,
		Media:           cleanMedia,
		Skills:          cleanSkills,
		Mentions:        cleanMentions,
		SkipTranslation: req.skipTranslation,
	}

	sid, _ := splitServerEntityID(sessionID)
	a.syncAgentAttachments()
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		stageCtx, stageCancel := context.WithTimeout(context.Background(), a.remoteAttachmentStageTimeout(sid, atts, cleanMedia))
		wireAtts, wireMedia, stageErr := a.stageRemoteTurnAttachments(stageCtx, sid, atts, cleanMedia)
		stageCancel()
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		var out agentchat.SteerTurnResult
		err := stageErr
		if err == nil {
			wireOpts := opts
			wireOpts.Attachments = wireAtts
			wireOpts.Media = wireMedia
			var sentGen uint64
			out, sentGen, err = a.chatPort().SteerTurn(ctx, sid, wireOpts)
			if sid != localServerID {
				gen = sentGen
			}
		}
		a.agentRunMain(func() {
			if !a.canApplyAgentRPCResult(sid, sessionID, sv, gen, err) {
				if err != nil && a.agent.sessions[sessionID] == sv {
					if removeUnacceptedOptimisticAgentItem(sv, optID) {
						a.restoreAgentTurnDraftOnError(sessionID, blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
					}
				}
				return
			}
			if err != nil {
				if removeUnacceptedOptimisticAgentItem(sv, optID) {
					a.restoreAgentTurnDraftOnError(sessionID, blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
				}
				a.recordFollowUpSendError(sv, blockID, prompt, true, err)
			} else {
				if out.Session.Status != "" {
					sv.status = out.Session.Status
					a.setAgentSessionStatus(sessionID, out.Session.Status, out.Session.LastError)
				}
				steered := true
				if out.Steered != nil {
					steered = *out.Steered
				}
				sv.reconcileSteerItem(optID, out.TurnID, steered)
			}
			a.invalidateAllWindows()
		})
	})
}

func (sv *agentSessionView) reconcileSteerItem(optID, turnID string, steered bool) {
	if sv == nil {
		return
	}
	if turnID != "" && !sv.isTurnSettled(turnID) {
		sv.activeTurnID = turnID
	}
	it := findAgentItemByOptKey(sv, optID)
	if it == nil {
		return
	}
	oldTurnID := it.TurnID
	if !steered && it.Phase == "steer" {
		it.Phase = ""
		sv.contentSeq++
	}
	if turnID != "" && it.TurnID != turnID {
		sv.unindexRenderItemID(oldTurnID, it.ID)
		it.TurnID = turnID
		sv.indexRenderItem(it)
		sv.contentSeq++
	}
}

func (a *app) agentRespondRequest(sessionID, requestID string, decision agentproto.RequestDecision) {
	if sessionID == "" || requestID == "" {
		return
	}
	if a.agent.reqInFlight == nil {
		a.agent.reqInFlight = make(map[string]bool)
	}
	if a.agent.reqInFlight[requestID] {
		return
	}
	wl := a.ensureLayout()
	for blockID, pv := range a.agent.panes {
		if pv == nil {
			continue
		}
		if pv.reqDeck.reqActiveID == requestID && pv.reqDeck.reqSubmitting {
			return
		}
		if blk := wl.Blocks[blockID]; blk != nil && blk.SessionID == sessionID && (pv.reqDeck.reqActiveID == "" || pv.reqDeck.reqActiveID == requestID) {
			pv.reqDeck.reqSubmitting = true
		}
		if pv.reqDeck.reqActiveID == requestID {
			pv.reqDeck.reqSubmitting = true
		}
	}
	a.agent.reqInFlight[requestID] = true
	a.invalidateAllWindows()

	sv := a.agent.ensureSessionView(sessionID)
	finish := func(err error) {
		delete(a.agent.reqInFlight, requestID)
		curLayout := a.ensureLayout()
		for blockID, pv := range a.agent.panes {
			if pv == nil {
				continue
			}
			blk := curLayout.Blocks[blockID]
			if pv.reqDeck.reqActiveID == requestID || (blk != nil && blk.SessionID == sessionID) {
				pv.reqDeck.reqSubmitting = false
			}
		}
		if err == nil || errors.Is(err, agentproto.ErrRequestNotFound) {
			a.applyAgentRequestResolved(sv, agentproto.SessionEvent{
				SessionID: sessionID,
				RequestID: requestID,
			})
		} else {
			sv.setTurnError(err.Error(), "", "")
			sv.contentSeq++
			a.showAgentActionFailure(sessionID, err.Error())
		}
		a.invalidateAllWindows()
	}

	sid, _ := splitServerEntityID(sessionID)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := a.chatPort().RespondRequest(ctx, sid, sessionID, requestID, decision)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			finish(err)
		})
	})
}

func (a *app) agentSearchFilesAsync(blockID, projectID, query string) {
	if blockID == "" || projectID == "" {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	pv.triggerUI.fileSearchSeq++
	seq := pv.triggerUI.fileSearchSeq
	pv.triggerUI.fileSearchLoading = true
	a.invalidateAllWindows()

	applyResult := func(hits []agentproto.FuzzyFileHit, err error) {
		curPV := a.agent.panes[blockID]
		if curPV == nil || curPV.triggerUI.fileSearchSeq != seq {
			return
		}
		curPV.triggerUI.fileSearchLoading = false
		if err != nil {
			curPV.triggerUI.fileHits = nil
		} else {
			curPV.triggerUI.fileHits = append([]agentproto.FuzzyFileHit(nil), hits...)
		}
		a.invalidateAllWindows()
	}

	sid, _ := splitServerEntityID(projectID)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Hits []agentproto.FuzzyFileHit `json:"hits"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.files.search", map[string]any{
			"project_id": projectID,
			"query":      query,
			"limit":      20,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			applyResult(out.Hits, err)
		})
	})
}

// invalidateAgentSkillsForServer clears cached project skills for serverID and
// bumps the server's skills generation so in-flight RPC responses from before
// an extension profile/enable/uninstall change cannot repopulate stale skills.
func (a *app) invalidateAgentSkillsForServer(serverID string) {
	if a == nil {
		return
	}
	targetSID := normalizeServerID(serverID)
	if a.agent.statCaches.skillsCacheGen == nil {
		a.agent.statCaches.skillsCacheGen = make(map[string]uint64)
	}
	a.agent.statCaches.skillsCacheGen[targetSID]++
	for pid := range a.agent.statCaches.skillsByProject {
		if sid, _ := splitServerEntityID(pid); sid == targetSID {
			delete(a.agent.statCaches.skillsByProject, pid)
		}
	}
	for pid := range a.agent.statCaches.skillsLoading {
		if sid, _ := splitServerEntityID(pid); sid == targetSID {
			delete(a.agent.statCaches.skillsLoading, pid)
		}
	}
}

func (a *app) agentEnsureSkillsLoadedForEngine(projectID, engine string, force bool) []agentproto.SkillMeta {
	if projectID == "" {
		return nil
	}
	if a.agent.statCaches.skillsByProject == nil {
		a.agent.statCaches.skillsByProject = make(map[string][]agentproto.SkillMeta)
	}
	if a.agent.statCaches.skillsLoading == nil {
		a.agent.statCaches.skillsLoading = make(map[string]bool)
	}
	if a.agent.statCaches.skillsCacheGen == nil {
		a.agent.statCaches.skillsCacheGen = make(map[string]uint64)
	}
	normEngine := strings.TrimSpace(engine)
	if normEngine != "" {
		normEngine = agentproto.NormalizeEngine(normEngine)
	}
	cacheKey := projectID
	if normEngine != "" {
		cacheKey = projectID + "\x00" + normEngine
	}
	cached, ok := a.agent.statCaches.skillsByProject[cacheKey]
	if ok && !force {
		return cached
	}
	// Fall back to project-level union cache (e.g. seeded in tests) while engine-specific RPC loads.
	if !ok && normEngine != "" {
		if baseCached, baseOK := a.agent.statCaches.skillsByProject[projectID]; baseOK && !force {
			cached = baseCached
		}
	}
	if a.agent.statCaches.skillsLoading[cacheKey] {
		return cached
	}
	a.agent.statCaches.skillsLoading[cacheKey] = true

	sid, _ := splitServerEntityID(projectID)
	skillsGen := a.agent.statCaches.skillsCacheGen[sid]
	applyResult := func(skills []agentproto.SkillMeta, err error) {
		if a.agent.statCaches.skillsCacheGen[sid] != skillsGen {
			return
		}
		delete(a.agent.statCaches.skillsLoading, cacheKey)
		if err == nil {
			if skills == nil {
				skills = []agentproto.SkillMeta{}
			}
			a.agent.statCaches.skillsByProject[cacheKey] = append([]agentproto.SkillMeta(nil), skills...)
		}
		a.invalidateAllWindows()
	}

	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out struct {
			Skills []agentproto.SkillMeta `json:"skills"`
		}
		reqPayload := map[string]any{
			"project_id":   projectID,
			"force_reload": force,
		}
		if normEngine != "" {
			reqPayload["engine"] = normEngine
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.skills.list", reqPayload, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			applyResult(out.Skills, err)
		})
	})
	if got, gotOK := a.agent.statCaches.skillsByProject[cacheKey]; gotOK {
		return got
	}
	return cached
}
