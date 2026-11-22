package main

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongd"
	"kong/locales"
)

type hostcapUIState struct {
	loaded   bool
	loading  bool
	status   kongd.HostCapStatus
	lastErr  string
	busyPerm string
}

func (a *app) ensureHostCapStatus(force bool) {
	if !a.isDesktopPlatform() {
		return
	}
	st := &a.hostcap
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
		var status kongd.HostCapStatus
		_, err := client.Call(ctx, "hostcap.status", map[string]any{}, &status)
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

func (a *app) hostCapPermissionAction(perm string, mode string) {
	st := &a.hostcap
	client := a.server.client
	if st.busyPerm != "" || !a.server.connected || client == nil {
		return
	}
	st.busyPerm = perm + ":" + mode
	st.lastErr = ""
	gen := a.server.gen
	a.invalidateAllWindows()
	method := "hostcap.request"
	switch mode {
	case "guide":
		method = "hostcap.guide"
	case "settings":
		method = "hostcap.open_settings"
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
			a.ensureHostCapStatus(true)
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) hostCapStopAll() {
	a.server.lastErrScope = serverErrScopeServer
	a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
		_, err := client.Call(ctx, "hostcap.stop_all", map[string]any{}, nil)
		mygo.RunOnMain(func() { a.ensureHostCapStatus(true) })
		return err
	})
}

func (a *app) hostCapSetDevicePermissions(clientID string, view, control bool) {
	a.server.lastErrScope = serverErrScopeServer
	a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
		_, err := client.Call(ctx, "hostcap.device.set_permissions", map[string]any{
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

// hostCapSettingsSection renders the passive host permission state and the
// local-only authorize/stop actions under Settings > Devices.
func (a *app) hostCapSettingsSection(c *ui.Context, p uiPalette, card ui.Color) {
	if !a.isDesktopPlatform() {
		return
	}
	a.ensureHostCapStatus(false)
	text := func(key string) string {
		return locales.Catalog.Format(a.effectiveLocale(c), "hostcap"+key, nil)
	}
	s := &a.server
	st := &a.hostcap
	disabled := !s.connected || s.busy || s.stopping
	permDisabled := disabled || st.busyPerm != ""

	settingsHeading(c, p, text("HostHeading"))
	settingsCard(c, card, func() {
		row := func(perm string, state kongd.HostCapPermissionState) {
			title := text("ScreenRecording")
			if perm == string(kongd.HostCapPermissionAccessibility) {
				title = text("Accessibility")
			}
			detail := text("NotGranted")
			switch state {
			case kongd.HostCapPermissionGranted:
				detail = text("Granted")
			case kongd.HostCapPermissionDenied:
				detail = text("Denied")
			case kongd.HostCapPermissionUnsupported:
				detail = text("Unsupported")
			}
			settingsRow(c, p, title, detail, func() {
				if state == kongd.HostCapPermissionGranted {
					settingsButton(c, "hostcap-"+perm+"-settings", p, text("OpenSettings")).
						Disabled(permDisabled).
						OnClick(func() { a.hostCapPermissionAction(perm, "settings") })
					return
				}
				// One entry: the server asks macOS when this identity was never
				// prompted and then shows the drag card while access is still
				// missing, so a separate guide button would only duplicate it.
				settingsPrimaryButton(c, "hostcap-"+perm+"-authorize", p, text("Authorize")).
					Disabled(permDisabled).
					OnClick(func() { a.hostCapPermissionAction(perm, "request") })
			})
		}
		row(string(kongd.HostCapPermissionScreenRecording), st.status.ScreenRecording)
		settingsRule(c, p)
		row(string(kongd.HostCapPermissionAccessibility), st.status.Accessibility)
		settingsRule(c, p)
		shareDetail := text("NotSharing")
		if st.status.ActiveSessions > 0 {
			shareDetail = text("Sharing")
		}
		if st.status.NeedsRestart {
			shareDetail = text("NeedsRestart")
		}
		settingsRow(c, p, text("Sharing"), shareDetail, func() {
			settingsDangerButton(c, "hostcap-stop-all", p, text("StopSharing")).
				Disabled(disabled || st.status.ActiveSessions == 0).
				OnClick(a.hostCapStopAll)
		})
		if st.lastErr != "" {
			serverErrorRow(c, "hostcap-error", p, a.msg(), st.lastErr, func() {
				st.lastErr = ""
				a.invalidateAllWindows()
			})
		}
	})
}

// hostCapDeviceControls renders the per-device view/control switches for any
// paired device.
func (a *app) hostCapDeviceControls(c *ui.Context, p uiPalette, device kongd.PairedClientSummary) {
	text := func(key string) string {
		return locales.Catalog.Format(a.effectiveLocale(c), "hostcap"+key, nil)
	}
	disabled := !a.server.connected || a.server.busy || a.server.stopping
	view := device.HostScreenView
	control := device.HostDesktopControl
	ui.Column(c).Gap(4).Shrink(0).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, text("AllowView")).FontSize(11.5).TextColor(p.Muted)
			settingsSwitchKeyed(c.Key("hostcap-view-"+device.ID), &view).
				Disabled(disabled).
				OnChange(func() {
					if !view {
						a.hostCapSetDevicePermissions(device.ID, false, false)
						return
					}
					a.hostCapSetDevicePermissions(device.ID, true, false)
				})
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, text("AllowControl")).FontSize(11.5).TextColor(p.Muted)
			settingsSwitchKeyed(c.Key("hostcap-control-"+device.ID), &control).
				Disabled(disabled || !device.HostScreenView).
				OnChange(func() {
					a.hostCapSetDevicePermissions(device.ID, true, control)
				})
		})
	})
}
