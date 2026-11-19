package main

import (
	"strings"

	"kong/internal/agentsvc"
)

// syncDraftComposerSelection points a draft pane's model, effort, and access
// mode at the project it now composes for, and remembers the outgoing
// project's selection on the way.
func (a *app) syncDraftComposerSelection(blk *UIBlock, pv *agentPaneView, projectID string) {
	a.syncComposerSelectionForProject(blk, pv, projectID, false)
}

// syncEmptySessionComposerSelection does the same for an untouched empty
// session, which shows the same New Session surface as a draft.
func (a *app) syncEmptySessionComposerSelection(blk *UIBlock, pv *agentPaneView, projectID string) {
	a.syncComposerSelectionForProject(blk, pv, projectID, true)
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
		(pv.engineOverride != "" || pv.modelOverride != "" || pv.effortOverride != "" || pv.sandboxOverride != "") {
		// An empty session that already carries an explicit selection keeps it;
		// the project memory only fills a fresh New Session surface.
		pv.composerSelProject = projectID
		pv.composerSelApplied = composerProjectSelection{Engine: pv.engineOverride, Model: pv.modelOverride, Effort: pv.effortOverride, Sandbox: pv.sandboxOverride}
		return
	}
	if pv.composerSelProject == projectID {
		// Heal a pane that lost part of its overrides without a user action:
		// a stale session unbind, or a remembered model that was missing from
		// a partial model list at startup. A pane that still matches the
		// stored selection minus the dropped values is safe to re-apply;
		// anything else is a newer user choice and stays untouched.
		if sel, ok := a.composerSelectionForProject(projectID); ok {
			cur := composerProjectSelection{Engine: pv.engineOverride, Model: pv.modelOverride, Effort: pv.effortOverride, Sandbox: pv.sandboxOverride}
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
	cur := composerProjectSelection{Engine: pv.engineOverride, Model: pv.modelOverride, Effort: pv.effortOverride, Sandbox: pv.sandboxOverride}
	if cur == pv.composerSelApplied {
		return
	}
	a.setComposerSelectionForProjectWithEngine(pv.composerSelProject, cur.Engine, cur.Model, cur.Effort, cur.Sandbox)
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
		!matches(pane.Model, stored.Model) || !matches(pane.Effort, stored.Effort) || !matches(pane.Sandbox, stored.Sandbox) {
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
		pv.sandboxOverride = ""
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
	if engine == agentsvc.EngineAntigravity {
		if sel.Model != "" {
			if _, ok := a.modelOptionForEngine(sid, engine, sel.Model); ok {
				model = sel.Model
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
	} else {
		model = a.agentValidComposerModel(sel.Model)
		effort = a.agentValidComposerEffort(model, sel.Effort)
	}
	pv.modelOverride = model
	pv.effortOverride = effort
	pv.sandboxOverride = strings.TrimSpace(sel.Sandbox)
	if pv.sandboxOverride != "" {
		pv.sandboxOverride = agentsvc.NormalizeRuntimeMode(pv.sandboxOverride)
	}
	pv.composerSelApplied = composerProjectSelection{Engine: engine, Model: model, Effort: pv.effortOverride, Sandbox: pv.sandboxOverride}
}

// codexRememberComposerSelection stores the pane's current selection under the
// project it composes for, so the next visit restores it. In a session the
// session's own model, effort, and access stand in for unset overrides, so the
// project remembers what the footer actually shows.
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
	sandbox := pv.sandboxOverride
	if blk.SessionID != "" {
		sess, ok := a.agentFindSession(blk.SessionID)
		if !ok {
			return
		}
		projectID = sess.ProjectID
		if engine == "" {
			engine = sess.EffectiveEngine()
		}
		if model == "" {
			model = sess.UserSelection.Model
		}
		if effort == "" {
			effort = sess.UserSelection.Effort
		}
		if sandbox == "" && strings.TrimSpace(sess.RuntimeMode) != "" {
			sandbox = agentsvc.NormalizeRuntimeMode(sess.RuntimeMode)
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
	normStoredEngine := ""
	if strings.TrimSpace(engine) != "" && agentsvc.NormalizeEngine(engine) != agentsvc.EngineCodex {
		normStoredEngine = agentsvc.NormalizeEngine(engine)
	}
	if blk.SessionID == "" {
		pv.composerSelProject = projectID
		pv.composerSelApplied = composerProjectSelection{Engine: normStoredEngine, Model: model, Effort: effort, Sandbox: sandbox}
	} else if pv.composerSelProject == projectID {
		// Keep the switch-time diff honest for an empty session that already
		// carries this project's selection.
		pv.composerSelApplied = composerProjectSelection{Engine: normStoredEngine, Model: pv.modelOverride, Effort: pv.effortOverride, Sandbox: pv.sandboxOverride}
	}
	a.setComposerSelectionForProjectWithEngine(projectID, normStoredEngine, model, effort, sandbox)
}

// codexValidComposerModel keeps a remembered model only while the daemon still
// offers it. Before the model list loads, the remembered value passes through.
func (a *app) agentValidComposerModel(model string) string {
	model = strings.TrimSpace(model)
	if model == "" || !a.agent.daemonLoaded || len(a.agent.daemon.Models) == 0 {
		return model
	}
	if _, ok := a.agentModelOption(model); ok {
		return model
	}
	return ""
}

// codexValidComposerEffort keeps a remembered effort only while the model
// supports it, and before the model list loads.
func (a *app) agentValidComposerEffort(model, effort string) string {
	effort = strings.TrimSpace(effort)
	if effort == "" || !a.agent.daemonLoaded || len(a.agent.daemon.Models) == 0 {
		return effort
	}
	for _, opt := range a.agentEffortSelectOptions(a.msg(), model) {
		if opt.Value == effort {
			return effort
		}
	}
	return ""
}
