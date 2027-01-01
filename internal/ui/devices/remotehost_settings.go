package devices

import (
	"context"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
		ctx := context.Background()
		var status kongproto.RemoteHostStatus
		err := d.host.CallServerNode(ctx, localServerID, "remotehost.status", map[string]any{}, &status)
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
	busyPerm := st.BusyPerm
	st.LastErr = ""
	st.FailedPerm, st.PermErr = "", ""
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
		ctx := context.Background()
		err := d.host.CallServerNode(ctx, localServerID, method, map[string]any{"permission": perm}, nil)
		apply := func() {
			if d.host.LocalServerSnapshot().Gen != gen {
				// The server changed generation; release this action's busy
				// flag so a later request is not blocked forever.
				if st.BusyPerm == busyPerm {
					st.BusyPerm = ""
				}
				return
			}
			st.BusyPerm = ""
			if err != nil {
				st.LastErr = err.Error()
				st.FailedPerm, st.PermErr = perm, err.Error()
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
		ctx := context.Background()
		err := d.host.CallServerNode(ctx, localServerID, "remotehost.stop_all", map[string]any{}, nil)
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
		ctx := context.Background()
		var status kongproto.RemoteHostStatus
		err := d.host.CallServerNode(ctx, localServerID, "remotehost.unlock.configure", cfg, &status)
		apply := func() {
			if d.host.LocalServerSnapshot().Gen != gen {
				st.UnlockBusy = false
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

// RenderRemoteHostSettingsSection renders host screen-sharing permission and unlock settings.
func (d *Controller) RenderRemoteHostSettingsSection(p kit.Palette, card style.Color, firstArg ...bool) {
	live.Show(func() bool { return d.host.TargetSupportsRemoteDesktop(localServerID) }, func() {
		live.Ask(func() bool { return d.host.HasControlBackendFor(localServerID) }, func(bool) { d.EnsureRemoteHostStatus(false) })
		text := func(key string) string {
			return locales.Catalog.Format(d.host.EffectiveLocale(), "remoteHost"+key, nil)
		}
		tx := d.host.Tx()
		isLocalShell := live.Of(func() bool { return d.host.CanOpenInLocalHostShell(localServerID) })
		s := live.Of(func() LocalServerSnapshot { return d.host.LocalServerSnapshot() })
		st := &d.RemoteHost
		platform := live.Of(func() string {
			platform := strings.TrimSpace(st.Status.Platform)
			if platform == "" && isLocalShell() {
				platform = runtime.GOOS
			}
			return platform
		})
		isWindowsHost := live.Of(func() bool { return strings.EqualFold(platform(), "windows") })
		disabled := live.Of(func() bool { return !d.host.HasControlBackendFor(localServerID) || s().Ops.Busy || s().Ops.Stopping })
		permDisabled := live.Of(func() bool { return disabled() || st.BusyPerm != "" })

		first := false
		if len(firstArg) > 0 {
			first = firstArg[0]
		}
		kit.SettingsHeading(p, text("HostHeading"), first)
		kit.SettingsCard(card, func() {
			live.View(func() {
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
					kit.SettingsRow(p, title, detail, func() {
						live.Show(func() bool { return !isWindowsHost() || state != kongproto.RemoteHostPermissionGranted }, func() {
							if live.Read(func() bool { return !isLocalShell() }) {
								if state != kongproto.RemoteHostPermissionGranted {
									fallbackLabel := live.Of(func() string {
										if d.host.IsDesktopPlatform() {
											return d.host.LocalDeviceName()
										}
										return tx.GatewayIngressTitle()
									})
									devLabel := live.Of(func() string { return kit.FirstNonEmptyString(d.host.IngressGatewayDisplayLabel(), fallbackLabel()) })
									ui.Text(live.Of(func() string { return tx.SettingsTargetLocalMacOnly(devLabel()) })).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
								}
								return
							}
							if state == kongproto.RemoteHostPermissionGranted {
								kit.SettingsButton("remotehost-"+perm+"-settings", p, text("OpenSettings")).
									Disabled(permDisabled).
									OnClick(func() { d.RemoteHostPermissionAction(perm, "settings") })
								return
							}
							kit.SettingsPrimaryButton("remotehost-"+perm+"-authorize", p, text("Authorize")).
								Disabled(permDisabled).
								OnClick(func() { d.RemoteHostPermissionAction(perm, "request") })
						})
					})
				}
				live.View(func() {
					row(string(kongproto.RemoteHostPermissionScreenRecording), live.Read(func() kongproto.RemoteHostPermissionState { return st.Status.ScreenRecording }))
				})
				kit.SettingsRule(p)
				live.View(func() {
					row(string(kongproto.RemoteHostPermissionAccessibility), live.Read(func() kongproto.RemoteHostPermissionState { return st.Status.Accessibility }))
				})
				kit.SettingsRule(p)
				shareDetail := live.Of(func() string {
					shareDetail := text("NotSharing")
					if st.Status.ActiveSessions > 0 {
						shareDetail = text("SharingActive")
					}
					if st.Status.NeedsRestart {
						shareDetail = text("NeedsRestart")
					}
					return shareDetail
				})
				kit.SettingsRow(p, text("Sharing"), shareDetail, func() {
					kit.SettingsDangerButton("remotehost-stop-all", p, text("StopSharing")).
						Disabled(live.Of(func() bool { return disabled() || st.Status.ActiveSessions == 0 })).
						OnClick(d.RemoteHostStopAll)
				})
				kit.SettingsRule(p)
				keepAwake := live.Copy(func() bool { return st.Status.KeepAwake })
				unlockDisabled := live.Of(func() bool { return disabled() || st.UnlockBusy })
				kit.SettingsRow(p, text("KeepAwake"), text("KeepAwakeDetail"), func() {
					kit.SettingsSwitch(keepAwake).Key("remotehost-keep-awake").
						Disabled(unlockDisabled).
						OnChange(func() {
							v := keepAwake.Get()
							d.RemoteHostConfigureUnlock(kongproto.RemoteHostUnlockConfig{KeepAwake: &v}, false)
						})
				})
				live.Show(func() bool { return !isWindowsHost() }, func() {
					kit.SettingsRule(p)
					autoUnlockDetail := live.Of(func() string {
						if st.Status.AutoUnlockEnabled && st.Status.AutoUnlockPasswordSet {
							return text("AutoUnlockReady")
						}
						return text("AutoUnlockDetail")
					})
					kit.SettingsRow(p, text("AutoUnlock"), autoUnlockDetail, func() {
						live.Show(func() bool { return !st.Status.AutoUnlockEnabled }, func() {
							kit.SettingsPrimaryButton("remotehost-auto-unlock-enable", p, text("AutoUnlockEnable")).
								Disabled(unlockDisabled).
								OnClick(func() {
									st.UnlockEditing = true
									st.UnlockPassDraft = ""
									d.host.InvalidateAllWindows()
								})
						}, func() {
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
								kit.SettingsButton("remotehost-unlock-password-edit", p, text("UnlockPasswordEdit")).
									Disabled(unlockDisabled).
									OnClick(func() {
										st.UnlockEditing = true
										st.UnlockPassDraft = ""
										d.host.InvalidateAllWindows()
									})
								kit.SettingsButton("remotehost-auto-unlock-disable", p, text("AutoUnlockDisable")).
									Disabled(unlockDisabled).
									OnClick(func() {
										off := false
										st.UnlockEditing = false
										st.UnlockPassDraft = ""
										d.RemoteHostConfigureUnlock(kongproto.RemoteHostUnlockConfig{AutoUnlockEnabled: &off}, false)
									})
							})
						})
					})
				})
				kit.SettingsRule(p)
				autoLock := live.Copy(func() bool { return st.Status.AutoLockOnDisconnect })
				kit.SettingsRow(p, text("AutoLockOnDisconnect"), text("AutoLockOnDisconnectDetail"), func() {
					kit.SettingsSwitch(autoLock).Key("remotehost-auto-lock-disconnect").
						Disabled(unlockDisabled).
						OnChange(func() {
							v := autoLock.Get()
							d.RemoteHostConfigureUnlock(kongproto.RemoteHostUnlockConfig{AutoLockOnDisconnect: &v}, false)
						})
				})
				live.Show(func() bool { return st.LastErr != "" }, func() {
					live.View(func() {
						kit.ServerErrorRow("remotehost-error", p, d.host.Tx(), live.Read(func() string { return st.LastErr }), func() {
							st.LastErr = ""
							d.host.InvalidateAllWindows()
						})
					})
				})
			})
		})
		d.remoteHostUnlockPasswordModal(p)
	})
}

func (d *Controller) remoteHostUnlockPasswordModal(p kit.Palette) {
	st := &d.RemoteHost
	text := func(key string) string {
		return locales.Catalog.Format(d.host.EffectiveLocale(), "remoteHost"+key, nil)
	}
	t := kit.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	s := live.Of(func() LocalServerSnapshot { return d.host.LocalServerSnapshot() })
	disabled := live.Of(func() bool { return !s().Ops.Connected || s().Ops.Busy || s().Ops.Stopping || st.UnlockBusy })
	closeModal := func() {
		st.UnlockEditing = false
		st.UnlockPassDraft = ""
		d.host.InvalidateAllWindows()
	}
	submit := func() {
		if disabled() || st.UnlockPassDraft == "" {
			return
		}
		pw := st.UnlockPassDraft
		on := true
		d.RemoteHostConfigureUnlock(kongproto.RemoteHostUnlockConfig{
			AutoUnlockEnabled: &on,
			Password:          &pw,
		}, true)
	}

	scrimAlpha := float32(.30)
	shadowAlpha := float32(.26)
	borderAlpha := float32(.13)
	if t.Dark {
		scrimAlpha = .58
		shadowAlpha = .54
		borderAlpha = .18
	}
	kit.Dialog(live.Field(func() *bool { return &st.UnlockEditing }), kit.DialogOpts{
		Key:   "remotehost-unlock-password-modal",
		Width: 400, Radius: 12, Top: 18, Side: 18, Bottom: 18, Gap: 14,
		Ground: popupColor, Edge: style.Palette.Text.Alpha(borderAlpha), Shade: scrimAlpha, Shadow: style.BoxShadow{X: 0, Y: 20, Blur: 52, Spread: 0, Color: style.Hex("#000000").Alpha(shadowAlpha)},
		Shut: closeModal,
	}, func(_ ui.Element, _ kit.DialogRoom) {
		btnH := kit.WorkspaceControlSize(30)
		title := live.Of(func() string {
			if st.Status.AutoUnlockEnabled {
				return text("UnlockPasswordEdit")
			}
			return text("AutoUnlockDialogTitle")
		})
		submitLabel := live.Of(func() string {
			if st.Status.AutoUnlockEnabled {
				return text("UnlockPasswordSave")
			}
			return text("AutoUnlockConfirm")
		})
		ui.Shortcut(0, ui.KeyEscape, closeModal)

		ui.Column().Style(style.Width(style.Fill), style.Gap(4), style.NoShrink(true)).Children(func() {
			ui.Text(title).Style(style.FontSize(kit.FontHeading), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text))
			ui.Text(text("AutoUnlockDialogDesc")).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
		})

		ui.Column().Style(style.Width(style.Fill), style.Gap(5), style.NoShrink(true)).Children(func() {
			ui.Text(text("UnlockPassword")).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text))
			kit.SettingsTextField("remotehost-unlock-password", live.Field(func() *string { return &st.UnlockPassDraft }), text("UnlockPassword"), text("UnlockPasswordPlaceholder"), 0).Password(true).
				OnSubmit(submit).
				Style(style.Width(style.Fill)).AutoFocus()
		})

		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			live.Show(func() bool { return st.Status.AutoUnlockPasswordSet }, func() {
				kit.SettingsButton("remotehost-unlock-password-clear", p, text("UnlockPasswordClear")).
					Style(style.MinHeight(btnH)).
					Disabled(disabled).
					OnClick(func() {
						off := false
						d.RemoteHostConfigureUnlock(kongproto.RemoteHostUnlockConfig{
							AutoUnlockEnabled: &off,
							ClearPassword:     true,
						}, true)
					})
			})
			ui.Spacer()
			kit.SettingsButton("remotehost-unlock-password-cancel", p, text("UnlockPasswordCancel")).
				Style(style.MinHeight(btnH)).
				Disabled(live.Of(func() bool { return st.UnlockBusy })).
				OnClick(closeModal)
			live.View(func() {
				kit.SettingsPrimaryButton("remotehost-unlock-password-save", p, live.Read(submitLabel)).
					Style(style.MinHeight(btnH)).
					Disabled(live.Of(func() bool { return disabled() || st.UnlockPassDraft == "" })).
					OnClick(submit)
			})
		})
	})

}
