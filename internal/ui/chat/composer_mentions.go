package chat

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	companionui "kong/internal/ui/chat/companion"
	outboxui "kong/internal/ui/chat/outbox"
	"kong/internal/ui/kit"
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
func (a *Controller) agentResolvePaneClaudeExtras(blk *kit.UIBlock, pv *PaneView) (contextWindow string, alwaysThinking *bool, ultracode bool, providerInstanceID string) {
	var sess agentproto.Session
	hasSession := false
	if blk != nil && blk.SessionID != "" {
		sess, hasSession = a.AgentFindSession(blk.SessionID)
	} else if blk != nil {
		if draftSess, ok := a.Host.Companion().DraftSideChatPreviewSession(blk.ID); ok {
			sess, hasSession = draftSess, true
		}
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	baseSelection := sess.EffectiveUserSelection()
	sid := a.Host.BlockWorkspaceServerID(blk)
	if sid == gateway.LocalServerID && hasSession && sess.ProjectID != "" {
		sid, _ = kit.SplitServerEntityID(sess.ProjectID)
	} else if sid == gateway.LocalServerID {
		if proj, ok := a.AgentPaneProject(blk); ok && proj.ID != "" {
			sid, _ = kit.SplitServerEntityID(proj.ID)
		}
	}
	caps := a.Host.ProviderCapabilitiesForServer(sid, effEngine)
	effModel, _, _, _ := a.AgentResolvePaneTurnOptions(blk, pv)
	modOpt, hasMod := a.Host.ModelOptionForEngine(sid, effEngine, effModel)
	supportsExtras := caps.SupportsPromptUltrathink || caps.SupportsMCPOAuth || (hasMod && (slices.Contains(modOpt.ContextWindows, "1m") || modOpt.SupportsThinkingToggle || modOpt.SupportsUltracodeMode()))
	if !supportsExtras {
		return "", nil, false, ""
	}
	sameEngine := !hasSession || effEngine == agentproto.EngineForProfile(baseSelection)
	if pv != nil {
		contextWindow = strings.TrimSpace(pv.PickerUI.ContextWindowOverride)
		if pv.AlwaysThinkingOverride != nil {
			v := *pv.AlwaysThinkingOverride
			alwaysThinking = &v
		}
		if pv.UltracodeOverride != nil {
			ultracode = *pv.UltracodeOverride
		}
		providerInstanceID = strings.TrimSpace(pv.ProviderInstanceOverride)
	}
	if hasSession && sameEngine {
		if contextWindow == "" {
			contextWindow = strings.TrimSpace(baseSelection.ContextWindow)
		}
		if alwaysThinking == nil && baseSelection.AlwaysThinking != nil {
			v := *baseSelection.AlwaysThinking
			alwaysThinking = &v
		}
		if pv == nil || pv.UltracodeOverride == nil {
			ultracode = baseSelection.Ultracode
		}
		if providerInstanceID == "" {
			providerInstanceID = strings.TrimSpace(baseSelection.ProviderInstanceID)
		}
	}
	return contextWindow, alwaysThinking, ultracode, providerInstanceID
}

// agentSyncSessionSelectionIfEligible persists model, effort, service tier, and runtime mode on the
// backend without changing the engine, matching T3 Code's thread.model-selection.set. An explicit
// pane engine pick is included separately; cross-engine picks on started sessions are staged as the
// session's PendingSelection so backend-driven continuations also follow the latest choice.
func (a *Controller) agentSyncSessionSelectionIfEligible(blk *kit.UIBlock, pv *PaneView) {
	a.agentSyncSessionSelectionWithEngine(blk, pv, false)
}

// agentSyncSessionSelectionExplicitEngine persists the picker exactly as shown,
// including an engine pick that matches the live engine, so a staged
// PendingSelection is cancelled instead of silently surviving.
func (a *Controller) agentSyncSessionSelectionExplicitEngine(blk *kit.UIBlock, pv *PaneView) {
	a.agentSyncSessionSelectionWithEngine(blk, pv, true)
}

func (a *Controller) agentSyncSessionSelectionWithEngine(blk *kit.UIBlock, pv *PaneView, engineExplicit bool) {
	if a == nil || blk == nil || pv == nil || blk.SessionID == "" {
		return
	}
	sess, ok := a.AgentFindSession(blk.SessionID)
	if !ok || sess.IsProviderNativeSubagent() {
		return
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	model, effort, sandbox, serviceTier := a.AgentResolvePaneTurnOptions(blk, pv)
	ctxWin, alwaysThink, ultra, instID := a.agentResolvePaneClaudeExtras(blk, pv)
	var ultraPtr *bool
	sid := a.Host.BlockWorkspaceServerID(blk)
	modOpt, hasMod := a.Host.ModelOptionForEngine(sid, effEngine, model)
	if a.Host.ProviderCapabilitiesForServer(sid, effEngine).SupportsPromptUltrathink || (hasMod && modOpt.SupportsUltracodeMode()) {
		u := ultra
		ultraPtr = &u
	}
	engine := ""
	if engineExplicit || strings.TrimSpace(pv.PickerUI.EngineOverride) != "" {
		engine = effEngine
	}
	a.agentSetSessionSelectionFull(blk.SessionID, agentproto.SessionSelectionUpdate{
		Engine:             engine,
		ProviderInstanceID: instID,
		Model:              model,
		Effort:             effort,
		ServiceTier:        serviceTier,
		RuntimeMode:        sandbox,
		ContextWindow:      ctxWin,
		AlwaysThinking:     alwaysThink,
		Ultracode:          ultraPtr,
	})
}

func (a *Controller) agentSetSessionSelectionFull(sessionID string, upd agentproto.SessionSelectionUpdate) {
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
			if updated.PendingSelection != nil {
				cp := updated.PendingSelection.Clone()
				s.PendingSelection = &cp
			} else {
				s.PendingSelection = nil
			}
			return true
		})
		a.reconcilePaneSelectionAfterSessionUpdate("", updated)
		if wl := a.Host.EnsureLayout(); wl != nil {
			for _, blk := range wl.Blocks {
				if blk != nil && blk.SessionID == sessionID {
					a.reconcilePaneSelectionAfterSessionUpdate(blk.ID, updated)
				}
			}
		}
	}

	sid, _ := kit.SplitServerEntityID(sessionID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()
		params := map[string]any{
			"session_id":       sessionID,
			"engine":           normEngine,
			"model":            upd.Model,
			"reasoning_effort": upd.Effort,
			"service_tier":     upd.ServiceTier,
		}
		if upd.RuntimeMode != "" {
			params["runtime_mode"] = agentproto.NormalizeRuntimeMode(upd.RuntimeMode)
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
		_, sentGen, err := a.gwMgr.CallAgentRPCWithGeneration(ctx, sid, "agent.session.set_selection", params, &out)
		if sid != gateway.LocalServerID {
			gen = sentGen
		}
		if err != nil {
			return
		}
		a.AgentRunMain(func() {
			if gen != a.gwMgr.ServerGenFor(sid) {
				return
			}
			a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
			applyUpdated(out.Session)
			a.Host.InvalidateAllWindows()
		})
	})
}

// reconcilePaneSelectionAfterSessionUpdate clears staged pane overrides once the backend session
// reflects the switched engine/model/effort, avoiding visual flicker while keeping any newer
// user edits intact.
func (a *Controller) reconcilePaneSelectionAfterSessionUpdate(blockID string, updated agentproto.Session) {
	if a == nil || updated.ID == "" {
		return
	}
	target := updated.EffectiveUserSelection()
	targetEngine := agentproto.EngineForProfile(target)
	if sv := a.State.Sessions[updated.ID]; sv != nil && sv.SavedPane.HasSavedPaneState {
		if sv.SavedPane.SavedEngineOverride != "" && agentproto.NormalizeEngine(sv.SavedPane.SavedEngineOverride) == targetEngine {
			sv.SavedPane.SavedEngineOverride = ""
		}
		if sv.SavedPane.SavedEngineOverride == "" {
			if sv.SavedPane.SavedModelOverride != "" && sv.SavedPane.SavedModelOverride == target.Model {
				sv.SavedPane.SavedModelOverride = ""
			}
			if sv.SavedPane.SavedEffortOverride != "" && sv.SavedPane.SavedEffortOverride == target.Effort {
				sv.SavedPane.SavedEffortOverride = ""
			}
		}
	}
	if blockID == "" {
		return
	}
	if a.Host != nil {
		if wl := a.Host.EnsureLayout(); wl != nil {
			if blk := wl.Blocks[blockID]; blk != nil && blk.SessionID != updated.ID {
				return
			}
		}
	}
	pv := a.State.Panes[blockID]
	if pv == nil {
		return
	}
	if pv.PickerUI.EngineOverride != "" && agentproto.NormalizeEngine(pv.PickerUI.EngineOverride) == targetEngine {
		pv.PickerUI.EngineOverride = ""
	}
	if pv.PickerUI.EngineOverride == "" {
		if pv.PickerUI.ModelOverride != "" && pv.PickerUI.ModelOverride == target.Model {
			pv.PickerUI.ModelOverride = ""
		}
		if pv.PickerUI.EffortOverride != "" && pv.PickerUI.EffortOverride == target.Effort {
			pv.PickerUI.EffortOverride = ""
		}
	}
}

func AgentOptimisticMediaLabel(trimmed string, media []agentproto.MediaInput, atts []string) string {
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

func (a *Controller) AgentSubmitOrSteer(blockID, prompt string) {
	a.AgentSubmitOrSteerMode(blockID, prompt, a.gwMgr.DefaultFollowUpSteer())
}

func (a *Controller) AgentSubmitOrSteerMode(blockID, prompt string, steerNow bool) {
	a.agentSubmitOrSteerModeWithSkip(blockID, prompt, steerNow, false)
}

func (a *Controller) AgentSubmitOrSteerSkipTranslation(blockID, prompt string, steerNow bool) {
	a.agentSubmitOrSteerModeWithSkip(blockID, prompt, steerNow, true)
}

func (a *Controller) agentSubmitOrSteerModeWithSkip(blockID, prompt string, steerNow, skipTranslation bool) {
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil {
		return
	}
	// /btw opens a side chat instead of sending to this thread, even
	// while the thread is running. A bot chat has no side chats, so there
	// the text reaches the bot as it was typed.
	if sidePrompt, ok := companionui.ParseSideChatCommand(prompt); ok && !a.isBotChatBlock(blk) {
		a.Host.Companion().StartSideChatFromComposer(blockID, prompt, sidePrompt)
		return
	}
	if strings.EqualFold(strings.TrimSpace(prompt), "/hooks") && a.agentBlockSupportsHooks(blockID) {
		pv := a.State.EnsurePaneView(blockID)
		pv.Draft = ""
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
		a.AgentOpenHooksPopover(blk, pv)
		return
	}
	// Bare "/swarm" opens the Swarm Board companion split directly when already active on a bound session.
	// All other /swarm and /orchestrator (/orc) commands forward to kongd's authoritative slash router
	// whenever attached to a server or starting from a draft pane (so /swarm <goal> starts the Coordinator turn).
	if orcAction, orcPlanner, orcExecutor, ok := a.Host.ParseOrchestratorCommand(prompt); ok {
		if blk.SessionID != "" && !a.HasAttachedServerForSession(blk.SessionID) {
			a.State.EnsurePaneView(blockID).Draft = ""
			a.Host.HandleOrchestratorCommand(blockID, blk.SessionID, orcAction, orcPlanner, orcExecutor, OrchestrationIDOrchestrator)
			return
		}
	}
	if swarmAction, swarmArg, swarmMode, ok := a.Host.ParseSwarmCommand(prompt); ok {
		if swarmAction == "open" && blk.SessionID != "" {
			pv := a.State.EnsurePaneView(blockID)
			pv.Draft = ""
			a.Host.EnsureSwarmBoardSplitOpen(blockID, blk.SessionID)
			return
		}
		if blk.SessionID != "" && !a.HasAttachedServerForSession(blk.SessionID) {
			a.State.EnsurePaneView(blockID).Draft = ""
			a.Host.HandleSwarmCommand(blockID, blk.SessionID, swarmAction, swarmArg, swarmMode)
			return
		}
	}
	pv := a.State.EnsurePaneView(blockID)
	if pv.TransUI.Busy {
		return
	}
	pv.TransUI.Err = ""
	pv.TransUI.FailedDraft = ""
	a.agentSubmitOrSteerModeDispatch(blockID, prompt, steerNow, skipTranslation)
}

func (a *Controller) agentSubmitOrSteerModeDispatch(blockID, prompt string, steerNow, skipTranslation bool) {
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil {
		return
	}
	pv := a.State.EnsurePaneView(blockID)
	pv.Draft = ""
	pv.CompFocus.ComposerExpanded = false
	pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
	if proj, ok := a.AgentPaneProject(blk); ok {
		pv.Mentions = AgentMergeTypedFileMentions(prompt, proj.RootPath, pv.Mentions)
	}
	if blk.SessionID != "" {
		if sess, hasSess := a.AgentFindSession(blk.SessionID); hasSess && sess.IsProviderNativeSubagent() {
			return
		}
		if sv := a.State.Sessions[blk.SessionID]; sv != nil {
			sv.PromptSuggestion = nil
		}
		sess, hasSess := a.AgentFindSession(blk.SessionID)
		sv := a.State.Sessions[blk.SessionID]
		if (hasSess && sess.HasActiveWork()) || (sv != nil && sv.Status == "running") {
			// A bot chat is one conversation: a message sent while the bot
			// works joins that work instead of waiting in a queue.
			if hasSess && sess.IsBotChat() {
				steerNow = true
			}
			media, atts := AgentCombinePromptAndExplicitMedia(prompt, pv.Media, pv.Attachments)
			skills := a.AgentResolveSubmissionSkills(blk, pv, prompt, pv.SelectedSkills)
			mentions := agentchat.PruneMentions(prompt, pv.Mentions)
			effEngine := a.effectivePaneEngine(blk, pv)
			model, effort, sandbox, serviceTier := a.AgentResolvePaneTurnOptions(blk, pv)
			if a.Host.Outbox().Enabled() {
				sessSID, _ := kit.SplitServerEntityID(blk.SessionID)
				if a.Host.Outbox().IsServerOffline(sessSID) {
					pv.Draft = ""
					pv.Attachments = nil
					pv.Media = nil
					pv.SelectedSkills = nil
					pv.Mentions = nil
					pv.ResetComposerTransientState()
					entry := a.Host.Outbox().Enqueue(outboxui.EnqueueRequest{
						SessionID: blk.SessionID, BlockID: blockID, Prompt: prompt, ClientMessageID: agentproto.NewClientMessageID(), Engine: effEngine,
						Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: serviceTier,
						Attachments: atts, Media: media, Skills: skills, Mentions: mentions, SkipTranslation: skipTranslation,
					})
					a.armChatPanePinTop(blockID, blk.SessionID, "outbox-"+entry.ID)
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
				a.AgentInterruptTurn(blk.SessionID)
				a.agentEnqueueTurnWithEngine(AgentTurnEnqueueReq{
					BlockID: blockID, SessionID: blk.SessionID, Prompt: prompt, Engine: effEngine,
					Model: model, Effort: effort, sandboxMode: sandbox, ServiceTier: serviceTier,
					Attachments: atts, Media: media, Skills: skills, Mentions: mentions, priority: priority,
					skipTranslation: skipTranslation,
				})
				return
			}
			if steerNow {
				a.agentSteerTurnWithOptions(AgentTurnEnqueueReq{
					BlockID: blockID, SessionID: blk.SessionID, Prompt: prompt, Engine: effEngine,
					Model: model, Effort: effort, sandboxMode: sandbox, ServiceTier: serviceTier,
					Attachments: atts, Media: media, Skills: skills, Mentions: mentions,
					skipTranslation: skipTranslation,
				})
				return
			}
			a.agentEnqueueTurnWithEngine(AgentTurnEnqueueReq{
				BlockID: blockID, SessionID: blk.SessionID, Prompt: prompt, Engine: effEngine,
				Model: model, Effort: effort, sandboxMode: sandbox, ServiceTier: serviceTier,
				Attachments: atts, Media: media, Skills: skills, Mentions: mentions, priority: priority,
				skipTranslation: skipTranslation,
			})
			return
		}
	}
	a.AgentSubmitPrompt(blockID, prompt, skipTranslation)
}

func (a *Controller) agentSteerFirstQueuedTurn(blockID string) bool {
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil || blk.SessionID == "" {
		return false
	}
	sv := a.State.Sessions[blk.SessionID]
	if sv == nil || len(sv.Sched.QueuedTurns) == 0 {
		return false
	}
	if sv.Hydration.Hydrating || sv.RewindInFlight > 0 || len(sv.PendingRequests) > 0 {
		return false
	}
	if sess, ok := a.AgentFindSession(blk.SessionID); ok && sess.IsProviderNativeSubagent() {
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
func (a *Controller) agentSubmitGoalCommand(blockID, prompt string) {
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil || blk.SessionID == "" {
		return
	}
	if sess, ok := a.AgentFindSession(blk.SessionID); ok && sess.IsProviderNativeSubagent() {
		return
	}
	a.State.EnsurePaneView(blockID)
	sv := a.State.Sessions[blk.SessionID]
	running := sv != nil && (sv.Status == "running" || sv.ActiveTurnID != "")
	if sess, ok := a.AgentFindSession(blk.SessionID); ok && sess.HasActiveWork() {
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
			a.AgentInterruptTurn(blk.SessionID)
		}
		a.AgentEnqueueTurn(AgentTurnEnqueueReq{
			BlockID: blockID, SessionID: blk.SessionID, Prompt: prompt,
			priority: priority,
		})
		return
	}
	a.SubmitAgentTurn(AgentTurnSubmitRequest{
		SessionID: blk.SessionID, BlockID: blockID, Prompt: prompt,
	})
}

func (a *Controller) AgentSubmitPrompt(blockID, prompt string, skipTranslation bool) {
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil {
		return
	}
	if blk.SessionID != "" {
		if sess, ok := a.AgentFindSession(blk.SessionID); ok && sess.IsProviderNativeSubagent() {
			return
		}
	}
	pv := a.State.EnsurePaneView(blockID)
	if pv.Creating.CreatingSession {
		return
	}
	media, atts := AgentCombinePromptAndExplicitMedia(prompt, pv.Media, pv.Attachments)
	skills := a.AgentResolveSubmissionSkills(blk, pv, prompt, pv.SelectedSkills)
	mentions := agentchat.PruneMentions(prompt, pv.Mentions)
	if strings.TrimSpace(prompt) == "" && len(media) == 0 && len(atts) == 0 && len(skills) == 0 && len(mentions) == 0 {
		return
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	model, effort, sandbox, serviceTier := a.AgentResolvePaneTurnOptions(blk, pv)
	if _, isSideChat := companionui.ParseSideChatCommand(prompt); !isSideChat {
		sid := a.Host.BlockWorkspaceServerID(blk)
		if sid == gateway.LocalServerID {
			if proj, ok := a.AgentPaneProject(blk); ok && proj.ID != "" {
				sid, _ = kit.SplitServerEntityID(proj.ID)
			}
		}
		if reason := a.Host.AntigravitySendBlockReason(a.Host.Msg(), sid, effEngine, model); reason != "" {
			a.Host.QueueToast("warning", reason, "")
			return
		}
	}

	pv.Draft = ""
	pv.Attachments = nil
	pv.Media = nil
	pv.SelectedSkills = nil
	pv.Mentions = nil
	pv.ResetComposerTransientState()
	a.ClearPersistedComposerDraftForPane(blk, pv)

	if blk.SessionID != "" {
		if a.Host.Outbox().Enabled() {
			sessSID, _ := kit.SplitServerEntityID(blk.SessionID)
			if a.Host.Outbox().IsServerOffline(sessSID) {
				entry := a.Host.Outbox().Enqueue(outboxui.EnqueueRequest{
					SessionID: blk.SessionID, BlockID: blockID, Prompt: prompt, ClientMessageID: agentproto.NewClientMessageID(), Engine: effEngine,
					Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: serviceTier,
					Attachments: atts, Media: media, Skills: skills, Mentions: mentions, SkipTranslation: skipTranslation,
				})
				a.armChatPanePinTop(blockID, blk.SessionID, "outbox-"+entry.ID)
				return
			}
		}
		a.SubmitAgentTurn(AgentTurnSubmitRequest{
			SessionID: blk.SessionID, BlockID: blockID, Prompt: prompt, Engine: effEngine,
			Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: serviceTier,
			Attachments: atts, Media: media, Skills: skills, Mentions: mentions, SkipTranslation: skipTranslation,
		})
		return
	}
	if blk.SessionID == "" {
		if kit.IsDraftSideChatBlock(blk) {
			a.Host.Companion().CreateSideChatAndStartTurn(companionui.SideChatTurnReq{
				BlockID: blockID, Prompt: prompt, Model: model, Effort: effort,
				SandboxMode: sandbox, ServiceTier: serviceTier, Attachments: atts, Media: media, Skills: skills, Mentions: mentions,
			})
			return
		}
		hasNonText := len(atts) > 0 || len(media) > 0 || len(skills) > 0
		if gCmd := agentproto.ParseGoalCommand(prompt, hasNonText); gCmd != nil {
			if gCmd.Type != agentproto.GoalCommandSet {
				a.Host.QueueToast("info", a.Host.Msg().AgentGoalNone(), "")
				return
			}
			if strings.TrimSpace(gCmd.Objective) == "" {
				a.Host.QueueToast("info", a.Host.Msg().AgentGoalNone(), "")
				RestoreAgentFailedDraft(pv, a.Host.Translation().UserOriginalPromptForSent(blk.SessionID, blockID, prompt), atts, media, skills, mentions)
				return
			}
		}
	}

	proj, hasProj := a.AgentPaneProject(blk)
	if !hasProj || proj.ID == "" {
		if kit.IsWorkbenchDockedChatBlock(blk) {
			a.registerWorkbenchProjectAndSubmit(blk, pv, AgentTurnSubmitRequest{
				BlockID: blockID, Prompt: prompt, Engine: effEngine,
				Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: serviceTier,
				Attachments: atts, Media: media, Skills: skills, Mentions: mentions, SkipTranslation: skipTranslation,
			})
			return
		}
		origPrompt := a.Host.Translation().UserOriginalPromptForSent(blk.SessionID, blockID, prompt)
		pv.Draft = origPrompt
		pv.Media, pv.Attachments = AgentFilterMediaNotInPrompt(origPrompt, media, atts)
		pv.SelectedSkills = skills
		pv.Mentions = mentions
		return
	}
	a.CreateAndSubmitAgentTurn(AgentTurnSubmitRequest{
		ProjectID: proj.ID, BlockID: blockID, Prompt: prompt,
		Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: serviceTier,
		Attachments: atts, Media: media, Skills: skills, Mentions: mentions, SkipTranslation: skipTranslation,
	})
}

func removeUnacceptedOptimisticAgentItem(sv *SessionView, optID string) bool {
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

func findAgentItemByOptKey(sv *SessionView, optID string) *AgentRenderItem {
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

func (a *Controller) restoreAgentPaneDraftOnError(blockID, prompt string, atts []string, cleanMedia []agentproto.MediaInput, cleanSkills []agentproto.SkillInput, cleanMentions []agentproto.MentionInput) {
	pv := a.State.Panes[blockID]
	sessID := ""
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
	}
	RestoreAgentFailedDraft(pv, a.Host.Translation().UserOriginalPromptForSent(sessID, blockID, prompt), atts, cleanMedia, cleanSkills, cleanMentions)
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil && pv != nil {
		a.SavePersistedPaneDraft(blk, pv, "")
	}
}

func RestoreAgentFailedDraft(pv *PaneView, prompt string, atts []string, cleanMedia []agentproto.MediaInput, cleanSkills []agentproto.SkillInput, cleanMentions []agentproto.MentionInput) {
	if pv == nil {
		return
	}
	if pv.Draft == "" {
		pv.Draft = prompt
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: prompt}
	}
	restoredMedia, restoredAtts := AgentFilterMediaNotInPrompt(prompt, cleanMedia, atts)
	if len(pv.Attachments) == 0 && len(restoredAtts) > 0 {
		pv.Attachments = append([]string(nil), restoredAtts...)
	}
	if len(pv.Media) == 0 && len(restoredMedia) > 0 {
		pv.Media = agentchat.CloneMedia(restoredMedia)
	}
	if len(pv.SelectedSkills) == 0 && len(cleanSkills) > 0 {
		pv.SelectedSkills = append([]agentproto.SkillInput(nil), cleanSkills...)
	}
	if len(pv.Mentions) == 0 && len(cleanMentions) > 0 {
		pv.Mentions = append([]agentproto.MentionInput(nil), cleanMentions...)
	}
}

func (a *Controller) restoreAgentFailedDraftToSessionView(sessionID string, prompt string, atts []string, cleanMedia []agentproto.MediaInput, cleanSkills []agentproto.SkillInput, cleanMentions []agentproto.MentionInput) {
	if sessionID == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if !sv.SavedPane.HasSavedPaneState {
		a.restorePersistedSessionDraftToView(sessionID, sv)
	}
	var saved PaneView
	restoreAgentPaneDraftFromSession(&saved, sv)
	RestoreAgentFailedDraft(&saved, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
	ApplyAgentPaneDraftToSession(sv, &saved)
	a.savePersistedSessionViewDraft(sessionID, sv)
}

func (a *Controller) RestoreAgentTurnDraftOnError(sessionID, blockID, prompt string, atts []string, media []agentproto.MediaInput, skills []agentproto.SkillInput, mentions []agentproto.MentionInput) {
	prompt = a.Host.Translation().UserOriginalPromptForSent(sessionID, blockID, prompt)
	if blockID == "" {
		a.restoreAgentFailedDraftToSessionView(sessionID, prompt, atts, media, skills, mentions)
		return
	}
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil {
		if sess, ok := a.AgentFindSession(sessionID); ok && sess.IsHiddenChild() {
			rootID := a.Host.Companion().RootCompanionParentID(sess.ID)
			key := kit.SessionPaneOwnerKey(rootID, "", "")
			blk = a.Host.FindParkedOrHiddenBlock(blockID, key)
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

func (a *Controller) NewOptimisticAgentUserItem(prompt, trimmed string, atts []string, cleanMedia []agentproto.MediaInput, cleanSkills []agentproto.SkillInput, cleanMentions []agentproto.MentionInput) *AgentRenderItem {
	optText := a.CanonicalizeSessionReferences(prompt)
	if trimmed == "" {
		if label := AgentOptimisticMediaLabel(trimmed, cleanMedia, atts); label != "" {
			optText = label
		}
	}
	a.State.LocalOptimistic++
	optID := fmt.Sprintf("optimistic-user-%d", a.State.LocalOptimistic)
	return &AgentRenderItem{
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

func (a *Controller) AgentSessionResumeState(blk *kit.UIBlock, sv *SessionView) (canResume, resumeTurn, hasPausedQueue bool) {
	if blk == nil || blk.SessionID == "" {
		return false, false, false
	}
	sess, _ := a.AgentFindSession(blk.SessionID)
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

func (a *Controller) agentResumeSession(blockID, continuePrompt string) {
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil || blk.SessionID == "" {
		return
	}
	pv := a.State.EnsurePaneView(blockID)
	if pv.Creating.CreatingSession {
		return
	}
	sv := a.State.Sessions[blk.SessionID]
	if sv != nil && (sv.Hydration.Hydrating || sv.RewindInFlight > 0 || len(sv.Sched.QueueOpInFlight) > 0) {
		return
	}
	canResume, resumeTurn, hasPausedQueue := a.AgentSessionResumeState(blk, sv)
	if !canResume {
		return
	}
	if sv != nil {
		sv.PromptSuggestion = nil
	}
	if sess, ok := a.AgentFindSession(blk.SessionID); ok && sess.ResourcePaused() {
		sessionID := sess.ID
		sid, _ := kit.SplitServerEntityID(sessionID)
		go func() {
			ctx := context.Background()
			_, err := a.gwMgr.CallAgentRPC(ctx, sid, "resource.protection.resume", map[string]any{"session_id": sessionID}, nil)
			if err != nil {
				mygo.RunOnMain(func() {
					a.ShowAgentActionFailure(sessionID, a.gwMgr.FormatAppError(err))
					a.Host.InvalidateAllWindows()
				})
			}
		}()
		return
	}
	if resumeTurn {
		prompt := strings.TrimSpace(continuePrompt)
		if prompt == "" {
			prompt = a.Host.Msg().AgentContinuePrompt()
		}
		a.SubmitAgentTurn(AgentTurnSubmitRequest{
			SessionID: blk.SessionID, BlockID: blockID, Prompt: prompt,
			PreserveDraft: true,
		})
		return
	}
	if hasPausedQueue && sv != nil && len(sv.Sched.QueuedTurns) > 0 {
		a.agentSteerQueuedTurn(blockID, blk.SessionID, sv.Sched.QueuedTurns[0].ID)
	}
}
