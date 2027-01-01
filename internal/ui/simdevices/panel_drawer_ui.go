package simdevices

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type controlsRailArgs struct {
	t        *ui.Theme
	p        kit.Palette
	tones    ChatTones
	surf     kit.AgentSurfaceSpec
	tx       locales.Messages
	rpID     string
	surfID   string
	title    *string
	view     *SurfaceViewerState
	menus    *SurfaceToolsDraftState
	anchorID string
	sid      string
	threadID string
	target   func() TargetRef
	detail   func() *kongproto.DeviceDetail
	live     func() ViewerLiveState
	st       func() *ServerClientState
}

func closeAllRailMenus(menus *SurfaceToolsDraftState) {
	menus.DeviceMoreMenuOpen = false
	menus.DeviceTextSizeMenuOpen = false
	menus.DeviceRotateMenuOpen = false
}

type railActionBtnOpts struct {
	key      string
	label    string
	tip      string
	icon     kit.IconRef
	active   bool
	disabled bool
	onClick  func()
}

func renderRailActionButton(args controlsRailArgs, opts railActionBtnOpts) {
	tip := opts.tip
	if tip == "" {
		tip = opts.label
	}
	b := ui.ButtonBase().Key("dev-rail-"+args.surfID+"-"+opts.key).
		Style(s.Width(30), s.Height(30), s.Radius(8), s.Align(s.Center), s.Justify(s.Center)).Label(opts.label).Tooltip(tip).Disabled(opts.disabled)
	bOver := kit.Over(b)
	fg := live.Of(func() s.Color {
		switch {
		case opts.disabled:
			return args.tones.Tertiary.Alpha(0.45)
		case opts.active:
			return args.p.AccentOnContainer
		case bOver():
			return args.p.Text
		}
		return args.tones.Secondary
	})
	b.Style(live.Style(func() s.Attr {
		switch {
		case opts.disabled:
			return s.Of()
		case opts.active:
			return s.Background(args.p.AccentContainer)
		case bOver():
			return s.Background(args.p.Hover)
		}
		return s.Of()
	}))
	b.Children(func() {
		opts.icon.ActionView(fg)
	})
	b.OnClick(opts.onClick)
}

func (ctrl *Controller) renderRailPopovers(args controlsRailArgs) {
	p, tones, surf, tx := args.p, args.tones, args.surf, args.tx
	rpID, surfID, title, view, menus := args.rpID, args.surfID, args.title, args.view, args.menus
	anchorID := args.anchorID
	sid := args.sid
	threadID := args.threadID
	target := live.Of(args.target)
	detail := live.Of(args.detail)
	live.Show(func() bool { return menus.DeviceRotateMenuOpen }, func() {
		orients := []struct{ val, lbl string }{
			{"portrait", tx.DevOrientPortrait()},
			{"landscape_left", tx.DevOrientLandscapeLeft()},
			{"landscape_right", tx.DevOrientLandscapeRight()},
			{"portrait_upside_down", tx.DevOrientUpsideDown()},
		}
		ui.Column().Key("dev-pop-rot-"+surfID).Style(s.Position(s.Absolute), s.Right(54), s.Top(44), s.Width(164), s.Padding(5), s.Gap(2), s.Radius(11), s.Background(surf.PopoverBg), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder)).Children(func() {
			for _, item := range orients {
				o := item
				row := ui.ButtonBase().Key("dev-rot-"+surfID+"-"+o.val).Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 9), s.Radius(7), s.Align(s.Center), s.Justify(s.Start)).Label(o.lbl)
				row.Style(s.Hover(s.Background(surf.RowHover)))
				row.Children(func() {
					ui.Text(o.lbl).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.SingleLine(true))
				})
				row.OnClick(func() {
					menus.DeviceRotateMenuOpen = false
					ctrl.runActionAsync(sid, target().HostID, target().DeviceID, kongproto.ActionInput{
						Type:  "setOrientation",
						Value: o.val,
					})
				})
			}
		})
	})

	live.Show(func() bool { return menus.DeviceTextSizeMenuOpen }, func() {
		curTS := live.Of(func() string {
			if detail() != nil && detail().Settings.TextSize != "" {
				return detail().Settings.TextSize
			}
			return "default"
		})
		sizes := []struct{ val, lbl string }{
			{"small", tx.DevTextSizeSmall()},
			{"default", tx.DevTextSizeDefault()},
			{"large", tx.DevTextSizeLarge()},
			{"extra-large", tx.DevTextSizeExtraLarge()},
		}
		ui.Column().Key("dev-pop-ts-"+surfID).Style(s.Position(s.Absolute), s.Right(54), s.Top(120), s.Width(148), s.Padding(5), s.Gap(2), s.Radius(11), s.Background(surf.PopoverBg), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder)).Children(func() {
			for _, item := range sizes {
				sz := item
				sel := live.Of(func() bool { return curTS() == sz.val })
				row := ui.ButtonBase().Key("dev-ts-"+surfID+"-"+sz.val).Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 9), s.Radius(7), s.Gap(6), s.Align(s.Center), s.Justify(s.Start)).Label(sz.lbl)
				row.Style(s.When(sel, s.Background(p.AccentContainer.Alpha(0.6))))
				row.Style(s.When(live.Of(func() bool { return !sel() }), s.Hover(s.Background(surf.RowHover))))
				row.Children(func() {
					ui.Text(sz.lbl).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
					live.Show(sel, func() {
						kit.CheckIcon.ActionView(p.Accent)
					})
				})
				row.OnClick(func() {
					menus.DeviceTextSizeMenuOpen = false
					ctrl.runActionAsync(sid, target().HostID, target().DeviceID, kongproto.ActionInput{
						Type:  "setTextSize",
						Value: sz.val,
					})
				})
			}
		})
	})

	live.Show(func() bool { return menus.DeviceMoreMenuOpen }, func() {
		ui.Column().Key("dev-pop-more-"+surfID).Style(s.Position(s.Absolute), s.Right(54), s.Top(200), s.Width(196), s.Padding(5), s.Gap(2), s.Radius(11), s.Background(surf.PopoverBg), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder)).Children(func() {
			menuItem := func(key, lbl string, icon kit.IconRef, danger bool, onClick func()) {
				fg := p.Text
				icFg := tones.Secondary
				if danger {
					fg = p.Danger
					icFg = p.Danger
				}
				row := ui.ButtonBase().Key("dev-more-"+surfID+"-"+key).Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 9), s.Radius(7), s.Gap(7), s.Align(s.Center), s.Justify(s.Start)).Label(lbl)
				row.Style(s.Hover(s.Background(surf.RowHover)))
				row.Children(func() {
					icon.ActionView(icFg).Style(s.NoShrink(true))
					ui.Text(lbl).Style(s.FontSize(kit.FontLabel), s.TextColor(fg), s.SingleLine(true))
				})
				row.OnClick(onClick)
			}

			if ctrl.host.DesktopPlatform() {
				menuItem("float", tx.DevFloatOverChat(), kit.RDPiPIcon, false, func() {
					menus.DeviceMoreMenuOpen = false
					ctrl.openFloating(target(), threadID, anchorID)
					ctrl.host.CloseRightPanelSurface(rpID, surfID, true)
				})
			}
			menuItem("picker", tx.DevSwitchDevice(), kit.BackIcon, false, func() {
				menus.DeviceMoreMenuOpen = false
				ctrl.DetachSurfaceView(view)
				view.DeviceTarget = nil
				if title != nil {
					*title = tx.RpSurfaceDevice()
				}
				ctrl.host.InvalidateAllWindows()
			})
			menuItem("close-panel", tx.DevClosePanel(), kit.CloseIcon, false, func() {
				menus.DeviceMoreMenuOpen = false
				ctrl.closeSessionAsync(sid, threadID, target().HostID, target().DeviceID, false, nil)
				ctrl.host.CloseRightPanelSurface(rpID, surfID, false)
			})
			ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Margin(2, 4), s.Background(surf.HeaderHairline))
			menuItem("poweroff", tx.DevPowerOff(), kit.DevPowerIcon, true, func() {
				menus.DeviceMoreMenuOpen = false
				ctrl.DetachSurfaceView(view)
				view.DeviceTarget = nil
				if title != nil {
					*title = tx.RpSurfaceDevice()
				}
				ctrl.closeSessionAsync(sid, threadID, target().HostID, target().DeviceID, true, func() {
					ctrl.refreshListAsync(sid, kongproto.ListInput{})
				})
				ctrl.host.InvalidateAllWindows()
			})
		})
	})
}

func (ctrl *Controller) renderControlsRail(args controlsRailArgs) {
	surf, tx := args.surf, args.tx
	surfID := args.surfID
	view := args.view
	menus := args.menus
	sid := args.sid
	target := live.Of(args.target)
	detail := live.Of(args.detail)
	isAndroid := live.Of(func() bool { return target().Platform == kongproto.PlatformAndroid })
	isDarkDevice := live.Of(func() bool { return detail() != nil && detail().Settings.Appearance == "dark" })
	phoneDisabledReason := live.Of(func() string {
		switch {
		case args.live().MjpegMode:
			return tx.Dev3DDisabledMJPEG()
		case view.DeviceAxOverlay:
			return tx.Dev3DDisabledAX()
		}
		return ""
	})
	is3D := live.Of(func() bool { return view.DevicePresentation != "flat" && phoneDisabledReason() == "" })
	railBtn := func(key, label, tip string, icon kit.IconRef, active, disabled bool, onClick func()) {
		renderRailActionButton(args, railActionBtnOpts{
			key: key, label: label, tip: tip, icon: icon, active: active, disabled: disabled, onClick: onClick,
		})
	}

	ui.Column().Key("dev-rail-"+surfID).Style(s.Position(s.Absolute), s.Right(10), s.Top(14), s.Padding(5), s.Gap(3), s.Radius(12), s.Align(s.Center), s.Background(surf.PopoverBg), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder)).Children(func() {
		railBtn("home", tx.DevActHome(), "", kit.DevHomeIcon, false, false, func() {
			closeAllRailMenus(menus)
			ctrl.EvalWebView(view.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("home")`)
		})

		live.Show(isAndroid, func() {
			railBtn("back", tx.DevActBack(), "", kit.BackIcon, false, false, func() {
				closeAllRailMenus(menus)
				ctrl.EvalWebView(view.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("back")`)
			})
			railBtn("recents", tx.DevActRecents(), "", kit.DevRecentsIcon, false, false, func() {
				closeAllRailMenus(menus)
				ctrl.EvalWebView(view.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("recents")`)
			})
		})

		live.View(func() {
			railBtn("rotate", tx.DevActRotate(), "", kit.DevRotateIcon, live.Read(func() bool { return menus.DeviceRotateMenuOpen }), false, func() {
				if !isAndroid() {
					closeAllRailMenus(menus)
					ctrl.EvalWebView(view.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("rotate")`)
					return
				}
				was := menus.DeviceRotateMenuOpen
				closeAllRailMenus(menus)
				menus.DeviceRotateMenuOpen = !was
				ctrl.host.InvalidateAllWindows()
			})
		})

		ui.Box().Style(s.Width(20), s.Height(0.5), s.Margin(2, 0), s.Background(surf.HeaderHairline))

		appIcon, appTip, nextApp := live.Three(func() (kit.IconRef, string, string) {
			appIcon, appTip, nextApp := kit.DevMoonIcon, tx.DevActDarkAppearance(), "dark"
			if isDarkDevice() {
				appIcon, appTip, nextApp = kit.RDHDRIcon, tx.DevActLightAppearance(), "light"
			}
			return appIcon, appTip, nextApp
		})
		live.View(func() {
			railBtn("appearance", live.Read(appTip), "", live.Read(appIcon), live.Read(isDarkDevice), false, func() {
				closeAllRailMenus(menus)
				ctrl.runActionAsync(sid, target().HostID, target().DeviceID, kongproto.ActionInput{
					Type:  "setAppearance",
					Value: nextApp(),
				})
			})
			railBtn("textsize", tx.DevActTextSize(), "", kit.DevTextSizeIcon, live.Read(func() bool { return menus.DeviceTextSizeMenuOpen }), false, func() {
				was := menus.DeviceTextSizeMenuOpen
				closeAllRailMenus(menus)
				menus.DeviceTextSizeMenuOpen = !was
				ctrl.host.InvalidateAllWindows()
			})
			railBtn("tools", tx.DevToolsTitle(), "", kit.SettingsIcon, live.Read(func() bool { return view.DeviceToolsOpen }), false, func() {
				closeAllRailMenus(menus)
				view.DeviceToolsOpen = !view.DeviceToolsOpen
				if view.DeviceToolsOpen {
					ctrl.RefreshDetailAsync(sid, target().HostID, target().DeviceID, true)
				}
				ctrl.host.InvalidateAllWindows()
			})
			railBtn("screenshot", tx.DevActScreenshot(), "", kit.RDCameraIcon, false, live.Read(func() bool { return view.DeviceScreenshotBusy }), func() {
				closeAllRailMenus(menus)
				view.DeviceScreenshotBusy = true
				ctrl.host.InvalidateAllWindows()
				ctrl.saveScreenshotAsync(sid, target().HostID, target().DeviceID, target().Name, func() {
					view.DeviceScreenshotBusy = false
				})
			})
			railBtn("more", tx.DevActMore(), "", kit.RDMoreIcon, live.Read(func() bool { return menus.DeviceMoreMenuOpen }), false, func() {
				was := menus.DeviceMoreMenuOpen
				closeAllRailMenus(menus)
				menus.DeviceMoreMenuOpen = !was
				ctrl.host.InvalidateAllWindows()
			})
		})

		ui.Box().Style(s.Width(20), s.Height(0.5), s.Margin(2, 0), s.Background(surf.HeaderHairline))

		view3DTip := live.Of(func() string { return firstNonEmpty(phoneDisabledReason(), tx.DevView3D()) })
		live.View(func() {
			railBtn("view3d", tx.DevView3D(), live.Read(view3DTip), kit.DevCube3DIcon, live.Read(is3D), live.Read(func() bool { return phoneDisabledReason() != "" }), func() {
				closeAllRailMenus(menus)
				view.DevicePresentation = "phone"
				ctrl.EvalWebView(view.DeviceView, `window.__kongDevice && window.__kongDevice.setPresentation("phone")`)
				ctrl.host.InvalidateAllWindows()
			})
			railBtn("viewflat", tx.DevViewFlat(), "", kit.RDResolutionIcon, live.Read(func() bool { return !is3D() }), false, func() {
				closeAllRailMenus(menus)
				view.DevicePresentation = "flat"
				ctrl.EvalWebView(view.DeviceView, `window.__kongDevice && window.__kongDevice.setPresentation("flat")`)
				ctrl.host.InvalidateAllWindows()
			})
		})

		live.Show(is3D, func() {
			railBtn("reset3d", tx.DevReset3DView(), "", kit.ImgEditResetIcon, false, false, func() {
				closeAllRailMenus(menus)
				ctrl.EvalWebView(view.DeviceView, `window.__kongDevice && window.__kongDevice.resetView()`)
			})
		})
	})

	ctrl.renderRailPopovers(args)
}

// DetachSurfaceView destroys the WebView owned by view and clears tracked viewer state.
func (ctrl *Controller) DetachSurfaceView(view *SurfaceViewerState) {
	if ctrl == nil || view == nil {
		return
	}
	if view.DeviceView != nil && !view.DeviceView.IsDestroyed() {
		view.DeviceView.Destroy()
	}
	view.DeviceView = nil
	view.DeviceViewURL = ""
	view.DeviceViewPaused = false
	if view.DeviceViewID != "" {
		delete(ctrl.viewerState, view.DeviceViewID)
		delete(ctrl.viewerTargetByID, view.DeviceViewID)
		view.DeviceViewID = ""
	}
}

func (ctrl *Controller) renderToolsDrawer(args panelArgs) {
	live.View(func() {
		t := args.t
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		surfID := args.surfID
		view := args.view
		menus := args.menus
		sid := args.sid
		target := live.Of(args.target)
		detail := live.Of(args.detail)
		fgApp := live.Of(args.fgApp)
		st := live.Of(args.st)
		devKey := live.Of(func() string { return target().HostID + "\x00" + target().DeviceID })
		dc := &toolsDrawerCtx{
			t: t, p: p, tones: tones, surf: surf, tx: tx,
			surfID: surfID, view: view, menus: menus, sid: sid, devKey: live.Read(devKey),
			target: target, detail: detail, fgApp: fgApp, st: st,
			isIOS: live.Of(func() bool { return target().Platform == kongproto.PlatformIOS }),
			busy:  live.Of(func() bool { return st().actionBusy[devKey()] }),
		}

		ui.Column().Key("dev-tools-"+surfID).Style(s.Width(272), s.Height(s.Fill), s.NoShrink(true), s.Background(p.Canvas)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(34), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(tx.DevToolsTitle()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
				live.Show(func() bool { return dc.busy() || st().detailLoading[devKey()] }, func() {
					kit.RenderPixelOrbitSpinner(12, t.Dark, p, kit.MotionContextDisabled())
				})
				refBtn := ui.ButtonBase().Key("dev-tools-ref-"+surfID).Style(s.Width(22), s.Height(22), s.Radius(5), s.Align(s.Center), s.Justify(s.Center)).
					Label(tx.ExplorerRefresh()).Tooltip(tx.ExplorerRefresh())
				refBtn.Style(s.Hover(s.Background(p.Hover)))
				refBtn.Children(func() { kit.RefreshIcon.ActionView(tones.Secondary) })
				refBtn.OnClick(func() {
					ctrl.RefreshDetailAsync(sid, target().HostID, target().DeviceID, true)
				})
				clsBtn := ui.ButtonBase().Key("dev-tools-cls-"+surfID).Style(s.Width(22), s.Height(22), s.Radius(5), s.Align(s.Center), s.Justify(s.Center)).
					Label(tx.RpTabClose()).Tooltip(tx.RpTabClose())
				clsBtn.Style(s.Hover(s.Background(p.Hover)))
				clsBtn.Children(func() { kit.CloseIcon.ActionView(tones.Secondary) })
				clsBtn.OnClick(func() {
					view.DeviceToolsOpen = false
					ctrl.host.InvalidateAllWindows()
				})
			})
			if surf.HeaderHairline.A > 0 {
				ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.NoShrink(true), s.Background(surf.HeaderHairline))
			}

			ui.ScrollView().Key("dev-tools-scroll-"+surfID).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).
				TrackScroll(&menus.DeviceToolsScroll).ScrollbarAxes(false, true).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(10), s.Gap(10)).Children(func() {
					live.View(func() {
						if errMsg := live.Read(func() string { return st().actionErr[devKey()] }); errMsg != "" {
							ui.Box().Style(s.Width(s.Fill), s.Padding(7, 9), s.Radius(7), s.Background(p.DangerContainer)).Children(func() {
								ui.Text(errMsg).Style(s.FontSize(kit.FontCaption), s.TextColor(p.DangerOnContainer)).Selectable()
							})
						} else if live.Read(func() bool { return detail() == nil }) {
							ui.Row().Style(s.Width(s.Fill), s.Padding(4, 2), s.Gap(7), s.Align(s.Center)).Children(func() {
								kit.RenderPixelOrbitSpinner(12, t.Dark, p, kit.MotionContextDisabled())
								ui.Text(tx.DevReadingSettings()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary))
							})
						}
						if hostDiag := live.Read(func() string { return strings.TrimSpace(st().state.HostStatuses[target().HostID].Detail) }); hostDiag != "" {
							dc.sectionTitle(tx.DevSectionHostDiagnostics())
							ui.Box().Style(s.Width(s.Fill), s.Padding(9), s.Radius(9), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder.Alpha(0.5))).Children(func() {
								ui.Text(hostDiag).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary)).Selectable()
							})
						}
					})
					ctrl.renderToolsAppSection(dc)
					ctrl.renderToolsSimSettingsSection(dc)
					ctrl.renderToolsLocationSection(dc)
					ctrl.renderToolsPermissionsSection(dc)
					ctrl.renderToolsIOSPushAndLogs(dc)
				})
			})
		})
	})
}

func boolPtrVal(b *bool) bool {
	return b != nil && *b
}
