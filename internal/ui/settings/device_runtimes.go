package settings

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
			var reqBusy, loading, loaded bool
			if rt.CodexBin != nil {
				loaded = rt.CodexBin.BinaryLoaded
				reqBusy = rt.CodexBin.BinaryReqBusy
				loading = rt.CodexBin.BinaryLoading
			}
			return CLIRuntimeBinarySnapshot{
				State:   s.CurrentCodexBinaryState(),
				ReqBusy: reqBusy,
				Loading: loading,
				Loaded:  loaded,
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
				Loaded:  r.CodexAgyBins.CodexBinaryLoaded,
			}
		}
	case agentproto.EngineAntigravity:
		if sid == kit.LocalServerID {
			var reqBusy, loading, loaded bool
			if rt.AgyBin != nil {
				loaded = rt.AgyBin.AgyBinaryLoaded
				reqBusy = rt.AgyBin.AgyBinaryReqBusy
				loading = rt.AgyBin.AgyBinaryLoading
			}
			return CLIRuntimeBinarySnapshot{
				State:   s.CurrentAntigravityBinaryState(),
				ReqBusy: reqBusy,
				Loading: loading,
				Loaded:  loaded,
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
				Loaded:  r.CodexAgyBins.AgyBinaryLoaded,
			}
		}
	default:
		if sid == kit.LocalServerID {
			var st agentproto.ProviderBinaryState
			var reqBusy, loading, loaded bool
			if gw != nil {
				gw.EnsureExtCLIMaps()
				st = gw.CurrentExternalCLIBinaryState(driver)
			}
			if rt.ExtBin != nil {
				reqBusy = rt.ExtBin.ExtBinaryReqBusy[driver]
				if loaded = rt.ExtBin.ExtBinaryLoaded[driver]; loaded {
					st = rt.ExtBin.ExtBinaries[driver]
				}
			}
			if rt.AgyBin != nil {
				loading = rt.AgyBin.ExtBinaryLoading
			}
			return CLIRuntimeBinarySnapshot{
				State:   st,
				ReqBusy: reqBusy,
				Loading: loading,
				Loaded:  loaded,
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
				Loaded:  r.ExtKongBins.ExtCLILoaded,
			}
		}
	}
	return CLIRuntimeBinarySnapshot{
		State: agentproto.ProviderBinaryState{Driver: driver, Phase: agentproto.BinaryPhaseIdle},
	}
}

func (s *Controller) cliRuntimeUpdatePolicyForServer(serverID string) (string, float64) {
	sid := kit.NormalizeServerID(serverID)
	if sid != kit.LocalServerID {
		if nc, ok := s.host.NodeConfigFor(sid); ok {
			return nc.Integrations.RuntimeUpdatePolicy, nc.Integrations.RuntimeCheckIntervalHours
		}
	}
	integ := s.host.Prefs().Integrations
	return integ.RuntimeUpdatePolicy, integ.RuntimeCheckIntervalHours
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

// ConfigureRuntimeUpdatePolicyForTargets changes the one update setting of each
// computer the settings page edits. Each computer applies it to all its agents.
func (s *Controller) ConfigureRuntimeUpdatePolicyForTargets(policy string, intervalHours float64) {
	for _, sid := range s.SettingsMutationServerIDs() {
		if sid == kit.LocalServerID {
			prefDoc := s.host.Prefs()
			prefDoc.Integrations.RuntimeUpdatePolicy = policy
			prefDoc.Integrations.RuntimeCheckIntervalHours = intervalHours
			prefDoc.Integrations.Normalize()
			s.host.PreferencesChanged()
			s.SyncLocalIntegrationsNodeConfig()
			continue
		}
		s.setRemoteUpdatePolicy(sid, policy, intervalHours)
	}
}

func (s *Controller) setRemoteUpdatePolicy(serverID, policy string, intervalHours float64) {
	s.host.MutateNodeConfigAsync(serverID, func(nc *kongproto.NodeConfig) {
		nc.Integrations.RuntimeUpdatePolicy = policy
		nc.Integrations.RuntimeCheckIntervalHours = intervalHours
	})
}

// ResetRemoteRuntimePolicies puts another computer's agent CLIs back to the
// defaults: found automatically, stable channel, updated automatically.
func (s *Controller) ResetRemoteRuntimePolicies(serverID string) {
	sid := kit.NormalizeServerID(serverID)
	gw := s.host.GWMgr()
	if sid == kit.LocalServerID || gw == nil {
		return
	}
	s.setRemoteUpdatePolicy(sid, agentproto.BinaryUpdatePolicyAuto, agentproto.DefaultBinaryCheckIntervalHours)
	s.FanOutDeviceMutationTimeout([]string{sid}, 20*time.Second, func(ctx context.Context, sid string) error {
		cfg := agentproto.ProviderBinaryConfig{Mode: agentproto.BinaryModeAuto, Channel: agentproto.BinaryChannelStable}
		for _, eng := range []string{agentproto.EngineCodex, agentproto.EngineAntigravity} {
			var out agentproto.ProviderBinaryState
			err := gw.CallServerNode(ctx, sid, "provider.binary.configure", map[string]any{"driver": eng, "config": cfg}, &out)
			gw.RunServerMain(func() {
				if err != nil {
					s.host.QueueToast("error", err.Error(), "")
				} else if st := s.RemoteDeviceSettings(sid); st != nil && eng == agentproto.EngineCodex {
					s.ApplyRemoteCodexBinaryState(sid, st, out)
				} else if st != nil {
					s.ApplyRemoteAntigravityBinaryState(sid, st, out)
				}
				s.host.InvalidateAllWindows()
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// RenderRemoteNodeSharedDesktopSubpage shows how another computer shares its
// screen, and changes what can be changed from here.
func (s *Controller) RenderRemoteNodeSharedDesktopSubpage(p kit.Palette, card style.Color, serverID string) {
	tx, locale := s.host.Tx(), s.host.EffectiveLocale()
	text := func(key string) string { return locales.Catalog.Format(locale, "remoteHost"+key, nil) }
	device := func() *RemoteDeviceSettingsState { return s.RemoteDeviceSettings(serverID) }
	shares := live.Memo(func() kongproto.RemoteHostStatus { return device().RemoteHost })
	connected := live.Of(func() bool {
		gw := s.host.GWMgr()
		if gw == nil {
			return false
		}
		conn, _ := gw.RemoteConnSnapshot(serverID)
		return conn.Connected
	})
	live.Ask(connected, func(bool) { s.RefreshRemoteDeviceHostStatusAsync(serverID, false) })
	off := live.Of(func() bool { return !connected() || device().FormState.Busy || device().RemoteHostBusy })
	// Unlocking by itself and the approvals the footnote explains exist on a Mac only.
	mac := live.Of(func() bool { return !strings.EqualFold(strings.TrimSpace(device().RemoteHost.Platform), "windows") })
	onlyThere := live.Of(func() string { return tx.SettingsTargetLocalMacOnly(s.SettingsTargetLabel(tx, serverID)) })

	permission := func(title string, state func(kongproto.RemoteHostStatus) kongproto.RemoteHostPermissionState) {
		at := func() kongproto.RemoteHostPermissionState { return state(shares()) }
		kit.SettingsRow(p, title, func() string {
			switch at() {
			case kongproto.RemoteHostPermissionGranted:
				return text("Granted")
			case kongproto.RemoteHostPermissionDenied:
				return text("Denied")
			case kongproto.RemoteHostPermissionUnsupported:
				return text("Unsupported")
			}
			return text("NotGranted")
		}, func() {
			ui.Show(func() bool { return at() != kongproto.RemoteHostPermissionGranted }, func() {
				ui.Text(onlyThere).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
			})
		})
	}
	unlock := func(key, title string, detail func() string, on func(kongproto.RemoteHostStatus) bool, change func(on *bool) kongproto.RemoteHostUnlockConfig) ui.Element {
		var control ui.Element
		kit.SettingsRow(p, text(title), detail, func() {
			control = toggle("remote-rh-"+key+"-"+serverID, text(title), func() bool { return on(device().RemoteHost) }, func(to bool) {
				s.RemoteServerConfigureUnlock(serverID, change(&to))
			}).Disabled(off)
		})
		return control
	}

	ui.DynamicOn(live.Of(func() string { return s.SettingsTargetLabel(tx, serverID) }), func(name string) {
		kit.SettingsHeading(p, tx.SettingsRemoteSharingHeading(name), true)
	})
	kit.SettingsCard(card, func() {
		permission(text("ScreenRecording"), func(st kongproto.RemoteHostStatus) kongproto.RemoteHostPermissionState { return st.ScreenRecording })
		kit.SettingsRule(p)
		permission(text("Accessibility"), func(st kongproto.RemoteHostStatus) kongproto.RemoteHostPermissionState { return st.Accessibility })
		kit.SettingsRule(p)
		kit.SettingsRow(p, text("Sharing"), func() string {
			if shares().ActiveSessions > 0 {
				return text("Sharing")
			}
			return text("NotSharing")
		}, func() {
			kit.SettingsDangerButton("remote-rh-stop-all-"+serverID, p, text("StopSharing")).
				Disabled(func() bool { return off() || shares().ActiveSessions == 0 }).
				OnClick(func() { s.RemoteServerStopAllSharing(serverID) })
		})
		kit.SettingsRule(p)
		unlock("keep-awake", "KeepAwake", func() string { return text("KeepAwakeDetail") },
			func(st kongproto.RemoteHostStatus) bool { return st.KeepAwake },
			func(on *bool) kongproto.RemoteHostUnlockConfig {
				return kongproto.RemoteHostUnlockConfig{KeepAwake: on}
			})
		kit.SettingsRule(p)
		ui.Show(mac, func() {
			unlock("auto-unlock", "AutoUnlock", func() string {
				switch st := shares(); {
				case !st.AutoUnlockPasswordSet:
					return onlyThere()
				case st.AutoUnlockEnabled:
					return text("AutoUnlockReady")
				}
				return text("AutoUnlockDetail")
			}, func(st kongproto.RemoteHostStatus) bool { return st.AutoUnlockEnabled },
				func(on *bool) kongproto.RemoteHostUnlockConfig {
					return kongproto.RemoteHostUnlockConfig{AutoUnlockEnabled: on}
				}).
				Disabled(func() bool { return off() || !shares().AutoUnlockPasswordSet })
			kit.SettingsRule(p)
		})
		unlock("auto-lock", "AutoLockOnDisconnect", func() string { return text("AutoLockOnDisconnectDetail") },
			func(st kongproto.RemoteHostStatus) bool { return st.AutoLockOnDisconnect },
			func(on *bool) kongproto.RemoteHostUnlockConfig {
				return kongproto.RemoteHostUnlockConfig{AutoLockOnDisconnect: on}
			})
		live.From(func() string { return device().SrvConn.RemoteHostErr }, func(problem string) {
			if problem == "" {
				return
			}
			kit.SettingsRule(p)
			kit.ServerErrorRow("remote-rh-err-"+serverID, p, tx, problem, func() { device().SrvConn.RemoteHostErr = "" })
		})
	})
	ui.Show(mac, func() { kit.SettingsFootnote(p, tx.SettingsTargetLocalMacOnlyHint()) })
}
