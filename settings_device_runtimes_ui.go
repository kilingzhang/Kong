package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	extensionsui "kong/internal/ui/extensions"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/locales"
	"slices"
	"strings"
	"time"
)

func (a *app) runTargetBinaryRPC(driver, method string, payload any, timeout time.Duration) {
	runLocal := func() {
		switch driver {
		case agentproto.EngineCodex:
			a.runCodexBinaryRPC(method, payload, timeout)
		case agentproto.EngineAntigravity:
			a.runAntigravityBinaryRPC(method, payload, timeout)
		default:
			a.gwMgr().RunExternalCLIBinaryRPC(driver, method, payload, timeout)
		}
	}
	sids := a.settingsMutationServerIDs()
	if len(sids) == 1 && sids[0] == localServerID {
		runLocal()
		return
	}
	clearBusy := func(sid string) {
		if st := a.remoteDeviceSettings(sid); st != nil {
			switch driver {
			case agentproto.EngineCodex:
				st.codexAgyBins.codexBinaryBusy = false
			case agentproto.EngineAntigravity:
				st.codexAgyBins.agyBinaryBusy = false
			default:
				if st.extKongBins.extCLIBusy != nil {
					st.extKongBins.extCLIBusy[driver] = false
				}
			}
		}
	}
	gens := make(map[string]uint64, len(sids))
	// Mark busy on targeted remote devices
	for _, sid := range sids {
		if sid == localServerID {
			continue
		}
		gens[sid] = a.gwMgr().ServerGenFor(sid)
		if st := a.remoteDeviceSettings(sid); st != nil {
			switch driver {
			case agentproto.EngineCodex:
				st.codexAgyBins.codexBinaryBusy = true
			case agentproto.EngineAntigravity:
				st.codexAgyBins.agyBinaryBusy = true
			default:
				if st.extKongBins.extCLIBusy == nil {
					st.extKongBins.extCLIBusy = make(map[string]bool)
				}
				st.extKongBins.extCLIBusy[driver] = true
			}
		}
	}
	a.invalidateAllWindows()

	a.fanOutDeviceMutationTimeout(sids, timeout, func(ctx context.Context, sid string) error {
		if sid == localServerID {
			a.runOnCodexBinaryMain(runLocal)
			return nil
		}
		gen := gens[sid]
		if !a.gwMgr().HasControlBackendFor(sid) {
			a.runOnCodexBinaryMain(func() {
				clearBusy(sid)
				a.invalidateAllWindows()
			})
			return fmt.Errorf("offline")
		}
		var out agentproto.ProviderBinaryState
		_, err := a.gwMgr().CallServerNode(ctx, sid, method, payload, &out)
		var refreshed agentproto.ProviderBinaryState
		var refreshedOK bool
		if err != nil {
			refCtx, refCancel := context.WithTimeout(context.Background(), 8*time.Second)
			if _, rErr := a.gwMgr().CallServerNode(refCtx, sid, "provider.binary.status", map[string]any{"driver": driver}, &refreshed); rErr == nil && refreshed.Driver != "" {
				refreshedOK = true
			}
			refCancel()
		}
		a.runOnCodexBinaryMain(func() {
			clearBusy(sid)
			if a.gwMgr().ServerGenFor(sid) != gen {
				a.invalidateAllWindows()
				return
			}
			if st := a.remoteDeviceSettings(sid); st != nil {
				switch driver {
				case agentproto.EngineCodex:
					if err == nil {
						if agentchat.ShouldApplyBinaryRPCState(st.codexAgyBins.codexBinary, out) {
							a.applyRemoteCodexBinaryState(sid, st, out)
						}
					} else {
						next := st.codexAgyBins.codexBinary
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
						a.applyRemoteCodexBinaryState(sid, st, next)
					}
				case agentproto.EngineAntigravity:
					if err == nil {
						if agentchat.ShouldApplyBinaryRPCState(st.codexAgyBins.agyBinary, out) {
							a.applyRemoteAntigravityBinaryState(sid, st, out)
						}
					} else {
						next := st.codexAgyBins.agyBinary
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
						a.applyRemoteAntigravityBinaryState(sid, st, next)
					}
				default:
					if st.extKongBins.extCLIs == nil {
						st.extKongBins.extCLIs = make(map[string]agentproto.ProviderBinaryState)
					}
					cur := st.extKongBins.extCLIs[driver]
					if err == nil {
						if agentchat.ShouldApplyBinaryRPCState(cur, out) {
							st.extKongBins.extCLIs[driver] = out
							st.extKongBins.extCLILoaded = true
							a.mirrorRemoteExternalCLIBinary(sid, out)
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
						st.extKongBins.extCLIs[driver] = next
						st.extKongBins.extCLILoaded = true
						a.mirrorRemoteExternalCLIBinary(sid, next)
					}
				}
			}
			a.invalidateAllWindows()
		})
		return err
	})
}

func (a *app) configureRuntimeUpdatePolicyForTargets(policy string, intervalHours float64) {
	autoUpdate := policy == agentproto.BinaryUpdatePolicyAuto
	sids := a.settingsMutationServerIDs()
	if slices.Contains(sids, localServerID) {
		a.prefs.Integrations.RuntimeUpdatePolicy = policy
		a.prefs.Integrations.RuntimeCheckIntervalHours = intervalHours
		a.prefs.Integrations.AutoUpdateEngines = autoUpdate
		a.cliRuntimeUpdatePreferencesChanged()
	}
	remoteIDs := make([]string, 0, len(sids))
	for _, sid := range sids {
		if sid != localServerID {
			remoteIDs = append(remoteIDs, sid)
		}
	}
	if len(remoteIDs) == 0 {
		return
	}
	a.configureRemoteRuntimePolicies(remoteIDs, policy, intervalHours, false)
}

func (a *app) resetRemoteRuntimePolicies(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return
	}
	a.configureRemoteRuntimePolicies([]string{sid}, agentproto.BinaryUpdatePolicyCheck, agentproto.DefaultBinaryCheckIntervalHours, true)
}

func (a *app) configureRemoteRuntimePolicies(remoteIDs []string, policy string, intervalHours float64, resetBinaryMode bool) {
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
			if st := a.remoteDeviceSettings(sid); st != nil {
				if st.codexAgyBins.codexBinary.Config.Mode != "" {
					codexCfg.Mode = st.codexAgyBins.codexBinary.Config.Mode
					codexCfg.CustomBinaryPath = st.codexAgyBins.codexBinary.Config.CustomBinaryPath
					if st.codexAgyBins.codexBinary.Config.Channel != "" {
						codexCfg.Channel = st.codexAgyBins.codexBinary.Config.Channel
					}
				}
				if st.codexAgyBins.agyBinary.Config.Mode != "" {
					agyCfg.Mode = st.codexAgyBins.agyBinary.Config.Mode
					agyCfg.CustomBinaryPath = st.codexAgyBins.agyBinary.Config.CustomBinaryPath
					if st.codexAgyBins.agyBinary.Config.Channel != "" {
						agyCfg.Channel = st.codexAgyBins.agyBinary.Config.Channel
					}
				}
			}
		}
		snaps[sid] = binCfgSnapshot{codex: codexCfg, agy: agyCfg}
	}

	a.fanOutDeviceMutationTimeout(remoteIDs, 20*time.Second, func(ctx context.Context, sid string) error {
		if !a.gwMgr().HasControlBackendFor(sid) {
			return fmt.Errorf("offline")
		}
		snap := snaps[sid]
		var cOut agentproto.ProviderBinaryState
		if _, err := a.gwMgr().CallServerNode(ctx, sid, "provider.binary.configure", map[string]any{"driver": agentproto.EngineCodex, "config": snap.codex}, &cOut); err != nil {
			return err
		}
		var aOut agentproto.ProviderBinaryState
		_, _ = a.gwMgr().CallServerNode(ctx, sid, "provider.binary.configure", map[string]any{"driver": agentproto.EngineAntigravity, "config": snap.agy}, &aOut)
		var extMap map[string]agentproto.ProviderBinaryState
		_, _ = a.gwMgr().CallServerNode(ctx, sid, "provider.binary.configure", map[string]any{
			"driver":               "*",
			"update_policy":        policy,
			"check_interval_hours": intervalHours,
		}, &extMap)
		a.gwMgr().RunServerMain(func() {
			if r := a.remoteDeviceSettings(sid); r != nil {
				if cOut.Driver != "" {
					r.codexAgyBins.codexBinary = cOut
					r.codexAgyBins.codexBinaryLoaded = true
				}
				if aOut.Driver != "" {
					r.codexAgyBins.agyBinary = aOut
					r.codexAgyBins.agyBinaryLoaded = true
				}
				if len(extMap) > 0 {
					r.extKongBins.extCLIs = extMap
					r.extKongBins.extCLILoaded = true
					for _, b := range extMap {
						a.mirrorRemoteExternalCLIBinary(sid, b)
					}
				}
				if nc, ok := a.gwMgr().NodeConfigFor(sid); ok {
					nc.Integrations.RuntimeUpdatePolicy = policy
					nc.Integrations.RuntimeCheckIntervalHours = intervalHours
					nc.Integrations.AutoUpdateEngines = autoUpdate
					a.profileSync().PushNodeConfigAsync(sid, nc, nil, false, nil)
				}
			}
			a.invalidateAllWindows()
		})
		return nil
	})
}

type nodeCallClient = extensionsui.NodeCallClient

type appNodeCaller struct {
	a   *app
	sid string
}

func (c appNodeCaller) Call(ctx context.Context, method string, params, out any) (uint64, error) {
	return c.a.gwMgr().CallServerNode(ctx, c.sid, method, params, out)
}

func (a *app) runTargetExtensionRPC(pluginID, action string, timeout time.Duration, fn func(ctx context.Context, cli nodeCallClient) (func(), error)) {
	sids := a.settingsMutationServerIDs()
	if len(sids) == 1 && sids[0] == localServerID {
		a.subsystems.extUI.RunRPC(pluginID, action, timeout, fn)
		return
	}
	activeIDs := make([]string, 0, len(sids))
	for _, sid := range sids {
		if sid == localServerID {
			activeIDs = append(activeIDs, sid)
			continue
		}
		if st := a.remoteDeviceSettings(sid); st != nil {
			if st.extCatalogState.extBusyID != "" {
				continue
			}
			st.extCatalogState.extBusyID = pluginID
			st.extCatalogState.extBusyAction = action
			st.extCatalogState.extErrID = ""
			st.extCatalogState.extErrText = ""
			activeIDs = append(activeIDs, sid)
		}
	}
	if len(activeIDs) == 0 {
		return
	}
	a.invalidateAllWindows()

	a.fanOutDeviceMutationTimeout(activeIDs, timeout, func(ctx context.Context, sid string) error {
		if sid == localServerID {
			if !a.gwMgr().HasControlBackendFor(localServerID) {
				return fmt.Errorf("offline")
			}
			caller := appNodeCaller{a: a, sid: localServerID}
			applyUI, err := fn(ctx, caller)
			var snap kongrpc.PluginCatalogOutput
			_, _ = caller.Call(ctx, "plugin.catalog", nil, &snap)
			a.gwMgr().RunServerMain(func() {
				if len(snap.Catalog) > 0 || len(snap.Extensions) > 0 {
					a.subsystems.extUI.ApplySnapshot(snap.Extensions, snap.Catalog)
				}
				if err == nil && action != "doctor" {
					a.invalidateAgentSkillsForServer(localServerID)
				}
				if err == nil && applyUI != nil {
					applyUI()
				}
				a.invalidateAllWindows()
			})
			return err
		}
		if !a.gwMgr().HasControlBackendFor(sid) {
			a.gwMgr().RunServerMain(func() {
				if st := a.remoteDeviceSettings(sid); st != nil {
					st.extCatalogState.extBusyID = ""
					st.extCatalogState.extBusyAction = ""
					st.extCatalogState.extErrID = pluginID
					st.extCatalogState.extErrText = a.msg().TrayServerDisconnected()
				}
				a.invalidateAllWindows()
			})
			return fmt.Errorf("offline")
		}
		caller := appNodeCaller{a: a, sid: sid}
		applyUI, err := fn(ctx, caller)
		var snap kongrpc.PluginCatalogOutput
		_, _ = caller.Call(ctx, "plugin.catalog", nil, &snap)
		a.gwMgr().RunServerMain(func() {
			if st := a.remoteDeviceSettings(sid); st != nil {
				st.extCatalogState.extBusyID = ""
				st.extCatalogState.extBusyAction = ""
				if len(snap.Catalog) > 0 || len(snap.Extensions) > 0 {
					var prevVersions map[string][2]string
					if st.extCatalogState.extLoaded {
						prevVersions = make(map[string][2]string, len(st.extCatalogState.extensions))
						for _, ext := range st.extCatalogState.extensions {
							if ext.Record.Enabled {
								prevVersions[ext.Record.ID] = [2]string{ext.Record.CurrentVersion, ext.RuntimeVersion}
							}
						}
					}
					st.extCatalogState.extensions = snap.Extensions
					if len(snap.Catalog) > 0 {
						st.extCatalogState.extCatalog = snap.Catalog
					}
					st.extCatalogState.extLoaded = true
					for _, ext := range st.extCatalogState.extensions {
						if !ext.Record.Enabled {
							continue
						}
						if prev, ok := prevVersions[ext.Record.ID]; ok &&
							(prev[0] != ext.Record.CurrentVersion || prev[1] != ext.RuntimeVersion) {
							a.subsystems.extUI.ReloadPreviews(sid, ext.Record.ID)
						}
					}
					if st.extCatalogState.extDoctorPluginID != "" {
						stillInstalled := false
						for _, ext := range st.extCatalogState.extensions {
							if ext.Record.ID == st.extCatalogState.extDoctorPluginID {
								stillInstalled = true
								break
							}
						}
						if !stillInstalled {
							st.extCatalogState.extDoctorPluginID = ""
							st.extCatalogState.extDoctorHealthy = false
							st.extCatalogState.extDoctorChecks = nil
						}
					}
				}
				if err == nil && action != "doctor" {
					a.invalidateAgentSkillsForServer(sid)
				}
				if err == nil && applyUI != nil {
					applyUI()
				}
				if err != nil {
					st.extCatalogState.extErrID = pluginID
					st.extCatalogState.extErrText = err.Error()
				}
			}
			a.invalidateAllWindows()
		})
		return err
	})
}

// --- Target Switcher UI Components ---

func settingsTargetDotColor(p kit.Palette, target settingsDeviceTarget) ui.Color {
	switch {
	case target.Connected:
		return p.Success
	case target.Connecting:
		return p.Warning
	default:
		return p.Muted.Alpha(.48)
	}
}

func (a *app) renderSettingsTargetHeaderPill(c *ui.Context, p kit.Palette, tx locales.Messages) {
	t := c.Theme()
	_, _, cardColor, _, selectedColor, _, _, popupColor := kit.SettingsSurfacesFor(t)
	targets := a.settingsDeviceTargets(tx)
	if len(targets) == 0 {
		return
	}
	activeID := a.effectiveSettingsTarget()
	active := targets[0]
	for _, tgt := range targets {
		if tgt.ID == activeID {
			active = tgt
			break
		}
	}

	pillBg := cardColor
	pillBorder := t.Text.Alpha(.10)
	pillH := float32(26)
	pillRadius := float32(7)
	pillMaxTextW := float32(150)
	if a.useTouchUI(c) {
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
			a.touchHapticSelection(c)
			a.settings.Scope.HeaderTargetMenuOpen = !a.settings.Scope.HeaderTargetMenuOpen
			a.invalidateAllWindows()
		})
	}
	pill.Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(settingsTargetDotColor(p, active)).Shrink(0)
		ui.Text(c, active.Label).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().MaxWidth(pillMaxTextW).Ellipsis("…")
		if len(targets) > 1 {
			kit.ChevronUpDown.StandardView(c, p.Muted).Shrink(0)
		}
	})

	if a.settings.Scope.HeaderTargetMenuOpen && len(targets) > 1 {
		pop := ui.Popover(c, pill, &a.settings.Scope.HeaderTargetMenuOpen, func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for _, tgt := range targets {
					item := tgt
					isSel := item.ID == activeID
					row := ui.ButtonBase(c.Key("settings-hdr-target-opt-"+item.ID)).
						FillWidth().MinHeight(a.touchControlSize(c, 34)).Padding(6, 8).Radius(7).Gap(8).
						AlignItems(ui.Center).Justify(ui.Start).Label(item.Label).AccessSelected(isSel)
					if isSel {
						row.Background(selectedColor)
					} else if row.Pressed() {
						row.Background(p.Pressed)
					} else if kit.TouchHover(c, row) {
						row.Background(p.Hover)
					}
					row.Children(func() {
						ui.Box(c).Size(7, 7).Radius(3.5).Background(settingsTargetDotColor(p, item)).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							lbl := ui.Text(c, item.Label).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…")
							if isSel {
								lbl.FontWeight(600)
							}
							if item.Subtitle != "" {
								ui.Text(c, item.Subtitle).FontSize(10.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
							}
						})
						if isSel {
							kit.CopiedIcon.StandardView(c, p.Accent).Shrink(0)
						}
					})
					row.OnClick(func() {
						a.touchHapticSelection(c)
						a.settings.Scope.HeaderTargetMenuOpen = false
						a.selectSettingsTargetDevice(item.ID)
					})
				}
			})
		})
		pop.Label(tx.SettingsTargetDeviceLabel()).Width(240).Padding(6).Radius(10).
			Background(popupColor).Border(1, t.Text.Alpha(.12)).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22)).
			AttachTo(pill, ui.AnchorBottomEnd, ui.AnchorTopEnd).AttachEdgeMargin(6)
	}
}

func (a *app) renderSettingsTargetBanner(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages) {
	catID := ""
	if a.settings.Nav.Selected >= 0 && a.settings.Nav.Selected < len(settingsui.Categories) {
		catID = settingsui.Categories[a.settings.Nav.Selected].ID
	}
	nodeScoped := settingsui.IsNodeScopedPage(catID, a.settings.Nav.Subpage)
	if !nodeScoped {
		return
	}
	target := a.effectiveSettingsTarget()
	if target != localServerID {
		conn, ok := a.gwMgr().RemoteConnSnapshot(target)
		if !ok || !conn.Connected {
			devName := a.gwMgr().ServerLabel(target)
			ui.Row(c.Key("settings-remote-offline-banner")).FillWidth().Padding(10, 14).Margin(0, 0, 14, 0).
				Radius(10).Background(p.Warning.Alpha(.08)).Border(1, p.Warning.Alpha(.28)).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(7, 7).Radius(3.5).Background(p.Warning).Shrink(0)
				ui.Text(c, tx.SettingsTargetOfflineBanner(devName)).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(0)
				kit.SettingsButton(c, "settings-remote-banner-retry", p, tx.RemoteRetry()).
					OnClick(func() { a.gwMgr().RetryRemoteHostAsync(target) })
			})
		}
	}
}

// --- Remote Device View for Devices & Network ---

// renderRemoteNodeSharedDesktopSubpage renders remote host screen-sharing permissions
// and unlock controls for a non-ingress peer node.
func (a *app) renderRemoteNodeSharedDesktopSubpage(c *ui.Context, p kit.Palette, card ui.Color, serverID string) {
	tx := a.tx(c)
	rhText := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil) }

	st := a.remoteDeviceSettings(serverID)
	conn, _ := a.gwMgr().RemoteConnSnapshot(serverID)
	if conn.Connected {
		a.refreshRemoteDeviceHostStatusAsync(serverID, false)
	}
	disabled := !conn.Connected || st.formState.busy
	devLabel := a.gwMgr().ServerLabel(serverID)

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
		permRow(string(kongproto.RemoteHostPermissionScreenRecording), st.remoteHost.ScreenRecording)
		kit.SettingsRule(c, p)
		permRow(string(kongproto.RemoteHostPermissionAccessibility), st.remoteHost.Accessibility)
		kit.SettingsRule(c, p)
		shareDetail := rhText("NotSharing")
		if st.remoteHost.ActiveSessions > 0 {
			shareDetail = rhText("Sharing")
		}
		kit.SettingsRow(c, p, rhText("Sharing"), shareDetail, func() {
			kit.SettingsDangerButton(c, "remote-rh-stop-all-"+serverID, p, rhText("StopSharing")).
				Disabled(disabled || st.extCatalogState.remoteHostBusy || st.remoteHost.ActiveSessions == 0).
				OnClick(func() { a.remoteServerStopAllSharing(serverID) })
		})
		kit.SettingsRule(c, p)
		keepAwake := st.remoteHost.KeepAwake
		kit.SettingsRow(c, p, rhText("KeepAwake"), rhText("KeepAwakeDetail"), func() {
			kit.SettingsSwitchKeyed(c.Key("remote-rh-keep-awake-"+serverID), &keepAwake).
				Label(rhText("KeepAwake")).
				Disabled(disabled || st.extCatalogState.remoteHostBusy).
				OnChange(func() {
					v := keepAwake
					a.remoteServerConfigureUnlock(serverID, kongproto.RemoteHostUnlockConfig{KeepAwake: &v})
				})
		})
		kit.SettingsRule(c, p)
		autoUnlock := st.remoteHost.AutoUnlockEnabled
		autoUnlockDetail := rhText("AutoUnlockDetail")
		if st.remoteHost.AutoUnlockPasswordSet {
			if st.remoteHost.AutoUnlockEnabled {
				autoUnlockDetail = rhText("AutoUnlockReady")
			}
		} else {
			autoUnlockDetail = tx.SettingsTargetLocalMacOnly(devLabel)
		}
		kit.SettingsRow(c, p, rhText("AutoUnlock"), autoUnlockDetail, func() {
			kit.SettingsSwitchKeyed(c.Key("remote-rh-auto-unlock-"+serverID), &autoUnlock).
				Label(rhText("AutoUnlock")).
				Disabled(disabled || st.extCatalogState.remoteHostBusy || !st.remoteHost.AutoUnlockPasswordSet).
				OnChange(func() {
					v := autoUnlock
					a.remoteServerConfigureUnlock(serverID, kongproto.RemoteHostUnlockConfig{AutoUnlockEnabled: &v})
				})
		})
		kit.SettingsRule(c, p)
		autoLock := st.remoteHost.AutoLockOnDisconnect
		kit.SettingsRow(c, p, rhText("AutoLockOnDisconnect"), rhText("AutoLockOnDisconnectDetail"), func() {
			kit.SettingsSwitchKeyed(c.Key("remote-rh-auto-lock-"+serverID), &autoLock).
				Label(rhText("AutoLockOnDisconnect")).
				Disabled(disabled || st.extCatalogState.remoteHostBusy).
				OnChange(func() {
					v := autoLock
					a.remoteServerConfigureUnlock(serverID, kongproto.RemoteHostUnlockConfig{AutoLockOnDisconnect: &v})
				})
		})
		if st.srvConn.remoteHostErr != "" {
			kit.SettingsRule(c, p)
			kit.ServerErrorRow(c, "remote-rh-err-"+serverID, p, tx, st.srvConn.remoteHostErr, func() {
				st.srvConn.remoteHostErr = ""
				a.invalidateAllWindows()
			})
		}
	})
	kit.SettingsFootnote(c, p, tx.SettingsTargetLocalMacOnlyHint())
}
