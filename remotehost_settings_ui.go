package main

import (
	"context"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongd"
	"kong/locales"
)

type remoteHostUIState struct {
	loaded          bool
	loading         bool
	status          kongd.RemoteHostStatus
	lastErr         string
	busyPerm        string
	unlockBusy      bool
	unlockEditing   bool
	unlockPassDraft string
}

func (a *app) ensureRemoteHostStatus(force bool) {
	if !a.isDesktopPlatform() || runtime.GOOS != "darwin" {
		return
	}
	st := &a.remoteHost
	if st.loading || (st.loaded && !force) {
		return
	}
	client := a.server.client
	if !a.server.connected || client == nil {
		return
	}
	st.loading = true
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		var status kongd.RemoteHostStatus
		_, err := client.Call(ctx, "remotehost.status", map[string]any{}, &status)
		apply := func() {
			st.loading = false
			if a.server.gen != gen {
				return
			}
			if err != nil {
				st.lastErr = err.Error()
			} else {
				st.lastErr = ""
				st.status = status
				st.loaded = true
			}
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) remoteHostPermissionAction(perm string, mode string) {
	st := &a.remoteHost
	client := a.server.client
	if st.busyPerm != "" || !a.server.connected || client == nil {
		return
	}
	st.busyPerm = perm + ":" + mode
	st.lastErr = ""
	gen := a.server.gen
	a.invalidateAllWindows()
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
		_, err := client.Call(ctx, method, map[string]any{"permission": perm}, nil)
		apply := func() {
			if a.server.gen != gen {
				return
			}
			st.busyPerm = ""
			if err != nil {
				st.lastErr = err.Error()
			}
			a.ensureRemoteHostStatus(true)
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) remoteHostStopAll() {
	a.server.lastErrScope = serverErrScopeServer
	a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
		_, err := client.Call(ctx, "remotehost.stop_all", map[string]any{}, nil)
		mygo.RunOnMain(func() { a.ensureRemoteHostStatus(true) })
		return err
	})
}

func (a *app) remoteHostConfigureUnlock(cfg kongd.RemoteHostUnlockConfig, clearDraft bool) {
	st := &a.remoteHost
	client := a.server.client
	if st.unlockBusy || !a.server.connected || client == nil {
		return
	}
	st.unlockBusy = true
	st.lastErr = ""
	gen := a.server.gen
	a.invalidateAllWindows()
	go func() {
		timeout := 10 * time.Second
		if cfg.Password != nil && *cfg.Password != "" {
			// Saving the login password may also trigger one-time system setup.
			timeout = 2 * time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var status kongd.RemoteHostStatus
		_, err := client.Call(ctx, "remotehost.unlock.configure", cfg, &status)
		apply := func() {
			if a.server.gen != gen {
				return
			}
			st.unlockBusy = false
			if err != nil {
				st.lastErr = err.Error()
			} else {
				st.status = status
				st.loaded = true
				if clearDraft {
					st.unlockPassDraft = ""
					st.unlockEditing = false
				}
			}
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) remoteHostOpenScreenSharingSettings() {
	client := a.server.client
	if !a.server.connected || client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "remotehost.screen_sharing.open", map[string]any{}, nil)
	}()
}

func (a *app) remoteHostSetDevicePermissions(clientID string, view, control bool) {
	a.server.lastErrScope = serverErrScopeServer
	a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
		_, err := client.Call(ctx, "remotehost.device.set_permissions", map[string]any{
			"client_id":            clientID,
			"host_screen_view":     view,
			"host_desktop_control": control,
		}, nil)
		if err == nil {
			list, lerr := client.ListPairedClients(ctx)
			if lerr == nil {
				mygo.RunOnMain(func() {
					a.hub.mu.Lock()
					a.hub.pairedClients = list
					a.hub.mu.Unlock()
					a.invalidateAllWindows()
				})
			}
		}
		return err
	})
}

// remoteHostSettingsSection renders the passive host permission state and the
// local-only authorize/stop actions under Settings > Devices.
func (a *app) remoteHostSettingsSection(c *ui.Context, p uiPalette, card ui.Color) {
	if !a.isDesktopPlatform() || runtime.GOOS != "darwin" {
		return
	}
	a.ensureRemoteHostStatus(false)
	text := func(key string) string {
		return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil)
	}
	s := &a.server
	st := &a.remoteHost
	disabled := !s.connected || s.busy || s.stopping
	permDisabled := disabled || st.busyPerm != ""

	settingsHeading(c, p, text("HostHeading"))
	settingsCard(c, card, func() {
		row := func(perm string, state kongd.RemoteHostPermissionState) {
			title := text("ScreenRecording")
			if perm == string(kongd.RemoteHostPermissionAccessibility) {
				title = text("Accessibility")
			}
			detail := text("NotGranted")
			switch state {
			case kongd.RemoteHostPermissionGranted:
				detail = text("Granted")
			case kongd.RemoteHostPermissionDenied:
				detail = text("Denied")
			case kongd.RemoteHostPermissionUnsupported:
				detail = text("Unsupported")
			}
			settingsRow(c, p, title, detail, func() {
				if state == kongd.RemoteHostPermissionGranted {
					settingsButton(c, "remotehost-"+perm+"-settings", p, text("OpenSettings")).
						Disabled(permDisabled).
						OnClick(func() { a.remoteHostPermissionAction(perm, "settings") })
					return
				}
				// One entry: the server asks macOS when this identity was never
				// prompted and then shows the drag card while access is still
				// missing, so a separate guide button would only duplicate it.
				settingsPrimaryButton(c, "remotehost-"+perm+"-authorize", p, text("Authorize")).
					Disabled(permDisabled).
					OnClick(func() { a.remoteHostPermissionAction(perm, "request") })
			})
		}
		row(string(kongd.RemoteHostPermissionScreenRecording), st.status.ScreenRecording)
		settingsRule(c, p)
		row(string(kongd.RemoteHostPermissionAccessibility), st.status.Accessibility)
		settingsRule(c, p)
		shareDetail := text("NotSharing")
		if st.status.ActiveSessions > 0 {
			shareDetail = text("SharingActive")
		}
		if st.status.NeedsRestart {
			shareDetail = text("NeedsRestart")
		}
		settingsRow(c, p, text("Sharing"), shareDetail, func() {
			settingsDangerButton(c, "remotehost-stop-all", p, text("StopSharing")).
				Disabled(disabled || st.status.ActiveSessions == 0).
				OnClick(a.remoteHostStopAll)
		})
		settingsRule(c, p)
		keepAwake := st.status.KeepAwake
		unlockDisabled := disabled || st.unlockBusy
		settingsRow(c, p, text("KeepAwake"), text("KeepAwakeDetail"), func() {
			settingsSwitchKeyed(c.Key("remotehost-keep-awake"), &keepAwake).
				Disabled(unlockDisabled).
				OnChange(func() {
					v := keepAwake
					a.remoteHostConfigureUnlock(kongd.RemoteHostUnlockConfig{KeepAwake: &v}, false)
				})
		})
		settingsRule(c, p)
		unlockReady := st.status.ScreenSharingEnabled || st.status.PreLoginInstalled
		autoUnlockDetail := text("AutoUnlockDetail")
		if st.status.AutoUnlockEnabled && st.status.AutoUnlockPasswordSet {
			if unlockReady {
				autoUnlockDetail = text("AutoUnlockReady")
			} else {
				autoUnlockDetail = text("AutoUnlockNeedSharing")
			}
		}
		settingsRow(c, p, text("AutoUnlock"), autoUnlockDetail, func() {
			if !st.status.AutoUnlockEnabled {
				settingsPrimaryButton(c, "remotehost-auto-unlock-enable", p, text("AutoUnlockEnable")).
					Disabled(unlockDisabled).
					OnClick(func() {
						st.unlockEditing = true
						st.unlockPassDraft = ""
						a.invalidateAllWindows()
					})
				return
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if st.status.AutoUnlockPasswordSet && !unlockReady {
					settingsButton(c, "remotehost-screen-sharing-open", p, text("EnableSharing")).
						Disabled(disabled).
						OnClick(a.remoteHostOpenScreenSharingSettings)
				}
				settingsButton(c, "remotehost-unlock-password-edit", p, text("UnlockPasswordEdit")).
					Disabled(unlockDisabled).
					OnClick(func() {
						st.unlockEditing = true
						st.unlockPassDraft = ""
						a.invalidateAllWindows()
					})
				settingsButton(c, "remotehost-auto-unlock-disable", p, text("AutoUnlockDisable")).
					Disabled(unlockDisabled).
					OnClick(func() {
						off := false
						st.unlockEditing = false
						st.unlockPassDraft = ""
						a.remoteHostConfigureUnlock(kongd.RemoteHostUnlockConfig{AutoUnlockEnabled: &off}, false)
					})
			})
		})
		settingsRule(c, p)
		autoLock := st.status.AutoLockOnDisconnect
		settingsRow(c, p, text("AutoLockOnDisconnect"), text("AutoLockOnDisconnectDetail"), func() {
			settingsSwitchKeyed(c.Key("remotehost-auto-lock-disconnect"), &autoLock).
				Disabled(unlockDisabled).
				OnChange(func() {
					v := autoLock
					a.remoteHostConfigureUnlock(kongd.RemoteHostUnlockConfig{AutoLockOnDisconnect: &v}, false)
				})
		})
		if st.lastErr != "" {
			serverErrorRow(c, "remotehost-error", p, a.msg(), st.lastErr, func() {
				st.lastErr = ""
				a.invalidateAllWindows()
			})
		}
	})
	a.remoteHostUnlockPasswordModal(c, p)
}

func (a *app) remoteHostUnlockPasswordModal(c *ui.Context, p uiPalette) {
	st := &a.remoteHost
	if !st.unlockEditing {
		return
	}
	text := func(key string) string {
		return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil)
	}
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
	disabled := !a.server.connected || a.server.busy || a.server.stopping || st.unlockBusy
	closeModal := func() {
		st.unlockEditing = false
		st.unlockPassDraft = ""
		a.invalidateAllWindows()
	}
	submit := func() {
		if disabled || st.unlockPassDraft == "" {
			return
		}
		pw := st.unlockPassDraft
		on := true
		a.remoteHostConfigureUnlock(kongd.RemoteHostUnlockConfig{
			AutoUnlockEnabled: &on,
			Password:          &pw,
		}, true)
	}

	ui.DialogBase(c.Key("remotehost-unlock-password-modal"), &st.unlockEditing, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 400)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 12, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "remotehost-unlock-password-modal", sheet, &st.unlockEditing, closeModal, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		title := text("AutoUnlockDialogTitle")
		submitLabel := text("AutoUnlockConfirm")
		if st.status.AutoUnlockEnabled {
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
				settingsTextField(c, "remotehost-unlock-password", &st.unlockPassDraft, text("UnlockPassword"), text("UnlockPasswordPlaceholder"), 0).
					FillWidth().Password().AutoFocus().
					OnSubmit(submit)
			})

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				if st.status.AutoUnlockPasswordSet {
					settingsButton(c, "remotehost-unlock-password-clear", p, text("UnlockPasswordClear")).
						MinHeight(btnH).
						Disabled(disabled).
						OnClick(func() {
							off := false
							a.remoteHostConfigureUnlock(kongd.RemoteHostUnlockConfig{
								AutoUnlockEnabled: &off,
								ClearPassword:     true,
							}, true)
						})
				}
				ui.Spacer(c)
				settingsButton(c, "remotehost-unlock-password-cancel", p, text("UnlockPasswordCancel")).
					MinHeight(btnH).
					Disabled(st.unlockBusy).
					OnClick(closeModal)
				settingsPrimaryButton(c, "remotehost-unlock-password-save", p, submitLabel).
					MinHeight(btnH).
					Disabled(disabled || st.unlockPassDraft == "").
					OnClick(submit)
			})
		})
	})
}

// remoteHostDeviceControls renders the per-device view/control switches for any
// paired device.
func (a *app) remoteHostDeviceControls(c *ui.Context, p uiPalette, device kongd.PairedClientSummary) {
	if runtime.GOOS != "darwin" {
		return
	}
	text := func(key string) string {
		return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil)
	}
	disabled := !a.server.connected || a.server.busy || a.server.stopping
	view := device.HostScreenView
	control := device.HostDesktopControl
	ui.Column(c).Gap(4).Shrink(0).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, text("AllowView")).FontSize(11.5).TextColor(p.Muted)
			settingsSwitchKeyed(c.Key("remotehost-view-"+device.ID), &view).
				Disabled(disabled).
				OnChange(func() {
					if !view {
						a.remoteHostSetDevicePermissions(device.ID, false, false)
						return
					}
					a.remoteHostSetDevicePermissions(device.ID, true, false)
				})
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, text("AllowControl")).FontSize(11.5).TextColor(p.Muted)
			settingsSwitchKeyed(c.Key("remotehost-control-"+device.ID), &control).
				Disabled(disabled).
				OnChange(func() {
					// Auto-enable View when Control is enabled, matching remote device settings.
					a.remoteHostSetDevicePermissions(device.ID, device.HostScreenView || control, control)
				})
		})
	})
}
