package chat

import (
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	sidebarui "kong/internal/ui/chat/sidebar"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	ComposerScopeFavorites      = "favorites"
	ComposerScopeOrchestration  = "orchestration"
	OrchestrationIDOrchestrator = "orchestrator"
)

type ComposerAgentSpec struct {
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
// A side chat can switch until its first message is sent. Started side chats,
// Creation Mode sessions, bot chats and provider-native subagents stay pinned.
func (a *Controller) CanSwitchPaneEngine(blk *kit.UIBlock) bool {
	if kit.IsDraftSideChatBlock(blk) {
		if pv := a.State.Panes[blk.ID]; pv != nil && pv.Creating.CreatingSession {
			return false
		}
		parent, ok := a.AgentFindSession(blk.OwnerSessionID)
		return ok && !parent.IsCreation()
	}
	if blk == nil || blk.SessionID == "" {
		return true
	}
	sess, ok := a.AgentFindSession(blk.SessionID)
	if !ok {
		return true
	}
	return !sess.IsHiddenChild() && !sess.IsCreation() && !sess.IsProviderNativeSubagent() && !sess.IsBotChat()
}

func (a *Controller) effectivePaneEngine(blk *kit.UIBlock, pv *PaneView) string {
	if kit.IsDraftSideChatBlock(blk) {
		if draft, ok := a.Host.Companion().DraftSideChatPreviewSession(blk.ID); ok {
			return draft.EffectiveUserSelectionEngine()
		}
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.AgentFindSession(blk.SessionID); ok {
			if !a.CanSwitchPaneEngine(blk) {
				return sess.EffectiveEngine()
			}
			if pv != nil && strings.TrimSpace(pv.PickerUI.EngineOverride) != "" {
				return agentproto.NormalizeEngine(pv.PickerUI.EngineOverride)
			}
			return sess.EffectiveUserSelectionEngine()
		}
	}
	if pv != nil && strings.TrimSpace(pv.PickerUI.EngineOverride) != "" {
		return agentproto.NormalizeEngine(pv.PickerUI.EngineOverride)
	}
	return a.DefaultEngineForServer(a.paneExecutionServerID(blk, pv))
}

// DefaultEngineForServer is the engine a new session on a host starts with:
// Codex, or the first installed engine when Codex is missing there.
func (a *Controller) DefaultEngineForServer(sid string) string {
	if codexInst, codexKnown := a.Host.EngineInstalledStatusForServer(sid, agentproto.EngineCodex); codexKnown && !codexInst {
		if claudeInst, _ := a.Host.EngineInstalledStatusForServer(sid, agentproto.EngineClaude); claudeInst {
			return agentproto.EngineClaude
		}
		if agyInst, _ := a.Host.EngineInstalledStatusForServer(sid, agentproto.EngineAntigravity); agyInst {
			return agentproto.EngineAntigravity
		}
		for _, drv := range []string{
			agentproto.EngineCursor,
			agentproto.EnginePi,
			agentproto.EngineOpenCode,
			agentproto.EngineGrok,
			agentproto.EngineKimi,
		} {
			if inst, _ := a.Host.EngineInstalledStatusForServer(sid, drv); inst {
				return drv
			}
		}
	}
	return agentproto.EngineCodex
}

func (a *Controller) sessionBoundPaneForSelection(sessionID string) (*kit.UIBlock, *PaneView) {
	if a == nil || sessionID == "" || a.Host == nil {
		return nil, nil
	}
	wl := a.Host.EnsureLayout()
	if wl == nil {
		return nil, nil
	}
	matchBlock := func(id string) (*kit.UIBlock, *PaneView) {
		if id == "" {
			return nil, nil
		}
		blk := wl.Blocks[id]
		if blk == nil || blk.Kind != kit.BlockKindAgentChat || blk.SessionID != sessionID {
			return nil, nil
		}
		pv := a.State.Panes[blk.ID]
		if pv == nil {
			return nil, nil
		}
		return blk, pv
	}
	activeWin := wl.ActiveWindow()
	if activeWin != nil {
		if blk, pv := matchBlock(activeWin.FocusedBlockID); blk != nil {
			return blk, pv
		}
		for _, layer := range activeWin.Layers {
			var ids []string
			kit.CollectLeafBlockIDs(layer.Layout, &ids)
			for _, id := range ids {
				if blk, pv := matchBlock(id); blk != nil {
					return blk, pv
				}
			}
		}
	}
	for _, win := range wl.Windows {
		if win == nil || win == activeWin {
			continue
		}
		if blk, pv := matchBlock(win.FocusedBlockID); blk != nil {
			return blk, pv
		}
		for _, layer := range win.Layers {
			var ids []string
			kit.CollectLeafBlockIDs(layer.Layout, &ids)
			for _, id := range ids {
				if blk, pv := matchBlock(id); blk != nil {
					return blk, pv
				}
			}
		}
	}
	var bestBlk *kit.UIBlock
	var bestPV *PaneView
	for id := range wl.Blocks {
		blk, pv := matchBlock(id)
		if blk == nil {
			continue
		}
		if bestBlk == nil || blk.ID < bestBlk.ID {
			bestBlk, bestPV = blk, pv
		}
	}
	return bestBlk, bestPV
}

func (a *Controller) sessionEffectiveSelection(sess agentproto.Session) (effEngine, effModel, effEffort string, blk *kit.UIBlock) {
	if a != nil {
		if latest, ok := a.AgentFindSession(sess.ID); ok {
			sess = latest
		}
	}
	baseProfile := sess.EffectiveUserSelection()
	baseEngine := agentproto.EngineForProfile(baseProfile)
	effEngine = baseEngine
	if sess.IsProviderNativeSubagent() {
		return effEngine, strings.TrimSpace(baseProfile.Model), strings.TrimSpace(baseProfile.Effort), nil
	}
	var pv *PaneView
	if a != nil {
		blk, pv = a.sessionBoundPaneForSelection(sess.ID)
	}
	var engOv, modOv, effOv string
	if pv != nil {
		engOv = strings.TrimSpace(pv.PickerUI.EngineOverride)
		modOv = strings.TrimSpace(pv.PickerUI.ModelOverride)
		effOv = strings.TrimSpace(pv.PickerUI.EffortOverride)
	} else if a != nil {
		if sv := a.State.Sessions[sess.ID]; sv != nil && sv.SavedPane.HasSavedPaneState {
			engOv = strings.TrimSpace(sv.SavedPane.SavedEngineOverride)
			modOv = strings.TrimSpace(sv.SavedPane.SavedModelOverride)
			effOv = strings.TrimSpace(sv.SavedPane.SavedEffortOverride)
		}
	}
	canSwitch := !sess.IsHiddenChild() && !sess.IsCreation() && !sess.IsProviderNativeSubagent()
	if canSwitch && engOv != "" {
		effEngine = agentproto.NormalizeEngine(engOv)
	}
	sameEngine := effEngine == baseEngine
	effModel = modOv
	if effModel == "" && sameEngine {
		effModel = strings.TrimSpace(baseProfile.Model)
	}
	effEffort = effOv
	if effEffort == "" && sameEngine {
		effEffort = strings.TrimSpace(baseProfile.Effort)
	}
	return effEngine, effModel, effEffort, blk
}

// AgentSessionEffectiveEngine returns the effective engine for sess, including any staged pane override.
func (a *Controller) AgentSessionEffectiveEngine(sess agentproto.Session) string {
	effEngine, _, _, _ := a.sessionEffectiveSelection(sess)
	return effEngine
}

// AgentSessionSelectionDisplay resolves the display engine, model label, effort, and orchestrator state for sess.
func (a *Controller) AgentSessionSelectionDisplay(tx locales.Messages, sess agentproto.Session) sidebarui.SessionSelectionDisplay {
	if a != nil {
		if latest, ok := a.AgentFindSession(sess.ID); ok {
			sess = latest
		}
	}
	effEngine, effModel, effEffort, blk := a.sessionEffectiveSelection(sess)
	if a != nil {
		sv := a.State.Sessions[sess.ID]
		if orc := a.EffectiveSessionOrchestrator(sv, sess); orc != nil && orc.Enabled {
			return sidebarui.SessionSelectionDisplay{
				Engine:       effEngine,
				Orchestrator: true,
			}
		}
	}
	sid := kit.AgentSessionServerID(sess)
	if a != nil && a.Host != nil {
		sid = a.sessionExecutionServerID(sess)
		if sid == gateway.LocalServerID && blk != nil {
			sid = a.paneExecutionServerID(blk, a.State.Panes[blk.ID])
		}
	}
	modelLabel := a.agentComposerModelDisplayLabel(tx, sid, effEngine, effModel)
	shownEffort := effEffort
	if shownEffort == "" && a != nil && a.Host != nil {
		shownEffort = a.Host.DefaultEffortForEngineModel(sid, effEngine, effModel)
	}
	return sidebarui.SessionSelectionDisplay{
		Engine:     effEngine,
		ModelLabel: modelLabel,
		Effort:     shownEffort,
	}
}

func (a *Controller) agentApplyModelOverrideForEngine(tx locales.Messages, serverID, engine string, pv *PaneView, modelID string) {
	if pv == nil {
		return
	}
	pv.PickerUI.ModelOverride = modelID
	if pv.PickerUI.EffortOverride != "" {
		valid := false
		for _, opt := range a.Host.EffortSelectOptionsForEngine(tx, serverID, engine, modelID) {
			if opt.Value == pv.PickerUI.EffortOverride {
				valid = true
				break
			}
		}
		if !valid {
			pv.PickerUI.EffortOverride = ""
		}
	}
}

// availableComposerAgents returns the ordered catalog of interactive coding agents
// installed on serverID (keeping Codex as fallback until status is known).
func (a *Controller) AvailableComposerAgents(tx locales.Messages, serverID string) []ComposerAgentSpec {
	sid := pathfmt.NormalizeServerID(serverID)
	sc := a.Host
	codexInstalled, codexKnown := sc.EngineInstalledStatusForServer(sid, agentproto.EngineCodex)
	claudeInstalled, _ := sc.EngineInstalledStatusForServer(sid, agentproto.EngineClaude)
	agyInstalled, _ := sc.EngineInstalledStatusForServer(sid, agentproto.EngineAntigravity)

	out := make([]ComposerAgentSpec, 0, 8)
	if codexInstalled || !codexKnown {
		out = append(out, ComposerAgentSpec{
			ID:        agentproto.EngineCodex,
			Label:     tx.ComposerEngineCodex(),
			Icon:      kit.CodexBrandIcon,
			Installed: codexInstalled,
		})
	}
	if claudeInstalled {
		out = append(out, ComposerAgentSpec{
			ID:        agentproto.EngineClaude,
			Label:     tx.ComposerEngineClaude(),
			Icon:      kit.ClaudeCodeBrandIcon,
			Installed: true,
		})
	}
	if agyInstalled {
		out = append(out, ComposerAgentSpec{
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
			out = append(out, ComposerAgentSpec{
				ID:        drv,
				Label:     sc.EngineDisplayLabel(tx, drv),
				Icon:      kit.EngineBrandIcon(drv),
				Installed: true,
			})
		}
	}
	if fakeInstalled, _ := sc.EngineInstalledStatusForServer(sid, agentproto.EngineFake); fakeInstalled {
		out = append(out, ComposerAgentSpec{
			ID:        agentproto.EngineFake,
			Label:     tx.ComposerEngineFake(),
			Icon:      kit.EngineBrandIcon(agentproto.EngineFake),
			Installed: true,
		})
	}
	if len(out) == 0 {
		out = append(out, ComposerAgentSpec{
			ID:        agentproto.EngineCodex,
			Label:     tx.ComposerEngineCodex(),
			Icon:      kit.CodexBrandIcon,
			Installed: false,
		})
	}
	return out
}

func (a *Controller) SelectComposerEngineAndModel(
	tx locales.Messages, blk *kit.UIBlock, pv *PaneView, serverID, targetEngine, modelVal string, closePopover bool,
) {
	if pv == nil {
		return
	}
	if strings.EqualFold(strings.TrimSpace(targetEngine), ComposerScopeOrchestration) {
		a.SelectComposerOrchestration(blk, pv, modelVal, closePopover)
		return
	}
	if a.composerSwitchInterruptsActiveTurn(blk, pv, targetEngine, modelVal) {
		a.requestAgentSwitchConfirm(blk, pv, serverID, targetEngine, modelVal, closePopover)
		return
	}
	a.applyComposerEngineAndModelSelection(tx, blk, pv, serverID, targetEngine, modelVal, closePopover)
}

// applyComposerSelectionReset clears every picker override so the composer falls
// back to the newest persisted selection. A staged PendingSelection is preserved
// instead of being cancelled by an explicit live-engine write.
func (a *Controller) applyComposerSelectionReset(blk *kit.UIBlock, pv *PaneView) {
	if pv == nil {
		return
	}
	pv.PickerUI.EngineOverride = ""
	pv.PickerUI.ModelOverride = ""
	pv.PickerUI.EffortOverride = ""
	pv.PickerUI.ContextWindowOverride = ""
	pv.AlwaysThinkingOverride = nil
	pv.UltracodeOverride = nil
	pv.ProviderInstanceOverride = ""
	a.AgentRememberComposerSelection(blk, pv)
	a.agentSyncSessionSelectionIfEligible(blk, pv)
	pv.PickerUI.ModelPickerOpen = false
	pv.PickerUI.ModelPickerQuery = ""
	pv.PickerUI.ModelListOpen = false
	a.Host.InvalidateAllWindows()
}

func (a *Controller) applyComposerEngineAndModelSelection(
	tx locales.Messages, blk *kit.UIBlock, pv *PaneView, serverID, targetEngine, modelVal string, closePopover bool,
) {
	if pv == nil {
		return
	}
	pv.PendingOrchestrationID = ""
	if blk != nil && blk.SessionID != "" {
		sv := a.State.Sessions[blk.SessionID]
		sess, _ := a.AgentFindSession(blk.SessionID)
		if orc := a.EffectiveSessionOrchestrator(sv, sess); orc != nil && orc.Enabled {
			a.TriggerOrchestratorDisable(blk.SessionID, sv)
		}
	}
	normEngine := agentproto.NormalizeEngine(targetEngine)
	curEngine := a.effectivePaneEngine(blk, pv)
	if normEngine != curEngine {
		if !a.CanSwitchPaneEngine(blk) {
			return
		}
		if blk != nil && blk.SessionID != "" {
			if sess, ok := a.AgentFindSession(blk.SessionID); ok && sess.EffectiveUserSelectionEngine() == normEngine {
				pv.PickerUI.EngineOverride = ""
			} else {
				pv.PickerUI.EngineOverride = normEngine
			}
		} else {
			pv.PickerUI.EngineOverride = normEngine
		}
		if normEngine == agentproto.EngineAntigravity && pv.PickerUI.FastMode {
			a.AgentSetPaneFastMode(pv, false)
		}
	} else if a.CanSwitchPaneEngine(blk) {
		if blk != nil && blk.SessionID != "" {
			if sess, ok := a.AgentFindSession(blk.SessionID); ok && sess.EffectiveUserSelectionEngine() == normEngine {
				pv.PickerUI.EngineOverride = ""
			} else {
				pv.PickerUI.EngineOverride = normEngine
			}
		} else {
			pv.PickerUI.EngineOverride = normEngine
		}
	}

	sc := a.Host
	pv.PickerUI.ModelOverride = modelVal
	if normEngine != agentproto.EngineClaude {
		pv.PickerUI.ContextWindowOverride = ""
		pv.AlwaysThinkingOverride = nil
		pv.UltracodeOverride = nil
		pv.ProviderInstanceOverride = ""
	} else if modOpt, ok := sc.ModelOptionForEngine(serverID, normEngine, modelVal); ok {
		if pv.PickerUI.ContextWindowOverride != "" && !slices.Contains(modOpt.ContextWindows, "1m") {
			pv.PickerUI.ContextWindowOverride = ""
		}
		if pv.AlwaysThinkingOverride != nil && !modOpt.SupportsThinkingToggle {
			pv.AlwaysThinkingOverride = nil
		}
		if pv.UltracodeOverride != nil && !modOpt.SupportsUltracodeMode() {
			pv.UltracodeOverride = nil
		}
	}
	if pv.PickerUI.EffortOverride != "" {
		valid := false
		for _, opt := range sc.EffortSelectOptionsForEngine(tx, serverID, normEngine, modelVal) {
			if opt.Value == pv.PickerUI.EffortOverride {
				valid = true
				break
			}
		}
		if !valid {
			pv.PickerUI.EffortOverride = ""
		}
	}
	a.AgentRememberComposerSelection(blk, pv)
	a.agentSyncSessionSelectionExplicitEngine(blk, pv)
	pv.PickerUI.ModelPickerQuery = ""
	pv.PickerUI.ModelListOpen = false
	if closePopover {
		pv.PickerUI.ModelPickerOpen = false
	}
	a.Host.InvalidateAllWindows()
}

func (a *Controller) FavoriteComposerModelRows(
	tx locales.Messages, serverID string, canSwitch bool, activeEngine string,
) []composerModelRowItem {
	sid := pathfmt.NormalizeServerID(serverID)
	sc := a.Host
	agents := a.AvailableComposerAgents(tx, sid)
	knownAgent := make(map[string]ComposerAgentSpec, len(agents))
	for _, ag := range agents {
		knownAgent[ag.ID] = ag
	}

	var selectable []composerModelRowItem
	var locked []composerModelRowItem
	seen := make(map[string]bool)

	for _, raw := range a.gwMgr.FavoriteModelsForServer(sid) {
		eng, slug, ok := prefs.ParseFavoriteModelEntry(raw)
		if !ok {
			continue
		}
		ag, supported := knownAgent[eng]
		if !supported {
			if sid != gateway.LocalServerID && kit.IsSecondaryOptionalCLIDriver(eng) {
				_, _ = a.gwMgr.ExternalCLIBinaryStateForServer(sid, eng)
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
		if sid != gateway.LocalServerID && !catalogLoaded {
			continue
		}
		opts := sc.ModelSelectOptionsForEngine(tx, sid, eng)
		// opts always contains the leading "" (Default Model) option; real models start at len > 1.
		hasRealModels := len(opts) > 1
		if catalogLoaded && !hasRealModels {
			keepPending := false
			switch eng {
			case agentproto.EngineAntigravity:
				if st, ok := a.AntigravityStatusForServer(sid); ok && st.Installed && st.Account.SignedIn && sid == gateway.LocalServerID && catalogLoading {
					keepPending = true
				}
			case agentproto.EngineClaude:
				if clSt, ok := sc.ClaudeStatusForServer(sid); ok && clSt.Installed && clSt.AuthStatus != agentproto.ClaudeAuthStatusUnauthenticated && (catalogLoading || !clSt.Probed) {
					keepPending = true
				}
			case agentproto.EngineCodex:
				keepPending = sid == gateway.LocalServerID && catalogLoading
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

func (a *Controller) agentComposerModelRows(tx locales.Messages, serverID, engine string) []composerModelRowItem {
	normEngine := agentproto.NormalizeEngine(engine)
	sc := a.Host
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

func (a *Controller) searchComposerModelRows(
	tx locales.Messages, serverID, query, preferredScope, activeEngine string, canSwitch bool,
) []composerModelRowItem {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	sc := a.Host
	agents := a.AvailableComposerAgents(tx, serverID)
	ordered := make([]ComposerAgentSpec, 0, len(agents))
	firstID := preferredScope
	if firstID == "" || firstID == ComposerScopeFavorites {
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
