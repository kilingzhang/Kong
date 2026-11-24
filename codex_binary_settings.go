package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
)

func (a *app) runOnCodexBinaryMain(fn func()) {
	if a.agent.binaryDispatchMain != nil {
		a.agent.binaryDispatchMain(fn)
		return
	}
	if a.runtimeReady {
		mygo.RunOnMain(fn)
		return
	}
	fn()
}

func codexBinaryPhaseActive(phase string) bool {
	switch phase {
	case agentsvc.BinaryPhaseChecking,
		agentsvc.BinaryPhaseDownloading,
		agentsvc.BinaryPhaseExtracting,
		agentsvc.BinaryPhaseVerifying,
		agentsvc.BinaryPhaseUpdating,
		agentsvc.BinaryPhaseRemoving:
		return true
	default:
		return false
	}
}

func (a *app) currentCodexBinaryState() agentsvc.CodexBinaryState {
	if a.agent.binaryLoaded {
		return a.agent.binary
	}
	mode := a.prefs.Integrations.AgentMode
	if mode == "" {
		mode = agentsvc.BinaryModeAuto
	}
	ch := a.prefs.Integrations.AgentChannel
	if ch == "" {
		ch = agentsvc.BinaryChannelStable
	}
	return agentsvc.CodexBinaryState{
		Driver: agentsvc.EngineCodex,
		Config: agentsvc.CodexBinaryConfig{
			Mode:               mode,
			CustomBinaryPath:   a.prefs.Integrations.CodexBinaryPath,
			Channel:            ch,
			AutoUpdateEngines:  a.prefs.Integrations.AutoUpdateEngines,
			UpdatePolicy:       a.prefs.Integrations.RuntimeUpdatePolicy,
			CheckIntervalHours: a.prefs.Integrations.RuntimeCheckIntervalHours,
		},
		Phase: agentsvc.BinaryPhaseIdle,
	}
}

func (a *app) applyCodexBinaryState(st agentsvc.CodexBinaryState) {
	prev := a.agent.binary
	wasLoaded := a.agent.binaryLoaded

	a.agent.binary = st
	a.agent.binaryLoaded = true
	if st.Config.Mode != "" {
		a.agent.binaryModeDraft = st.Config.Mode
	} else if a.agent.binaryModeDraft == "" {
		a.agent.binaryModeDraft = agentsvc.BinaryModeAuto
	}
	if !a.agent.binaryPathDirty {
		a.agent.binaryCustomPathDraft = st.Config.CustomBinaryPath
	}

	// Mirror synced config into Preferences when modified asynchronously or by another client.
	if st.Config.Mode != "" &&
		(a.prefs.Integrations.AgentMode != st.Config.Mode ||
			a.prefs.Integrations.CodexBinaryPath != st.Config.CustomBinaryPath ||
			a.prefs.Integrations.AgentChannel != st.Config.Channel ||
			a.prefs.Integrations.AutoUpdateEngines != st.Config.AutoUpdateEngines ||
			(st.Config.UpdatePolicy != "" && a.prefs.Integrations.RuntimeUpdatePolicy != st.Config.UpdatePolicy) ||
			(st.Config.CheckIntervalHours > 0 && a.prefs.Integrations.RuntimeCheckIntervalHours != st.Config.CheckIntervalHours)) {
		a.prefs.Integrations.AgentMode = st.Config.Mode
		a.prefs.Integrations.CodexBinaryPath = st.Config.CustomBinaryPath
		if st.Config.Channel != "" {
			a.prefs.Integrations.AgentChannel = st.Config.Channel
		}
		a.prefs.Integrations.AutoUpdateEngines = st.Config.AutoUpdateEngines
		if st.Config.UpdatePolicy != "" {
			a.prefs.Integrations.RuntimeUpdatePolicy = st.Config.UpdatePolicy
		}
		if st.Config.CheckIntervalHours > 0 {
			a.prefs.Integrations.RuntimeCheckIntervalHours = st.Config.CheckIntervalHours
		}
		a.preferencesChanged()
	}

	if wasLoaded && ((st.Phase == agentsvc.BinaryPhaseSucceeded && prev.Phase != agentsvc.BinaryPhaseSucceeded) ||
		(prev.RestartRequired && !st.RestartRequired) ||
		st.ExecutablePath != prev.ExecutablePath ||
		st.InstalledVersion != prev.InstalledVersion) {
		a.refreshCodexStatusAsync()
	}
}

func (a *app) refreshCodexBinaryStatusAsync() {
	if a.server.client != nil && a.server.connected {
		client := a.server.client
		gen := a.server.gen
		a.agent.binaryLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var st agentsvc.CodexBinaryState
			_, err := client.Call(ctx, "codex.binary.status", nil, &st)
			a.runOnCodexBinaryMain(func() {
				if a.server.gen != gen {
					return
				}
				a.agent.binaryLoading = false
				if err == nil {
					a.applyCodexBinaryState(st)
				}
				a.invalidateAllWindows()
			})
		}()
		return
	}
	if a.agent.localSvc != nil {
		st := a.agent.localSvc.CodexBinaryStatus(context.Background())
		a.applyCodexBinaryState(st)
		a.invalidateAllWindows()
	}
}

func shouldApplyBinaryRPCState(cur, incoming agentsvc.CodexBinaryState) bool {
	if incoming.Driver == "" {
		return false
	}
	if incoming.OperationID != "" && incoming.OperationID == cur.OperationID &&
		codexBinaryPhaseActive(incoming.Phase) && !codexBinaryPhaseActive(cur.Phase) {
		return false
	}
	return true
}

func (a *app) runCodexBinaryRPC(method string, payload any, timeout time.Duration) {
	if a.server.client != nil && a.server.connected {
		client := a.server.client
		gen := a.server.gen
		a.agent.binaryReqBusy = true
		a.invalidateAllWindows()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			var st agentsvc.CodexBinaryState
			_, err := client.Call(ctx, method, payload, &st)
			a.runOnCodexBinaryMain(func() {
				if a.server.gen != gen {
					return
				}
				a.agent.binaryReqBusy = false
				if err == nil && shouldApplyBinaryRPCState(a.agent.binary, st) {
					a.applyCodexBinaryState(st)
				} else if err != nil {
					a.refreshCodexBinaryStatusAsync()
				}
				a.invalidateAllWindows()
			})
		}()
		return
	}

	svc := a.agent.localSvc
	if svc == nil && a.runtimeReady {
		svc = a.ensureLocalAgentSvc()
	}
	if svc == nil {
		return
	}

	switch method {
	case "codex.binary.configure":
		cfg, _ := payload.(agentsvc.CodexBinaryConfig)
		if st, err := svc.ConfigureCodexBinary(context.Background(), cfg); err == nil {
			a.applyCodexBinaryState(st)
		}
		a.invalidateAllWindows()
	case "codex.binary.install":
		opts, _ := payload.(agentsvc.CodexInstallOptions)
		if st, err := svc.StartCodexBinaryInstall(context.Background(), opts); err == nil {
			a.applyCodexBinaryState(st)
		}
		a.invalidateAllWindows()
	case "codex.binary.cancel":
		opID := a.agent.binary.OperationID
		if m, ok := payload.(map[string]any); ok {
			if v, _ := m["operation_id"].(string); v != "" {
				opID = v
			}
		}
		if st, err := svc.CancelCodexBinaryInstall(context.Background(), opID); err == nil {
			a.applyCodexBinaryState(st)
		}
		a.invalidateAllWindows()
	case "codex.binary.update":
		if st, err := svc.StartCodexBinaryUpdate(context.Background()); err == nil {
			a.applyCodexBinaryState(st)
		}
		a.invalidateAllWindows()
	case "codex.binary.uninstall":
		if st, err := svc.UninstallCLIRuntime(context.Background(), agentsvc.EngineCodex); err == nil {
			a.applyCodexBinaryState(st)
		} else {
			a.applyCodexBinaryState(svc.CodexBinaryStatus(context.Background()))
		}
		a.invalidateAllWindows()
	case "codex.binary.check_updates":
		a.agent.binaryReqBusy = true
		a.invalidateAllWindows()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			st, _ := svc.CheckCodexBinaryUpdates(ctx)
			a.runOnCodexBinaryMain(func() {
				a.agent.binaryReqBusy = false
				a.applyCodexBinaryState(st)
				a.invalidateAllWindows()
			})
		}()
	}
}

func (a *app) configureCodexBinaryConfig(cfg agentsvc.CodexBinaryConfig) {
	a.agent.binaryModeDraft = cfg.Mode
	a.agent.binaryCustomPathDraft = cfg.CustomBinaryPath
	a.agent.binaryPathDirty = false

	a.prefs.Integrations.AgentMode = cfg.Mode
	a.prefs.Integrations.CodexBinaryPath = cfg.CustomBinaryPath
	if cfg.Channel != "" {
		a.prefs.Integrations.AgentChannel = cfg.Channel
	}
	if cfg.UpdatePolicy != "" {
		a.prefs.Integrations.RuntimeUpdatePolicy = cfg.UpdatePolicy
	}
	if cfg.CheckIntervalHours > 0 {
		a.prefs.Integrations.RuntimeCheckIntervalHours = cfg.CheckIntervalHours
	}
	a.prefs.Integrations.AutoUpdateEngines = cfg.AutoUpdateEngines
	a.preferencesChanged()

	a.runCodexBinaryRPC("codex.binary.configure", cfg, 10*time.Second)
}

func (a *app) checkCodexBinaryUpdatesAsync() {
	a.runCodexBinaryRPC("codex.binary.check_updates", nil, 25*time.Second)
}

func (a *app) installCodexBinaryAsync(reinstall bool) {
	a.runCodexBinaryRPC("codex.binary.install", agentsvc.CodexInstallOptions{Reinstall: reinstall}, 10*time.Second)
}

func (a *app) cancelCodexBinaryInstallAsync() {
	a.runCodexBinaryRPC("codex.binary.cancel", map[string]any{"operation_id": a.agent.binary.OperationID}, 10*time.Second)
}

func (a *app) updateCodexBinaryAsync() {
	a.runCodexBinaryRPC("codex.binary.update", nil, 15*time.Second)
}

func (a *app) confirmCodexBinaryUninstall() {
	var st agentsvc.CodexBinaryState
	if previewSID := a.settingsPreviewServerID(); previewSID != localServerID {
		if r := a.remoteDeviceSettings(previewSID); r != nil {
			st = r.codexBinary
		}
	} else {
		st = a.currentCodexBinaryState()
	}
	if st.CanRemove && st.Source != agentsvc.BinarySourceManaged {
		a.confirmExternalCLIUninstall(agentsvc.EngineCodex)
		return
	}
	a.agent.binaryConfirmOpen = true
	a.invalidateAllWindows()
}

func (a *app) uninstallCodexBinaryAsync() {
	a.runCodexBinaryRPC("codex.binary.uninstall", nil, 15*time.Second)
}

func (a *app) currentAntigravityBinaryState() agentsvc.CodexBinaryState {
	if a.agent.agyBinaryLoaded {
		return a.agent.agyBinary
	}
	mode := a.prefs.Integrations.AntigravityMode
	if mode == "" {
		mode = agentsvc.BinaryModeAuto
	}
	ch := a.prefs.Integrations.AntigravityChannel
	if ch == "" {
		ch = agentsvc.BinaryChannelStable
	}
	return agentsvc.CodexBinaryState{
		Driver: agentsvc.EngineAntigravity,
		Config: agentsvc.CodexBinaryConfig{
			Mode:               mode,
			CustomBinaryPath:   a.prefs.Integrations.AntigravityBinaryPath,
			Channel:            ch,
			AutoUpdateEngines:  a.prefs.Integrations.AutoUpdateEngines,
			UpdatePolicy:       a.prefs.Integrations.RuntimeUpdatePolicy,
			CheckIntervalHours: a.prefs.Integrations.RuntimeCheckIntervalHours,
		},
		Phase: agentsvc.BinaryPhaseIdle,
	}
}

func (a *app) applyAntigravityBinaryState(st agentsvc.CodexBinaryState) {
	a.agent.agyBinary = st
	a.agent.agyBinaryLoaded = true
	a.agent.antigravity.Installed = st.Installed
	a.agent.antigravity.BinaryPath = st.ExecutablePath
	if st.InstalledVersion != "" {
		a.agent.antigravity.ServerVersion = st.InstalledVersion
	}

	if st.Config.Mode != "" &&
		(a.prefs.Integrations.AntigravityMode != st.Config.Mode ||
			a.prefs.Integrations.AntigravityBinaryPath != st.Config.CustomBinaryPath ||
			a.prefs.Integrations.AntigravityChannel != st.Config.Channel) {
		a.prefs.Integrations.AntigravityMode = st.Config.Mode
		a.prefs.Integrations.AntigravityBinaryPath = st.Config.CustomBinaryPath
		if st.Config.Channel != "" {
			a.prefs.Integrations.AntigravityChannel = st.Config.Channel
		}
		a.preferencesChanged()
	}
}

func (a *app) refreshAntigravityBinaryStatusAsync() {
	if a.server.client != nil && a.server.connected {
		client := a.server.client
		gen := a.server.gen
		a.agent.agyBinaryLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			var st agentsvc.CodexBinaryState
			_, err := client.Call(ctx, "antigravity.binary.status", nil, &st)
			a.runOnCodexBinaryMain(func() {
				if a.server.gen != gen {
					return
				}
				a.agent.agyBinaryLoading = false
				if err == nil {
					a.applyAntigravityBinaryState(st)
				}
				a.invalidateAllWindows()
			})
		}()
		return
	}
	if a.agent.localSvc != nil {
		st := a.agent.localSvc.AntigravityBinaryStatus(context.Background())
		a.applyAntigravityBinaryState(st)
		a.invalidateAllWindows()
	}
}

func (a *app) runAntigravityBinaryRPC(method string, payload any, timeout time.Duration) {
	if a.server.client != nil && a.server.connected {
		client := a.server.client
		gen := a.server.gen
		a.agent.agyBinaryReqBusy = true
		a.invalidateAllWindows()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			var st agentsvc.CodexBinaryState
			_, err := client.Call(ctx, method, payload, &st)
			a.runOnCodexBinaryMain(func() {
				if a.server.gen != gen {
					return
				}
				a.agent.agyBinaryReqBusy = false
				if err == nil && shouldApplyBinaryRPCState(a.agent.agyBinary, st) {
					a.applyAntigravityBinaryState(st)
				} else if err != nil {
					a.refreshAntigravityBinaryStatusAsync()
				}
				a.invalidateAllWindows()
			})
		}()
		return
	}

	svc := a.agent.localSvc
	if svc == nil && a.runtimeReady {
		svc = a.ensureLocalAgentSvc()
	}
	if svc == nil {
		return
	}

	switch method {
	case "antigravity.binary.configure":
		cfg, _ := payload.(agentsvc.CodexBinaryConfig)
		if st, err := svc.ConfigureAntigravityBinary(context.Background(), cfg); err == nil {
			a.applyAntigravityBinaryState(st)
		}
		a.invalidateAllWindows()
	case "antigravity.binary.install":
		opts, _ := payload.(agentsvc.CodexInstallOptions)
		if st, err := svc.StartAntigravityBinaryInstall(context.Background(), opts); err == nil {
			a.applyAntigravityBinaryState(st)
		}
		a.invalidateAllWindows()
	case "antigravity.binary.cancel":
		opID := a.agent.agyBinary.OperationID
		if m, ok := payload.(map[string]any); ok {
			if v, _ := m["operation_id"].(string); v != "" {
				opID = v
			}
		}
		if st, err := svc.CancelAntigravityBinaryInstall(context.Background(), opID); err == nil {
			a.applyAntigravityBinaryState(st)
		}
		a.invalidateAllWindows()
	case "antigravity.binary.update":
		if st, err := svc.StartAntigravityBinaryUpdate(context.Background()); err == nil {
			a.applyAntigravityBinaryState(st)
		}
		a.invalidateAllWindows()
	case "antigravity.binary.uninstall":
		if st, err := svc.UninstallCLIRuntime(context.Background(), agentsvc.EngineAntigravity); err == nil {
			a.applyAntigravityBinaryState(st)
		} else {
			a.applyAntigravityBinaryState(svc.AntigravityBinaryStatus(context.Background()))
		}
		a.invalidateAllWindows()
	case "antigravity.binary.check_updates":
		a.agent.agyBinaryReqBusy = true
		a.invalidateAllWindows()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			st, _ := svc.CheckAntigravityBinaryUpdates(ctx)
			a.runOnCodexBinaryMain(func() {
				a.agent.agyBinaryReqBusy = false
				a.applyAntigravityBinaryState(st)
				a.invalidateAllWindows()
			})
		}()
	}
}

func (a *app) configureAntigravityBinaryConfig(cfg agentsvc.CodexBinaryConfig) {
	a.prefs.Integrations.AntigravityMode = cfg.Mode
	a.prefs.Integrations.AntigravityBinaryPath = cfg.CustomBinaryPath
	if cfg.Channel != "" {
		a.prefs.Integrations.AntigravityChannel = cfg.Channel
	}
	if cfg.UpdatePolicy != "" {
		a.prefs.Integrations.RuntimeUpdatePolicy = cfg.UpdatePolicy
	}
	if cfg.CheckIntervalHours > 0 {
		a.prefs.Integrations.RuntimeCheckIntervalHours = cfg.CheckIntervalHours
	}
	a.prefs.Integrations.AutoUpdateEngines = cfg.AutoUpdateEngines
	a.preferencesChanged()

	a.runAntigravityBinaryRPC("antigravity.binary.configure", cfg, 10*time.Second)
}

func cliRuntimeUpdatePolicyOptions(tx locales.Messages) []selectOption {
	return []selectOption{
		{Value: agentsvc.BinaryUpdatePolicyCheck, Label: tx.CliRuntimesPolicyCheck()},
		{Value: agentsvc.BinaryUpdatePolicyAuto, Label: tx.CliRuntimesPolicyAuto()},
		{Value: agentsvc.BinaryUpdatePolicyManual, Label: tx.CliRuntimesPolicyManual()},
	}
}

func (a *app) cliRuntimeUpdatePreferencesChanged() {
	a.prefs.Integrations.normalize()
	a.preferencesChanged()

	ip := a.prefs.Integrations
	agentMode := ip.AgentMode
	if agentMode == "" {
		agentMode = agentsvc.BinaryModeAuto
	}
	agentCh := ip.AgentChannel
	if agentCh == "" {
		agentCh = agentsvc.BinaryChannelStable
	}
	a.runCodexBinaryRPC("codex.binary.configure", agentsvc.CodexBinaryConfig{
		Mode:               agentMode,
		CustomBinaryPath:   ip.CodexBinaryPath,
		Channel:            agentCh,
		AutoUpdateEngines:  ip.AutoUpdateEngines,
		UpdatePolicy:       ip.RuntimeUpdatePolicy,
		CheckIntervalHours: ip.RuntimeCheckIntervalHours,
	}, 10*time.Second)

	agyMode := ip.AntigravityMode
	if agyMode == "" {
		agyMode = agentsvc.BinaryModeAuto
	}
	agyCh := ip.AntigravityChannel
	if agyCh == "" {
		agyCh = agentsvc.BinaryChannelStable
	}
	a.runAntigravityBinaryRPC("antigravity.binary.configure", agentsvc.CodexBinaryConfig{
		Mode:               agyMode,
		CustomBinaryPath:   ip.AntigravityBinaryPath,
		Channel:            agyCh,
		AutoUpdateEngines:  ip.AutoUpdateEngines,
		UpdatePolicy:       ip.RuntimeUpdatePolicy,
		CheckIntervalHours: ip.RuntimeCheckIntervalHours,
	}, 10*time.Second)

	a.configureExternalCLISharedPolicy(ip.RuntimeUpdatePolicy, ip.RuntimeCheckIntervalHours)
}

func (a *app) refreshIntegrationsRuntimesAsync() {
	a.refreshKongCLIStatusAsync()
	a.refreshCodexBinaryStatusAsync()
	a.refreshAntigravityBinaryStatusAsync()
	a.refreshExternalCLIBinariesAsync()
}

// autoCheckCLIRuntimesAsync triggers a throttled background check (and idle update if configured)
// when opening Integrations or waking from system sleep, without flickering UI busy state when not overdue.
func (a *app) autoCheckCLIRuntimesAsync() {
	if os.Getenv("KONG_DISABLE_AUTO_UPDATE_CHECK") == "1" {
		return
	}
	if os.Getenv("CI") == "true" && os.Getenv("KONG_FORCE_AUTO_UPDATE_CHECK") != "1" {
		return
	}
	a.prefs.Integrations.normalize()
	if a.prefs.Integrations.RuntimeUpdatePolicy == agentsvc.BinaryUpdatePolicyManual {
		return
	}

	if a.server.client != nil && a.server.connected {
		client := a.server.client
		gen := a.server.gen
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			var cSt agentsvc.CodexBinaryState
			_, cErr := client.Call(ctx, "codex.binary.auto_check", nil, &cSt)
			var gSt agentsvc.CodexBinaryState
			_, gErr := client.Call(ctx, "antigravity.binary.auto_check", nil, &gSt)
			var extMap map[string]agentsvc.CodexBinaryState
			_, extErr := client.Call(ctx, "cli.runtime.auto_check", nil, &extMap)
			a.runOnCodexBinaryMain(func() {
				if a.server.gen != gen {
					return
				}
				changed := false
				if cErr == nil && shouldApplyBinaryRPCState(a.agent.binary, cSt) {
					a.applyCodexBinaryState(cSt)
					changed = true
				}
				if gErr == nil && shouldApplyBinaryRPCState(a.agent.agyBinary, gSt) {
					a.applyAntigravityBinaryState(gSt)
					changed = true
				}
				if extErr == nil && len(extMap) > 0 {
					for drv, st := range extMap {
						if shouldApplyBinaryRPCState(a.agent.extBinaries[drv], st) {
							a.applyExternalCLIBinaryState(st)
							changed = true
						}
					}
				}
				if changed {
					a.invalidateAllWindows()
				}
			})
		}()
		return
	}

	if svc := a.agent.localSvc; svc != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cSt, cErr := svc.MaybeAutoCheckCodexBinary(ctx, false)
			gSt, gErr := svc.MaybeAutoCheckAntigravityBinary(ctx, false)
			extMap := svc.MaybeAutoCheckExternalCLIBinaries(ctx, false)
			a.runOnCodexBinaryMain(func() {
				if cErr == nil {
					a.applyCodexBinaryState(cSt)
				}
				if gErr == nil {
					a.applyAntigravityBinaryState(gSt)
				}
				if len(extMap) > 0 {
					a.applyExternalCLIRuntimesMap(extMap)
				}
				a.invalidateAllWindows()
			})
		}()
	}
}

func (a *app) ensureExtCLIMaps() {
	if a.agent.extBinaries == nil {
		a.agent.extBinaries = make(map[string]agentsvc.CodexBinaryState)
	}
	if a.agent.extBinaryLoaded == nil {
		a.agent.extBinaryLoaded = make(map[string]bool)
	}
	if a.agent.extBinaryReqBusy == nil {
		a.agent.extBinaryReqBusy = make(map[string]bool)
	}
	if a.agent.extBinariesByServer == nil {
		a.agent.extBinariesByServer = make(map[string]map[string]agentsvc.CodexBinaryState)
	}
	if a.agent.extBinariesServerLoaded == nil {
		a.agent.extBinariesServerLoaded = make(map[string]bool)
	}
	if a.agent.extBinariesServerLoading == nil {
		a.agent.extBinariesServerLoading = make(map[string]bool)
	}
	if a.agent.extModels == nil {
		a.agent.extModels = make(map[string][]agentsvc.ModelOption)
	}
	if a.agent.extModelsLoaded == nil {
		a.agent.extModelsLoaded = make(map[string]bool)
	}
	if a.agent.extModelsLoading == nil {
		a.agent.extModelsLoading = make(map[string]bool)
	}
	if a.agent.extModelsFailedAt == nil {
		a.agent.extModelsFailedAt = make(map[string]time.Time)
	}
}

func (a *app) customPathPrefForExtDriver(driver string) string {
	switch driver {
	case agentsvc.EngineClaude:
		return a.prefs.Integrations.ClaudeBinaryPath
	case agentsvc.EngineCursor:
		return a.prefs.Integrations.CursorBinaryPath
	case agentsvc.EngineOpenCode:
		return a.prefs.Integrations.OpenCodeBinaryPath
	case agentsvc.EngineGrok:
		return a.prefs.Integrations.GrokBinaryPath
	case agentsvc.EnginePi:
		return a.prefs.Integrations.PiBinaryPath
	case agentsvc.EngineKimi:
		return a.prefs.Integrations.KimiBinaryPath
	default:
		return ""
	}
}

func (a *app) currentExternalCLIBinaryState(driver string) agentsvc.CodexBinaryState {
	a.ensureExtCLIMaps()
	if a.agent.extBinaryLoaded[driver] {
		return a.agent.extBinaries[driver]
	}
	customPath := a.customPathPrefForExtDriver(driver)
	mode := agentsvc.BinaryModeAuto
	if customPath != "" {
		mode = agentsvc.BinaryModeCustom
	}
	return agentsvc.CodexBinaryState{
		Driver: driver,
		Config: agentsvc.CodexBinaryConfig{
			Mode:               mode,
			CustomBinaryPath:   customPath,
			Channel:            agentsvc.BinaryChannelStable,
			AutoUpdateEngines:  a.prefs.Integrations.AutoUpdateEngines,
			UpdatePolicy:       a.prefs.Integrations.RuntimeUpdatePolicy,
			CheckIntervalHours: a.prefs.Integrations.RuntimeCheckIntervalHours,
		},
		Phase: agentsvc.BinaryPhaseIdle,
	}
}

func (a *app) applyExternalCLIBinaryState(st agentsvc.CodexBinaryState) {
	if st.Driver == "" {
		return
	}
	a.ensureExtCLIMaps()
	a.agent.extBinaries[st.Driver] = st
	a.agent.extBinaryLoaded[st.Driver] = true
}

func (a *app) applyCLIRuntimeBinaryState(st agentsvc.CodexBinaryState) {
	switch st.Driver {
	case agentsvc.EngineCodex:
		a.applyCodexBinaryState(st)
	case agentsvc.EngineAntigravity:
		a.applyAntigravityBinaryState(st)
	default:
		a.applyExternalCLIBinaryState(st)
	}
}

func (a *app) currentCLIRuntimeBinaryState(driver string) agentsvc.CodexBinaryState {
	switch driver {
	case agentsvc.EngineCodex:
		return a.currentCodexBinaryState()
	case agentsvc.EngineAntigravity:
		return a.currentAntigravityBinaryState()
	default:
		a.ensureExtCLIMaps()
		return a.agent.extBinaries[driver]
	}
}

func (a *app) refreshCLIRuntimeBinaryAsync(driver string) {
	switch driver {
	case agentsvc.EngineCodex:
		a.refreshCodexBinaryStatusAsync()
	case agentsvc.EngineAntigravity:
		a.refreshAntigravityBinaryStatusAsync()
	default:
		a.refreshExternalCLIBinariesAsync()
	}
}

func (a *app) setCLIRuntimeReqBusy(driver string, busy bool) {
	switch driver {
	case agentsvc.EngineCodex:
		a.agent.binaryReqBusy = busy
	case agentsvc.EngineAntigravity:
		a.agent.agyBinaryReqBusy = busy
	default:
		a.ensureExtCLIMaps()
		a.agent.extBinaryReqBusy[driver] = busy
	}
}

func (a *app) externalCLIBinaryStateForServer(serverID, driver string) (agentsvc.CodexBinaryState, bool) {
	a.ensureExtCLIMaps()
	sid := normalizeServerID(serverID)
	drv := agentsvc.NormalizeEngine(driver)
	if sid == localServerID {
		return a.currentExternalCLIBinaryState(drv), a.agent.extBinaryLoaded[drv]
	}
	if byDrv := a.agent.extBinariesByServer[sid]; byDrv != nil {
		if st, ok := byDrv[drv]; ok {
			return st, true
		}
	}
	if !a.agent.extBinariesServerLoaded[sid] && !a.agent.extBinariesServerLoading[sid] {
		a.refreshExternalCLIBinariesForServerAsync(sid)
	}
	return agentsvc.CodexBinaryState{Driver: drv, Phase: agentsvc.BinaryPhaseIdle}, a.agent.extBinariesServerLoaded[sid]
}

func (a *app) refreshExternalCLIBinariesForServerAsync(serverID string) {
	a.ensureExtCLIMaps()
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		a.refreshExternalCLIBinariesAsync()
		return
	}
	if a.agent.extBinariesServerLoading[sid] {
		return
	}
	client := a.serverClientFor(sid)
	if client == nil {
		return
	}
	gen := a.serverGenFor(sid)
	a.agent.extBinariesServerLoading[sid] = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var m map[string]agentsvc.CodexBinaryState
		_, err := client.Call(ctx, "cli.runtime.list", nil, &m)
		a.runOnCodexBinaryMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			a.ensureExtCLIMaps()
			a.agent.extBinariesServerLoading[sid] = false
			a.agent.extBinariesServerLoaded[sid] = true
			if err != nil {
				return
			}
			prev := a.agent.extBinariesByServer[sid]
			changed := len(prev) != len(m)
			if !changed {
				for k, v := range m {
					pv, ok := prev[k]
					if !ok || pv.Installed != v.Installed || pv.ExecutablePath != v.ExecutablePath ||
						pv.InstalledVersion != v.InstalledVersion || pv.AuthStatus != v.AuthStatus ||
						pv.Phase != v.Phase {
						changed = true
						break
					}
				}
			}
			a.agent.extBinariesByServer[sid] = m
			if changed {
				a.invalidateAllWindows()
			}
		})
	}()
}

func (a *app) externalEngineModelsKey(serverID, engine string) string {
	return normalizeServerID(serverID) + "::" + agentsvc.NormalizeEngine(engine)
}

const extModelsRetryCooldown = 15 * time.Second

func (a *app) clearExternalEngineModelsCacheForServer(serverID string) {
	sid := normalizeServerID(serverID)
	prefix := sid + "::"
	a.ensureExtCLIMaps()
	for k := range a.agent.extModelsLoaded {
		if strings.HasPrefix(k, prefix) {
			delete(a.agent.extModelsLoaded, k)
		}
	}
	for k := range a.agent.extModelsFailedAt {
		if strings.HasPrefix(k, prefix) {
			delete(a.agent.extModelsFailedAt, k)
		}
	}
}

func (a *app) externalEngineModelsLoadingForServer(serverID, engine string) bool {
	a.ensureExtCLIMaps()
	sid := normalizeServerID(serverID)
	eng := agentsvc.NormalizeEngine(engine)
	return a.agent.extModelsLoading[a.externalEngineModelsKey(sid, eng)]
}

func (a *app) externalEngineModelsForServer(serverID, engine string) []agentsvc.ModelOption {
	a.ensureExtCLIMaps()
	sid := normalizeServerID(serverID)
	eng := agentsvc.NormalizeEngine(engine)
	key := a.externalEngineModelsKey(sid, eng)
	if models, ok := a.agent.extModels[key]; ok && len(models) > 0 {
		return models
	}
	failedRecently := false
	if failedAt, ok := a.agent.extModelsFailedAt[key]; ok && time.Since(failedAt) < extModelsRetryCooldown {
		failedRecently = true
	}
	if !a.agent.extModelsLoaded[key] && !a.agent.extModelsLoading[key] && !failedRecently {
		st, _ := a.externalCLIBinaryStateForServer(sid, eng)
		if st.Installed {
			a.refreshExternalEngineModelsAsync(sid, eng, false)
		}
	}
	return a.agent.extModels[key]
}

func (a *app) refreshExternalEngineModelsAsync(serverID, engine string, refresh bool) {
	a.ensureExtCLIMaps()
	sid := normalizeServerID(serverID)
	eng := agentsvc.NormalizeEngine(engine)
	if !isSecondaryOptionalCLIDriver(eng) {
		return
	}
	key := a.externalEngineModelsKey(sid, eng)
	if a.agent.extModelsLoading[key] {
		return
	}
	client := a.serverClientFor(sid)
	gen := a.serverGenFor(sid)
	if client != nil {
		a.agent.extModelsLoading[key] = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			var resp struct {
				Driver string                 `json:"driver"`
				Models []agentsvc.ModelOption `json:"models"`
			}
			_, err := client.Call(ctx, "cli.runtime.models", map[string]any{
				"driver":  eng,
				"refresh": refresh,
			}, &resp)
			a.runOnCodexBinaryMain(func() {
				a.ensureExtCLIMaps()
				a.agent.extModelsLoading[key] = false
				if a.serverGenFor(sid) != gen {
					return
				}
				if err == nil {
					a.agent.extModelsLoaded[key] = true
					delete(a.agent.extModelsFailedAt, key)
					a.agent.extModels[key] = resp.Models
					a.invalidateAllWindows()
				} else {
					a.agent.extModelsFailedAt[key] = time.Now()
					a.invalidateAllWindows()
				}
			})
		}()
		return
	}
	if sid == localServerID && a.agent.localSvc != nil {
		svc := a.agent.localSvc
		a.agent.extModelsLoading[key] = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			models, err := svc.ExternalEngineModels(ctx, eng, refresh)
			a.runOnCodexBinaryMain(func() {
				a.ensureExtCLIMaps()
				a.agent.extModelsLoading[key] = false
				if err == nil {
					a.agent.extModelsLoaded[key] = true
					delete(a.agent.extModelsFailedAt, key)
					a.agent.extModels[key] = models
					a.invalidateAllWindows()
				} else {
					a.agent.extModelsFailedAt[key] = time.Now()
					a.invalidateAllWindows()
				}
			})
		}()
	}
}

func (a *app) applyExternalCLIRuntimesMap(m map[string]agentsvc.CodexBinaryState) {
	for _, drv := range agentsvc.ExternalCLIDrivers {
		if st, ok := m[drv]; ok {
			a.applyExternalCLIBinaryState(st)
		}
	}
}

func (a *app) refreshExternalCLIBinariesAsync() {
	a.ensureExtCLIMaps()
	if a.server.client != nil && a.server.connected {
		client := a.server.client
		gen := a.server.gen
		a.agent.extBinaryLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			var m map[string]agentsvc.CodexBinaryState
			_, err := client.Call(ctx, "cli.runtime.list", nil, &m)
			a.runOnCodexBinaryMain(func() {
				if a.server.gen != gen {
					return
				}
				a.agent.extBinaryLoading = false
				if err == nil {
					a.applyExternalCLIRuntimesMap(m)
				}
				a.invalidateAllWindows()
			})
		}()
		return
	}
	if a.agent.localSvc != nil {
		a.applyExternalCLIRuntimesMap(a.agent.localSvc.ExternalCLIRuntimesStatus(context.Background()))
		a.invalidateAllWindows()
	}
}

func (a *app) configureExternalCLISharedPolicy(policy string, intervalHours float64) {
	if a.server.client != nil && a.server.connected {
		client := a.server.client
		gen := a.server.gen
		payload := map[string]any{
			"driver":               "*",
			"update_policy":        policy,
			"check_interval_hours": intervalHours,
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var m map[string]agentsvc.CodexBinaryState
			_, err := client.Call(ctx, "cli.runtime.configure", payload, &m)
			a.runOnCodexBinaryMain(func() {
				if a.server.gen != gen {
					return
				}
				if err == nil {
					a.applyExternalCLIRuntimesMap(m)
					a.invalidateAllWindows()
				}
			})
		}()
		return
	}
	if svc := a.agent.localSvc; svc != nil {
		m := svc.ConfigureExternalCLISharedPolicy(context.Background(), policy, intervalHours)
		a.applyExternalCLIRuntimesMap(m)
		a.invalidateAllWindows()
	}
}

func (a *app) runExternalCLIBinaryRPC(driver, method string, payload any, timeout time.Duration) {
	a.ensureExtCLIMaps()
	if a.server.client != nil && a.server.connected {
		client := a.server.client
		gen := a.server.gen
		a.setCLIRuntimeReqBusy(driver, true)
		a.invalidateAllWindows()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			var st agentsvc.CodexBinaryState
			_, err := client.Call(ctx, method, payload, &st)
			a.runOnCodexBinaryMain(func() {
				if a.server.gen != gen {
					return
				}
				a.setCLIRuntimeReqBusy(driver, false)
				if err == nil && shouldApplyBinaryRPCState(a.currentCLIRuntimeBinaryState(driver), st) {
					a.applyCLIRuntimeBinaryState(st)
				} else if err != nil {
					a.refreshCLIRuntimeBinaryAsync(driver)
				}
				a.invalidateAllWindows()
			})
		}()
		return
	}

	svc := a.agent.localSvc
	if svc == nil && a.runtimeReady {
		svc = a.ensureLocalAgentSvc()
	}
	if svc == nil {
		return
	}

	switch method {
	case "cli.runtime.install":
		if st, err := svc.StartExternalCLIBinaryInstall(context.Background(), driver); err == nil {
			a.applyExternalCLIBinaryState(st)
		} else if cur, sErr := svc.ExternalCLIBinaryStatus(context.Background(), driver); sErr == nil {
			a.applyExternalCLIBinaryState(cur)
		}
		a.invalidateAllWindows()
	case "cli.runtime.update":
		if st, err := svc.StartExternalCLIBinaryUpdate(context.Background(), driver); err == nil {
			a.applyExternalCLIBinaryState(st)
		} else if cur, sErr := svc.ExternalCLIBinaryStatus(context.Background(), driver); sErr == nil {
			a.applyExternalCLIBinaryState(cur)
		}
		a.invalidateAllWindows()
	case "cli.runtime.uninstall":
		st, err := svc.UninstallCLIRuntime(context.Background(), driver)
		if err == nil || st.Driver != "" {
			a.applyCLIRuntimeBinaryState(st)
		} else {
			switch driver {
			case agentsvc.EngineCodex:
				a.applyCodexBinaryState(svc.CodexBinaryStatus(context.Background()))
			case agentsvc.EngineAntigravity:
				a.applyAntigravityBinaryState(svc.AntigravityBinaryStatus(context.Background()))
			default:
				if cur, sErr := svc.ExternalCLIBinaryStatus(context.Background(), driver); sErr == nil {
					a.applyExternalCLIBinaryState(cur)
				}
			}
		}
		a.invalidateAllWindows()
	case "cli.runtime.cancel":
		opID := a.agent.extBinaries[driver].OperationID
		if m, ok := payload.(map[string]any); ok {
			if v, _ := m["operation_id"].(string); v != "" {
				opID = v
			}
		}
		if st, err := svc.CancelExternalCLIBinaryOp(context.Background(), driver, opID); err == nil {
			a.applyExternalCLIBinaryState(st)
		}
		a.invalidateAllWindows()
	case "cli.runtime.check_updates":
		a.agent.extBinaryReqBusy[driver] = true
		a.invalidateAllWindows()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			st, _ := svc.CheckExternalCLIBinaryUpdates(ctx, driver)
			a.runOnCodexBinaryMain(func() {
				a.agent.extBinaryReqBusy[driver] = false
				a.applyExternalCLIBinaryState(st)
				a.invalidateAllWindows()
			})
		}()
	}
}

func (a *app) checkExternalCLIBinaryUpdatesAsync(driver string) {
	a.runExternalCLIBinaryRPC(driver, "cli.runtime.check_updates", map[string]any{"driver": driver}, 25*time.Second)
}

func (a *app) installExternalCLIBinaryAsync(driver string) {
	a.runExternalCLIBinaryRPC(driver, "cli.runtime.install", map[string]any{"driver": driver}, 15*time.Second)
}

func (a *app) updateExternalCLIBinaryAsync(driver string) {
	a.runExternalCLIBinaryRPC(driver, "cli.runtime.update", map[string]any{"driver": driver}, 15*time.Second)
}

func (a *app) cancelExternalCLIBinaryAsync(driver string) {
	a.ensureExtCLIMaps()
	opID := a.agent.extBinaries[driver].OperationID
	a.runExternalCLIBinaryRPC(driver, "cli.runtime.cancel", map[string]any{
		"driver":       driver,
		"operation_id": opID,
	}, 10*time.Second)
}

func (a *app) confirmExternalCLIUninstall(driver string) {
	a.agent.extConfirmDriver = driver
	a.agent.extConfirmOpen = true
	a.invalidateAllWindows()
}

func (a *app) uninstallExternalCLIBinaryAsync(driver string) {
	a.runExternalCLIBinaryRPC(driver, "cli.runtime.uninstall", map[string]any{"driver": driver}, 2*time.Minute)
}

func (a *app) applyKongCLIState(st agentsvc.KongCLICommandState) {
	a.agent.kongCLI = st
	a.agent.kongCLILoaded = true
}

func (a *app) refreshKongCLIStatusAsync() {
	if a.server.client != nil && a.server.connected {
		client := a.server.client
		gen := a.server.gen
		a.agent.kongCLILoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var st agentsvc.KongCLICommandState
			_, err := client.Call(ctx, "kong.cli.status", nil, &st)
			a.runOnCodexBinaryMain(func() {
				if a.server.gen != gen {
					return
				}
				a.agent.kongCLILoading = false
				if err == nil {
					a.applyKongCLIState(st)
				}
				a.invalidateAllWindows()
			})
		}()
		return
	}
	if a.agent.localSvc != nil {
		a.applyKongCLIState(a.agent.localSvc.KongCLIStatus(context.Background()))
		a.invalidateAllWindows()
	}
}

func (a *app) runKongCLIRPC(method string) {
	a.agent.kongCLIErrText = ""
	if a.server.client != nil && a.server.connected {
		client := a.server.client
		gen := a.server.gen
		a.agent.kongCLIReqBusy = true
		a.invalidateAllWindows()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var st agentsvc.KongCLICommandState
			_, err := client.Call(ctx, method, nil, &st)
			a.runOnCodexBinaryMain(func() {
				if a.server.gen != gen {
					return
				}
				a.agent.kongCLIReqBusy = false
				if err == nil {
					a.applyKongCLIState(st)
				} else {
					a.agent.kongCLIErrText = err.Error()
					a.refreshKongCLIStatusAsync()
				}
				a.invalidateAllWindows()
			})
		}()
		return
	}

	svc := a.agent.localSvc
	if svc == nil && a.runtimeReady {
		svc = a.ensureLocalAgentSvc()
	}
	if svc == nil {
		return
	}

	var (
		st  agentsvc.KongCLICommandState
		err error
	)
	switch method {
	case "kong.cli.install":
		st, err = svc.InstallKongCLI(context.Background())
	case "kong.cli.uninstall":
		st, err = svc.UninstallKongCLI(context.Background())
	case "kong.cli.add_to_path":
		st, err = svc.AddKongCLIToPath(context.Background())
	}
	a.applyKongCLIState(st)
	if err != nil {
		a.agent.kongCLIErrText = err.Error()
	}
	a.invalidateAllWindows()
}

func (a *app) installKongCLIAsync() {
	a.runKongCLIRPC("kong.cli.install")
}

func (a *app) uninstallKongCLIAsync() {
	a.runKongCLIRPC("kong.cli.uninstall")
}

func (a *app) addKongCLIToPathAsync() {
	a.runKongCLIRPC("kong.cli.add_to_path")
}

func (a *app) checkAntigravityBinaryUpdatesAsync() {
	a.runAntigravityBinaryRPC("antigravity.binary.check_updates", nil, 25*time.Second)
}

func (a *app) installAntigravityBinaryAsync(reinstall bool) {
	a.runAntigravityBinaryRPC("antigravity.binary.install", agentsvc.CodexInstallOptions{Reinstall: reinstall}, 10*time.Second)
}

func (a *app) cancelAntigravityBinaryInstallAsync() {
	a.runAntigravityBinaryRPC("antigravity.binary.cancel", map[string]any{"operation_id": a.agent.agyBinary.OperationID}, 10*time.Second)
}

func (a *app) updateAntigravityBinaryAsync() {
	a.runAntigravityBinaryRPC("antigravity.binary.update", nil, 15*time.Second)
}

func (a *app) confirmAntigravityBinaryUninstall() {
	var st agentsvc.CodexBinaryState
	if previewSID := a.settingsPreviewServerID(); previewSID != localServerID {
		if r := a.remoteDeviceSettings(previewSID); r != nil {
			st = r.agyBinary
		}
	} else {
		st = a.currentAntigravityBinaryState()
	}
	if st.CanRemove && st.Source != agentsvc.BinarySourceManaged {
		a.confirmExternalCLIUninstall(agentsvc.EngineAntigravity)
		return
	}
	a.agent.agyConfirmOpen = true
	a.invalidateAllWindows()
}

func (a *app) uninstallAntigravityBinaryAsync() {
	a.runAntigravityBinaryRPC("antigravity.binary.uninstall", nil, 15*time.Second)
}

type cliRuntimeRowSpec struct {
	keyPrefix          string
	icon               iconRef
	title              string
	state              agentsvc.CodexBinaryState
	reqBusy            bool
	loading            bool
	installLabel       string
	retryAriaLabel     string
	checkAriaLabel     string
	updateAriaLabelFn  func(ver string) string
	cancelAriaLabel    string
	uninstallAriaLabel string
	statusSummary      string
	errorText          string
	onInstall          func()
	onUpdate           func()
	onCheck            func()
	onCancel           func()
	onConfirmUninstall func()
}

func (a *app) kongCLISettingsSection(c *ui.Context, p uiPalette, card ui.Color) bool {
	if !a.isDesktopPlatform() || !a.agent.kongCLILoaded || !a.agent.kongCLI.Supported {
		return false
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
	st := a.agent.kongCLI
	busy := a.agent.kongCLILoading || a.agent.kongCLIReqBusy
	disableMotion := a.agentMotionDisabled(c)
	previewSID := a.settingsPreviewServerID()
	hasControlBackend := a.serverClientFor(previewSID) != nil || (previewSID == localServerID && a.agent.localSvc != nil)

	installed := st.InstalledPath != ""
	var dotColor ui.Color
	switch {
	case st.ShadowedBy != "":
		dotColor = p.Warning
	case installed && st.OnPath:
		dotColor = p.Success
	case installed:
		dotColor = p.Warning
	default:
		dotColor = p.Muted.Alpha(.5)
	}

	var desc string
	switch {
	case st.ShadowedBy != "":
		desc = tx.KongCliDescShadowedFmt(displayHomePath(st.ShadowedBy))
	case !installed:
		desc = tx.KongCliDescNotInstalled()
	case st.OnPath:
		desc = tx.KongCliDescReadyFmt(displayHomePath(st.InstalledPath))
	case st.PathSetup != nil && st.PathSetup.Added:
		desc = tx.KongCliDescPathAddedFmt(displayHomePath(st.InstalledPath), st.PathSetup.File)
	default:
		desc = tx.KongCliDescNeedsPathFmt(displayHomePath(st.InstalledPath))
	}

	settingsHeadingRow(c, p, tx.KongCliHeading(), nil, true)
	settingsCard(c, card, func() {
		ui.Row(c.Key("kong-cli-row")).Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(30, 30).Radius(8).Background(trackColor).Border(1, t.Text.Alpha(.08)).Shrink(0).Center().Children(func() {
				terminalIcon.standardView(c, p.Text)
			})
			infoCol := ui.Column(c).Grow(1).MinWidth(0).Gap(3)
			if st.InstalledPath != "" {
				infoCol.Tooltip(displayHomePath(st.InstalledPath))
			} else if st.LauncherPath != "" {
				infoCol.Tooltip(displayHomePath(st.LauncherPath))
			}
			infoCol.Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.KongCliTitle()).FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
					if installed && st.OnPath {
						codexBinBadge(c, p, "PATH", trackColor, p.Muted)
					}
				})
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					renderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), false, disableMotion)
					ui.Text(c, desc).FontSize(11.5).TextColor(p.Muted).SingleLine().Shrink(1)
				})
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if installed && !st.OnPath && st.ShadowedBy == "" && st.PathSetup != nil && !st.PathSetup.Added {
					settingsButton(c, "kong-cli-add-path", p, tx.KongCliAddToPathAction()).
						Disabled(busy || !hasControlBackend).
						OnClick(a.addKongCLIToPathAsync)
				}
				if installed {
					settingsButton(c, "kong-cli-uninstall", p, tx.KongCliRemoveAction()).
						Disabled(busy || !hasControlBackend).
						OnClick(a.uninstallKongCLIAsync)
				} else {
					settingsPrimaryButton(c, "kong-cli-install", p, tx.KongCliInstallAction()).
						Disabled(busy || !hasControlBackend || st.ShadowedBy != "").
						OnClick(a.installKongCLIAsync)
				}
			})
		})
		if a.agent.kongCLIErrText != "" {
			ui.Column(c.Key("kong-cli-feedback")).FillWidth().Padding(0, 0, 8, 0).Children(func() {
				ui.Text(c, displayHomeText(a.agent.kongCLIErrText)).FontSize(11.5).TextColor(p.Danger).Selectable()
			})
		}
	})
	return true
}

func (a *app) externalCLIRowSpec(tx locales.Messages, driver string) cliRuntimeRowSpec {
	a.ensureExtCLIMaps()
	previewSID := a.settingsPreviewServerID()
	var st agentsvc.CodexBinaryState
	var reqBusy, loading bool
	if previewSID == localServerID {
		st = a.currentExternalCLIBinaryState(driver)
		reqBusy = a.agent.extBinaryReqBusy[driver]
		loading = a.agent.extBinaryLoading
	} else if r := a.remoteDeviceSettings(previewSID); r != nil {
		st = r.extCLIs[driver]
		if st.Driver == "" {
			st.Driver = driver
			st.Phase = agentsvc.BinaryPhaseIdle
		}
		reqBusy = r.extCLIBusy[driver]
		loading = r.extCLILoading
	}
	var (
		keyPrefix    string
		icon         iconRef
		title        string
		installLabel string
	)
	switch driver {
	case agentsvc.EngineClaude:
		keyPrefix = "claude-bin"
		icon = claudeCodeBrandIcon
		title = tx.ClaudeBinTitle()
		installLabel = tx.ClaudeBinInstallAction()
	case agentsvc.EngineOpenCode:
		keyPrefix = "opencode-bin"
		icon = openCodeBrandIcon
		title = tx.OpenCodeBinTitle()
		installLabel = tx.OpenCodeBinInstallAction()
	case agentsvc.EngineGrok:
		keyPrefix = "grok-bin"
		icon = grokBrandIcon
		title = tx.GrokBinTitle()
		installLabel = tx.GrokBinInstallAction()
	case agentsvc.EnginePi:
		keyPrefix = "pi-bin"
		icon = piBrandIcon
		title = tx.PiBinTitle()
		installLabel = tx.PiBinInstallAction()
	case agentsvc.EngineCursor:
		keyPrefix = "cursor-bin"
		icon = cursorBrandIcon
		title = tx.CursorBinTitle()
		installLabel = tx.CursorBinInstallAction()
	case agentsvc.EngineKimi:
		keyPrefix = "kimi-bin"
		icon = kimiBrandIcon
		title = tx.KimiBinTitle()
		installLabel = tx.KimiBinInstallAction()
	}
	drv := driver
	opID := st.OperationID
	return cliRuntimeRowSpec{
		keyPrefix:      keyPrefix,
		icon:           icon,
		title:          title,
		state:          st,
		reqBusy:        reqBusy,
		loading:        loading,
		installLabel:   installLabel,
		retryAriaLabel: tx.ExtCliRetryActionAriaFmt(title),
		checkAriaLabel: tx.ExtCliCheckUpdatesAriaFmt(title),
		updateAriaLabelFn: func(ver string) string {
			return tx.ExtCliUpdateActionAriaFmt(title, ver)
		},
		cancelAriaLabel:    tx.ExtCliCancelActionAriaFmt(title),
		uninstallAriaLabel: tx.ExtCliUninstallActionAriaFmt(title),
		statusSummary:      extCliStatusSummary(tx, title, st),
		errorText:          extCliErrorMessage(tx, title, st),
		onInstall:          func() { a.runTargetBinaryRPC(drv, "cli.runtime.install", map[string]any{"driver": drv}, 15*time.Second) },
		onUpdate:           func() { a.runTargetBinaryRPC(drv, "cli.runtime.update", map[string]any{"driver": drv}, 15*time.Second) },
		onCheck:            func() { a.runTargetBinaryRPC(drv, "cli.runtime.check_updates", map[string]any{"driver": drv}, 25*time.Second) },
		onCancel:           func() { a.runTargetBinaryRPC(drv, "cli.runtime.cancel", map[string]any{"driver": drv, "operation_id": opID}, 10*time.Second) },
		onConfirmUninstall: func() { a.confirmExternalCLIUninstall(drv) },
	}
}

func isSecondaryOptionalCLIDriver(driver string) bool {
	switch driver {
	case agentsvc.EnginePi, agentsvc.EngineOpenCode, agentsvc.EngineGrok, agentsvc.EngineCursor, agentsvc.EngineKimi:
		return true
	default:
		return false
	}
}

func shouldAutoShowSecondaryCLI(st agentsvc.CodexBinaryState) bool {
	return st.Installed || codexBinaryPhaseActive(st.Phase) || st.ErrorKind != ""
}

func (a *app) codexBinarySettingsSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	target := a.effectiveSettingsTarget()
	previewSID := a.settingsPreviewServerID()
	renderedKongCLI := false
	if target == localServerID {
		renderedKongCLI = a.kongCLISettingsSection(c, p, card)
	}
	var agentSt, agySt agentsvc.CodexBinaryState
	var agentBusy, agentLoading, agyBusy, agyLoading bool
	if previewSID == localServerID {
		agentSt = a.currentCodexBinaryState()
		agySt = a.currentAntigravityBinaryState()
		agentBusy, agentLoading = a.agent.binaryReqBusy, a.agent.binaryLoading
		agyBusy, agyLoading = a.agent.agyBinaryReqBusy, a.agent.agyBinaryLoading
	} else if r := a.remoteDeviceSettings(previewSID); r != nil {
		agentSt = r.codexBinary
		if agentSt.Driver == "" {
			agentSt.Driver = agentsvc.EngineCodex
			agentSt.Phase = agentsvc.BinaryPhaseIdle
		}
		agySt = r.agyBinary
		if agySt.Driver == "" {
			agySt.Driver = agentsvc.EngineAntigravity
			agySt.Phase = agentsvc.BinaryPhaseIdle
		}
		agentBusy, agentLoading = r.codexBinaryBusy, r.codexBinaryLoading
		agyBusy, agyLoading = r.agyBinaryBusy, r.agyBinaryLoading
	}

	settingsHeadingRow(c, p, tx.CliRuntimesHeading(), nil, !renderedKongCLI)

	settingsCard(c, card, func() {
		// Primary always-visible CLIs in fixed order: Codex -> Claude Code -> Antigravity
		a.renderCLIRuntimeRow(c, p, cliRuntimeRowSpec{
			keyPrefix:          "codex-bin",
			icon:               codexBrandIcon,
			title:              tx.CodexBinTitle(),
			state:              agentSt,
			reqBusy:            agentBusy,
			loading:            agentLoading,
			installLabel:       tx.CodexBinInstallAction(),
			statusSummary:      codexBinStatusSummary(tx, agentSt),
			errorText:          codexBinErrorMessage(tx, agentSt),
			onInstall:          func() { a.runTargetBinaryRPC(agentsvc.EngineCodex, "codex.binary.install", agentsvc.CodexInstallOptions{}, 15*time.Second) },
			onUpdate:           func() { a.runTargetBinaryRPC(agentsvc.EngineCodex, "codex.binary.update", nil, 15*time.Second) },
			onCheck:            func() { a.runTargetBinaryRPC(agentsvc.EngineCodex, "codex.binary.check_updates", nil, 25*time.Second) },
			onCancel:           func() { a.runTargetBinaryRPC(agentsvc.EngineCodex, "codex.binary.cancel", map[string]any{"operation_id": agentSt.OperationID}, 10*time.Second) },
			onConfirmUninstall: a.confirmCodexBinaryUninstall,
		})
		settingsRule(c, p)
		a.renderCLIRuntimeRow(c, p, a.externalCLIRowSpec(tx, agentsvc.EngineClaude))
		settingsRule(c, p)
		a.renderCLIRuntimeRow(c, p, cliRuntimeRowSpec{
			keyPrefix:          "agy-bin",
			icon:               antigravityBrandIcon,
			title:              tx.AgyBinTitle(),
			state:              agySt,
			reqBusy:            agyBusy,
			loading:            agyLoading,
			installLabel:       tx.AgyBinInstallAction(),
			retryAriaLabel:     tx.AgyBinRetryActionAria(),
			checkAriaLabel:     tx.AgyBinCheckUpdatesAria(),
			updateAriaLabelFn:  tx.AgyBinUpdateActionAriaFmt,
			cancelAriaLabel:    tx.AgyBinCancelActionAria(),
			uninstallAriaLabel: tx.AgyBinUninstallActionAria(),
			statusSummary:      agyBinStatusSummary(tx, agySt),
			errorText:          agyBinErrorMessage(tx, agySt),
			onInstall:          func() { a.runTargetBinaryRPC(agentsvc.EngineAntigravity, "antigravity.binary.install", agentsvc.CodexInstallOptions{}, 15*time.Second) },
			onUpdate:           func() { a.runTargetBinaryRPC(agentsvc.EngineAntigravity, "antigravity.binary.update", nil, 15*time.Second) },
			onCheck:            func() { a.runTargetBinaryRPC(agentsvc.EngineAntigravity, "antigravity.binary.check_updates", nil, 25*time.Second) },
			onCancel:           func() { a.runTargetBinaryRPC(agentsvc.EngineAntigravity, "antigravity.binary.cancel", map[string]any{"operation_id": agySt.OperationID}, 10*time.Second) },
			onConfirmUninstall: a.confirmAntigravityBinaryUninstall,
		})

		// Secondary optional CLIs in fixed order: Pi -> OpenCode -> Grok CLI -> Cursor CLI -> Kimi CLI (shown automatically if installed/active/errored, or when expanded)
		hiddenOptionalCount := 0
		for _, drv := range []string{agentsvc.EnginePi, agentsvc.EngineOpenCode, agentsvc.EngineGrok, agentsvc.EngineCursor, agentsvc.EngineKimi} {
			spec := a.externalCLIRowSpec(tx, drv)
			if shouldAutoShowSecondaryCLI(spec.state) {
				settingsRule(c, p)
				a.renderCLIRuntimeRow(c, p, spec)
			} else {
				hiddenOptionalCount++
				if a.agent.extMoreExpanded {
					settingsRule(c, p)
					a.renderCLIRuntimeRow(c, p, spec)
				}
			}
		}

		if hiddenOptionalCount > 0 {
			settingsRule(c, p)
			toggleLabel := tx.CliRuntimesMoreShowFmt(hiddenOptionalCount)
			if a.agent.extMoreExpanded {
				toggleLabel = tx.CliRuntimesMoreHide()
			}
			moreBtn := ui.ButtonBase(c.Key("cli-runtimes-more-toggle")).
				FillWidth().MinHeight(34).Padding(6, 4).Radius(6).Gap(6).AlignItems(ui.Center).Justify(ui.Start).
				Label(toggleLabel).
				OnClick(func() {
					a.agent.extMoreExpanded = !a.agent.extMoreExpanded
					a.invalidateAllWindows()
				})
			if moreBtn.Hovered() {
				moreBtn.Background(p.Hover)
			}
			moreBtn.Children(func() {
				chevronUpDown.standardView(c, p.Muted)
				ui.Text(c, toggleLabel).FontSize(12).FontWeight(500).TextColor(p.Muted).SingleLine()
			})
		}

		policyVal := a.prefs.Integrations.RuntimeUpdatePolicy
		intervalVal := a.prefs.Integrations.RuntimeCheckIntervalHours
		if previewSID != localServerID {
			if agentSt.Config.UpdatePolicy != "" {
				policyVal = agentSt.Config.UpdatePolicy
			}
			if agentSt.Config.CheckIntervalHours > 0 {
				intervalVal = agentSt.Config.CheckIntervalHours
			}
		}
		if policyVal == "" {
			policyVal = agentsvc.BinaryUpdatePolicyCheck
		}
		if intervalVal <= 0 {
			intervalVal = agentsvc.DefaultBinaryCheckIntervalHours
		}
		settingsRule(c, p)
		settingsRow(c, p, tx.CliRuntimesAutoLabel(), tx.CliRuntimesAutoDesc(), func() {
			settingsSelect(c.Key("cli-runtimes-update-policy"), &policyVal, cliRuntimeUpdatePolicyOptions(tx)).
				MinWidth(190).Label(tx.CliRuntimesAutoLabel()).OnChange(func() {
				a.configureRuntimeUpdatePolicyForTargets(policyVal, intervalVal)
			})
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.CliRuntimesIntervalLabel(), tx.CliRuntimesIntervalDesc(), func() {
			ui.NumberInput(c.Key("cli-runtimes-interval-hours"), &intervalVal, 1, 24, 1).
				Width(104).
				Disabled(policyVal == agentsvc.BinaryUpdatePolicyManual).
				Label(tx.CliRuntimesIntervalLabel()).
				OnChange(func() {
					a.configureRuntimeUpdatePolicyForTargets(policyVal, intervalVal)
				})
		})
	})

	a.claudeAccountSettingsSection(c, p, card)
	a.antigravityAccountSettingsSection(c, p, card)
}

func (a *app) renderCLIRuntimeRow(c *ui.Context, p uiPalette, spec cliRuntimeRowSpec) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
	st := spec.state

	active := codexBinaryPhaseActive(st.Phase)
	busy := active || spec.reqBusy || spec.loading
	disableMotion := a.agentMotionDisabled(c)
	previewSID := a.settingsPreviewServerID()
	hasControlBackend := a.serverClientFor(previewSID) != nil || (previewSID == localServerID && a.agent.localSvc != nil)

	ui.Row(c.Key(spec.keyPrefix+"-row")).Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(30, 30).Radius(8).Background(trackColor).Border(1, t.Text.Alpha(.08)).Shrink(0).Center().Children(func() {
			spec.icon.standardView(c, p.Text)
		})
		infoCol := ui.Column(c).Grow(1).MinWidth(0).Gap(3)
		if st.ExecutablePath != "" {
			infoCol.Tooltip(displayHomePath(st.ExecutablePath))
		}
		infoCol.Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, spec.title).FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
				if st.Installed {
					if srcLabel := codexBinSourceLabel(tx, st.Source); srcLabel != "" {
						codexBinBadge(c, p, srcLabel, trackColor, p.Muted)
					}
					if st.Compatibility == "legacy" {
						codexBinBadge(c, p, tx.CodexBinCompatLegacyBadge(), p.WarningContainer, p.WarningOnContainer)
					}
				}
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if active {
					renderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
				} else {
					dotColor := codexBinStatusDotColor(p, st)
					renderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), false, disableMotion)
				}
				ui.Text(c, spec.statusSummary).FontSize(11.5).TextColor(p.Muted).SingleLine().Shrink(1)
			})
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if active {
				if st.Phase == agentsvc.BinaryPhaseDownloading || st.Phase == agentsvc.BinaryPhaseUpdating {
					btn := settingsButton(c, spec.keyPrefix+"-cancel", p, tx.CodexBinCancelAction()).
						Disabled(spec.reqBusy || !hasControlBackend).
						OnClick(spec.onCancel)
					if spec.cancelAriaLabel != "" {
						btn.Label(spec.cancelAriaLabel)
					}
				}
				return
			}

			if !st.Installed {
				label := spec.installLabel
				isRetry := st.Phase == agentsvc.BinaryPhaseFailed || st.Phase == agentsvc.BinaryPhaseCancelled
				if isRetry {
					label = tx.CodexBinRetryAction()
				}
				btn := settingsPrimaryButton(c, spec.keyPrefix+"-install", p, label).
					Disabled(busy || !hasControlBackend || !st.CanInstallManaged).
					OnClick(spec.onInstall)
				if isRetry && spec.retryAriaLabel != "" {
					btn.Label(spec.retryAriaLabel)
				}
				return
			}

			if st.UpdateAvailable && st.CanUpdate {
				ver := st.LatestVersion
				if ver == "" {
					ver = "latest"
				}
				btn := settingsPrimaryButton(c, spec.keyPrefix+"-update", p, tx.CodexBinUpdateActionFmt(ver)).
					Disabled(busy || !hasControlBackend).
					OnClick(spec.onUpdate)
				if spec.updateAriaLabelFn != nil {
					btn.Label(spec.updateAriaLabelFn(ver))
				}
			} else if hasControlBackend {
				btn := settingsButton(c, spec.keyPrefix+"-check", p, tx.CodexBinCheckUpdates()).
					Disabled(busy).
					OnClick(spec.onCheck)
				if spec.checkAriaLabel != "" {
					btn.Label(spec.checkAriaLabel)
				}
			}

			if st.CanRemoveManaged || st.CanRemove {
				btn := settingsDangerButton(c, spec.keyPrefix+"-uninstall", p, tx.CodexBinUninstallAction()).
					Disabled(busy || st.ActiveSessionCount > 0 || !hasControlBackend).
					OnClick(spec.onConfirmUninstall)
				if spec.uninstallAriaLabel != "" {
					btn.Label(spec.uninstallAriaLabel)
				}
			}
		})
	})

	showProgressBar := st.Phase == agentsvc.BinaryPhaseDownloading && st.TotalBytes > 0
	errText := spec.errorText
	if showProgressBar || (active && st.ProgressLine != "") || (errText != "" && !active) {
		ui.Column(c.Key(spec.keyPrefix+"-feedback")).FillWidth().Padding(0, 0, 8, 0).Gap(4).Children(func() {
			if showProgressBar {
				frac := float32(st.DownloadedBytes) / float32(st.TotalBytes)
				renderHD2DDitherProgressBar(c, spec.keyPrefix+"-progress-bar", 7, clamp01(frac), t.Dark, p, ui.Color{}, disableMotion)
			}
			if active && st.ProgressLine != "" {
				ui.Text(c, displayHomeText(st.ProgressLine)).FontSize(11).TextColor(p.Muted).SingleLine()
			} else if errText != "" && !active {
				col := p.Danger
				if st.ErrorKind == "cancelled" {
					col = p.Muted
				}
				ui.Text(c, displayHomeText(errText)).FontSize(11.5).TextColor(col).Selectable()
			}
		})
	}
}

func (a *app) codexBinaryConfirmation(c *ui.Context, p uiPalette) {
	tx := a.tx(c)
	a.renderRuntimeUninstallDialog(c, p, "codex-bin", &a.agent.binaryConfirmOpen, &a.agent.binaryConfirmCancel,
		tx.CodexBinUninstallConfirmTitle(), tx.CodexBinUninstallConfirmDetail(), "", tx.CodexBinUninstallConfirmBtn(), "", func() {
			a.runTargetBinaryRPC(agentsvc.EngineCodex, "codex.binary.uninstall", nil, 2*time.Minute)
		})
}

func (a *app) antigravityBinaryConfirmation(c *ui.Context, p uiPalette) {
	tx := a.tx(c)
	a.renderRuntimeUninstallDialog(c, p, "agy-bin", &a.agent.agyConfirmOpen, &a.agent.agyConfirmCancel,
		tx.AgyBinUninstallConfirmTitle(), tx.AgyBinUninstallConfirmDetail(), "", tx.CodexBinUninstallConfirmBtn(), "", func() {
			a.runTargetBinaryRPC(agentsvc.EngineAntigravity, "antigravity.binary.uninstall", nil, 2*time.Minute)
		})
}

func (a *app) externalCLIUninstallConfirmation(c *ui.Context, p uiPalette) {
	if !a.agent.extConfirmOpen || a.agent.extConfirmDriver == "" {
		return
	}
	tx := a.tx(c)
	driver := a.agent.extConfirmDriver
	previewSID := a.settingsPreviewServerID()
	st := a.externalCLIRowSpec(tx, driver).state
	if previewSID == localServerID {
		switch driver {
		case agentsvc.EngineCodex:
			if local := a.currentCodexBinaryState(); local.Installed || local.RemoveCommand != "" || st.RemoveCommand == "" {
				st = local
			}
		case agentsvc.EngineAntigravity:
			if local := a.currentAntigravityBinaryState(); local.Installed || local.RemoveCommand != "" || st.RemoveCommand == "" {
				st = local
			}
		}
	} else if r := a.remoteDeviceSettings(previewSID); r != nil {
		switch driver {
		case agentsvc.EngineCodex:
			if r.codexBinary.Installed || r.codexBinary.RemoveCommand != "" || st.RemoveCommand == "" {
				st = r.codexBinary
			}
		case agentsvc.EngineAntigravity:
			if r.agyBinary.Installed || r.agyBinary.RemoveCommand != "" || st.RemoveCommand == "" {
				st = r.agyBinary
			}
		}
	}
	name := externalCLIRuntimeName(tx, driver)
	a.renderRuntimeUninstallDialog(c, p, "ext-cli-"+driver, &a.agent.extConfirmOpen, &a.agent.extConfirmCancel,
		tx.ExtCliUninstallConfirmTitleFmt(name), tx.ExtCliUninstallConfirmDetailFmt(name), st.RemoveCommand,
		tx.ExtCliUninstallConfirmBtn(), tx.ExtCliUninstallConfirmActionAriaFmt(name), func() {
			a.runTargetBinaryRPC(driver, "cli.runtime.uninstall", map[string]any{"driver": driver}, 2*time.Minute)
		})
}

func externalCLIRuntimeName(tx locales.Messages, driver string) string {
	switch driver {
	case agentsvc.EngineCodex:
		return tx.CodexBinTitle()
	case agentsvc.EngineClaude:
		return tx.ClaudeBinTitle()
	case agentsvc.EngineAntigravity:
		return tx.AgyBinTitle()
	case agentsvc.EngineOpenCode:
		return tx.OpenCodeBinTitle()
	case agentsvc.EngineGrok:
		return tx.GrokBinTitle()
	case agentsvc.EnginePi:
		return tx.PiBinTitle()
	case agentsvc.EngineCursor:
		return tx.CursorBinTitle()
	case agentsvc.EngineKimi:
		return tx.KimiBinTitle()
	default:
		return driver
	}
}

func (a *app) renderRuntimeUninstallDialog(
	c *ui.Context,
	p uiPalette,
	keyPrefix string,
	open *bool,
	cancelHandle *ui.Handle,
	title string,
	detail string,
	command string,
	confirmLabel string,
	confirmAriaLabel string,
	onConfirm func(),
) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := settingsSurfacesFor(t)
	cancel := func() { *open = false }
	ui.DialogBase(c.Key(keyPrefix+"-uninstall-confirm"), open, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.28)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .56
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 10, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, keyPrefix+"-uninstall-confirm", sheet, open, cancel, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, title).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, detail).FontSize(12.5).TextColor(p.Muted)
				if strings.TrimSpace(command) != "" {
					ui.Column(c).FillWidth().Padding(10, 8).Radius(8).Gap(4).
						Background(trackColor).Border(1, t.Text.Alpha(.08)).Children(func() {
						ui.Text(c, command).Font(a.monoFontFamily()).FontSize(11.5).TextColor(p.Text).FillWidth()
					})
				}
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				settingsButton(c, keyPrefix+"-confirm-cancel", p, tx.CodexBinCancelAction()).
					Bind(cancelHandle).Grow(1).MinHeight(btnH).OnClick(cancel)
				btn := settingsDangerButton(c, keyPrefix+"-confirm-uninstall", p, confirmLabel).
					Grow(1).MinHeight(btnH).OnClick(func() {
					cancel()
					onConfirm()
				})
				if confirmAriaLabel != "" {
					btn.Label(confirmAriaLabel)
				}
			})
		})
	})
}

func codexBinBadge(c *ui.Context, p uiPalette, label string, bg, fg ui.Color) {
	_ = p
	ui.Row(c).Height(18).Padding(0, 6).Radius(6).AlignItems(ui.Center).
		Background(bg).Children(func() {
		ui.Text(c, label).FontSize(10.5).FontWeight(500).TextColor(fg).SingleLine()
	})
}

func codexBinSourceLabel(tx locales.Messages, source string) string {
	switch source {
	case agentsvc.BinarySourceManaged:
		return tx.CodexBinSourceManaged()
	case agentsvc.BinarySourceHomebrew:
		return tx.CodexBinSourceHomebrew()
	case agentsvc.BinarySourceNpm:
		return tx.CodexBinSourceNpm()
	case agentsvc.BinarySourcePnpm:
		return tx.CodexBinSourcePnpm()
	case agentsvc.BinarySourceBun:
		return tx.CodexBinSourceBun()
	case agentsvc.BinarySourceYarn:
		return tx.CodexBinSourceYarn()
	case agentsvc.BinarySourceVolta:
		return tx.CodexBinSourceVolta()
	case agentsvc.BinarySourceMise:
		return tx.CodexBinSourceMise()
	case agentsvc.BinarySourceNative:
		return tx.CodexBinSourceNative()
	case agentsvc.BinarySourceVitePlus:
		return tx.CodexBinSourceVitePlus()
	case agentsvc.BinarySourceCustom:
		return tx.CodexBinSourceCustom()
	case agentsvc.BinarySourceSystem:
		return tx.CodexBinSourceSystem()
	default:
		return ""
	}
}

func codexBinStatusDotColor(p uiPalette, st agentsvc.CodexBinaryState) ui.Color {
	switch {
	case st.ErrorKind != "" && st.ErrorKind != "cancelled" && !st.Installed:
		return p.Danger
	case st.RestartRequired:
		return p.Warning
	case st.Installed && st.Compatibility == "legacy":
		return p.Warning
	case st.Installed:
		return p.Success
	default:
		return p.Muted.Alpha(.5)
	}
}

func codexBinStatusSummary(tx locales.Messages, st agentsvc.CodexBinaryState) string {
	switch st.Phase {
	case agentsvc.BinaryPhaseChecking:
		return tx.CodexBinStatusChecking()
	case agentsvc.BinaryPhaseDownloading:
		dl := formatBinaryMegabytes(st.DownloadedBytes)
		tot := "?"
		if st.TotalBytes > 0 {
			tot = formatBinaryMegabytes(st.TotalBytes)
		}
		return tx.CodexBinStatusDownloadingFmt(dl, tot)
	case agentsvc.BinaryPhaseExtracting:
		return tx.CodexBinStatusExtracting()
	case agentsvc.BinaryPhaseVerifying:
		return tx.CodexBinStatusVerifying()
	case agentsvc.BinaryPhaseUpdating:
		return tx.CodexBinStatusUpdating()
	case agentsvc.BinaryPhaseRemoving:
		return tx.CodexBinStatusRemoving()
	case agentsvc.BinaryPhaseCancelled:
		if !st.Installed {
			return tx.CodexBinStatusCancelled()
		}
	}
	if st.RestartRequired {
		return tx.CodexBinStatusRestartPending()
	}
	if !st.Installed {
		return tx.CodexBinStatusNotInstalled()
	}
	if st.UpdateAvailable && st.LatestVersion != "" {
		return tx.CodexBinStatusUpdateAvailFmt(st.InstalledVersion, st.LatestVersion)
	}
	return tx.CodexBinStatusReadyFmt(st.InstalledVersion)
}

func codexBinErrorMessage(tx locales.Messages, st agentsvc.CodexBinaryState) string {
	switch st.ErrorKind {
	case "":
		return ""
	case "cancelled":
		if st.Installed {
			return tx.CodexBinStatusCancelled()
		}
		return ""
	case "unsupported_platform":
		return tx.CodexBinErrUnsupportedPlatform()
	case "download_failed":
		return tx.CodexBinErrDownloadFmt(st.ErrorDetail)
	case "checksum_mismatch":
		return tx.CodexBinErrChecksum()
	case "extract_failed":
		return tx.CodexBinErrExtract()
	case "verify_failed":
		return tx.CodexBinErrVerifyFmt(st.ErrorDetail)
	case "active_sessions":
		return tx.CodexBinErrActiveSessions()
	case "custom_path_in_managed":
		return tx.CodexBinErrCustomPathInManaged()
	case "custom_path_invalid":
		return tx.CodexBinErrCustomPathInvalid()
	case "update_command_failed":
		return tx.CodexBinErrUpdateCmdFmt(st.ErrorDetail)
	case "remove_failed", "remove_busy":
		return tx.CodexBinErrRemoveFmt(st.ErrorDetail)
	case "check_failed":
		return tx.CodexBinErrCheckFmt(st.ErrorDetail)
	default:
		return st.ErrorDetail
	}
}

func extCliStatusSummary(tx locales.Messages, title string, st agentsvc.CodexBinaryState) string {
	switch st.Phase {
	case agentsvc.BinaryPhaseChecking:
		return tx.ExtCliStatusCheckingFmt(title)
	case agentsvc.BinaryPhaseUpdating, agentsvc.BinaryPhaseDownloading, agentsvc.BinaryPhaseExtracting, agentsvc.BinaryPhaseVerifying:
		return tx.ExtCliStatusUpdatingFmt(title)
	case agentsvc.BinaryPhaseRemoving:
		return tx.ExtCliStatusRemovingFmt(title)
	case agentsvc.BinaryPhaseCancelled:
		if !st.Installed {
			return tx.CodexBinStatusCancelled()
		}
	}
	if !st.Installed {
		return tx.CodexBinStatusNotInstalled()
	}
	if st.UpdateAvailable && st.LatestVersion != "" {
		return tx.CodexBinStatusUpdateAvailFmt(st.InstalledVersion, st.LatestVersion)
	}
	return tx.CodexBinStatusReadyFmt(st.InstalledVersion)
}

func extCliErrorMessage(tx locales.Messages, title string, st agentsvc.CodexBinaryState) string {
	switch st.ErrorKind {
	case "install_unavailable":
		return tx.ExtCliErrInstallUnavailFmt(st.ErrorDetail)
	case "custom_path_invalid":
		return tx.ExtCliErrCustomPathInvalidFmt(title)
	default:
		return codexBinErrorMessage(tx, st)
	}
}

func agyBinStatusSummary(tx locales.Messages, st agentsvc.CodexBinaryState) string {
	switch st.Phase {
	case agentsvc.BinaryPhaseChecking:
		return tx.AgyBinStatusChecking()
	case agentsvc.BinaryPhaseDownloading:
		dl := formatBinaryMegabytes(st.DownloadedBytes)
		tot := "?"
		if st.TotalBytes > 0 {
			tot = formatBinaryMegabytes(st.TotalBytes)
		}
		return tx.AgyBinStatusDownloadingFmt(dl, tot)
	case agentsvc.BinaryPhaseExtracting:
		return tx.AgyBinStatusExtracting()
	case agentsvc.BinaryPhaseVerifying:
		return tx.AgyBinStatusVerifying()
	case agentsvc.BinaryPhaseUpdating:
		return tx.AgyBinStatusUpdating()
	case agentsvc.BinaryPhaseRemoving:
		return tx.AgyBinStatusRemoving()
	case agentsvc.BinaryPhaseCancelled:
		if !st.Installed {
			return tx.CodexBinStatusCancelled()
		}
	}
	if !st.Installed {
		return tx.CodexBinStatusNotInstalled()
	}
	if st.UpdateAvailable && st.LatestVersion != "" {
		return tx.CodexBinStatusUpdateAvailFmt(st.InstalledVersion, st.LatestVersion)
	}
	return tx.CodexBinStatusReadyFmt(st.InstalledVersion)
}

func agyBinErrorMessage(tx locales.Messages, st agentsvc.CodexBinaryState) string {
	switch st.ErrorKind {
	case "":
		return ""
	case "cancelled":
		if st.Installed {
			return tx.CodexBinStatusCancelled()
		}
		return ""
	case "unsupported_platform":
		return tx.AgyBinErrUnsupportedPlatform()
	case "download_failed":
		return tx.CodexBinErrDownloadFmt(st.ErrorDetail)
	case "checksum_mismatch":
		return tx.CodexBinErrChecksum()
	case "extract_failed":
		return tx.AgyBinErrExtract()
	case "verify_failed":
		return tx.CodexBinErrVerifyFmt(st.ErrorDetail)
	case "active_sessions":
		return tx.AgyBinErrActiveSessions()
	case "custom_path_in_managed":
		return tx.AgyBinErrCustomPathInManaged()
	case "custom_path_invalid":
		return tx.AgyBinErrCustomPathInvalid()
	case "ipv6_required":
		return tx.AgyBinErrIPv6Required()
	case "large_page_kernel":
		return tx.AgyBinErrLargePageKernel()
	case "update_command_failed":
		return tx.CodexBinErrUpdateCmdFmt(st.ErrorDetail)
	case "remove_failed", "remove_busy":
		return tx.CodexBinErrRemoveFmt(st.ErrorDetail)
	case "check_failed":
		return tx.CodexBinErrCheckFmt(st.ErrorDetail)
	default:
		return st.ErrorDetail
	}
}

func formatBinaryMegabytes(bytes int64) string {
	if bytes <= 0 {
		return "0 MB"
	}
	mb := float64(bytes) / 1_000_000.0
	if mb < 0.1 {
		return fmt.Sprintf("%.0f KB", float64(bytes)/1_000.0)
	}
	return fmt.Sprintf("%.1f MB", mb)
}
