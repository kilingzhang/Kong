package simdevices

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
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
	target   TargetRef
	detail   *kongproto.DeviceDetail
	live     ViewerLiveState
	st       *ServerClientState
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

func renderRailActionButton(c *ui.Context, args controlsRailArgs, opts railActionBtnOpts) {
	tip := opts.tip
	if tip == "" {
		tip = opts.label
	}
	b := ui.ButtonBase(c.Key("dev-rail-"+args.surfID+"-"+opts.key)).
		Size(30, 30).Radius(8).Center().Label(opts.label).Tooltip(tip).Disabled(opts.disabled)
	fg := args.tones.Secondary
	if opts.disabled {
		fg = args.tones.Tertiary.Alpha(0.45)
	} else if opts.active {
		b.Background(args.p.AccentContainer)
		fg = args.p.AccentOnContainer
	} else if b.Hovered() {
		b.Background(args.p.Hover)
		fg = args.p.Text
	}
	b.Children(func() {
		opts.icon.ActionView(c, fg)
	})
	b.OnClick(opts.onClick)
}

func (ctrl *Controller) renderRailPopovers(c *ui.Context, args controlsRailArgs) {
	p, tones, surf, tx := args.p, args.tones, args.surf, args.tx
	rpID, surfID, title, view, menus := args.rpID, args.surfID, args.title, args.view, args.menus
	anchorID, sid, threadID, target, detail := args.anchorID, args.sid, args.threadID, args.target, args.detail
	if menus.DeviceRotateMenuOpen {
		orients := []struct{ val, lbl string }{
			{"portrait", tx.DevOrientPortrait()},
			{"landscape_left", tx.DevOrientLandscapeLeft()},
			{"landscape_right", tx.DevOrientLandscapeRight()},
			{"portrait_upside_down", tx.DevOrientUpsideDown()},
		}
		ui.Column(c.Key("dev-pop-rot-"+surfID)).Absolute().Right(54).Top(44).Width(164).
			Padding(5).Gap(2).Radius(11).Background(surf.PopoverBg).Border(0.5, surf.PopoverBorder).Children(func() {
			for _, item := range orients {
				o := item
				row := ui.ButtonBase(c.Key("dev-rot-"+surfID+"-"+o.val)).FillWidth().Height(28).
					Padding(0, 9).Radius(7).AlignItems(ui.Center).Justify(ui.Start).Label(o.lbl)
				if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					ui.Text(c, o.lbl).FontSize(kit.FontLabel).TextColor(p.Text).SingleLine()
				})
				row.OnClick(func() {
					menus.DeviceRotateMenuOpen = false
					ctrl.runActionAsync(sid, target.HostID, target.DeviceID, kongproto.ActionInput{
						Type:  "setOrientation",
						Value: o.val,
					})
				})
			}
		})
	}

	if menus.DeviceTextSizeMenuOpen {
		curTS := "default"
		if detail != nil && detail.Settings.TextSize != "" {
			curTS = detail.Settings.TextSize
		}
		sizes := []struct{ val, lbl string }{
			{"small", tx.DevTextSizeSmall()},
			{"default", tx.DevTextSizeDefault()},
			{"large", tx.DevTextSizeLarge()},
			{"extra-large", tx.DevTextSizeExtraLarge()},
		}
		ui.Column(c.Key("dev-pop-ts-"+surfID)).Absolute().Right(54).Top(120).Width(148).
			Padding(5).Gap(2).Radius(11).Background(surf.PopoverBg).Border(0.5, surf.PopoverBorder).Children(func() {
			for _, item := range sizes {
				sz := item
				sel := curTS == sz.val
				row := ui.ButtonBase(c.Key("dev-ts-"+surfID+"-"+sz.val)).FillWidth().Height(28).
					Padding(0, 9).Radius(7).Gap(6).AlignItems(ui.Center).Justify(ui.Start).Label(sz.lbl)
				if sel {
					row.Background(p.AccentContainer.Alpha(0.6))
				} else if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					ui.Text(c, sz.lbl).FontSize(kit.FontLabel).TextColor(p.Text).Grow(1).SingleLine()
					if sel {
						kit.CheckIcon.ActionView(c, p.Accent)
					}
				})
				row.OnClick(func() {
					menus.DeviceTextSizeMenuOpen = false
					ctrl.runActionAsync(sid, target.HostID, target.DeviceID, kongproto.ActionInput{
						Type:  "setTextSize",
						Value: sz.val,
					})
				})
			}
		})
	}

	if menus.DeviceMoreMenuOpen {
		ui.Column(c.Key("dev-pop-more-"+surfID)).Absolute().Right(54).Top(200).Width(196).
			Padding(5).Gap(2).Radius(11).Background(surf.PopoverBg).Border(0.5, surf.PopoverBorder).Children(func() {
			menuItem := func(key, lbl string, icon kit.IconRef, danger bool, onClick func()) {
				fg := p.Text
				icFg := tones.Secondary
				if danger {
					fg = p.Danger
					icFg = p.Danger
				}
				row := ui.ButtonBase(c.Key("dev-more-"+surfID+"-"+key)).FillWidth().Height(28).
					Padding(0, 9).Radius(7).Gap(7).AlignItems(ui.Center).Justify(ui.Start).Label(lbl)
				if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					icon.ActionView(c, icFg).Shrink(0)
					ui.Text(c, lbl).FontSize(kit.FontLabel).TextColor(fg).SingleLine()
				})
				row.OnClick(onClick)
			}

			if ctrl.host.DesktopPlatform() {
				menuItem("float", tx.DevFloatOverChat(), kit.RDPiPIcon, false, func() {
					menus.DeviceMoreMenuOpen = false
					ctrl.openFloating(target, threadID, anchorID)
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
				ctrl.closeSessionAsync(sid, threadID, target.HostID, target.DeviceID, false, nil)
				ctrl.host.CloseRightPanelSurface(rpID, surfID, false)
			})
			ui.Box(c).FillWidth().Height(0.5).Margin(2, 4).Background(surf.HeaderHairline)
			menuItem("poweroff", tx.DevPowerOff(), kit.DevPowerIcon, true, func() {
				menus.DeviceMoreMenuOpen = false
				ctrl.DetachSurfaceView(view)
				view.DeviceTarget = nil
				if title != nil {
					*title = tx.RpSurfaceDevice()
				}
				ctrl.closeSessionAsync(sid, threadID, target.HostID, target.DeviceID, true, func() {
					ctrl.refreshListAsync(sid, kongproto.ListInput{})
				})
				ctrl.host.InvalidateAllWindows()
			})
		})
	}
}

func (ctrl *Controller) renderControlsRail(c *ui.Context, args controlsRailArgs) {
	surf, tx := args.surf, args.tx
	surfID, view, menus, sid, target, detail, live := args.surfID, args.view, args.menus, args.sid, args.target, args.detail, args.live
	isAndroid := target.Platform == kongproto.PlatformAndroid
	isDarkDevice := detail != nil && detail.Settings.Appearance == "dark"
	phoneDisabledReason := ""
	if live.MjpegMode {
		phoneDisabledReason = tx.Dev3DDisabledMJPEG()
	} else if view.DeviceAxOverlay {
		phoneDisabledReason = tx.Dev3DDisabledAX()
	}
	is3D := view.DevicePresentation != "flat" && phoneDisabledReason == ""
	railBtn := func(key, label, tip string, icon kit.IconRef, active, disabled bool, onClick func()) {
		renderRailActionButton(c, args, railActionBtnOpts{
			key: key, label: label, tip: tip, icon: icon, active: active, disabled: disabled, onClick: onClick,
		})
	}

	ui.Column(c.Key("dev-rail-"+surfID)).Absolute().Right(10).Top(14).
		Padding(5).Gap(3).Radius(12).AlignItems(ui.Center).
		Background(surf.PopoverBg).Border(0.5, surf.PopoverBorder).Children(func() {
		railBtn("home", tx.DevActHome(), "", kit.DevHomeIcon, false, false, func() {
			closeAllRailMenus(menus)
			ctrl.EvalWebView(view.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("home")`)
		})

		if isAndroid {
			railBtn("back", tx.DevActBack(), "", kit.BackIcon, false, false, func() {
				closeAllRailMenus(menus)
				ctrl.EvalWebView(view.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("back")`)
			})
			railBtn("recents", tx.DevActRecents(), "", kit.DevRecentsIcon, false, false, func() {
				closeAllRailMenus(menus)
				ctrl.EvalWebView(view.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("recents")`)
			})
		}

		railBtn("rotate", tx.DevActRotate(), "", kit.DevRotateIcon, menus.DeviceRotateMenuOpen, false, func() {
			if !isAndroid {
				closeAllRailMenus(menus)
				ctrl.EvalWebView(view.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("rotate")`)
				return
			}
			was := menus.DeviceRotateMenuOpen
			closeAllRailMenus(menus)
			menus.DeviceRotateMenuOpen = !was
			ctrl.host.InvalidateAllWindows()
		})

		ui.Box(c).Width(20).Height(0.5).Margin(2, 0).Background(surf.HeaderHairline)

		appIcon, appTip, nextApp := kit.DevMoonIcon, tx.DevActDarkAppearance(), "dark"
		if isDarkDevice {
			appIcon, appTip, nextApp = kit.RDHDRIcon, tx.DevActLightAppearance(), "light"
		}
		railBtn("appearance", appTip, "", appIcon, isDarkDevice, false, func() {
			closeAllRailMenus(menus)
			ctrl.runActionAsync(sid, target.HostID, target.DeviceID, kongproto.ActionInput{
				Type:  "setAppearance",
				Value: nextApp,
			})
		})

		railBtn("textsize", tx.DevActTextSize(), "", kit.DevTextSizeIcon, menus.DeviceTextSizeMenuOpen, false, func() {
			was := menus.DeviceTextSizeMenuOpen
			closeAllRailMenus(menus)
			menus.DeviceTextSizeMenuOpen = !was
			ctrl.host.InvalidateAllWindows()
		})

		railBtn("tools", tx.DevToolsTitle(), "", kit.SettingsIcon, view.DeviceToolsOpen, false, func() {
			closeAllRailMenus(menus)
			view.DeviceToolsOpen = !view.DeviceToolsOpen
			if view.DeviceToolsOpen {
				ctrl.RefreshDetailAsync(sid, target.HostID, target.DeviceID, true)
			}
			ctrl.host.InvalidateAllWindows()
		})

		railBtn("screenshot", tx.DevActScreenshot(), "", kit.RDCameraIcon, false, view.DeviceScreenshotBusy, func() {
			closeAllRailMenus(menus)
			view.DeviceScreenshotBusy = true
			ctrl.host.InvalidateAllWindows()
			ctrl.saveScreenshotAsync(sid, target.HostID, target.DeviceID, target.Name, func() {
				view.DeviceScreenshotBusy = false
			})
		})

		railBtn("more", tx.DevActMore(), "", kit.RDMoreIcon, menus.DeviceMoreMenuOpen, false, func() {
			was := menus.DeviceMoreMenuOpen
			closeAllRailMenus(menus)
			menus.DeviceMoreMenuOpen = !was
			ctrl.host.InvalidateAllWindows()
		})

		ui.Box(c).Width(20).Height(0.5).Margin(2, 0).Background(surf.HeaderHairline)

		view3DTip := firstNonEmpty(phoneDisabledReason, tx.DevView3D())
		railBtn("view3d", tx.DevView3D(), view3DTip, kit.DevCube3DIcon, is3D, phoneDisabledReason != "", func() {
			closeAllRailMenus(menus)
			view.DevicePresentation = "phone"
			ctrl.EvalWebView(view.DeviceView, `window.__kongDevice && window.__kongDevice.setPresentation("phone")`)
			ctrl.host.InvalidateAllWindows()
		})

		railBtn("viewflat", tx.DevViewFlat(), "", kit.RDResolutionIcon, !is3D, false, func() {
			closeAllRailMenus(menus)
			view.DevicePresentation = "flat"
			ctrl.EvalWebView(view.DeviceView, `window.__kongDevice && window.__kongDevice.setPresentation("flat")`)
			ctrl.host.InvalidateAllWindows()
		})

		if is3D {
			railBtn("reset3d", tx.DevReset3DView(), "", kit.ImgEditResetIcon, false, false, func() {
				closeAllRailMenus(menus)
				ctrl.EvalWebView(view.DeviceView, `window.__kongDevice && window.__kongDevice.resetView()`)
			})
		}
	})

	ctrl.renderRailPopovers(c, args)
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

func (ctrl *Controller) renderToolsDrawer(c *ui.Context, args panelArgs) {
	t, p, tones, surf, tx, surfID, view, menus, sid, target, detail, fgApp, st :=
		args.t, args.p, args.tones, args.surf, args.tx, args.surfID, args.view, args.menus, args.sid, args.target, args.detail, args.fgApp, args.st
	devKey := target.HostID + "\x00" + target.DeviceID
	dc := &toolsDrawerCtx{
		t: t, p: p, tones: tones, surf: surf, tx: tx,
		surfID: surfID, view: view, menus: menus, sid: sid, devKey: devKey,
		target: target, detail: detail, fgApp: fgApp, st: st,
		isIOS: target.Platform == kongproto.PlatformIOS,
		busy:  st.actionBusy[devKey],
	}

	ui.Column(c.Key("dev-tools-" + surfID)).Width(272).FillHeight().Shrink(0).Background(p.Canvas).Children(func() {
		ui.Row(c).FillWidth().Height(34).Shrink(0).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.DevToolsTitle()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1).SingleLine()
			if dc.busy || st.detailLoading[devKey] {
				kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, ctrl.host.MotionDisabled(c))
			}
			refBtn := ui.ButtonBase(c.Key("dev-tools-ref-"+surfID)).Size(22, 22).Radius(5).Center().
				Label(tx.ExplorerRefresh()).Tooltip(tx.ExplorerRefresh())
			if refBtn.Hovered() {
				refBtn.Background(p.Hover)
			}
			refBtn.Children(func() { kit.RefreshIcon.ActionView(c, tones.Secondary) })
			refBtn.OnClick(func() {
				ctrl.RefreshDetailAsync(sid, target.HostID, target.DeviceID, true)
			})
			clsBtn := ui.ButtonBase(c.Key("dev-tools-cls-"+surfID)).Size(22, 22).Radius(5).Center().
				Label(tx.RpTabClose()).Tooltip(tx.RpTabClose())
			if clsBtn.Hovered() {
				clsBtn.Background(p.Hover)
			}
			clsBtn.Children(func() { kit.CloseIcon.ActionView(c, tones.Secondary) })
			clsBtn.OnClick(func() {
				view.DeviceToolsOpen = false
				ctrl.host.InvalidateAllWindows()
			})
		})
		if surf.HeaderHairline.A > 0 {
			ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
		}

		ui.Scroll(c.Key("dev-tools-scroll-"+surfID)).Grow(1).FillWidth().MinHeight(0).
			TrackScroll(&menus.DeviceToolsScroll).ScrollbarAxes(false, true).Children(func() {
			ui.Column(c).FillWidth().Padding(10).Gap(10).Children(func() {
				if errMsg := st.actionErr[devKey]; errMsg != "" {
					ui.Box(c).FillWidth().Padding(7, 9).Radius(7).Background(p.DangerContainer).Children(func() {
						ui.Text(c, errMsg).FontSize(kit.FontCaption).TextColor(p.DangerOnContainer).Selectable()
					})
				} else if detail == nil {
					ui.Row(c).FillWidth().Padding(4, 2).Gap(7).AlignItems(ui.Center).Children(func() {
						kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, ctrl.host.MotionDisabled(c))
						ui.Text(c, tx.DevReadingSettings()).FontSize(kit.FontLabel).TextColor(tones.Tertiary)
					})
				}
				if hostDiag := strings.TrimSpace(st.state.HostStatuses[target.HostID].Detail); hostDiag != "" {
					dc.sectionTitle(c, tx.DevSectionHostDiagnostics())
					ui.Box(c).FillWidth().Padding(9).Radius(9).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
						ui.Text(c, hostDiag).FontSize(kit.FontLabel).TextColor(tones.Secondary).Selectable()
					})
				}
				ctrl.renderToolsAppSection(c, dc)
				ctrl.renderToolsSimSettingsSection(c, dc)
				ctrl.renderToolsLocationSection(c, dc)
				ctrl.renderToolsPermissionsSection(c, dc)
				ctrl.renderToolsIOSPushAndLogs(c, dc)
			})
		})
	})
}

func boolPtrVal(b *bool) bool {
	return b != nil && *b
}
