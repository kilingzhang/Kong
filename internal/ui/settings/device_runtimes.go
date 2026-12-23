package settings

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (s *Controller) codexBinaryStateForTarget(target string) agentproto.ProviderBinaryState {
	if target == kit.LocalServerID {
		return s.CurrentCodexBinaryState()
	}
	if r := s.RemoteDeviceSettings(target); r != nil && r.CodexAgyBins.CodexBinaryLoaded {
		return r.CodexAgyBins.CodexBinary
	}
	return agentproto.ProviderBinaryState{}
}

func (s *Controller) cliRuntimeBinarySnapshotForServer(serverID, driver string) CLIRuntimeBinarySnapshot {
	sid := kit.NormalizeServerID(serverID)
	gw := s.host.GWMgr()
	rt := s.host.ProviderRuntime()
	switch driver {
	case agentproto.EngineCodex:
		if sid == kit.LocalServerID {
			var reqBusy, loading bool
			if rt.CodexBin != nil {
				reqBusy = rt.CodexBin.BinaryReqBusy
				loading = rt.CodexBin.BinaryLoading
			}
			return CLIRuntimeBinarySnapshot{
				State:   s.CurrentCodexBinaryState(),
				ReqBusy: reqBusy,
				Loading: loading,
			}
		}
		if r := s.RemoteDeviceSettings(sid); r != nil {
			st := r.CodexAgyBins.CodexBinary
			if st.Driver == "" {
				st.Driver = agentproto.EngineCodex
				st.Phase = agentproto.BinaryPhaseIdle
			}
			return CLIRuntimeBinarySnapshot{
				State:   st,
				ReqBusy: r.CodexAgyBins.CodexBinaryBusy,
				Loading: r.CodexAgyBins.CodexBinaryLoading,
			}
		}
	case agentproto.EngineAntigravity:
		if sid == kit.LocalServerID {
			var reqBusy, loading bool
			if rt.AgyBin != nil {
				reqBusy = rt.AgyBin.AgyBinaryReqBusy
				loading = rt.AgyBin.AgyBinaryLoading
			}
			return CLIRuntimeBinarySnapshot{
				State:   s.CurrentAntigravityBinaryState(),
				ReqBusy: reqBusy,
				Loading: loading,
			}
		}
		if r := s.RemoteDeviceSettings(sid); r != nil {
			st := r.CodexAgyBins.AgyBinary
			if st.Driver == "" {
				st.Driver = agentproto.EngineAntigravity
				st.Phase = agentproto.BinaryPhaseIdle
			}
			return CLIRuntimeBinarySnapshot{
				State:   st,
				ReqBusy: r.CodexAgyBins.AgyBinaryBusy,
				Loading: r.CodexAgyBins.AgyBinaryLoading,
			}
		}
	default:
		if sid == kit.LocalServerID {
			var st agentproto.ProviderBinaryState
			var reqBusy, loading bool
			if gw != nil {
				gw.EnsureExtCLIMaps()
				st = gw.CurrentExternalCLIBinaryState(driver)
			}
			if rt.ExtBin != nil {
				reqBusy = rt.ExtBin.ExtBinaryReqBusy[driver]
			}
			if rt.AgyBin != nil {
				loading = rt.AgyBin.ExtBinaryLoading
			}
			return CLIRuntimeBinarySnapshot{
				State:   st,
				ReqBusy: reqBusy,
				Loading: loading,
			}
		}
		if r := s.RemoteDeviceSettings(sid); r != nil {
			st := r.ExtKongBins.ExtCLIs[driver]
			if st.Driver == "" {
				st.Driver = driver
				st.Phase = agentproto.BinaryPhaseIdle
			}
			return CLIRuntimeBinarySnapshot{
				State:   st,
				ReqBusy: r.ExtKongBins.ExtCLIBusy[driver],
				Loading: r.ExtKongBins.ExtCLILoading,
			}
		}
	}
	return CLIRuntimeBinarySnapshot{
		State: agentproto.ProviderBinaryState{Driver: driver, Phase: agentproto.BinaryPhaseIdle},
	}
}

func (s *Controller) cliRuntimeAccountHintsForServer(tx locales.Messages, serverID string) CLIRuntimeAccountHints {
	sid := kit.NormalizeServerID(serverID)
	var out CLIRuntimeAccountHints
	if cst, ok := s.ClaudeStatusForServer(sid); ok {
		if cst.AuthStatus == agentproto.ClaudeAuthStatusAuthenticated {
			out.ClaudeHint = strings.TrimSpace(cst.Account.AccountLabel)
			if out.ClaudeHint == "" {
				out.ClaudeHint = tx.ClaudeAccountStatusSignedIn()
			}
		}
	}
	if ast, ok := s.host.AntigravityStatusForServer(sid); ok {
		if ast.Account.SignedIn {
			out.AgyHint = strings.TrimSpace(ast.Account.AccountLabel)
			if out.AgyHint == "" {
				out.AgyHint = tx.ServerSignedIn()
			}
		}
	}
	if pi := s.piProviderStateFor(sid); pi.Loaded {
		if pi.Status.AuthStatus == agentproto.ExternalCLIAuthAuthenticated {
			if len(pi.Status.AuthProviders) > 0 {
				out.PiHint = strings.TrimSpace(pi.Status.AuthProviders[0].Provider)
			}
			if out.PiHint == "" {
				out.PiHint = tx.ServerSignedIn()
			}
		}
	}
	return out
}

func (s *Controller) cliRuntimeUpdatePolicyForServer(serverID string) (string, float64) {
	sid := kit.NormalizeServerID(serverID)
	prefDoc := s.host.Prefs()
	policyVal := prefDoc.Integrations.RuntimeUpdatePolicy
	intervalVal := prefDoc.Integrations.RuntimeCheckIntervalHours
	if sid != kit.LocalServerID {
		if r := s.RemoteDeviceSettings(sid); r != nil {
			if r.CodexAgyBins.CodexBinary.Config.UpdatePolicy != "" {
				policyVal = r.CodexAgyBins.CodexBinary.Config.UpdatePolicy
			}
			if r.CodexAgyBins.CodexBinary.Config.CheckIntervalHours > 0 {
				intervalVal = r.CodexAgyBins.CodexBinary.Config.CheckIntervalHours
			}
		}
	}
	return policyVal, intervalVal
}

func (s *Controller) RunTargetBinaryRPC(driver, method string, payload any, timeout time.Duration) {
	gw := s.host.GWMgr()
	runLocal := func() {
		switch driver {
		case agentproto.EngineCodex:
			s.RunCodexBinaryRPC(method, payload, timeout)
		case agentproto.EngineAntigravity:
			s.RunAntigravityBinaryRPC(method, payload, timeout)
		default:
			if gw != nil {
				gw.RunExternalCLIBinaryRPC(driver, method, payload, timeout)
			}
		}
	}
	sids := s.SettingsMutationServerIDs()
	if len(sids) == 1 && sids[0] == kit.LocalServerID {
		runLocal()
		return
	}
	if gw == nil {
		return
	}
	clearBusy := func(sid string) {
		if st := s.RemoteDeviceSettings(sid); st != nil {
			switch driver {
			case agentproto.EngineCodex:
				st.CodexAgyBins.CodexBinaryBusy = false
			case agentproto.EngineAntigravity:
				st.CodexAgyBins.AgyBinaryBusy = false
			default:
				if st.ExtKongBins.ExtCLIBusy != nil {
					st.ExtKongBins.ExtCLIBusy[driver] = false
				}
			}
		}
	}
	gens := make(map[string]uint64, len(sids))
	for _, sid := range sids {
		if sid == kit.LocalServerID {
			continue
		}
		gens[sid] = gw.ServerGenFor(sid)
		if st := s.RemoteDeviceSettings(sid); st != nil {
			switch driver {
			case agentproto.EngineCodex:
				st.CodexAgyBins.CodexBinaryBusy = true
			case agentproto.EngineAntigravity:
				st.CodexAgyBins.AgyBinaryBusy = true
			default:
				if st.ExtKongBins.ExtCLIBusy == nil {
					st.ExtKongBins.ExtCLIBusy = make(map[string]bool)
				}
				st.ExtKongBins.ExtCLIBusy[driver] = true
			}
		}
	}
	s.host.InvalidateAllWindows()

	s.FanOutDeviceMutationTimeout(sids, timeout, func(ctx context.Context, sid string) error {
		if sid == kit.LocalServerID {
			s.RunOnCodexBinaryMain(runLocal)
			return nil
		}
		gen := gens[sid]
		if !gw.HasControlBackendFor(sid) {
			s.RunOnCodexBinaryMain(func() {
				clearBusy(sid)
				s.host.InvalidateAllWindows()
			})
			return fmt.Errorf("offline")
		}
		var out agentproto.ProviderBinaryState
		err := gw.CallServerNode(ctx, sid, method, payload, &out)
		var refreshed agentproto.ProviderBinaryState
		var refreshedOK bool
		if err != nil {
			refCtx := context.Background()
			if rErr := gw.CallServerNode(refCtx, sid, "provider.binary.status", map[string]any{"driver": driver}, &refreshed); rErr == nil && refreshed.Driver != "" {
				refreshedOK = true
			}
		}
		s.RunOnCodexBinaryMain(func() {
			clearBusy(sid)
			if gw.ServerGenFor(sid) != gen {
				s.host.InvalidateAllWindows()
				return
			}
			if st := s.RemoteDeviceSettings(sid); st != nil {
				switch driver {
				case agentproto.EngineCodex:
					if err == nil {
						if agentchat.ShouldApplyBinaryRPCState(st.CodexAgyBins.CodexBinary, out) {
							s.ApplyRemoteCodexBinaryState(sid, st, out)
						}
					} else {
						next := st.CodexAgyBins.CodexBinary
						if refreshedOK && agentchat.ShouldApplyBinaryRPCState(next, refreshed) {
							next = refreshed
						}
						if next.Driver == "" {
							next.Driver = agentproto.EngineCodex
						}
						if next.ErrorKind == "" && !strings.HasSuffix(method, ".cancel") {
							next.ErrorKind = "rpc_failed"
							next.ErrorDetail = err.Error()
						}
						s.ApplyRemoteCodexBinaryState(sid, st, next)
					}
				case agentproto.EngineAntigravity:
					if err == nil {
						if agentchat.ShouldApplyBinaryRPCState(st.CodexAgyBins.AgyBinary, out) {
							s.ApplyRemoteAntigravityBinaryState(sid, st, out)
						}
					} else {
						next := st.CodexAgyBins.AgyBinary
						if refreshedOK && agentchat.ShouldApplyBinaryRPCState(next, refreshed) {
							next = refreshed
						}
						if next.Driver == "" {
							next.Driver = agentproto.EngineAntigravity
						}
						if next.ErrorKind == "" && !strings.HasSuffix(method, ".cancel") {
							next.ErrorKind = "rpc_failed"
							next.ErrorDetail = err.Error()
						}
						s.ApplyRemoteAntigravityBinaryState(sid, st, next)
					}
				default:
					if st.ExtKongBins.ExtCLIs == nil {
						st.ExtKongBins.ExtCLIs = make(map[string]agentproto.ProviderBinaryState)
					}
					cur := st.ExtKongBins.ExtCLIs[driver]
					if err == nil {
						if agentchat.ShouldApplyBinaryRPCState(cur, out) {
							st.ExtKongBins.ExtCLIs[driver] = out
							st.ExtKongBins.ExtCLILoaded = true
							s.MirrorRemoteExternalCLIBinary(sid, out)
						}
					} else {
						next := cur
						if refreshedOK && agentchat.ShouldApplyBinaryRPCState(next, refreshed) {
							next = refreshed
						}
						if next.Driver == "" {
							next.Driver = driver
						}
						if next.ErrorKind == "" && !strings.HasSuffix(method, ".cancel") {
							next.ErrorKind = "rpc_failed"
							next.ErrorDetail = err.Error()
						}
						st.ExtKongBins.ExtCLIs[driver] = next
						st.ExtKongBins.ExtCLILoaded = true
						s.MirrorRemoteExternalCLIBinary(sid, next)
					}
				}
			}
			s.host.InvalidateAllWindows()
		})
		return err
	})
}

func (s *Controller) ConfigureRuntimeUpdatePolicyForTargets(policy string, intervalHours float64) {
	autoUpdate := policy == agentproto.BinaryUpdatePolicyAuto
	sids := s.SettingsMutationServerIDs()
	if slices.Contains(sids, kit.LocalServerID) {
		prefDoc := s.host.Prefs()
		prefDoc.Integrations.RuntimeUpdatePolicy = policy
		prefDoc.Integrations.RuntimeCheckIntervalHours = intervalHours
		prefDoc.Integrations.AutoUpdateEngines = autoUpdate
		s.CLIRuntimeUpdatePreferencesChanged()
	}
	remoteIDs := make([]string, 0, len(sids))
	for _, sid := range sids {
		if sid != kit.LocalServerID {
			remoteIDs = append(remoteIDs, sid)
		}
	}
	if len(remoteIDs) == 0 {
		return
	}
	s.configureRemoteRuntimePolicies(remoteIDs, policy, intervalHours, false)
}

func (s *Controller) ResetRemoteRuntimePolicies(serverID string) {
	sid := kit.NormalizeServerID(serverID)
	if sid == kit.LocalServerID {
		return
	}
	s.configureRemoteRuntimePolicies([]string{sid}, agentproto.BinaryUpdatePolicyCheck, agentproto.DefaultBinaryCheckIntervalHours, true)
}

func (s *Controller) configureRemoteRuntimePolicies(remoteIDs []string, policy string, intervalHours float64, resetBinaryMode bool) {
	gw := s.host.GWMgr()
	if gw == nil {
		return
	}
	autoUpdate := policy == agentproto.BinaryUpdatePolicyAuto
	type binCfgSnapshot struct {
		codex agentproto.ProviderBinaryConfig
		agy   agentproto.ProviderBinaryConfig
	}
	snaps := make(map[string]binCfgSnapshot, len(remoteIDs))
	for _, sid := range remoteIDs {
		codexCfg := agentproto.ProviderBinaryConfig{
			Mode:               agentproto.BinaryModeAuto,
			Channel:            agentproto.BinaryChannelStable,
			AutoUpdateEngines:  autoUpdate,
			UpdatePolicy:       policy,
			CheckIntervalHours: intervalHours,
		}
		agyCfg := codexCfg
		if !resetBinaryMode {
			if st := s.RemoteDeviceSettings(sid); st != nil {
				if st.CodexAgyBins.CodexBinary.Config.Mode != "" {
					codexCfg.Mode = st.CodexAgyBins.CodexBinary.Config.Mode
					codexCfg.CustomBinaryPath = st.CodexAgyBins.CodexBinary.Config.CustomBinaryPath
					if st.CodexAgyBins.CodexBinary.Config.Channel != "" {
						codexCfg.Channel = st.CodexAgyBins.CodexBinary.Config.Channel
					}
				}
				if st.CodexAgyBins.AgyBinary.Config.Mode != "" {
					agyCfg.Mode = st.CodexAgyBins.AgyBinary.Config.Mode
					agyCfg.CustomBinaryPath = st.CodexAgyBins.AgyBinary.Config.CustomBinaryPath
					if st.CodexAgyBins.AgyBinary.Config.Channel != "" {
						agyCfg.Channel = st.CodexAgyBins.AgyBinary.Config.Channel
					}
				}
			}
		}
		snaps[sid] = binCfgSnapshot{codex: codexCfg, agy: agyCfg}
	}

	s.FanOutDeviceMutationTimeout(remoteIDs, 20*time.Second, func(ctx context.Context, sid string) error {
		reportErr := func(err error) error {
			if err != nil {
				gw.RunServerMain(func() {
					s.host.QueueToast("error", err.Error(), "")
					s.host.InvalidateAllWindows()
				})
			}
			return err
		}
		if !gw.HasControlBackendFor(sid) {
			return reportErr(fmt.Errorf("offline"))
		}
		snap := snaps[sid]
		var cOut agentproto.ProviderBinaryState
		if err := gw.CallServerNode(ctx, sid, "provider.binary.configure", map[string]any{"driver": agentproto.EngineCodex, "config": snap.codex}, &cOut); err != nil {
			return reportErr(err)
		}
		var aOut agentproto.ProviderBinaryState
		agyErr := gw.CallServerNode(ctx, sid, "provider.binary.configure", map[string]any{"driver": agentproto.EngineAntigravity, "config": snap.agy}, &aOut)
		var extMap map[string]agentproto.ProviderBinaryState
		extErr := gw.CallServerNode(ctx, sid, "provider.binary.configure", map[string]any{
			"driver":               "*",
			"update_policy":        policy,
			"check_interval_hours": intervalHours,
		}, &extMap)
		if agyErr != nil {
			_ = reportErr(agyErr)
		} else if extErr != nil {
			_ = reportErr(extErr)
		}
		gw.RunServerMain(func() {
			if r := s.RemoteDeviceSettings(sid); r != nil {
				if cOut.Driver != "" {
					r.CodexAgyBins.CodexBinary = cOut
					r.CodexAgyBins.CodexBinaryLoaded = true
				}
				if aOut.Driver != "" {
					r.CodexAgyBins.AgyBinary = aOut
					r.CodexAgyBins.AgyBinaryLoaded = true
				}
				if len(extMap) > 0 {
					r.ExtKongBins.ExtCLIs = extMap
					r.ExtKongBins.ExtCLILoaded = true
					for _, b := range extMap {
						s.MirrorRemoteExternalCLIBinary(sid, b)
					}
				}
				s.host.MutateNodeConfigAsync(sid, func(nc *kongproto.NodeConfig) {
					nc.Integrations.RuntimeUpdatePolicy = policy
					nc.Integrations.RuntimeCheckIntervalHours = intervalHours
					nc.Integrations.AutoUpdateEngines = autoUpdate
				})
			}
			s.host.InvalidateAllWindows()
		})
		return nil
	})
}

// --- Remote Device View for Devices ---

// RenderRemoteNodeSharedDesktopSubpage renders remote host screen-sharing permissions
// and unlock controls for a non-ingress peer node.
func (s *Controller) RenderRemoteNodeSharedDesktopSubpage(c *ui.Context, p kit.Palette, card ui.Color, serverID string) {
	tx := s.host.Tx(c)
	rhText := func(key string) string {
		return locales.Catalog.Format(s.host.EffectiveLocale(c), "remoteHost"+key, nil)
	}

	st := s.RemoteDeviceSettings(serverID)
	gw := s.host.GWMgr()
	var connected bool
	if gw != nil {
		conn, _ := gw.RemoteConnSnapshot(serverID)
		connected = conn.Connected
	}
	if connected {
		s.RefreshRemoteDeviceHostStatusAsync(serverID, false)
	}
	disabled := !connected || st.FormState.Busy
	devLabel := s.SettingsTargetLabel(tx, serverID)
	// Auto-unlock and the approvals the footnote explains exist on a Mac only.
	isWindowsHost := strings.EqualFold(strings.TrimSpace(st.RemoteHost.Platform), "windows")

	kit.SettingsHeading(c, p, tx.SettingsRemoteSharingHeading(devLabel), true)
	kit.SettingsCard(c, card, func() {
		permRow := func(perm string, state kongproto.RemoteHostPermissionState) {
			title := rhText("ScreenRecording")
			if perm == string(kongproto.RemoteHostPermissionAccessibility) {
				title = rhText("Accessibility")
			}
			detail := rhText("NotGranted")
			switch state {
			case kongproto.RemoteHostPermissionGranted:
				detail = rhText("Granted")
			case kongproto.RemoteHostPermissionDenied:
				detail = rhText("Denied")
			case kongproto.RemoteHostPermissionUnsupported:
				detail = rhText("Unsupported")
			}
			kit.SettingsRow(c, p, title, detail, func() {
				if state != kongproto.RemoteHostPermissionGranted {
					ui.Text(c, tx.SettingsTargetLocalMacOnly(devLabel)).FontSize(kit.FontLabel).TextColor(p.Muted)
				}
			})
		}
		permRow(string(kongproto.RemoteHostPermissionScreenRecording), st.RemoteHost.ScreenRecording)
		kit.SettingsRule(c, p)
		permRow(string(kongproto.RemoteHostPermissionAccessibility), st.RemoteHost.Accessibility)
		kit.SettingsRule(c, p)
		shareDetail := rhText("NotSharing")
		if st.RemoteHost.ActiveSessions > 0 {
			shareDetail = rhText("Sharing")
		}
		kit.SettingsRow(c, p, rhText("Sharing"), shareDetail, func() {
			kit.SettingsDangerButton(c, "remote-rh-stop-all-"+serverID, p, rhText("StopSharing")).
				Disabled(disabled || st.RemoteHostBusy || st.RemoteHost.ActiveSessions == 0).
				OnClick(func() { s.RemoteServerStopAllSharing(serverID) })
		})
		kit.SettingsRule(c, p)
		keepAwake := st.RemoteHost.KeepAwake
		kit.SettingsRow(c, p, rhText("KeepAwake"), rhText("KeepAwakeDetail"), func() {
			kit.SettingsSwitchKeyed(c.Key("remote-rh-keep-awake-"+serverID), &keepAwake).
				Label(rhText("KeepAwake")).
				Disabled(disabled || st.RemoteHostBusy).
				OnChange(func() {
					v := keepAwake
					s.RemoteServerConfigureUnlock(serverID, kongproto.RemoteHostUnlockConfig{KeepAwake: &v})
				})
		})
		kit.SettingsRule(c, p)
		if !isWindowsHost {
			autoUnlock := st.RemoteHost.AutoUnlockEnabled
			autoUnlockDetail := rhText("AutoUnlockDetail")
			if st.RemoteHost.AutoUnlockPasswordSet {
				if st.RemoteHost.AutoUnlockEnabled {
					autoUnlockDetail = rhText("AutoUnlockReady")
				}
			} else {
				autoUnlockDetail = tx.SettingsTargetLocalMacOnly(devLabel)
			}
			kit.SettingsRow(c, p, rhText("AutoUnlock"), autoUnlockDetail, func() {
				kit.SettingsSwitchKeyed(c.Key("remote-rh-auto-unlock-"+serverID), &autoUnlock).
					Label(rhText("AutoUnlock")).
					Disabled(disabled || st.RemoteHostBusy || !st.RemoteHost.AutoUnlockPasswordSet).
					OnChange(func() {
						v := autoUnlock
						s.RemoteServerConfigureUnlock(serverID, kongproto.RemoteHostUnlockConfig{AutoUnlockEnabled: &v})
					})
			})
			kit.SettingsRule(c, p)
		}
		autoLock := st.RemoteHost.AutoLockOnDisconnect
		kit.SettingsRow(c, p, rhText("AutoLockOnDisconnect"), rhText("AutoLockOnDisconnectDetail"), func() {
			kit.SettingsSwitchKeyed(c.Key("remote-rh-auto-lock-"+serverID), &autoLock).
				Label(rhText("AutoLockOnDisconnect")).
				Disabled(disabled || st.RemoteHostBusy).
				OnChange(func() {
					v := autoLock
					s.RemoteServerConfigureUnlock(serverID, kongproto.RemoteHostUnlockConfig{AutoLockOnDisconnect: &v})
				})
		})
		if st.SrvConn.RemoteHostErr != "" {
			kit.SettingsRule(c, p)
			kit.ServerErrorRow(c, "remote-rh-err-"+serverID, p, tx, st.SrvConn.RemoteHostErr, func() {
				st.SrvConn.RemoteHostErr = ""
				s.host.InvalidateAllWindows()
			})
		}
	})
	if !isWindowsHost {
		kit.SettingsFootnote(c, p, tx.SettingsTargetLocalMacOnlyHint())
	}
}
