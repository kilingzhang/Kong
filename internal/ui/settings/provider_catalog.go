package settings

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (s *Controller) AntigravityModelsForServer(serverID string) []agentproto.ModelOption {
	// Match T3 Code AntigravityProvider: never show hardcoded models when not installed or signed out.
	if st, ok := s.host.AntigravityStatusForServer(serverID); ok && st.Installed && st.Account.SignedIn && len(st.Models) > 0 {
		return st.Models
	}
	return nil
}

func (s *Controller) CodexModelsForServer(serverID string) []agentproto.ModelOption {
	sid := kit.NormalizeServerID(serverID)
	if st, ok := s.host.CodexStatusForServer(sid); ok {
		return st.Models
	}
	if sid == kit.LocalServerID {
		if rt := s.host.ProviderRuntime(); rt.ProviderStat != nil {
			return rt.ProviderStat.Daemon.Models
		}
	}
	return nil
}

func (s *Controller) ProviderSlashCommandsForServer(serverID, engine string) []string {
	if s == nil {
		return nil
	}
	sid := kit.NormalizeServerID(serverID)
	norm := agentproto.NormalizeEngine(engine)
	var cmds []string
	if rt := s.host.ProviderRuntime(); rt.ProviderStat != nil {
		for _, cmd := range rt.ProviderStat.Catalog.SlashCommands(sid, norm) {
			if name := strings.TrimSpace(cmd.Name); name != "" {
				cmds = append(cmds, name)
			}
		}
	}
	if norm == agentproto.EngineAntigravity {
		cmds = append(cmds, s.AntigravitySlashCommandsForServer(sid)...)
	}
	return cmds
}

func (s *Controller) ProviderCapabilitiesForServer(serverID, engine string) agentproto.ProviderCapabilities {
	norm := agentproto.NormalizeEngine(engine)
	if s == nil {
		return agentproto.DefaultCapabilitiesForEngine(norm)
	}
	rt := s.host.ProviderRuntime()
	if rt.ProviderStat == nil {
		return agentproto.DefaultCapabilitiesForEngine(norm)
	}
	sid := kit.NormalizeServerID(serverID)
	caps := rt.ProviderStat.Catalog.Capabilities(sid, norm)
	for _, cmd := range s.ProviderSlashCommandsForServer(sid, norm) {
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

func (s *Controller) ModelsForEngine(serverID, engine string) []agentproto.ModelOption {
	norm := agentproto.NormalizeEngine(engine)
	rt := s.host.ProviderRuntime()
	switch norm {
	case agentproto.EngineAntigravity:
		return s.AntigravityModelsForServer(serverID)
	case agentproto.EngineClaude:
		return s.ClaudeModelsForServer(serverID)
	case agentproto.EngineCodex:
		return s.CodexModelsForServer(serverID)
	case agentproto.EngineFake:
		if rt.ProviderStat == nil {
			return nil
		}
		return rt.ProviderStat.Catalog.Models(serverID, norm)
	default:
		if gw := s.host.GWMgr(); gw != nil {
			if models := gw.ExternalEngineModelsForServer(serverID, norm); len(models) > 0 {
				return models
			}
		}
		if rt.ProviderStat == nil {
			return nil
		}
		return rt.ProviderStat.Catalog.Models(serverID, norm)
	}
}

func (s *Controller) SupportedRuntimeModesForServer(serverID, engine string) []string {
	norm := agentproto.NormalizeEngine(engine)
	if s == nil {
		return nil
	}
	rt := s.host.ProviderRuntime()
	if rt.ProviderStat != nil {
		if modes := rt.ProviderStat.Catalog.SupportedRuntimeModes(serverID, norm); len(modes) > 0 {
			return modes
		}
	}
	if norm == agentproto.EngineAntigravity {
		if agySt, ok := s.host.AntigravityStatusForServer(serverID); ok && len(agySt.SupportedRuntimeModes) > 0 {
			return agySt.SupportedRuntimeModes
		}
		return nil
	}
	if s.ProviderCapabilitiesForServer(serverID, norm).SupportsPromptUltrathink && norm != agentproto.EngineFake {
		return []string{
			agentproto.RuntimeModeFullAccess,
			agentproto.RuntimeModeAuto,
			agentproto.RuntimeModeWorkspaceWrite,
			agentproto.RuntimeModeReadOnly,
		}
	}
	return nil
}

func (s *Controller) ModelSelectOptionsForEngine(tx locales.Messages, serverID, engine string) []kit.SelectOption {
	norm := agentproto.NormalizeEngine(engine)
	models := s.ModelsForEngine(serverID, norm)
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

func (s *Controller) ModelOptionForEngine(serverID, engine, modelID string) (agentproto.ModelOption, bool) {
	norm := agentproto.NormalizeEngine(engine)
	models := s.ModelsForEngine(serverID, norm)
	return agentproto.FindModelOption(models, modelID)
}

func (s *Controller) DefaultEffortForEngineModel(serverID, engine, modelID string) string {
	norm := agentproto.NormalizeEngine(engine)
	if m, ok := s.ModelOptionForEngine(serverID, norm, modelID); ok {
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

func (s *Controller) EffortSelectOptionsForEngine(tx locales.Messages, serverID, engine, modelID string) []kit.SelectOption {
	norm := agentproto.NormalizeEngine(engine)
	m, ok := s.ModelOptionForEngine(serverID, norm, modelID)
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
		lbl := kit.AgentEffortLabel(tx, e)
		if customLabels != nil {
			if cl := strings.TrimSpace(customLabels[e]); cl != "" {
				lbl = cl
			}
		}
		out = append(out, kit.SelectOption{Value: e, Label: lbl})
	}
	return out
}

func (s *Controller) ModelModalitiesForEngine(serverID, engine, modelID string) []string {
	norm := agentproto.NormalizeEngine(engine)
	if norm == agentproto.EngineCodex {
		m, ok := s.ModelOptionForEngine(serverID, norm, strings.TrimSpace(modelID))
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
	if m, ok := s.ModelOptionForEngine(serverID, norm, modelID); ok && len(m.InputModalities) > 0 {
		return m.InputModalities
	}
	return []string{"text", "image"}
}

func (s *Controller) SupportsManualCompactionForServer(serverID, engine string) bool {
	return s.ProviderCapabilitiesForServer(serverID, engine).SupportsManualCompact
}

func (s *Controller) SupportsNativeReviewForServer(serverID, engine string) bool {
	return s.ProviderCapabilitiesForServer(serverID, engine).SupportsNativeReview
}

func (s *Controller) SupportsHooksForServer(serverID, engine string) bool {
	return s.ProviderCapabilitiesForServer(serverID, engine).SupportsHooks
}

func (s *Controller) AntigravitySlashCommandsForServer(serverID string) []string {
	if st, ok := s.host.AntigravityStatusForServer(serverID); ok && st.Installed && st.Account.SignedIn && len(st.SlashCommands) > 0 {
		return st.SlashCommands
	}
	return nil
}

// AntigravitySendBlockReason checks engine readiness before sending (Antigravity and Claude Code):
// blocks sending with a clear reason when the CLI is not installed, signed out,
// has no loaded model catalog, or references a saved model that is no longer available.
func (s *Controller) AntigravitySendBlockReason(tx locales.Messages, serverID, engine, modelID string) string {
	norm := agentproto.NormalizeEngine(engine)
	if norm == agentproto.EngineClaude {
		return s.ClaudeSendBlockReason(tx, serverID, engine, modelID)
	}
	if norm != agentproto.EngineAntigravity {
		return ""
	}
	st, loaded := s.host.AntigravityStatusForServer(serverID)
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

func (s *Controller) ModelDisplayLabelForEngine(tx locales.Messages, serverID, engine, modelID string) string {
	opts := s.ModelSelectOptionsForEngine(tx, serverID, engine)
	if modelID != "" {
		for _, opt := range opts {
			if opt.Value == modelID {
				return opt.Label
			}
		}
		return modelID
	}
	if defMod, ok := s.ModelOptionForEngine(serverID, engine, ""); ok {
		if name := strings.TrimSpace(defMod.DisplayName); name != "" {
			return name
		}
		if strings.TrimSpace(defMod.Model) != "" {
			return defMod.Model
		}
	}
	return tx.AgentModelDefault()
}

// ModelWords names the model and the effort an agent works with, as the user
// knows them: its usual ones where none is picked.
func (s *Controller) ModelWords(tx locales.Messages, serverID, engine, modelID, effort string) string {
	words := s.ModelDisplayLabelForEngine(tx, serverID, engine, modelID)
	if effort == "" {
		effort = s.DefaultEffortForEngineModel(serverID, engine, modelID)
	}
	if label := kit.AgentEffortLabel(tx, effort); label != "" {
		words += " · " + label
	}
	return words
}

func (s *Controller) ModelSupportsFastForEngine(serverID, engine, modelID string) bool {
	norm := agentproto.NormalizeEngine(engine)
	if kit.IsSecondaryOptionalCLIDriver(norm) || !s.ProviderCapabilitiesForServer(serverID, norm).SupportsFastMode {
		return false
	}
	if m, ok := s.ModelOptionForEngine(serverID, norm, modelID); ok {
		return m.SupportsFast()
	}
	return true
}

func (s *Controller) OpenSettingsCategory(catID string) {
	s.Navigate(CategoryIndex(catID))
	switch catID {
	case "shortcuts":
		s.NavigateSubpage("shortcuts")
	case "notifications":
		s.NavigateSubpage("notifications")
	case "archive":
		s.NavigateSubpage("archive")
	case "worktrees":
		s.NavigateSubpage("worktrees")
	case "terminal":
		s.NavigateSubpage("terminal")
	case "logs", "labs":
		s.NavigateSubpage("system_advanced")
	}
	s.host.ShortcutSettingsDidNavigate()
	s.RefreshActiveSettingsTargetData(false)
	s.OpenOnPage()
}

func (s *Controller) agyFormForServer(serverID string) *agentchat.AntigravitySettingsFormState {
	sid := kit.NormalizeServerID(serverID)
	rt := s.host.ProviderRuntime()
	if sid == kit.LocalServerID {
		if rt.ProviderStat != nil {
			return &rt.ProviderStat.AgySettings
		}
		return &agentchat.AntigravitySettingsFormState{}
	}
	if r := s.RemoteDeviceSettings(sid); r != nil {
		return &r.AgyForm
	}
	if rt.ProviderStat != nil {
		return &rt.ProviderStat.AgySettings
	}
	return &agentchat.AntigravitySettingsFormState{}
}

func (s *Controller) RunAntigravityAuthRPCForServer(serverID, method string, payload any, timeout time.Duration) {
	gw := s.host.GWMgr()
	rt := s.host.ProviderRuntime()
	sid := kit.NormalizeServerID(serverID)
	form := s.agyFormForServer(sid)
	form.Busy = true
	form.FeedbackErr = ""
	s.host.InvalidateAllWindows()

	if gw == nil || !gw.HasControlBackendFor(sid) {
		form.Busy = false
		s.host.InvalidateAllWindows()
		return
	}
	gen := gw.ServerGenFor(sid)
	gw.RunAgentRPC(func() {
		ctx := context.Background()
		var snap agentproto.ProviderStatusSnapshot
		err := gw.CallServerNode(ctx, sid, method, payload, &snap)
		st, _ := agentproto.DecodeProviderStatusDetail[agentproto.AntigravityStatus](snap)
		apply := func() {
			if gw.ServerGenFor(sid) != gen {
				form.Busy = false
				return
			}
			form.Busy = false
			if err != nil {
				form.FeedbackErr = err.Error()
			} else {
				form.FeedbackErr = ""
				form.CallbackURL = ""
				if method == "provider.auth.configure" {
					form.APIKeyDraft = ""
				}
				s.host.ApplyAntigravityStatus(sid, st)
			}
			s.host.InvalidateAllWindows()
		}
		if rt.RuntimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	})
}

func (s *Controller) EngineDisplayLabel(tx locales.Messages, engine string) string {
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

func (s *Controller) FakeAgentSandboxEnabledForServer(serverID string) bool {
	if s == nil || !s.host.Prefs().Developer.FakeAgentSandbox {
		return false
	}
	sid := kit.NormalizeServerID(serverID)
	gw := s.host.GWMgr()
	return sid == kit.LocalServerID || (gw != nil && gw.HasControlBackendFor(sid))
}

// EngineInstalledStatusForServer reports whether engine is installed on serverID,
// and whether installation status is known from loaded provider or binary state.
func (s *Controller) EngineInstalledStatusForServer(serverID, engine string) (installed bool, known bool) {
	sid := kit.NormalizeServerID(serverID)
	norm := agentproto.NormalizeEngine(engine)
	gw := s.host.GWMgr()
	rt := s.host.ProviderRuntime()
	if norm == agentproto.EngineFake {
		if !s.FakeAgentSandboxEnabledForServer(sid) {
			return false, true
		}
		if rt.ProviderStat != nil {
			if snap, ok := rt.ProviderStat.Catalog.Snapshot(sid, norm); ok {
				return snap.Installed || len(snap.Models) > 0 || snap.HasCapabilities, true
			}
		}
		has := sid == kit.LocalServerID || (gw != nil && gw.HasControlBackendFor(sid))
		return has, has
	}
	switch norm {
	case agentproto.EngineCodex:
		if sid == kit.LocalServerID {
			if rt.ProviderStat != nil {
				if strings.TrimSpace(rt.ProviderStat.Daemon.CodexPath) != "" || len(rt.ProviderStat.Daemon.Models) > 0 {
					return true, true
				}
				if rt.ProviderStat.DaemonLoaded {
					return strings.TrimSpace(rt.ProviderStat.Daemon.CodexPath) != "", true
				}
			}
			if rt.CodexBin != nil && rt.CodexBin.BinaryLoaded {
				return rt.CodexBin.Binary.Installed, true
			}
			return false, false
		}
		if st, ok := s.host.CodexStatusForServer(sid); ok {
			return strings.TrimSpace(st.CodexPath) != "" || len(st.Models) > 0, true
		}
		if r := s.RemoteDeviceSettings(sid); r != nil && r.CodexAgyBins.CodexBinaryLoaded {
			return r.CodexAgyBins.CodexBinary.Installed, true
		}
		if gw != nil {
			gw.EnsureExtCLIMaps()
		}
		if rt.ExtBin != nil {
			if byDrv := rt.ExtBin.ExtBinariesByServer[sid]; byDrv != nil {
				if st, ok := byDrv[agentproto.EngineCodex]; ok {
					return st.Installed, true
				}
			}
			if rt.ExtBin.ExtBinariesServerLoaded[sid] {
				return false, true
			}
		}
		return false, false
	case agentproto.EngineClaude:
		if sid == kit.LocalServerID {
			if rt.Claude != nil && rt.Claude.Installed {
				return true, true
			}
			if rt.ProviderStat != nil && rt.ProviderStat.ClaudeLoaded {
				return rt.Claude != nil && rt.Claude.Installed, true
			}
			if gw != nil {
				gw.EnsureExtCLIMaps()
			}
			if rt.ExtBin != nil && rt.ExtBin.ExtBinaryLoaded[agentproto.EngineClaude] {
				return rt.ExtBin.ExtBinaries[agentproto.EngineClaude].Installed, true
			}
			return false, false
		}
		if clSt, ok := s.ClaudeStatusForServer(sid); ok {
			return clSt.Installed, true
		}
		if gw != nil {
			gw.EnsureExtCLIMaps()
		}
		if rt.ExtBin != nil {
			if byDrv := rt.ExtBin.ExtBinariesByServer[sid]; byDrv != nil {
				if st, ok := byDrv[agentproto.EngineClaude]; ok {
					return st.Installed, true
				}
			}
			if rt.ExtBin.ExtBinariesServerLoaded[sid] {
				return false, true
			}
		}
		return false, false
	case agentproto.EngineAntigravity:
		if sid == kit.LocalServerID {
			if rt.ProviderStat != nil {
				if rt.ProviderStat.Antigravity.Installed {
					return true, true
				}
				if rt.ProviderStat.AntigravityLoaded {
					return rt.ProviderStat.Antigravity.Installed, true
				}
			}
			if rt.AgyBin != nil && rt.AgyBin.AgyBinaryLoaded {
				return rt.AgyBinary != nil && rt.AgyBinary.Installed, true
			}
			return false, false
		}
		if agySt, ok := s.host.AntigravityStatusForServer(sid); ok {
			return agySt.Installed, true
		}
		if r := s.RemoteDeviceSettings(sid); r != nil && r.CodexAgyBins.AgyBinaryLoaded {
			return r.CodexAgyBins.AgyBinary.Installed, true
		}
		if gw != nil {
			gw.EnsureExtCLIMaps()
		}
		if rt.ExtBin != nil {
			if byDrv := rt.ExtBin.ExtBinariesByServer[sid]; byDrv != nil {
				if st, ok := byDrv[agentproto.EngineAntigravity]; ok {
					return st.Installed, true
				}
			}
			if rt.ExtBin.ExtBinariesServerLoaded[sid] {
				return false, true
			}
		}
		return false, false
	default:
		if kit.IsSecondaryOptionalCLIDriver(norm) && gw != nil {
			st, loaded := gw.ExternalCLIBinaryStateForServer(sid, norm)
			if st.Installed {
				return true, true
			}
			if sid != kit.LocalServerID && rt.ExtBin != nil && len(rt.ExtBin.ExtModels[gw.ExternalEngineModelsKey(sid, norm)]) > 0 {
				return true, true
			}
			return false, loaded
		}
		return false, false
	}
}

func (s *Controller) ModelCatalogLoadingForEngine(serverID, engine string) bool {
	sid := kit.NormalizeServerID(serverID)
	switch norm := agentproto.NormalizeEngine(engine); norm {
	case agentproto.EngineCodex:
		return s.host.CodexLoadingForServer(sid)
	case agentproto.EngineClaude:
		return s.ClaudeLoadingForServer(sid)
	case agentproto.EngineAntigravity:
		return s.host.AntigravityLoadingForServer(sid)
	default:
		if kit.IsSecondaryOptionalCLIDriver(norm) {
			if gw := s.host.GWMgr(); gw != nil {
				return gw.ExternalEngineModelsLoadingForServer(sid, norm)
			}
		}
		return false
	}
}

// EngineSignedOutForServer reports an agent on serverID that is known to have
// no account there.
func (s *Controller) EngineSignedOutForServer(serverID, engine string) bool {
	sid, eng := kit.NormalizeServerID(serverID), agentproto.NormalizeEngine(engine)
	switch eng {
	case agentproto.EngineCodex:
		st, ok := s.host.CodexStatusForServer(sid)
		return ok && st.Account.RequiresOpenaiAuth && !st.Account.SignedIn
	case agentproto.EngineAntigravity:
		st, ok := s.host.AntigravityStatusForServer(sid)
		return ok && !st.Account.SignedIn
	}
	ext := s.host.ProviderRuntime().ExtBin
	if ext == nil {
		return false
	}
	st := ext.ExtBinariesByServer[sid][eng]
	if sid == kit.LocalServerID {
		st = ext.ExtBinaries[eng]
	}
	return st.AuthStatus == agentproto.ExternalCLIAuthUnauthenticated
}

func (s *Controller) ModelCatalogLoadedForEngine(serverID, engine string) bool {
	sid := kit.NormalizeServerID(serverID)
	switch norm := agentproto.NormalizeEngine(engine); norm {
	case agentproto.EngineCodex:
		_, ok := s.host.CodexStatusForServer(sid)
		return ok
	case agentproto.EngineClaude:
		_, ok := s.ClaudeStatusForServer(sid)
		return ok
	case agentproto.EngineAntigravity:
		_, ok := s.host.AntigravityStatusForServer(sid)
		return ok
	default:
		gw := s.host.GWMgr()
		rt := s.host.ProviderRuntime()
		if gw == nil || rt.ExtBin == nil {
			return false
		}
		gw.EnsureExtCLIMaps()
		key := gw.ExternalEngineModelsKey(sid, norm)
		return rt.ExtBin.ExtModelsLoaded[key] || len(rt.ExtBin.ExtModels[key]) > 0
	}
}
