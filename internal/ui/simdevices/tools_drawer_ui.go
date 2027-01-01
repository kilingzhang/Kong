package simdevices

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/nodebridge"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type toolsDrawerCtx struct {
	t      *ui.Theme
	p      kit.Palette
	tones  ChatTones
	surf   kit.AgentSurfaceSpec
	tx     locales.Messages
	surfID string
	view   *SurfaceViewerState
	menus  *SurfaceToolsDraftState
	sid    string
	devKey string
	target func() TargetRef
	detail func() *kongproto.DeviceDetail
	fgApp  func() *kongproto.ForegroundApp
	st     func() *ServerClientState
	isIOS  func() bool
	busy   func() bool
}

func (ctrl *Controller) runDrawerAct(dc *toolsDrawerCtx, in kongproto.ActionInput) {
	ctrl.runActionAsync(dc.sid, dc.target().HostID, dc.target().DeviceID, in)
}

func (dc *toolsDrawerCtx) sectionTitle(lbl string) {
	ui.Text(lbl).Style(style.FontSize(kit.FontCaption), style.FontWeight(kit.WeightStrong), style.TextColor(dc.tones.Secondary), style.Margin(4, 0, 0, 0))
}

func (dc *toolsDrawerCtx) pillBtn(key, lbl string, selected, disabled bool, onClick func()) {
	bg := dc.surf.SegmentTrackBg
	fg := dc.p.Text
	if selected {
		bg = dc.p.AccentContainer
		fg = dc.p.AccentOnContainer
	}
	b := ui.ButtonBase().Key("dev-tool-"+dc.surfID+"-"+key).Style(style.Height(24), style.Padding(0, 8), style.Radius(6), style.Align(style.Center), style.Justify(style.Center), style.Background(bg)).Label(lbl).Disabled(disabled)
	b.Children(func() {
		ui.Text(lbl).Style(style.FontSize(kit.FontCaption), style.FontWeight(kit.WeightMedium), style.TextColor(fg), style.SingleLine(true))
	})
	b.OnClick(onClick)
}

func (dc *toolsDrawerCtx) toggleRow(key, lbl string, val bool, onChange func(bool)) {
	v := live.Copy(func() bool { return val })
	ui.Row().Key("dev-togrow-"+dc.surfID+"-"+key).Style(style.Width(style.Fill), style.MinHeight(28), style.Gap(8), style.Align(style.Center)).Children(func() {
		ui.Text(lbl).Style(style.FontSize(kit.FontLabel), style.TextColor(dc.p.Text), style.Grow(1), style.SingleLine(true), style.Ellipsis("…"))
		sw := kit.SettingsSwitch(v).Key("dev-tog-" + dc.surfID + "-" + key).Label(lbl).Disabled(dc.busy)
		sw.OnChange(func() { onChange(v.Get()) })
	})
}

func (ctrl *Controller) renderToolsAppSection(dc *toolsDrawerCtx) {
	p, tones, surf, tx := dc.p, dc.tones, dc.surf, dc.tx
	surfID := dc.surfID
	menus := dc.menus
	fgApp := live.Of(func() *kongproto.ForegroundApp { return dc.fgApp() })
	busy := live.Of(func() bool { return dc.busy() })
	// 1. App section
	dc.sectionTitle(tx.DevSectionApp())
	ui.Column().Style(style.Width(style.Fill), style.Padding(9), style.Radius(9), style.Gap(7), style.Background(p.SurfaceSubtle), style.BorderWidth(0.5), style.BorderColor(surf.PopoverBorder.Alpha(0.5))).Children(func() {
		live.Show(func() bool { return fgApp() != nil && fgApp().ID != "" }, func() {
			fgTitle := live.Of(func() string { return firstNonEmpty(fgApp().Name, fgApp().ID) })
			ui.Text(fgTitle).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true), style.Ellipsis("…"))
			live.Show(func() bool { return fgApp().ID != fgTitle() }, func() {
				ui.Text(live.Of(func() string { return fgApp().ID })).Style(live.Style(func() style.Attr { return style.Font(ctrl.host.MonoFontFamily()) }), style.FontSize(kit.FontCaption), style.TextColor(tones.Tertiary), style.SingleLine(true), style.Ellipsis("…")).Selectable()
			})
			ui.Row().Style(style.Gap(6)).Children(func() {
				live.View(func() {
					dc.pillBtn("relaunch", tx.DevRelaunchApp(), false, live.Read(busy), func() {
						ctrl.runDrawerAct(dc, kongproto.ActionInput{Type: "relaunchApp", AppID: fgApp().ID})
					})
					dc.pillBtn("terminate", tx.DevTerminateApp(), false, live.Read(busy), func() {
						ctrl.runDrawerAct(dc, kongproto.ActionInput{Type: "terminateApp", AppID: fgApp().ID})
					})
				})
			})
		}, func() {
			ui.Text(tx.DevNoForegroundApp()).Style(style.FontSize(kit.FontLabel), style.TextColor(tones.Tertiary))
		})

		// Open URL
		ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
			inp := kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &menus.DeviceURLDraft })))
			inp.
				Placeholder(tx.DevOpenURLPlaceholder()).Key("dev-url-in-"+surfID).
				Style(style.PlaceholderColor(tones.Tertiary), style.Grow(1), style.MinWidth(0), style.Height(25), style.Padding(0, 7), style.Radius(6), style.FontSize(kit.FontLabel), style.TextColor(p.Text), style.Background(p.Canvas), style.BorderWidth(0.5), style.BorderColor(surf.PopoverBorder))
			submitURL := func() {
				if u := strings.TrimSpace(menus.DeviceURLDraft); u != "" {
					ctrl.runDrawerAct(dc, kongproto.ActionInput{Type: "openUrl", URL: u})
				}
			}
			inp.OnSubmit(submitURL)
			live.View(func() {
				dc.pillBtn("open-url", tx.DevOpen(), false, live.Read(func() bool { return busy() || strings.TrimSpace(menus.DeviceURLDraft) == "" }), submitURL)
			})
		})

		// Launch App
		ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
			inp := kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &menus.DeviceLaunchAppDraft })))
			inp.
				Placeholder(tx.DevAppIDPlaceholder()).Key("dev-launch-in-"+surfID).
				Style(style.PlaceholderColor(tones.Tertiary), style.Grow(1), style.MinWidth(0), style.Height(25), style.Padding(0, 7), style.Radius(6), style.FontSize(kit.FontLabel), style.TextColor(p.Text), style.Background(p.Canvas), style.BorderWidth(0.5), style.BorderColor(surf.PopoverBorder))
			submitApp := func() {
				if id := strings.TrimSpace(menus.DeviceLaunchAppDraft); id != "" {
					ctrl.runDrawerAct(dc, kongproto.ActionInput{Type: "launchApp", AppID: id})
				}
			}
			inp.OnSubmit(submitApp)
			live.View(func() {
				dc.pillBtn("launch-app", tx.DevLaunchApp(), false, live.Read(func() bool { return busy() || strings.TrimSpace(menus.DeviceLaunchAppDraft) == "" }), submitApp)
			})
		})
	})
}

// settings are those of the device as it last told them.
func (dc *toolsDrawerCtx) settings() kongproto.DeviceSettings {
	if d := dc.detail(); d != nil {
		return d.Settings
	}
	return kongproto.DeviceSettings{}
}

// toolsBox is the ground that the lines of a section lie on.
func (dc *toolsDrawerCtx) toolsBox(gap float32) ui.Element {
	return ui.Column().Style(style.Width(style.Fill), style.Padding(9), style.Radius(9), style.Gap(gap), style.Background(dc.p.SurfaceSubtle), style.BorderWidth(0.5), style.BorderColor(dc.surf.PopoverBorder.Alpha(0.5)))
}

// drawerChoice is a setting of the device with a few values.
type drawerChoice struct {
	title, key, act string
	// beside puts the values into the line of the title.
	beside bool
	now    func() string
	values []drawerValue
}

type drawerValue struct{ value, label string }

func (ctrl *Controller) drawerChoice(dc *toolsDrawerCtx, c drawerChoice) {
	pills := func() {
		for _, v := range c.values {
			live.From(func() bool { return c.now() == v.value }, func(on bool) {
				live.From(dc.busy, func(busy bool) {
					dc.pillBtn(c.key+v.value, v.label, on, busy, func() {
						ctrl.runDrawerAct(dc, kongproto.ActionInput{Type: c.act, Value: v.value})
					})
				})
			})
		}
	}
	if c.beside {
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Text(c.title).Style(style.FontSize(kit.FontLabel), style.TextColor(dc.tones.Secondary), style.Grow(1))
			pills()
		})
		return
	}
	ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
		ui.Text(c.title).Style(style.FontSize(kit.FontLabel), style.TextColor(dc.tones.Secondary))
		ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Wrap(true)).Children(pills)
	})
}

// drawerToggle is a setting of the device that is on or off.
func (ctrl *Controller) drawerToggle(dc *toolsDrawerCtx, key, label, setting string, now func() bool) {
	live.From(now, func(on bool) {
		dc.toggleRow(key, label, on, func(v bool) {
			ctrl.runDrawerAct(dc, kongproto.ActionInput{Type: "setToggle", Setting: setting, BoolValue: &v})
		})
	})
}

// renderToolsSimSettingsSection is what the simulator or emulator can be set to.
func (ctrl *Controller) renderToolsSimSettingsSection(dc *toolsDrawerCtx) {
	tx := dc.tx
	live.From(dc.isIOS, func(ios bool) {
		title := tx.DevSectionEmulator()
		if ios {
			title = tx.DevSectionSimulator()
		}
		dc.sectionTitle(title)
		dc.toolsBox(8).Children(func() {
			ctrl.drawerChoice(dc, drawerChoice{
				title: tx.DevAppearanceLabel(), key: "app-", act: "setAppearance", beside: true, now: func() string { return dc.settings().Appearance },
				values: []drawerValue{{"light", tx.SchemeLight()}, {"dark", tx.SchemeDark()}},
			})
			ctrl.drawerChoice(dc, drawerChoice{
				title: tx.DevActTextSize(), key: "ts-", act: "setTextSize", now: func() string { return kit.FirstNonEmptyString(dc.settings().TextSize, "default") },
				values: []drawerValue{{"small", tx.DevTextSizeSmall()}, {"default", tx.DevTextSizeDefault()}, {"large", tx.DevTextSizeLarge()}, {"extra-large", tx.DevTextSizeExtraLarge()}},
			})
			if ios {
				ctrl.simulatorSettings(dc)
			} else {
				ctrl.emulatorSettings(dc)
			}
		})
	})
	ctrl.accessibilityOverlay(dc)
}

func (ctrl *Controller) simulatorSettings(dc *toolsDrawerCtx) {
	tx := dc.tx
	ctrl.drawerChoice(dc, drawerChoice{
		title: tx.DevLiquidGlassLabel(), key: "lg-", act: "setLiquidGlass", beside: true, now: func() string { return dc.settings().LiquidGlass },
		values: []drawerValue{{"clear", tx.DevLiquidGlassClear()}, {"tinted", tx.DevLiquidGlassTinted()}},
	})
	ctrl.drawerChoice(dc, drawerChoice{
		title: tx.DevColorFilterLabel(), key: "cf-", act: "setColorFilter", now: func() string { return kit.FirstNonEmptyString(dc.settings().ColorFilter, "none") },
		values: []drawerValue{
			{"none", tx.DevColorFilterNone()}, {"grayscale", tx.DevColorFilterGrayscale()}, {"red-green", tx.DevColorFilterRedGreen()},
			{"green-red", tx.DevColorFilterGreenRed()}, {"blue-yellow", tx.DevColorFilterBlueYellow()},
		},
	})
	ctrl.drawerToggle(dc, "reduce-motion", tx.DevOptReduceMotion(), "reduceMotion", func() bool { return boolPtrVal(dc.settings().ReduceMotion) })
	ctrl.drawerToggle(dc, "inc-contrast", tx.DevOptIncreaseContrast(), "increaseContrast", func() bool { return boolPtrVal(dc.settings().IncreaseContrast) })
	ctrl.drawerToggle(dc, "red-transp", tx.DevOptReduceTransparency(), "reduceTransparency", func() bool { return boolPtrVal(dc.settings().ReduceTransparency) })
	ctrl.drawerToggle(dc, "show-borders", tx.DevOptShowBorders(), "showBorders", func() bool { return boolPtrVal(dc.settings().ShowBorders) })
	ctrl.drawerToggle(dc, "voiceover", tx.DevOptVoiceOver(), "voiceOver", func() bool { return boolPtrVal(dc.settings().VoiceOver) })
}

func (ctrl *Controller) emulatorSettings(dc *toolsDrawerCtx) {
	tx := dc.tx
	// The emulator does not tell how it is turned.
	ctrl.drawerChoice(dc, drawerChoice{
		title: tx.DevOrientationLabel(), key: "orient-", act: "setOrientation", now: func() string { return "" },
		values: []drawerValue{
			{"portrait", tx.DevOrientPortrait()}, {"landscape_left", tx.DevOrientLandscapeLeft()},
			{"portrait_upside_down", tx.DevOrientUpsideDown()}, {"landscape_right", tx.DevOrientLandscapeRight()},
		},
	})
	ctrl.drawerToggle(dc, "reduce-motion", tx.DevOptReduceMotion(), "reduceMotion", func() bool { return boolPtrVal(dc.settings().ReduceMotion) })
	ctrl.drawerToggle(dc, "network", tx.DevOptNetwork(), "networkEnabled", func() bool {
		on := dc.settings().NetworkEnabled
		return on == nil || *on
	})
}

// accessibilityOverlay shows what assistive technology sees over the picture.
func (ctrl *Controller) accessibilityOverlay(dc *toolsDrawerCtx) {
	tx, view := dc.tx, dc.view
	dc.sectionTitle(tx.DevSectionAccessibility())
	dc.toolsBox(6).Children(func() {
		on := live.Copy(func() bool { return view.DeviceAxOverlay })
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Text(tx.DevAxOverlayLabel()).Style(style.FontSize(kit.FontLabel), style.TextColor(dc.p.Text), style.Grow(1))
			kit.SettingsSwitch(on).Key("dev-ax-sw-" + dc.surfID).Label(tx.DevAxOverlayLabel()).OnChange(func() {
				view.DeviceAxOverlay = on.Get()
				ctrl.EvalWebView(view.DeviceView, fmt.Sprintf("window.__kongDevice && window.__kongDevice.setAxOverlay(%v)", on.Get()))
				ctrl.host.InvalidateAllWindows()
			})
		})
	})
}

func (ctrl *Controller) renderToolsLocationSection(dc *toolsDrawerCtx) {
	p, tones, surf, tx := dc.p, dc.tones, dc.surf, dc.tx
	surfID := dc.surfID
	menus := dc.menus
	isIOS := live.Of(func() bool { return dc.isIOS() })
	busy := live.Of(func() bool { return dc.busy() })
	// 4. Location
	dc.sectionTitle(tx.DevSectionLocation())
	ui.Column().Style(style.Width(style.Fill), style.Padding(9), style.Radius(9), style.Gap(7), style.Background(p.SurfaceSubtle), style.BorderWidth(0.5), style.BorderColor(surf.PopoverBorder.Alpha(0.5))).Children(func() {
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
		ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Wrap(true)).Children(func() {
			for _, pr := range presets {
				item := pr
				live.View(func() {
					dc.pillBtn("loc-"+item.key, item.label, false, live.Read(busy), func() {
						menus.DeviceLatDraft = strconv.FormatFloat(item.lat, 'f', 4, 64)
						menus.DeviceLngDraft = strconv.FormatFloat(item.lng, 'f', 4, 64)
						ctrl.runDrawerAct(dc, kongproto.ActionInput{Type: "setLocation", Latitude: item.lat, Longitude: item.lng})
					})
				})
			}
		})
		ui.Row().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
			ui.TextInputBase(live.Field(func() *string { return &menus.DeviceLatDraft })).
				Placeholder("Lat").Key("dev-lat-in-"+surfID).
				Style(style.PlaceholderColor(tones.Tertiary), style.Grow(1), style.MinWidth(0), style.Height(25), style.Padding(0, 7), style.Radius(6), style.FontSize(kit.FontLabel), style.TextColor(p.Text), style.Background(p.Canvas), style.BorderWidth(0.5), style.BorderColor(surf.PopoverBorder))
			ui.TextInputBase(live.Field(func() *string { return &menus.DeviceLngDraft })).
				Placeholder("Lng").Key("dev-lng-in-"+surfID).
				Style(style.PlaceholderColor(tones.Tertiary), style.Grow(1), style.MinWidth(0), style.Height(25), style.Padding(0, 7), style.Radius(6), style.FontSize(kit.FontLabel), style.TextColor(p.Text), style.Background(p.Canvas), style.BorderWidth(0.5), style.BorderColor(surf.PopoverBorder))
		})
		parsedLat, errLat := live.Two(func() (float64, error) { return strconv.ParseFloat(strings.TrimSpace(menus.DeviceLatDraft), 64) })
		parsedLng, errLng := live.Two(func() (float64, error) { return strconv.ParseFloat(strings.TrimSpace(menus.DeviceLngDraft), 64) })
		validLoc := live.Of(func() bool {
			return errLat() == nil && errLng() == nil && parsedLat() >= -90 && parsedLat() <= 90 && parsedLng() >= -180 && parsedLng() <= 180
		})
		ui.Row().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
			live.View(func() {
				dc.pillBtn("loc-set", tx.DevSetLocation(), false, live.Read(func() bool { return busy() || !validLoc() }), func() {
					if validLoc() {
						ctrl.runDrawerAct(dc, kongproto.ActionInput{Type: "setLocation", Latitude: parsedLat(), Longitude: parsedLng()})
					}
				})
			})
			live.Show(isIOS, func() {
				live.View(func() {
					dc.pillBtn("loc-clear", tx.DevClearLocation(), false, live.Read(busy), func() {
						menus.DeviceLatDraft = ""
						menus.DeviceLngDraft = ""
						ctrl.runDrawerAct(dc, kongproto.ActionInput{Type: "clearLocation"})
					})
				})
			})
		})
	})
}

func (ctrl *Controller) renderToolsPermissionsSection(dc *toolsDrawerCtx) {
	p, tones, surf, tx := dc.p, dc.tones, dc.surf, dc.tx
	surfID := dc.surfID
	menus := dc.menus
	fgApp := live.Of(func() *kongproto.ForegroundApp { return dc.fgApp() })
	isIOS := live.Of(func() bool { return dc.isIOS() })
	busy := live.Of(func() bool { return dc.busy() })
	// 5. Permissions
	dc.sectionTitle(tx.DevSectionPermissions())
	ui.Column().Style(style.Width(style.Fill), style.Padding(9), style.Radius(9), style.Gap(7), style.Background(p.SurfaceSubtle), style.BorderWidth(0.5), style.BorderColor(surf.PopoverBorder.Alpha(0.5))).Children(func() {
		live.Sync(func() {
			if menus.DevicePermAppDraft == "" && fgApp() != nil && fgApp().ID != "" {
				menus.DevicePermAppDraft = fgApp().ID
			}
		})
		type permOpt struct{ val, lbl string }
		perms := live.Of(func() []permOpt {
			if isIOS() {
				return []permOpt{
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
			}
			return []permOpt{
				{"camera", tx.DevPermCamera()},
				{"microphone", tx.DevPermMicrophone()},
				{"photos", tx.DevPermPhotos()},
				{"contacts", tx.DevPermContacts()},
				{"calendar", tx.DevPermCalendar()},
				{"location", tx.DevPermLocation()},
				{"notifications", tx.DevPermNotifications()},
				{"motion", tx.DevPermPhysicalActivity()},
			}
		})
		validPerm := live.Of(func() bool {
			validPerm := false
			for _, po := range perms() {
				if po.val == menus.DevicePermSelected {
					validPerm = true
					break
				}
			}
			return validPerm
		})
		live.Sync(func() {
			if !validPerm() {
				menus.DevicePermSelected = "camera"
			}
		})
		kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &menus.DevicePermAppDraft }))).
			Placeholder(tx.DevAppIDPlaceholder()).Key("dev-perm-app-"+surfID).
			Style(style.PlaceholderColor(tones.Tertiary), style.Width(style.Fill), style.Height(25), style.Padding(0, 7), style.Radius(6), style.FontSize(kit.FontLabel), style.TextColor(p.Text), style.Background(p.Canvas), style.BorderWidth(0.5), style.BorderColor(surf.PopoverBorder))

		ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Wrap(true)).Children(func() {
			live.View(func() {
				for _, perm := range live.Read(perms) {
					pm := perm
					live.View(func() {
						dc.pillBtn("pm-"+pm.val, pm.lbl, live.Read(func() bool { return menus.DevicePermSelected == pm.val }), false, func() {
							menus.DevicePermSelected = pm.val
							ctrl.host.InvalidateAllWindows()
						})
					})
				}
			})
		})
		appID := live.Of(func() string { return strings.TrimSpace(menus.DevicePermAppDraft) })
		ui.Row().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
			live.View(func() {
				dc.pillBtn("pm-grant", tx.DevPermGrant(), false, live.Read(func() bool { return busy() || appID() == "" }), func() {
					ctrl.runDrawerAct(dc, kongproto.ActionInput{Type: "setPermission", AppID: appID(), Permission: menus.DevicePermSelected, Decision: "grant"})
				})
				dc.pillBtn("pm-revoke", tx.DevPermRevoke(), false, live.Read(func() bool { return busy() || appID() == "" }), func() {
					ctrl.runDrawerAct(dc, kongproto.ActionInput{Type: "setPermission", AppID: appID(), Permission: menus.DevicePermSelected, Decision: "revoke"})
				})
			})
			live.Show(isIOS, func() {
				live.View(func() {
					dc.pillBtn("pm-reset", tx.DevPermReset(), false, live.Read(func() bool { return busy() || appID() == "" }), func() {
						ctrl.runDrawerAct(dc, kongproto.ActionInput{Type: "setPermission", AppID: appID(), Permission: menus.DevicePermSelected, Decision: "reset"})
					})
				})
			})
		})
	})
}

func (ctrl *Controller) renderToolsIOSPushAndLogs(dc *toolsDrawerCtx) {
	p, tones, surf, tx := dc.p, dc.tones, dc.surf, dc.tx
	surfID := dc.surfID
	view := dc.view
	menus := dc.menus
	fgApp := live.Of(func() *kongproto.ForegroundApp { return dc.fgApp() })
	st := live.Of(func() *ServerClientState { return dc.st() })
	devKey := dc.devKey
	isIOS := live.Of(func() bool { return dc.isIOS() })
	busy := live.Of(func() bool { return dc.busy() })
	// 6. Push Notification (iOS only)
	live.Show(isIOS, func() {
		dc.sectionTitle(tx.DevSectionPush())
		ui.Column().Style(style.Width(style.Fill), style.Padding(9), style.Radius(9), style.Gap(7), style.Background(p.SurfaceSubtle), style.BorderWidth(0.5), style.BorderColor(surf.PopoverBorder.Alpha(0.5))).Children(func() {
			hasFgApp := live.Of(func() bool { return fgApp != nil && strings.TrimSpace(fgApp().ID) != "" })
			ui.TextInputBase(live.Field(func() *string { return &menus.DevicePushDraft })).
				Placeholder(tx.DevPushPlaceholder()).Key("dev-push-in-"+surfID).
				Style(style.PlaceholderColor(tones.Tertiary), style.Width(style.Fill), style.Height(25), style.Padding(0, 7), style.Radius(6), style.FontSize(kit.FontLabel), style.TextColor(p.Text), style.Background(p.Canvas), style.BorderWidth(0.5), style.BorderColor(surf.PopoverBorder))
			live.View(func() {
				dc.pillBtn("push-send", tx.DevSendPush(), false, live.Read(func() bool { return busy() || !hasFgApp() || strings.TrimSpace(menus.DevicePushDraft) == "" }), func() {
					if !hasFgApp() {
						return
					}
					alert := strings.TrimSpace(menus.DevicePushDraft)
					ctrl.runDrawerAct(dc, kongproto.ActionInput{
						Type:  "sendPush",
						AppID: strings.TrimSpace(fgApp().ID),
						Payload: map[string]any{
							"aps": map[string]any{"alert": alert, "sound": "default"},
						},
					})
				})
			})
			live.Show(func() bool { return !hasFgApp() }, func() {
				ui.Text(tx.DevPushOpenAppFirst()).Style(style.FontSize(kit.FontCaption), style.TextColor(tones.Tertiary))
			})
		})

		// 7. Collapsible Event Log (iOS)
		evBtn := ui.ButtonBase().Key("dev-evlog-tog-"+surfID).Style(style.Width(style.Fill), style.Height(26), style.Padding(0, 4), style.Gap(5), style.Align(style.Center), style.Justify(style.Start)).Label(tx.DevSectionEventLog())
		evBtn.Children(func() {
			live.Show(func() bool { return menus.DeviceEventLogOpen }, func() {
				kit.WSChevronDownIcon.ActionView(tones.Secondary)
			}, func() {
				kit.WSChevronRightIcon.ActionView(tones.Secondary)
			})
			ui.Text(tx.DevSectionEventLog()).Style(style.FontSize(kit.FontCaption), style.FontWeight(kit.WeightStrong), style.TextColor(tones.Secondary))
		})
		evBtn.OnClick(func() {
			menus.DeviceEventLogOpen = !menus.DeviceEventLogOpen
			ctrl.EvalWebView(view.DeviceView, fmt.Sprintf("window.__kongDevice && window.__kongDevice.setEventLogOpen(%v)", menus.DeviceEventLogOpen))
			ctrl.host.InvalidateAllWindows()
		})

		live.Show(func() bool { return menus.DeviceEventLogOpen }, func() {
			logs := live.Of(func() []nodebridge.DeviceEventLogEntry { return st().eventLogs[devKey] })
			ui.Column().Style(style.Width(style.Fill), style.Padding(8), style.Radius(8), style.Gap(4), style.Background(p.SurfaceSubtle), style.BorderWidth(0.5), style.BorderColor(surf.PopoverBorder.Alpha(0.5))).Children(func() {
				live.Show(func() bool { return len(logs()) == 0 }, func() {
					ui.Text(tx.DevEventLogEmpty()).Style(style.FontSize(kit.FontCaption), style.TextColor(tones.Tertiary))
				}, func() {
					start := live.Of(func() int {
						if len(logs()) > 25 {
							return len(logs()) - 25
						}
						return 0
					})
					for i := live.Read(func() int { return len(logs()) - 1 }); i >= live.Read(start); i-- {
						entry := live.Of(func() nodebridge.DeviceEventLogEntry { return logs()[i] })
						line := live.Of(func() string {
							line := entry().Kind
							if entry().Summary != "" {
								line += " · " + entry().Summary
							}
							return line
						})
						ui.Text(line).Style(live.Style(func() style.Attr { return style.Font(ctrl.host.MonoFontFamily()) }), style.FontSize(kit.FontCaption), style.TextColor(tones.Secondary), style.SingleLine(true), style.Ellipsis("…"))
					}
				})
			})
		})
	})
}
