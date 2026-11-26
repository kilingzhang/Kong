package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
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
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.gen
	a.agent.binaryLoading = true
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var st agentsvc.CodexBinaryState
		_, err := a.callServerNode(ctx, localServerID, "provider.binary.status", map[string]any{"driver": agentsvc.EngineCodex}, &st)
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
	})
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
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.gen
	a.agent.binaryReqBusy = true
	a.invalidateAllWindows()
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var st agentsvc.CodexBinaryState
		_, err := a.callServerNode(ctx, localServerID, method, payload, &st)
		var refreshed agentsvc.CodexBinaryState
		var refreshedOK bool
		if err != nil {
			refCtx, refCancel := context.WithTimeout(context.Background(), 8*time.Second)
			if _, rErr := a.callServerNode(refCtx, localServerID, "provider.binary.status", map[string]any{"driver": agentsvc.EngineCodex}, &refreshed); rErr == nil && refreshed.Driver != "" {
				refreshedOK = true
			}
			refCancel()
		}
		a.runOnCodexBinaryMain(func() {
			if a.server.gen != gen {
				return
			}
			a.agent.binaryReqBusy = false
			if err == nil && shouldApplyBinaryRPCState(a.agent.binary, st) {
				a.applyCodexBinaryState(st)
			} else if err != nil {
				next := a.currentCodexBinaryState()
				if refreshedOK && shouldApplyBinaryRPCState(next, refreshed) {
					next = refreshed
				}
				if next.ErrorKind == "" && !strings.HasSuffix(method, ".cancel") {
					next.ErrorKind = "rpc_failed"
					next.ErrorDetail = err.Error()
				}
				a.applyCodexBinaryState(next)
			}
			a.invalidateAllWindows()
		})
	})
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
	a.syncLocalIntegrationsNodeConfig()

	a.runCodexBinaryRPC("provider.binary.configure", map[string]any{"driver": agentsvc.EngineCodex, "config": cfg}, 10*time.Second)
}

func (a *app) installCodexBinaryAsync(reinstall bool) {
	a.runCodexBinaryRPC("provider.binary.install", map[string]any{"driver": agentsvc.EngineCodex, "reinstall": reinstall}, 10*time.Second)
}

func (a *app) cancelCodexBinaryInstallAsync() {
	a.runCodexBinaryRPC("provider.binary.cancel", map[string]any{"driver": agentsvc.EngineCodex, "operation_id": a.agent.binary.OperationID}, 10*time.Second)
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
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.gen
	a.agent.agyBinaryLoading = true
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var st agentsvc.CodexBinaryState
		_, err := a.callServerNode(ctx, localServerID, "provider.binary.status", map[string]any{"driver": agentsvc.EngineAntigravity}, &st)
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
	})
}

func (a *app) runAntigravityBinaryRPC(method string, payload any, timeout time.Duration) {
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.gen
	a.agent.agyBinaryReqBusy = true
	a.invalidateAllWindows()
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var st agentsvc.CodexBinaryState
		_, err := a.callServerNode(ctx, localServerID, method, payload, &st)
		var refreshed agentsvc.CodexBinaryState
		var refreshedOK bool
		if err != nil {
			refCtx, refCancel := context.WithTimeout(context.Background(), 8*time.Second)
			if _, rErr := a.callServerNode(refCtx, localServerID, "provider.binary.status", map[string]any{"driver": agentsvc.EngineAntigravity}, &refreshed); rErr == nil && refreshed.Driver != "" {
				refreshedOK = true
			}
			refCancel()
		}
		a.runOnCodexBinaryMain(func() {
			if a.server.gen != gen {
				return
			}
			a.agent.agyBinaryReqBusy = false
			if err == nil && shouldApplyBinaryRPCState(a.agent.agyBinary, st) {
				a.applyAntigravityBinaryState(st)
			} else if err != nil {
				next := a.currentAntigravityBinaryState()
				if refreshedOK && shouldApplyBinaryRPCState(next, refreshed) {
					next = refreshed
				}
				if next.ErrorKind == "" && !strings.HasSuffix(method, ".cancel") {
					next.ErrorKind = "rpc_failed"
					next.ErrorDetail = err.Error()
				}
				a.applyAntigravityBinaryState(next)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) syncLocalIntegrationsNodeConfig() {
	if a == nil || !a.hasControlBackendFor(localServerID) {
		return
	}
	nc, _ := a.nodeConfigFor(localServerID)
	ip := a.prefs.Integrations
	nc.Integrations.AgentMode = ip.AgentMode
	nc.Integrations.CodexBinaryPath = ip.CodexBinaryPath
	nc.Integrations.AgentChannel = ip.AgentChannel
	nc.Integrations.AntigravityMode = ip.AntigravityMode
	nc.Integrations.AntigravityBinaryPath = ip.AntigravityBinaryPath
	nc.Integrations.AntigravityChannel = ip.AntigravityChannel
	nc.Integrations.AutoUpdateEngines = ip.AutoUpdateEngines
	nc.Integrations.RuntimeUpdatePolicy = ip.RuntimeUpdatePolicy
	nc.Integrations.RuntimeCheckIntervalHours = ip.RuntimeCheckIntervalHours
	nc.Integrations.ClaudeBinaryPath = ip.ClaudeBinaryPath
	nc.Integrations.CursorBinaryPath = ip.CursorBinaryPath
	nc.Integrations.OpenCodeBinaryPath = ip.OpenCodeBinaryPath
	nc.Integrations.GrokBinaryPath = ip.GrokBinaryPath
	nc.Integrations.PiBinaryPath = ip.PiBinaryPath
	nc.Integrations.KimiBinaryPath = ip.KimiBinaryPath
	a.storeNodeConfig(localServerID, nc)
	a.pushNodeConfigToGatewayAsync(localServerID, nc, nil, false, nil)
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
	a.syncLocalIntegrationsNodeConfig()

	a.runAntigravityBinaryRPC("provider.binary.configure", map[string]any{"driver": agentsvc.EngineAntigravity, "config": cfg}, 10*time.Second)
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
	a.syncLocalIntegrationsNodeConfig()

	ip := a.prefs.Integrations
	agentMode := ip.AgentMode
	if agentMode == "" {
		agentMode = agentsvc.BinaryModeAuto
	}
	agentCh := ip.AgentChannel
	if agentCh == "" {
		agentCh = agentsvc.BinaryChannelStable
	}
	a.runCodexBinaryRPC("provider.binary.configure", map[string]any{
		"driver": agentsvc.EngineCodex,
		"config": agentsvc.CodexBinaryConfig{
			Mode:               agentMode,
			CustomBinaryPath:   ip.CodexBinaryPath,
			Channel:            agentCh,
			AutoUpdateEngines:  ip.AutoUpdateEngines,
			UpdatePolicy:       ip.RuntimeUpdatePolicy,
			CheckIntervalHours: ip.RuntimeCheckIntervalHours,
		},
	}, 10*time.Second)

	agyMode := ip.AntigravityMode
	if agyMode == "" {
		agyMode = agentsvc.BinaryModeAuto
	}
	agyCh := ip.AntigravityChannel
	if agyCh == "" {
		agyCh = agentsvc.BinaryChannelStable
	}
	a.runAntigravityBinaryRPC("provider.binary.configure", map[string]any{
		"driver": agentsvc.EngineAntigravity,
		"config": agentsvc.CodexBinaryConfig{
			Mode:               agyMode,
			CustomBinaryPath:   ip.AntigravityBinaryPath,
			Channel:            agyCh,
			AutoUpdateEngines:  ip.AutoUpdateEngines,
			UpdatePolicy:       ip.RuntimeUpdatePolicy,
			CheckIntervalHours: ip.RuntimeCheckIntervalHours,
		},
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
	a.autoCheckCLIRuntimesForServerAsync(localServerID)
}

func (a *app) autoCheckCLIRuntimesForServerAsync(sid string) {
	if sid == "" {
		sid = localServerID
	}
	if os.Getenv("KONG_DISABLE_AUTO_UPDATE_CHECK") == "1" {
		return
	}
	if os.Getenv("CI") == "true" && os.Getenv("KONG_FORCE_AUTO_UPDATE_CHECK") != "1" {
		return
	}
	if sid == localServerID {
		a.prefs.Integrations.normalize()
		if a.prefs.Integrations.RuntimeUpdatePolicy == agentsvc.BinaryUpdatePolicyManual {
			return
		}
	} else {
		nc, _ := a.nodeConfigFor(sid)
		if nc.Integrations.RuntimeUpdatePolicy == agentsvc.BinaryUpdatePolicyManual {
			return
		}
	}

	if !a.hasControlBackendFor(sid) {
		return
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var allMap map[string]agentsvc.CodexBinaryState
		_, allErr := a.callServerNode(ctx, sid, "provider.binary.auto_check", map[string]any{"driver": "*"}, &allMap)
		cSt, hasC := allMap[agentsvc.EngineCodex]
		gSt, hasG := allMap[agentsvc.EngineAntigravity]
		cErr, gErr, extErr := allErr, allErr, allErr
		if !hasC && cErr == nil {
			cErr = errors.New("missing codex auto_check")
		}
		if !hasG && gErr == nil {
			gErr = errors.New("missing antigravity auto_check")
		}
		extMap := allMap
		a.runOnCodexBinaryMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			changed := false
			if sid == localServerID {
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
			} else {
				st := a.remoteDeviceSettings(sid)
				if cErr == nil && shouldApplyBinaryRPCState(st.codexBinary, cSt) {
					a.applyRemoteCodexBinaryState(sid, st, cSt)
					changed = true
				}
				if gErr == nil && shouldApplyBinaryRPCState(st.agyBinary, gSt) {
					a.applyRemoteAntigravityBinaryState(sid, st, gSt)
					changed = true
				}
				if extErr == nil && len(extMap) > 0 {
					a.ensureExtCLIMaps()
					if a.agent.extBinariesByServer[sid] == nil {
						a.agent.extBinariesByServer[sid] = make(map[string]agentsvc.CodexBinaryState)
					}
					for drv, bin := range extMap {
						if shouldApplyBinaryRPCState(a.agent.extBinariesByServer[sid][drv], bin) {
							a.agent.extBinariesByServer[sid][drv] = bin
							changed = true
						}
					}
				}
			}
			if changed {
				a.invalidateAllWindows()
			}
		})
	}()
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
	if a.agent.extBinariesServerFailedAt == nil {
		a.agent.extBinariesServerFailedAt = make(map[string]time.Time)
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

const extBinariesRetryCooldown = 5 * time.Second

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
	failedRecently := false
	if failedAt, ok := a.agent.extBinariesServerFailedAt[sid]; ok && time.Since(failedAt) < extBinariesRetryCooldown {
		failedRecently = true
	}
	if !a.agent.extBinariesServerLoaded[sid] && !a.agent.extBinariesServerLoading[sid] && !failedRecently {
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
	if !a.hasControlBackendFor(sid) {
		return
	}
	gen := a.serverGenFor(sid)
	a.agent.extBinariesServerLoading[sid] = true
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var m map[string]agentsvc.CodexBinaryState
		_, err := a.callServerNode(ctx, sid, "provider.binary.list", nil, &m)
		a.runOnCodexBinaryMain(func() {
			a.ensureExtCLIMaps()
			a.agent.extBinariesServerLoading[sid] = false
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.agent.extBinariesServerFailedAt[sid] = time.Now()
				return
			}
			delete(a.agent.extBinariesServerFailedAt, sid)
			a.agent.extBinariesServerLoaded[sid] = true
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
	})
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
	if !a.hasControlBackendFor(sid) {
		return
	}
	gen := a.serverGenFor(sid)
	a.agent.extModelsLoading[key] = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var resp struct {
			Driver string                 `json:"driver"`
			Models []agentsvc.ModelOption `json:"models"`
		}
		_, err := a.callServerNode(ctx, sid, "provider.models.list", map[string]any{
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
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.gen
	a.agent.extBinaryLoading = true
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var m map[string]agentsvc.CodexBinaryState
		_, err := a.callServerNode(ctx, localServerID, "provider.binary.list", nil, &m)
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
	})
}

func (a *app) configureExternalCLISharedPolicy(policy string, intervalHours float64) {
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.gen
	payload := map[string]any{
		"driver":               "*",
		"update_policy":        policy,
		"check_interval_hours": intervalHours,
	}
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var m map[string]agentsvc.CodexBinaryState
		_, err := a.callServerNode(ctx, localServerID, "provider.binary.configure", payload, &m)
		a.runOnCodexBinaryMain(func() {
			if a.server.gen != gen {
				return
			}
			if err == nil {
				a.applyExternalCLIRuntimesMap(m)
				a.invalidateAllWindows()
			}
		})
	})
}

func (a *app) runExternalCLIBinaryRPC(driver, method string, payload any, timeout time.Duration) {
	a.ensureExtCLIMaps()
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.gen
	a.setCLIRuntimeReqBusy(driver, true)
	a.invalidateAllWindows()
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var st agentsvc.CodexBinaryState
		_, err := a.callServerNode(ctx, localServerID, method, payload, &st)
		var refreshed agentsvc.CodexBinaryState
		var refreshedOK bool
		if err != nil {
			refCtx, refCancel := context.WithTimeout(context.Background(), 8*time.Second)
			if _, rErr := a.callServerNode(refCtx, localServerID, "provider.binary.status", map[string]any{"driver": driver}, &refreshed); rErr == nil && refreshed.Driver != "" {
				refreshedOK = true
			}
			refCancel()
		}
		a.runOnCodexBinaryMain(func() {
			if a.server.gen != gen {
				return
			}
			a.setCLIRuntimeReqBusy(driver, false)
			if err == nil && shouldApplyBinaryRPCState(a.currentCLIRuntimeBinaryState(driver), st) {
				a.applyCLIRuntimeBinaryState(st)
			} else if err != nil {
				next := a.currentCLIRuntimeBinaryState(driver)
				if refreshedOK && shouldApplyBinaryRPCState(next, refreshed) {
					next = refreshed
				}
				if next.Driver == "" {
					next.Driver = driver
				}
				if next.ErrorKind == "" && !strings.HasSuffix(method, ".cancel") {
					next.ErrorKind = "rpc_failed"
					next.ErrorDetail = err.Error()
				}
				a.applyCLIRuntimeBinaryState(next)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) installExternalCLIBinaryAsync(driver string) {
	a.runExternalCLIBinaryRPC(driver, "provider.binary.install", map[string]any{"driver": driver}, 15*time.Second)
}

func (a *app) confirmExternalCLIUninstall(driver string) {
	a.agent.extConfirmDriver = driver
	a.agent.extConfirmOpen = true
	a.invalidateAllWindows()
}

func apiErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	var apiErr *kongd.APIError
	if errors.As(err, &apiErr) && strings.TrimSpace(apiErr.Message) != "" {
		return strings.TrimSpace(apiErr.Message)
	}
	return err.Error()
}

func kongCLIErrorMessage(tx locales.Messages, st agentsvc.KongCLICommandState, fallback string) string {
	path := displayHomeText(st.ErrorPath)
	launcher := displayHomePath(st.LauncherPath)
	switch st.ErrorKind {
	case "":
		return displayHomeText(fallback)
	case "cli_unsupported":
		return tx.KongCliErrUnsupported()
	case "cli_shadowed":
		shadowPath := path
		if shadowPath == "" {
			shadowPath = displayHomePath(st.ShadowedBy)
		}
		return tx.KongCliErrShadowedFmt(shadowPath)
	case "cli_install_occupied":
		if launcher != "" {
			return tx.KongCliErrOccupiedWithLauncherFmt(path, launcher)
		}
		return tx.KongCliErrOccupiedFmt(path)
	case "cli_install_not_writable":
		if launcher != "" {
			return tx.KongCliErrNotWritableWithLauncherFmt(path, launcher)
		}
		return tx.KongCliErrNotWritableFmt(path)
	case "cli_launcher_failed", "cli_install_failed":
		return tx.KongCliErrInstallFailedFmt(displayHomeText(st.ErrorDetail))
	case "cli_remove_failed":
		return tx.KongCliErrRemoveFailedFmt(path)
	case "cli_not_installed":
		return tx.KongCliErrNotInstalled()
	case "cli_path_unsupported":
		return tx.KongCliErrPathUnsupported()
	case "cli_path_failed":
		return tx.KongCliErrPathFailedFmt(path)
	default:
		if st.ErrorDetail != "" {
			return displayHomeText(st.ErrorDetail)
		}
		return displayHomeText(fallback)
	}
}

func (a *app) applyKongCLIState(st agentsvc.KongCLICommandState) {
	a.applyKongCLIStateForServer(localServerID, st)
}

func (a *app) applyKongCLIStateForServer(serverID string, st agentsvc.KongCLICommandState) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		a.agent.kongCLI = st
		a.agent.kongCLILoaded = true
		if st.ErrorKind == "" && st.InstalledPath != "" {
			a.agent.kongCLIErrFallback = ""
		}
		return
	}
	r := a.remoteDeviceSettings(sid)
	if r == nil {
		return
	}
	r.kongCLI = st
	r.kongCLILoaded = true
	if st.ErrorKind == "" && st.InstalledPath != "" {
		r.kongCLIErrFallback = ""
	}
}

func (a *app) kongCLIStateForServer(serverID string) (st agentsvc.KongCLICommandState, loaded, loading, reqBusy bool, errFallback string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.kongCLI, a.agent.kongCLILoaded, a.agent.kongCLILoading, a.agent.kongCLIReqBusy, a.agent.kongCLIErrFallback
	}
	if r := a.remoteDeviceSettings(sid); r != nil {
		return r.kongCLI, r.kongCLILoaded, r.kongCLILoading, r.kongCLIReqBusy, r.kongCLIErrFallback
	}
	return agentsvc.KongCLICommandState{}, false, false, false, ""
}

func (a *app) refreshKongCLIStatusAsync() {
	a.refreshKongCLIStatusForServerAsync(localServerID, true)
}

func (a *app) refreshKongCLIStatusForServerAsync(serverID string, force bool) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		return
	}
	if sid == localServerID {
		a.agent.kongCLILoading = true
	} else {
		r := a.remoteDeviceSettings(sid)
		if r == nil || r.kongCLILoading || (r.kongCLILoaded && !force) {
			return
		}
		r.kongCLILoading = true
	}
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var st agentsvc.KongCLICommandState
		_, err := a.callServerNode(ctx, sid, "kong.cli.status", nil, &st)
		a.runOnCodexBinaryMain(func() {
			if a.serverGenFor(sid) != gen {
				if sid != localServerID {
					if r := a.remoteDeviceSettings(sid); r != nil {
						r.kongCLILoading = false
					}
				}
				return
			}
			if sid == localServerID {
				a.agent.kongCLILoading = false
			} else if r := a.remoteDeviceSettings(sid); r != nil {
				r.kongCLILoading = false
			}
			if err == nil {
				a.applyKongCLIStateForServer(sid, st)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) runKongCLIRPC(method string) {
	a.runKongCLIRPCForServer(a.settingsPreviewServerID(), method)
}

func (a *app) runKongCLIRPCForServer(serverID, method string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		a.agent.kongCLIErrFallback = ""
		a.agent.kongCLI.ErrorKind = ""
		a.agent.kongCLI.ErrorPath = ""
		a.agent.kongCLI.ErrorDetail = ""
	} else if r := a.remoteDeviceSettings(sid); r != nil {
		r.kongCLIErrFallback = ""
		r.kongCLI.ErrorKind = ""
		r.kongCLI.ErrorPath = ""
		r.kongCLI.ErrorDetail = ""
	}
	if !a.hasControlBackendFor(sid) {
		return
	}
	gen := a.serverGenFor(sid)
	if sid == localServerID {
		a.agent.kongCLIReqBusy = true
	} else if r := a.remoteDeviceSettings(sid); r != nil {
		r.kongCLIReqBusy = true
	}
	a.invalidateAllWindows()
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var st agentsvc.KongCLICommandState
		_, err := a.callServerNode(ctx, sid, method, nil, &st)
		var refreshed agentsvc.KongCLICommandState
		var refreshedOK bool
		if err != nil {
			refCtx, refCancel := context.WithTimeout(context.Background(), 8*time.Second)
			if _, rErr := a.callServerNode(refCtx, sid, "kong.cli.status", nil, &refreshed); rErr == nil {
				refreshedOK = true
			}
			refCancel()
		}
		a.runOnCodexBinaryMain(func() {
			if a.serverGenFor(sid) != gen {
				if sid != localServerID {
					if r := a.remoteDeviceSettings(sid); r != nil {
						r.kongCLIReqBusy = false
					}
				}
				return
			}
			if sid == localServerID {
				a.agent.kongCLIReqBusy = false
			} else if r := a.remoteDeviceSettings(sid); r != nil {
				r.kongCLIReqBusy = false
			}
			if err == nil {
				if sid == localServerID {
					a.agent.kongCLIErrFallback = ""
				} else if r := a.remoteDeviceSettings(sid); r != nil {
					r.kongCLIErrFallback = ""
				}
				a.applyKongCLIStateForServer(sid, st)
			} else {
				if refreshedOK {
					a.applyKongCLIStateForServer(sid, refreshed)
				}
				cur, _, _, _, _ := a.kongCLIStateForServer(sid)
				fallback := ""
				if cur.ErrorKind == "" {
					fallback = apiErrorMessage(err)
				}
				if sid == localServerID {
					a.agent.kongCLIErrFallback = fallback
				} else if r := a.remoteDeviceSettings(sid); r != nil {
					r.kongCLIErrFallback = fallback
				}
			}
			a.invalidateAllWindows()
		})
	})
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

func (a *app) installAntigravityBinaryAsync(reinstall bool) {
	a.runAntigravityBinaryRPC("provider.binary.install", map[string]any{"driver": agentsvc.EngineAntigravity, "reinstall": reinstall}, 10*time.Second)
}

func (a *app) cancelAntigravityBinaryInstallAsync() {
	a.runAntigravityBinaryRPC("provider.binary.cancel", map[string]any{"driver": agentsvc.EngineAntigravity, "operation_id": a.agent.agyBinary.OperationID}, 10*time.Second)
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

func (a *app) kongCLISettingsRow(c *ui.Context, p uiPalette) bool {
	previewSID := a.settingsPreviewServerID()
	if !a.targetSupportsKongCLI(previewSID) {
		return false
	}
	st, loaded, loading, reqBusy, errFallback := a.kongCLIStateForServer(previewSID)
	if !loaded {
		if !loading && a.hasControlBackendFor(previewSID) {
			a.refreshKongCLIStatusForServerAsync(previewSID, false)
		}
		return false
	}
	if !st.Supported {
		return false
	}
	tx := a.tx(c)
	busy := loading || reqBusy
	hasControlBackend := a.hasControlBackendFor(previewSID)

	installed := st.InstalledPath != ""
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

	// Match standard settingsRow rhythm: regular 13pt title + unified badge,
	// single muted detail line below, and trailing actions on the right.
	ui.Row(c.Key("kong-cli-row-"+previewSID)).MinHeight(uiMetrics(false).SettingsRowHeight).Padding(9, 0).Gap(16).AlignItems(ui.Center).Children(func() {
		infoCol := ui.Column(c).Grow(1).MinWidth(0).Gap(2)
		if st.InstalledPath != "" {
			infoCol.Tooltip(displayHomePath(st.InstalledPath))
		} else if st.LauncherPath != "" {
			infoCol.Tooltip(displayHomePath(st.LauncherPath))
		}
		infoCol.Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.KongCliTitle()).FontSize(13).TextColor(p.Text).SingleLine()
				if installed && st.OnPath {
					settingsTagBadge(c, p, "PATH")
				}
			})
			ui.Text(c, desc).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if installed && !st.OnPath && st.ShadowedBy == "" && st.PathSetup != nil && !st.PathSetup.Added {
				settingsButton(c, "kong-cli-add-path-"+previewSID, p, tx.KongCliAddToPathAction()).
					Disabled(busy || !hasControlBackend).
					OnClick(func() { a.runKongCLIRPCForServer(previewSID, "kong.cli.add_to_path") })
			}
			if installed {
				settingsButton(c, "kong-cli-uninstall-"+previewSID, p, tx.KongCliRemoveAction()).
					Disabled(busy || !hasControlBackend).
					OnClick(func() { a.runKongCLIRPCForServer(previewSID, "kong.cli.uninstall") })
			} else {
				settingsPrimaryButton(c, "kong-cli-install-"+previewSID, p, tx.KongCliInstallAction()).
					Disabled(busy || !hasControlBackend || st.ShadowedBy != "").
					OnClick(func() { a.runKongCLIRPCForServer(previewSID, "kong.cli.install") })
			}
		})
	})
	if errText := kongCLIErrorMessage(tx, st, errFallback); errText != "" {
		ui.Column(c.Key("kong-cli-feedback-"+previewSID)).FillWidth().Padding(0, 0, 8, 0).Children(func() {
			ui.Text(c, errText).FontSize(11.5).TextColor(p.Danger).Selectable()
		})
	}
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
		onInstall: func() {
			a.runTargetBinaryRPC(drv, "provider.binary.install", map[string]any{"driver": drv}, 15*time.Second)
		},
		onUpdate: func() { a.runTargetBinaryRPC(drv, "provider.binary.update", map[string]any{"driver": drv}, 15*time.Second) },
		onCheck: func() {
			a.runTargetBinaryRPC(drv, "provider.binary.check_updates", map[string]any{"driver": drv}, 25*time.Second)
		},
		onCancel: func() {
			a.runTargetBinaryRPC(drv, "provider.binary.cancel", map[string]any{"driver": drv, "operation_id": opID}, 10*time.Second)
		},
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

func (a *app) codexCLIRowSpec(tx locales.Messages) cliRuntimeRowSpec {
	previewSID := a.settingsPreviewServerID()
	var agentSt agentsvc.CodexBinaryState
	var agentBusy, agentLoading bool
	if previewSID == localServerID {
		agentSt = a.currentCodexBinaryState()
		agentBusy, agentLoading = a.agent.binaryReqBusy, a.agent.binaryLoading
	} else if r := a.remoteDeviceSettings(previewSID); r != nil {
		agentSt = r.codexBinary
		if agentSt.Driver == "" {
			agentSt.Driver = agentsvc.EngineCodex
			agentSt.Phase = agentsvc.BinaryPhaseIdle
		}
		agentBusy, agentLoading = r.codexBinaryBusy, r.codexBinaryLoading
	}
	return cliRuntimeRowSpec{
		keyPrefix:     "codex-bin",
		icon:          codexBrandIcon,
		title:         tx.CodexBinTitle(),
		state:         agentSt,
		reqBusy:       agentBusy,
		loading:       agentLoading,
		installLabel:  tx.CodexBinInstallAction(),
		statusSummary: codexBinStatusSummary(tx, agentSt),
		errorText:     codexBinErrorMessage(tx, agentSt),
		onInstall: func() {
			a.runTargetBinaryRPC(agentsvc.EngineCodex, "provider.binary.install", map[string]any{"driver": agentsvc.EngineCodex}, 15*time.Second)
		},
		onUpdate: func() {
			a.runTargetBinaryRPC(agentsvc.EngineCodex, "provider.binary.update", map[string]any{"driver": agentsvc.EngineCodex}, 15*time.Second)
		},
		onCheck: func() {
			a.runTargetBinaryRPC(agentsvc.EngineCodex, "provider.binary.check_updates", map[string]any{"driver": agentsvc.EngineCodex}, 25*time.Second)
		},
		onCancel: func() {
			a.runTargetBinaryRPC(agentsvc.EngineCodex, "provider.binary.cancel", map[string]any{"driver": agentsvc.EngineCodex, "operation_id": agentSt.OperationID}, 10*time.Second)
		},
		onConfirmUninstall: a.confirmCodexBinaryUninstall,
	}
}

func (a *app) agyCLIRowSpec(tx locales.Messages) cliRuntimeRowSpec {
	previewSID := a.settingsPreviewServerID()
	var agySt agentsvc.CodexBinaryState
	var agyBusy, agyLoading bool
	if previewSID == localServerID {
		agySt = a.currentAntigravityBinaryState()
		agyBusy, agyLoading = a.agent.agyBinaryReqBusy, a.agent.agyBinaryLoading
	} else if r := a.remoteDeviceSettings(previewSID); r != nil {
		agySt = r.agyBinary
		if agySt.Driver == "" {
			agySt.Driver = agentsvc.EngineAntigravity
			agySt.Phase = agentsvc.BinaryPhaseIdle
		}
		agyBusy, agyLoading = r.agyBinaryBusy, r.agyBinaryLoading
	}
	return cliRuntimeRowSpec{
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
		onInstall: func() {
			a.runTargetBinaryRPC(agentsvc.EngineAntigravity, "provider.binary.install", map[string]any{"driver": agentsvc.EngineAntigravity}, 15*time.Second)
		},
		onUpdate: func() {
			a.runTargetBinaryRPC(agentsvc.EngineAntigravity, "provider.binary.update", map[string]any{"driver": agentsvc.EngineAntigravity}, 15*time.Second)
		},
		onCheck: func() {
			a.runTargetBinaryRPC(agentsvc.EngineAntigravity, "provider.binary.check_updates", map[string]any{"driver": agentsvc.EngineAntigravity}, 25*time.Second)
		},
		onCancel: func() {
			a.runTargetBinaryRPC(agentsvc.EngineAntigravity, "provider.binary.cancel", map[string]any{"driver": agentsvc.EngineAntigravity, "operation_id": agySt.OperationID}, 10*time.Second)
		},
		onConfirmUninstall: a.confirmAntigravityBinaryUninstall,
	}
}

func (a *app) cliRuntimeSingleSubpage(c *ui.Context, p uiPalette, card ui.Color, driver string) {
	tx := a.tx(c)
	var spec cliRuntimeRowSpec
	switch driver {
	case agentsvc.EngineCodex:
		spec = a.codexCLIRowSpec(tx)
	case agentsvc.EngineAntigravity:
		spec = a.agyCLIRowSpec(tx)
	default:
		spec = a.externalCLIRowSpec(tx, driver)
	}
	settingsCard(c, card, func() {
		a.renderCLIRuntimeRow(c, p, spec)
	})
}

func (a *app) renderCLIRuntimeSummaryRow(
	c *ui.Context, p uiPalette, spec cliRuntimeRowSpec,
	subpage, accountHint string, allowManageWhenUninstalled bool,
) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
	st := spec.state

	active := codexBinaryPhaseActive(st.Phase)
	busy := active || spec.reqBusy || spec.loading
	disableMotion := a.agentMotionDisabled(c)
	previewSID := a.settingsPreviewServerID()
	hasControlBackend := a.hasControlBackendFor(previewSID)

	summaryText := spec.statusSummary
	if st.Installed && strings.TrimSpace(accountHint) != "" {
		summaryText += " · " + strings.TrimSpace(accountHint)
	}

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
				ui.Text(c, spec.title).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
				if st.Installed {
					if srcLabel := codexBinSourceLabel(tx, st.Source); srcLabel != "" {
						settingsTagBadge(c, p, srcLabel)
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
				ui.Text(c, summaryText).FontSize(11.5).TextColor(p.Muted).SingleLine().Shrink(1)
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
				if allowManageWhenUninstalled && subpage != "" {
					settingsButton(c, spec.keyPrefix+"-manage", p, tx.AgentsManageAction()).
						OnClick(func() { a.settings.navigateSubpage(subpage) })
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
			}

			if subpage != "" {
				settingsButton(c, spec.keyPrefix+"-manage", p, tx.AgentsManageAction()).
					OnClick(func() { a.settings.navigateSubpage(subpage) })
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

func (a *app) cliRuntimesMainSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	previewSID := a.settingsPreviewServerID()

	claudeHint := ""
	claudeAllowManage := false
	if cst, cloaded := a.claudeStatusForServer(previewSID); cloaded {
		if cst.AuthStatus == agentsvc.ClaudeAuthStatusAuthenticated {
			claudeHint = strings.TrimSpace(cst.Account.AccountLabel)
			if claudeHint == "" {
				claudeHint = tx.ClaudeAccountStatusSignedIn()
			}
		}
		claudeAllowManage = strings.TrimSpace(cst.Config.ConfigDir) != "" ||
			len(cst.Config.Env) > 0 ||
			len(cst.Config.Instances) > 1
	}

	agyHint := ""
	agyAllowManage := false
	if ast, aloaded := a.antigravityStatusForServer(previewSID); aloaded {
		if ast.Account.SignedIn {
			agyHint = strings.TrimSpace(ast.Account.AccountLabel)
			if agyHint == "" {
				agyHint = tx.ServerSignedIn()
			}
		}
		agyAllowManage = ast.AuthConfig.HasAPIKey || strings.TrimSpace(ast.AuthConfig.GCPProject) != ""
	}

	settingsHeadingRow(c, p, tx.AgentsMainHeading(), nil, true)

	settingsCard(c, card, func() {
		// Primary always-visible CLIs in fixed order: Codex -> Claude Code -> Antigravity
		a.renderCLIRuntimeSummaryRow(c, p, a.codexCLIRowSpec(tx), "agent_codex", "", false)
		settingsRule(c, p)
		a.renderCLIRuntimeSummaryRow(c, p, a.externalCLIRowSpec(tx, agentsvc.EngineClaude), "agent_claude", claudeHint, claudeAllowManage)
		settingsRule(c, p)
		a.renderCLIRuntimeSummaryRow(c, p, a.agyCLIRowSpec(tx), "agent_antigravity", agyHint, agyAllowManage)

		// Secondary optional CLIs in fixed order: Pi -> OpenCode -> Grok CLI -> Cursor CLI -> Kimi CLI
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
				AlignSelf(ui.Stretch).MinHeight(30).Margin(3, -10).Padding(5, 10).Radius(8).Gap(6).
				AlignItems(ui.Center).Justify(ui.Start).
				Label(toggleLabel).
				OnClick(func() {
					a.agent.extMoreExpanded = !a.agent.extMoreExpanded
					a.invalidateAllWindows()
				})
			if moreBtn.Pressed() {
				moreBtn.Background(p.Pressed)
			} else if touchHover(c, moreBtn) {
				moreBtn.Background(p.Hover)
			}
			moreBtn.Children(func() {
				chevronUpDown.standardView(c, p.Muted)
				ui.Text(c, toggleLabel).FontSize(12).FontWeight(500).TextColor(p.Muted).SingleLine()
			})
		}
	})
}

func (a *app) cliRuntimesUpdatePolicyRow(c *ui.Context, p uiPalette) {
	tx := a.tx(c)
	previewSID := a.settingsPreviewServerID()
	policyVal := a.prefs.Integrations.RuntimeUpdatePolicy
	intervalVal := a.prefs.Integrations.RuntimeCheckIntervalHours
	if previewSID != localServerID {
		if r := a.remoteDeviceSettings(previewSID); r != nil {
			if r.codexBinary.Config.UpdatePolicy != "" {
				policyVal = r.codexBinary.Config.UpdatePolicy
			}
			if r.codexBinary.Config.CheckIntervalHours > 0 {
				intervalVal = r.codexBinary.Config.CheckIntervalHours
			}
		}
	}
	if policyVal == "" {
		policyVal = agentsvc.BinaryUpdatePolicyCheck
	}
	if intervalVal <= 0 {
		intervalVal = agentsvc.DefaultBinaryCheckIntervalHours
	}
	settingsRow(c, p, tx.CliRuntimesAutoLabel(), tx.CliRuntimesAutoDesc(), func() {
		settingsSelect(c.Key("cli-runtimes-update-policy"), &policyVal, cliRuntimeUpdatePolicyOptions(tx)).
			MinWidth(190).Label(tx.CliRuntimesAutoLabel()).OnChange(func() {
			a.configureRuntimeUpdatePolicyForTargets(policyVal, intervalVal)
		})
	})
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
	hasControlBackend := a.hasControlBackendFor(previewSID)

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
				ui.Text(c, spec.title).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
				if st.Installed {
					if srcLabel := codexBinSourceLabel(tx, st.Source); srcLabel != "" {
						settingsTagBadge(c, p, srcLabel)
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
			a.runTargetBinaryRPC(agentsvc.EngineCodex, "provider.binary.uninstall", map[string]any{"driver": agentsvc.EngineCodex}, 2*time.Minute)
		})
}

func (a *app) antigravityBinaryConfirmation(c *ui.Context, p uiPalette) {
	tx := a.tx(c)
	a.renderRuntimeUninstallDialog(c, p, "agy-bin", &a.agent.agyConfirmOpen, &a.agent.agyConfirmCancel,
		tx.AgyBinUninstallConfirmTitle(), tx.AgyBinUninstallConfirmDetail(), "", tx.CodexBinUninstallConfirmBtn(), "", func() {
			a.runTargetBinaryRPC(agentsvc.EngineAntigravity, "provider.binary.uninstall", map[string]any{"driver": agentsvc.EngineAntigravity}, 2*time.Minute)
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
			a.runTargetBinaryRPC(driver, "provider.binary.uninstall", map[string]any{"driver": driver}, 2*time.Minute)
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
	ui.Row(c).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).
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
