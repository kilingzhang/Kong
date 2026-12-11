package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"slices"
	"strings"
)

// syncDraftComposerSelection restores the new project's engine, model, and
// effort while remembering the outgoing project's selection.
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
	if allowSession && pv.ComposerSelProject == "" &&
		(pv.PickerUI.EngineOverride != "" || pv.PickerUI.ModelOverride != "" || pv.PickerUI.EffortOverride != "" ||
			pv.PickerUI.ContextWindowOverride != "" || pv.AlwaysThinkingOverride != nil ||
			pv.UltracodeOverride != nil || pv.ProviderInstanceOverride != "") {
		// An empty session that already carries an explicit selection keeps it;
		// the project memory only fills a fresh New Session surface.
		pv.ComposerSelProject = projectID
		pv.ComposerSelApplied = PaneComposerProjectSelection(pv)
		return
	}
	if pv.ComposerSelProject == projectID {
		cur := PaneComposerProjectSelection(pv)
		if cur.Engine != "" && cur.Equal(pv.ComposerSelApplied) {
			if sid, _ := kit.SplitServerEntityID(projectID); sid != gateway.LocalServerID {
				if inst, known := a.Host.EngineInstalledStatusForServer(sid, cur.Engine); known && !inst {
					a.ApplyComposerSelectionFromProject(pv, projectID)
					return
				}
			}
		}
		// Heal a pane that lost part of its overrides without a user action:
		// a stale session unbind, or a remembered model that was missing from
		// a partial model list at startup. A pane that still matches the
		// stored selection minus the dropped values is safe to re-apply;
		// anything else is a newer user choice and stays untouched.
		if sel, ok := a.gwMgr.ComposerSelectionForProject(projectID); ok {
			if composerSelectionSubsetOf(cur, sel) {
				a.ApplyComposerSelectionFromProject(pv, projectID)
			}
		}
		return
	}
	a.saveComposerSelectionIfChanged(pv)
	pv.ComposerSelProject = projectID
	a.ApplyComposerSelectionFromProject(pv, projectID)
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
	a.gwMgr.SetComposerSelectionForProjectFull(pv.ComposerSelProject, cur)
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

// applyComposerSelectionFromProject loads the project's remembered selection
// into the pane, dropping values the daemon no longer offers.
func (a *Controller) ApplyComposerSelectionFromProject(pv *PaneView, projectID string) {
	sel, ok := a.gwMgr.ComposerSelectionForProject(projectID)
	if !ok {
		pv.PickerUI.EngineOverride = ""
		pv.PickerUI.ModelOverride = ""
		pv.PickerUI.EffortOverride = ""
		pv.PickerUI.ContextWindowOverride = ""
		pv.AlwaysThinkingOverride = nil
		pv.UltracodeOverride = nil
		pv.ProviderInstanceOverride = ""
		pv.ComposerSelApplied = prefs.ComposerProjectSelection{}
		return
	}
	sid, _ := kit.SplitServerEntityID(projectID)
	engine := ""
	if strings.TrimSpace(sel.Engine) != "" {
		engine = agentproto.NormalizeEngine(sel.Engine)
		if engine == agentproto.EngineCodex {
			engine = ""
		}
	}
	droppedEngine := false
	if engine != "" {
		if inst, known := a.Host.EngineInstalledStatusForServer(sid, engine); known && !inst {
			engine = ""
			droppedEngine = true
		}
	}
	pv.PickerUI.EngineOverride = engine
	var model, effort string
	var ctxWindow, providerInstanceID string
	var alwaysThinking *bool
	var ultracode *bool
	if engine != "" && engine != agentproto.EngineCodex {
		engineModels := a.Host.ModelsForEngine(sid, engine)
		if len(engineModels) == 0 {
			// Preserve remembered selection before catalog loads or while signed out,
			// matching Codex behavior and T3 Code provider model preservation.
			model = strings.TrimSpace(sel.Model)
			effort = strings.TrimSpace(sel.Effort)
			if a.Host.ProviderCapabilitiesForServer(sid, engine).SupportsPromptUltrathink {
				ctxWindow = strings.TrimSpace(sel.ContextWindow)
				alwaysThinking = prefs.CloneBoolPtr(sel.AlwaysThinking)
				if sel.Ultracode {
					u := true
					ultracode = &u
				}
				providerInstanceID = strings.TrimSpace(sel.ProviderInstanceID)
			}
		} else {
			var modOpt agentproto.ModelOption
			hasMod := false
			if sel.Model != "" {
				if opt, ok := a.Host.ModelOptionForEngine(sid, engine, sel.Model); ok {
					model = sel.Model
					modOpt = opt
					hasMod = true
				}
			}
			if sel.Effort != "" {
				for _, opt := range a.Host.EffortSelectOptionsForEngine(a.Host.Msg(), sid, engine, model) {
					if opt.Value == sel.Effort {
						effort = sel.Effort
						break
					}
				}
			}
			if a.Host.ProviderCapabilitiesForServer(sid, engine).SupportsPromptUltrathink ||
				(hasMod && (slices.Contains(modOpt.ContextWindows, "1m") || modOpt.SupportsThinkingToggle || modOpt.SupportsUltracodeMode())) {
				providerInstanceID = strings.TrimSpace(sel.ProviderInstanceID)
				if sel.ContextWindow != "" && (!hasMod || slices.Contains(modOpt.ContextWindows, "1m")) {
					ctxWindow = strings.TrimSpace(sel.ContextWindow)
				}
				if sel.AlwaysThinking != nil && (!hasMod || modOpt.SupportsThinkingToggle) {
					alwaysThinking = prefs.CloneBoolPtr(sel.AlwaysThinking)
				}
				if sel.Ultracode && (!hasMod || modOpt.SupportsUltracodeMode()) {
					u := true
					ultracode = &u
				}
			}
		}
	} else if !droppedEngine {
		model = a.AgentValidComposerModelForServer(sid, sel.Model)
		effort = a.agentValidComposerEffortForServer(sid, model, sel.Effort)
	}
	pv.PickerUI.ModelOverride = model
	pv.PickerUI.EffortOverride = effort
	pv.PickerUI.ContextWindowOverride = ctxWindow
	pv.AlwaysThinkingOverride = alwaysThinking
	pv.UltracodeOverride = ultracode
	pv.ProviderInstanceOverride = providerInstanceID
	applied := prefs.ComposerProjectSelection{
		Engine:             engine,
		Model:              model,
		Effort:             effort,
		ContextWindow:      ctxWindow,
		AlwaysThinking:     prefs.CloneBoolPtr(alwaysThinking),
		ProviderInstanceID: providerInstanceID,
	}
	if ultracode != nil {
		applied.Ultracode = *ultracode
	}
	pv.ComposerSelApplied = applied.Normalized()
}

// agentRememberComposerSelection stores the pane's engine, model, effort, and
// Claude options under the project it composes for, using session values for unset overrides.
func (a *Controller) AgentRememberComposerSelection(blk *kit.UIBlock, pv *PaneView) {
	if a == nil || pv == nil || blk == nil {
		return
	}
	if blk.Kind != kit.BlockKindAgentChat {
		return
	}
	projectID := ""
	engine := pv.PickerUI.EngineOverride
	model := pv.PickerUI.ModelOverride
	effort := pv.PickerUI.EffortOverride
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
		sid, _ := kit.SplitServerEntityID(projectID)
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
			if a.Host.ProviderCapabilitiesForServer(sid, sessEngine).SupportsPromptUltrathink ||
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
		ContextWindow:      ctxWindow,
		AlwaysThinking:     alwaysThinking,
		Ultracode:          ultracode,
		ProviderInstanceID: providerInstanceID,
	}.Normalized()
	if blk.SessionID == "" {
		pv.ComposerSelProject = projectID
		pv.ComposerSelApplied = fullSel.Clone()
	} else if pv.ComposerSelProject == projectID {
		// Keep the switch-time diff honest for an empty session that already
		// carries this project's selection.
		pv.ComposerSelApplied = PaneComposerProjectSelection(pv)
	}
	a.gwMgr.SetComposerSelectionForProjectFull(projectID, fullSel)
}

func (a *Controller) AgentValidComposerModelForServer(serverID, model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return model
	}
	sid := pathfmt.NormalizeServerID(serverID)
	if len(a.Host.ModelsForEngine(sid, agentproto.EngineCodex)) == 0 {
		return model
	}
	if _, ok := a.Host.ModelOptionForEngine(sid, agentproto.EngineCodex, model); ok {
		return model
	}
	return ""
}

func (a *Controller) agentValidComposerEffortForServer(serverID, model, effort string) string {
	effort = strings.TrimSpace(effort)
	if effort == "" {
		return effort
	}
	sid := pathfmt.NormalizeServerID(serverID)
	if len(a.Host.ModelsForEngine(sid, agentproto.EngineCodex)) == 0 {
		return effort
	}
	for _, opt := range a.Host.EffortSelectOptionsForEngine(a.Host.Msg(), sid, agentproto.EngineCodex, model) {
		if opt.Value == effort {
			return effort
		}
	}
	return ""
}
