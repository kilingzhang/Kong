package main

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"os"
	"strings"
	"time"
)

func (a *app) runOnCodexBinaryMain(fn func()) {
	if a.agent.binCodex.binaryDispatchMain != nil {
		a.agent.binCodex.binaryDispatchMain(fn)
		return
	}
	a.postHubUIUpdate(fn)
}

func (a *app) currentCodexBinaryState() agentproto.ProviderBinaryState {
	if a.agent.binCodex.binaryLoaded {
		return a.agent.binCodex.binary
	}
	mode := a.prefs.Integrations.AgentMode
	if mode == "" {
		mode = agentproto.BinaryModeAuto
	}
	ch := a.prefs.Integrations.AgentChannel
	if ch == "" {
		ch = agentproto.BinaryChannelStable
	}
	return agentproto.ProviderBinaryState{
		Driver: agentproto.EngineCodex,
		Config: agentproto.ProviderBinaryConfig{
			Mode:               mode,
			CustomBinaryPath:   a.prefs.Integrations.CodexBinaryPath,
			Channel:            ch,
			AutoUpdateEngines:  a.prefs.Integrations.AutoUpdateEngines,
			UpdatePolicy:       a.prefs.Integrations.RuntimeUpdatePolicy,
			CheckIntervalHours: a.prefs.Integrations.RuntimeCheckIntervalHours,
		},
		Phase: agentproto.BinaryPhaseIdle,
	}
}

func (a *app) applyCodexBinaryState(st agentproto.ProviderBinaryState) {
	prev := a.agent.binCodex.binary
	wasLoaded := a.agent.binCodex.binaryLoaded

	a.agent.binCodex.binary = st
	a.agent.binCodex.binaryLoaded = true
	if st.Config.Mode != "" {
		a.agent.binCodex.binaryModeDraft = st.Config.Mode
	} else if a.agent.binCodex.binaryModeDraft == "" {
		a.agent.binCodex.binaryModeDraft = agentproto.BinaryModeAuto
	}
	if !a.agent.binCodex.binaryPathDirty {
		a.agent.binCodex.binaryCustomPathDraft = st.Config.CustomBinaryPath
	}

	// Mirror synced config into prefs.Preferences when modified asynchronously or by another client.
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

	if wasLoaded && ((st.Phase == agentproto.BinaryPhaseSucceeded && prev.Phase != agentproto.BinaryPhaseSucceeded) ||
		(prev.RestartRequired && !st.RestartRequired) ||
		st.ExecutablePath != prev.ExecutablePath ||
		st.InstalledVersion != prev.InstalledVersion) {
		a.refreshCodexStatusAsync()
	}
}

func (a *app) refreshCodexBinaryStatusAsync() {
	if !a.gwMgr().HasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.Gen
	a.agent.binCodex.binaryLoading = true
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var st agentproto.ProviderBinaryState
		_, err := a.gwMgr().CallServerNode(ctx, localServerID, "provider.binary.status", map[string]any{"driver": agentproto.EngineCodex}, &st)
		a.runOnCodexBinaryMain(func() {
			if a.server.Gen != gen {
				return
			}
			a.agent.binCodex.binaryLoading = false
			if err == nil {
				a.applyCodexBinaryState(st)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) runCodexBinaryRPC(method string, payload any, timeout time.Duration) {
	if !a.gwMgr().HasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.Gen
	a.agent.binCodex.binaryReqBusy = true
	a.invalidateAllWindows()
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var st agentproto.ProviderBinaryState
		_, err := a.gwMgr().CallServerNode(ctx, localServerID, method, payload, &st)
		var refreshed agentproto.ProviderBinaryState
		var refreshedOK bool
		if err != nil {
			refCtx, refCancel := context.WithTimeout(context.Background(), 8*time.Second)
			if _, rErr := a.gwMgr().CallServerNode(refCtx, localServerID, "provider.binary.status", map[string]any{"driver": agentproto.EngineCodex}, &refreshed); rErr == nil && refreshed.Driver != "" {
				refreshedOK = true
			}
			refCancel()
		}
		a.runOnCodexBinaryMain(func() {
			if a.server.Gen != gen {
				return
			}
			a.agent.binCodex.binaryReqBusy = false
			if err == nil && agentchat.ShouldApplyBinaryRPCState(a.agent.binCodex.binary, st) {
				a.applyCodexBinaryState(st)
			} else if err != nil {
				next := a.currentCodexBinaryState()
				if refreshedOK && agentchat.ShouldApplyBinaryRPCState(next, refreshed) {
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

func (a *app) configureCodexBinaryConfig(cfg agentproto.ProviderBinaryConfig) {
	a.agent.binCodex.binaryModeDraft = cfg.Mode
	a.agent.binCodex.binaryCustomPathDraft = cfg.CustomBinaryPath
	a.agent.binCodex.binaryPathDirty = false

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

	a.runCodexBinaryRPC("provider.binary.configure", map[string]any{"driver": agentproto.EngineCodex, "config": cfg}, 10*time.Second)
}

func (a *app) installCodexBinaryAsync(reinstall bool) {
	a.runCodexBinaryRPC("provider.binary.install", map[string]any{"driver": agentproto.EngineCodex, "reinstall": reinstall}, 10*time.Second)
}

func (a *app) cancelCodexBinaryInstallAsync() {
	a.runCodexBinaryRPC("provider.binary.cancel", map[string]any{"driver": agentproto.EngineCodex, "operation_id": a.agent.binCodex.binary.OperationID}, 10*time.Second)
}

func (a *app) currentAntigravityBinaryState() agentproto.ProviderBinaryState {
	if a.agent.binExtA.agyBinaryLoaded {
		return a.agent.agyBinary
	}
	mode := a.prefs.Integrations.AntigravityMode
	if mode == "" {
		mode = agentproto.BinaryModeAuto
	}
	ch := a.prefs.Integrations.AntigravityChannel
	if ch == "" {
		ch = agentproto.BinaryChannelStable
	}
	return agentproto.ProviderBinaryState{
		Driver: agentproto.EngineAntigravity,
		Config: agentproto.ProviderBinaryConfig{
			Mode:               mode,
			CustomBinaryPath:   a.prefs.Integrations.AntigravityBinaryPath,
			Channel:            ch,
			AutoUpdateEngines:  a.prefs.Integrations.AutoUpdateEngines,
			UpdatePolicy:       a.prefs.Integrations.RuntimeUpdatePolicy,
			CheckIntervalHours: a.prefs.Integrations.RuntimeCheckIntervalHours,
		},
		Phase: agentproto.BinaryPhaseIdle,
	}
}

func (a *app) applyAntigravityBinaryState(st agentproto.ProviderBinaryState) {
	a.agent.agyBinary = st
	a.agent.binExtA.agyBinaryLoaded = true
	a.agent.providerStat.antigravity.Installed = st.Installed
	a.agent.providerStat.antigravity.BinaryPath = st.ExecutablePath
	if st.InstalledVersion != "" {
		a.agent.providerStat.antigravity.ServerVersion = st.InstalledVersion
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
	if !a.gwMgr().HasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.Gen
	a.agent.binExtA.agyBinaryLoading = true
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var st agentproto.ProviderBinaryState
		_, err := a.gwMgr().CallServerNode(ctx, localServerID, "provider.binary.status", map[string]any{"driver": agentproto.EngineAntigravity}, &st)
		a.runOnCodexBinaryMain(func() {
			if a.server.Gen != gen {
				return
			}
			a.agent.binExtA.agyBinaryLoading = false
			if err == nil {
				a.applyAntigravityBinaryState(st)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) runAntigravityBinaryRPC(method string, payload any, timeout time.Duration) {
	if !a.gwMgr().HasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.Gen
	a.agent.binExtA.agyBinaryReqBusy = true
	a.invalidateAllWindows()
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var st agentproto.ProviderBinaryState
		_, err := a.gwMgr().CallServerNode(ctx, localServerID, method, payload, &st)
		var refreshed agentproto.ProviderBinaryState
		var refreshedOK bool
		if err != nil {
			refCtx, refCancel := context.WithTimeout(context.Background(), 8*time.Second)
			if _, rErr := a.gwMgr().CallServerNode(refCtx, localServerID, "provider.binary.status", map[string]any{"driver": agentproto.EngineAntigravity}, &refreshed); rErr == nil && refreshed.Driver != "" {
				refreshedOK = true
			}
			refCancel()
		}
		a.runOnCodexBinaryMain(func() {
			if a.server.Gen != gen {
				return
			}
			a.agent.binExtA.agyBinaryReqBusy = false
			if err == nil && agentchat.ShouldApplyBinaryRPCState(a.agent.agyBinary, st) {
				a.applyAntigravityBinaryState(st)
			} else if err != nil {
				next := a.currentAntigravityBinaryState()
				if refreshedOK && agentchat.ShouldApplyBinaryRPCState(next, refreshed) {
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
	if a == nil || !a.gwMgr().HasControlBackendFor(localServerID) {
		return
	}
	nc, _ := a.gwMgr().NodeConfigFor(localServerID)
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
	a.gwMgr().StoreNodeConfig(localServerID, nc)
	a.profileSync().PushNodeConfigAsync(localServerID, nc, nil, false, nil)
}

func (a *app) configureAntigravityBinaryConfig(cfg agentproto.ProviderBinaryConfig) {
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

	a.runAntigravityBinaryRPC("provider.binary.configure", map[string]any{"driver": agentproto.EngineAntigravity, "config": cfg}, 10*time.Second)
}

func (a *app) cliRuntimeUpdatePreferencesChanged() {
	a.prefs.Integrations.Normalize()
	a.preferencesChanged()
	a.syncLocalIntegrationsNodeConfig()

	ip := a.prefs.Integrations
	agentMode := ip.AgentMode
	if agentMode == "" {
		agentMode = agentproto.BinaryModeAuto
	}
	agentCh := ip.AgentChannel
	if agentCh == "" {
		agentCh = agentproto.BinaryChannelStable
	}
	a.runCodexBinaryRPC("provider.binary.configure", map[string]any{
		"driver": agentproto.EngineCodex,
		"config": agentproto.ProviderBinaryConfig{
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
		agyMode = agentproto.BinaryModeAuto
	}
	agyCh := ip.AntigravityChannel
	if agyCh == "" {
		agyCh = agentproto.BinaryChannelStable
	}
	a.runAntigravityBinaryRPC("provider.binary.configure", map[string]any{
		"driver": agentproto.EngineAntigravity,
		"config": agentproto.ProviderBinaryConfig{
			Mode:               agyMode,
			CustomBinaryPath:   ip.AntigravityBinaryPath,
			Channel:            agyCh,
			AutoUpdateEngines:  ip.AutoUpdateEngines,
			UpdatePolicy:       ip.RuntimeUpdatePolicy,
			CheckIntervalHours: ip.RuntimeCheckIntervalHours,
		},
	}, 10*time.Second)

	a.gwMgr().ConfigureExternalCLISharedPolicy(ip.RuntimeUpdatePolicy, ip.RuntimeCheckIntervalHours)
}

func (a *app) refreshIntegrationsRuntimesAsync() {
	if a.isDesktopPlatform() {
		a.gwMgr().RefreshKongCLIStatusAsync()
	}
	a.gwMgr().RefreshExternalCLIBinariesAsync()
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
		a.prefs.Integrations.Normalize()
		if a.prefs.Integrations.RuntimeUpdatePolicy == agentproto.BinaryUpdatePolicyManual {
			return
		}
	} else {
		nc, _ := a.gwMgr().NodeConfigFor(sid)
		if nc.Integrations.RuntimeUpdatePolicy == agentproto.BinaryUpdatePolicyManual {
			return
		}
	}

	if !a.gwMgr().HasControlBackendFor(sid) {
		return
	}
	gen := a.gwMgr().ServerGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var allMap map[string]agentproto.ProviderBinaryState
		_, allErr := a.gwMgr().CallServerNode(ctx, sid, "provider.binary.auto_check", map[string]any{"driver": "*"}, &allMap)
		cSt, hasC := allMap[agentproto.EngineCodex]
		gSt, hasG := allMap[agentproto.EngineAntigravity]
		cErr, gErr, extErr := allErr, allErr, allErr
		if !hasC && cErr == nil {
			cErr = errors.New("missing codex auto_check")
		}
		if !hasG && gErr == nil {
			gErr = errors.New("missing antigravity auto_check")
		}
		extMap := allMap
		a.runOnCodexBinaryMain(func() {
			if a.gwMgr().ServerGenFor(sid) != gen {
				return
			}
			changed := false
			if sid == localServerID {
				if cErr == nil && agentchat.ShouldApplyBinaryRPCState(a.agent.binCodex.binary, cSt) {
					a.applyCodexBinaryState(cSt)
					changed = true
				}
				if gErr == nil && agentchat.ShouldApplyBinaryRPCState(a.agent.agyBinary, gSt) {
					a.applyAntigravityBinaryState(gSt)
					changed = true
				}
				if extErr == nil && len(extMap) > 0 {
					for drv, st := range extMap {
						if agentchat.ShouldApplyBinaryRPCState(a.agent.binExtB.ExtBinaries[drv], st) {
							a.gwMgr().ApplyExternalCLIBinaryState(st)
							changed = true
						}
					}
				}
			} else {
				st := a.remoteDeviceSettings(sid)
				if cErr == nil && agentchat.ShouldApplyBinaryRPCState(st.codexAgyBins.codexBinary, cSt) {
					a.applyRemoteCodexBinaryState(sid, st, cSt)
					changed = true
				}
				if gErr == nil && agentchat.ShouldApplyBinaryRPCState(st.codexAgyBins.agyBinary, gSt) {
					a.applyRemoteAntigravityBinaryState(sid, st, gSt)
					changed = true
				}
				if extErr == nil && len(extMap) > 0 {
					a.gwMgr().EnsureExtCLIMaps()
					if a.agent.binExtB.ExtBinariesByServer[sid] == nil {
						a.agent.binExtB.ExtBinariesByServer[sid] = make(map[string]agentproto.ProviderBinaryState)
					}
					for drv, bin := range extMap {
						if agentchat.ShouldApplyBinaryRPCState(a.agent.binExtB.ExtBinariesByServer[sid][drv], bin) {
							a.agent.binExtB.ExtBinariesByServer[sid][drv] = bin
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
