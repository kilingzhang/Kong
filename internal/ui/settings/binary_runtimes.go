package settings

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

// binaryStatusTimeout bounds provider.binary.status refreshes so a hung
// server cannot leave the settings spinners running forever.
const binaryStatusTimeout = 15 * time.Second

func (s *Controller) RunOnCodexBinaryMain(fn func()) {
	rt := s.host.ProviderRuntime()
	if rt.CodexBin != nil && rt.CodexBin.BinaryDispatchMain != nil {
		rt.CodexBin.BinaryDispatchMain(fn)
		return
	}
	s.host.PostHubUIUpdate(fn)
}

func (s *Controller) CurrentCodexBinaryState() agentproto.ProviderBinaryState {
	rt := s.host.ProviderRuntime()
	if rt.CodexBin != nil && rt.CodexBin.BinaryLoaded {
		return rt.CodexBin.Binary
	}
	prefDoc := s.host.Prefs()
	mode := prefDoc.Integrations.AgentMode
	if mode == "" {
		mode = agentproto.BinaryModeAuto
	}
	ch := prefDoc.Integrations.AgentChannel
	if ch == "" {
		ch = agentproto.BinaryChannelStable
	}
	return agentproto.ProviderBinaryState{
		Driver: agentproto.EngineCodex,
		Config: agentproto.ProviderBinaryConfig{
			Mode:               mode,
			CustomBinaryPath:   prefDoc.Integrations.CodexBinaryPath,
			Channel:            ch,
			AutoUpdateEngines:  prefDoc.Integrations.AutoUpdateEngines,
			UpdatePolicy:       prefDoc.Integrations.RuntimeUpdatePolicy,
			CheckIntervalHours: prefDoc.Integrations.RuntimeCheckIntervalHours,
		},
		Phase: agentproto.BinaryPhaseIdle,
	}
}

func (s *Controller) ApplyCodexBinaryState(st agentproto.ProviderBinaryState) {
	rt := s.host.ProviderRuntime()
	if rt.CodexBin == nil {
		return
	}
	prev := rt.CodexBin.Binary
	wasLoaded := rt.CodexBin.BinaryLoaded

	rt.CodexBin.Binary = st
	rt.CodexBin.BinaryLoaded = true
	if st.Config.Mode != "" {
		rt.CodexBin.BinaryModeDraft = st.Config.Mode
	} else if rt.CodexBin.BinaryModeDraft == "" {
		rt.CodexBin.BinaryModeDraft = agentproto.BinaryModeAuto
	}
	if !rt.CodexBin.BinaryPathDirty {
		rt.CodexBin.BinaryCustomPathDraft = st.Config.CustomBinaryPath
	}

	prefDoc := s.host.Prefs()
	// Mirror synced config into prefs.Preferences when modified asynchronously or by another client.
	if st.Config.Mode != "" &&
		(prefDoc.Integrations.AgentMode != st.Config.Mode ||
			prefDoc.Integrations.CodexBinaryPath != st.Config.CustomBinaryPath ||
			prefDoc.Integrations.AgentChannel != st.Config.Channel ||
			prefDoc.Integrations.AutoUpdateEngines != st.Config.AutoUpdateEngines ||
			(st.Config.UpdatePolicy != "" && prefDoc.Integrations.RuntimeUpdatePolicy != st.Config.UpdatePolicy) ||
			(st.Config.CheckIntervalHours > 0 && prefDoc.Integrations.RuntimeCheckIntervalHours != st.Config.CheckIntervalHours)) {
		prefDoc.Integrations.AgentMode = st.Config.Mode
		prefDoc.Integrations.CodexBinaryPath = st.Config.CustomBinaryPath
		if st.Config.Channel != "" {
			prefDoc.Integrations.AgentChannel = st.Config.Channel
		}
		prefDoc.Integrations.AutoUpdateEngines = st.Config.AutoUpdateEngines
		if st.Config.UpdatePolicy != "" {
			prefDoc.Integrations.RuntimeUpdatePolicy = st.Config.UpdatePolicy
		}
		if st.Config.CheckIntervalHours > 0 {
			prefDoc.Integrations.RuntimeCheckIntervalHours = st.Config.CheckIntervalHours
		}
	}

	if wasLoaded && ((st.Phase == agentproto.BinaryPhaseSucceeded && prev.Phase != agentproto.BinaryPhaseSucceeded) ||
		(prev.RestartRequired && !st.RestartRequired) ||
		st.ExecutablePath != prev.ExecutablePath ||
		st.InstalledVersion != prev.InstalledVersion) {
		s.host.RefreshCodexStatusForServerAsync(kit.LocalServerID)
	}
}

func (s *Controller) RefreshCodexBinaryStatusAsync() {
	gw := s.host.GWMgr()
	rt := s.host.ProviderRuntime()
	if gw == nil || rt.CodexBin == nil || rt.Server == nil || !gw.HasControlBackendFor(kit.LocalServerID) {
		return
	}
	gen := rt.Server.Gen
	rt.CodexBin.BinaryLoading = true
	gw.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), binaryStatusTimeout)
		defer cancel()
		var st agentproto.ProviderBinaryState
		err := gw.CallServerNode(ctx, kit.LocalServerID, "provider.binary.status", map[string]any{"driver": agentproto.EngineCodex}, &st)
		s.RunOnCodexBinaryMain(func() {
			if rt.Server.Gen != gen {
				rt.CodexBin.BinaryLoading = false
				return
			}
			rt.CodexBin.BinaryLoading = false
			if err == nil {
				s.ApplyCodexBinaryState(st)
			}
			s.host.InvalidateAllWindows()
		})
	})
}

func (s *Controller) RunCodexBinaryRPC(method string, payload any, timeout time.Duration) {
	gw := s.host.GWMgr()
	rt := s.host.ProviderRuntime()
	if gw == nil || rt.CodexBin == nil || rt.Server == nil || !gw.HasControlBackendFor(kit.LocalServerID) {
		return
	}
	gen := rt.Server.Gen
	rt.CodexBin.BinaryReqBusy = true
	s.host.InvalidateAllWindows()
	gw.RunAgentRPC(func() {
		ctx := context.Background()
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		var st agentproto.ProviderBinaryState
		err := gw.CallServerNode(ctx, kit.LocalServerID, method, payload, &st)
		var refreshed agentproto.ProviderBinaryState
		var refreshedOK bool
		if err != nil {
			refCtx := context.Background()
			if timeout > 0 {
				var refCancel context.CancelFunc
				refCtx, refCancel = context.WithTimeout(refCtx, timeout)
				defer refCancel()
			}
			if rErr := gw.CallServerNode(refCtx, kit.LocalServerID, "provider.binary.status", map[string]any{"driver": agentproto.EngineCodex}, &refreshed); rErr == nil && refreshed.Driver != "" {
				refreshedOK = true
			}
		}
		s.RunOnCodexBinaryMain(func() {
			if rt.Server.Gen != gen {
				rt.CodexBin.BinaryReqBusy = false
				return
			}
			rt.CodexBin.BinaryReqBusy = false
			if err == nil && agentchat.ShouldApplyBinaryRPCState(rt.CodexBin.Binary, st) {
				s.ApplyCodexBinaryState(st)
			} else if err != nil {
				next := s.CurrentCodexBinaryState()
				if refreshedOK && agentchat.ShouldApplyBinaryRPCState(next, refreshed) {
					next = refreshed
				}
				if next.ErrorKind == "" && !strings.HasSuffix(method, ".cancel") {
					next.ErrorKind = "rpc_failed"
					next.ErrorDetail = err.Error()
				}
				s.ApplyCodexBinaryState(next)
			}
			s.host.InvalidateAllWindows()
		})
	})
}

func (s *Controller) ConfigureCodexBinaryConfig(cfg agentproto.ProviderBinaryConfig) {
	rt := s.host.ProviderRuntime()
	if rt.CodexBin != nil {
		rt.CodexBin.BinaryModeDraft = cfg.Mode
		rt.CodexBin.BinaryCustomPathDraft = cfg.CustomBinaryPath
		rt.CodexBin.BinaryPathDirty = false
	}

	prefDoc := s.host.Prefs()
	prefDoc.Integrations.AgentMode = cfg.Mode
	prefDoc.Integrations.CodexBinaryPath = cfg.CustomBinaryPath
	if cfg.Channel != "" {
		prefDoc.Integrations.AgentChannel = cfg.Channel
	}
	if cfg.UpdatePolicy != "" {
		prefDoc.Integrations.RuntimeUpdatePolicy = cfg.UpdatePolicy
	}
	if cfg.CheckIntervalHours > 0 {
		prefDoc.Integrations.RuntimeCheckIntervalHours = cfg.CheckIntervalHours
	}
	prefDoc.Integrations.AutoUpdateEngines = cfg.AutoUpdateEngines
	s.host.PreferencesChanged()
	s.SyncLocalIntegrationsNodeConfig()

	s.RunCodexBinaryRPC("provider.binary.configure", map[string]any{"driver": agentproto.EngineCodex, "config": cfg}, 10*time.Second)
}

func (s *Controller) InstallCodexBinaryAsync(reinstall bool) {
	s.RunCodexBinaryRPC("provider.binary.install", map[string]any{"driver": agentproto.EngineCodex, "reinstall": reinstall}, 10*time.Second)
}

func (s *Controller) CancelCodexBinaryInstallAsync() {
	opID := ""
	if rt := s.host.ProviderRuntime(); rt.CodexBin != nil {
		opID = rt.CodexBin.Binary.OperationID
	}
	s.RunCodexBinaryRPC("provider.binary.cancel", map[string]any{"driver": agentproto.EngineCodex, "operation_id": opID}, 10*time.Second)
}

func (s *Controller) CurrentAntigravityBinaryState() agentproto.ProviderBinaryState {
	rt := s.host.ProviderRuntime()
	if rt.AgyBin != nil && rt.AgyBin.AgyBinaryLoaded && rt.AgyBinary != nil {
		return *rt.AgyBinary
	}
	prefDoc := s.host.Prefs()
	mode := prefDoc.Integrations.AntigravityMode
	if mode == "" {
		mode = agentproto.BinaryModeAuto
	}
	ch := prefDoc.Integrations.AntigravityChannel
	if ch == "" {
		ch = agentproto.BinaryChannelStable
	}
	return agentproto.ProviderBinaryState{
		Driver: agentproto.EngineAntigravity,
		Config: agentproto.ProviderBinaryConfig{
			Mode:               mode,
			CustomBinaryPath:   prefDoc.Integrations.AntigravityBinaryPath,
			Channel:            ch,
			AutoUpdateEngines:  prefDoc.Integrations.AutoUpdateEngines,
			UpdatePolicy:       prefDoc.Integrations.RuntimeUpdatePolicy,
			CheckIntervalHours: prefDoc.Integrations.RuntimeCheckIntervalHours,
		},
		Phase: agentproto.BinaryPhaseIdle,
	}
}

func (s *Controller) ApplyAntigravityBinaryState(st agentproto.ProviderBinaryState) {
	rt := s.host.ProviderRuntime()
	if rt.AgyBinary != nil {
		*rt.AgyBinary = st
	}
	if rt.AgyBin != nil {
		rt.AgyBin.AgyBinaryLoaded = true
	}
	if rt.ProviderStat != nil {
		rt.ProviderStat.Antigravity.Installed = st.Installed
		rt.ProviderStat.Antigravity.BinaryPath = st.ExecutablePath
		if st.InstalledVersion != "" {
			rt.ProviderStat.Antigravity.ServerVersion = st.InstalledVersion
		}
	}

	prefDoc := s.host.Prefs()
	if st.Config.Mode != "" &&
		(prefDoc.Integrations.AntigravityMode != st.Config.Mode ||
			prefDoc.Integrations.AntigravityBinaryPath != st.Config.CustomBinaryPath ||
			prefDoc.Integrations.AntigravityChannel != st.Config.Channel) {
		prefDoc.Integrations.AntigravityMode = st.Config.Mode
		prefDoc.Integrations.AntigravityBinaryPath = st.Config.CustomBinaryPath
		if st.Config.Channel != "" {
			prefDoc.Integrations.AntigravityChannel = st.Config.Channel
		}
	}
}

func (s *Controller) RefreshAntigravityBinaryStatusAsync() {
	gw := s.host.GWMgr()
	rt := s.host.ProviderRuntime()
	if gw == nil || rt.AgyBin == nil || rt.Server == nil || !gw.HasControlBackendFor(kit.LocalServerID) {
		return
	}
	gen := rt.Server.Gen
	rt.AgyBin.AgyBinaryLoading = true
	gw.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), binaryStatusTimeout)
		defer cancel()
		var st agentproto.ProviderBinaryState
		err := gw.CallServerNode(ctx, kit.LocalServerID, "provider.binary.status", map[string]any{"driver": agentproto.EngineAntigravity}, &st)
		s.RunOnCodexBinaryMain(func() {
			if rt.Server.Gen != gen {
				rt.AgyBin.AgyBinaryLoading = false
				return
			}
			rt.AgyBin.AgyBinaryLoading = false
			if err == nil {
				s.ApplyAntigravityBinaryState(st)
			}
			s.host.InvalidateAllWindows()
		})
	})
}

func (s *Controller) RunAntigravityBinaryRPC(method string, payload any, timeout time.Duration) {
	gw := s.host.GWMgr()
	rt := s.host.ProviderRuntime()
	if gw == nil || rt.AgyBin == nil || rt.AgyBinary == nil || rt.Server == nil || !gw.HasControlBackendFor(kit.LocalServerID) {
		return
	}
	gen := rt.Server.Gen
	rt.AgyBin.AgyBinaryReqBusy = true
	s.host.InvalidateAllWindows()
	gw.RunAgentRPC(func() {
		ctx := context.Background()
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		var st agentproto.ProviderBinaryState
		err := gw.CallServerNode(ctx, kit.LocalServerID, method, payload, &st)
		var refreshed agentproto.ProviderBinaryState
		var refreshedOK bool
		if err != nil {
			refCtx := context.Background()
			if timeout > 0 {
				var refCancel context.CancelFunc
				refCtx, refCancel = context.WithTimeout(refCtx, timeout)
				defer refCancel()
			}
			if rErr := gw.CallServerNode(refCtx, kit.LocalServerID, "provider.binary.status", map[string]any{"driver": agentproto.EngineAntigravity}, &refreshed); rErr == nil && refreshed.Driver != "" {
				refreshedOK = true
			}
		}
		s.RunOnCodexBinaryMain(func() {
			if rt.Server.Gen != gen {
				rt.AgyBin.AgyBinaryReqBusy = false
				return
			}
			rt.AgyBin.AgyBinaryReqBusy = false
			if err == nil && agentchat.ShouldApplyBinaryRPCState(*rt.AgyBinary, st) {
				s.ApplyAntigravityBinaryState(st)
			} else if err != nil {
				next := s.CurrentAntigravityBinaryState()
				if refreshedOK && agentchat.ShouldApplyBinaryRPCState(next, refreshed) {
					next = refreshed
				}
				if next.ErrorKind == "" && !strings.HasSuffix(method, ".cancel") {
					next.ErrorKind = "rpc_failed"
					next.ErrorDetail = err.Error()
				}
				s.ApplyAntigravityBinaryState(next)
			}
			s.host.InvalidateAllWindows()
		})
	})
}

func (s *Controller) SyncLocalIntegrationsNodeConfig() {
	gw := s.host.GWMgr()
	if s == nil || gw == nil || !gw.HasControlBackendFor(kit.LocalServerID) {
		return
	}
	ip := s.host.Prefs().Integrations
	s.host.MutateNodeConfigAsync(kit.LocalServerID, func(nc *kongproto.NodeConfig) {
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
	})
}

func (s *Controller) ConfigureAntigravityBinaryConfig(cfg agentproto.ProviderBinaryConfig) {
	prefDoc := s.host.Prefs()
	prefDoc.Integrations.AntigravityMode = cfg.Mode
	prefDoc.Integrations.AntigravityBinaryPath = cfg.CustomBinaryPath
	if cfg.Channel != "" {
		prefDoc.Integrations.AntigravityChannel = cfg.Channel
	}
	if cfg.UpdatePolicy != "" {
		prefDoc.Integrations.RuntimeUpdatePolicy = cfg.UpdatePolicy
	}
	if cfg.CheckIntervalHours > 0 {
		prefDoc.Integrations.RuntimeCheckIntervalHours = cfg.CheckIntervalHours
	}
	prefDoc.Integrations.AutoUpdateEngines = cfg.AutoUpdateEngines
	s.host.PreferencesChanged()
	s.SyncLocalIntegrationsNodeConfig()

	s.RunAntigravityBinaryRPC("provider.binary.configure", map[string]any{"driver": agentproto.EngineAntigravity, "config": cfg}, 10*time.Second)
}

func (s *Controller) CLIRuntimeUpdatePreferencesChanged() {
	prefDoc := s.host.Prefs()
	prefDoc.Integrations.Normalize()
	s.host.PreferencesChanged()
	s.SyncLocalIntegrationsNodeConfig()

	ip := prefDoc.Integrations
	agentMode := ip.AgentMode
	if agentMode == "" {
		agentMode = agentproto.BinaryModeAuto
	}
	agentCh := ip.AgentChannel
	if agentCh == "" {
		agentCh = agentproto.BinaryChannelStable
	}
	s.RunCodexBinaryRPC("provider.binary.configure", map[string]any{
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
	s.RunAntigravityBinaryRPC("provider.binary.configure", map[string]any{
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

	if gw := s.host.GWMgr(); gw != nil {
		gw.ConfigureExternalCLISharedPolicy(ip.RuntimeUpdatePolicy, ip.RuntimeCheckIntervalHours)
	}
}

func (s *Controller) RefreshIntegrationsRuntimesAsync() {
	gw := s.host.GWMgr()
	if gw == nil {
		return
	}
	if s.host.PlatformDesktop() {
		gw.RefreshKongCLIStatusAsync()
	}
	gw.RefreshExternalCLIBinariesAsync()
}

// AutoCheckCLIRuntimesAsync triggers a throttled background check (and idle update if configured)
// when opening Integrations or waking from system sleep, without flickering UI busy state when not overdue.
func (s *Controller) AutoCheckCLIRuntimesAsync() {
	s.AutoCheckCLIRuntimesForServerAsync(kit.LocalServerID)
}

func (s *Controller) AutoCheckCLIRuntimesForServerAsync(sid string) {
	if sid == "" {
		sid = kit.LocalServerID
	}
	if os.Getenv("KONG_DISABLE_AUTO_UPDATE_CHECK") == "1" {
		return
	}
	if os.Getenv("CI") == "true" && os.Getenv("KONG_FORCE_AUTO_UPDATE_CHECK") != "1" {
		return
	}
	gw := s.host.GWMgr()
	if gw == nil {
		return
	}
	if sid == kit.LocalServerID {
		prefDoc := s.host.Prefs()
		prefDoc.Integrations.Normalize()
		if prefDoc.Integrations.RuntimeUpdatePolicy == agentproto.BinaryUpdatePolicyManual {
			return
		}
	} else {
		nc, _ := gw.NodeConfigFor(sid)
		if nc.Integrations.RuntimeUpdatePolicy == agentproto.BinaryUpdatePolicyManual {
			return
		}
	}

	if !gw.HasControlBackendFor(sid) {
		return
	}
	gen := gw.ServerGenFor(sid)
	rt := s.host.ProviderRuntime()
	go func() {
		ctx := context.Background()
		var allMap map[string]agentproto.ProviderBinaryState
		allErr := gw.CallServerNode(ctx, sid, "provider.binary.auto_check", map[string]any{"driver": "*"}, &allMap)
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
		s.RunOnCodexBinaryMain(func() {
			if gw.ServerGenFor(sid) != gen {
				return
			}
			changed := false
			if sid == kit.LocalServerID {
				if cErr == nil && rt.CodexBin != nil && agentchat.ShouldApplyBinaryRPCState(rt.CodexBin.Binary, cSt) {
					s.ApplyCodexBinaryState(cSt)
					changed = true
				}
				if gErr == nil && rt.AgyBinary != nil && agentchat.ShouldApplyBinaryRPCState(*rt.AgyBinary, gSt) {
					s.ApplyAntigravityBinaryState(gSt)
					changed = true
				}
				if extErr == nil && len(extMap) > 0 && rt.ExtBin != nil {
					for drv, st := range extMap {
						if agentchat.ShouldApplyBinaryRPCState(rt.ExtBin.ExtBinaries[drv], st) {
							gw.ApplyExternalCLIBinaryState(st)
							changed = true
						}
					}
				}
			} else {
				st := s.RemoteDeviceSettings(sid)
				if cErr == nil && agentchat.ShouldApplyBinaryRPCState(st.CodexAgyBins.CodexBinary, cSt) {
					s.ApplyRemoteCodexBinaryState(sid, st, cSt)
					changed = true
				}
				if gErr == nil && agentchat.ShouldApplyBinaryRPCState(st.CodexAgyBins.AgyBinary, gSt) {
					s.ApplyRemoteAntigravityBinaryState(sid, st, gSt)
					changed = true
				}
				if extErr == nil && len(extMap) > 0 && rt.ExtBin != nil {
					gw.EnsureExtCLIMaps()
					if rt.ExtBin.ExtBinariesByServer[sid] == nil {
						rt.ExtBin.ExtBinariesByServer[sid] = make(map[string]agentproto.ProviderBinaryState)
					}
					for drv, bin := range extMap {
						if agentchat.ShouldApplyBinaryRPCState(rt.ExtBin.ExtBinariesByServer[sid][drv], bin) {
							rt.ExtBin.ExtBinariesByServer[sid][drv] = bin
							changed = true
						}
					}
				}
			}
			if changed {
				s.host.InvalidateAllWindows()
			}
		})
	}()
}
