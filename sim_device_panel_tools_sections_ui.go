package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"strconv"
	"strings"
)

type deviceToolsDrawerCtx struct {
	t          *ui.Theme
	p          kit.Palette
	tones      agentTones
	surf       kit.AgentSurfaceSpec
	tx         locales.Messages
	activeSurf *rightPanelSurface
	sid        string
	devKey     string
	target     deviceTargetRef
	detail     *kongproto.DeviceDetail
	fgApp      *kongproto.ForegroundApp
	st         *serverDeviceClientState
	isIOS      bool
	busy       bool
}

func (a *app) runDeviceDrawerAct(dc *deviceToolsDrawerCtx, in kongproto.ActionInput) {
	a.runDeviceActionAsync(dc.sid, dc.target.HostID, dc.target.DeviceID, in)
}

func (dc *deviceToolsDrawerCtx) sectionTitle(c *ui.Context, lbl string) {
	ui.Text(c, lbl).FontSize(11).FontWeight(600).TextColor(dc.tones.Secondary).Margin(4, 0, 0, 0)
}

func (dc *deviceToolsDrawerCtx) pillBtn(c *ui.Context, key, lbl string, selected, disabled bool, onClick func()) {
	bg := dc.surf.SegmentTrackBg
	fg := dc.p.Text
	if selected {
		bg = dc.p.AccentContainer
		fg = dc.p.AccentOnContainer
	}
	b := ui.ButtonBase(c.Key("dev-tool-"+dc.activeSurf.ID+"-"+key)).Height(24).Padding(0, 8).Radius(6).
		Center().Label(lbl).Background(bg).Disabled(disabled)
	b.Children(func() {
		ui.Text(c, lbl).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
	})
	b.OnClick(onClick)
}

func (dc *deviceToolsDrawerCtx) toggleRow(c *ui.Context, key, lbl string, val bool, onChange func(bool)) {
	v := val
	ui.Row(c.Key("dev-togrow-" + dc.activeSurf.ID + "-" + key)).FillWidth().MinHeight(28).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, lbl).FontSize(12).TextColor(dc.p.Text).Grow(1).SingleLine().Ellipsis("…")
		sw := kit.SettingsSwitchKeyed(c.Key("dev-tog-"+dc.activeSurf.ID+"-"+key), &v).Label(lbl).Disabled(dc.busy)
		sw.OnChange(func() { onChange(v) })
	})
}

func (a *app) renderDeviceToolsAppSection(c *ui.Context, dc *deviceToolsDrawerCtx) {
	p, tones, surf, tx := dc.p, dc.tones, dc.surf, dc.tx
	activeSurf, fgApp, busy := dc.activeSurf, dc.fgApp, dc.busy
	// 1. App section
	dc.sectionTitle(c, tx.DevSectionApp())
	ui.Column(c).FillWidth().Padding(9).Radius(9).Gap(7).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
		if fgApp != nil && fgApp.ID != "" {
			fgTitle := firstNonEmptyString(fgApp.Name, fgApp.ID)
			ui.Text(c, fgTitle).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
			if fgApp.ID != fgTitle {
				ui.Text(c, fgApp.ID).Font(a.monoFontFamily()).FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").Selectable()
			}
			ui.Row(c).Gap(6).Children(func() {
				dc.pillBtn(c, "relaunch", tx.DevRelaunchApp(), false, busy, func() {
					a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "relaunchApp", AppID: fgApp.ID})
				})
				dc.pillBtn(c, "terminate", tx.DevTerminateApp(), false, busy, func() {
					a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "terminateApp", AppID: fgApp.ID})
				})
			})
		} else {
			ui.Text(c, tx.DevNoForegroundApp()).FontSize(11.5).TextColor(tones.Tertiary)
		}

		// Open URL
		ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
			inp := ui.TextInputBase(c.Key("dev-url-in-"+activeSurf.ID), &activeSurf.devMenus.DeviceURLDraft).
				Placeholder(tx.DevOpenURLPlaceholder()).PlaceholderColor(tones.Tertiary).
				Grow(1).MinWidth(0).Height(25).Padding(0, 7).Radius(6).
				FontSize(11.5).TextColor(p.Text).Background(p.Canvas).Border(0.5, surf.PopoverBorder)
			submitURL := func() {
				if u := strings.TrimSpace(activeSurf.devMenus.DeviceURLDraft); u != "" {
					a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "openUrl", URL: u})
				}
			}
			inp.OnSubmit(submitURL)
			dc.pillBtn(c, "open-url", tx.DevOpen(), false, busy || strings.TrimSpace(activeSurf.devMenus.DeviceURLDraft) == "", submitURL)
		})

		// Launch App
		ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
			inp := ui.TextInputBase(c.Key("dev-launch-in-"+activeSurf.ID), &activeSurf.devMenus.DeviceLaunchAppDraft).
				Placeholder(tx.DevAppIDPlaceholder()).PlaceholderColor(tones.Tertiary).
				Grow(1).MinWidth(0).Height(25).Padding(0, 7).Radius(6).
				FontSize(11.5).TextColor(p.Text).Background(p.Canvas).Border(0.5, surf.PopoverBorder)
			submitApp := func() {
				if id := strings.TrimSpace(activeSurf.devMenus.DeviceLaunchAppDraft); id != "" {
					a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "launchApp", AppID: id})
				}
			}
			inp.OnSubmit(submitApp)
			dc.pillBtn(c, "launch-app", tx.DevLaunchApp(), false, busy || strings.TrimSpace(activeSurf.devMenus.DeviceLaunchAppDraft) == "", submitApp)
		})
	})

}

func (a *app) renderDeviceToolsSimSettingsSection(c *ui.Context, dc *deviceToolsDrawerCtx) {
	p, tones, surf, tx := dc.p, dc.tones, dc.surf, dc.tx
	activeSurf, detail, isIOS, busy := dc.activeSurf, dc.detail, dc.isIOS, dc.busy
	// 2. Simulator / Emulator Settings
	if isIOS {
		dc.sectionTitle(c, tx.DevSectionSimulator())
	} else {
		dc.sectionTitle(c, tx.DevSectionEmulator())
	}
	ui.Column(c).FillWidth().Padding(9).Radius(9).Gap(8).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
		curApp := ""
		curTS := "default"
		curLG := ""
		curCF := "none"
		var s kongproto.DeviceSettings
		if detail != nil {
			s = detail.Settings
			curApp = s.Appearance
			if s.TextSize != "" {
				curTS = s.TextSize
			}
			curLG = s.LiquidGlass
			if s.ColorFilter != "" {
				curCF = s.ColorFilter
			}
		}

		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.DevAppearanceLabel()).FontSize(11.5).TextColor(tones.Secondary).Grow(1)
			dc.pillBtn(c, "app-light", tx.SchemeLight(), curApp == "light", busy, func() {
				a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setAppearance", Value: "light"})
			})
			dc.pillBtn(c, "app-dark", tx.SchemeDark(), curApp == "dark", busy, func() {
				a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setAppearance", Value: "dark"})
			})
		})

		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, tx.DevActTextSize()).FontSize(11.5).TextColor(tones.Secondary)
			ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
				for _, ts := range []struct{ v, l string }{
					{"small", tx.DevTextSizeSmall()},
					{"default", tx.DevTextSizeDefault()},
					{"large", tx.DevTextSizeLarge()},
					{"extra-large", tx.DevTextSizeExtraLarge()},
				} {
					item := ts
					dc.pillBtn(c, "ts-"+item.v, item.l, curTS == item.v, busy, func() {
						a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setTextSize", Value: item.v})
					})
				}
			})
		})

		if isIOS {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.DevLiquidGlassLabel()).FontSize(11.5).TextColor(tones.Secondary).Grow(1)
				dc.pillBtn(c, "lg-clear", tx.DevLiquidGlassClear(), curLG == "clear", busy, func() {
					a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setLiquidGlass", Value: "clear"})
				})
				dc.pillBtn(c, "lg-tinted", tx.DevLiquidGlassTinted(), curLG == "tinted", busy, func() {
					a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setLiquidGlass", Value: "tinted"})
				})
			})

			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, tx.DevColorFilterLabel()).FontSize(11.5).TextColor(tones.Secondary)
				ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
					for _, cf := range []struct{ v, l string }{
						{"none", tx.DevColorFilterNone()},
						{"grayscale", tx.DevColorFilterGrayscale()},
						{"red-green", tx.DevColorFilterRedGreen()},
						{"green-red", tx.DevColorFilterGreenRed()},
						{"blue-yellow", tx.DevColorFilterBlueYellow()},
					} {
						item := cf
						dc.pillBtn(c, "cf-"+item.v, item.l, curCF == item.v, busy, func() {
							a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setColorFilter", Value: item.v})
						})
					}
				})
			})

			dc.toggleRow(c, "reduce-motion", tx.DevOptReduceMotion(), boolPtrVal(s.ReduceMotion), func(v bool) {
				a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setToggle", Setting: "reduceMotion", BoolValue: &v})
			})
			dc.toggleRow(c, "inc-contrast", tx.DevOptIncreaseContrast(), boolPtrVal(s.IncreaseContrast), func(v bool) {
				a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setToggle", Setting: "increaseContrast", BoolValue: &v})
			})
			dc.toggleRow(c, "red-transp", tx.DevOptReduceTransparency(), boolPtrVal(s.ReduceTransparency), func(v bool) {
				a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setToggle", Setting: "reduceTransparency", BoolValue: &v})
			})
			dc.toggleRow(c, "show-borders", tx.DevOptShowBorders(), boolPtrVal(s.ShowBorders), func(v bool) {
				a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setToggle", Setting: "showBorders", BoolValue: &v})
			})
			dc.toggleRow(c, "voiceover", tx.DevOptVoiceOver(), boolPtrVal(s.VoiceOver), func(v bool) {
				a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setToggle", Setting: "voiceOver", BoolValue: &v})
			})
		} else {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, tx.DevOrientationLabel()).FontSize(11.5).TextColor(tones.Secondary)
				ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
					for _, orient := range []struct{ v, l string }{
						{"portrait", tx.DevOrientPortrait()},
						{"landscape_left", tx.DevOrientLandscapeLeft()},
						{"portrait_upside_down", tx.DevOrientUpsideDown()},
						{"landscape_right", tx.DevOrientLandscapeRight()},
					} {
						item := orient
						dc.pillBtn(c, "orient-"+item.v, item.l, false, busy, func() {
							a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setOrientation", Value: item.v})
						})
					}
				})
			})

			dc.toggleRow(c, "reduce-motion", tx.DevOptReduceMotion(), boolPtrVal(s.ReduceMotion), func(v bool) {
				a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setToggle", Setting: "reduceMotion", BoolValue: &v})
			})
			netOn := true
			if s.NetworkEnabled != nil {
				netOn = *s.NetworkEnabled
			}
			dc.toggleRow(c, "network", tx.DevOptNetwork(), netOn, func(v bool) {
				a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setToggle", Setting: "networkEnabled", BoolValue: &v})
			})
		}
	})

	// 3. Accessibility Overlay
	dc.sectionTitle(c, tx.DevSectionAccessibility())
	ui.Column(c).FillWidth().Padding(9).Radius(9).Gap(6).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
		axVal := activeSurf.devView.DeviceAxOverlay
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.DevAxOverlayLabel()).FontSize(12).TextColor(p.Text).Grow(1)
			sw := kit.SettingsSwitchKeyed(c.Key("dev-ax-sw-"+activeSurf.ID), &axVal).Label(tx.DevAxOverlayLabel())
			sw.OnChange(func() {
				activeSurf.devView.DeviceAxOverlay = axVal
				a.evalDeviceWebView(activeSurf.devView.DeviceView, fmt.Sprintf("window.__kongDevice && window.__kongDevice.setAxOverlay(%v)", axVal))
				a.invalidateAllWindows()
			})
		})
	})

}

func (a *app) renderDeviceToolsLocationSection(c *ui.Context, dc *deviceToolsDrawerCtx) {
	p, tones, surf, tx := dc.p, dc.tones, dc.surf, dc.tx
	activeSurf, isIOS, busy := dc.activeSurf, dc.isIOS, dc.busy
	// 4. Location
	dc.sectionTitle(c, tx.DevSectionLocation())
	ui.Column(c).FillWidth().Padding(9).Radius(9).Gap(7).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
		presets := []struct {
			key      string
			label    string
			lat, lng float64
		}{
			{"sf", "SF", 37.7749, -122.4194},
			{"nyc", "NYC", 40.7128, -74.0060},
			{"lon", "London", 51.5074, -0.1278},
			{"sto", "Stockholm", 59.3293, 18.0686},
			{"tyo", "Tokyo", 35.6762, 139.6503},
		}
		ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
			for _, pr := range presets {
				item := pr
				dc.pillBtn(c, "loc-"+item.key, item.label, false, busy, func() {
					activeSurf.devMenus.DeviceLatDraft = strconv.FormatFloat(item.lat, 'f', 4, 64)
					activeSurf.devMenus.DeviceLngDraft = strconv.FormatFloat(item.lng, 'f', 4, 64)
					a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setLocation", Latitude: item.lat, Longitude: item.lng})
				})
			}
		})
		ui.Row(c).FillWidth().Gap(5).Children(func() {
			ui.TextInputBase(c.Key("dev-lat-in-"+activeSurf.ID), &activeSurf.devMenus.DeviceLatDraft).
				Placeholder("Lat").PlaceholderColor(tones.Tertiary).
				Grow(1).MinWidth(0).Height(25).Padding(0, 7).Radius(6).
				FontSize(11.5).TextColor(p.Text).Background(p.Canvas).Border(0.5, surf.PopoverBorder)
			ui.TextInputBase(c.Key("dev-lng-in-"+activeSurf.ID), &activeSurf.devMenus.DeviceLngDraft).
				Placeholder("Lng").PlaceholderColor(tones.Tertiary).
				Grow(1).MinWidth(0).Height(25).Padding(0, 7).Radius(6).
				FontSize(11.5).TextColor(p.Text).Background(p.Canvas).Border(0.5, surf.PopoverBorder)
		})
		parsedLat, errLat := strconv.ParseFloat(strings.TrimSpace(activeSurf.devMenus.DeviceLatDraft), 64)
		parsedLng, errLng := strconv.ParseFloat(strings.TrimSpace(activeSurf.devMenus.DeviceLngDraft), 64)
		validLoc := errLat == nil && errLng == nil && parsedLat >= -90 && parsedLat <= 90 && parsedLng >= -180 && parsedLng <= 180
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			dc.pillBtn(c, "loc-set", tx.DevSetLocation(), false, busy || !validLoc, func() {
				if validLoc {
					a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setLocation", Latitude: parsedLat, Longitude: parsedLng})
				}
			})
			if isIOS {
				dc.pillBtn(c, "loc-clear", tx.DevClearLocation(), false, busy, func() {
					activeSurf.devMenus.DeviceLatDraft = ""
					activeSurf.devMenus.DeviceLngDraft = ""
					a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "clearLocation"})
				})
			}
		})
	})

}

func (a *app) renderDeviceToolsPermissionsSection(c *ui.Context, dc *deviceToolsDrawerCtx) {
	p, tones, surf, tx := dc.p, dc.tones, dc.surf, dc.tx
	activeSurf, fgApp, isIOS, busy := dc.activeSurf, dc.fgApp, dc.isIOS, dc.busy
	// 5. Permissions
	dc.sectionTitle(c, tx.DevSectionPermissions())
	ui.Column(c).FillWidth().Padding(9).Radius(9).Gap(7).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
		if activeSurf.devMenus.DevicePermAppDraft == "" && fgApp != nil && fgApp.ID != "" {
			activeSurf.devMenus.DevicePermAppDraft = fgApp.ID
		}
		type permOpt struct{ val, lbl string }
		var perms []permOpt
		if isIOS {
			perms = []permOpt{
				{"camera", tx.DevPermCamera()},
				{"microphone", tx.DevPermMicrophone()},
				{"photos", tx.DevPermPhotos()},
				{"contacts", tx.DevPermContacts()},
				{"calendar", tx.DevPermCalendar()},
				{"reminders", tx.DevPermReminders()},
				{"location", tx.DevPermLocation()},
				{"notifications", tx.DevPermNotifications()},
				{"motion", tx.DevPermMotion()},
				{"media-library", tx.DevPermMediaLibrary()},
				{"faceid", tx.DevPermFaceID()},
			}
		} else {
			perms = []permOpt{
				{"camera", tx.DevPermCamera()},
				{"microphone", tx.DevPermMicrophone()},
				{"photos", tx.DevPermPhotos()},
				{"contacts", tx.DevPermContacts()},
				{"calendar", tx.DevPermCalendar()},
				{"location", tx.DevPermLocation()},
				{"notifications", tx.DevPermNotifications()},
				{"motion", tx.DevPermPhysicalActivity()},
			}
		}
		validPerm := false
		for _, po := range perms {
			if po.val == activeSurf.devMenus.DevicePermSelected {
				validPerm = true
				break
			}
		}
		if !validPerm {
			activeSurf.devMenus.DevicePermSelected = "camera"
		}
		ui.TextInputBase(c.Key("dev-perm-app-"+activeSurf.ID), &activeSurf.devMenus.DevicePermAppDraft).
			Placeholder(tx.DevAppIDPlaceholder()).PlaceholderColor(tones.Tertiary).
			FillWidth().Height(25).Padding(0, 7).Radius(6).
			FontSize(11.5).TextColor(p.Text).Background(p.Canvas).Border(0.5, surf.PopoverBorder)

		ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
			for _, perm := range perms {
				pm := perm
				dc.pillBtn(c, "pm-"+pm.val, pm.lbl, activeSurf.devMenus.DevicePermSelected == pm.val, false, func() {
					activeSurf.devMenus.DevicePermSelected = pm.val
					a.invalidateAllWindows()
				})
			}
		})
		appID := strings.TrimSpace(activeSurf.devMenus.DevicePermAppDraft)
		ui.Row(c).FillWidth().Gap(5).Children(func() {
			dc.pillBtn(c, "pm-grant", tx.DevPermGrant(), false, busy || appID == "", func() {
				a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setPermission", AppID: appID, Permission: activeSurf.devMenus.DevicePermSelected, Decision: "grant"})
			})
			dc.pillBtn(c, "pm-revoke", tx.DevPermRevoke(), false, busy || appID == "", func() {
				a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setPermission", AppID: appID, Permission: activeSurf.devMenus.DevicePermSelected, Decision: "revoke"})
			})
			if isIOS {
				dc.pillBtn(c, "pm-reset", tx.DevPermReset(), false, busy || appID == "", func() {
					a.runDeviceDrawerAct(dc, kongproto.ActionInput{Type: "setPermission", AppID: appID, Permission: activeSurf.devMenus.DevicePermSelected, Decision: "reset"})
				})
			}
		})
	})

}

func (a *app) renderDeviceToolsIOSPushAndLogs(c *ui.Context, dc *deviceToolsDrawerCtx) {
	p, tones, surf, tx := dc.p, dc.tones, dc.surf, dc.tx
	activeSurf, fgApp, st, devKey, isIOS, busy := dc.activeSurf, dc.fgApp, dc.st, dc.devKey, dc.isIOS, dc.busy
	// 6. Push Notification (iOS only)
	if isIOS {
		dc.sectionTitle(c, tx.DevSectionPush())
		ui.Column(c).FillWidth().Padding(9).Radius(9).Gap(7).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
			hasFgApp := fgApp != nil && strings.TrimSpace(fgApp.ID) != ""
			ui.TextInputBase(c.Key("dev-push-in-"+activeSurf.ID), &activeSurf.devMenus.DevicePushDraft).
				Placeholder(tx.DevPushPlaceholder()).PlaceholderColor(tones.Tertiary).
				FillWidth().Height(25).Padding(0, 7).Radius(6).
				FontSize(11.5).TextColor(p.Text).Background(p.Canvas).Border(0.5, surf.PopoverBorder)
			dc.pillBtn(c, "push-send", tx.DevSendPush(), false, busy || !hasFgApp || strings.TrimSpace(activeSurf.devMenus.DevicePushDraft) == "", func() {
				if !hasFgApp {
					return
				}
				alert := strings.TrimSpace(activeSurf.devMenus.DevicePushDraft)
				a.runDeviceDrawerAct(dc, kongproto.ActionInput{
					Type:  "sendPush",
					AppID: strings.TrimSpace(fgApp.ID),
					Payload: map[string]any{
						"aps": map[string]any{"alert": alert, "sound": "default"},
					},
				})
			})
			if !hasFgApp {
				ui.Text(c, tx.DevPushOpenAppFirst()).FontSize(11).TextColor(tones.Tertiary)
			}
		})

		// 7. Collapsible Event Log (iOS)
		evBtn := ui.ButtonBase(c.Key("dev-evlog-tog-"+activeSurf.ID)).FillWidth().Height(26).Padding(0, 4).
			Gap(5).AlignItems(ui.Center).Justify(ui.Start).Label(tx.DevSectionEventLog())
		evBtn.Children(func() {
			if activeSurf.devMenus.DeviceEventLogOpen {
				kit.WSChevronDownIcon.ActionView(c, tones.Secondary)
			} else {
				kit.WSChevronRightIcon.ActionView(c, tones.Secondary)
			}
			ui.Text(c, tx.DevSectionEventLog()).FontSize(11).FontWeight(600).TextColor(tones.Secondary)
		})
		evBtn.OnClick(func() {
			activeSurf.devMenus.DeviceEventLogOpen = !activeSurf.devMenus.DeviceEventLogOpen
			a.evalDeviceWebView(activeSurf.devView.DeviceView, fmt.Sprintf("window.__kongDevice && window.__kongDevice.setEventLogOpen(%v)", activeSurf.devMenus.DeviceEventLogOpen))
			a.invalidateAllWindows()
		})

		if activeSurf.devMenus.DeviceEventLogOpen {
			logs := st.eventLogs[devKey]
			ui.Column(c).FillWidth().Padding(8).Radius(8).Gap(4).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
				if len(logs) == 0 {
					ui.Text(c, tx.DevEventLogEmpty()).FontSize(11).TextColor(tones.Tertiary)
				} else {
					start := 0
					if len(logs) > 25 {
						start = len(logs) - 25
					}
					for i := len(logs) - 1; i >= start; i-- {
						entry := logs[i]
						line := entry.Kind
						if entry.Summary != "" {
							line += " · " + entry.Summary
						}
						ui.Text(c, line).Font(a.monoFontFamily()).FontSize(10.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
					}
				}
			})
		}
	}
}
