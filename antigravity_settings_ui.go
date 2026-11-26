package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
)

type antigravitySettingsFormState struct {
	inited      bool
	lastSynced  agentsvc.AntigravityAuthConfig
	authMethod  string
	apiKeyDraft string
	gcpProject  string
	gcpLocation string
	callbackURL string
	busy        bool
	feedbackErr string
}

// canSwitchPaneEngine reports whether the pane can switch agents/engines in place.
// Drafts and all normal sessions (including started sessions with existing turns) support
// in-session engine switching via ProviderSwitchService + context handoff (matching T3 Code).
// Hidden child sessions, Creation Mode sessions, and provider-native subagents stay pinned.
func (a *app) canSwitchPaneEngine(blk *UIBlock) bool {
	if isDraftSideChatBlock(blk) {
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
	if isDraftSideChatBlock(blk) {
		if parent, ok := a.agentFindSession(blk.OwnerSessionID); ok {
			return parent.EffectiveEngine()
		}
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			if !a.canSwitchPaneEngine(blk) {
				return sess.EffectiveEngine()
			}
			if pv != nil && strings.TrimSpace(pv.engineOverride) != "" {
				return agentsvc.NormalizeEngine(pv.engineOverride)
			}
			return sess.EffectiveEngine()
		}
	}
	if pv != nil && strings.TrimSpace(pv.engineOverride) != "" {
		return agentsvc.NormalizeEngine(pv.engineOverride)
	}
	sid := a.blockWorkspaceServerID(blk)
	if sid == localServerID {
		if a.agent.daemonLoaded && a.agent.daemon.CodexPath == "" {
			if clSt, ok := a.claudeStatusForServer(localServerID); ok && clSt.Installed {
				return agentsvc.EngineClaude
			}
			if agySt, ok := a.antigravityStatusForServer(localServerID); ok && agySt.Installed {
				return agentsvc.EngineAntigravity
			}
		}
	}
	return agentsvc.EngineCodex
}

func (a *app) switchPaneEngine(blk *UIBlock, pv *agentPaneView, targetEngine string) {
	if pv == nil || !a.canSwitchPaneEngine(blk) {
		return
	}
	norm := agentsvc.NormalizeEngine(targetEngine)
	cur := a.effectivePaneEngine(blk, pv)
	if norm == cur && strings.TrimSpace(pv.engineOverride) == norm {
		return
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.EffectiveEngine() == norm {
			pv.engineOverride = ""
		} else {
			pv.engineOverride = norm
		}
	} else {
		pv.engineOverride = norm
	}
	pv.modelOverride = ""
	pv.effortOverride = ""
	pv.modelPickerQuery = ""
	if norm == agentsvc.EngineAntigravity && pv.fastMode {
		a.agentSetPaneFastMode(pv, false)
	}
	a.agentRememberComposerSelection(blk, pv)
	a.agentSyncSessionSelectionIfEligible(blk, pv)
	a.invalidateAllWindows()
}

func (a *app) antigravityModelsForServer(serverID string) []agentsvc.ModelOption {
	// Match T3 Code AntigravityProvider: never show hardcoded models when not installed or signed out.
	if st, ok := a.antigravityStatusForServer(serverID); ok && st.Installed && st.Account.SignedIn && len(st.Models) > 0 {
		return st.Models
	}
	return nil
}

func (a *app) codexModelsForServer(serverID string) []agentsvc.ModelOption {
	sid := normalizeServerID(serverID)
	if st, ok := a.codexStatusForServer(sid); ok {
		return st.Models
	}
	if sid == localServerID {
		return a.agent.daemon.Models
	}
	return nil
}

func (a *app) modelsForEngine(serverID, engine string) []agentsvc.ModelOption {
	switch norm := agentsvc.NormalizeEngine(engine); norm {
	case agentsvc.EngineAntigravity:
		return a.antigravityModelsForServer(serverID)
	case agentsvc.EngineClaude:
		return a.claudeModelsForServer(serverID)
	case agentsvc.EngineCodex:
		return a.codexModelsForServer(serverID)
	default:
		return a.externalEngineModelsForServer(serverID, norm)
	}
}

func (a *app) modelSelectOptionsForEngine(tx locales.Messages, serverID, engine string) []selectOption {
	norm := agentsvc.NormalizeEngine(engine)
	models := a.modelsForEngine(serverID, norm)
	opts := []selectOption{{Value: "", Label: tx.AgentModelDefault()}}
	for _, m := range models {
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = m.Model
		}
		opts = append(opts, selectOption{Value: m.Model, Label: name})
	}
	return opts
}

func (a *app) modelOptionForEngine(serverID, engine, modelID string) (agentsvc.ModelOption, bool) {
	norm := agentsvc.NormalizeEngine(engine)
	models := a.modelsForEngine(serverID, norm)
	if norm == agentsvc.EngineCodex {
		return agentsvc.FindModelOption(models, modelID)
	}
	if len(models) == 0 {
		return agentsvc.ModelOption{}, false
	}
	if strings.TrimSpace(modelID) == "" {
		for _, m := range models {
			if m.IsDefault {
				return m, true
			}
		}
		return models[0], true
	}
	for _, m := range models {
		if m.Model == modelID || m.ID == modelID {
			return m, true
		}
	}
	return agentsvc.ModelOption{}, false
}

func (a *app) defaultEffortForEngineModel(serverID, engine, modelID string) string {
	norm := agentsvc.NormalizeEngine(engine)
	if m, ok := a.modelOptionForEngine(serverID, norm, modelID); ok {
		if strings.TrimSpace(m.DefaultReasoningEffort) != "" {
			return strings.TrimSpace(m.DefaultReasoningEffort)
		}
		if norm == agentsvc.EngineCodex {
			return "medium"
		}
		if len(m.SupportedEfforts) > 0 {
			return m.SupportedEfforts[0]
		}
		return ""
	}
	if norm == agentsvc.EngineCodex {
		return "medium"
	}
	return ""
}

func (a *app) effortSelectOptionsForEngine(tx locales.Messages, serverID, engine, modelID string) []selectOption {
	norm := agentsvc.NormalizeEngine(engine)
	m, ok := a.modelOptionForEngine(serverID, norm, modelID)
	var efforts []string
	var customLabels map[string]string
	if norm == agentsvc.EngineCodex {
		efforts = []string{"low", "medium", "high", "xhigh"}
		if ok {
			if len(m.SupportedEfforts) > 0 {
				efforts = m.SupportedEfforts
			}
			customLabels = m.EffortLabels
		}
	} else {
		if !ok || len(m.SupportedEfforts) == 0 {
			return nil
		}
		efforts = m.SupportedEfforts
		customLabels = m.EffortLabels
	}
	seen := make(map[string]bool, len(efforts))
	out := make([]selectOption, 0, len(efforts))
	for _, raw := range efforts {
		e := strings.TrimSpace(raw)
		if e == "" || seen[e] {
			continue
		}
		seen[e] = true
		lbl := agentEffortLabel(tx, e)
		if customLabels != nil {
			if cl := strings.TrimSpace(customLabels[e]); cl != "" {
				lbl = cl
			}
		}
		out = append(out, selectOption{Value: e, Label: lbl})
	}
	return out
}

func (a *app) modelModalitiesForEngine(serverID, engine, modelID string) []string {
	norm := agentsvc.NormalizeEngine(engine)
	if norm == agentsvc.EngineCodex {
		m, ok := a.modelOptionForEngine(serverID, norm, strings.TrimSpace(modelID))
		if !ok || len(m.InputModalities) == 0 {
			return nil
		}
		seen := make(map[string]bool, len(m.InputModalities))
		out := make([]string, 0, len(m.InputModalities))
		for _, raw := range m.InputModalities {
			mod := strings.ToLower(strings.TrimSpace(raw))
			if mod == "" || seen[mod] {
				continue
			}
			seen[mod] = true
			out = append(out, mod)
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}
	if m, ok := a.modelOptionForEngine(serverID, norm, modelID); ok && len(m.InputModalities) > 0 {
		return m.InputModalities
	}
	return []string{"text", "image"}
}

func agentSupportsManualCompaction(engine string) bool {
	switch agentsvc.NormalizeEngine(engine) {
	case agentsvc.EngineCodex, agentsvc.EngineClaude, agentsvc.EnginePi:
		return true
	default:
		return false
	}
}

func agentSupportsNativeReview(engine string) bool {
	return agentsvc.NormalizeEngine(engine) == agentsvc.EngineCodex
}

func (a *app) antigravitySlashCommandsForServer(serverID string) []string {
	if st, ok := a.antigravityStatusForServer(serverID); ok && st.Installed && st.Account.SignedIn && len(st.SlashCommands) > 0 {
		return st.SlashCommands
	}
	return nil
}

// agentAntigravitySendBlockReason checks engine readiness before sending (Antigravity and Claude Code):
// blocks sending with a clear reason when the CLI is not installed, signed out,
// has no loaded model catalog, or references a saved model that is no longer available.
func (a *app) agentAntigravitySendBlockReason(tx locales.Messages, serverID, engine, modelID string) string {
	norm := agentsvc.NormalizeEngine(engine)
	if norm == agentsvc.EngineClaude {
		return a.agentClaudeSendBlockReason(tx, serverID, engine, modelID)
	}
	if norm != agentsvc.EngineAntigravity {
		return ""
	}
	st, loaded := a.antigravityStatusForServer(serverID)
	if !loaded {
		return ""
	}
	if !st.Installed {
		return tx.AgyStatusMissingBinary()
	}
	switch st.AuthState.Phase {
	case agentsvc.AntigravityAuthPhaseStarting:
		return tx.AgyStatusStartingAuth()
	case agentsvc.AntigravityAuthPhaseWaiting:
		return tx.AgyStatusWaitingAuth()
	case agentsvc.AntigravityAuthPhaseVerifying:
		return tx.AgyStatusVerifyingAuth()
	}
	if !st.Account.SignedIn {
		return tx.AgyStatusAuthRequired()
	}
	if len(st.Models) == 0 {
		return tx.AgySendBlockRefreshModels()
	}
	trimmed := strings.TrimSpace(modelID)
	if trimmed != "" {
		found := false
		for _, m := range st.Models {
			if m.Model == trimmed || m.ID == trimmed {
				found = true
				break
			}
		}
		if !found {
			return tx.AgySendBlockModelUnavailable()
		}
	}
	return ""
}

func (a *app) agentModelDisplayLabelForEngine(tx locales.Messages, serverID, engine, modelID string) string {
	opts := a.modelSelectOptionsForEngine(tx, serverID, engine)
	if modelID != "" {
		for _, opt := range opts {
			if opt.Value == modelID {
				return opt.Label
			}
		}
		return modelID
	}
	if defMod, ok := a.modelOptionForEngine(serverID, engine, ""); ok {
		if name := strings.TrimSpace(defMod.DisplayName); name != "" {
			return name
		}
		if strings.TrimSpace(defMod.Model) != "" {
			return defMod.Model
		}
	}
	return tx.AgentModelDefault()
}

func (a *app) agentApplyModelOverrideForEngine(tx locales.Messages, serverID, engine string, pv *agentPaneView, modelID string) {
	if pv == nil {
		return
	}
	pv.modelOverride = modelID
	if pv.effortOverride != "" {
		valid := false
		for _, opt := range a.effortSelectOptionsForEngine(tx, serverID, engine, modelID) {
			if opt.Value == pv.effortOverride {
				valid = true
				break
			}
		}
		if !valid {
			pv.effortOverride = ""
		}
	}
}

func (a *app) modelSupportsFastForEngine(serverID, engine, modelID string) bool {
	norm := agentsvc.NormalizeEngine(engine)
	if norm == agentsvc.EngineAntigravity || isSecondaryOptionalCLIDriver(norm) {
		return false
	}
	if m, ok := a.modelOptionForEngine(serverID, norm, modelID); ok {
		return m.SupportsFast()
	}
	return true
}

func (a *app) openSettingsCategory(catID string) {
	a.settings.navigate(settingsCategoryIndex(catID))
	switch catID {
	case "shortcuts":
		a.settings.navigateSubpage("shortcuts")
	case "notifications":
		a.settings.navigateSubpage("notifications")
	case "archive":
		a.settings.navigateSubpage("archive")
	case "worktrees":
		a.settings.navigateSubpage("worktrees")
	case "terminal":
		a.settings.navigateSubpage("terminal")
	case "logs", "labs":
		a.settings.navigateSubpage("system_advanced")
	}
	a.settings.showCategories = false
	a.shortcutSettingsDidNavigate()
	a.refreshActiveSettingsTargetData(false)
	a.openSettings()
}

func (a *app) agyFormForServer(serverID string) *antigravitySettingsFormState {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return &a.agent.agySettings
	}
	if r := a.remoteDeviceSettings(sid); r != nil {
		return &r.agyForm
	}
	return &a.agent.agySettings
}

func (a *app) runAntigravityAuthRPCForServer(serverID, method string, payload any, timeout time.Duration) {
	sid := normalizeServerID(serverID)
	form := a.agyFormForServer(sid)
	form.busy = true
	form.feedbackErr = ""
	a.invalidateAllWindows()

	if !a.hasControlBackendFor(sid) {
		form.busy = false
		a.invalidateAllWindows()
		return
	}
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var snap agentsvc.ProviderStatusSnapshot
		_, err := a.callServerNode(ctx, sid, method, payload, &snap)
		st, _ := agentsvc.DecodeProviderStatusDetail[agentsvc.AntigravityStatus](snap)
		apply := func() {
			if a.serverGenFor(sid) != gen {
				form.busy = false
				return
			}
			form.busy = false
			if err != nil {
				form.feedbackErr = err.Error()
			} else {
				form.feedbackErr = ""
				form.callbackURL = ""
				a.applyAntigravityStatus(sid, st)
			}
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	})
}

func (a *app) antigravityListExternalThreads(projectID string, done func(threads []agentsvc.ExternalThreadCandidate, err error)) {
	finish := func(threads []agentsvc.ExternalThreadCandidate, err error) {
		if done != nil {
			done(threads, err)
		}
	}
	sid := localServerID
	if projectID != "" {
		sid, _ = splitServerEntityID(projectID)
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentSyncOpTimeout)
		defer cancel()
		var out struct {
			Threads []agentsvc.ExternalThreadCandidate `json:"threads"`
		}
		_, err := a.callAgentRPC(ctx, sid, "provider.external_sessions.list", map[string]any{
			"driver":           agentsvc.EngineAntigravity,
			"project_id":       projectID,
			"include_archived": true,
		}, &out)
		a.agentRunOnMain(func() {
			if err != nil {
				finish(nil, err)
				return
			}
			if a.serverGenFor(sid) != gen {
				finish(nil, errors.New(a.msg().HistoryImportInterrupted()))
				return
			}
			finish(out.Threads, nil)
		})
	}()
}

func (a *app) antigravitySyncExternalThreads(projectID string, threadIDs []string, done func(imported int, err error)) {
	finish := func(imported int, err error) {
		if done != nil {
			done(imported, err)
		}
	}
	opKey := agentPendingOpKey(agentPendingSync, projectID)
	if opKey != "" && !a.beginAgentPendingOp(opKey, agentSyncOpTimeout, "") {
		finish(0, errors.New(a.msg().HistoryImportBusy()))
		return
	}
	complete := func(imported int, err error) {
		a.finishAgentPendingOp(opKey)
		finish(imported, err)
	}
	sid := localServerID
	if projectID != "" {
		sid, _ = splitServerEntityID(projectID)
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentSyncOpTimeout)
		defer cancel()
		var out struct {
			Imported int                    `json:"imported"`
			Index    agentsvc.IndexSnapshot `json:"index"`
		}
		params := map[string]any{
			"driver":           agentsvc.EngineAntigravity,
			"project_id":       projectID,
			"include_archived": true,
		}
		if threadIDs != nil {
			params["thread_ids"] = threadIDs
		}
		_, err := a.callAgentRPC(ctx, sid, "provider.external_sessions.sync", params, &out)
		a.agentRunOnMain(func() {
			if err != nil {
				complete(0, err)
				return
			}
			if a.serverGenFor(sid) == gen {
				a.recordServerAgentIndex(sid, out.Index)
				a.invalidateAllWindows()
			}
			complete(out.Imported, nil)
		})
	}()
}

const (
	composerScopeFavorites      = "favorites"
	composerScopeOrchestration  = "orchestration"
	orchestrationIDOrchestrator = "orchestrator"
)

type composerAgentSpec struct {
	ID        string
	Label     string
	Icon      iconRef
	Installed bool
}

type composerModelRowItem struct {
	Engine          string
	AgentLabel      string
	AgentIcon       iconRef
	Value           string
	Label           string
	Subtitle        string
	Modalities      []string
	ShowAgent       bool
	LockedOther     bool
	IsOrchestration bool
}

func engineBrandIcon(engine string) iconRef {
	switch normalizeFavoriteAgentID(engine) {
	case agentsvc.EngineAntigravity:
		return antigravityBrandIcon
	case "claudecode", "claude":
		return claudeCodeBrandIcon
	case "pi":
		return piBrandIcon
	case "opencode":
		return openCodeBrandIcon
	case "cursor":
		return cursorBrandIcon
	case "grok":
		return grokBrandIcon
	case "kimi":
		return kimiBrandIcon
	default:
		return codexBrandIcon
	}
}

func (a *app) engineDisplayLabel(tx locales.Messages, engine string) string {
	switch normalizeFavoriteAgentID(engine) {
	case agentsvc.EngineAntigravity:
		return tx.ComposerEngineAntigravity()
	case "claudecode", "claude":
		return tx.ComposerEngineClaude()
	case "pi":
		return tx.ComposerEnginePi()
	case "opencode":
		return tx.ComposerEngineOpenCode()
	case "cursor":
		return tx.ComposerEngineCursor()
	case "grok":
		return tx.ComposerEngineGrok()
	case "kimi":
		return tx.ComposerEngineKimi()
	default:
		return tx.ComposerEngineCodex()
	}
}

// availableComposerAgents returns the ordered catalog of interactive coding agents
// integrated into the Composer picker. Primary engines are always shown; installed
// optional CLI engines (Cursor, Pi, OpenCode, Grok, Kimi) appear automatically.
func (a *app) availableComposerAgents(tx locales.Messages, serverID string) []composerAgentSpec {
	sid := normalizeServerID(serverID)
	codexInstalled := true
	if st, ok := a.codexStatusForServer(sid); ok {
		codexInstalled = strings.TrimSpace(st.CodexPath) != ""
	} else if sid != localServerID {
		if r := a.remoteDeviceSettings(sid); r != nil && r.codexBinaryLoaded {
			codexInstalled = r.codexBinary.Installed
		}
	}
	claudeInstalled := false
	if clSt, ok := a.claudeStatusForServer(sid); ok {
		claudeInstalled = clSt.Installed
	} else if sid == localServerID {
		claudeInstalled = a.currentExternalCLIBinaryState(agentsvc.EngineClaude).Installed
	}
	agyInstalled := false
	if agySt, ok := a.antigravityStatusForServer(sid); ok {
		agyInstalled = agySt.Installed
	}
	out := []composerAgentSpec{
		{
			ID:        agentsvc.EngineCodex,
			Label:     tx.ComposerEngineCodex(),
			Icon:      codexBrandIcon,
			Installed: codexInstalled,
		},
		{
			ID:        agentsvc.EngineClaude,
			Label:     tx.ComposerEngineClaude(),
			Icon:      claudeCodeBrandIcon,
			Installed: claudeInstalled,
		},
		{
			ID:        agentsvc.EngineAntigravity,
			Label:     tx.ComposerEngineAntigravity(),
			Icon:      antigravityBrandIcon,
			Installed: agyInstalled,
		},
	}
	for _, drv := range []string{
		agentsvc.EngineCursor,
		agentsvc.EnginePi,
		agentsvc.EngineOpenCode,
		agentsvc.EngineGrok,
		agentsvc.EngineKimi,
	} {
		st, _ := a.externalCLIBinaryStateForServer(sid, drv)
		installed := st.Installed
		if !installed && sid != localServerID {
			a.ensureExtCLIMaps()
			if len(a.agent.extModels[a.externalEngineModelsKey(sid, drv)]) > 0 {
				installed = true
			}
		}
		if installed {
			out = append(out, composerAgentSpec{
				ID:        drv,
				Label:     a.engineDisplayLabel(tx, drv),
				Icon:      engineBrandIcon(drv),
				Installed: true,
			})
		}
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
	normEngine := agentsvc.NormalizeEngine(targetEngine)
	curEngine := a.effectivePaneEngine(blk, pv)
	if normEngine != curEngine {
		if !a.canSwitchPaneEngine(blk) {
			return
		}
		if blk != nil && blk.SessionID != "" {
			if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.EffectiveEngine() == normEngine {
				pv.engineOverride = ""
			} else {
				pv.engineOverride = normEngine
			}
		} else {
			pv.engineOverride = normEngine
		}
		if normEngine == agentsvc.EngineAntigravity && pv.fastMode {
			a.agentSetPaneFastMode(pv, false)
		}
	} else if a.canSwitchPaneEngine(blk) {
		if blk != nil && blk.SessionID != "" {
			if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.EffectiveEngine() == normEngine {
				pv.engineOverride = ""
			} else {
				pv.engineOverride = normEngine
			}
		} else {
			pv.engineOverride = normEngine
		}
	}

	pv.modelOverride = modelVal
	if normEngine != agentsvc.EngineClaude {
		pv.contextWindowOverride = ""
		pv.alwaysThinkingOverride = nil
		pv.ultracodeOverride = nil
		pv.providerInstanceOverride = ""
	} else if modOpt, ok := a.modelOptionForEngine(serverID, normEngine, modelVal); ok {
		if pv.contextWindowOverride != "" && !slices.Contains(modOpt.ContextWindows, "1m") {
			pv.contextWindowOverride = ""
		}
		if pv.alwaysThinkingOverride != nil && !modOpt.SupportsThinkingToggle {
			pv.alwaysThinkingOverride = nil
		}
		if pv.ultracodeOverride != nil && !modOpt.SupportsUltracodeMode() {
			pv.ultracodeOverride = nil
		}
	}
	if pv.effortOverride != "" {
		valid := false
		for _, opt := range a.effortSelectOptionsForEngine(tx, serverID, normEngine, modelVal) {
			if opt.Value == pv.effortOverride {
				valid = true
				break
			}
		}
		if !valid {
			pv.effortOverride = ""
		}
	}
	a.agentRememberComposerSelection(blk, pv)
	a.agentSyncSessionSelectionIfEligible(blk, pv)
	pv.modelPickerQuery = ""
	pv.modelListOpen = false
	if closePopover {
		pv.modelPickerOpen = false
	}
	a.invalidateAllWindows()
}

func (a *app) modelCatalogLoadingForEngine(serverID, engine string) bool {
	sid := normalizeServerID(serverID)
	switch norm := agentsvc.NormalizeEngine(engine); norm {
	case agentsvc.EngineCodex:
		return a.codexLoadingForServer(sid)
	case agentsvc.EngineClaude:
		return a.claudeLoadingForServer(sid)
	case agentsvc.EngineAntigravity:
		return a.antigravityLoadingForServer(sid)
	default:
		if isSecondaryOptionalCLIDriver(norm) {
			return a.externalEngineModelsLoadingForServer(sid, norm)
		}
		return false
	}
}

func (a *app) modelCatalogLoadedForEngine(serverID, engine string) bool {
	sid := normalizeServerID(serverID)
	switch norm := agentsvc.NormalizeEngine(engine); norm {
	case agentsvc.EngineCodex:
		_, ok := a.codexStatusForServer(sid)
		return ok
	case agentsvc.EngineClaude:
		_, ok := a.claudeStatusForServer(sid)
		return ok
	case agentsvc.EngineAntigravity:
		_, ok := a.antigravityStatusForServer(sid)
		return ok
	default:
		a.ensureExtCLIMaps()
		key := a.externalEngineModelsKey(sid, norm)
		return a.agent.extModelsLoaded[key] || len(a.agent.extModels[key]) > 0
	}
}

func (a *app) favoriteComposerModelRows(
	tx locales.Messages, serverID string, canSwitch bool, activeEngine string,
) []composerModelRowItem {
	agents := a.availableComposerAgents(tx, serverID)
	knownAgent := make(map[string]composerAgentSpec, len(agents))
	for _, ag := range agents {
		knownAgent[ag.ID] = ag
	}

	var selectable []composerModelRowItem
	var locked []composerModelRowItem
	seen := make(map[string]bool)

	for _, raw := range a.prefs.Interface.FavoriteModels {
		eng, slug, ok := parseFavoriteModelEntry(raw)
		if !ok {
			continue
		}
		ag, supported := knownAgent[eng]
		if !supported {
			sid := normalizeServerID(serverID)
			if sid != localServerID && isSecondaryOptionalCLIDriver(eng) {
				a.ensureExtCLIMaps()
				if !a.agent.extBinariesServerLoaded[sid] {
					ag = composerAgentSpec{
						ID:        eng,
						Label:     a.engineDisplayLabel(tx, eng),
						Icon:      engineBrandIcon(eng),
						Installed: true,
					}
					supported = true
				}
			}
		}
		if !supported {
			continue
		}
		dedupKey := eng + ":" + strings.ToLower(slug)
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true

		catalogLoaded := a.modelCatalogLoadedForEngine(serverID, eng)
		catalogLoading := a.modelCatalogLoadingForEngine(serverID, eng)
		opts := a.modelSelectOptionsForEngine(tx, serverID, eng)
		// opts always contains the leading "" (Default Model) option; real models start at len > 1.
		hasRealModels := len(opts) > 1
		if catalogLoaded && !catalogLoading {
			if !hasRealModels {
				// Engine catalog on this machine is loaded and empty (e.g. uninstalled or signed out).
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
		allowGhostFilter := catalogLoaded && !catalogLoading && hasRealModels
		if allowGhostFilter && eng == agentsvc.EngineClaude {
			// Before claude.refresh finishes probing, claudeModelsForServer falls back to
			// built-in Anthropic slugs only; do not hide custom-provider Claude favorites.
			if clSt, ok := a.claudeStatusForServer(serverID); ok && clSt.Installed && !clSt.Probed {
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
			Modalities:  a.modelModalitiesForEngine(serverID, eng, slug),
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
	normEngine := agentsvc.NormalizeEngine(engine)
	agLabel := a.engineDisplayLabel(tx, normEngine)
	agIcon := engineBrandIcon(normEngine)
	opts := a.modelSelectOptionsForEngine(tx, serverID, normEngine)
	rows := make([]composerModelRowItem, 0, len(opts))
	for _, opt := range opts {
		rows = append(rows, composerModelRowItem{
			Engine:     normEngine,
			AgentLabel: agLabel,
			AgentIcon:  agIcon,
			Value:      opt.Value,
			Label:      opt.Label,
			Modalities: a.modelModalitiesForEngine(serverID, normEngine, opt.Value),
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
		agMatch := strings.Contains(strings.ToLower(ag.Label), q) || strings.Contains(strings.ToLower(ag.ID), q)
		for _, opt := range a.modelSelectOptionsForEngine(tx, serverID, ag.ID) {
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
				Modalities: a.modelModalitiesForEngine(serverID, ag.ID, opt.Value),
				ShowAgent:  len(ordered) > 1,
			})
		}
	}
	return matches
}

func (a *app) renderRuntimeSetupBanners(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, effEngine, serverID string,
) {
	sid := normalizeServerID(serverID)
	normEngine := agentsvc.NormalizeEngine(effEngine)
	if normEngine == agentsvc.EngineClaude {
		a.renderClaudeComposerBanner(c, p, tones, tx, blk, sid)
		return
	}
	if isSecondaryOptionalCLIDriver(normEngine) {
		st, loaded := a.externalCLIBinaryStateForServer(sid, normEngine)
		if loaded && st.Installed && st.AuthStatus == agentsvc.ExternalCLIAuthUnauthenticated {
			a.renderSecondaryCLIAuthBanner(c, p, tx, sid, normEngine)
		}
		return
	}
	if normEngine != agentsvc.EngineAntigravity {
		if sid == localServerID {
			if a.agent.daemonLoaded {
				if a.agent.daemon.CodexPath == "" {
					a.renderCodexMissingBinaryBanner(c, p, tx)
				} else if a.agent.daemon.Account.RequiresOpenaiAuth && !a.agent.daemon.Account.SignedIn {
					a.renderAgentNoticeBanner(c, p, "warning", tx.CodexStatusAuthRequired())
				}
			}
			if a.agent.daemonErr != "" {
				a.renderAgentDaemonErrBanner(c, p, tx)
			}
		}
		return
	}

	agySt, loaded := a.antigravityStatusForServer(sid)
	if !loaded {
		return
	}
	if !agySt.Installed && sid == localServerID {
		a.renderAntigravityMissingBinaryBanner(c, p, tx)
		return
	}
	phase := agySt.AuthState.Phase
	if phase == agentsvc.AntigravityAuthPhaseStarting || phase == agentsvc.AntigravityAuthPhaseWaiting || phase == agentsvc.AntigravityAuthPhaseVerifying {
		a.renderAntigravityWaitingAuthBanner(c, p, tones, tx, blk, sid, agySt)
		return
	}
	if !agySt.Account.SignedIn {
		a.renderAntigravitySignInBanner(c, p, tx, sid, agySt)
		return
	}
	if agySt.Error != "" {
		a.renderAgentNoticeBanner(c, p, "warning", displayHomeText(agySt.Error))
		return
	}
	if blk != nil {
		pv := a.agent.ensurePaneView(blk.ID)
		effModel, _, _, _ := a.agentResolvePaneTurnOptions(blk, pv)
		if reason := a.agentAntigravitySendBlockReason(tx, sid, effEngine, effModel); reason != "" {
			a.renderAgentNoticeBanner(c, p, "warning", reason)
		}
	}
}

func secondaryCLILoginCommand(engine string) string {
	switch agentsvc.NormalizeEngine(engine) {
	case agentsvc.EngineCursor:
		return "cursor-agent login"
	case agentsvc.EngineGrok:
		return "grok login"
	case agentsvc.EngineOpenCode:
		return "opencode auth login"
	case agentsvc.EnginePi:
		return "pi (/login)"
	case agentsvc.EngineKimi:
		return "kimi login"
	default:
		return ""
	}
}

func (a *app) renderSecondaryCLIAuthBanner(c *ui.Context, p uiPalette, tx locales.Messages, serverID, engine string) {
	tone := resolvePillTone("warning", p)
	label := a.engineDisplayLabel(tx, engine)
	cmd := secondaryCLILoginCommand(engine)
	msg := tx.ExtCliAuthRequiredBannerFmt(label, cmd)
	banner := ui.Row(c.Key("ext-cli-auth-banner-" + serverID + "-" + engine)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
	a.applyPillSurface(banner, c, p, 18, false)
	banner.Children(func() {
		renderPillStatusGlyph(c, "ext-cli-auth-glyph-"+engine, tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
		ui.Text(c, displayHomeText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)

		refreshBtn := ui.ButtonBase(c.Key("ext-cli-auth-refresh-"+serverID+"-"+engine)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.ClaudeBannerRefreshAction())
		refreshBtn.Children(func() {
			ui.Text(c, tx.ClaudeBannerRefreshAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		refreshBtn.OnClick(func() {
			a.refreshExternalCLIBinariesForServerAsync(serverID)
			a.refreshExternalEngineModelsAsync(serverID, engine, true)
		})

		settingsBtn := ui.ButtonBase(c.Key("ext-cli-auth-settings-"+serverID+"-"+engine)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.AgyBannerSettingsAction())
		settingsBtn.Children(func() {
			ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		settingsBtn.OnClick(func() {
			a.openSettingsCategory("agents")
		})
	})
}

func (a *app) renderAntigravityMissingBinaryBanner(c *ui.Context, p uiPalette, tx locales.Messages) {
	binSt := a.currentAntigravityBinaryState()
	active := codexBinaryPhaseActive(binSt.Phase)
	hasControlBackend := a.hasControlBackendFor(localServerID)

	tone := resolvePillTone("warning", p)
	msg := tx.AgyStatusMissingBinary()
	if active {
		msg = msg + " · " + agyBinStatusSummary(tx, binSt)
	} else if errMsg := agyBinErrorMessage(tx, binSt); errMsg != "" && binSt.Phase == agentsvc.BinaryPhaseFailed {
		msg = errMsg
	}

	banner := ui.Row(c.Key("agy-missing-bin-banner")).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
	a.applyPillSurface(banner, c, p, 18, false)
	banner.Children(func() {
		renderPillStatusGlyph(c, "agy-missing-bin-glyph", tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
		ui.Text(c, displayHomeText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)

		if binSt.Phase == agentsvc.BinaryPhaseDownloading || binSt.Phase == agentsvc.BinaryPhaseUpdating {
			cancelBtn := ui.ButtonBase(c.Key("agy-banner-cancel-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).Label(tx.CodexBinCancelAction()).
				Disabled(a.agent.agyBinaryReqBusy)
			cancelBtn.Children(func() {
				ui.Text(c, tx.CodexBinCancelAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			cancelBtn.OnClick(a.cancelAntigravityBinaryInstallAsync)
			return
		}

		if hasControlBackend && binSt.CanInstallManaged {
			lbl := tx.AgyBinInstallAction()
			if binSt.Phase == agentsvc.BinaryPhaseFailed || binSt.Phase == agentsvc.BinaryPhaseCancelled {
				lbl = tx.CodexBinRetryAction()
			}
			installBtn := ui.ButtonBase(c.Key("agy-banner-install-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Accent).Label(lbl).Disabled(a.agent.agyBinaryReqBusy || active)
			installBtn.Children(func() {
				ui.Text(c, lbl).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
			})
			installBtn.OnClick(func() {
				a.installAntigravityBinaryAsync(false)
			})
		}

		settingsBtn := ui.ButtonBase(c.Key("agy-banner-settings-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.AgyBannerSettingsAction())
		settingsBtn.Children(func() {
			ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		settingsBtn.OnClick(func() {
			a.openSettingsCategory("agents")
		})
	})
}

func (a *app) renderAntigravitySignInBanner(c *ui.Context, p uiPalette, tx locales.Messages, serverID string, st agentsvc.AntigravityStatus) {
	tone := resolvePillTone("warning", p)
	banner := ui.Row(c.Key("agy-auth-req-banner-" + serverID)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
	a.applyPillSurface(banner, c, p, 18, false)
	banner.Children(func() {
		renderPillStatusGlyph(c, "agy-auth-req-glyph", tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
		msg := tx.AgyStatusAuthRequired()
		if st.AuthState.Phase == agentsvc.AntigravityAuthPhaseFailed && strings.TrimSpace(st.AuthState.Message) != "" {
			msg = st.AuthState.Message
		}
		ui.Text(c, displayHomeText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)

		signInBtn := ui.ButtonBase(c.Key("agy-banner-signin-btn-"+serverID)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Accent).Label(tx.AgyBannerSignInAction()).Disabled(a.agent.agySettings.busy)
		signInBtn.Children(func() {
			ui.Text(c, tx.AgyBannerSignInAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
		})
		signInBtn.OnClick(func() {
			a.runAntigravityAuthRPCForServer(serverID, "provider.auth.login", map[string]any{"driver": agentsvc.EngineAntigravity}, 20*time.Second)
		})

		settingsBtn := ui.ButtonBase(c.Key("agy-banner-auth-settings-"+serverID)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.AgyBannerSettingsAction())
		settingsBtn.Children(func() {
			ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		settingsBtn.OnClick(func() {
			a.openSettingsCategory("agents")
		})
	})
}

func (a *app) renderAntigravityWaitingAuthBanner(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, serverID string, st agentsvc.AntigravityStatus,
) {
	services := c.Services()
	authURL := strings.TrimSpace(st.AuthState.AuthorizationURL)
	if authURL != "" && a.runtimeReady && a.agent.antigravityAutoOpened != authURL {
		a.agent.antigravityAutoOpened = authURL
		services.OpenURL(authURL)
	}

	blkKey := "draft"
	if blk != nil && blk.ID != "" {
		blkKey = blk.ID
	}

	card := ui.Column(c.Key("agy-waiting-auth-card-"+blkKey)).FillWidth().Padding(8, 12).Gap(8).MinWidth(0)
	a.applyPillSurface(card, c, p, 14, false)
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).MinWidth(0).Children(func() {
			renderPixelOrbitSpinner(c, 11, c.Theme().Dark, p, a.agentMotionDisabled(c))
			msg := tx.AgyStatusWaitingAuth()
			switch st.AuthState.Phase {
			case agentsvc.AntigravityAuthPhaseStarting:
				msg = tx.AgyStatusStartingAuth()
			case agentsvc.AntigravityAuthPhaseVerifying:
				msg = tx.AgyStatusVerifyingAuth()
			}
			ui.Text(c, msg).FontSize(12.5).FontWeight(500).TextColor(p.Text).Grow(1).MinWidth(0)

			if authURL != "" {
				openBtn := ui.ButtonBase(c.Key("agy-wait-open-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
					Background(p.Accent).Label(tx.AgyBannerOpenLinkAction())
				openBtn.Children(func() {
					ui.Text(c, tx.AgyBannerOpenLinkAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
				})
				openBtn.OnClick(func() {
					services.OpenURL(authURL)
				})

				copyBtn := ui.ButtonBase(c.Key("agy-wait-copy-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
					Background(p.Hover).Border(0.5, p.Border).Label(tx.AgyBannerCopyLinkAction())
				copyBtn.Children(func() {
					ui.Text(c, tx.AgyBannerCopyLinkAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
				})
				copyBtn.OnClick(func() {
					services.WriteClipboard(authURL)
				})
			}

			cancelBtn := ui.ButtonBase(c.Key("agy-wait-cancel-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).Label(tx.CodexBinCancelAction())
			cancelBtn.Children(func() {
				ui.Text(c, tx.CodexBinCancelAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			cancelBtn.OnClick(func() {
				a.runAntigravityAuthRPCForServer(serverID, "provider.auth.cancel", map[string]any{"driver": agentsvc.EngineAntigravity}, 10*time.Second)
			})
		})

		if st.AuthState.Phase == agentsvc.AntigravityAuthPhaseWaiting {
			ui.Row(c.Key("agy-wait-cb-row-"+blkKey)).FillWidth().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
				in := ui.TextInputBase(c.Key("agy-wait-cb-in-"+blkKey), &a.agent.antigravityCallbackIn).
					Grow(1).MinWidth(0).Height(26).Padding(0, 8).Radius(7).
					FontSize(12).TextColor(p.Text).PlaceholderColor(tones.Tertiary).
					Background(p.SurfaceSubtle).Border(0.5, p.Border).
					Placeholder(tx.AgyBannerCallbackPlaceholder()).Label(tx.AgyBannerCallbackPlaceholder())
				submitCallback := func() {
					cb := strings.TrimSpace(a.agent.antigravityCallbackIn)
					if cb == "" {
						return
					}
					a.runAntigravityAuthRPCForServer(serverID, "provider.auth.callback", map[string]any{"driver": agentsvc.EngineAntigravity, "callback_url": cb}, 15*time.Second)
				}
				in.OnSubmit(submitCallback)

				subBtn := ui.ButtonBase(c.Key("agy-wait-cb-submit-"+blkKey)).Height(26).Padding(0, 10).Radius(7).Center().Shrink(0).
					Background(p.Accent).Label(tx.AgyBannerSubmitCallbackAction()).
					Disabled(strings.TrimSpace(a.agent.antigravityCallbackIn) == "" || a.agent.agySettings.busy)
				subBtn.Children(func() {
					ui.Text(c, tx.AgyBannerSubmitCallbackAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
				})
				subBtn.OnClick(submitCallback)
			})
		}
		if a.agent.agySettings.feedbackErr != "" {
			ui.Text(c, displayHomeText(a.agent.agySettings.feedbackErr)).FontSize(11.5).TextColor(p.Danger).Selectable()
		}
	})
}

func (a *app) antigravityAccountSettingsSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	services := c.Services()
	disableMotion := a.agentMotionDisabled(c)
	previewSID := a.settingsPreviewServerID()
	st, loaded := a.antigravityStatusForServer(previewSID)
	form := &a.agent.agySettings
	if previewSID != localServerID {
		if r := a.remoteDeviceSettings(previewSID); r != nil {
			form = &r.agyForm
		}
	}
	runTargetAgy := func(method string, payload any, timeout time.Duration, _ bool) {
		a.runAntigravityAuthRPCForServer(previewSID, method, payload, timeout)
	}

	if !form.inited || form.lastSynced != st.AuthConfig {
		form.inited = true
		form.lastSynced = st.AuthConfig
		form.authMethod = agentsvc.NormalizeAntigravityAuthMethod(st.AuthConfig.Method)
		form.gcpProject = st.AuthConfig.GCPProject
		form.gcpLocation = st.AuthConfig.GCPLocation
	}
	if form.authMethod == "" {
		form.authMethod = agentsvc.AntigravityAuthOAuthPersonal
	}

	methodOpts := []selectOption{
		{Value: agentsvc.AntigravityAuthOAuthPersonal, Label: tx.AgyAccountMethodPersonal()},
		{Value: agentsvc.AntigravityAuthOAuthBusiness, Label: tx.AgyAccountMethodBusiness()},
		{Value: agentsvc.AntigravityAuthGeminiAPIKey, Label: tx.AgyAccountMethodApiKey()},
		{Value: agentsvc.AntigravityAuthAgentPlatform, Label: tx.AgyAccountMethodVertex()},
	}

	hasControlBackend := a.hasControlBackendFor(previewSID)
	agyLoading := a.antigravityLoadingForServer(previewSID)
	if hasControlBackend && !loaded && !agyLoading {
		a.refreshAntigravityStatusForServerAsync(previewSID)
	}
	busy := form.busy || agyLoading

	settingsHeading(c, p, tx.AgyAccountHeading())
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.AgyAccountMethodTitle(), tx.AgyAccountMethodDesc(), func() {
			sel := settingsSelect(c.Key("agy-account-method"), &form.authMethod, methodOpts).
				MinWidth(210).Label(tx.AgyAccountMethodTitle()).Disabled(busy || !hasControlBackend)
			sel.OnChange(func() {
				runTargetAgy("provider.auth.configure", map[string]any{
					"driver": agentsvc.EngineAntigravity,
					"config": agentsvc.AntigravityAuthConfig{
						Method:      form.authMethod,
						GCPProject:  form.gcpProject,
						GCPLocation: form.gcpLocation,
					},
				}, 10*time.Second, true)
			})
		})

		needsKey := form.authMethod == agentsvc.AntigravityAuthGeminiAPIKey || form.authMethod == agentsvc.AntigravityAuthAgentPlatform
		needsGCP := form.authMethod == agentsvc.AntigravityAuthOAuthBusiness || form.authMethod == agentsvc.AntigravityAuthAgentPlatform
		needsLoc := needsGCP

		if needsKey {
			settingsRule(c, p)
			placeholder := tx.AgyAccountApiKeyPlaceholder()
			if st.AuthConfig.HasAPIKey {
				placeholder = tx.AgyAccountApiKeySavedPlaceholder()
			}
			settingsRow(c, p, tx.AgyAccountApiKeyTitle(), tx.AgyAccountApiKeyDesc(), func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					settingsTextField(c, "agy-account-api-key", &form.apiKeyDraft, tx.AgyAccountApiKeyTitle(), placeholder, 200).Password()
					saveKeyBtn := settingsPrimaryButton(c, "agy-account-save-key", p, tx.AgyAccountSaveAction()).
						Disabled(busy || !hasControlBackend || strings.TrimSpace(form.apiKeyDraft) == "")
					saveKeyBtn.OnClick(func() {
						key := strings.TrimSpace(form.apiKeyDraft)
						form.apiKeyDraft = ""
						runTargetAgy("provider.auth.configure", map[string]any{
							"driver": agentsvc.EngineAntigravity,
							"config": agentsvc.AntigravityAuthConfig{
								Method:      form.authMethod,
								APIKey:      key,
								GCPProject:  form.gcpProject,
								GCPLocation: form.gcpLocation,
							},
						}, 10*time.Second, true)
					})
					if st.AuthConfig.HasAPIKey {
						clearBtn := settingsButton(c, "agy-account-clear-key", p, tx.AgyAccountClearKeyAction()).
							Disabled(busy || !hasControlBackend)
						clearBtn.OnClick(func() {
							form.apiKeyDraft = ""
							runTargetAgy("provider.auth.configure", map[string]any{
								"driver": agentsvc.EngineAntigravity,
								"config": agentsvc.AntigravityAuthConfig{
									Method:      form.authMethod,
									ClearAPIKey: true,
									GCPProject:  form.gcpProject,
									GCPLocation: form.gcpLocation,
								},
							}, 10*time.Second, true)
						})
					}
				})
			})
		}

		if needsGCP {
			settingsRule(c, p)
			settingsRow(c, p, tx.AgyAccountGcpProjectTitle(), tx.AgyAccountGcpProjectDesc(), func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					settingsTextField(c, "agy-account-gcp-proj", &form.gcpProject, tx.AgyAccountGcpProjectTitle(), tx.AgyAccountGcpProjectPlaceholder(), 180)
					if !needsLoc {
						saveGCP := settingsButton(c, "agy-account-save-gcp", p, tx.AgyAccountSaveAction()).
							Disabled(busy || !hasControlBackend)
						saveGCP.OnClick(func() {
							runTargetAgy("provider.auth.configure", map[string]any{
								"driver": agentsvc.EngineAntigravity,
								"config": agentsvc.AntigravityAuthConfig{
									Method:      form.authMethod,
									GCPProject:  strings.TrimSpace(form.gcpProject),
									GCPLocation: strings.TrimSpace(form.gcpLocation),
								},
							}, 10*time.Second, true)
						})
					}
				})
			})
		}

		if needsLoc {
			settingsRule(c, p)
			settingsRow(c, p, tx.AgyAccountGcpLocationTitle(), tx.AgyAccountGcpLocationDesc(), func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					settingsTextField(c, "agy-account-gcp-loc", &form.gcpLocation, tx.AgyAccountGcpLocationTitle(), tx.AgyAccountGcpLocationPlaceholder(), 150)
					saveLoc := settingsButton(c, "agy-account-save-loc", p, tx.AgyAccountSaveAction()).
						Disabled(busy || !hasControlBackend)
					saveLoc.OnClick(func() {
						runTargetAgy("provider.auth.configure", map[string]any{
							"driver": agentsvc.EngineAntigravity,
							"config": agentsvc.AntigravityAuthConfig{
								Method:      form.authMethod,
								GCPProject:  strings.TrimSpace(form.gcpProject),
								GCPLocation: strings.TrimSpace(form.gcpLocation),
							},
						}, 10*time.Second, true)
					})
				})
			})
		}

		settingsRule(c, p)
		phase := st.AuthState.Phase
		waiting := phase == agentsvc.AntigravityAuthPhaseStarting || phase == agentsvc.AntigravityAuthPhaseWaiting || phase == agentsvc.AntigravityAuthPhaseVerifying
		authURL := strings.TrimSpace(st.AuthState.AuthorizationURL)
		if waiting && authURL != "" && a.runtimeReady && a.agent.antigravityAutoOpened != authURL {
			a.agent.antigravityAutoOpened = authURL
			services.OpenURL(authURL)
		}

		var statusText string
		var dotColor ui.Color
		switch {
		case waiting:
			statusText = tx.AgyStatusWaitingAuth()
			switch phase {
			case agentsvc.AntigravityAuthPhaseStarting:
				statusText = tx.AgyStatusStartingAuth()
			case agentsvc.AntigravityAuthPhaseVerifying:
				statusText = tx.AgyStatusVerifyingAuth()
			}
			dotColor = p.Info
		case st.Account.SignedIn:
			lbl := strings.TrimSpace(st.Account.AccountLabel)
			if lbl == "" {
				lbl = "Antigravity"
			}
			statusText = tx.AgyAccountSignedInFmt(lbl)
			dotColor = p.Success
		default:
			statusText = tx.AgyAccountSignedOut()
			dotColor = p.Muted.Alpha(0.55)
		}

		ui.Row(c.Key("agy-account-status-row")).Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, tx.AgyAccountStatusTitle()).FontSize(13.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if waiting {
						renderPixelOrbitSpinner(c, 11, c.Theme().Dark, p, disableMotion)
					} else {
						renderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), false, disableMotion)
					}
					ui.Text(c, statusText).FontSize(11.5).TextColor(p.Muted).SingleLine().Shrink(1)
				})
			})

			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if waiting {
					if authURL != "" {
						settingsPrimaryButton(c, "agy-acct-open-url", p, tx.AgyBannerOpenLinkAction()).
							OnClick(func() { services.OpenURL(authURL) })
						settingsButton(c, "agy-acct-copy-url", p, tx.AgyBannerCopyLinkAction()).
							OnClick(func() { services.WriteClipboard(authURL) })
					}
					settingsButton(c, "agy-acct-cancel-login", p, tx.CodexBinCancelAction()).
						OnClick(func() {
							runTargetAgy("provider.auth.cancel", map[string]any{"driver": agentsvc.EngineAntigravity}, 10*time.Second, false)
						})
					return
				}

				if st.Account.SignedIn {
					settingsButton(c, "agy-acct-refresh-models", p, tx.AgyAccountRefreshModelsAction()).
						Disabled(busy || !hasControlBackend || !st.Installed).
						OnClick(func() {
							runTargetAgy("provider.refresh", map[string]any{"driver": agentsvc.EngineAntigravity, "refresh_models": true}, 30*time.Second, true)
						})
					settingsButton(c, "agy-acct-signout", p, tx.AgyAccountSignOutAction()).
						Disabled(busy || !hasControlBackend).
						OnClick(func() {
							runTargetAgy("provider.auth.logout", map[string]any{"driver": agentsvc.EngineAntigravity}, 10*time.Second, false)
						})
				} else {
					signInLbl := tx.AgyAccountSignInAction()
					if needsKey {
						signInLbl = tx.AgyAccountVerifyAction()
					}
					settingsPrimaryButton(c, "agy-acct-signin", p, signInLbl).
						Disabled(busy || !hasControlBackend || !st.Installed).
						OnClick(func() {
							runTargetAgy("provider.auth.login", map[string]any{"driver": agentsvc.EngineAntigravity}, 20*time.Second, false)
						})
				}
			})
		})

		if phase == agentsvc.AntigravityAuthPhaseWaiting {
			settingsRule(c, p)
			settingsRow(c, p, tx.AgyAccountCallbackTitle(), tx.AgyAccountCallbackDesc(), func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					in := settingsTextField(c, "agy-acct-callback-url", &form.callbackURL, tx.AgyAccountCallbackTitle(), tx.AgyBannerCallbackPlaceholder(), 220)
					submitCB := func() {
						cb := strings.TrimSpace(form.callbackURL)
						if cb == "" {
							return
						}
						runTargetAgy("provider.auth.callback", map[string]any{"driver": agentsvc.EngineAntigravity, "callback_url": cb}, 15*time.Second, false)
					}
					in.OnSubmit(submitCB)
					settingsPrimaryButton(c, "agy-acct-submit-cb", p, tx.AgyBannerSubmitCallbackAction()).
						Disabled(busy || strings.TrimSpace(form.callbackURL) == "").
						OnClick(submitCB)
				})
			})
		}

		errText := firstNonEmptyUIString(form.feedbackErr, st.AuthState.Message, st.Error)
		if errText != "" && (form.feedbackErr != "" || st.AuthState.Phase == agentsvc.AntigravityAuthPhaseFailed || st.Error != "") {
			ui.Column(c.Key("agy-account-err")).FillWidth().Padding(0, 0, 8, 0).Children(func() {
				ui.Text(c, displayHomeText(errText)).FontSize(11.5).TextColor(p.Danger).Selectable()
			})
		}
	})
}

func firstNonEmptyUIString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
