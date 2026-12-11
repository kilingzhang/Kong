package chat

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"math"
	"strings"
	"time"

	"kong/internal/client/agentchat"
	outboxui "kong/internal/ui/chat/outbox"
	translationui "kong/internal/ui/chat/translation"
)

type AgentTurnSubmitRequest = agentchat.TurnSubmitRequest
type AgentCreatedSessionBind = agentchat.CreatedSessionBind

type SubmittedTurnOutcome struct {
	Req           AgentTurnSubmitRequest
	Sid           string
	Sv            *SessionView
	optID         string
	Gen           uint64
	atts          []string
	cleanMedia    []agentproto.MediaInput
	cleanSkills   []agentproto.SkillInput
	cleanMentions []agentproto.MentionInput
	outSession    agentproto.Session
	OutTurnID     string
	Queued        *agentproto.QueuedTurn
	QueuedTurns   []agentproto.QueuedTurn
	Err           error
}

func (a *Controller) SubmitAgentTurn(req AgentTurnSubmitRequest) {
	sessionID, blockID, prompt := req.SessionID, req.BlockID, req.Prompt
	if sessionID != "" {
		sel := a.AgentResolveTurnSelection(sessionID, blockID, req.Engine, req.Model, req.Effort, req.SandboxMode, req.ServiceTier)
		req.Engine = sel.Engine
		req.Model = sel.Model
		req.Effort = sel.Effort
		req.SandboxMode = sel.SandboxMode
		req.ServiceTier = sel.ServiceTier
	}
	trimmed := strings.TrimSpace(prompt)
	providerPrompt := citation.ExpandForProvider(a.CanonicalizeSessionReferences(prompt))
	cleanMedia, atts := AgentCombinePromptAndExplicitMedia(prompt, req.Media, req.Attachments)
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
	if strings.TrimSpace(req.ClientMessageID) == "" {
		req.ClientMessageID = agentproto.NewClientMessageID()
	}
	sv := a.State.EnsureSessionView(sessionID)
	if sess, ok := a.AgentFindSession(sessionID); ok && sess.HasActiveWork() {
		if req.OnStart != nil {
			req.OnStart(context.Canceled)
			return
		}
		a.agentEnqueueTurnWithEngine(AgentTurnEnqueueReq{
			BlockID: blockID, SessionID: sessionID, Prompt: prompt, Engine: engine,
			Model: req.Model, Effort: req.Effort, sandboxMode: req.SandboxMode, ServiceTier: req.ServiceTier,
			Attachments: atts, Media: cleanMedia, Skills: cleanSkills, Mentions: cleanMentions,
			clientMessageID: req.ClientMessageID, skipTranslation: req.SkipTranslation,
		})
		return
	}

	sv.ClearTurnError()
	sv.Hydration.HydrateError = false
	sv.Interrupted = false
	sv.Status = "running"
	optItem := req.PrebuiltOpt
	if optItem == nil {
		optItem = a.NewOptimisticAgentUserItem(prompt, trimmed, atts, cleanMedia, cleanSkills, cleanMentions)
	}
	optID := optItem.UIKey
	if optID == "" {
		optID = optItem.ID
	}
	sv.Items = append(sv.Items, optItem)
	sv.IndexRenderItem(optItem)
	sv.ContentSeq++

	if pv := a.State.Panes[blockID]; pv != nil {
		a.armChatPanePinTop(blockID, sessionID, optID)
		if !req.PreserveDraft {
			pv.Attachments = nil
			pv.Media = nil
			pv.SelectedSkills = nil
			pv.Mentions = nil
			pv.ResetComposerTransientState()
		}
	}

	a.SetAgentSessionStatus(sessionID, "running", "")
	a.Host.InvalidateAllWindows()

	var (
		ctxWindow      string
		alwaysThinking *bool
		ultracode      bool
	)
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
		if pv := a.State.Panes[blockID]; pv != nil {
			ctxWindow, alwaysThinking, ultracode, _ = a.agentResolvePaneClaudeExtras(blk, pv)
		}
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	a.SyncAgentAttachments()
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		stageCtx, stageCancel := context.WithTimeout(context.Background(), a.gwMgr.RemoteAttachmentStageTimeout(sid, atts, cleanMedia))
		wirePrompt, wireAtts, wireMedia, stageErr := a.gwMgr.StageRemoteTurnAttachments(stageCtx, sid, providerPrompt, atts, cleanMedia)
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
				Prompt:          wirePrompt,
				ClientMessageID: req.ClientMessageID,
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
				SkipTranslation: req.SkipTranslation,
			}
			var sentGen uint64
			out, sentGen, err = a.chatPort().StartTurn(ctx, sid, startReq)
			if sid != gateway.LocalServerID {
				gen = sentGen
			}
		}
		outcome := SubmittedTurnOutcome{
			Req: req, Sid: sid, Sv: sv, optID: optID, Gen: gen,
			atts: atts, cleanMedia: cleanMedia, cleanSkills: cleanSkills, cleanMentions: cleanMentions,
			outSession: out.Session, OutTurnID: out.TurnID, Err: err,
			Queued: out.Queued, QueuedTurns: out.QueuedTurns,
		}
		a.AgentRunMain(func() {
			a.FinishSubmittedTurnOnMain(outcome)
		})
	})
}

func (a *Controller) FinishSubmittedTurnOnMain(o SubmittedTurnOutcome) {
	req, sv := o.Req, o.Sv
	sessionID, blockID, prompt := req.SessionID, req.BlockID, req.Prompt
	if !a.Host.CanApplyAgentRPCResult(o.Sid, sessionID, sv, o.Gen, o.Err) {
		if o.Err != nil && !req.PreserveDraft && a.State.Sessions[sessionID] == sv {
			if removeUnacceptedOptimisticAgentItem(sv, o.optID) {
				a.RestoreAgentTurnDraftOnError(sessionID, blockID, prompt, o.atts, o.cleanMedia, o.cleanSkills, o.cleanMentions)
			}
		}
		if req.OnStart != nil {
			req.OnStart(context.Canceled)
		}
		return
	}
	if req.OnStart != nil {
		defer req.OnStart(o.Err)
	}
	if o.Err != nil {
		if agentGoalCommandErrorIsTooLong(o.Err) {
			a.finishAgentGoalCommandNotice(sessionID, a.Host.Msg().AgentGoalTooLong(), sv)
			a.Host.InvalidateAllWindows()
			return
		}
		if agentGoalCommandErrorIsNoGoal(o.Err) {
			a.finishAgentGoalCommandNoGoal(sessionID, sv)
			a.Host.InvalidateAllWindows()
			return
		}
		if a.Host.Outbox().Enabled() && req.OnStart == nil && !translationui.IsSendError(o.Err) && outboxui.IsRetryableNetErr(o.Err) {
			removeUnacceptedOptimisticAgentItem(sv, o.optID)
			sv.ClearTurnError()
			sv.Status = "idle"
			a.SetAgentSessionStatus(sessionID, "idle", "")
			entry := a.Host.Outbox().Enqueue(outboxui.EnqueueRequest{
				SessionID: sessionID, BlockID: blockID, Prompt: prompt, ClientMessageID: req.ClientMessageID, Engine: req.Engine,
				Model: req.Model, Effort: req.Effort, SandboxMode: req.SandboxMode, ServiceTier: req.ServiceTier,
				Attachments: o.atts, Media: o.cleanMedia, Skills: o.cleanSkills, Mentions: o.cleanMentions,
				SkipTranslation: req.SkipTranslation,
			})
			a.armChatPanePinTop(blockID, sessionID, "outbox-"+entry.ID)
			return
		}
		if removeUnacceptedOptimisticAgentItem(sv, o.optID) && !req.PreserveDraft {
			a.RestoreAgentTurnDraftOnError(sessionID, blockID, prompt, o.atts, o.cleanMedia, o.cleanSkills, o.cleanMentions)
		}
		if msg, isTransErr := translationui.SendErrorMessage(o.Err); isTransErr {
			sv.ClearTurnError()
			sv.Status = "idle"
			sv.ContentSeq++
			a.SetAgentSessionStatus(sessionID, "idle", "")
			if !req.PreserveDraft {
				a.Host.RecordComposerTranslationSendFailure(blockID, prompt, false, msg)
			}
			a.Host.InvalidateAllWindows()
			return
		}
		sv.SetTurnError(a.gwMgr.FormatAppError(o.Err), "", "")
		sv.Status = "error"
		sv.ContentSeq++
		a.SetAgentSessionStatus(sessionID, "error", sv.TurnError)
	} else if o.Queued != nil || (o.OutTurnID == "" && len(o.QueuedTurns) > 0) {
		removeUnacceptedOptimisticAgentItem(sv, o.optID)
		queued := o.QueuedTurns
		if len(queued) == 0 && o.Queued != nil {
			queued = []agentproto.QueuedTurn{*o.Queued}
		}
		sv.Sched.QueuedTurns = agentchat.MergeServerQueuedTurns(sv.Sched.QueuedTurns, queued)
		sv.Status = "running"
		sv.ContentSeq++
		a.SetAgentSessionStatus(sessionID, "running", "")
		if o.outSession.ID != "" {
			a.mutateAgentIndexSession(sessionID, func(s *agentproto.Session) bool {
				s.UserSelection = o.outSession.UserSelection
				s.ProviderThreads = o.outSession.ProviderThreads
				s.ActiveThreadRef = o.outSession.ActiveThreadRef
				return true
			})
			a.reconcilePaneSelectionAfterSessionUpdate(blockID, o.outSession)
		}
	} else if o.OutTurnID != "" {
		if !sv.isTurnSettled(o.OutTurnID) {
			sv.ActiveTurnID = o.OutTurnID
		}
		if it := findAgentItemByOptKey(sv, o.optID); it != nil && it.TurnID == "" {
			it.TurnID = o.OutTurnID
			sv.IndexRenderItem(it)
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
	a.Host.InvalidateAllWindows()
}

type createSessionTurnPlan struct {
	deviceRequirements  *kongproto.DeviceRequirements
	targetServerID      string
	workspaceAttachMode string
	req                 AgentTurnSubmitRequest
	sid                 string
	gen                 uint64
	createConnEpoch     uint64
	effEngine           string
	initTitle           string
	providerPrompt      string
	ctxWindow           string
	AlwaysThinking      *bool
	Ultracode           bool
	atomicInitialTurn   bool
	launchStrategy      *agentproto.WorkspaceStrategy
	atts                []string
	cleanMedia          []agentproto.MediaInput
	cleanSkills         []agentproto.SkillInput
	cleanMentions       []agentproto.MentionInput
	clearCreatingPane   func() *AgentRenderItem
	restoreOnError      func()
}

func (a *Controller) CreateAndSubmitAgentTurn(req AgentTurnSubmitRequest) {
	projectID, blockID, prompt := req.ProjectID, req.BlockID, req.Prompt
	trimmed := strings.TrimSpace(prompt)
	cleanMedia, atts := AgentCombinePromptAndExplicitMedia(prompt, req.Media, req.Attachments)
	cleanSkills := agentchat.CleanSkills(req.Skills)
	cleanMentions := agentchat.PruneMentions(prompt, req.Mentions)
	if projectID == "" || (trimmed == "" && len(cleanMedia) == 0 && len(atts) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0) {
		return
	}
	if blockID != "" {
		sel := a.AgentResolveTurnSelection("", blockID, req.Engine, req.Model, req.Effort, req.SandboxMode, req.ServiceTier)
		req.Engine = sel.Engine
		req.Model = sel.Model
		req.Effort = sel.Effort
		req.SandboxMode = sel.SandboxMode
		req.ServiceTier = sel.ServiceTier
	}
	var blk *kit.UIBlock
	var pv *PaneView
	if blockID != "" {
		blk = a.Host.EnsureLayout().Blocks[blockID]
		pv = a.State.EnsurePaneView(blockID)
		if pv.Creating.CreatingSession {
			return
		}
		if pv.Draft == prompt {
			pv.Draft = ""
		}
		pv.Attachments = nil
		pv.Media = nil
		pv.SelectedSkills = nil
		pv.Mentions = nil
		pv.ResetComposerTransientState()
	}
	a.clearPersistedComposerDraftByKey(agentchat.UnboundDraftKey(projectID))
	effEngine := strings.TrimSpace(req.Engine)
	if effEngine == "" {
		effEngine = a.effectivePaneEngine(blk, pv)
	}
	delete(a.State.CollapsedProjects, projectID)
	initTitle := derivePromptSessionTitle(a.agentPromptTitleText(trimmed, projectID, effEngine))
	if initTitle == "" {
		initTitle = AgentOptimisticMediaLabel("", cleanMedia, atts)
	}

	restoreOnError := func() {
		if blockID != "" {
			if curBlk := a.Host.EnsureLayout().Blocks[blockID]; curBlk != nil && curBlk.SessionID == "" {
				a.restoreAgentPaneDraftOnError(blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
				return
			}
		}
		var tmp PaneView
		RestoreAgentFailedDraft(&tmp, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
		key := agentchat.UnboundDraftKey(projectID)
		if entry, ok := buildPersistedComposerDraftFromPane(key, "", projectID, &tmp, a.composerDraftsNow().UnixMilli()); ok {
			if a.SetPersistedComposerDraft(key, entry, true) {
				a.FlushComposerDraftsNow()
			}
		}
	}

	var (
		ctxWindow      string
		alwaysThinking *bool
		ultracode      bool
	)
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
		ctxWindow, alwaysThinking, ultracode, _ = a.agentResolvePaneClaudeExtras(blk, pv)
	}
	sid, _ := kit.SplitServerEntityID(projectID)

	var prebuiltOpt *AgentRenderItem
	if pv != nil {
		prebuiltOpt = a.NewOptimisticAgentUserItem(prompt, trimmed, atts, cleanMedia, cleanSkills, cleanMentions)
		creatingSV := NewAgentSessionView()
		creatingSV.Hydration.Hydrated = true
		creatingSV.Status = "running"
		creatingSV.Items = append(creatingSV.Items, prebuiltOpt)
		creatingSV.IndexRenderItem(prebuiltOpt)
		creatingSV.ContentSeq = 1

		pv.Creating.CreatingSession = true
		pv.Creating.CreatingProjectID = projectID
		pv.Creating.CreatingModel = req.Model
		pv.Creating.CreatingEffort = req.Effort
		pv.Creating.CreatingSandbox = req.SandboxMode
		pv.Creating.CreatingOptItem = prebuiltOpt
		pv.Creating.CreatingSessionView = creatingSV
		a.armChatPanePinTop(blockID, "", agentchat.ItemKey(prebuiltOpt))
		a.Host.InvalidateAllWindows()
	}
	clearCreatingPane := func() *AgentRenderItem {
		if pv == nil {
			return prebuiltOpt
		}
		handed := pv.Creating.CreatingOptItem
		pv.Creating.CreatingSession = false
		pv.Creating.CreatingProjectID = ""
		pv.Creating.CreatingModel = ""
		pv.Creating.CreatingEffort = ""
		pv.Creating.CreatingSandbox = ""
		pv.Creating.CreatingOptItem = nil
		pv.Creating.CreatingSessionView = nil
		return handed
	}
	pendingOrch := ""
	var launchStrategy *agentproto.WorkspaceStrategy
	if pv != nil {
		pendingOrch = pv.PendingOrchestrationID
		st := pv.WtPicker.EffectiveStrategy(a.Host.WorktreeUI().ResolvedSettingsForProject(projectID))
		if st.Type != "" && st.Type != agentproto.WorkspaceStrategyLocal {
			launchStrategy = &st
		}
	}
	a.gwMgr.EnsureServerReadyForAction(sid)
	plan := createSessionTurnPlan{
		req: req, sid: sid, gen: a.gwMgr.ServerGenFor(sid), effEngine: effEngine, initTitle: initTitle,
		providerPrompt: citation.ExpandForProvider(a.CanonicalizeSessionReferences(prompt)),
		ctxWindow:      ctxWindow, AlwaysThinking: alwaysThinking, Ultracode: ultracode,
		atomicInitialTurn: pendingOrch != OrchestrationIDOrchestrator, launchStrategy: launchStrategy,
		atts: atts, cleanMedia: cleanMedia, cleanSkills: cleanSkills, cleanMentions: cleanMentions,
		clearCreatingPane: clearCreatingPane, restoreOnError: restoreOnError,
	}
	if pv != nil {
		plan.deviceRequirements = agentproto.CloneDeviceRequirements(pv.DevicePlacement.Requirements)
		plan.targetServerID = strings.TrimSpace(pv.DevicePlacement.TargetServerID)
		plan.workspaceAttachMode = strings.TrimSpace(pv.DevicePlacement.WorkspaceAttachMode)
	}
	a.gwMgr.RunAgentRPC(func() {
		a.runCreateSessionAndTurnRPC(plan)
	})
}

func (a *Controller) runCreateSessionAndTurnRPC(plan createSessionTurnPlan) {
	req := plan.req
	wirePrompt := plan.providerPrompt
	var wireAtts []string
	var wireMedia []agentproto.MediaInput
	var stageErr error
	if plan.atomicInitialTurn {
		stageCtx, stageCancel := context.WithTimeout(context.Background(), a.gwMgr.RemoteAttachmentStageTimeout(plan.sid, plan.atts, plan.cleanMedia))
		wirePrompt, wireAtts, wireMedia, stageErr = a.gwMgr.StageRemoteTurnAttachments(stageCtx, plan.sid, plan.providerPrompt, plan.atts, plan.cleanMedia)
		stageCancel()
	}
	ctx := context.Background()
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
		if plan.deviceRequirements != nil {
			params["device_requirements"] = plan.deviceRequirements
		}
		if plan.targetServerID != "" {
			attachMode := plan.workspaceAttachMode
			if attachMode == "" {
				attachMode = kongproto.WorkspaceAttachModeAttach
			}
			params["workspace_attach_mode"] = attachMode
			params["user_selection"] = map[string]any{
				"engine":                plan.effEngine,
				"server_id":             plan.targetServerID,
				"workspace_attach_mode": attachMode,
			}
		}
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
		applyCreateTurnSelectionFields(params, req, plan.ctxWindow, plan.AlwaysThinking, plan.Ultracode)
		if plan.atomicInitialTurn {
			initialTurn := map[string]any{
				"prompt":           wirePrompt,
				"model":            req.Model,
				"reasoning_effort": req.Effort,
			}
			applyCreateTurnSelectionFields(initialTurn, req, plan.ctxWindow, plan.AlwaysThinking, plan.Ultracode)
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
			if req.SkipTranslation {
				initialTurn["skip_translation"] = true
			}
			params["initial_turn"] = initialTurn
		}
		var sentGen uint64
		connEpoch := a.gwMgr.IngressConnEpoch()
		_, sentGen, err = a.gwMgr.CallAgentRPCWithGeneration(ctx, plan.sid, "agent.session.create", params, &out)
		if plan.sid != gateway.LocalServerID {
			gen = sentGen
		}
		plan.createConnEpoch = connEpoch
	}
	a.AgentRunMain(func() {
		if !a.gwMgr.CanApplyAgentCreateResult(plan.sid, gen, err) {
			_ = plan.clearCreatingPane()
			if err != nil {
				plan.restoreOnError()
				a.Host.InvalidateAllWindows()
			}
			return
		}
		handedOpt := plan.clearCreatingPane()
		if err != nil {
			plan.restoreOnError()
			var apiErr *kongproto.APIError
			if errors.As(err, &apiErr) && apiErr.Code == kongproto.ErrCodeNoMatchingDevice {
				a.State.EnsurePaneView(req.BlockID).DevicePlacement.NoMatch = true
			} else if msg, isTransErr := translationui.SendErrorMessage(err); isTransErr {
				a.Host.RecordComposerTranslationSendFailure(req.BlockID, req.Prompt, false, msg)
			} else {
				a.State.ProviderStat.DaemonErr = a.gwMgr.FormatAppError(err)
			}
			a.Host.InvalidateAllWindows()
			return
		}
		a.State.ProviderStat.DaemonErr = ""
		if out.SetupSnapshot != nil && out.Session.ID != "" {
			a.Host.WorktreeUI().SetSetupSnapshot(out.Session.ID, out.SetupSnapshot)
		}
		if out.Session.WorktreePath != "" {
			a.Host.WorktreeUI().RecordLastForProject(req.ProjectID, out.Session.WorktreePath, out.Session.Branch)
		}
		turnStarted := out.TurnStarted || (plan.atomicInitialTurn && plan.launchStrategy != nil && plan.launchStrategy.Type == agentproto.WorkspaceStrategyWorktree)
		bindReq := req
		bindReq.Attachments = plan.atts
		bindReq.Media = plan.cleanMedia
		bindReq.Skills = plan.cleanSkills
		bindReq.Mentions = plan.cleanMentions
		alreadyAttached := out.Attached &&
			a.gwMgr.IngressConnEpoch() == plan.createConnEpoch &&
			(plan.sid == gateway.LocalServerID || a.gwMgr.ServerGenFor(plan.sid) == gen)
		a.BindCreatedAgentSession(bindReq, AgentCreatedSessionBind{
			Session: out.Session, Index: out.Index, AlreadyAttached: alreadyAttached,
			LastSeq: out.LastSeq, PrebuiltOpt: handedOpt, TurnStarted: turnStarted, StartedTurnID: out.TurnID,
		})
		if plan.deviceRequirements != nil {
			executionSID := kit.ExecutionDeviceServerID(out.Session)
			a.Host.QueueToast("success", a.Host.Msg().DevicePlacementTitle(), a.gwMgr.ServerLabel(executionSID))
		}
		if pane := a.State.Panes[req.BlockID]; pane != nil {
			pane.DevicePlacement = kit.DevicePlacementState{}
		}
	})
}

func applyCreateTurnSelectionFields(dst map[string]any, req AgentTurnSubmitRequest, ctxWindow string, alwaysThinking *bool, ultracode bool) {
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

func (a *Controller) agentSteerTurnWithOptions(req AgentTurnEnqueueReq) {
	if req.SessionID != "" {
		sel := a.AgentResolveTurnSelection(req.SessionID, req.BlockID, req.Engine, req.Model, req.Effort, req.sandboxMode, req.ServiceTier)
		req.Engine = sel.Engine
		req.Model = sel.Model
		req.Effort = sel.Effort
		req.sandboxMode = sel.SandboxMode
		req.ServiceTier = sel.ServiceTier
	}
	blockID, sessionID, prompt, model, effort, sandboxMode, serviceTier, attachments, media, skills, mentions :=
		req.BlockID, req.SessionID, req.Prompt, req.Model, req.Effort, req.sandboxMode, req.ServiceTier, req.Attachments, req.Media, req.Skills, req.Mentions
	trimmed := strings.TrimSpace(prompt)
	providerPrompt := citation.ExpandForProvider(a.CanonicalizeSessionReferences(prompt))
	cleanMedia, atts := AgentCombinePromptAndExplicitMedia(prompt, media, attachments)
	cleanSkills := agentchat.CleanSkills(skills)
	cleanMentions := agentchat.PruneMentions(prompt, mentions)
	if sessionID == "" || (trimmed == "" && len(cleanMedia) == 0 && len(atts) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0) {
		return
	}
	if strings.TrimSpace(req.clientMessageID) == "" {
		req.clientMessageID = agentproto.NewClientMessageID()
	}
	sv := a.State.EnsureSessionView(sessionID)

	steerEngine := strings.TrimSpace(req.Engine)
	var steerCtxWin string
	var steerAlwaysThink *bool
	var steerUltra bool
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
		if pv := a.State.Panes[blockID]; pv != nil {
			steerCtxWin, steerAlwaysThink, steerUltra, _ = a.agentResolvePaneClaudeExtras(blk, pv)
		}
	}
	sess, hasSess := a.AgentFindSession(sessionID)
	isCrossEngine := strings.TrimSpace(steerEngine) != "" && hasSess &&
		agentproto.NormalizeEngine(steerEngine) != sess.EffectiveUserSelectionEngine()

	optText := a.CanonicalizeSessionReferences(prompt)
	if trimmed == "" {
		if label := AgentOptimisticMediaLabel(trimmed, cleanMedia, atts); label != "" {
			optText = label
		}
	}

	sv.ClearTurnError()
	optID := ""
	if !req.silent {
		a.State.LocalOptimistic++
		optID = fmt.Sprintf("optimistic-steer-%d", a.State.LocalOptimistic)
		optTurnID := sv.ActiveTurnID
		optPhase := "steer"
		if isCrossEngine {
			optTurnID = ""
			optPhase = ""
		}
		optItem := &AgentRenderItem{
			ID:          optID,
			UIKey:       optID,
			TurnID:      optTurnID,
			Kind:        "user",
			Phase:       optPhase,
			Text:        optText,
			Status:      "completed",
			Completed:   true,
			SentAtMs:    time.Now().UnixMilli(),
			Attachments: agentchat.CloneStrings(atts),
			Media:       agentchat.CloneMedia(cleanMedia),
			Skills:      agentchat.CloneSkills(cleanSkills),
			Mentions:    agentchat.CloneMentions(cleanMentions),
			Optimistic:  true,
		}
		sv.Items = append(sv.Items, optItem)
		sv.IndexRenderItem(optItem)
		sv.ContentSeq++
	}

	if !req.preserveDraft {
		if pv := a.State.Panes[blockID]; pv != nil {
			pv.Draft = ""
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.Attachments = nil
			pv.Media = nil
			pv.SelectedSkills = nil
			pv.Mentions = nil
			pv.ResetComposerTransientState()
			if optID != "" {
				a.armChatPanePinTop(blockID, sessionID, optID)
			}
			if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
				a.ClearPersistedComposerDraftForPane(blk, pv)
			} else {
				a.clearPersistedComposerDraftByKey(agentchat.SessionDraftKey(sessionID))
			}
		} else {
			a.clearPersistedComposerDraftByKey(agentchat.SessionDraftKey(sessionID))
		}
	}
	a.Host.InvalidateAllWindows()

	opts := agentproto.StartTurnOptions{
		SessionID:       sessionID,
		Prompt:          providerPrompt,
		ClientMessageID: req.clientMessageID,
		Engine:          steerEngine,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     sandboxMode,
		ServiceTier:     serviceTier,
		ContextWindow:   steerCtxWin,
		AlwaysThinking:  steerAlwaysThink,
		Ultracode:       steerUltra,
		Attachments:     atts,
		Media:           cleanMedia,
		Skills:          cleanSkills,
		Mentions:        cleanMentions,
		SkipTranslation: req.skipTranslation,
	}

	sid, _ := kit.SplitServerEntityID(sessionID)
	a.SyncAgentAttachments()
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		stageCtx, stageCancel := context.WithTimeout(context.Background(), a.gwMgr.RemoteAttachmentStageTimeout(sid, atts, cleanMedia))
		wirePrompt, wireAtts, wireMedia, stageErr := a.gwMgr.StageRemoteTurnAttachments(stageCtx, sid, opts.Prompt, atts, cleanMedia)
		stageCancel()
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		var out agentchat.SteerTurnResult
		err := stageErr
		if err == nil {
			wireOpts := opts
			wireOpts.Prompt = wirePrompt
			wireOpts.Attachments = wireAtts
			wireOpts.Media = wireMedia
			var sentGen uint64
			out, sentGen, err = a.chatPort().SteerTurn(ctx, sid, wireOpts)
			if sid != gateway.LocalServerID {
				gen = sentGen
			}
		}
		a.AgentRunMain(func() {
			if !a.Host.CanApplyAgentRPCResult(sid, sessionID, sv, gen, err) {
				if err != nil && !req.preserveDraft && a.State.Sessions[sessionID] == sv {
					if removeUnacceptedOptimisticAgentItem(sv, optID) {
						a.RestoreAgentTurnDraftOnError(sessionID, blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
					}
				}
				return
			}
			if err != nil {
				if !req.preserveDraft && removeUnacceptedOptimisticAgentItem(sv, optID) {
					a.RestoreAgentTurnDraftOnError(sessionID, blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
				}
				a.Host.RecordFollowUpSendError(sv, blockID, prompt, true, err)
			} else {
				if out.Session.Status != "" {
					sv.Status = out.Session.Status
					a.SetAgentSessionStatus(sessionID, out.Session.Status, out.Session.LastError)
				}
				steered := true
				if out.Steered != nil {
					steered = *out.Steered
				}
				if optID != "" {
					sv.reconcileSteerItem(optID, out.TurnID, steered)
				}
			}
			a.Host.InvalidateAllWindows()
		})
	})
}

func (sv *SessionView) reconcileSteerItem(optID, turnID string, steered bool) {
	if sv == nil {
		return
	}
	if turnID != "" && !sv.isTurnSettled(turnID) {
		sv.ActiveTurnID = turnID
	}
	it := findAgentItemByOptKey(sv, optID)
	if it == nil {
		return
	}
	oldTurnID := it.TurnID
	if !steered && it.Phase == "steer" {
		it.Phase = ""
		sv.ContentSeq++
	}
	if turnID != "" && it.TurnID != turnID {
		sv.UnindexRenderItemID(oldTurnID, it.ID)
		it.TurnID = turnID
		sv.IndexRenderItem(it)
		sv.ContentSeq++
	}
}

func (a *Controller) AgentRespondRequest(sessionID, requestID string, decision agentproto.RequestDecision) {
	if sessionID == "" || requestID == "" {
		return
	}
	if a.State.ReqInFlight == nil {
		a.State.ReqInFlight = make(map[string]bool)
	}
	if a.State.ReqInFlight[requestID] {
		return
	}
	wl := a.Host.EnsureLayout()
	for blockID, pv := range a.State.Panes {
		if pv == nil {
			continue
		}
		if pv.ReqDeck.ReqActiveID == requestID && pv.ReqDeck.reqSubmitting {
			return
		}
		if blk := wl.Blocks[blockID]; blk != nil && blk.SessionID == sessionID && (pv.ReqDeck.ReqActiveID == "" || pv.ReqDeck.ReqActiveID == requestID) {
			pv.ReqDeck.reqSubmitting = true
		}
		if pv.ReqDeck.ReqActiveID == requestID {
			pv.ReqDeck.reqSubmitting = true
		}
	}
	a.State.ReqInFlight[requestID] = true
	a.Host.InvalidateAllWindows()

	sv := a.State.EnsureSessionView(sessionID)
	finish := func(err error) {
		delete(a.State.ReqInFlight, requestID)
		curLayout := a.Host.EnsureLayout()
		for blockID, pv := range a.State.Panes {
			if pv == nil {
				continue
			}
			blk := curLayout.Blocks[blockID]
			if pv.ReqDeck.ReqActiveID == requestID || (blk != nil && blk.SessionID == sessionID) {
				pv.ReqDeck.reqSubmitting = false
			}
		}
		if err == nil || errors.Is(err, agentproto.ErrRequestNotFound) {
			a.applyAgentRequestResolved(sv, agentproto.SessionEvent{
				SessionID: sessionID,
				RequestID: requestID,
			})
		} else {
			sv.SetTurnError(err.Error(), "", "")
			sv.ContentSeq++
			a.ShowAgentActionFailure(sessionID, err.Error())
		}
		a.Host.InvalidateAllWindows()
	}

	sid, _ := kit.SplitServerEntityID(sessionID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := a.chatPort().RespondRequest(ctx, sid, sessionID, requestID, decision)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			finish(err)
		})
	})
}

func (a *Controller) agentSearchFilesAsync(blockID, projectID, query string) {
	if blockID == "" || projectID == "" {
		return
	}
	pv := a.State.EnsurePaneView(blockID)
	pv.TriggerUI.fileSearchSeq++
	seq := pv.TriggerUI.fileSearchSeq
	pv.TriggerUI.fileSearchLoading = true
	if pv.TriggerUI.fileSearchTimer != nil {
		pv.TriggerUI.fileSearchTimer.Stop()
		pv.TriggerUI.fileSearchTimer = nil
	}
	a.Host.InvalidateAllWindows()

	applyResult := func(hits []agentproto.FuzzyFileHit, err error) {
		curPV := a.State.Panes[blockID]
		if curPV == nil || curPV.TriggerUI.fileSearchSeq != seq {
			return
		}
		curPV.TriggerUI.fileSearchLoading = false
		if err != nil {
			curPV.TriggerUI.fileHits = nil
		} else {
			curPV.TriggerUI.fileHits = append([]agentproto.FuzzyFileHit(nil), hits...)
		}
		curPV.TriggerUI.memo.popupValid = false
		a.Host.InvalidateAllWindows()
	}

	sid, _ := kit.SplitServerEntityID(projectID)
	gen := a.gwMgr.ServerGenFor(sid)
	dispatch := func() {
		a.gwMgr.RunAgentRPC(func() {
			ctx := context.Background()
			var out struct {
				Hits []agentproto.FuzzyFileHit `json:"hits"`
			}
			_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.files.search", map[string]any{
				"project_id": projectID,
				"query":      query,
				"limit":      20,
			}, &out)
			a.AgentRunMain(func() {
				if a.gwMgr.ServerGenFor(sid) != gen {
					return
				}
				applyResult(out.Hits, err)
			})
		})
	}
	if a.Host != nil && a.Host.RuntimeReady() && query != "" {
		pv.TriggerUI.fileSearchTimer = time.AfterFunc(150*time.Millisecond, func() {
			a.AgentRunMain(func() {
				curPV := a.State.Panes[blockID]
				if curPV == nil || curPV.TriggerUI.fileSearchSeq != seq {
					return
				}
				dispatch()
			})
		})
		return
	}
	dispatch()
}

func (a *Controller) agentEnsureSkillsLoadedForEngine(projectID, engine string, force bool) []agentproto.SkillMeta {
	if projectID == "" {
		return nil
	}
	if a.State.StatCaches.SkillsByProject == nil {
		a.State.StatCaches.SkillsByProject = make(map[string][]agentproto.SkillMeta)
	}
	if a.State.StatCaches.SkillsLoading == nil {
		a.State.StatCaches.SkillsLoading = make(map[string]bool)
	}
	normEngine := strings.TrimSpace(engine)
	if normEngine != "" {
		normEngine = agentproto.NormalizeEngine(normEngine)
	}
	cacheKey := projectID
	if normEngine != "" {
		cacheKey = projectID + "\x00" + normEngine
	}
	cached, ok := a.State.StatCaches.SkillsByProject[cacheKey]
	if ok && !force {
		return cached
	}
	// Fall back to project-level union cache (e.g. seeded in tests) while engine-specific RPC loads.
	if !ok && normEngine != "" {
		if baseCached, baseOK := a.State.StatCaches.SkillsByProject[projectID]; baseOK && !force {
			cached = baseCached
		}
	}
	if a.State.StatCaches.SkillsLoading[cacheKey] {
		return cached
	}
	a.State.StatCaches.SkillsLoading[cacheKey] = true

	sid, _ := kit.SplitServerEntityID(projectID)
	applyResult := func(skills []agentproto.SkillMeta, err error) {
		delete(a.State.StatCaches.SkillsLoading, cacheKey)
		if err == nil {
			if skills == nil {
				skills = []agentproto.SkillMeta{}
			}
			a.State.StatCaches.SkillsByProject[cacheKey] = append([]agentproto.SkillMeta(nil), skills...)
		}
		a.Host.InvalidateAllWindows()
	}

	if a.gwMgr == nil {
		delete(a.State.StatCaches.SkillsLoading, cacheKey)
		return cached
	}
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()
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
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.skills.list", reqPayload, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			applyResult(out.Skills, err)
		})
	})
	if got, gotOK := a.State.StatCaches.SkillsByProject[cacheKey]; gotOK {
		return got
	}
	return cached
}
