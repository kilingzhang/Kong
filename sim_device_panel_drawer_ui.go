package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
)

type deviceControlsRailArgs struct {
	t          *ui.Theme
	p          kit.Palette
	tones      agentTones
	surf       kit.AgentSurfaceSpec
	tx         locales.Messages
	rpID       string
	rp         *rightPanelPane
	activeSurf *rightPanelSurface
	anchorID   string
	sid        string
	threadID   string
	target     deviceTargetRef
	detail     *kongproto.DeviceDetail
	live       deviceViewerLiveState
	st         *serverDeviceClientState
}

func closeAllDeviceRailMenus(activeSurf *rightPanelSurface) {
	activeSurf.devMenus.DeviceMoreMenuOpen = false
	activeSurf.devMenus.DeviceTextSizeMenuOpen = false
	activeSurf.devMenus.DeviceRotateMenuOpen = false
}

type deviceRailActionBtnOpts struct {
	key      string
	label    string
	tip      string
	icon     kit.IconRef
	active   bool
	disabled bool
	onClick  func()
}

func renderDeviceRailActionButton(c *ui.Context, args deviceControlsRailArgs, opts deviceRailActionBtnOpts) {
	tip := opts.tip
	if tip == "" {
		tip = opts.label
	}
	b := ui.ButtonBase(c.Key("dev-rail-"+args.activeSurf.ID+"-"+opts.key)).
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

func (a *app) renderDeviceRailPopovers(c *ui.Context, args deviceControlsRailArgs) {
	p, tones, surf, tx := args.p, args.tones, args.surf, args.tx
	rpID, rp, activeSurf := args.rpID, args.rp, args.activeSurf
	anchorID, sid, threadID, target, detail := args.anchorID, args.sid, args.threadID, args.target, args.detail
	if activeSurf.devMenus.DeviceRotateMenuOpen {
		orients := []struct{ val, lbl string }{
			{"portrait", tx.DevOrientPortrait()},
			{"landscape_left", tx.DevOrientLandscapeLeft()},
			{"landscape_right", tx.DevOrientLandscapeRight()},
			{"portrait_upside_down", tx.DevOrientUpsideDown()},
		}
		ui.Column(c.Key("dev-pop-rot-"+activeSurf.ID)).Absolute().Right(54).Top(44).Width(164).
			Padding(5).Gap(2).Radius(11).Background(surf.PopoverBg).Border(0.5, surf.PopoverBorder).Children(func() {
			for _, item := range orients {
				o := item
				row := ui.ButtonBase(c.Key("dev-rot-"+activeSurf.ID+"-"+o.val)).FillWidth().Height(28).
					Padding(0, 9).Radius(7).AlignItems(ui.Center).Justify(ui.Start).Label(o.lbl)
				if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					ui.Text(c, o.lbl).FontSize(12).TextColor(p.Text).SingleLine()
				})
				row.OnClick(func() {
					activeSurf.devMenus.DeviceRotateMenuOpen = false
					a.runDeviceActionAsync(sid, target.HostID, target.DeviceID, kongproto.ActionInput{
						Type:  "setOrientation",
						Value: o.val,
					})
				})
			}
		})
	}

	if activeSurf.devMenus.DeviceTextSizeMenuOpen {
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
		ui.Column(c.Key("dev-pop-ts-"+activeSurf.ID)).Absolute().Right(54).Top(120).Width(148).
			Padding(5).Gap(2).Radius(11).Background(surf.PopoverBg).Border(0.5, surf.PopoverBorder).Children(func() {
			for _, item := range sizes {
				sz := item
				sel := curTS == sz.val
				row := ui.ButtonBase(c.Key("dev-ts-"+activeSurf.ID+"-"+sz.val)).FillWidth().Height(28).
					Padding(0, 9).Radius(7).Gap(6).AlignItems(ui.Center).Justify(ui.Start).Label(sz.lbl)
				if sel {
					row.Background(p.AccentContainer.Alpha(0.6))
				} else if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					ui.Text(c, sz.lbl).FontSize(12).TextColor(p.Text).Grow(1).SingleLine()
					if sel {
						kit.CheckIcon.ActionView(c, p.Accent)
					}
				})
				row.OnClick(func() {
					activeSurf.devMenus.DeviceTextSizeMenuOpen = false
					a.runDeviceActionAsync(sid, target.HostID, target.DeviceID, kongproto.ActionInput{
						Type:  "setTextSize",
						Value: sz.val,
					})
				})
			}
		})
	}

	if activeSurf.devMenus.DeviceMoreMenuOpen {
		ui.Column(c.Key("dev-pop-more-"+activeSurf.ID)).Absolute().Right(54).Top(200).Width(196).
			Padding(5).Gap(2).Radius(11).Background(surf.PopoverBg).Border(0.5, surf.PopoverBorder).Children(func() {
			menuItem := func(key, lbl string, icon kit.IconRef, danger bool, onClick func()) {
				fg := p.Text
				icFg := tones.Secondary
				if danger {
					fg = p.Danger
					icFg = p.Danger
				}
				row := ui.ButtonBase(c.Key("dev-more-"+activeSurf.ID+"-"+key)).FillWidth().Height(28).
					Padding(0, 9).Radius(7).Gap(7).AlignItems(ui.Center).Justify(ui.Start).Label(lbl)
				if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					icon.ActionView(c, icFg).Shrink(0)
					ui.Text(c, lbl).FontSize(12).TextColor(fg).SingleLine()
				})
				row.OnClick(onClick)
			}

			if a.isDesktopPlatform() {
				menuItem("float", tx.DevFloatOverChat(), kit.RDPiPIcon, false, func() {
					activeSurf.devMenus.DeviceMoreMenuOpen = false
					a.openFloatingDevice(target, threadID, anchorID)
					a.closeRightPanelSurface(rpID, rp, activeSurf.ID)
					if len(rp.surfaces) == 0 && a.layout != nil {
						a.layout.closeBlockWithReplacement(rpID, true)
					}
				})
			}
			menuItem("picker", tx.DevSwitchDevice(), kit.BackIcon, false, func() {
				activeSurf.devMenus.DeviceMoreMenuOpen = false
				a.detachSurfaceDeviceView(activeSurf)
				activeSurf.devView.DeviceTarget = nil
				activeSurf.Title = tx.RpSurfaceDevice()
				a.invalidateAllWindows()
			})
			menuItem("close-panel", tx.DevClosePanel(), kit.CloseIcon, false, func() {
				activeSurf.devMenus.DeviceMoreMenuOpen = false
				a.closeDeviceSessionAsync(sid, threadID, target.HostID, target.DeviceID, false, nil)
				a.closeRightPanelSurface(rpID, rp, activeSurf.ID)
			})
			ui.Box(c).FillWidth().Height(0.5).Margin(2, 4).Background(surf.HeaderHairline)
			menuItem("poweroff", tx.DevPowerOff(), kit.DevPowerIcon, true, func() {
				activeSurf.devMenus.DeviceMoreMenuOpen = false
				a.detachSurfaceDeviceView(activeSurf)
				activeSurf.devView.DeviceTarget = nil
				activeSurf.Title = tx.RpSurfaceDevice()
				a.closeDeviceSessionAsync(sid, threadID, target.HostID, target.DeviceID, true, func() {
					a.refreshDeviceListAsync(sid, kongproto.ListInput{})
				})
				a.invalidateAllWindows()
			})
		})
	}
}

func (a *app) renderDeviceControlsRail(c *ui.Context, args deviceControlsRailArgs) {
	surf, tx := args.surf, args.tx
	activeSurf, sid, target, detail, live := args.activeSurf, args.sid, args.target, args.detail, args.live
	isAndroid := target.Platform == kongproto.PlatformAndroid
	isDarkDevice := detail != nil && detail.Settings.Appearance == "dark"
	phoneDisabledReason := ""
	if live.MjpegMode {
		phoneDisabledReason = tx.Dev3DDisabledMJPEG()
	} else if activeSurf.devView.DeviceAxOverlay {
		phoneDisabledReason = tx.Dev3DDisabledAX()
	}
	is3D := activeSurf.devView.DevicePresentation != "flat" && phoneDisabledReason == ""
	railBtn := func(key, label, tip string, icon kit.IconRef, active, disabled bool, onClick func()) {
		renderDeviceRailActionButton(c, args, deviceRailActionBtnOpts{
			key: key, label: label, tip: tip, icon: icon, active: active, disabled: disabled, onClick: onClick,
		})
	}

	ui.Column(c.Key("dev-rail-"+activeSurf.ID)).Absolute().Right(10).Top(14).
		Padding(5).Gap(3).Radius(12).AlignItems(ui.Center).
		Background(surf.PopoverBg).Border(0.5, surf.PopoverBorder).Children(func() {
		railBtn("home", tx.DevActHome(), "", kit.DevHomeIcon, false, false, func() {
			closeAllDeviceRailMenus(activeSurf)
			a.evalDeviceWebView(activeSurf.devView.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("home")`)
		})

		if isAndroid {
			railBtn("back", tx.DevActBack(), "", kit.BackIcon, false, false, func() {
				closeAllDeviceRailMenus(activeSurf)
				a.evalDeviceWebView(activeSurf.devView.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("back")`)
			})
			railBtn("recents", tx.DevActRecents(), "", kit.DevRecentsIcon, false, false, func() {
				closeAllDeviceRailMenus(activeSurf)
				a.evalDeviceWebView(activeSurf.devView.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("recents")`)
			})
		}

		railBtn("rotate", tx.DevActRotate(), "", kit.DevRotateIcon, activeSurf.devMenus.DeviceRotateMenuOpen, false, func() {
			if !isAndroid {
				closeAllDeviceRailMenus(activeSurf)
				a.evalDeviceWebView(activeSurf.devView.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("rotate")`)
				return
			}
			was := activeSurf.devMenus.DeviceRotateMenuOpen
			closeAllDeviceRailMenus(activeSurf)
			activeSurf.devMenus.DeviceRotateMenuOpen = !was
			a.invalidateAllWindows()
		})

		ui.Box(c).Width(20).Height(0.5).Margin(2, 0).Background(surf.HeaderHairline)

		appIcon, appTip, nextApp := kit.DevMoonIcon, tx.DevActDarkAppearance(), "dark"
		if isDarkDevice {
			appIcon, appTip, nextApp = kit.RDHDRIcon, tx.DevActLightAppearance(), "light"
		}
		railBtn("appearance", appTip, "", appIcon, isDarkDevice, false, func() {
			closeAllDeviceRailMenus(activeSurf)
			a.runDeviceActionAsync(sid, target.HostID, target.DeviceID, kongproto.ActionInput{
				Type:  "setAppearance",
				Value: nextApp,
			})
		})

		railBtn("textsize", tx.DevActTextSize(), "", kit.DevTextSizeIcon, activeSurf.devMenus.DeviceTextSizeMenuOpen, false, func() {
			was := activeSurf.devMenus.DeviceTextSizeMenuOpen
			closeAllDeviceRailMenus(activeSurf)
			activeSurf.devMenus.DeviceTextSizeMenuOpen = !was
			a.invalidateAllWindows()
		})

		railBtn("tools", tx.DevToolsTitle(), "", kit.SettingsIcon, activeSurf.devView.DeviceToolsOpen, false, func() {
			closeAllDeviceRailMenus(activeSurf)
			activeSurf.devView.DeviceToolsOpen = !activeSurf.devView.DeviceToolsOpen
			if activeSurf.devView.DeviceToolsOpen {
				a.refreshDeviceDetailAsync(sid, target.HostID, target.DeviceID, true)
			}
			a.invalidateAllWindows()
		})

		railBtn("screenshot", tx.DevActScreenshot(), "", kit.RDCameraIcon, false, activeSurf.devView.DeviceScreenshotBusy, func() {
			closeAllDeviceRailMenus(activeSurf)
			activeSurf.devView.DeviceScreenshotBusy = true
			a.invalidateAllWindows()
			a.saveDeviceScreenshotAsync(sid, target.HostID, target.DeviceID, target.Name, func() {
				activeSurf.devView.DeviceScreenshotBusy = false
			})
		})

		railBtn("more", tx.DevActMore(), "", kit.RDMoreIcon, activeSurf.devMenus.DeviceMoreMenuOpen, false, func() {
			was := activeSurf.devMenus.DeviceMoreMenuOpen
			closeAllDeviceRailMenus(activeSurf)
			activeSurf.devMenus.DeviceMoreMenuOpen = !was
			a.invalidateAllWindows()
		})

		ui.Box(c).Width(20).Height(0.5).Margin(2, 0).Background(surf.HeaderHairline)

		view3DTip := firstNonEmptyString(phoneDisabledReason, tx.DevView3D())
		railBtn("view3d", tx.DevView3D(), view3DTip, kit.DevCube3DIcon, is3D, phoneDisabledReason != "", func() {
			closeAllDeviceRailMenus(activeSurf)
			activeSurf.devView.DevicePresentation = "phone"
			a.evalDeviceWebView(activeSurf.devView.DeviceView, `window.__kongDevice && window.__kongDevice.setPresentation("phone")`)
			a.invalidateAllWindows()
		})

		railBtn("viewflat", tx.DevViewFlat(), "", kit.RDResolutionIcon, !is3D, false, func() {
			closeAllDeviceRailMenus(activeSurf)
			activeSurf.devView.DevicePresentation = "flat"
			a.evalDeviceWebView(activeSurf.devView.DeviceView, `window.__kongDevice && window.__kongDevice.setPresentation("flat")`)
			a.invalidateAllWindows()
		})

		if is3D {
			railBtn("reset3d", tx.DevReset3DView(), "", kit.ImgEditResetIcon, false, false, func() {
				closeAllDeviceRailMenus(activeSurf)
				a.evalDeviceWebView(activeSurf.devView.DeviceView, `window.__kongDevice && window.__kongDevice.resetView()`)
			})
		}
	})

	a.renderDeviceRailPopovers(c, args)
}

func (a *app) detachSurfaceDeviceView(s *rightPanelSurface) {
	if s == nil {
		return
	}
	if s.devView.DeviceView != nil && !s.devView.DeviceView.IsDestroyed() {
		s.devView.DeviceView.Destroy()
	}
	s.devView.DeviceView = nil
	s.devView.DeviceViewURL = ""
	s.devView.DeviceViewPaused = false
	if s.devView.DeviceViewID != "" {
		delete(a.subsystems.deviceUI.viewerState, s.devView.DeviceViewID)
		delete(a.subsystems.deviceUI.viewerTargetByID, s.devView.DeviceViewID)
		s.devView.DeviceViewID = ""
	}
}

func (a *app) renderDeviceToolsDrawer(c *ui.Context, args devicePanelArgs) {
	t, p, tones, surf, tx, activeSurf, sid, target, detail, fgApp, st :=
		args.t, args.p, args.tones, args.surf, args.tx, args.activeSurf, args.sid, args.target, args.detail, args.fgApp, args.st
	devKey := target.HostID + "\x00" + target.DeviceID
	dc := &deviceToolsDrawerCtx{
		t: t, p: p, tones: tones, surf: surf, tx: tx,
		activeSurf: activeSurf, sid: sid, devKey: devKey,
		target: target, detail: detail, fgApp: fgApp, st: st,
		isIOS: target.Platform == kongproto.PlatformIOS,
		busy:  st.actionBusy[devKey],
	}

	ui.Column(c.Key("dev-tools-" + activeSurf.ID)).Width(272).FillHeight().Shrink(0).Background(p.Canvas).Children(func() {
		ui.Row(c).FillWidth().Height(34).Shrink(0).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.DevToolsTitle()).FontSize(12).FontWeight(600).TextColor(p.Text).Grow(1).SingleLine()
			if dc.busy || st.detailLoading[devKey] {
				kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, a.agentMotionDisabled(c))
			}
			refBtn := ui.ButtonBase(c.Key("dev-tools-ref-"+activeSurf.ID)).Size(22, 22).Radius(5).Center().
				Label(tx.ExplorerRefresh()).Tooltip(tx.ExplorerRefresh())
			if refBtn.Hovered() {
				refBtn.Background(p.Hover)
			}
			refBtn.Children(func() { kit.RefreshIcon.ActionView(c, tones.Secondary) })
			refBtn.OnClick(func() {
				a.refreshDeviceDetailAsync(sid, target.HostID, target.DeviceID, true)
			})
			clsBtn := ui.ButtonBase(c.Key("dev-tools-cls-"+activeSurf.ID)).Size(22, 22).Radius(5).Center().
				Label(tx.RpTabClose()).Tooltip(tx.RpTabClose())
			if clsBtn.Hovered() {
				clsBtn.Background(p.Hover)
			}
			clsBtn.Children(func() { kit.CloseIcon.ActionView(c, tones.Secondary) })
			clsBtn.OnClick(func() {
				activeSurf.devView.DeviceToolsOpen = false
				a.invalidateAllWindows()
			})
		})
		if surf.HeaderHairline.A > 0 {
			ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
		}

		ui.Scroll(c.Key("dev-tools-scroll-"+activeSurf.ID)).Grow(1).FillWidth().MinHeight(0).
			TrackScroll(&activeSurf.devMenus.DeviceToolsScroll).ScrollbarAxes(false, true).Children(func() {
			ui.Column(c).FillWidth().Padding(10).Gap(10).Children(func() {
				if errMsg := st.actionErr[devKey]; errMsg != "" {
					ui.Box(c).FillWidth().Padding(7, 9).Radius(7).Background(p.DangerContainer).Children(func() {
						ui.Text(c, errMsg).FontSize(11).TextColor(p.DangerOnContainer).Selectable()
					})
				} else if detail == nil {
					ui.Row(c).FillWidth().Padding(4, 2).Gap(7).AlignItems(ui.Center).Children(func() {
						kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, a.agentMotionDisabled(c))
						ui.Text(c, tx.DevReadingSettings()).FontSize(11.5).TextColor(tones.Tertiary)
					})
				}
				if hostDiag := strings.TrimSpace(st.state.HostStatuses[target.HostID].Detail); hostDiag != "" {
					dc.sectionTitle(c, tx.DevSectionHostDiagnostics())
					ui.Box(c).FillWidth().Padding(9).Radius(9).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
						ui.Text(c, hostDiag).FontSize(11.5).TextColor(tones.Secondary).Selectable()
					})
				}
				a.renderDeviceToolsAppSection(c, dc)
				a.renderDeviceToolsSimSettingsSection(c, dc)
				a.renderDeviceToolsLocationSection(c, dc)
				a.renderDeviceToolsPermissionsSection(c, dc)
				a.renderDeviceToolsIOSPushAndLogs(c, dc)
			})
		})
	})
}

func boolPtrVal(b *bool) bool {
	return b != nil && *b
}
