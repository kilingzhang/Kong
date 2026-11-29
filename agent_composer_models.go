package main

import (
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	composerScopeFavorites      = "favorites"
	composerScopeOrchestration  = "orchestration"
	orchestrationIDOrchestrator = "orchestrator"
)

type composerAgentSpec struct {
	ID        string
	Label     string
	Icon      kit.IconRef
	Installed bool
}

type composerModelRowItem struct {
	Engine          string
	AgentLabel      string
	AgentIcon       kit.IconRef
	Value           string
	Label           string
	Subtitle        string
	Modalities      []string
	ShowAgent       bool
	LockedOther     bool
	IsOrchestration bool
}

// canSwitchPaneEngine reports whether the pane can switch agents/engines in place.
// Drafts and all normal sessions (including started sessions with existing turns) support
// in-session engine switching via ProviderSwitchService + context handoff (matching T3 Code).
// Hidden child sessions, Creation Mode sessions, and provider-native subagents stay pinned.
func (a *app) canSwitchPaneEngine(blk *UIBlock) bool {
	if kit.IsDraftSideChatBlock(blk) {
		return false
	}
	if blk == nil || blk.SessionID == "" {
		return true
	}
	sess, ok := a.agentFindSession(blk.SessionID)
	if !ok {
		return true
	}
	return !sess.IsHiddenChild() && !sess.IsCreation() && !sess.IsProviderNativeSubagent()
}

func (a *app) effectivePaneEngine(blk *UIBlock, pv *agentPaneView) string {
	if kit.IsDraftSideChatBlock(blk) {
		if parent, ok := a.agentFindSession(blk.OwnerSessionID); ok {
			return parent.EffectiveEngine()
		}
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			if !a.canSwitchPaneEngine(blk) {
				return sess.EffectiveEngine()
			}
			if pv != nil && strings.TrimSpace(pv.pickerUI.engineOverride) != "" {
				return agentproto.NormalizeEngine(pv.pickerUI.engineOverride)
			}
			return sess.EffectiveEngine()
		}
	}
	if pv != nil && strings.TrimSpace(pv.pickerUI.engineOverride) != "" {
		return agentproto.NormalizeEngine(pv.pickerUI.engineOverride)
	}
	sid := a.blockWorkspaceServerID(blk)
	if blk == nil || blk.SessionID == "" || sid == localServerID {
		if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
			sid, _ = splitServerEntityID(proj.ID)
		}
	}
	if codexInst, codexKnown := a.settingsCtrl().EngineInstalledStatusForServer(sid, agentproto.EngineCodex); codexKnown && !codexInst {
		if claudeInst, _ := a.settingsCtrl().EngineInstalledStatusForServer(sid, agentproto.EngineClaude); claudeInst {
			return agentproto.EngineClaude
		}
		if agyInst, _ := a.settingsCtrl().EngineInstalledStatusForServer(sid, agentproto.EngineAntigravity); agyInst {
			return agentproto.EngineAntigravity
		}
		for _, drv := range []string{
			agentproto.EngineCursor,
			agentproto.EnginePi,
			agentproto.EngineOpenCode,
			agentproto.EngineGrok,
			agentproto.EngineKimi,
		} {
			if inst, _ := a.settingsCtrl().EngineInstalledStatusForServer(sid, drv); inst {
				return drv
			}
		}
	}
	return agentproto.EngineCodex
}

func (a *app) agentApplyModelOverrideForEngine(tx locales.Messages, serverID, engine string, pv *agentPaneView, modelID string) {
	if pv == nil {
		return
	}
	pv.pickerUI.modelOverride = modelID
	if pv.pickerUI.effortOverride != "" {
		valid := false
		for _, opt := range a.settingsCtrl().EffortSelectOptionsForEngine(tx, serverID, engine, modelID) {
			if opt.Value == pv.pickerUI.effortOverride {
				valid = true
				break
			}
		}
		if !valid {
			pv.pickerUI.effortOverride = ""
		}
	}
}

// availableComposerAgents returns the ordered catalog of interactive coding agents
// installed on serverID (keeping Codex as fallback until status is known).
func (a *app) availableComposerAgents(tx locales.Messages, serverID string) []composerAgentSpec {
	sid := normalizeServerID(serverID)
	sc := a.settingsCtrl()
	codexInstalled, codexKnown := sc.EngineInstalledStatusForServer(sid, agentproto.EngineCodex)
	claudeInstalled, _ := sc.EngineInstalledStatusForServer(sid, agentproto.EngineClaude)
	agyInstalled, _ := sc.EngineInstalledStatusForServer(sid, agentproto.EngineAntigravity)

	out := make([]composerAgentSpec, 0, 8)
	if codexInstalled || !codexKnown {
		out = append(out, composerAgentSpec{
			ID:        agentproto.EngineCodex,
			Label:     tx.ComposerEngineCodex(),
			Icon:      kit.CodexBrandIcon,
			Installed: codexInstalled,
		})
	}
	if claudeInstalled {
		out = append(out, composerAgentSpec{
			ID:        agentproto.EngineClaude,
			Label:     tx.ComposerEngineClaude(),
			Icon:      kit.ClaudeCodeBrandIcon,
			Installed: true,
		})
	}
	if agyInstalled {
		out = append(out, composerAgentSpec{
			ID:        agentproto.EngineAntigravity,
			Label:     tx.ComposerEngineAntigravity(),
			Icon:      kit.AntigravityBrandIcon,
			Installed: true,
		})
	}
	for _, drv := range []string{
		agentproto.EngineCursor,
		agentproto.EnginePi,
		agentproto.EngineOpenCode,
		agentproto.EngineGrok,
		agentproto.EngineKimi,
	} {
		if installed, _ := sc.EngineInstalledStatusForServer(sid, drv); installed {
			out = append(out, composerAgentSpec{
				ID:        drv,
				Label:     sc.EngineDisplayLabel(tx, drv),
				Icon:      kit.EngineBrandIcon(drv),
				Installed: true,
			})
		}
	}
	if fakeInstalled, _ := sc.EngineInstalledStatusForServer(sid, agentproto.EngineFake); fakeInstalled {
		out = append(out, composerAgentSpec{
			ID:        agentproto.EngineFake,
			Label:     tx.ComposerEngineFake(),
			Icon:      kit.EngineBrandIcon(agentproto.EngineFake),
			Installed: true,
		})
	}
	if len(out) == 0 {
		out = append(out, composerAgentSpec{
			ID:        agentproto.EngineCodex,
			Label:     tx.ComposerEngineCodex(),
			Icon:      kit.CodexBrandIcon,
			Installed: false,
		})
	}
	return out
}

func (a *app) selectComposerEngineAndModel(
	tx locales.Messages, blk *UIBlock, pv *agentPaneView, serverID, targetEngine, modelVal string, closePopover bool,
) {
	if pv == nil {
		return
	}
	if strings.EqualFold(strings.TrimSpace(targetEngine), composerScopeOrchestration) {
		a.selectComposerOrchestration(blk, pv, modelVal, closePopover)
		return
	}
	pv.pendingOrchestrationID = ""
	if blk != nil && blk.SessionID != "" {
		sv := a.agent.sessions[blk.SessionID]
		sess, _ := a.agentFindSession(blk.SessionID)
		if orc := a.effectiveSessionOrchestrator(sv, sess); orc != nil && orc.Enabled {
			a.triggerOrchestratorDisable(blk.SessionID, sv)
		}
	}
	normEngine := agentproto.NormalizeEngine(targetEngine)
	curEngine := a.effectivePaneEngine(blk, pv)
	if normEngine != curEngine {
		if !a.canSwitchPaneEngine(blk) {
			return
		}
		if blk != nil && blk.SessionID != "" {
			if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.EffectiveEngine() == normEngine {
				pv.pickerUI.engineOverride = ""
			} else {
				pv.pickerUI.engineOverride = normEngine
			}
		} else {
			pv.pickerUI.engineOverride = normEngine
		}
		if normEngine == agentproto.EngineAntigravity && pv.pickerUI.fastMode {
			a.agentSetPaneFastMode(pv, false)
		}
	} else if a.canSwitchPaneEngine(blk) {
		if blk != nil && blk.SessionID != "" {
			if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.EffectiveEngine() == normEngine {
				pv.pickerUI.engineOverride = ""
			} else {
				pv.pickerUI.engineOverride = normEngine
			}
		} else {
			pv.pickerUI.engineOverride = normEngine
		}
	}

	sc := a.settingsCtrl()
	pv.pickerUI.modelOverride = modelVal
	if normEngine != agentproto.EngineClaude {
		pv.pickerUI.contextWindowOverride = ""
		pv.alwaysThinkingOverride = nil
		pv.ultracodeOverride = nil
		pv.providerInstanceOverride = ""
	} else if modOpt, ok := sc.ModelOptionForEngine(serverID, normEngine, modelVal); ok {
		if pv.pickerUI.contextWindowOverride != "" && !slices.Contains(modOpt.ContextWindows, "1m") {
			pv.pickerUI.contextWindowOverride = ""
		}
		if pv.alwaysThinkingOverride != nil && !modOpt.SupportsThinkingToggle {
			pv.alwaysThinkingOverride = nil
		}
		if pv.ultracodeOverride != nil && !modOpt.SupportsUltracodeMode() {
			pv.ultracodeOverride = nil
		}
	}
	if pv.pickerUI.effortOverride != "" {
		valid := false
		for _, opt := range sc.EffortSelectOptionsForEngine(tx, serverID, normEngine, modelVal) {
			if opt.Value == pv.pickerUI.effortOverride {
				valid = true
				break
			}
		}
		if !valid {
			pv.pickerUI.effortOverride = ""
		}
	}
	a.agentRememberComposerSelection(blk, pv)
	a.agentSyncSessionSelectionIfEligible(blk, pv)
	pv.pickerUI.modelPickerQuery = ""
	pv.pickerUI.modelListOpen = false
	if closePopover {
		pv.pickerUI.modelPickerOpen = false
	}
	a.invalidateAllWindows()
}

func (a *app) favoriteComposerModelRows(
	tx locales.Messages, serverID string, canSwitch bool, activeEngine string,
) []composerModelRowItem {
	sid := normalizeServerID(serverID)
	sc := a.settingsCtrl()
	agents := a.availableComposerAgents(tx, sid)
	knownAgent := make(map[string]composerAgentSpec, len(agents))
	for _, ag := range agents {
		knownAgent[ag.ID] = ag
	}

	var selectable []composerModelRowItem
	var locked []composerModelRowItem
	seen := make(map[string]bool)

	for _, raw := range a.gwMgr().FavoriteModelsForServer(sid) {
		eng, slug, ok := prefs.ParseFavoriteModelEntry(raw)
		if !ok {
			continue
		}
		ag, supported := knownAgent[eng]
		if !supported {
			if sid != localServerID && kit.IsSecondaryOptionalCLIDriver(eng) {
				_, _ = a.gwMgr().ExternalCLIBinaryStateForServer(sid, eng)
			}
			continue
		}
		if inst, known := sc.EngineInstalledStatusForServer(sid, eng); known && !inst {
			continue
		}
		dedupKey := eng + ":" + strings.ToLower(slug)
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true

		catalogLoaded := sc.ModelCatalogLoadedForEngine(sid, eng)
		catalogLoading := sc.ModelCatalogLoadingForEngine(sid, eng)
		if sid != localServerID && !catalogLoaded {
			continue
		}
		opts := sc.ModelSelectOptionsForEngine(tx, sid, eng)
		// opts always contains the leading "" (Default Model) option; real models start at len > 1.
		hasRealModels := len(opts) > 1
		if catalogLoaded && !hasRealModels {
			keepPending := false
			switch eng {
			case agentproto.EngineAntigravity:
				if st, ok := a.antigravityStatusForServer(sid); ok && st.Installed && st.Account.SignedIn && sid == localServerID && catalogLoading {
					keepPending = true
				}
			case agentproto.EngineClaude:
				if clSt, ok := sc.ClaudeStatusForServer(sid); ok && clSt.Installed && clSt.AuthStatus != agentproto.ClaudeAuthStatusUnauthenticated && (catalogLoading || !clSt.Probed) {
					keepPending = true
				}
			case agentproto.EngineCodex:
				keepPending = sid == localServerID && catalogLoading
			}
			if !keepPending {
				continue
			}
		}

		label := slug
		matched := slug == ""
		if slug == "" {
			label = tx.AgentModelDefault()
		}
		for _, opt := range opts {
			if strings.EqualFold(opt.Value, slug) {
				slug = opt.Value
				label = opt.Label
				matched = true
				break
			}
		}
		allowGhostFilter := catalogLoaded && hasRealModels
		if allowGhostFilter && eng == agentproto.EngineClaude {
			// Before claude.refresh finishes probing, ClaudeModelsForServer falls back to
			// built-in Anthropic slugs only; do not hide custom-provider Claude favorites.
			if clSt, ok := sc.ClaudeStatusForServer(sid); ok && clSt.Installed && !clSt.Probed {
				allowGhostFilter = false
			}
		}
		if slug != "" && allowGhostFilter && !matched {
			// Skip ghost favorites from another machine that do not exist in this server's model catalog.
			continue
		}
		isLocked := !canSwitch && eng != activeEngine
		row := composerModelRowItem{
			Engine:      eng,
			AgentLabel:  ag.Label,
			AgentIcon:   ag.Icon,
			Value:       slug,
			Label:       label,
			Modalities:  sc.ModelModalitiesForEngine(sid, eng, slug),
			ShowAgent:   true,
			LockedOther: isLocked,
		}
		if isLocked {
			locked = append(locked, row)
		} else {
			selectable = append(selectable, row)
		}
	}
	return append(selectable, locked...)
}

func (a *app) agentComposerModelRows(tx locales.Messages, serverID, engine string) []composerModelRowItem {
	normEngine := agentproto.NormalizeEngine(engine)
	sc := a.settingsCtrl()
	if normEngine != agentproto.EngineCodex {
		if len(sc.ModelsForEngine(serverID, normEngine)) == 0 {
			return nil
		}
	} else {
		if inst, known := sc.EngineInstalledStatusForServer(serverID, agentproto.EngineCodex); known && !inst {
			return nil
		}
		if len(sc.ModelsForEngine(serverID, normEngine)) == 0 && sc.ModelCatalogLoadingForEngine(serverID, agentproto.EngineCodex) {
			return nil
		}
	}
	agLabel := sc.EngineDisplayLabel(tx, normEngine)
	agIcon := kit.EngineBrandIcon(normEngine)
	opts := sc.ModelSelectOptionsForEngine(tx, serverID, normEngine)
	rows := make([]composerModelRowItem, 0, len(opts))
	for _, opt := range opts {
		rows = append(rows, composerModelRowItem{
			Engine:     normEngine,
			AgentLabel: agLabel,
			AgentIcon:  agIcon,
			Value:      opt.Value,
			Label:      opt.Label,
			Modalities: sc.ModelModalitiesForEngine(serverID, normEngine, opt.Value),
		})
	}
	return rows
}

func (a *app) searchComposerModelRows(
	tx locales.Messages, serverID, query, preferredScope, activeEngine string, canSwitch bool,
) []composerModelRowItem {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	sc := a.settingsCtrl()
	agents := a.availableComposerAgents(tx, serverID)
	ordered := make([]composerAgentSpec, 0, len(agents))
	firstID := preferredScope
	if firstID == "" || firstID == composerScopeFavorites {
		firstID = activeEngine
	}
	for _, ag := range agents {
		if ag.ID == firstID && (canSwitch || ag.ID == activeEngine) {
			ordered = append(ordered, ag)
		}
	}
	for _, ag := range agents {
		if ag.ID != firstID && (canSwitch || ag.ID == activeEngine) {
			ordered = append(ordered, ag)
		}
	}

	var matches []composerModelRowItem
	for _, ag := range ordered {
		if ag.ID == agentproto.EngineCodex {
			if inst, known := sc.EngineInstalledStatusForServer(serverID, agentproto.EngineCodex); known && !inst {
				continue
			}
		} else if len(sc.ModelsForEngine(serverID, ag.ID)) == 0 {
			continue
		}
		agMatch := strings.Contains(strings.ToLower(ag.Label), q) || strings.Contains(strings.ToLower(ag.ID), q)
		for _, opt := range sc.ModelSelectOptionsForEngine(tx, serverID, ag.ID) {
			if !agMatch &&
				!strings.Contains(strings.ToLower(opt.Label), q) &&
				!strings.Contains(strings.ToLower(opt.Value), q) {
				continue
			}
			matches = append(matches, composerModelRowItem{
				Engine:     ag.ID,
				AgentLabel: ag.Label,
				AgentIcon:  ag.Icon,
				Value:      opt.Value,
				Label:      opt.Label,
				Modalities: sc.ModelModalitiesForEngine(serverID, ag.ID, opt.Value),
				ShowAgent:  len(ordered) > 1,
			})
		}
	}
	return matches
}
