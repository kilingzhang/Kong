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
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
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
		out.ClaudeAllowManage = strings.TrimSpace(cst.Config.ConfigDir) != "" ||
			len(cst.Config.Env) > 0 ||
			len(cst.Config.Instances) > 1
	}
	if ast, ok := s.host.AntigravityStatusForServer(sid); ok {
		if ast.Account.SignedIn {
			out.AgyHint = strings.TrimSpace(ast.Account.AccountLabel)
			if out.AgyHint == "" {
				out.AgyHint = tx.ServerSignedIn()
			}
		}
		out.AgyAllowManage = ast.AuthConfig.HasAPIKey || strings.TrimSpace(ast.AuthConfig.GCPProject) != ""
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

func (s *Controller) extensionCatalogSnapshot() ExtensionCatalogSnapshot {
	previewSID := s.SettingsPreviewServerID()
	var snap ExtensionCatalogSnapshot
	if previewSID == kit.LocalServerID {
		snap = s.host.LocalExtensionCatalogSnapshot()
		snap.PreviewSID = previewSID
	} else {
		snap = ExtensionCatalogSnapshot{PreviewSID: previewSID}
		if r := s.RemoteDeviceSettings(previewSID); r != nil {
			snap.Catalog = r.ExtCatalogState.ExtCatalog
			snap.Installed = r.ExtCatalogState.Extensions
			snap.BusyID = r.ExtCatalogState.ExtBusyID
			snap.BusyAction = r.ExtCatalogState.ExtBusyAction
			snap.ErrPluginID = r.ExtCatalogState.ExtErrID
			snap.ErrText = r.ExtCatalogState.ExtErrText
			snap.DoctorPluginID = r.ExtCatalogState.ExtDoctorPluginID
			snap.DoctorChecks = r.ExtCatalogState.ExtDoctorChecks
		}
	}
	if len(snap.Catalog) == 0 {
		snap.Catalog = kongrpc.BuiltInExtensionCatalog()
	}
	return snap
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
		_, err := gw.CallServerNode(ctx, sid, method, payload, &out)
		var refreshed agentproto.ProviderBinaryState
		var refreshedOK bool
		if err != nil {
			refCtx, refCancel := context.WithTimeout(context.Background(), 8*time.Second)
			if _, rErr := gw.CallServerNode(refCtx, sid, "provider.binary.status", map[string]any{"driver": driver}, &refreshed); rErr == nil && refreshed.Driver != "" {
				refreshedOK = true
			}
			refCancel()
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
		if _, err := gw.CallServerNode(ctx, sid, "provider.binary.configure", map[string]any{"driver": agentproto.EngineCodex, "config": snap.codex}, &cOut); err != nil {
			return reportErr(err)
		}
		var aOut agentproto.ProviderBinaryState
		_, agyErr := gw.CallServerNode(ctx, sid, "provider.binary.configure", map[string]any{"driver": agentproto.EngineAntigravity, "config": snap.agy}, &aOut)
		var extMap map[string]agentproto.ProviderBinaryState
		_, extErr := gw.CallServerNode(ctx, sid, "provider.binary.configure", map[string]any{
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

type nodeCallClient interface {
	Call(ctx context.Context, method string, params, out any) (uint64, error)
}

type gwNodeCaller struct {
	gw  *gateway.Manager
	sid string
}

func (c gwNodeCaller) Call(ctx context.Context, method string, params, out any) (uint64, error) {
	return c.gw.CallServerNode(ctx, c.sid, method, params, out)
}

func (s *Controller) runTargetExtensionAction(pluginID, action string, timeout time.Duration, method string, payload any) {
	sids := s.SettingsMutationServerIDs()
	if len(sids) == 1 && sids[0] == kit.LocalServerID {
		s.host.RunLocalExtensionAction(pluginID, action, timeout, method, payload)
		return
	}
	s.runTargetExtensionRPC(pluginID, action, timeout, func(ctx context.Context, cli nodeCallClient) (func(), error) {
		_, err := cli.Call(ctx, method, payload, nil)
		return nil, err
	})
}

func (s *Controller) runTargetExtensionDoctor(serverID, pluginID string) {
	targetSID := kit.NormalizeServerID(serverID)
	sids := s.SettingsMutationServerIDs()
	if len(sids) == 1 && sids[0] == kit.LocalServerID && targetSID == kit.LocalServerID {
		s.host.RunLocalExtensionDoctor(pluginID)
		return
	}
	s.runTargetExtensionRPC(pluginID, "doctor", 10*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
		var out kongrpc.PluginDoctorOutput
		_, err := cli.Call(ctx, "plugin.doctor", kongrpc.PluginDoctorInput{ID: pluginID}, &out)
		if err != nil {
			return nil, err
		}
		return func() {
			if targetSID == kit.LocalServerID {
				s.host.SetLocalExtensionDoctorResult(pluginID, out.Healthy, out.Checks)
			} else if r := s.RemoteDeviceSettings(targetSID); r != nil {
				r.ExtCatalogState.ExtDoctorPluginID = pluginID
				r.ExtCatalogState.ExtDoctorHealthy = out.Healthy
				r.ExtCatalogState.ExtDoctorChecks = out.Checks
			}
		}, nil
	})
}

func (s *Controller) runTargetExtensionRPC(pluginID, action string, timeout time.Duration, fn func(ctx context.Context, cli nodeCallClient) (func(), error)) {
	gw := s.host.GWMgr()
	if gw == nil {
		return
	}
	sids := s.SettingsMutationServerIDs()
	activeIDs := make([]string, 0, len(sids))
	for _, sid := range sids {
		if sid == kit.LocalServerID {
			activeIDs = append(activeIDs, sid)
			continue
		}
		if st := s.RemoteDeviceSettings(sid); st != nil {
			if st.ExtCatalogState.ExtBusyID != "" {
				continue
			}
			st.ExtCatalogState.ExtBusyID = pluginID
			st.ExtCatalogState.ExtBusyAction = action
			st.ExtCatalogState.ExtErrID = ""
			st.ExtCatalogState.ExtErrText = ""
			activeIDs = append(activeIDs, sid)
		}
	}
	if len(activeIDs) == 0 {
		return
	}
	s.host.InvalidateAllWindows()

	s.FanOutDeviceMutationTimeout(activeIDs, timeout, func(ctx context.Context, sid string) error {
		if sid == kit.LocalServerID {
			if !gw.HasControlBackendFor(kit.LocalServerID) {
				return fmt.Errorf("offline")
			}
			caller := gwNodeCaller{gw: gw, sid: kit.LocalServerID}
			applyUI, err := fn(ctx, caller)
			var snap kongrpc.PluginCatalogOutput
			_, _ = caller.Call(ctx, "plugin.catalog", nil, &snap)
			gw.RunServerMain(func() {
				if len(snap.Catalog) > 0 || len(snap.Extensions) > 0 {
					s.host.ApplyLocalExtensionSnapshot(snap.Extensions, snap.Catalog)
				}
				if err == nil && action != "doctor" {
					s.host.InvalidateAgentSkillsForServer(kit.LocalServerID)
				}
				if err == nil && applyUI != nil {
					applyUI()
				}
				s.host.InvalidateAllWindows()
			})
			return err
		}
		if !gw.HasControlBackendFor(sid) {
			gw.RunServerMain(func() {
				if st := s.RemoteDeviceSettings(sid); st != nil {
					st.ExtCatalogState.ExtBusyID = ""
					st.ExtCatalogState.ExtBusyAction = ""
					st.ExtCatalogState.ExtErrID = pluginID
					st.ExtCatalogState.ExtErrText = s.host.Msg().TrayServerDisconnected()
				}
				s.host.InvalidateAllWindows()
			})
			return fmt.Errorf("offline")
		}
		caller := gwNodeCaller{gw: gw, sid: sid}
		applyUI, err := fn(ctx, caller)
		var snap kongrpc.PluginCatalogOutput
		_, _ = caller.Call(ctx, "plugin.catalog", nil, &snap)
		gw.RunServerMain(func() {
			if st := s.RemoteDeviceSettings(sid); st != nil {
				st.ExtCatalogState.ExtBusyID = ""
				st.ExtCatalogState.ExtBusyAction = ""
				if len(snap.Catalog) > 0 || len(snap.Extensions) > 0 {
					var prevVersions map[string][2]string
					if st.ExtCatalogState.ExtLoaded {
						prevVersions = make(map[string][2]string, len(st.ExtCatalogState.Extensions))
						for _, ext := range st.ExtCatalogState.Extensions {
							if ext.Record.Enabled {
								prevVersions[ext.Record.ID] = [2]string{ext.Record.CurrentVersion, ext.RuntimeVersion}
							}
						}
					}
					st.ExtCatalogState.Extensions = snap.Extensions
					if len(snap.Catalog) > 0 {
						st.ExtCatalogState.ExtCatalog = snap.Catalog
					}
					st.ExtCatalogState.ExtLoaded = true
					for _, ext := range st.ExtCatalogState.Extensions {
						if !ext.Record.Enabled {
							continue
						}
						if prev, ok := prevVersions[ext.Record.ID]; ok &&
							(prev[0] != ext.Record.CurrentVersion || prev[1] != ext.RuntimeVersion) {
							s.host.ReloadExtensionPreviews(sid, ext.Record.ID)
						}
					}
					if st.ExtCatalogState.ExtDoctorPluginID != "" {
						stillInstalled := false
						for _, ext := range st.ExtCatalogState.Extensions {
							if ext.Record.ID == st.ExtCatalogState.ExtDoctorPluginID {
								stillInstalled = true
								break
							}
						}
						if !stillInstalled {
							st.ExtCatalogState.ExtDoctorPluginID = ""
							st.ExtCatalogState.ExtDoctorHealthy = false
							st.ExtCatalogState.ExtDoctorChecks = nil
						}
					}
				}
				if err == nil && action != "doctor" {
					s.host.InvalidateAgentSkillsForServer(sid)
				}
				if err == nil && applyUI != nil {
					applyUI()
				}
				if err != nil {
					st.ExtCatalogState.ExtErrID = pluginID
					st.ExtCatalogState.ExtErrText = err.Error()
				}
			}
			s.host.InvalidateAllWindows()
		})
		return err
	})
}

// --- Target Switcher UI Components ---

func settingsTargetDotColor(p kit.Palette, target SettingsDeviceTarget) ui.Color {
	switch {
	case target.Connected:
		return p.Success
	case target.Connecting:
		return p.Warning
	default:
		return p.Muted.Alpha(.48)
	}
}

func (s *Controller) RenderSettingsTargetHeaderPill(c *ui.Context, p kit.Palette, tx locales.Messages) {
	t := c.Theme()
	_, _, cardColor, _, selectedColor, _, _, popupColor := kit.SettingsSurfacesFor(t)
	targets := s.SettingsDeviceTargets(tx)
	if len(targets) == 0 {
		return
	}
	activeID := s.EffectiveSettingsTarget()
	active := targets[0]
	for _, tgt := range targets {
		if settingsDeviceIdentityMatches(tgt.ID, tgt.HostID, activeID) {
			active = tgt
			break
		}
	}

	pillBg := cardColor
	pillBorder := t.Text.Alpha(.10)
	pillH := float32(26)
	pillRadius := float32(7)
	pillMaxTextW := float32(150)
	if s.host.UsesTouchUI(c) {
		pillH = 32
		pillRadius = 16
		pillMaxTextW = 104
	}
	pill := ui.ButtonBase(c.Key("settings-header-target-pill")).
		Height(pillH).Padding(0, 8, 0, 9).Radius(pillRadius).Gap(6).Shrink(0).
		AlignItems(ui.Center).Background(pillBg).Border(1, pillBorder).
		Label(tx.SettingsTargetDeviceLabel() + ": " + active.Label)
	if len(targets) > 1 {
		if pill.Pressed() {
			pill.Background(p.Pressed)
		} else if kit.TouchHover(c, pill) {
			pill.Background(p.Hover)
		}
		pill.OnClick(func() {
			s.host.TouchHapticSelection(c)
			s.Scope.HeaderTargetMenuOpen = !s.Scope.HeaderTargetMenuOpen
			s.host.InvalidateAllWindows()
		})
	}
	pill.Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(settingsTargetDotColor(p, active)).Shrink(0)
		ui.Text(c, active.Label).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().MaxWidth(pillMaxTextW).Ellipsis("…")
		if len(targets) > 1 {
			kit.ChevronUpDown.StandardView(c, p.Muted).Shrink(0)
		}
	})

	s.renderSettingsHeaderTargetPopover(c, pill, settingsHeaderTargetPopoverArgs{
		P:             p,
		Tx:            tx,
		T:             t,
		SelectedColor: selectedColor,
		PopupColor:    popupColor,
		Targets:       targets,
		ActiveID:      activeID,
	})
}

type settingsHeaderTargetPopoverArgs struct {
	P             kit.Palette
	Tx            locales.Messages
	T             *ui.Theme
	SelectedColor ui.Color
	PopupColor    ui.Color
	Targets       []SettingsDeviceTarget
	ActiveID      string
}

func (s *Controller) renderSettingsHeaderTargetPopover(c *ui.Context, pill ui.Element, args settingsHeaderTargetPopoverArgs) {
	if len(args.Targets) <= 1 {
		s.Scope.HeaderTargetMenuOpen = false
		return
	}
	kit.PhonePopoverOrSheet(c, pill, kit.PhonePopoverSheetOpts{
		Key:              "settings-hdr-target-sheet",
		Open:             &s.Scope.HeaderTargetMenuOpen,
		Title:            args.Tx.SettingsTargetDeviceLabel(),
		SheetBg:          args.PopupColor,
		BorderCol:        args.T.Text.Alpha(.12),
		DragHeaderHeight: 56,
	}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.Label(args.Tx.SettingsTargetDeviceLabel()).Width(240).Padding(6).Radius(10).
				Background(args.PopupColor).Border(1, args.T.Text.Alpha(.12)).
				Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22)).
				AttachTo(pill, ui.AnchorBottomEnd, ui.AnchorTopEnd).AttachEdgeMargin(6)
		} else {
			ui.Text(c, args.Tx.SettingsTargetDeviceLabel()).FontSize(15).FontWeight(600).
				TextColor(args.P.Text).Padding(2, 4, 6, 4).SingleLine()
		}
		rowH := s.host.TouchControlSize(c, 34)
		rowPadY := float32(6)
		rowFont := float32(12.5)
		if sheet {
			rowH = max(rowH, 46)
			rowPadY = 8
			rowFont = 14
		}
		renderRows := func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for _, tgt := range args.Targets {
					item := tgt
					isSel := settingsDeviceIdentityMatches(item.ID, item.HostID, args.ActiveID)
					row := ui.ButtonBase(c.Key("settings-hdr-target-opt-"+item.ID)).
						FillWidth().MinHeight(rowH).Padding(rowPadY, 10).Radius(8).Gap(8).
						AlignItems(ui.Center).Justify(ui.Start).Label(item.Label).AccessSelected(isSel)
					if isSel {
						row.Background(args.SelectedColor)
					} else if row.Pressed() {
						row.Background(args.P.Pressed)
					} else if kit.TouchHover(c, row) {
						row.Background(args.P.Hover)
					}
					row.Children(func() {
						ui.Box(c).Size(7, 7).Radius(3.5).Background(settingsTargetDotColor(args.P, item)).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							lbl := ui.Text(c, item.Label).FontSize(rowFont).TextColor(args.P.Text).SingleLine().Ellipsis("…")
							if isSel {
								lbl.FontWeight(600)
							}
							if item.Subtitle != "" {
								ui.Text(c, item.Subtitle).FontSize(11).TextColor(args.P.Muted).SingleLine().Ellipsis("…")
							}
						})
						if isSel {
							kit.CopiedIcon.StandardView(c, args.P.Accent).Shrink(0)
						}
					})
					row.OnClick(func() {
						s.host.TouchHapticSelection(c)
						s.Scope.HeaderTargetMenuOpen = false
						s.SelectSettingsTargetDevice(item.ID)
					})
				}
			})
		}
		if sheet {
			ui.Scroll(c.Key("settings-hdr-target-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(2, 0, 8, 0).Children(renderRows)
			})
			return
		}
		renderRows()
	})
}

func (s *Controller) RenderSettingsTargetBanner(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages) {
	gw := s.host.GWMgr()
	if gw == nil {
		return
	}
	catID := ""
	if s.Nav.Selected >= 0 && s.Nav.Selected < len(Categories) {
		catID = Categories[s.Nav.Selected].ID
	}
	if !IsNodeScopedPage(catID, s.Nav.Subpage) {
		return
	}
	target := s.EffectiveSettingsTarget()
	if target != kit.LocalServerID {
		conn, ok := gw.RemoteConnSnapshot(target)
		if !ok || !conn.Connected {
			devName := gw.ServerLabel(target)
			disableMotion := c.Preferences().ReduceMotion
			renderRetry := func() {
				kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
					Palette: p, Key: "settings-remote-banner-retry", Label: tx.RemoteRetry(),
					Variant: kit.NoticeActionWarningTint, DisableMotion: disableMotion,
					OnClick: func() { gw.RetryRemoteHostAsync(target) },
				})
			}
			var banner ui.Element
			stacked := kit.NoticeCompactStack(c, 0)
			if stacked {
				banner = ui.Column(c.Key("settings-remote-offline-banner")).FillWidth().Padding(8, 12).Margin(0, 0, 14, 0).Gap(6)
			} else {
				banner = ui.Row(c.Key("settings-remote-offline-banner")).FillWidth().MinHeight(kit.NoticeRowHeight(c)).Padding(6, 10, 6, 12).Margin(0, 0, 14, 0).Gap(8).AlignItems(ui.Center)
			}
			style := kit.ApplyNoticeSurface(banner, c, kit.NoticeSurfaceOpts{
				Palette: p, BaseBg: p.SurfaceRaised, Tone: kit.NoticeToneWarning, Radius: 13, Flat: true,
			})
			banner.Children(func() {
				if !stacked {
					kit.RenderPixelStateDot(c, 6, p.Warning, p.Warning.Mix(ui.Hex("#ffffff"), 0.30), false, disableMotion)
					ui.Text(c, tx.SettingsTargetOfflineBanner(devName)).FontSize(12).FontWeight(500).TextColor(style.Text).Grow(1).MinWidth(0)
					renderRetry()
					return
				}
				ui.Row(c).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
					kit.RenderPixelStateDot(c, 6, p.Warning, p.Warning.Mix(ui.Hex("#ffffff"), 0.30), false, disableMotion)
					ui.Text(c, tx.SettingsTargetOfflineBanner(devName)).FontSize(12).FontWeight(500).TextColor(style.Text).Grow(1).MinWidth(0)
				})
				ui.Row(c).FillWidth().MinWidth(0).Justify(ui.End).Children(renderRetry)
			})
		}
	}
}

// --- Remote Device View for Devices & Network ---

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
					ui.Text(c, tx.SettingsTargetLocalMacOnly(devLabel)).FontSize(11.5).TextColor(p.Muted)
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
				Disabled(disabled || st.ExtCatalogState.RemoteHostBusy || st.RemoteHost.ActiveSessions == 0).
				OnClick(func() { s.RemoteServerStopAllSharing(serverID) })
		})
		kit.SettingsRule(c, p)
		keepAwake := st.RemoteHost.KeepAwake
		kit.SettingsRow(c, p, rhText("KeepAwake"), rhText("KeepAwakeDetail"), func() {
			kit.SettingsSwitchKeyed(c.Key("remote-rh-keep-awake-"+serverID), &keepAwake).
				Label(rhText("KeepAwake")).
				Disabled(disabled || st.ExtCatalogState.RemoteHostBusy).
				OnChange(func() {
					v := keepAwake
					s.RemoteServerConfigureUnlock(serverID, kongproto.RemoteHostUnlockConfig{KeepAwake: &v})
				})
		})
		kit.SettingsRule(c, p)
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
				Disabled(disabled || st.ExtCatalogState.RemoteHostBusy || !st.RemoteHost.AutoUnlockPasswordSet).
				OnChange(func() {
					v := autoUnlock
					s.RemoteServerConfigureUnlock(serverID, kongproto.RemoteHostUnlockConfig{AutoUnlockEnabled: &v})
				})
		})
		kit.SettingsRule(c, p)
		autoLock := st.RemoteHost.AutoLockOnDisconnect
		kit.SettingsRow(c, p, rhText("AutoLockOnDisconnect"), rhText("AutoLockOnDisconnectDetail"), func() {
			kit.SettingsSwitchKeyed(c.Key("remote-rh-auto-lock-"+serverID), &autoLock).
				Label(rhText("AutoLockOnDisconnect")).
				Disabled(disabled || st.ExtCatalogState.RemoteHostBusy).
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
	kit.SettingsFootnote(c, p, tx.SettingsTargetLocalMacOnlyHint())
}
