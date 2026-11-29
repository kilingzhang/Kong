package main

import (
	"kong/internal/ui/kit"
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	companionui "kong/internal/ui/chat/companion"
	outboxui "kong/internal/ui/chat/outbox"
	orchestratorui "kong/internal/ui/orchestrator"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

// agentResolvePaneClaudeExtras resolves extended execution controls
// (1M context window, always-thinking toggle, ultracode mode, and account instance ID)
// when supported by the selected engine or model capabilities.
func (a *app) agentResolvePaneClaudeExtras(blk *UIBlock, pv *agentPaneView) (contextWindow string, alwaysThinking *bool, ultracode bool, providerInstanceID string) {
	var sess agentproto.Session
	hasSession := false
	if blk != nil && blk.SessionID != "" {
		sess, hasSession = a.agentFindSession(blk.SessionID)
	} else if blk != nil {
		if draftSess, ok := a.companion().DraftSideChatPreviewSession(blk.ID); ok {
			sess, hasSession = draftSess, true
		}
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	sid := a.blockWorkspaceServerID(blk)
	if sid == localServerID && hasSession && sess.ProjectID != "" {
		sid, _ = splitServerEntityID(sess.ProjectID)
	} else if sid == localServerID {
		if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
			sid, _ = splitServerEntityID(proj.ID)
		}
	}
	caps := a.settingsCtrl().ProviderCapabilitiesForServer(sid, effEngine)
	effModel, _, _, _ := a.agentResolvePaneTurnOptions(blk, pv)
	modOpt, hasMod := a.settingsCtrl().ModelOptionForEngine(sid, effEngine, effModel)
	supportsExtras := caps.SupportsPromptUltrathink || caps.SupportsMCPOAuth || (hasMod && (slices.Contains(modOpt.ContextWindows, "1m") || modOpt.SupportsThinkingToggle || modOpt.SupportsUltracodeMode()))
	if !supportsExtras {
		return "", nil, false, ""
	}
	sameEngine := !hasSession || effEngine == sess.EffectiveEngine()
	if pv != nil {
		contextWindow = strings.TrimSpace(pv.pickerUI.contextWindowOverride)
		if pv.alwaysThinkingOverride != nil {
			v := *pv.alwaysThinkingOverride
			alwaysThinking = &v
		}
		if pv.ultracodeOverride != nil {
			ultracode = *pv.ultracodeOverride
		}
		providerInstanceID = strings.TrimSpace(pv.providerInstanceOverride)
	}
	if hasSession && sameEngine {
		if contextWindow == "" {
			contextWindow = strings.TrimSpace(sess.UserSelection.ContextWindow)
		}
		if alwaysThinking == nil && sess.UserSelection.AlwaysThinking != nil {
			v := *sess.UserSelection.AlwaysThinking
			alwaysThinking = &v
		}
		if pv == nil || pv.ultracodeOverride == nil {
			ultracode = sess.UserSelection.Ultracode
		}
		if providerInstanceID == "" {
			providerInstanceID = strings.TrimSpace(sess.UserSelection.ProviderInstanceID)
		}
	}
	return contextWindow, alwaysThinking, ultracode, providerInstanceID
}

// agentSyncSessionSelectionIfEligible persists model, effort, and service tier immediately on the
// backend for same-engine picks (and engine too on untouched empty sessions), matching T3 Code's
// thread.model-selection.set. Cross-engine picks on started sessions remain staged on pv until send.
func (a *app) agentSyncSessionSelectionIfEligible(blk *UIBlock, pv *agentPaneView) {
	if a == nil || blk == nil || pv == nil || blk.SessionID == "" {
		return
	}
	sess, ok := a.agentFindSession(blk.SessionID)
	if !ok || sess.IsProviderNativeSubagent() {
		return
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	sameEngine := effEngine == sess.EffectiveEngine()
	emptyUntouched := sess.MessageCount == 0 && len(sess.ProviderThreads) == 0 && !sess.HasActiveWork()
	if !sameEngine && !emptyUntouched {
		return
	}
	model, effort, _, serviceTier := a.agentResolvePaneTurnOptions(blk, pv)
	ctxWin, alwaysThink, ultra, instID := a.agentResolvePaneClaudeExtras(blk, pv)
	var ultraPtr *bool
	sid := a.blockWorkspaceServerID(blk)
	modOpt, hasMod := a.settingsCtrl().ModelOptionForEngine(sid, effEngine, model)
	if a.settingsCtrl().ProviderCapabilitiesForServer(sid, effEngine).SupportsPromptUltrathink || (hasMod && modOpt.SupportsUltracodeMode()) {
		u := ultra
		ultraPtr = &u
	}
	a.agentSetSessionSelectionFull(blk.SessionID, agentproto.SessionSelectionUpdate{
		Engine:             effEngine,
		ProviderInstanceID: instID,
		Model:              model,
		Effort:             effort,
		ServiceTier:        serviceTier,
		ContextWindow:      ctxWin,
		AlwaysThinking:     alwaysThink,
		Ultracode:          ultraPtr,
	})
}

func (a *app) agentSetSessionSelectionFull(sessionID string, upd agentproto.SessionSelectionUpdate) {
	sessionID = strings.TrimSpace(sessionID)
	if a == nil || sessionID == "" {
		return
	}
	normEngine := ""
	if strings.TrimSpace(upd.Engine) != "" {
		normEngine = agentproto.NormalizeEngine(upd.Engine)
	}
	upd.Engine = normEngine
	applyUpdated := func(updated agentproto.Session) {
		if updated.ID == "" {
			return
		}
		a.mutateAgentIndexSession(sessionID, func(s *agentproto.Session) bool {
			s.UserSelection = updated.UserSelection
			return true
		})
		if wl := a.wsCtrl().EnsureLayout(); wl != nil {
			for _, blk := range wl.Blocks {
				if blk != nil && blk.SessionID == sessionID {
					a.reconcilePaneSelectionAfterSessionUpdate(blk.ID, updated)
				}
			}
		}
	}

	sid, _ := splitServerEntityID(sessionID)
	gen := a.gwMgr().ServerGenFor(sid)
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		params := map[string]any{
			"session_id":       sessionID,
			"engine":           normEngine,
			"model":            upd.Model,
			"reasoning_effort": upd.Effort,
			"service_tier":     upd.ServiceTier,
		}
		if upd.ProviderInstanceID != "" {
			params["provider_instance_id"] = upd.ProviderInstanceID
		}
		if upd.ContextWindow != "" {
			params["context_window"] = upd.ContextWindow
		}
		if upd.AlwaysThinking != nil {
			params["always_thinking"] = *upd.AlwaysThinking
		}
		if upd.Ultracode != nil {
			params["ultracode"] = *upd.Ultracode
		}
		var out struct {
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, sentGen, err := a.gwMgr().CallAgentRPCWithGeneration(ctx, sid, "agent.session.set_selection", params, &out)
		if sid != localServerID {
			gen = sentGen
		}
		if err != nil {
			return
		}
		a.agentRunMain(func() {
			if gen != a.gwMgr().ServerGenFor(sid) {
				return
			}
			a.gwMgr().RecordMutationAgentIndex(sid, out.Index)
			applyUpdated(out.Session)
			a.invalidateAllWindows()
		})
	})
}

// reconcilePaneSelectionAfterSessionUpdate clears staged pane overrides once the backend session
// reflects the switched engine/model/effort, avoiding visual flicker while keeping any newer
// user edits intact.
func (a *app) reconcilePaneSelectionAfterSessionUpdate(blockID string, updated agentproto.Session) {
	if a == nil || updated.ID == "" {
		return
	}
	if blockID == "" {
		return
	}
	pv := a.agent.panes[blockID]
	if pv == nil {
		return
	}
	if pv.pickerUI.engineOverride != "" && agentproto.NormalizeEngine(pv.pickerUI.engineOverride) == updated.EffectiveEngine() {
		pv.pickerUI.engineOverride = ""
	}
	if pv.pickerUI.engineOverride == "" {
		if pv.pickerUI.modelOverride != "" && pv.pickerUI.modelOverride == updated.UserSelection.Model {
			pv.pickerUI.modelOverride = ""
		}
		if pv.pickerUI.effortOverride != "" && pv.pickerUI.effortOverride == updated.UserSelection.Effort {
			pv.pickerUI.effortOverride = ""
		}
	}
}

func agentOptimisticMediaLabel(trimmed string, media []agentproto.MediaInput, atts []string) string {
	if trimmed != "" {
		return ""
	}
	if len(media) > 0 {
		names := make([]string, 0, len(media))
		for _, m := range media {
			label := strings.TrimSpace(m.Name)
			if label == "" && m.Path != "" {
				label = filepath.Base(m.Path)
			}
			if label == "" && m.URL != "" {
				label = agentMediaURLDisplayName(m.URL)
			}
			if label == "" {
				label = strings.TrimSpace(m.FileID)
			}
			if label != "" {
				names = append(names, label)
			}
		}
		if len(names) > 0 {
			return strings.Join(names, ", ")
		}
	}
	if len(atts) > 0 {
		names := make([]string, 0, len(atts))
		for _, p := range atts {
			names = append(names, filepath.Base(p))
		}
		return strings.Join(names, ", ")
	}
	return ""
}

func (a *app) agentSubmitOrSteer(blockID, prompt string) {
	a.agentSubmitOrSteerMode(blockID, prompt, a.gwMgr().DefaultFollowUpSteer())
}

func (a *app) agentSubmitOrSteerMode(blockID, prompt string, steerNow bool) {
	a.agentSubmitOrSteerModeWithSkip(blockID, prompt, steerNow, false)
}

func (a *app) agentSubmitOrSteerSkipTranslation(blockID, prompt string, steerNow bool) {
	a.agentSubmitOrSteerModeWithSkip(blockID, prompt, steerNow, true)
}

func (a *app) agentSubmitOrSteerModeWithSkip(blockID, prompt string, steerNow, skipTranslation bool) {
	blk := a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil {
		return
	}
	// /btw opens a side chat instead of sending to this thread, even
	// while the thread is running.
	if sidePrompt, ok := companionui.ParseSideChatCommand(prompt); ok {
		a.companion().StartSideChatFromComposer(blockID, prompt, sidePrompt)
		return
	}
	// Bare "/swarm" opens the Swarm Board companion split directly when already active on a bound session.
	// All other /swarm and /orchestrator (/orc) commands forward to kongd's authoritative slash router
	// whenever attached to a server or starting from a draft pane (so /swarm <goal> starts the Coordinator turn).
	if orcAction, orcPlanner, orcExecutor, ok := orchestratorui.ParseOrchestratorCommand(prompt); ok {
		if blk.SessionID != "" && !a.hasAttachedServerForSession(blk.SessionID) {
			a.agent.ensurePaneView(blockID).draft = ""
			a.orchestrator().HandleOrchestratorCommand(blockID, blk.SessionID, orcAction, orcPlanner, orcExecutor, orchestrationIDOrchestrator)
			return
		}
	}
	if swarmAction, swarmArg, swarmMode, ok := orchestratorui.ParseSwarmCommand(prompt); ok {
		if swarmAction == "open" && blk.SessionID != "" {
			pv := a.agent.ensurePaneView(blockID)
			pv.draft = ""
			a.ensureSwarmBoardSplitOpen(blockID, blk.SessionID)
			return
		}
		if blk.SessionID != "" && !a.hasAttachedServerForSession(blk.SessionID) {
			a.agent.ensurePaneView(blockID).draft = ""
			a.orchestrator().HandleSwarmCommand(blockID, blk.SessionID, swarmAction, swarmArg, swarmMode)
			return
		}
	}
	pv := a.agent.ensurePaneView(blockID)
	if pv.transUI.Busy {
		return
	}
	pv.transUI.Err = ""
	pv.transUI.FailedDraft = ""
	a.agentSubmitOrSteerModeDispatch(blockID, prompt, steerNow, skipTranslation)
}

func (a *app) agentSubmitOrSteerModeDispatch(blockID, prompt string, steerNow, skipTranslation bool) {
	blk := a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	pv.draft = ""
	pv.compFocus.composerExpanded = false
	pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
	if proj, ok := a.agentPaneProject(blk); ok {
		pv.mentions = agentMergeTypedFileMentions(prompt, proj.RootPath, pv.mentions)
	}
	if blk.SessionID != "" {
		if sess, hasSess := a.agentFindSession(blk.SessionID); hasSess && sess.IsProviderNativeSubagent() {
			return
		}
		if sv := a.agent.sessions[blk.SessionID]; sv != nil {
			sv.PromptSuggestion = nil
		}
		sess, hasSess := a.agentFindSession(blk.SessionID)
		sv := a.agent.sessions[blk.SessionID]
		if (hasSess && sess.HasActiveWork()) || (sv != nil && sv.Status == "running") {
			atts := agentchat.CloneStrings(pv.attachments)
			media := agentchat.CloneMedia(pv.media)
			skills := a.agentResolveSubmissionSkills(blk, pv, prompt, pv.selectedSkills)
			mentions := agentchat.PruneMentions(prompt, pv.mentions)
			effEngine := a.effectivePaneEngine(blk, pv)
			model, effort, sandbox, serviceTier := a.agentResolvePaneTurnOptions(blk, pv)
			if a.outbox().Enabled() {
				sessSID, _ := splitServerEntityID(blk.SessionID)
				if a.outbox().IsServerOffline(sessSID) {
					pv.draft = ""
					pv.attachments = nil
					pv.media = nil
					pv.selectedSkills = nil
					pv.mentions = nil
					pv.resetComposerTransientState()
					a.outbox().Enqueue(outboxui.EnqueueRequest{
						SessionID: blk.SessionID, BlockID: blockID, Prompt: prompt, Engine: effEngine,
						Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: serviceTier,
						Attachments: atts, Media: media, Skills: skills, Mentions: mentions, SkipTranslation: skipTranslation,
					})
					return
				}
			}
			command := agentproto.ParseGoalCommand(
				prompt,
				len(atts) > 0 || len(media) > 0 || len(skills) > 0,
			)
			goalStatus := ""
			if sv != nil && sv.Goal != nil {
				goalStatus = sv.Goal.Status
			}
			priority := agentproto.GoalCommandStopsActiveRun(command, goalStatus)
			if priority {
				a.agentInterruptTurn(blk.SessionID)
				a.agentEnqueueTurnWithEngine(agentTurnEnqueueReq{
					blockID: blockID, sessionID: blk.SessionID, prompt: prompt, engine: effEngine,
					model: model, effort: effort, sandboxMode: sandbox, serviceTier: serviceTier,
					attachments: atts, media: media, skills: skills, mentions: mentions, priority: priority,
					skipTranslation: skipTranslation,
				})
				return
			}
			if steerNow {
				a.agentSteerTurnWithOptions(agentTurnEnqueueReq{
					blockID: blockID, sessionID: blk.SessionID, prompt: prompt,
					model: model, effort: effort, sandboxMode: sandbox, serviceTier: serviceTier,
					attachments: atts, media: media, skills: skills, mentions: mentions,
					skipTranslation: skipTranslation,
				})
				return
			}
			a.agentEnqueueTurnWithEngine(agentTurnEnqueueReq{
				blockID: blockID, sessionID: blk.SessionID, prompt: prompt, engine: effEngine,
				model: model, effort: effort, sandboxMode: sandbox, serviceTier: serviceTier,
				attachments: atts, media: media, skills: skills, mentions: mentions, priority: priority,
				skipTranslation: skipTranslation,
			})
			return
		}
	}
	a.agentSubmitPrompt(blockID, prompt, skipTranslation)
}

func (a *app) agentSteerFirstQueuedTurn(blockID string) bool {
	blk := a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil || blk.SessionID == "" {
		return false
	}
	sv := a.agent.sessions[blk.SessionID]
	if sv == nil || len(sv.Sched.QueuedTurns) == 0 {
		return false
	}
	if sv.Hydration.Hydrating || sv.RewindInFlight > 0 || len(sv.PendingRequests) > 0 {
		return false
	}
	if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.IsProviderNativeSubagent() {
		return false
	}
	for _, item := range sv.Sched.QueuedTurns {
		if sv.Sched.QueueOpInFlight != nil && sv.Sched.QueueOpInFlight[item.ID] {
			continue
		}
		if isOptimisticQueueID(item.ID) && sv.Sched.OptQueueActions != nil && sv.Sched.OptQueueActions[item.ID] != "" {
			continue
		}
		a.agentSteerQueuedTurn(blockID, blk.SessionID, item.ID)
		return true
	}
	return false
}

// codexSubmitGoalCommand runs a goal-row action without attaching composer
// context or clearing the draft the user is editing.
func (a *app) agentSubmitGoalCommand(blockID, prompt string) {
	blk := a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil || blk.SessionID == "" {
		return
	}
	if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.IsProviderNativeSubagent() {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	model, effort, sandbox, serviceTier := a.agentResolvePaneTurnOptions(blk, pv)
	sv := a.agent.sessions[blk.SessionID]
	running := sv != nil && (sv.Status == "running" || sv.ActiveTurnID != "")
	if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.HasActiveWork() {
		running = true
	}
	command := agentproto.ParseGoalCommand(prompt, false)
	if running {
		goalStatus := ""
		if sv != nil && sv.Goal != nil {
			goalStatus = sv.Goal.Status
		}
		priority := agentproto.GoalCommandStopsActiveRun(command, goalStatus)
		if priority {
			a.agentInterruptTurn(blk.SessionID)
		}
		a.agentEnqueueTurn(agentTurnEnqueueReq{
			blockID: blockID, sessionID: blk.SessionID, prompt: prompt,
			model: model, effort: effort, sandboxMode: sandbox, serviceTier: serviceTier, priority: priority,
		})
		return
	}
	a.submitAgentTurn(agentTurnSubmitRequest{
		SessionID: blk.SessionID, BlockID: blockID, Prompt: prompt,
		Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: serviceTier,
	})
}

func (a *app) agentSubmitPrompt(blockID, prompt string, skipTranslation bool) {
	blk := a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil {
		return
	}
	if blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.IsProviderNativeSubagent() {
			return
		}
	}
	pv := a.agent.ensurePaneView(blockID)
	if pv.creating.creatingSession {
		return
	}
	atts := agentchat.CloneStrings(pv.attachments)
	media := agentchat.CloneMedia(pv.media)
	skills := a.agentResolveSubmissionSkills(blk, pv, prompt, pv.selectedSkills)
	mentions := agentchat.PruneMentions(prompt, pv.mentions)
	if strings.TrimSpace(prompt) == "" && len(media) == 0 && len(atts) == 0 && len(skills) == 0 && len(mentions) == 0 {
		return
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	model, effort, sandbox, serviceTier := a.agentResolvePaneTurnOptions(blk, pv)
	if _, isSideChat := companionui.ParseSideChatCommand(prompt); !isSideChat {
		sid := a.blockWorkspaceServerID(blk)
		if sid == localServerID {
			if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
				sid, _ = splitServerEntityID(proj.ID)
			}
		}
		if reason := a.settingsCtrl().AntigravitySendBlockReason(a.msg(), sid, effEngine, model); reason != "" {
			a.shell().QueueToast("warning", reason, "")
			return
		}
	}

	pv.draft = ""
	pv.attachments = nil
	pv.media = nil
	pv.selectedSkills = nil
	pv.mentions = nil
	pv.resetComposerTransientState()
	a.clearPersistedComposerDraftForPane(blk, pv)

	if blk.SessionID != "" {
		if a.outbox().Enabled() {
			sessSID, _ := splitServerEntityID(blk.SessionID)
			if a.outbox().IsServerOffline(sessSID) {
				a.outbox().Enqueue(outboxui.EnqueueRequest{
					SessionID: blk.SessionID, BlockID: blockID, Prompt: prompt, Engine: effEngine,
					Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: serviceTier,
					Attachments: atts, Media: media, Skills: skills, Mentions: mentions, SkipTranslation: skipTranslation,
				})
				return
			}
		}
		a.submitAgentTurn(agentTurnSubmitRequest{
			SessionID: blk.SessionID, BlockID: blockID, Prompt: prompt, Engine: effEngine,
			Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: serviceTier,
			Attachments: atts, Media: media, Skills: skills, Mentions: mentions, SkipTranslation: skipTranslation,
		})
		return
	}
	if blk.SessionID == "" {
		if kit.IsDraftSideChatBlock(blk) {
			a.companion().CreateSideChatAndStartTurn(companionui.SideChatTurnReq{
				BlockID: blockID, Prompt: prompt, Model: model, Effort: effort,
				SandboxMode: sandbox, ServiceTier: serviceTier, Attachments: atts, Media: media, Skills: skills, Mentions: mentions,
			})
			return
		}
		hasNonText := len(atts) > 0 || len(media) > 0 || len(skills) > 0
		if gCmd := agentproto.ParseGoalCommand(prompt, hasNonText); gCmd != nil {
			if gCmd.Type != agentproto.GoalCommandSet {
				a.shell().QueueToast("info", a.msg().AgentGoalNone(), "")
				return
			}
			if strings.TrimSpace(gCmd.Objective) == "" {
				a.shell().QueueToast("info", a.msg().AgentGoalNone(), "")
				restoreAgentFailedDraft(pv, a.translation().UserOriginalPromptForSent(blk.SessionID, blockID, prompt), atts, media, skills, mentions)
				return
			}
		}
	}

	proj, hasProj := a.agentPaneProject(blk)
	if !hasProj || proj.ID == "" {
		pv.draft = a.translation().UserOriginalPromptForSent(blk.SessionID, blockID, prompt)
		pv.attachments = atts
		pv.media = media
		pv.selectedSkills = skills
		pv.mentions = mentions
		return
	}
	a.createAndSubmitAgentTurn(agentTurnSubmitRequest{
		ProjectID: proj.ID, BlockID: blockID, Prompt: prompt,
		Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: serviceTier,
		Attachments: atts, Media: media, Skills: skills, Mentions: mentions, SkipTranslation: skipTranslation,
	})
}

func removeUnacceptedOptimisticAgentItem(sv *agentSessionView, optID string) bool {
	if sv == nil || optID == "" {
		return false
	}
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it == nil || (it.ID != optID && it.UIKey != optID) {
			continue
		}
		if !it.Optimistic {
			return false
		}
		sv.UnindexRenderItemID(it.TurnID, it.ID)
		sv.Items = append(sv.Items[:i], sv.Items[i+1:]...)
		return true
	}
	return false
}

func findAgentItemByOptKey(sv *agentSessionView, optID string) *agentRenderItem {
	if sv == nil || optID == "" {
		return nil
	}
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it != nil && (it.ID == optID || it.UIKey == optID) {
			return it
		}
	}
	return nil
}

func (a *app) restoreAgentPaneDraftOnError(blockID, prompt string, atts []string, cleanMedia []agentproto.MediaInput, cleanSkills []agentproto.SkillInput, cleanMentions []agentproto.MentionInput) {
	pv := a.agent.panes[blockID]
	sessID := ""
	if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
	}
	restoreAgentFailedDraft(pv, a.translation().UserOriginalPromptForSent(sessID, blockID, prompt), atts, cleanMedia, cleanSkills, cleanMentions)
	if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil && pv != nil {
		a.savePersistedPaneDraft(blk, pv, "")
	}
}

func restoreAgentFailedDraft(pv *agentPaneView, prompt string, atts []string, cleanMedia []agentproto.MediaInput, cleanSkills []agentproto.SkillInput, cleanMentions []agentproto.MentionInput) {
	if pv == nil {
		return
	}
	if pv.draft == "" {
		pv.draft = prompt
		pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: prompt}
	}
	if len(pv.attachments) == 0 && len(atts) > 0 {
		pv.attachments = append([]string(nil), atts...)
	}
	if len(pv.media) == 0 && len(cleanMedia) > 0 {
		pv.media = agentchat.CloneMedia(cleanMedia)
	}
	if len(pv.selectedSkills) == 0 && len(cleanSkills) > 0 {
		pv.selectedSkills = append([]agentproto.SkillInput(nil), cleanSkills...)
	}
	if len(pv.mentions) == 0 && len(cleanMentions) > 0 {
		pv.mentions = append([]agentproto.MentionInput(nil), cleanMentions...)
	}
}

func (a *app) restoreAgentFailedDraftToSessionView(sessionID string, prompt string, atts []string, cleanMedia []agentproto.MediaInput, cleanSkills []agentproto.SkillInput, cleanMentions []agentproto.MentionInput) {
	if sessionID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if !sv.SavedPane.HasSavedPaneState {
		a.restorePersistedSessionDraftToView(sessionID, sv)
	}
	var saved agentPaneView
	restoreAgentPaneDraftFromSession(&saved, sv)
	restoreAgentFailedDraft(&saved, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
	applyAgentPaneDraftToSession(sv, &saved)
	a.savePersistedSessionViewDraft(sessionID, sv)
}

func (a *app) restoreAgentTurnDraftOnError(sessionID, blockID, prompt string, atts []string, media []agentproto.MediaInput, skills []agentproto.SkillInput, mentions []agentproto.MentionInput) {
	prompt = a.translation().UserOriginalPromptForSent(sessionID, blockID, prompt)
	if blockID == "" {
		a.restoreAgentFailedDraftToSessionView(sessionID, prompt, atts, media, skills, mentions)
		return
	}
	blk := a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil {
		if sess, ok := a.agentFindSession(sessionID); ok && sess.IsHiddenChild() {
			rootID := a.companion().RootCompanionParentID(sess.ID)
			key := kit.SessionPaneOwnerKey(rootID, "", "")
			if parked := a.wsCtrl().SessionLayouts[key]; parked != nil {
				blk = parked.Blocks[blockID]
			}
			if blk == nil {
				if hidden := a.wsCtrl().HiddenRightPanels[key]; hidden != nil {
					blk = hidden.SubBlocks[blockID]
				}
			}
		}
	}
	if blk == nil || blk.SessionID != sessionID {
		// The pane may now show another session or side tab. Return failed text
		// to its originating session without overwriting any newer draft there.
		a.restoreAgentFailedDraftToSessionView(sessionID, prompt, atts, media, skills, mentions)
		return
	}
	a.restoreAgentPaneDraftOnError(blockID, prompt, atts, media, skills, mentions)
}

func (a *app) newOptimisticAgentUserItem(prompt, trimmed string, atts []string, cleanMedia []agentproto.MediaInput, cleanSkills []agentproto.SkillInput, cleanMentions []agentproto.MentionInput) *agentRenderItem {
	optText := prompt
	if trimmed == "" {
		if label := agentOptimisticMediaLabel(trimmed, cleanMedia, atts); label != "" {
			optText = label
		}
	}
	a.agent.localOptimistic++
	optID := fmt.Sprintf("optimistic-user-%d", a.agent.localOptimistic)
	return &agentRenderItem{
		ID:          optID,
		UIKey:       optID,
		Kind:        "user",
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
}

func (a *app) agentSessionResumeState(blk *UIBlock, sv *agentSessionView) (canResume, resumeTurn, hasPausedQueue bool) {
	if blk == nil || blk.SessionID == "" {
		return false, false, false
	}
	sess, _ := a.agentFindSession(blk.SessionID)
	if sess.ResourcePaused() {
		return sess.ResourceProtection.Phase == agentproto.ResourceProtectionPaused, false, false
	}
	if sess.HasActiveWork() || (sv != nil && (sv.Status == "running" || sv.ActiveTurnID != "")) {
		return false, false, false
	}
	if sv != nil && len(sv.PendingRequests) > 0 {
		return false, false, false
	}
	status := sess.Status
	if sv != nil {
		if sv.Status != "" {
			status = sv.Status
		}
		resumeTurn = sv.Interrupted
		hasPausedQueue = len(sv.Sched.QueuedTurns) > 0
	}
	resumeTurn = resumeTurn || status == "interrupted" || status == "error"
	return resumeTurn || hasPausedQueue, resumeTurn, hasPausedQueue
}

func (a *app) agentResumeSession(blockID, continuePrompt string) {
	blk := a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil || blk.SessionID == "" {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	if pv.creating.creatingSession {
		return
	}
	sv := a.agent.sessions[blk.SessionID]
	if sv != nil && (sv.Hydration.Hydrating || sv.RewindInFlight > 0 || len(sv.Sched.QueueOpInFlight) > 0) {
		return
	}
	canResume, resumeTurn, hasPausedQueue := a.agentSessionResumeState(blk, sv)
	if !canResume {
		return
	}
	if sv != nil {
		sv.PromptSuggestion = nil
	}
	if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.ResourcePaused() {
		sessionID := sess.ID
		sid, _ := splitServerEntityID(sessionID)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := a.gwMgr().CallAgentRPC(ctx, sid, "resource.protection.resume", map[string]any{"session_id": sessionID}, nil)
			if err != nil {
				mygo.RunOnMain(func() { a.showAgentActionFailure(sessionID, a.gwMgr().FormatAppError(err)); a.invalidateAllWindows() })
			}
		}()
		return
	}
	if resumeTurn {
		prompt := strings.TrimSpace(continuePrompt)
		if prompt == "" {
			prompt = a.msg().AgentContinuePrompt()
		}
		model, effort, sandbox, serviceTier := a.agentResolvePaneTurnOptions(blk, pv)
		a.submitAgentTurn(agentTurnSubmitRequest{
			SessionID: blk.SessionID, BlockID: blockID, Prompt: prompt,
			Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: serviceTier,
			PreserveDraft: true,
		})
		return
	}
	if hasPausedQueue && sv != nil && len(sv.Sched.QueuedTurns) > 0 {
		a.agentSteerQueuedTurn(blockID, blk.SessionID, sv.Sched.QueuedTurns[0].ID)
	}
}
