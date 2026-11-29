package main

import (
	"context"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
	"strings"
	"time"
)

type antigravitySettingsFormState struct {
	inited      bool
	lastSynced  agentproto.AntigravityAuthConfig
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
	if codexInst, codexKnown := a.engineInstalledStatusForServer(sid, agentproto.EngineCodex); codexKnown && !codexInst {
		if claudeInst, _ := a.engineInstalledStatusForServer(sid, agentproto.EngineClaude); claudeInst {
			return agentproto.EngineClaude
		}
		if agyInst, _ := a.engineInstalledStatusForServer(sid, agentproto.EngineAntigravity); agyInst {
			return agentproto.EngineAntigravity
		}
		for _, drv := range []string{
			agentproto.EngineCursor,
			agentproto.EnginePi,
			agentproto.EngineOpenCode,
			agentproto.EngineGrok,
			agentproto.EngineKimi,
		} {
			if inst, _ := a.engineInstalledStatusForServer(sid, drv); inst {
				return drv
			}
		}
	}
	return agentproto.EngineCodex
}

func (a *app) antigravityModelsForServer(serverID string) []agentproto.ModelOption {
	// Match T3 Code AntigravityProvider: never show hardcoded models when not installed or signed out.
	if st, ok := a.antigravityStatusForServer(serverID); ok && st.Installed && st.Account.SignedIn && len(st.Models) > 0 {
		return st.Models
	}
	return nil
}

func (a *app) codexModelsForServer(serverID string) []agentproto.ModelOption {
	sid := normalizeServerID(serverID)
	if st, ok := a.codexStatusForServer(sid); ok {
		return st.Models
	}
	if sid == localServerID {
		return a.agent.providerStat.daemon.Models
	}
	return nil
}

func (a *app) providerSlashCommandsForServer(serverID, engine string) []string {
	if a == nil {
		return nil
	}
	sid := normalizeServerID(serverID)
	norm := agentproto.NormalizeEngine(engine)
	var cmds []string
	for _, cmd := range a.agent.providerStat.catalog.SlashCommands(sid, norm) {
		if name := strings.TrimSpace(cmd.Name); name != "" {
			cmds = append(cmds, name)
		}
	}
	if norm == agentproto.EngineAntigravity {
		cmds = append(cmds, a.antigravitySlashCommandsForServer(sid)...)
	}
	return cmds
}

func (a *app) providerCapabilitiesForServer(serverID, engine string) agentproto.ProviderCapabilities {
	norm := agentproto.NormalizeEngine(engine)
	if a == nil {
		return agentproto.DefaultCapabilitiesForEngine(norm)
	}
	sid := normalizeServerID(serverID)
	caps := a.agent.providerStat.catalog.Capabilities(sid, norm)
	for _, cmd := range a.providerSlashCommandsForServer(sid, norm) {
		name := strings.TrimPrefix(strings.TrimSpace(cmd), "/")
		if idx := strings.IndexAny(name, " \t"); idx >= 0 {
			name = name[:idx]
		}
		if strings.EqualFold(strings.TrimSpace(name), "compact") {
			caps.SupportsManualCompact = true
			break
		}
	}
	return caps
}

func (a *app) modelsForEngine(serverID, engine string) []agentproto.ModelOption {
	norm := agentproto.NormalizeEngine(engine)
	switch norm {
	case agentproto.EngineAntigravity:
		if models := a.antigravityModelsForServer(serverID); len(models) > 0 {
			return models
		}
	case agentproto.EngineClaude:
		if models := a.claudeModelsForServer(serverID); len(models) > 0 {
			return models
		}
	case agentproto.EngineCodex:
		if models := a.codexModelsForServer(serverID); len(models) > 0 {
			return models
		}
	case agentproto.EngineFake:
		return a.agent.providerStat.catalog.Models(serverID, norm)
	default:
		if models := a.externalEngineModelsForServer(serverID, norm); len(models) > 0 {
			return models
		}
	}
	return a.agent.providerStat.catalog.Models(serverID, norm)
}

func (a *app) supportedRuntimeModesForServer(serverID, engine string) []string {
	norm := agentproto.NormalizeEngine(engine)
	if a == nil {
		return nil
	}
	if modes := a.agent.providerStat.catalog.SupportedRuntimeModes(serverID, norm); len(modes) > 0 {
		return modes
	}
	if norm == agentproto.EngineAntigravity {
		if agySt, ok := a.antigravityStatusForServer(serverID); ok && len(agySt.SupportedRuntimeModes) > 0 {
			return agySt.SupportedRuntimeModes
		}
		return nil
	}
	if a.providerCapabilitiesForServer(serverID, norm).SupportsPromptUltrathink && norm != agentproto.EngineFake {
		return []string{
			agentproto.RuntimeModeFullAccess,
			agentproto.RuntimeModeAuto,
			agentproto.RuntimeModeWorkspaceWrite,
			agentproto.RuntimeModeReadOnly,
		}
	}
	return nil
}

func (a *app) modelSelectOptionsForEngine(tx locales.Messages, serverID, engine string) []kit.SelectOption {
	norm := agentproto.NormalizeEngine(engine)
	models := a.modelsForEngine(serverID, norm)
	opts := []kit.SelectOption{{Value: "", Label: tx.AgentModelDefault()}}
	for _, m := range models {
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = m.Model
		}
		opts = append(opts, kit.SelectOption{Value: m.Model, Label: name})
	}
	return opts
}

func (a *app) modelOptionForEngine(serverID, engine, modelID string) (agentproto.ModelOption, bool) {
	norm := agentproto.NormalizeEngine(engine)
	models := a.modelsForEngine(serverID, norm)
	return agentproto.FindModelOption(models, modelID)
}

func (a *app) defaultEffortForEngineModel(serverID, engine, modelID string) string {
	norm := agentproto.NormalizeEngine(engine)
	if m, ok := a.modelOptionForEngine(serverID, norm, modelID); ok {
		if strings.TrimSpace(m.DefaultReasoningEffort) != "" {
			return strings.TrimSpace(m.DefaultReasoningEffort)
		}
		if norm == agentproto.EngineCodex {
			return "medium"
		}
		if len(m.SupportedEfforts) > 0 {
			return m.SupportedEfforts[0]
		}
		return ""
	}
	if norm == agentproto.EngineCodex {
		return "medium"
	}
	return ""
}

func (a *app) effortSelectOptionsForEngine(tx locales.Messages, serverID, engine, modelID string) []kit.SelectOption {
	norm := agentproto.NormalizeEngine(engine)
	m, ok := a.modelOptionForEngine(serverID, norm, modelID)
	var efforts []string
	var customLabels map[string]string
	if norm == agentproto.EngineCodex {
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
	out := make([]kit.SelectOption, 0, len(efforts))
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
		out = append(out, kit.SelectOption{Value: e, Label: lbl})
	}
	return out
}

func (a *app) modelModalitiesForEngine(serverID, engine, modelID string) []string {
	norm := agentproto.NormalizeEngine(engine)
	if norm == agentproto.EngineCodex {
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

func (a *app) agentSupportsManualCompactionForServer(serverID, engine string) bool {
	return a.providerCapabilitiesForServer(serverID, engine).SupportsManualCompact
}

func (a *app) agentSupportsNativeReviewForServer(serverID, engine string) bool {
	return a.providerCapabilitiesForServer(serverID, engine).SupportsNativeReview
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
	norm := agentproto.NormalizeEngine(engine)
	if norm == agentproto.EngineClaude {
		return a.agentClaudeSendBlockReason(tx, serverID, engine, modelID)
	}
	if norm != agentproto.EngineAntigravity {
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
	case agentproto.AntigravityAuthPhaseStarting:
		return tx.AgyStatusStartingAuth()
	case agentproto.AntigravityAuthPhaseWaiting:
		return tx.AgyStatusWaitingAuth()
	case agentproto.AntigravityAuthPhaseVerifying:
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
	pv.pickerUI.modelOverride = modelID
	if pv.pickerUI.effortOverride != "" {
		valid := false
		for _, opt := range a.effortSelectOptionsForEngine(tx, serverID, engine, modelID) {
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

func (a *app) modelSupportsFastForEngine(serverID, engine, modelID string) bool {
	norm := agentproto.NormalizeEngine(engine)
	if isSecondaryOptionalCLIDriver(norm) || !a.providerCapabilitiesForServer(serverID, norm).SupportsFastMode {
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
		return &a.agent.providerStat.agySettings
	}
	if r := a.remoteDeviceSettings(sid); r != nil {
		return &r.agyForm
	}
	return &a.agent.providerStat.agySettings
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
		var snap agentproto.ProviderStatusSnapshot
		_, err := a.callServerNode(ctx, sid, method, payload, &snap)
		st, _ := agentproto.DecodeProviderStatusDetail[agentproto.AntigravityStatus](snap)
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
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	})
}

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

func engineBrandIcon(engine string) kit.IconRef {
	switch prefs.NormalizeFavoriteAgentID(engine) {
	case agentproto.EngineAntigravity:
		return kit.AntigravityBrandIcon
	case "claudecode", "claude":
		return kit.ClaudeCodeBrandIcon
	case "pi":
		return kit.PiBrandIcon
	case "opencode":
		return kit.OpenCodeBrandIcon
	case "cursor":
		return kit.CursorBrandIcon
	case "grok":
		return kit.GrokBrandIcon
	case "kimi":
		return kit.KimiBrandIcon
	default:
		return kit.CodexBrandIcon
	}
}

func (a *app) engineDisplayLabel(tx locales.Messages, engine string) string {
	switch prefs.NormalizeFavoriteAgentID(engine) {
	case agentproto.EngineAntigravity:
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
	case agentproto.EngineFake:
		return tx.ComposerEngineFake()
	default:
		return tx.ComposerEngineCodex()
	}
}

func (a *app) fakeAgentSandboxEnabledForServer(serverID string) bool {
	if a == nil || !a.prefs.Developer.FakeAgentSandbox {
		return false
	}
	sid := normalizeServerID(serverID)
	return sid == localServerID || a.hasControlBackendFor(sid)
}

// engineInstalledStatusForServer reports whether engine is installed on serverID,
// and whether installation status is known from loaded provider or binary state.
func (a *app) engineInstalledStatusForServer(serverID, engine string) (installed bool, known bool) {
	sid := normalizeServerID(serverID)
	norm := agentproto.NormalizeEngine(engine)
	if norm == agentproto.EngineFake {
		if !a.fakeAgentSandboxEnabledForServer(sid) {
			return false, true
		}
		if snap, ok := a.agent.providerStat.catalog.Snapshot(sid, norm); ok {
			return snap.Installed || len(snap.Models) > 0 || snap.HasCapabilities, true
		}
		has := sid == localServerID || a.hasControlBackendFor(sid)
		return has, has
	}
	switch norm {
	case agentproto.EngineCodex:
		if sid == localServerID {
			if strings.TrimSpace(a.agent.providerStat.daemon.CodexPath) != "" || len(a.agent.providerStat.daemon.Models) > 0 {
				return true, true
			}
			if a.agent.providerStat.daemonLoaded {
				return strings.TrimSpace(a.agent.providerStat.daemon.CodexPath) != "", true
			}
			if a.agent.binCodex.binaryLoaded {
				return a.agent.binCodex.binary.Installed, true
			}
			return false, false
		}
		if st, ok := a.codexStatusForServer(sid); ok {
			return strings.TrimSpace(st.CodexPath) != "" || len(st.Models) > 0, true
		}
		if r := a.remoteDeviceSettings(sid); r != nil && r.codexAgyBins.codexBinaryLoaded {
			return r.codexAgyBins.codexBinary.Installed, true
		}
		a.ensureExtCLIMaps()
		if byDrv := a.agent.binExtB.extBinariesByServer[sid]; byDrv != nil {
			if st, ok := byDrv[agentproto.EngineCodex]; ok {
				return st.Installed, true
			}
		}
		if a.agent.binExtB.extBinariesServerLoaded[sid] {
			return false, true
		}
		return false, false
	case agentproto.EngineClaude:
		if sid == localServerID {
			if a.agent.claude.Installed {
				return true, true
			}
			if a.agent.providerStat.claudeLoaded {
				return a.agent.claude.Installed, true
			}
			a.ensureExtCLIMaps()
			if a.agent.binExtB.extBinaryLoaded[agentproto.EngineClaude] {
				return a.agent.binExtB.extBinaries[agentproto.EngineClaude].Installed, true
			}
			return false, false
		}
		if clSt, ok := a.claudeStatusForServer(sid); ok {
			return clSt.Installed, true
		}
		a.ensureExtCLIMaps()
		if byDrv := a.agent.binExtB.extBinariesByServer[sid]; byDrv != nil {
			if st, ok := byDrv[agentproto.EngineClaude]; ok {
				return st.Installed, true
			}
		}
		if a.agent.binExtB.extBinariesServerLoaded[sid] {
			return false, true
		}
		return false, false
	case agentproto.EngineAntigravity:
		if sid == localServerID {
			if a.agent.providerStat.antigravity.Installed {
				return true, true
			}
			if a.agent.providerStat.antigravityLoaded {
				return a.agent.providerStat.antigravity.Installed, true
			}
			if a.agent.binExtA.agyBinaryLoaded {
				return a.agent.agyBinary.Installed, true
			}
			return false, false
		}
		if agySt, ok := a.antigravityStatusForServer(sid); ok {
			return agySt.Installed, true
		}
		if r := a.remoteDeviceSettings(sid); r != nil && r.codexAgyBins.agyBinaryLoaded {
			return r.codexAgyBins.agyBinary.Installed, true
		}
		a.ensureExtCLIMaps()
		if byDrv := a.agent.binExtB.extBinariesByServer[sid]; byDrv != nil {
			if st, ok := byDrv[agentproto.EngineAntigravity]; ok {
				return st.Installed, true
			}
		}
		if a.agent.binExtB.extBinariesServerLoaded[sid] {
			return false, true
		}
		return false, false
	default:
		if isSecondaryOptionalCLIDriver(norm) {
			st, loaded := a.externalCLIBinaryStateForServer(sid, norm)
			if st.Installed {
				return true, true
			}
			if sid != localServerID && len(a.agent.binExtB.extModels[a.externalEngineModelsKey(sid, norm)]) > 0 {
				return true, true
			}
			return false, loaded
		}
		return false, false
	}
}

// availableComposerAgents returns the ordered catalog of interactive coding agents
// installed on serverID (keeping Codex as fallback until status is known).
func (a *app) availableComposerAgents(tx locales.Messages, serverID string) []composerAgentSpec {
	sid := normalizeServerID(serverID)
	codexInstalled, codexKnown := a.engineInstalledStatusForServer(sid, agentproto.EngineCodex)
	claudeInstalled, _ := a.engineInstalledStatusForServer(sid, agentproto.EngineClaude)
	agyInstalled, _ := a.engineInstalledStatusForServer(sid, agentproto.EngineAntigravity)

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
		if installed, _ := a.engineInstalledStatusForServer(sid, drv); installed {
			out = append(out, composerAgentSpec{
				ID:        drv,
				Label:     a.engineDisplayLabel(tx, drv),
				Icon:      engineBrandIcon(drv),
				Installed: true,
			})
		}
	}
	if fakeInstalled, _ := a.engineInstalledStatusForServer(sid, agentproto.EngineFake); fakeInstalled {
		out = append(out, composerAgentSpec{
			ID:        agentproto.EngineFake,
			Label:     tx.ComposerEngineFake(),
			Icon:      engineBrandIcon(agentproto.EngineFake),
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

	pv.pickerUI.modelOverride = modelVal
	if normEngine != agentproto.EngineClaude {
		pv.pickerUI.contextWindowOverride = ""
		pv.alwaysThinkingOverride = nil
		pv.ultracodeOverride = nil
		pv.providerInstanceOverride = ""
	} else if modOpt, ok := a.modelOptionForEngine(serverID, normEngine, modelVal); ok {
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
		for _, opt := range a.effortSelectOptionsForEngine(tx, serverID, normEngine, modelVal) {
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

func (a *app) modelCatalogLoadingForEngine(serverID, engine string) bool {
	sid := normalizeServerID(serverID)
	switch norm := agentproto.NormalizeEngine(engine); norm {
	case agentproto.EngineCodex:
		return a.codexLoadingForServer(sid)
	case agentproto.EngineClaude:
		return a.claudeLoadingForServer(sid)
	case agentproto.EngineAntigravity:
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
	switch norm := agentproto.NormalizeEngine(engine); norm {
	case agentproto.EngineCodex:
		_, ok := a.codexStatusForServer(sid)
		return ok
	case agentproto.EngineClaude:
		_, ok := a.claudeStatusForServer(sid)
		return ok
	case agentproto.EngineAntigravity:
		_, ok := a.antigravityStatusForServer(sid)
		return ok
	default:
		a.ensureExtCLIMaps()
		key := a.externalEngineModelsKey(sid, norm)
		return a.agent.binExtB.extModelsLoaded[key] || len(a.agent.binExtB.extModels[key]) > 0
	}
}
