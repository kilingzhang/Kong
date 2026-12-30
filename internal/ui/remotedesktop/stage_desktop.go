package remotedesktop

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"runtime"
	"strconv"
	"strings"
)

// remoteDesktopDialog renders the remote desktop viewer inside the current
// window when no dedicated OS window is used (iOS/mobile, or headless tests).
// rdDarkTheme is the window's theme turned dark: the remote screen is dark in
// either appearance, and its forms and menus follow it.
func (r *Controller) rdDarkTheme(c *ui.Context) (*ui.Theme, kit.Palette) {
	p := r.host.ThemePalette(true, kit.Colors(true))
	return kit.DarkThemeLike(c.Theme(), p), p
}

func (r *Controller) remoteDesktopDialog(c *ui.Context, p kit.Palette) {
	st := r.remoteDesktopState()
	if !st.open {
		if st.needsCleanup() {
			r.closeRemoteDesktopWith(true, false)
		}
		return
	}
	st.syncTelemetryFlags()
	tx := r.host.Tx(c)
	bindRemoteDesktopClipboardServices(st, c.Services())
	closePanel := func() { r.closeRemoteDesktop(true) }

	if r.remoteDesktopUseMobileStage(c) {
		r.remoteDesktopMobileStage(c, p, tx, closePanel)
		return
	}

	ui.DialogBase(c.Key("remote-desktop"), &st.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.Hex("#07080C")).Padding(0).AlignItems(ui.Stretch).Justify(ui.Start)
		panel.Column().Fill().Background(ui.Hex("#07080C")).Padding(0).Gap(0).Clip()
		panel.Children(func() {
			r.remoteDesktopDesktopStage(c, p, tx, false, closePanel)
		})
	})
}

// ---------------------------------------------------------------------------
// 10/10 Desktop Stage: 40pt Obsidian Titlebar + Edge-to-Edge Video Canvas
// ---------------------------------------------------------------------------

func (r *Controller) remoteDesktopEmbeddedStage(c *ui.Context, p kit.Palette, tx locales.Messages, paneW float32, closePanel func(), popOut func()) {
	if r.remoteDesktopUseMobileStage(c) || (kit.IsPhoneWorkspace(c) && kit.UsesTouchControls(c)) {
		r.renderRDMobileEmbeddedStage(c, p, tx, paneW, closePanel)
		return
	}
	r.remoteDesktopDesktopStageMode(c, rdDesktopStageArgs{p: p, tx: tx, embedded: true, paneW: paneW, closePanel: closePanel, popOut: popOut})
}

func (r *Controller) remoteDesktopDesktopStage(c *ui.Context, p kit.Palette, tx locales.Messages, nativeWindow bool, closePanel func()) {
	r.remoteDesktopDesktopStageMode(c, rdDesktopStageArgs{p: p, tx: tx, nativeWindow: nativeWindow, closePanel: closePanel})
}

func (r *Controller) remoteDesktopDesktopStageMode(c *ui.Context, args rdDesktopStageArgs) {
	theme, p := r.rdDarkTheme(c)
	args.p = p
	// Declared outside the dark scope: at a window's root these are the
	// window's shortcuts, inside an element only that element's.
	r.bindRDStageShortcuts(c, args)
	ui.Themed(c, theme).Fill().Children(func() { r.renderRDDesktopStage(c, args) })
}

func (r *Controller) bindRDStageShortcuts(c *ui.Context, args rdDesktopStageArgs) {
	st := r.remoteDesktopState()
	if st.appLib.miniMonitor.active {
		return // the small window has its own
	}
	c.OnShortcut(ui.Cmd|ui.Shift, ui.KeyW, func() {
		r.DisconnectSession(st.connMeta.sessionKey, true)
	})
	// Never hijack Escape while actively controlling the remote Mac.
	if st.phase != remoteDesktopStreaming || st.leaseID == "" || !st.hasVisualFrameReady() {
		c.OnShortcut(0, ui.KeyEscape, func() { r.handleRDEscape(st, args) })
	}
}

func (r *Controller) renderRDDesktopStage(c *ui.Context, args rdDesktopStageArgs) {
	p, tx := args.p, args.tx
	st := r.remoteDesktopState()
	r.ensureRemoteDesktopDefaultViewMode(c)
	bindRemoteDesktopClipboardServices(st, c.Services())
	ch := remoteDesktopChrome(p)
	controlling := st.phase == remoteDesktopStreaming && st.leaseID != "" && st.hasVisualFrameReady()
	r.syncRemoteDesktopNativeInteraction()

	if st.appLib.miniMonitor.active {
		r.renderRDFloatingPiPStage(c, args, ch, st)
		return
	}

	leftInset, rightInset, barHeight, barGap := float32(12), float32(12), float32(40), float32(7)
	roomW := rdToolbarRoom(c, st)
	// Narrow, the toolbar drops the codec readout so the host's name stays whole.
	compact := args.embedded && (args.paneW <= 0 || args.paneW < 640) || args.nativeWindow && roomW < 1060
	// Narrower still, a docked panel drops the name its tab already shows.
	nameless := args.embedded && args.paneW > 0 && args.paneW < 500
	// Tightest, the display picker and zoom shrink to their icons.
	tight := nameless || args.nativeWindow && roomW < 900
	if args.embedded {
		leftInset, rightInset, barHeight, barGap = 8, 8, 36, 5
		if args.paneW > 0 && args.paneW < 560 {
			barGap = 3
		}
	} else if args.nativeWindow {
		if tight {
			barGap = 3
		}
		if runtime.GOOS == "darwin" && !r.host.IsDedicatedFullScreen() {
			leftInset = 78 // Clear macOS traffic lights cleanly.
		}
	}

	ui.Column(c.Key("rd-desktop-root")).Fill().Background(ch.stageBg).Gap(0).Children(func() {
		var infoAnchor, targetAnchor, clipAnchor, cmdAnchor ui.Element
		var hasInfoAnchor, hasTargetAnchor, hasClipAnchor, hasCmdAnchor bool
		hdr := ui.Row(c.Key("rd-desktop-bar")).FillWidth().Height(barHeight).Shrink(0).
			Padding(0, rightInset, 0, leftInset).Gap(barGap).AlignItems(ui.Center).
			Background(ch.barBg).BorderWidth(0, 0, 0.5, 0).BorderColor(ch.pillBorder)
		hdr.Children(func() {
			infoAnchor, hasInfoAnchor, targetAnchor, hasTargetAnchor = r.renderRDDesktopInfoAndTarget(c, ch, st, tx, rdToolbarFit{compact: compact, tight: tight, nameless: nameless}, controlling)

			spacerMinW := float32(12)
			if args.embedded || tight {
				spacerMinW = 4
			}
			spacer := ui.Box(c).Grow(1).FillHeight().MinWidth(spacerMinW)
			if args.nativeWindow {
				spacer.DragWindow()
			}

			renderStreamActions := func() {
				clipAnchor, hasClipAnchor, cmdAnchor, hasCmdAnchor = r.renderRDDesktopStreamActions(c, ch, st, tx, tight, controlling)
			}
			if st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady {
				if args.embedded {
					actScroll := ui.ScrollHorizontal(c.Key("rd-embedded-actions-scroll")).
						FillHeight().Shrink(1).MinWidth(0).Gap(barGap).AlignItems(ui.Center).
						TrackScroll(&st.connMeta.barScroll).ScrollbarAxes(false, false)
					actScrollSvcs := c.Services()
					actScroll.HandleInput(func(ev ui.InputEvent) bool {
						if ev.Kind != ui.InputScroll || ev.Mods&ui.Shift != 0 || st.connMeta.barScroll.MaxX <= 0.5 {
							return false
						}
						ax, ay := kit.AbsF(ev.DX), kit.AbsF(ev.DY)
						if ay > ax && ev.DY != 0 {
							next := max(float32(0), min(st.connMeta.barScroll.MaxX, st.connMeta.barScroll.X+ev.DY))
							if next != st.connMeta.barScroll.X {
								st.connMeta.barScroll.X = next
								actScrollSvcs.Invalidate()
								return true
							}
						}
						return false
					})
					actScroll.Children(renderStreamActions)
				} else {
					renderStreamActions()
				}
			}
			r.renderRDDesktopWindowButtons(c, args, ch)
		})

		if hasInfoAnchor {
			r.renderDesktopInfoPopover(c, ch, tx, infoAnchor)
		}
		if hasTargetAnchor {
			r.renderDesktopTargetPopover(c, ch, tx, targetAnchor)
		}
		if hasClipAnchor {
			r.renderDesktopClipboardPopover(c, ch, tx, clipAnchor)
		}
		if hasCmdAnchor {
			r.renderDesktopCommandsPopover(c, ch, tx, cmdAnchor)
		}

		ui.Box(c.Key("rd-desktop-stage-wrap")).Grow(1).FillWidth().MinHeight(0).Children(func() {
			r.renderDesktopMainStage(c, p, ch, tx, args.closePanel)
			r.renderRDLockScreenBanner(c, ch, tx, 14)
		})
		r.renderRDUnlockModal(c, p, ch, tx)
	})
}

// rdToolbarRoom is the window's width less what the zoom stepper takes.
func rdToolbarRoom(c *ui.Context, st *remoteDesktopState) float32 {
	roomW, _ := c.Size()
	if st.zoom > 1.01 {
		roomW -= 80
	}
	return roomW
}

// handleRDEscape closes what is on top: a menu, then full screen. It never ends
// a live screen in its own window, only an attempt that has not got that far.
func (r *Controller) handleRDEscape(st *remoteDesktopState, args rdDesktopStageArgs) {
	privacyOpen := st.privacy != nil && st.privacy.menuOpen
	if st.menusA.infoMenuOpen || st.menusA.targetMenuOpen || st.menusA.clipMenuOpen || st.menusA.cmdMenuOpen || privacyOpen {
		st.closeMenus()
		r.host.InvalidateAllWindows()
		return
	}
	live := st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady || st.residency.reconnecting
	switch {
	case args.embedded:
	case args.nativeWindow && r.host.IsDedicatedFullScreen():
		r.host.ToggleDedicatedFullScreen()
	case args.nativeWindow && live:
	case args.closePanel != nil:
		args.closePanel()
	}
}

type rdChromeIconBtnOpts struct {
	key         string
	ch          rdChromePalette
	icon        kit.IconRef
	tip         string
	active      bool
	dangerHover bool
	onClick     func()
}

func (r *Controller) rdChromeIconBtn(c *ui.Context, o rdChromeIconBtnOpts) ui.Element {
	key, ch, icon, tip, active, dangerHover, onClick :=
		o.key, o.ch, o.icon, o.tip, o.active, o.dangerHover, o.onClick
	btn := ui.ButtonBase(c.Key(key)).Size(28, 28).Radius(7).Center().Shrink(0).
		Label(tip).Tooltip(tip).AccessSelected(active)
	fg := ch.fgMuted
	if active {
		btn.Background(ch.pillHover).Border(0.5, ch.pillBorder)
		fg = ch.fgPrimary
	} else if btn.Pressed() {
		btn.Background(ch.pillHover)
		fg = ch.fgPrimary
	} else if btn.Hovered() {
		if dangerHover {
			btn.Background(ch.dangerBg)
			fg = ch.danger
		} else {
			btn.Background(ch.pillBg)
			fg = ch.fgPrimary
		}
	}
	btn.Children(func() { icon.StandardView(c, fg) })
	btn.OnClick(onClick)
	return btn
}

func (r *Controller) renderDesktopInfoTelemetryCard(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	ui.Column(c).FillWidth().Padding(8, 10).Gap(5).Radius(9).Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
		renderMetricRow := func(label, val string) {
			if val == "" {
				return
			}
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, label).Grow(1).FontSize(kit.FontCaption).TextColor(ch.fgMuted).SingleLine()
				ui.Text(c, val).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
			})
		}
		renderMetricRow(tx.RemoteDesktopMetricRoute(), r.remoteDesktopRouteSummary(tx))
		fps := st.decoder.measuredFPS
		if fps <= 0 {
			fps = st.decoder.streamFPS
		}
		videoVal := strings.ToUpper(string(st.codec))
		if st.isAppleShare() && st.apple != nil && st.apple.hpStatus.Active && st.apple.hpStatus.Stripes > 1 && videoVal != "" {
			videoVal += " · " + tx.RemoteDesktopAppleShareStripes(st.apple.hpStatus.Stripes)
		}
		if fps > 0 {
			if videoVal != "" {
				videoVal += fmt.Sprintf(" · %d fps", fps)
			} else {
				videoVal = fmt.Sprintf("%d fps", fps)
			}
		}
		if videoVal == "" && st.isAppleShare() {
			videoVal = "Apple RFB"
		}
		renderMetricRow(tx.RemoteDesktopMetricVideo(), videoVal)
		if st.decoder.frameW > 0 && st.decoder.frameH > 0 {
			renderMetricRow(tx.RemoteDesktopMetricResolution(), fmt.Sprintf("%d × %d", st.decoder.frameW, st.decoder.frameH))
		}
		if st.viewportHUD.txBytes > 0 || st.viewportHUD.rxBytes > 0 {
			renderMetricRow(tx.RemoteDesktopMetricTraffic(),
				"↑ "+kit.FormatBytesIEC(st.viewportHUD.txBytes)+" · ↓ "+kit.FormatBytesIEC(st.viewportHUD.rxBytes))
		}
	})
}

func (r *Controller) renderDesktopInfoQualityAndFPS(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	// Quality tier segmented selector.
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.RemoteDesktopQualityLabel()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(ch.fgMuted)
		ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(9).Background(ch.pillBg).Children(func() {
			for _, q := range []struct{ id, label string }{
				{rdQualityHigh, tx.RemoteDesktopQualityHigh()},
				{rdQualityBalanced, tx.RemoteDesktopQualityBalanced()},
				{rdQualityLow, tx.RemoteDesktopQualityLow()},
			} {
				opt := q
				sel := st.quality == opt.id || (st.quality == "" && opt.id == rdQualityHigh)
				btn := ui.ButtonBase(c.Key("rd-qual-" + opt.id)).Grow(1).Height(26).Radius(6).Center().Label(opt.label).AccessSelected(sel)
				fg := ch.fgMuted
				if sel {
					btn.Background(ch.accent)
					fg = ui.Hex("#FFFFFF")
				} else if btn.Hovered() {
					btn.Background(ch.pillHover)
					fg = ch.fgPrimary
				}
				btn.Children(func() {
					ui.Text(c, opt.label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
				})
				btn.OnClick(func() {
					st.menusA.infoMenuOpen = false
					r.remoteDesktopSetQuality(opt.id)
				})
			}
		})
	})

	// Frame rate cap segmented selector (60 / 120 / 144 fps).
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.RemoteDesktopFrameRateLabel()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(ch.fgMuted)
		curFPS := remoteDesktopEffectiveMaxFPS(st.decoder.targetFPS)
		ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(9).Background(ch.pillBg).Children(func() {
			for _, opt := range []struct {
				fps   int
				label string
			}{
				{rdFPS60, "60 fps"},
				{rdFPS120, "120 fps"},
				{rdFPS144, "144 fps"},
			} {
				f := opt
				sel := curFPS == f.fps
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("rd-fps-%d", f.fps))).Grow(1).Height(26).Radius(6).Center().Label(f.label).AccessSelected(sel)
				fg := ch.fgMuted
				if sel {
					btn.Background(ch.accent)
					fg = ui.Hex("#FFFFFF")
				} else if btn.Hovered() {
					btn.Background(ch.pillHover)
					fg = ch.fgPrimary
				}
				btn.Children(func() {
					ui.Text(c, f.label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
				})
				btn.OnClick(func() {
					st.menusA.infoMenuOpen = false
					r.remoteDesktopSetFPS(f.fps)
				})
			}
		})
	})
}

func (r *Controller) renderDesktopInfoToolbarCustomize(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, renderPopSwitch func(string, string, bool, func())) {
	custBtn := ui.ButtonBase(c.Key("rd-info-customize-toggle")).FillWidth().Height(26).Padding(0, 6).Radius(7).
		AlignItems(ui.Center).Label(tx.RemoteDesktopCustomizeToolbar())
	if custBtn.Hovered() {
		custBtn.Background(ch.pillHover)
	}
	custBtn.Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			kit.RDSlidersIcon.StandardView(c, ch.fgMuted).Shrink(0)
			ui.Text(c, tx.RemoteDesktopCustomizeToolbar()).Grow(1).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
			if st.appShot.toolbarCustomOpen {
				kit.RDChevronUpIcon.StandardView(c, ch.fgMuted)
			} else {
				kit.RDChevronDownIcon.StandardView(c, ch.fgMuted)
			}
		})
	})
	custBtn.OnClick(func() {
		st.appShot.toolbarCustomOpen = !st.appShot.toolbarCustomOpen
		r.host.InvalidateAllWindows()
	})
	if st.appShot.toolbarCustomOpen {
		ui.Column(c).FillWidth().Padding(4, 6).Gap(2).Radius(8).Background(ch.pillBg).Children(func() {
			for _, item := range []struct{ id, lbl string }{
				{"scale", tx.RemoteDesktopToolbarScale()},
				{"zoom_mode", tx.RemoteDesktopToolbarZoomMode()},
				{"pointer_lock", tx.RemoteDesktopToolbarPointerLock()},
				{"audio", tx.RemoteDesktopToolbarAudio()},
				{"privacy", tx.RemoteDesktopPrivacyTitle()},
				{"clipboard", tx.RemoteDesktopToolbarClipboard()},
				{"commands", tx.RemoteDesktopToolbarCommands()},
				{"mini_monitor", tx.RemoteDesktopMiniMonitor()},
				{"debug", tx.RemoteDesktopToolbarDebug()},
			} {
				it := item
				vis := !r.host.IsToolbarItemHidden(it.id)
				renderPopSwitch("rd-tb-vis-"+it.id, it.lbl, vis, func() {
					r.host.ToggleToolbarItemHidden(it.id)
					r.host.InvalidateAllWindows()
				})
			}
		})
	}
}

func (r *Controller) renderDesktopInfoPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := r.remoteDesktopState()
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{Key: "rd-info-sheet", Open: &st.menusA.infoMenuOpen, Title: st.label, SheetBg: ch.popBg, BorderCol: ch.popBorder}, func(panel ui.Element, sheet bool) {
		renderContent := func() {
			// Header & status.
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				kit.WSRemoteDesktopIcon.StandardView(c, ch.accent).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, st.label).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					ui.Text(c, r.remoteDesktopRouteSummary(tx)).FontSize(kit.FontCaption).TextColor(ch.fgMuted).SingleLine()
				})
				statusLbl := tx.RemoteDesktopWatching()
				statusCol := ch.info
				if st.leaseID != "" && st.hasVisualFrameReady() {
					statusLbl = tx.RemoteDesktopControlling()
					statusCol = ch.emerald
				} else if st.leaseID != "" || (st.phase == remoteDesktopStreaming && !st.hasVisualFrameReady()) {
					statusLbl = tx.RemoteDesktopConnecting()
					statusCol = ch.amber
				}
				ui.Text(c, statusLbl).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(statusCol).SingleLine()
			})

			// Structured 2-column telemetry card.
			r.renderDesktopInfoTelemetryCard(c, ch, tx, st)

			// Connection mode switcher (Kong Server vs Apple Screen Sharing).
			r.renderRDConnectionModeSwitch(c, ch, tx, st, false)

			// Quality & FPS selectors (Kong Server only).
			if !st.isAppleShare() {
				r.renderDesktopInfoQualityAndFPS(c, ch, tx, st)
			}

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			// Stream toggles: Remote Audio & 10-bit HDR.
			renderPopSwitch := func(key, label string, on bool, onToggle func()) {
				row := ui.ButtonBase(c.Key(key)).FillWidth().Height(28).Padding(0, 6).Radius(7).
					AlignItems(ui.Center).Label(label).AccessSelected(on)
				if row.Hovered() {
					row.Background(ch.pillHover)
				}
				row.Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, label).Grow(1).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
						trackCol := ch.pillBg
						knobAlign := ui.Start
						if on {
							trackCol = ch.emerald
							knobAlign = ui.End
						}
						ui.Row(c).Size(28, 16).Padding(2).Radius(8).Background(trackCol).AlignItems(ui.Center).Justify(knobAlign).Shrink(0).Children(func() {
							ui.Box(c).Size(12, 12).Radius(6).Background(ui.Hex("#FFFFFF"))
						})
					})
				})
				row.OnClick(onToggle)
			}
			if !st.isAppleShare() && st.target.Kind == "display" {
				renderPopSwitch("rd-info-audio", tx.RemoteDesktopAudioLabel(), st.avDisplay.audioEnabled, func() {
					r.remoteDesktopToggleAudio()
				})
				renderPopSwitch("rd-info-hdr", tx.RemoteDesktopHDR(), st.avDisplay.hdrEnabled, func() {
					st.menusA.infoMenuOpen = false
					r.remoteDesktopToggleHDR()
				})
				renderPopSwitch("rd-info-chroma444", tx.RemoteDesktopChroma444(), st.avDisplay.chroma444Enabled, func() {
					st.menusA.infoMenuOpen = false
					r.remoteDesktopToggleChroma444()
				})
			} else if st.isAppleShare() {
				if st.appleShareSupportsAudio() {
					renderPopSwitch("rd-info-audio", tx.RemoteDesktopAudioLabel(), st.avDisplay.audioEnabled, func() {
						r.remoteDesktopToggleAudio()
					})
				}
				r.renderRDAppleShareInfoControls(c, ch, tx, st)
			}
			renderPopSwitch("rd-info-bg-fullfps", tx.RemoteDesktopKeepBackgroundFullFPS(), r.host.KeepBackgroundFullFPS(), func() {
				r.host.SetKeepBackgroundFullFPS(!r.host.KeepBackgroundFullFPS())
				r.applySessionResidencyTier(st)
				r.host.InvalidateAllWindows()
			})

			// Collapsible Customize Toolbar section.
			r.renderDesktopInfoToolbarCustomize(c, ch, tx, st, renderPopSwitch)

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			// Quick recovery & native PiP actions.
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				if !st.isAppleShare() {
					if runtime.GOOS == "darwin" && st.codec.IsVideo() && st.phase == remoteDesktopStreaming {
						r.rdPopActionBtn(c, "rd-native-pip-btn", ch, tx.RemoteDesktopSystemPiP(), st.svc == nil, func() {
							st.menusA.infoMenuOpen = false
							r.remoteDesktopStartPiP()
						})
					}
					r.rdPopActionBtn(c, "rd-info-keyframe", ch, tx.RemoteDesktopKeyframeRefresh(), st.stream == nil, func() {
						if st.stream != nil {
							stream := st.stream
							go func() { _ = stream.RequestKeyframe() }()
						}
						st.menusA.infoMenuOpen = false
					})
				}
				r.rdPopActionBtn(c, "rd-info-reconnect", ch, tx.RemoteDesktopReconnect(), false, func() {
					st.menusA.infoMenuOpen = false
					r.remoteDesktopRetryConnect()
				})
			})
		}
		if sheet {
			ui.Scroll(c.Key("rd-info-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(2, 0, 8, 0).Gap(10).Children(renderContent)
			})
			return
		}
		panel.Margin(6, 0, 0, 0).Width(284).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(func() {
			// With the toolbar's switches open it is taller than a small window.
			ui.Scroll(c.Key("rd-info-scroll")).FillWidth().Shrink(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(12).Gap(10).Shrink(0).Children(renderContent)
			})
		})
	})
}

func (r *Controller) renderDesktopTargetPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := r.remoteDesktopState()
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{Key: "rd-target-sheet", Open: &st.menusA.targetMenuOpen, Title: tx.RemoteDesktopDisplays(), SheetBg: ch.popBg, BorderCol: ch.popBorder}, func(panel ui.Element, sheet bool) {
		renderList := func() {
			sc := ui.Scroll(c.Key("rd-target-pop-scroll")).FillWidth()
			if sheet {
				sc.Grow(1).MinHeight(0)
			} else {
				sc.MaxHeight(350)
			}
			sc.Children(func() {
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					if len(st.displays) > 0 {
						ui.Text(c, tx.RemoteDesktopDisplays()).Padding(2, 6).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ch.fgFaint)
						if st.status.RemoteDesktopControl && st.status.AccessibilityReady && !strings.EqualFold(st.status.Platform, "windows") {
							vdLabel := tx.RemoteDesktopVirtualDisplay()
							vdSub := ""
							if st.avDisplay.virtualDisplayOn {
								vdLabel = tx.RemoteDesktopVirtualDisplayOff()
								if st.avDisplay.virtualDisplayW > 0 && st.avDisplay.virtualDisplayH > 0 {
									vdSub = fmt.Sprintf("%d×%d", st.avDisplay.virtualDisplayW, st.avDisplay.virtualDisplayH)
								}
							}
							r.rdTargetRow(c, rdTargetRowOpts{key: "rd-virtual-display-toggle", ch: ch, title: vdLabel, subtitle: vdSub, selected: st.avDisplay.virtualDisplayOn, disabled: st.busy, onClick: func() {
								st.menusA.targetMenuOpen = false
								r.remoteDesktopToggleVirtualDisplay()
							}})
						}
						for _, d := range st.displays {
							disp := d
							name := disp.Name
							if name == "" {
								name = tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(disp.ID), 10))
							}
							sub := ""
							if disp.Width > 0 && disp.Height > 0 {
								sub = fmt.Sprintf("%d×%d", disp.Width, disp.Height)
							}
							selected := st.target.Kind == "display" && st.target.DisplayID == disp.ID
							r.rdTargetRow(c, rdTargetRowOpts{key: "remote-desktop-display-" + itoa(uint64(disp.ID)), ch: ch, title: name, subtitle: sub, selected: selected, disabled: st.busy, onClick: func() {
								st.menusA.targetMenuOpen = false
								r.remoteDesktopSelectDisplay(disp)
							}})
						}
					}
					if st.target.Kind == "display" && len(st.displayModes) > 0 && st.leaseID != "" {
						ui.Box(c).FillWidth().Height(0.5).Margin(4, 4).Background(ch.pillBorder)
						ui.Row(c).FillWidth().Padding(2, 6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.RemoteDesktopResolution()).Grow(1).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ch.fgFaint)
							rst := ui.ButtonBase(c.Key("rd-res-reset")).Padding(2, 6).Radius(5).Label(tx.RemoteDesktopResolutionReset())
							if rst.Hovered() {
								rst.Background(ch.pillHover)
							}
							rst.Children(func() {
								ui.Text(c, tx.RemoteDesktopResolutionReset()).FontSize(kit.FontMicro).TextColor(ch.accent).SingleLine()
							})
							rst.OnClick(func() {
								st.menusA.targetMenuOpen = false
								r.remoteDesktopRestoreDisplayModes()
							})
						})
						for idx, m := range st.displayModes {
							mode := m
							lbl := fmt.Sprintf("%d × %d", mode.Width, mode.Height)
							sub := ""
							if mode.HiDPI {
								sub = "HiDPI"
							}
							if mode.RefreshRate > 0 {
								if sub != "" {
									sub += " · "
								}
								sub += fmt.Sprintf("%.0fHz", mode.RefreshRate)
							}
							r.rdTargetRow(c, rdTargetRowOpts{key: fmt.Sprintf("rd-res-mode-%d", idx), ch: ch, title: lbl, subtitle: sub, selected: mode.Current, disabled: st.busy, onClick: func() {
								st.menusA.targetMenuOpen = false
								r.remoteDesktopSetDisplayMode(st.target.DisplayID, mode.Width, mode.Height, mode.HiDPI)
							}})
						}
					}
					if len(st.windows) > 0 {
						if len(st.displays) > 0 {
							ui.Box(c).FillWidth().Height(0.5).Margin(4, 4).Background(ch.pillBorder)
						}
						canBring := st.target.Kind == "display" && st.target.DisplayID != 0 && st.leaseID != "" && st.status.AccessibilityReady
						winHeader := tx.RemoteDesktopWindows() + " · " + tx.RemoteDesktopViewOnly()
						if canBring {
							winHeader = tx.RemoteDesktopWindows()
						}
						ui.Text(c, winHeader).Padding(2, 6).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ch.fgFaint)
						for _, w := range st.windows {
							win := w
							if rdIsSystemDaemonWindow(win) || win.Width < 80 || win.Height < 60 {
								continue
							}
							name := remoteDesktopWindowLabel(win, tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(win.ID), 10)))
							selected := st.target.Kind == "window" && st.target.WindowID == win.ID
							spot, spotDisp := rdWindowSpot(win, st.displays, st.target.DisplayID)
							spotLabel := rdWindowSpotLabel(tx, spot, spotDisp)
							brought := st.appStage.desktopBroughtWinIDs[win.ID]
							r.rdDesktopWindowRow(c, rdDesktopWindowRowOpts{
								key: "remote-desktop-window-" + itoa(uint64(win.ID)), ch: ch, tx: tx,
								title: name, spotLabel: spotLabel, selected: selected, disabled: st.busy,
								canBring: canBring, brought: brought, onThisDisplay: spot == rdSpotOnThisDisplay,
								onViewOnly: func() {
									st.menusA.targetMenuOpen = false
									r.startRemoteDesktopTarget(kongproto.RemoteHostTarget{Kind: "window", WindowID: win.ID, PID: win.PID}, false)
								},
								onBringOrPutBack: func() {
									st.menusA.targetMenuOpen = false
									if brought {
										r.remoteDesktopPutBackDesktopWindow(win)
									} else {
										r.remoteDesktopBringDesktopWindow(win, st.target.DisplayID)
									}
								},
							})
						}
					}
					if len(st.displays) == 0 && len(st.windows) == 0 {
						ui.Text(c, tx.RemoteDesktopNoTargets()).Padding(8).FontSize(kit.FontLabel).TextColor(ch.fgMuted)
					}
				})
			})
		}
		if sheet {
			renderList()
			return
		}
		panel.Margin(6, 0, 0, 0).Width(280).MaxHeight(380).Padding(8).Gap(6).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(renderList)
	})
}

type rdTargetRowOpts struct {
	key      string
	ch       rdChromePalette
	title    string
	subtitle string
	selected bool
	disabled bool
	onClick  func()
}

func (r *Controller) rdTargetRow(c *ui.Context, o rdTargetRowOpts) {
	key, ch, title, subtitle, selected, disabled, onClick :=
		o.key, o.ch, o.title, o.subtitle, o.selected, o.disabled, o.onClick
	btn := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(34).Padding(6, 8).Radius(8).
		AlignItems(ui.Center).Label(title).Disabled(disabled).AccessSelected(selected)
	if selected {
		btn.Background(ch.pillHover)
	} else if btn.Hovered() {
		btn.Background(ch.pillBg)
	}
	btn.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
				if subtitle != "" {
					ui.Text(c, subtitle).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
				}
			})
			if selected {
				ui.Box(c).Size(7, 7).Radius(3.5).Background(ch.emerald).Shrink(0)
			}
		})
	})
	btn.OnClick(onClick)
}
