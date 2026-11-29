package devices

import (
	"context"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// EnsureRemoteHostStatus refreshes local macOS remote desktop host status when needed.
func (d *Controller) EnsureRemoteHostStatus(force bool) {
	if !d.host.TargetSupportsRemoteDesktop(localServerID) {
		return
	}
	st := &d.RemoteHost
	if st.Loading || (st.Loaded && !force) {
		return
	}
	if !d.host.HasControlBackendFor(localServerID) {
		return
	}
	st.Loading = true
	gen := d.host.LocalServerSnapshot().Gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		var status kongproto.RemoteHostStatus
		_, err := d.host.CallServerNode(ctx, localServerID, "remotehost.status", map[string]any{}, &status)
		apply := func() {
			st.Loading = false
			if d.host.LocalServerSnapshot().Gen != gen {
				return
			}
			if err != nil {
				st.LastErr = err.Error()
			} else {
				st.LastErr = ""
				st.Status = status
				st.Loaded = true
			}
			d.host.InvalidateAllWindows()
		}
		if d.host.RuntimeReady() {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

// RemoteHostPermissionAction requests, guides, or opens settings for a host TCC permission.
func (d *Controller) RemoteHostPermissionAction(perm, mode string) {
	st := &d.RemoteHost
	if st.BusyPerm != "" || !d.host.HasControlBackendFor(localServerID) {
		return
	}
	st.BusyPerm = perm + ":" + mode
	st.LastErr = ""
	gen := d.host.LocalServerSnapshot().Gen
	d.host.InvalidateAllWindows()
	method := "remotehost.request"
	switch mode {
	case "guide":
		method = "remotehost.guide"
	case "settings":
		method = "remotehost.open_settings"
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, err := d.host.CallServerNode(ctx, localServerID, method, map[string]any{"permission": perm}, nil)
		apply := func() {
			if d.host.LocalServerSnapshot().Gen != gen {
				return
			}
			st.BusyPerm = ""
			if err != nil {
				st.LastErr = err.Error()
			}
			d.EnsureRemoteHostStatus(true)
			d.host.InvalidateAllWindows()
		}
		if d.host.RuntimeReady() {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

// RemoteHostStopAll stops all active remote desktop streams and control leases.
func (d *Controller) RemoteHostStopAll() {
	if !d.host.HasControlBackendFor(localServerID) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		_, err := d.host.CallServerNode(ctx, localServerID, "remotehost.stop_all", map[string]any{}, nil)
		d.host.RunHubUIUpdate(func() {
			if err != nil {
				d.RemoteHost.LastErr = err.Error()
			}
			d.EnsureRemoteHostStatus(true)
			d.host.InvalidateAllWindows()
		})
	}()
}

// RemoteHostConfigureUnlock applies keep-awake, auto-unlock, and auto-lock settings.
func (d *Controller) RemoteHostConfigureUnlock(cfg kongproto.RemoteHostUnlockConfig, clearDraft bool) {
	st := &d.RemoteHost
	if st.UnlockBusy || !d.host.HasControlBackendFor(localServerID) {
		return
	}
	st.UnlockBusy = true
	st.LastErr = ""
	gen := d.host.LocalServerSnapshot().Gen
	d.host.InvalidateAllWindows()
	go func() {
		timeout := 10 * time.Second
		if cfg.Password != nil && *cfg.Password != "" {
			timeout = 2 * time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var status kongproto.RemoteHostStatus
		_, err := d.host.CallServerNode(ctx, localServerID, "remotehost.unlock.configure", cfg, &status)
		apply := func() {
			if d.host.LocalServerSnapshot().Gen != gen {
				return
			}
			st.UnlockBusy = false
			if err != nil {
				st.LastErr = err.Error()
			} else {
				st.Status = status
				st.Loaded = true
				if clearDraft {
					st.UnlockPassDraft = ""
					st.UnlockEditing = false
				}
			}
			d.host.InvalidateAllWindows()
		}
		if d.host.RuntimeReady() {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

// RemoteHostOpenScreenSharingSettings opens macOS Screen Sharing System Settings.
func (d *Controller) RemoteHostOpenScreenSharingSettings() {
	if !d.host.HasControlBackendFor(localServerID) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = d.host.CallServerNode(ctx, localServerID, "remotehost.screen_sharing.open", map[string]any{}, nil)
	}()
}

// RemoteHostSetDevicePermissions updates screen view and desktop control flags for a paired client.
func (d *Controller) RemoteHostSetDevicePermissions(clientID string, view, control bool) {
	if !d.host.HasControlBackendFor(localServerID) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		_, err := d.host.CallServerNode(ctx, localServerID, "remotehost.device.set_permissions", map[string]any{
			"client_id":            clientID,
			"host_screen_view":     view,
			"host_desktop_control": control,
		}, nil)
		if err == nil {
			d.host.RefreshIngressPairedClientsAsync()
		}
	}()
}

// RenderRemoteHostSettingsSection renders host screen-sharing permission and unlock settings.
func (d *Controller) RenderRemoteHostSettingsSection(c *ui.Context, p kit.Palette, card ui.Color, firstArg ...bool) {
	if !d.host.TargetSupportsRemoteDesktop(localServerID) {
		return
	}
	d.EnsureRemoteHostStatus(false)
	text := func(key string) string {
		return locales.Catalog.Format(d.host.EffectiveLocale(c), "remoteHost"+key, nil)
	}
	tx := d.host.Tx(c)
	isLocalShell := d.host.CanOpenInLocalHostShell(localServerID)
	s := d.host.LocalServerSnapshot()
	st := &d.RemoteHost
	platform := strings.TrimSpace(st.Status.Platform)
	if platform == "" && isLocalShell {
		platform = runtime.GOOS
	}
	isWindowsHost := strings.EqualFold(platform, "windows")
	disabled := !d.host.HasControlBackendFor(localServerID) || s.Ops.Busy || s.Ops.Stopping
	permDisabled := disabled || st.BusyPerm != ""

	first := false
	if len(firstArg) > 0 {
		first = firstArg[0]
	}
	kit.SettingsHeading(c, p, text("HostHeading"), first)
	kit.SettingsCard(c, card, func() {
		row := func(perm string, state kongproto.RemoteHostPermissionState) {
			title := text("ScreenRecording")
			if perm == string(kongproto.RemoteHostPermissionAccessibility) {
				title = text("Accessibility")
			}
			detail := text("NotGranted")
			switch state {
			case kongproto.RemoteHostPermissionGranted:
				detail = text("Granted")
			case kongproto.RemoteHostPermissionDenied:
				detail = text("Denied")
			case kongproto.RemoteHostPermissionUnsupported:
				detail = text("Unsupported")
			}
			kit.SettingsRow(c, p, title, detail, func() {
				if isWindowsHost && state == kongproto.RemoteHostPermissionGranted {
					return
				}
				if !isLocalShell {
					if state != kongproto.RemoteHostPermissionGranted {
						devLabel := kit.FirstNonEmptyString(d.host.IngressGatewayDisplayLabel(), d.host.LocalDeviceName())
						ui.Text(c, tx.SettingsTargetLocalMacOnly(devLabel)).FontSize(11.5).TextColor(p.Muted)
					}
					return
				}
				if state == kongproto.RemoteHostPermissionGranted {
					kit.SettingsButton(c, "remotehost-"+perm+"-settings", p, text("OpenSettings")).
						Disabled(permDisabled).
						OnClick(func() { d.RemoteHostPermissionAction(perm, "settings") })
					return
				}
				kit.SettingsPrimaryButton(c, "remotehost-"+perm+"-authorize", p, text("Authorize")).
					Disabled(permDisabled).
					OnClick(func() { d.RemoteHostPermissionAction(perm, "request") })
			})
		}
		row(string(kongproto.RemoteHostPermissionScreenRecording), st.Status.ScreenRecording)
		kit.SettingsRule(c, p)
		row(string(kongproto.RemoteHostPermissionAccessibility), st.Status.Accessibility)
		kit.SettingsRule(c, p)
		shareDetail := text("NotSharing")
		if st.Status.ActiveSessions > 0 {
			shareDetail = text("SharingActive")
		}
		if st.Status.NeedsRestart {
			shareDetail = text("NeedsRestart")
		}
		kit.SettingsRow(c, p, text("Sharing"), shareDetail, func() {
			kit.SettingsDangerButton(c, "remotehost-stop-all", p, text("StopSharing")).
				Disabled(disabled || st.Status.ActiveSessions == 0).
				OnClick(d.RemoteHostStopAll)
		})
		kit.SettingsRule(c, p)
		keepAwake := st.Status.KeepAwake
		unlockDisabled := disabled || st.UnlockBusy
		kit.SettingsRow(c, p, text("KeepAwake"), text("KeepAwakeDetail"), func() {
			kit.SettingsSwitchKeyed(c.Key("remotehost-keep-awake"), &keepAwake).
				Disabled(unlockDisabled).
				OnChange(func() {
					v := keepAwake
					d.RemoteHostConfigureUnlock(kongproto.RemoteHostUnlockConfig{KeepAwake: &v}, false)
				})
		})
		if !isWindowsHost {
			kit.SettingsRule(c, p)
			unlockReady := st.Status.ScreenSharingEnabled || st.Status.PreLoginInstalled
			autoUnlockDetail := text("AutoUnlockDetail")
			if st.Status.AutoUnlockEnabled && st.Status.AutoUnlockPasswordSet {
				if unlockReady {
					autoUnlockDetail = text("AutoUnlockReady")
				} else {
					autoUnlockDetail = text("AutoUnlockNeedSharing")
				}
			}
			kit.SettingsRow(c, p, text("AutoUnlock"), autoUnlockDetail, func() {
				if !st.Status.AutoUnlockEnabled {
					kit.SettingsPrimaryButton(c, "remotehost-auto-unlock-enable", p, text("AutoUnlockEnable")).
						Disabled(unlockDisabled).
						OnClick(func() {
							st.UnlockEditing = true
							st.UnlockPassDraft = ""
							d.host.InvalidateAllWindows()
						})
					return
				}
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if st.Status.AutoUnlockPasswordSet && !unlockReady {
						kit.SettingsButton(c, "remotehost-screen-sharing-open", p, text("EnableSharing")).
							Disabled(disabled).
							OnClick(d.RemoteHostOpenScreenSharingSettings)
					}
					kit.SettingsButton(c, "remotehost-unlock-password-edit", p, text("UnlockPasswordEdit")).
						Disabled(unlockDisabled).
						OnClick(func() {
							st.UnlockEditing = true
							st.UnlockPassDraft = ""
							d.host.InvalidateAllWindows()
						})
					kit.SettingsButton(c, "remotehost-auto-unlock-disable", p, text("AutoUnlockDisable")).
						Disabled(unlockDisabled).
						OnClick(func() {
							off := false
							st.UnlockEditing = false
							st.UnlockPassDraft = ""
							d.RemoteHostConfigureUnlock(kongproto.RemoteHostUnlockConfig{AutoUnlockEnabled: &off}, false)
						})
				})
			})
		}
		kit.SettingsRule(c, p)
		autoLock := st.Status.AutoLockOnDisconnect
		kit.SettingsRow(c, p, text("AutoLockOnDisconnect"), text("AutoLockOnDisconnectDetail"), func() {
			kit.SettingsSwitchKeyed(c.Key("remotehost-auto-lock-disconnect"), &autoLock).
				Disabled(unlockDisabled).
				OnChange(func() {
					v := autoLock
					d.RemoteHostConfigureUnlock(kongproto.RemoteHostUnlockConfig{AutoLockOnDisconnect: &v}, false)
				})
		})
		if st.LastErr != "" {
			kit.ServerErrorRow(c, "remotehost-error", p, d.host.Msg(), st.LastErr, func() {
				st.LastErr = ""
				d.host.InvalidateAllWindows()
			})
		}
	})
	d.remoteHostUnlockPasswordModal(c, p)
}

func (d *Controller) remoteHostUnlockPasswordModal(c *ui.Context, p kit.Palette) {
	st := &d.RemoteHost
	if !st.UnlockEditing {
		return
	}
	text := func(key string) string {
		return locales.Catalog.Format(d.host.EffectiveLocale(c), "remoteHost"+key, nil)
	}
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	s := d.host.LocalServerSnapshot()
	disabled := !s.Ops.Connected || s.Ops.Busy || s.Ops.Stopping || st.UnlockBusy
	closeModal := func() {
		st.UnlockEditing = false
		st.UnlockPassDraft = ""
		d.host.InvalidateAllWindows()
	}
	submit := func() {
		if disabled || st.UnlockPassDraft == "" {
			return
		}
		pw := st.UnlockPassDraft
		on := true
		d.RemoteHostConfigureUnlock(kongproto.RemoteHostUnlockConfig{
			AutoUnlockEnabled: &on,
			Password:          &pw,
		}, true)
	}

	ui.DialogBase(c.Key("remotehost-unlock-password-modal"), &st.UnlockEditing, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 400)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 12, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "remotehost-unlock-password-modal", Sheet: sheet, Open: &st.UnlockEditing, OnDismiss: closeModal, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := d.host.TouchControlSize(c, 30)
		title := text("AutoUnlockDialogTitle")
		submitLabel := text("AutoUnlockConfirm")
		if st.Status.AutoUnlockEnabled {
			title = text("UnlockPasswordEdit")
			submitLabel = text("UnlockPasswordSave")
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeModal)

			ui.Column(c).FillWidth().Gap(4).Shrink(0).Children(func() {
				ui.Text(c, title).FontSize(14.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, text("AutoUnlockDialogDesc")).FontSize(12).TextColor(p.Muted)
			})

			ui.Column(c).FillWidth().Gap(5).Shrink(0).Children(func() {
				ui.Text(c, text("UnlockPassword")).FontSize(12).FontWeight(500).TextColor(p.Text)
				kit.SettingsTextField(c, "remotehost-unlock-password", &st.UnlockPassDraft, text("UnlockPassword"), text("UnlockPasswordPlaceholder"), 0).
					FillWidth().Password().AutoFocus().
					OnSubmit(submit)
			})

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				if st.Status.AutoUnlockPasswordSet {
					kit.SettingsButton(c, "remotehost-unlock-password-clear", p, text("UnlockPasswordClear")).
						MinHeight(btnH).
						Disabled(disabled).
						OnClick(func() {
							off := false
							d.RemoteHostConfigureUnlock(kongproto.RemoteHostUnlockConfig{
								AutoUnlockEnabled: &off,
								ClearPassword:     true,
							}, true)
						})
				}
				ui.Spacer(c)
				kit.SettingsButton(c, "remotehost-unlock-password-cancel", p, text("UnlockPasswordCancel")).
					MinHeight(btnH).
					Disabled(st.UnlockBusy).
					OnClick(closeModal)
				kit.SettingsPrimaryButton(c, "remotehost-unlock-password-save", p, submitLabel).
					MinHeight(btnH).
					Disabled(disabled || st.UnlockPassDraft == "").
					OnClick(submit)
			})
		})
	})
}

// RenderRemoteHostDeviceControls renders per-device screen-view and desktop-control switches.
func (d *Controller) RenderRemoteHostDeviceControls(c *ui.Context, p kit.Palette, device kongproto.PairedClientSummary) {
	text := func(key string) string {
		return locales.Catalog.Format(d.host.EffectiveLocale(c), "remoteHost"+key, nil)
	}
	s := d.host.LocalServerSnapshot()
	disabled := !s.Ops.Connected || s.Ops.Busy || s.Ops.Stopping
	view := device.HostScreenView
	control := device.HostDesktopControl
	ui.Column(c).Gap(4).Shrink(0).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, text("AllowView")).FontSize(11.5).TextColor(p.Muted)
			kit.SettingsSwitchKeyed(c.Key("remotehost-view-"+device.ID), &view).
				Disabled(disabled).
				OnChange(func() {
					if !view {
						d.RemoteHostSetDevicePermissions(device.ID, false, false)
						return
					}
					d.RemoteHostSetDevicePermissions(device.ID, true, false)
				})
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, text("AllowControl")).FontSize(11.5).TextColor(p.Muted)
			kit.SettingsSwitchKeyed(c.Key("remotehost-control-"+device.ID), &control).
				Disabled(disabled).
				OnChange(func() {
					d.RemoteHostSetDevicePermissions(device.ID, device.HostScreenView || control, control)
				})
		})
	})
}
