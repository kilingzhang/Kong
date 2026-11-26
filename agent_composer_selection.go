package main

import (
	"slices"
	"strings"

	"kong/internal/agentsvc"
)

// agentEffectiveSandboxMode defaults new drafts to full access. Bound sessions
// use their stored runtime mode (also defaulting to full access).
func agentEffectiveSandboxMode(override, stored string, isDraft bool) string {
	if override != "" {
		return agentsvc.NormalizeRuntimeMode(override)
	}
	if isDraft {
		return agentsvc.RuntimeModeFullAccess
	}
	return agentsvc.NormalizeRuntimeMode(stored)
}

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

func paneComposerProjectSelection(pv *agentPaneView) composerProjectSelection {
	if pv == nil {
		return composerProjectSelection{}
	}
	sel := composerProjectSelection{
		Engine:             pv.engineOverride,
		Model:              pv.modelOverride,
		Effort:             pv.effortOverride,
		ContextWindow:      pv.contextWindowOverride,
		AlwaysThinking:     cloneBoolPtr(pv.alwaysThinkingOverride),
		ProviderInstanceID: pv.providerInstanceOverride,
	}
	if pv.ultracodeOverride != nil {
		sel.Ultracode = *pv.ultracodeOverride
	}
	return sel.normalized()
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
		(pv.engineOverride != "" || pv.modelOverride != "" || pv.effortOverride != "" ||
			pv.contextWindowOverride != "" || pv.alwaysThinkingOverride != nil ||
			pv.ultracodeOverride != nil || pv.providerInstanceOverride != "") {
		// An empty session that already carries an explicit selection keeps it;
		// the project memory only fills a fresh New Session surface.
		pv.composerSelProject = projectID
		pv.composerSelApplied = paneComposerProjectSelection(pv)
		return
	}
	if pv.composerSelProject == projectID {
		// Heal a pane that lost part of its overrides without a user action:
		// a stale session unbind, or a remembered model that was missing from
		// a partial model list at startup. A pane that still matches the
		// stored selection minus the dropped values is safe to re-apply;
		// anything else is a newer user choice and stays untouched.
		if sel, ok := a.composerSelectionForProject(projectID); ok {
			cur := paneComposerProjectSelection(pv)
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
	if cur.equal(pv.composerSelApplied) {
		return
	}
	a.setComposerSelectionForProjectFull(pv.composerSelProject, cur)
}

// composerSelectionSubsetOf reports whether the pane shows the stored
// selection with some values missing (dropped by validation), and nothing the
// user set afterwards. An empty pane value never conflicts with the store.
func composerSelectionSubsetOf(pane, stored composerProjectSelection) bool {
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
		if strings.TrimSpace(e) == "" || agentsvc.NormalizeEngine(e) == agentsvc.EngineCodex {
			return ""
		}
		return agentsvc.NormalizeEngine(e)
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
	} else if !boolPtrEqual(pane.AlwaysThinking, stored.AlwaysThinking) {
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
	sel, ok := a.composerSelectionForProject(projectID)
	if !ok {
		pv.engineOverride = ""
		pv.modelOverride = ""
		pv.effortOverride = ""
		pv.contextWindowOverride = ""
		pv.alwaysThinkingOverride = nil
		pv.ultracodeOverride = nil
		pv.providerInstanceOverride = ""
		pv.composerSelApplied = composerProjectSelection{}
		return
	}
	sid, _ := splitServerEntityID(projectID)
	engine := ""
	if strings.TrimSpace(sel.Engine) != "" {
		engine = agentsvc.NormalizeEngine(sel.Engine)
		if engine == agentsvc.EngineCodex {
			engine = ""
		}
	}
	pv.engineOverride = engine
	var model, effort string
	var ctxWindow, providerInstanceID string
	var alwaysThinking *bool
	var ultracode *bool
	if engine != "" && engine != agentsvc.EngineCodex {
		engineModels := a.modelsForEngine(sid, engine)
		if len(engineModels) == 0 {
			// Preserve remembered selection before catalog loads or while signed out,
			// matching Codex behavior and T3 Code provider model preservation.
			model = strings.TrimSpace(sel.Model)
			effort = strings.TrimSpace(sel.Effort)
			if engine == agentsvc.EngineClaude {
				ctxWindow = strings.TrimSpace(sel.ContextWindow)
				alwaysThinking = cloneBoolPtr(sel.AlwaysThinking)
				if sel.Ultracode {
					u := true
					ultracode = &u
				}
				providerInstanceID = strings.TrimSpace(sel.ProviderInstanceID)
			}
		} else {
			var modOpt agentsvc.ModelOption
			hasMod := false
			if sel.Model != "" {
				if opt, ok := a.modelOptionForEngine(sid, engine, sel.Model); ok {
					model = sel.Model
					modOpt = opt
					hasMod = true
				}
			}
			if sel.Effort != "" {
				for _, opt := range a.effortSelectOptionsForEngine(a.msg(), sid, engine, model) {
					if opt.Value == sel.Effort {
						effort = sel.Effort
						break
					}
				}
			}
			if engine == agentsvc.EngineClaude {
				providerInstanceID = strings.TrimSpace(sel.ProviderInstanceID)
				if sel.ContextWindow != "" && (!hasMod || slices.Contains(modOpt.ContextWindows, "1m")) {
					ctxWindow = strings.TrimSpace(sel.ContextWindow)
				}
				if sel.AlwaysThinking != nil && (!hasMod || modOpt.SupportsThinkingToggle) {
					alwaysThinking = cloneBoolPtr(sel.AlwaysThinking)
				}
				if sel.Ultracode && (!hasMod || modOpt.SupportsUltracodeMode()) {
					u := true
					ultracode = &u
				}
			}
		}
	} else {
		model = a.agentValidComposerModelForServer(sid, sel.Model)
		effort = a.agentValidComposerEffortForServer(sid, model, sel.Effort)
	}
	pv.modelOverride = model
	pv.effortOverride = effort
	pv.contextWindowOverride = ctxWindow
	pv.alwaysThinkingOverride = alwaysThinking
	pv.ultracodeOverride = ultracode
	pv.providerInstanceOverride = providerInstanceID
	applied := composerProjectSelection{
		Engine:             engine,
		Model:              model,
		Effort:             effort,
		ContextWindow:      ctxWindow,
		AlwaysThinking:     cloneBoolPtr(alwaysThinking),
		ProviderInstanceID: providerInstanceID,
	}
	if ultracode != nil {
		applied.Ultracode = *ultracode
	}
	pv.composerSelApplied = applied.normalized()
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
	engine := pv.engineOverride
	model := pv.modelOverride
	effort := pv.effortOverride
	ctxWindow := pv.contextWindowOverride
	alwaysThinking := cloneBoolPtr(pv.alwaysThinkingOverride)
	ultracode := pv.ultracodeOverride != nil && *pv.ultracodeOverride
	providerInstanceID := pv.providerInstanceOverride
	if blk.SessionID != "" {
		sess, ok := a.agentFindSession(blk.SessionID)
		if !ok {
			return
		}
		projectID = sess.ProjectID
		sessEngine := sess.EffectiveEngine()
		if engine == "" {
			engine = sessEngine
		}
		if agentsvc.NormalizeEngine(engine) == sessEngine {
			if model == "" {
				model = sess.UserSelection.Model
			}
			if effort == "" {
				effort = sess.UserSelection.Effort
			}
			if sessEngine == agentsvc.EngineClaude {
				if ctxWindow == "" {
					ctxWindow = sess.UserSelection.ContextWindow
				}
				if alwaysThinking == nil && sess.UserSelection.AlwaysThinking != nil {
					alwaysThinking = cloneBoolPtr(sess.UserSelection.AlwaysThinking)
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
	fullSel := composerProjectSelection{
		Engine:             engine,
		Model:              model,
		Effort:             effort,
		ContextWindow:      ctxWindow,
		AlwaysThinking:     alwaysThinking,
		Ultracode:          ultracode,
		ProviderInstanceID: providerInstanceID,
	}.normalized()
	if blk.SessionID == "" {
		pv.composerSelProject = projectID
		pv.composerSelApplied = fullSel.clone()
	} else if pv.composerSelProject == projectID {
		// Keep the switch-time diff honest for an empty session that already
		// carries this project's selection.
		pv.composerSelApplied = paneComposerProjectSelection(pv)
	}
	a.setComposerSelectionForProjectFull(projectID, fullSel)
}

// codexValidComposerModel keeps a remembered model only while the daemon still
// offers it. Before the model list loads, the remembered value passes through.
func (a *app) agentValidComposerModel(model string) string {
	return a.agentValidComposerModelForServer(localServerID, model)
}

func (a *app) agentValidComposerModelForServer(serverID, model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return model
	}
	sid := normalizeServerID(serverID)
	st, loaded := a.codexStatusForServer(sid)
	if !loaded || len(st.Models) == 0 {
		return model
	}
	if _, ok := a.modelOptionForEngine(sid, agentsvc.EngineCodex, model); ok {
		return model
	}
	return ""
}

// codexValidComposerEffort keeps a remembered effort only while the model
// supports it, and before the model list loads.
func (a *app) agentValidComposerEffort(model, effort string) string {
	return a.agentValidComposerEffortForServer(localServerID, model, effort)
}

func (a *app) agentValidComposerEffortForServer(serverID, model, effort string) string {
	effort = strings.TrimSpace(effort)
	if effort == "" {
		return effort
	}
	sid := normalizeServerID(serverID)
	st, loaded := a.codexStatusForServer(sid)
	if !loaded || len(st.Models) == 0 {
		return effort
	}
	for _, opt := range a.effortSelectOptionsForEngine(a.msg(), sid, agentsvc.EngineCodex, model) {
		if opt.Value == effort {
			return effort
		}
	}
	return ""
}
