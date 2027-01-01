package chat

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// AgentTurnSelection is the execution selection resolved for a turn at start time.
type AgentTurnSelection struct {
	Engine      string
	Model       string
	Effort      string
	SandboxMode string
	ServiceTier string
}

// AgentDeferredSelection is a selection captured when a turn was queued or stored
// offline. It is used only when no newer staged selection exists.
type AgentDeferredSelection struct {
	Engine      string
	Model       string
	Effort      string
	SandboxMode string
	ServiceTier string
}

// AgentPaneFastMode reports whether fast mode is chosen for what the pane shows:
// its own unsaved choice, or else the one saved with the chat. Like the model,
// it belongs to one chat.
func (a *Controller) AgentPaneFastMode(blk *kit.UIBlock, pv *PaneView) bool {
	if pv != nil && pv.PickerUI.ServiceTierOverride != "" {
		return agentproto.IsFastTier(pv.PickerUI.ServiceTierOverride)
	}
	saved, ok := a.paneSavedSelection(blk)
	return ok && agentproto.IsFastTier(saved.ServiceTier) &&
		a.effectivePaneEngine(blk, pv) == agentproto.EngineForProfile(saved)
}

// AgentSetPaneFastMode chooses the speed of what the pane shows.
func (a *Controller) AgentSetPaneFastMode(blk *kit.UIBlock, pv *PaneView, fast bool) {
	if pv == nil {
		return
	}
	pv.PickerUI.ServiceTierOverride = ""
	if fast {
		pv.PickerUI.ServiceTierOverride = agentproto.ServiceTierFast
	} else if _, saved := a.paneSavedSelection(blk); saved {
		pv.PickerUI.ServiceTierOverride = agentproto.ServiceTierDefault // over the saved choice
	}
	a.Host.InvalidateAllWindows()
}

// paneSavedSelection returns the selection saved with the pane's chat, or the
// one a side chat takes over from its parent. A new chat has none.
func (a *Controller) paneSavedSelection(blk *kit.UIBlock) (agentproto.ExecutionProfile, bool) {
	if blk == nil {
		return agentproto.ExecutionProfile{}, false
	}
	var sess agentproto.Session
	var ok bool
	if blk.SessionID != "" {
		sess, ok = a.AgentFindSession(blk.SessionID)
	} else {
		sess, ok = a.Host.Companion().DraftSideChatPreviewSession(blk.ID)
	}
	return sess.EffectiveUserSelection(), ok
}

// AgentResolveTurnSelection resolves the engine, model, effort, sandbox mode, and
// service tier a turn must use when it actually starts. Explicit non-empty values
// win so retry-with-model menus keep working; otherwise the newest staged pane
// selection wins over the session's last persisted selection. Continue, Retry,
// rollback continuation, and other automatic paths rely on this to follow the
// picker instead of the model the previous turn happened to use.
func (a *Controller) AgentResolveTurnSelection(sessionID, blockID, explicitEngine, explicitModel, explicitEffort, explicitSandbox, explicitTier string) AgentTurnSelection {
	return a.resolveTurnSelection(sessionID, blockID, AgentTurnSelection{
		Engine:      explicitEngine,
		Model:       explicitModel,
		Effort:      explicitEffort,
		SandboxMode: explicitSandbox,
		ServiceTier: explicitTier,
	}, nil)
}

// AgentResolveDeferredTurnSelection resolves a turn captured earlier, such as an
// offline outbox entry. The newest pane, saved-pane, or pending selection still
// wins; the captured selection replaces the session's older persisted selection
// as the fallback.
func (a *Controller) AgentResolveDeferredTurnSelection(sessionID, blockID string, fallback AgentDeferredSelection) AgentTurnSelection {
	return a.resolveTurnSelection(sessionID, blockID, AgentTurnSelection{}, &fallback)
}

func (a *Controller) resolveTurnSelection(sessionID, blockID string, explicit AgentTurnSelection, fallback *AgentDeferredSelection) AgentTurnSelection {
	explicitEngine := strings.TrimSpace(explicit.Engine)
	explicitModel := strings.TrimSpace(explicit.Model)
	explicitEffort := strings.TrimSpace(explicit.Effort)
	explicitSandbox := strings.TrimSpace(explicit.SandboxMode)
	explicitTier := strings.TrimSpace(explicit.ServiceTier)

	var blk *kit.UIBlock
	var pv *PaneView
	if blockID != "" {
		if a.Host != nil {
			blk = a.Host.EnsureLayout().Blocks[blockID]
		}
		if blk != nil && sessionID != "" && blk.SessionID != sessionID {
			// A stale block ID must not leak another session's staged selection.
			blk, pv = a.sessionBoundPaneForSelection(sessionID)
		} else {
			pv = a.State.Panes[blockID]
		}
	} else if sessionID != "" {
		blk, pv = a.sessionBoundPaneForSelection(sessionID)
	}

	var sess agentproto.Session
	hasSession := false
	if sessionID != "" {
		sess, hasSession = a.AgentFindSession(sessionID)
	} else if blk != nil && a.Host != nil && a.Host.Companion() != nil {
		if draftSess, ok := a.Host.Companion().DraftSideChatPreviewSession(blk.ID); ok {
			sess, hasSession = draftSess, true
		}
	}

	sessionEngine := ""
	if hasSession {
		sessionEngine = agentproto.NormalizeEngine(sess.EffectiveEngine())
	}
	baseEngine := sessionEngine
	if baseEngine == "" && blk != nil {
		baseEngine = agentproto.NormalizeEngine(a.effectivePaneEngine(blk, pv))
	}

	fallbackEngine := ""
	if fallback == nil {
		fallback = &AgentDeferredSelection{}
	} else {
		fallbackEngine = agentproto.NormalizeEngine(fallback.Engine)
	}
	fallbackModel := strings.TrimSpace(fallback.Model)
	fallbackEffort := strings.TrimSpace(fallback.Effort)
	fallbackSandbox := strings.TrimSpace(fallback.SandboxMode)
	fallbackTier := strings.TrimSpace(fallback.ServiceTier)

	pendingEngine := ""
	pendingModel := ""
	pendingEffort := ""
	pendingTier := ""
	if hasSession && sess.PendingSelection != nil {
		pendingEngine = agentproto.NormalizeEngine(agentproto.EngineForProfile(*sess.PendingSelection))
		pendingModel = strings.TrimSpace(sess.PendingSelection.Model)
		pendingEffort = strings.TrimSpace(sess.PendingSelection.Effort)
		pendingTier = strings.TrimSpace(sess.PendingSelection.ServiceTier)
	}

	var picks AgentTurnSelection
	if pv != nil || hasSession {
		picks = a.stagedPicks(sessionID, pv)
	}
	paneEngine, paneModel, paneEffort, paneSandbox := picks.Engine, picks.Model, picks.Effort, picks.SandboxMode

	canSwitch := !hasSession || (!sess.IsHiddenChild() && !sess.IsCreation() && !sess.IsProviderNativeSubagent())
	if !canSwitch {
		paneEngine = ""
		paneModel = ""
		paneEffort = ""
	}

	engine := explicitEngine
	if engine == "" && canSwitch {
		engine = paneEngine
	}
	if engine == "" && canSwitch {
		engine = pendingEngine
	}
	if engine == "" {
		engine = fallbackEngine
	}
	if engine == "" {
		engine = baseEngine
	}
	engine = agentproto.NormalizeEngine(engine)

	// A pane model/effort only belongs to the engine it was picked for. When an
	// explicit engine points elsewhere, let that engine's default or the
	// session's same-engine selection apply instead of reusing a foreign slug.
	paneModelEngine := sessionEngine
	if canSwitch && pendingEngine != "" {
		paneModelEngine = pendingEngine
	}
	if paneModelEngine == "" {
		paneModelEngine = baseEngine
	}
	if paneEngine != "" {
		paneModelEngine = agentproto.NormalizeEngine(paneEngine)
	}
	paneModelApplies := engine == paneModelEngine

	model := explicitModel
	if model == "" && paneModelApplies {
		model = paneModel
	}
	if model == "" && canSwitch && pendingEngine != "" && engine == pendingEngine {
		model = pendingModel
	}
	if model == "" && fallbackEngine != "" && engine == fallbackEngine {
		model = fallbackModel
	}
	if model == "" && hasSession && engine == sessionEngine {
		model = strings.TrimSpace(sess.UserSelection.Model)
	}
	effort := explicitEffort
	if effort == "" && paneModelApplies {
		effort = paneEffort
	}
	if effort == "" && canSwitch && pendingEngine != "" && engine == pendingEngine {
		effort = pendingEffort
	}
	if effort == "" && fallbackEngine != "" && engine == fallbackEngine {
		effort = fallbackEffort
	}
	if effort == "" && hasSession && engine == sessionEngine {
		effort = strings.TrimSpace(sess.UserSelection.Effort)
	}

	sandbox := explicitSandbox
	if sandbox == "" {
		sandbox = paneSandbox
	}
	if sandbox == "" && fallbackEngine != "" && engine == fallbackEngine {
		sandbox = fallbackSandbox
	}
	if sandbox == "" && hasSession && sess.RuntimeMode != "" {
		sandbox = agentproto.NormalizeRuntimeMode(sess.RuntimeMode)
	}
	if sandbox == "" {
		sandbox = agentproto.RuntimeModeFullAccess
	}

	serviceTier := explicitTier
	if serviceTier == "" {
		chosen := ""
		if paneModelApplies {
			chosen = picks.ServiceTier
		}
		if chosen == "" && canSwitch && pendingEngine != "" && engine == pendingEngine {
			chosen = pendingTier
		}
		if chosen == "" && fallbackEngine != "" && engine == fallbackEngine {
			chosen = fallbackTier
		}
		if chosen == "" && hasSession && engine == sessionEngine {
			chosen = strings.TrimSpace(sess.UserSelection.ServiceTier)
		}
		sid := kit.AgentSessionServerID(sess)
		if blk != nil {
			sid = a.paneExecutionServerID(blk, pv)
		}
		serviceTier = a.agentServiceTierOn(sid, engine, model, agentproto.IsFastTier(chosen))
	}
	if serviceTier == "" && fallbackEngine != "" && engine == fallbackEngine {
		serviceTier = fallbackTier
	}
	return AgentTurnSelection{
		Engine:      engine,
		Model:       model,
		Effort:      effort,
		SandboxMode: sandbox,
		ServiceTier: serviceTier,
	}
}

// stagedPicks returns the choices in pv that are not saved yet, or without a
// pane those the chat kept from the last one it was in.
func (a *Controller) stagedPicks(sessionID string, pv *PaneView) AgentTurnSelection {
	var picks AgentTurnSelection
	if pv != nil {
		now := &pv.PickerUI
		picks = AgentTurnSelection{
			Engine: now.EngineOverride, Model: now.ModelOverride, Effort: now.EffortOverride,
			SandboxMode: now.SandboxOverride, ServiceTier: now.ServiceTierOverride,
		}
	} else if sv := a.State.Sessions[sessionID]; sv != nil && sv.SavedPane.HasSavedPaneState {
		kept := &sv.SavedPane
		picks = AgentTurnSelection{
			Engine: kept.SavedEngineOverride, Model: kept.SavedModelOverride, Effort: kept.SavedEffortOverride,
			SandboxMode: kept.SavedSandboxOverride, ServiceTier: kept.SavedServiceTierOverride,
		}
	}
	for _, v := range []*string{&picks.Engine, &picks.Model, &picks.Effort, &picks.SandboxMode, &picks.ServiceTier} {
		*v = strings.TrimSpace(*v)
	}
	return picks
}

// agentServiceTierOn is the speed to ask the engine on serverID for: fast mode
// where it is chosen and the model has it, or "" when the engine has no speeds.
func (a *Controller) agentServiceTierOn(serverID, engine, model string, fast bool) string {
	if a == nil || a.Host == nil || !a.Host.ProviderCapabilitiesForServer(serverID, engine).SupportsFastMode {
		return ""
	}
	if fast && a.Host.ModelSupportsFastForEngine(serverID, engine, model) {
		return agentproto.ServiceTierFast
	}
	return agentproto.ServiceTierDefault
}

// PaneShownSelection is the execution selection and access mode the pane's
// composer shows: its unsent picker choices over the saved selection.
func (a *Controller) PaneShownSelection(blk *kit.UIBlock, pv *PaneView) (agentproto.ExecutionProfile, string) {
	var sess agentproto.Session
	if blk != nil && blk.SessionID != "" {
		sess, _ = a.AgentFindSession(blk.SessionID)
	} else if blk != nil {
		sess, _ = a.Host.Companion().DraftSideChatPreviewSession(blk.ID)
	}
	profile := sess.EffectiveUserSelection()
	engine := a.effectivePaneEngine(blk, pv)
	if engine != agentproto.EngineForProfile(profile) {
		profile.Driver, profile.ProviderInstanceID = agentproto.DriverAndInstanceForEngine(engine)
	}
	var sandbox, instanceID string
	profile.Model, profile.Effort, sandbox, profile.ServiceTier = a.AgentResolvePaneTurnOptions(blk, pv)
	profile.ContextWindow, profile.AlwaysThinking, profile.Ultracode, instanceID = a.agentResolvePaneClaudeExtras(blk, pv)
	if instanceID != "" {
		profile.ProviderInstanceID = instanceID
	}
	return profile, sandbox
}

// SessionShownSelection is PaneShownSelection for the pane that shows sess,
// falling back to the saved selection when no pane does.
func (a *Controller) SessionShownSelection(sess agentproto.Session) (agentproto.ExecutionProfile, string) {
	if blk, pv := a.sessionBoundPaneForSelection(sess.ID); blk != nil {
		return a.PaneShownSelection(blk, pv)
	}
	return sess.EffectiveUserSelection(), sess.RuntimeMode
}
