package main

import (
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"slices"
	"strings"
)

// syncDraftComposerSelection restores the new project's engine, model, and
// effort while remembering the outgoing project's selection.
func (a *app) syncDraftComposerSelection(blk *UIBlock, pv *agentPaneView, projectID string) {
	a.syncComposerSelectionForProject(blk, pv, projectID, false)
}

// syncEmptySessionComposerSelection does the same for an untouched empty
// session, which shows the same New Session surface as a draft.
func (a *app) syncEmptySessionComposerSelection(blk *UIBlock, pv *agentPaneView, projectID string) {
	a.syncComposerSelectionForProject(blk, pv, projectID, true)
}

func paneComposerProjectSelection(pv *agentPaneView) prefs.ComposerProjectSelection {
	if pv == nil {
		return prefs.ComposerProjectSelection{}
	}
	sel := prefs.ComposerProjectSelection{
		Engine:             pv.pickerUI.engineOverride,
		Model:              pv.pickerUI.modelOverride,
		Effort:             pv.pickerUI.effortOverride,
		ContextWindow:      pv.pickerUI.contextWindowOverride,
		AlwaysThinking:     prefs.CloneBoolPtr(pv.alwaysThinkingOverride),
		ProviderInstanceID: pv.providerInstanceOverride,
	}
	if pv.ultracodeOverride != nil {
		sel.Ultracode = *pv.ultracodeOverride
	}
	return sel.Normalized()
}

func (a *app) syncComposerSelectionForProject(blk *UIBlock, pv *agentPaneView, projectID string, allowSession bool) {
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
	if allowSession && pv.composerSelProject == "" &&
		(pv.pickerUI.engineOverride != "" || pv.pickerUI.modelOverride != "" || pv.pickerUI.effortOverride != "" ||
			pv.pickerUI.contextWindowOverride != "" || pv.alwaysThinkingOverride != nil ||
			pv.ultracodeOverride != nil || pv.providerInstanceOverride != "") {
		// An empty session that already carries an explicit selection keeps it;
		// the project memory only fills a fresh New Session surface.
		pv.composerSelProject = projectID
		pv.composerSelApplied = paneComposerProjectSelection(pv)
		return
	}
	if pv.composerSelProject == projectID {
		cur := paneComposerProjectSelection(pv)
		if cur.Engine != "" && cur.Equal(pv.composerSelApplied) {
			if sid, _ := splitServerEntityID(projectID); sid != localServerID {
				if inst, known := a.settingsCtrl().EngineInstalledStatusForServer(sid, cur.Engine); known && !inst {
					a.applyComposerSelectionFromProject(pv, projectID)
					return
				}
			}
		}
		// Heal a pane that lost part of its overrides without a user action:
		// a stale session unbind, or a remembered model that was missing from
		// a partial model list at startup. A pane that still matches the
		// stored selection minus the dropped values is safe to re-apply;
		// anything else is a newer user choice and stays untouched.
		if sel, ok := a.gwMgr().ComposerSelectionForProject(projectID); ok {
			if composerSelectionSubsetOf(cur, sel) {
				a.applyComposerSelectionFromProject(pv, projectID)
			}
		}
		return
	}
	a.saveComposerSelectionIfChanged(pv)
	pv.composerSelProject = projectID
	a.applyComposerSelectionFromProject(pv, projectID)
}

// saveComposerSelectionIfChanged writes the pane's selection under the project
// it was applied for, but not when the pane still shows exactly what was
// applied: a transient validation drop must not overwrite the store.
func (a *app) saveComposerSelectionIfChanged(pv *agentPaneView) {
	if a == nil || pv == nil || pv.composerSelProject == "" {
		return
	}
	cur := paneComposerProjectSelection(pv)
	if cur.Equal(pv.composerSelApplied) {
		return
	}
	a.gwMgr().SetComposerSelectionForProjectFull(pv.composerSelProject, cur)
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
func (a *app) applyComposerSelectionFromProject(pv *agentPaneView, projectID string) {
	sel, ok := a.gwMgr().ComposerSelectionForProject(projectID)
	if !ok {
		pv.pickerUI.engineOverride = ""
		pv.pickerUI.modelOverride = ""
		pv.pickerUI.effortOverride = ""
		pv.pickerUI.contextWindowOverride = ""
		pv.alwaysThinkingOverride = nil
		pv.ultracodeOverride = nil
		pv.providerInstanceOverride = ""
		pv.composerSelApplied = prefs.ComposerProjectSelection{}
		return
	}
	sid, _ := splitServerEntityID(projectID)
	engine := ""
	if strings.TrimSpace(sel.Engine) != "" {
		engine = agentproto.NormalizeEngine(sel.Engine)
		if engine == agentproto.EngineCodex {
			engine = ""
		}
	}
	droppedEngine := false
	if engine != "" {
		if inst, known := a.settingsCtrl().EngineInstalledStatusForServer(sid, engine); known && !inst {
			engine = ""
			droppedEngine = true
		}
	}
	pv.pickerUI.engineOverride = engine
	var model, effort string
	var ctxWindow, providerInstanceID string
	var alwaysThinking *bool
	var ultracode *bool
	if engine != "" && engine != agentproto.EngineCodex {
		engineModels := a.settingsCtrl().ModelsForEngine(sid, engine)
		if len(engineModels) == 0 {
			// Preserve remembered selection before catalog loads or while signed out,
			// matching Codex behavior and T3 Code provider model preservation.
			model = strings.TrimSpace(sel.Model)
			effort = strings.TrimSpace(sel.Effort)
			if a.settingsCtrl().ProviderCapabilitiesForServer(sid, engine).SupportsPromptUltrathink {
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
				if opt, ok := a.settingsCtrl().ModelOptionForEngine(sid, engine, sel.Model); ok {
					model = sel.Model
					modOpt = opt
					hasMod = true
				}
			}
			if sel.Effort != "" {
				for _, opt := range a.settingsCtrl().EffortSelectOptionsForEngine(a.msg(), sid, engine, model) {
					if opt.Value == sel.Effort {
						effort = sel.Effort
						break
					}
				}
			}
			if a.settingsCtrl().ProviderCapabilitiesForServer(sid, engine).SupportsPromptUltrathink ||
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
		model = a.agentValidComposerModelForServer(sid, sel.Model)
		effort = a.agentValidComposerEffortForServer(sid, model, sel.Effort)
	}
	pv.pickerUI.modelOverride = model
	pv.pickerUI.effortOverride = effort
	pv.pickerUI.contextWindowOverride = ctxWindow
	pv.alwaysThinkingOverride = alwaysThinking
	pv.ultracodeOverride = ultracode
	pv.providerInstanceOverride = providerInstanceID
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
	pv.composerSelApplied = applied.Normalized()
}

// agentRememberComposerSelection stores the pane's engine, model, effort, and
// Claude options under the project it composes for, using session values for unset overrides.
func (a *app) agentRememberComposerSelection(blk *UIBlock, pv *agentPaneView) {
	if a == nil || pv == nil || blk == nil {
		return
	}
	if blk.Kind != blockKindAgentChat {
		return
	}
	projectID := ""
	engine := pv.pickerUI.engineOverride
	model := pv.pickerUI.modelOverride
	effort := pv.pickerUI.effortOverride
	ctxWindow := pv.pickerUI.contextWindowOverride
	alwaysThinking := prefs.CloneBoolPtr(pv.alwaysThinkingOverride)
	ultracode := pv.ultracodeOverride != nil && *pv.ultracodeOverride
	providerInstanceID := pv.providerInstanceOverride
	if blk.SessionID != "" {
		sess, ok := a.agentFindSession(blk.SessionID)
		if !ok {
			return
		}
		projectID = sess.ProjectID
		sid, _ := splitServerEntityID(projectID)
		sessEngine := sess.EffectiveEngine()
		if engine == "" {
			engine = sessEngine
		}
		if agentproto.NormalizeEngine(engine) == sessEngine {
			if model == "" {
				model = sess.UserSelection.Model
			}
			if effort == "" {
				effort = sess.UserSelection.Effort
			}
			if a.settingsCtrl().ProviderCapabilitiesForServer(sid, sessEngine).SupportsPromptUltrathink ||
				(sess.UserSelection.ContextWindow != "" || sess.UserSelection.AlwaysThinking != nil || sess.UserSelection.Ultracode) {
				if ctxWindow == "" {
					ctxWindow = sess.UserSelection.ContextWindow
				}
				if alwaysThinking == nil && sess.UserSelection.AlwaysThinking != nil {
					alwaysThinking = prefs.CloneBoolPtr(sess.UserSelection.AlwaysThinking)
				}
				if pv.ultracodeOverride == nil {
					ultracode = sess.UserSelection.Ultracode
				}
				if providerInstanceID == "" {
					providerInstanceID = sess.UserSelection.ProviderInstanceID
				}
			}
		}
	} else {
		projectID = pv.composerSelProject
		if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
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
		pv.composerSelProject = projectID
		pv.composerSelApplied = fullSel.Clone()
	} else if pv.composerSelProject == projectID {
		// Keep the switch-time diff honest for an empty session that already
		// carries this project's selection.
		pv.composerSelApplied = paneComposerProjectSelection(pv)
	}
	a.gwMgr().SetComposerSelectionForProjectFull(projectID, fullSel)
}

func (a *app) agentValidComposerModelForServer(serverID, model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return model
	}
	sid := normalizeServerID(serverID)
	if len(a.settingsCtrl().ModelsForEngine(sid, agentproto.EngineCodex)) == 0 {
		return model
	}
	if _, ok := a.settingsCtrl().ModelOptionForEngine(sid, agentproto.EngineCodex, model); ok {
		return model
	}
	return ""
}

func (a *app) agentValidComposerEffortForServer(serverID, model, effort string) string {
	effort = strings.TrimSpace(effort)
	if effort == "" {
		return effort
	}
	sid := normalizeServerID(serverID)
	if len(a.settingsCtrl().ModelsForEngine(sid, agentproto.EngineCodex)) == 0 {
		return effort
	}
	for _, opt := range a.settingsCtrl().EffortSelectOptionsForEngine(a.msg(), sid, agentproto.EngineCodex, model) {
		if opt.Value == effort {
			return effort
		}
	}
	return ""
}
