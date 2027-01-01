package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"slices"
	"strings"
)

// syncDraftComposerSelection restores the new project's engine, model, effort,
// and speed while remembering the outgoing project's selection.
func (a *Controller) syncDraftComposerSelection(blk *kit.UIBlock, pv *PaneView, projectID string) {
	a.syncComposerSelectionForProject(blk, pv, projectID, false)
}

// syncEmptySessionComposerSelection does the same for an untouched empty
// session, which shows the same New Session surface as a draft.
func (a *Controller) syncEmptySessionComposerSelection(blk *kit.UIBlock, pv *PaneView, projectID string) {
	a.syncComposerSelectionForProject(blk, pv, projectID, true)
}

func PaneComposerProjectSelection(pv *PaneView) prefs.ComposerProjectSelection {
	if pv == nil {
		return prefs.ComposerProjectSelection{}
	}
	sel := prefs.ComposerProjectSelection{
		Engine:             pv.PickerUI.EngineOverride,
		Model:              pv.PickerUI.ModelOverride,
		Effort:             pv.PickerUI.EffortOverride,
		ServiceTier:        pv.PickerUI.ServiceTierOverride,
		ContextWindow:      pv.PickerUI.ContextWindowOverride,
		AlwaysThinking:     prefs.CloneBoolPtr(pv.AlwaysThinkingOverride),
		ProviderInstanceID: pv.ProviderInstanceOverride,
	}
	if pv.UltracodeOverride != nil {
		sel.Ultracode = *pv.UltracodeOverride
	}
	return sel.Normalized()
}

func (a *Controller) syncComposerSelectionForProject(blk *kit.UIBlock, pv *PaneView, projectID string, allowSession bool) {
	if a == nil || pv == nil {
		return
	}
	if blk != nil && blk.SessionID != "" && !allowSession {
		return
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return
	}
	device := a.paneTargetHostID(blk, pv)
	if allowSession && pv.ComposerSelProject == "" &&
		(pv.PickerUI.EngineOverride != "" || pv.PickerUI.ModelOverride != "" || pv.PickerUI.EffortOverride != "" || pv.PickerUI.ServiceTierOverride != "" ||
			pv.PickerUI.ContextWindowOverride != "" || pv.AlwaysThinkingOverride != nil ||
			pv.UltracodeOverride != nil || pv.ProviderInstanceOverride != "") {
		// An empty session that already carries an explicit selection keeps it;
		// the project memory only fills a fresh New Session surface.
		pv.ComposerSelProject, pv.ComposerSelDevice = projectID, device
		pv.ComposerSelApplied = PaneComposerProjectSelection(pv)
		return
	}
	if pv.ComposerSelProject != projectID || pv.ComposerSelDevice != device {
		a.saveComposerSelectionIfChanged(pv)
		pv.ComposerSelProject, pv.ComposerSelDevice = projectID, device
		_, known := a.rememberedComposerSelection(projectID, device)
		pv.composerSelCarried = device != "" && !known
		if device != "" {
			a.EnsureModelCatalogsForServerAsync(a.targetServerID(device))
		}
		a.ApplyComposerSelectionFromProject(pv, projectID)
		return
	}
	cur := PaneComposerProjectSelection(pv)
	if sel, ok := a.composerSelectionToApply(pv, projectID); ok && composerSelectionSubsetOf(cur, sel) {
		// Heal a pane that lost part of its overrides without a user action:
		// a stale session unbind, or a remembered model that was missing from
		// a partial model list at startup. A pane that still matches the
		// stored selection minus the dropped values is safe to re-apply;
		// anything else is a newer user choice and stays untouched.
		a.ApplyComposerSelectionFromProject(pv, projectID)
		return
	}
	// Another computer's list can arrive after the remembered selection was
	// applied. Drop what that computer turns out not to have.
	if sid := a.composerSelectionServerID(projectID, device); sid != gateway.LocalServerID && cur.Equal(pv.ComposerSelApplied) {
		if valid := a.composerSelectionOn(sid, cur); !valid.Equal(cur) {
			applyComposerSelection(pv, valid)
		}
	}
}

// composerSelectionServerID returns the computer a selection is made for: the
// device picked to run the agent, or else the project's own computer.
func (a *Controller) composerSelectionServerID(projectID, device string) string {
	if device != "" {
		return a.targetServerID(device)
	}
	sid, _ := kit.SplitServerEntityID(projectID)
	return sid
}

// rememberedComposerSelection returns the selection last used for the project
// with its agent on device, which is "" for the project's own computer.
func (a *Controller) rememberedComposerSelection(projectID, device string) (prefs.ComposerProjectSelection, bool) {
	return a.gwMgr.ComposerSelectionForProject(prefs.ComposerSelectionKey(projectID, device))
}

// composerSelectionToApply returns the remembered selection for the pane. A
// device used for the first time starts with the project's own selection, as
// far as its list shows that it has the same agent and model.
func (a *Controller) composerSelectionToApply(pv *PaneView, projectID string) (prefs.ComposerProjectSelection, bool) {
	if !pv.composerSelCarried {
		return a.rememberedComposerSelection(projectID, pv.ComposerSelDevice)
	}
	sel, ok := a.rememberedComposerSelection(projectID, "")
	sid := a.composerSelectionServerID(projectID, pv.ComposerSelDevice)
	if len(a.Host.ModelsForEngine(sid, agentproto.NormalizeEngine(sel.Engine))) == 0 {
		sel = prefs.ComposerProjectSelection{Engine: sel.Engine}
	}
	return sel, ok
}

// saveComposerSelectionIfChanged writes the pane's selection under the project
// it was applied for, but not when the pane still shows exactly what was
// applied: a transient validation drop must not overwrite the store.
func (a *Controller) saveComposerSelectionIfChanged(pv *PaneView) {
	if a == nil || pv == nil || pv.ComposerSelProject == "" {
		return
	}
	cur := PaneComposerProjectSelection(pv)
	if cur.Equal(pv.ComposerSelApplied) {
		return
	}
	a.gwMgr.SetComposerSelectionForProjectFull(prefs.ComposerSelectionKey(pv.ComposerSelProject, pv.ComposerSelDevice), cur)
}

// composerSelectionSubsetOf reports whether the pane shows the stored
// selection with some values missing (dropped by validation), and nothing the
// user set afterwards. An empty pane value never conflicts with the store.
func composerSelectionSubsetOf(pane, stored prefs.ComposerProjectSelection) bool {
	differs := false
	matches := func(p, s string) bool {
		if p == "" {
			if s != "" {
				differs = true
			}
			return true
		}
		return p == s
	}
	normEngine := func(e string) string {
		if strings.TrimSpace(e) == "" || agentproto.NormalizeEngine(e) == agentproto.EngineCodex {
			return ""
		}
		return agentproto.NormalizeEngine(e)
	}
	if !matches(normEngine(pane.Engine), normEngine(stored.Engine)) ||
		!matches(pane.Model, stored.Model) ||
		!matches(pane.Effort, stored.Effort) ||
		!matches(pane.ServiceTier, stored.ServiceTier) ||
		!matches(pane.ContextWindow, stored.ContextWindow) ||
		!matches(pane.ProviderInstanceID, stored.ProviderInstanceID) {
		return false
	}
	if pane.AlwaysThinking == nil {
		if stored.AlwaysThinking != nil {
			differs = true
		}
	} else if !prefs.BoolPtrEqual(pane.AlwaysThinking, stored.AlwaysThinking) {
		return false
	}
	if !pane.Ultracode && stored.Ultracode {
		differs = true
	} else if pane.Ultracode && !stored.Ultracode {
		return false
	}
	return differs
}

// ApplyComposerSelectionFromProject loads the project's remembered selection
// into the pane, dropping values the computer that runs the agent does not
// offer.
func (a *Controller) ApplyComposerSelectionFromProject(pv *PaneView, projectID string) {
	sel, ok := a.composerSelectionToApply(pv, projectID)
	if ok {
		sel = a.composerSelectionOn(a.composerSelectionServerID(projectID, pv.ComposerSelDevice), sel)
	}
	applyComposerSelection(pv, sel)
}

func applyComposerSelection(pv *PaneView, sel prefs.ComposerProjectSelection) {
	pv.PickerUI.EngineOverride = sel.Engine
	pv.PickerUI.ModelOverride = sel.Model
	pv.PickerUI.EffortOverride = sel.Effort
	pv.PickerUI.ServiceTierOverride = sel.ServiceTier
	pv.PickerUI.ContextWindowOverride = sel.ContextWindow
	pv.AlwaysThinkingOverride = prefs.CloneBoolPtr(sel.AlwaysThinking)
	pv.UltracodeOverride = nil
	if sel.Ultracode {
		ultracode := true
		pv.UltracodeOverride = &ultracode
	}
	pv.ProviderInstanceOverride = sel.ProviderInstanceID
	pv.ComposerSelApplied = sel
}

// composerSelectionOn returns sel as far as serverID offers it.
func (a *Controller) composerSelectionOn(serverID string, sel prefs.ComposerProjectSelection) prefs.ComposerProjectSelection {
	engine := agentproto.NormalizeEngine(sel.Engine)
	if inst, known := a.Host.EngineInstalledStatusForServer(serverID, engine); known && !inst {
		return prefs.ComposerProjectSelection{}
	}
	// A model without a fast mode leaves the choice alone, for one that has it.
	out := prefs.ComposerProjectSelection{Engine: engine, ServiceTier: sel.ServiceTier}
	ultrathink := a.Host.ProviderCapabilitiesForServer(serverID, engine).SupportsPromptUltrathink
	if len(a.Host.ModelsForEngine(serverID, engine)) == 0 {
		// Preserve remembered selection before catalog loads or while signed out,
		// matching T3 Code provider model preservation.
		out.Model, out.Effort = sel.Model, sel.Effort
		if ultrathink {
			out.ContextWindow, out.AlwaysThinking, out.Ultracode = sel.ContextWindow, sel.AlwaysThinking, sel.Ultracode
			out.ProviderInstanceID = sel.ProviderInstanceID
		}
		return out.Normalized()
	}
	var model agentproto.ModelOption
	hasModel := false
	if sel.Model != "" {
		if model, hasModel = a.Host.ModelOptionForEngine(serverID, engine, sel.Model); hasModel {
			out.Model = sel.Model
		}
	}
	if sel.Effort != "" && (hasModel || sel.Model == "") {
		for _, opt := range a.Host.EffortSelectOptionsForEngine(a.Host.Msg(), serverID, engine, out.Model) {
			if opt.Value == sel.Effort {
				out.Effort = sel.Effort
				break
			}
		}
	}
	longContext := slices.Contains(model.ContextWindows, "1m")
	if ultrathink || longContext || model.SupportsThinkingToggle || model.SupportsUltracodeMode() {
		out.ProviderInstanceID = sel.ProviderInstanceID
		if !hasModel || longContext {
			out.ContextWindow = sel.ContextWindow
		}
		if !hasModel || model.SupportsThinkingToggle {
			out.AlwaysThinking = sel.AlwaysThinking
		}
		out.Ultracode = sel.Ultracode && (!hasModel || model.SupportsUltracodeMode())
	}
	return out.Normalized()
}

// AgentRememberComposerSelection stores the pane's engine, model, effort, speed,
// and Claude options under the project it composes for and the device that runs its
// agent, using session values for unset overrides.
func (a *Controller) AgentRememberComposerSelection(blk *kit.UIBlock, pv *PaneView) {
	if a == nil || pv == nil || blk == nil {
		return
	}
	// What a side chat is opened with does not change what new sessions start with.
	if blk.Kind != kit.BlockKindAgentChat || kit.IsDraftSideChatBlock(blk) {
		return
	}
	projectID := ""
	device := a.paneTargetHostID(blk, pv)
	engine := pv.PickerUI.EngineOverride
	model := pv.PickerUI.ModelOverride
	effort := pv.PickerUI.EffortOverride
	serviceTier := pv.PickerUI.ServiceTierOverride
	ctxWindow := pv.PickerUI.ContextWindowOverride
	alwaysThinking := prefs.CloneBoolPtr(pv.AlwaysThinkingOverride)
	ultracode := pv.UltracodeOverride != nil && *pv.UltracodeOverride
	providerInstanceID := pv.ProviderInstanceOverride
	if blk.SessionID != "" {
		sess, ok := a.AgentFindSession(blk.SessionID)
		if !ok {
			return
		}
		projectID = sess.ProjectID
		if away := a.agentAwayServerID(blk, pv); away != "" {
			device = a.gwMgr.DeviceForServer(away)
		}
		baseSelection := sess.EffectiveUserSelection()
		sessEngine := agentproto.EngineForProfile(baseSelection)
		if engine == "" {
			engine = sessEngine
		}
		if agentproto.NormalizeEngine(engine) == sessEngine {
			if model == "" {
				model = baseSelection.Model
			}
			if effort == "" {
				effort = baseSelection.Effort
			}
			if serviceTier == "" {
				serviceTier = baseSelection.ServiceTier
			}
			if a.Host.ProviderCapabilitiesForServer(kit.AgentSessionServerID(sess), sessEngine).SupportsPromptUltrathink ||
				(baseSelection.ContextWindow != "" || baseSelection.AlwaysThinking != nil || baseSelection.Ultracode) {
				if ctxWindow == "" {
					ctxWindow = baseSelection.ContextWindow
				}
				if alwaysThinking == nil && baseSelection.AlwaysThinking != nil {
					alwaysThinking = prefs.CloneBoolPtr(baseSelection.AlwaysThinking)
				}
				if pv.UltracodeOverride == nil {
					ultracode = baseSelection.Ultracode
				}
				if providerInstanceID == "" {
					providerInstanceID = baseSelection.ProviderInstanceID
				}
			}
		}
	} else {
		projectID = pv.ComposerSelProject
		if proj, ok := a.AgentPaneProject(blk); ok && proj.ID != "" {
			projectID = proj.ID
		}
	}
	if projectID == "" {
		return
	}
	fullSel := prefs.ComposerProjectSelection{
		Engine:             engine,
		Model:              model,
		Effort:             effort,
		ServiceTier:        serviceTier,
		ContextWindow:      ctxWindow,
		AlwaysThinking:     alwaysThinking,
		Ultracode:          ultracode,
		ProviderInstanceID: providerInstanceID,
	}.Normalized()
	if blk.SessionID == "" {
		pv.ComposerSelProject, pv.ComposerSelDevice = projectID, device
		pv.composerSelCarried = false
		pv.ComposerSelApplied = fullSel.Clone()
	} else if pv.ComposerSelProject == projectID && pv.ComposerSelDevice == device {
		// Keep the switch-time diff honest for an empty session that already
		// carries this project's selection.
		pv.ComposerSelApplied = PaneComposerProjectSelection(pv)
	}
	a.gwMgr.SetComposerSelectionForProjectFull(prefs.ComposerSelectionKey(projectID, device), fullSel)
}
