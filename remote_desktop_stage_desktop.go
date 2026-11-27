package main

import (
	"fmt"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongd"
	"kong/locales"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// remoteDesktopDialog renders the remote desktop viewer inside the current
// window when no dedicated OS window is used (iOS/mobile, or headless tests).
func (a *app) remoteDesktopDialog(c *ui.Context, p uiPalette) {
	st := a.remoteDesktopState()
	if !st.open {
		if st.needsCleanup() {
			a.closeRemoteDesktopWith(true, false)
		}
		return
	}
	st.syncTelemetryFlags()
	tx := a.tx(c)
	bindRemoteDesktopClipboardServices(st, c.Services())
	closePanel := func() { a.closeRemoteDesktop(true) }

	if a.remoteDesktopUseMobileStage(c) {
		a.remoteDesktopMobileStage(c, p, tx, closePanel)
		return
	}

	ui.DialogBase(c.Key("remote-desktop"), &st.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.Hex("#07080C")).Padding(0).AlignItems(ui.Stretch).Justify(ui.Start)
		panel.Column().Fill().Background(ui.Hex("#07080C")).Padding(0).Gap(0).Clip()
		panel.Children(func() {
			a.remoteDesktopDesktopStage(c, p, tx, false, closePanel)
		})
	})
}

// ---------------------------------------------------------------------------
// 10/10 Desktop Stage: 40pt Obsidian Titlebar + Edge-to-Edge Video Canvas
// ---------------------------------------------------------------------------

func (a *app) remoteDesktopEmbeddedStage(c *ui.Context, p uiPalette, tx locales.Messages, paneW float32, closePanel func(), popOut func()) {
	a.remoteDesktopDesktopStageMode(c, p, tx, false, true, paneW, closePanel, popOut)
}

func (a *app) remoteDesktopDesktopStage(c *ui.Context, p uiPalette, tx locales.Messages, nativeWindow bool, closePanel func()) {
	a.remoteDesktopDesktopStageMode(c, p, tx, nativeWindow, false, 0, closePanel, nil)
}

func (a *app) remoteDesktopDesktopStageMode(c *ui.Context, p uiPalette, tx locales.Messages, nativeWindow bool, embedded bool, paneW float32, closePanel func(), popOut func()) {
	st := a.remoteDesktopState()
	a.ensureRemoteDesktopDefaultViewMode(c)
	bindRemoteDesktopClipboardServices(st, c.Services())
	ch := remoteDesktopChrome(p)
	controlling := st.phase == remoteDesktopStreaming && st.leaseID != ""
	a.syncRemoteDesktopNativeInteraction()

	// Never hijack Escape while actively controlling the remote Mac.
	// In embedded split-pane mode, Escape only dismisses open popovers without tearing down the tab.
	if !controlling {
		c.OnShortcut(0, ui.KeyEscape, func() {
			if st.menusA.infoMenuOpen || st.menusA.targetMenuOpen || st.menusA.clipMenuOpen || st.menusA.cmdMenuOpen {
				st.closeMenus()
				a.invalidateAllWindows()
				return
			}
			if !embedded && closePanel != nil {
				closePanel()
			}
		})
	}

	leftInset := float32(12)
	rightInset := float32(12)
	barHeight := float32(40)
	barGap := float32(7)
	compact := embedded && (paneW <= 0 || paneW < 640)
	if embedded {
		leftInset = 8
		rightInset = 8
		barHeight = 36
		barGap = 5
	} else if nativeWindow && runtime.GOOS == "darwin" && !a.isRemoteDesktopFullScreen() {
		leftInset = 78 // Clear macOS traffic lights cleanly.
	}

	ui.Column(c.Key("rd-desktop-root")).Fill().Background(ch.stageBg).Gap(0).Children(func() {
		// 1. Single unified dark chrome bar ABOVE the video so y=0 of the
		// remote Mac's Menu Bar is 100% reachable and never occluded.
		var infoAnchor, targetAnchor, clipAnchor, cmdAnchor ui.Element
		var hasInfoAnchor, hasTargetAnchor, hasClipAnchor, hasCmdAnchor bool
		hdr := ui.Row(c.Key("rd-desktop-bar")).FillWidth().Height(barHeight).Shrink(0).
			Padding(0, rightInset, 0, leftInset).Gap(barGap).AlignItems(ui.Center).
			Background(ch.barBg).BorderWidth(0, 0, 0.5, 0).BorderColor(ch.pillBorder)
		hdr.Children(func() {
			// Host & live telemetry pill (opens Connection & Quality popover).
			dotColor := ch.fgFaint
			switch {
			case controlling:
				dotColor = ch.emerald
			case st.phase == remoteDesktopStreaming:
				dotColor = ch.info
			case st.phase == remoteDesktopConnecting:
				dotColor = ch.amber
			case st.phase == remoteDesktopError || st.phase == remoteDesktopPermissionNeeded || st.phase == remoteDesktopRemoteDisabled:
				dotColor = ch.danger
			}
			hostTitle := st.label
			if hostTitle == "" {
				hostTitle = tx.RemoteDesktopTitle()
			}
			infoAnchor = ui.ButtonBase(c.Key("rd-info-btn")).
				Height(26).Padding(0, 9).Radius(13).Center().Shrink(1).MinWidth(0).
				Background(ch.pillBg).Border(0.5, ch.pillBorder).
				Label(tx.RemoteDesktopConnectionInfo()).Tooltip(tx.RemoteDesktopConnectionInfo()).
				AccessSelected(st.menusA.infoMenuOpen)
			hasInfoAnchor = true
			if st.menusA.infoMenuOpen || infoAnchor.Hovered() {
				infoAnchor.Background(ch.pillHover)
			}
			hostMaxW := float32(180)
			if compact {
				hostMaxW = 104
			}
			infoAnchor.Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(7, 7).Radius(3.5).Background(dotColor).Shrink(0)
					ui.Text(c, hostTitle).FontSize(12.5).FontWeight(600).TextColor(ch.fgPrimary).SingleLine().MaxWidth(hostMaxW).Ellipsis("…")
					if !compact && st.phase == remoteDesktopStreaming {
						fps := st.decoder.measuredFPS
						if fps <= 0 && (st.decoder.hasDecodedFrame || st.stream == nil) {
							fps = st.decoder.streamFPS
						}
						shortMeta := ""
						if st.codec != "" && fps > 0 {
							shortMeta = fmt.Sprintf("%s %dfps", strings.ToUpper(string(st.codec)), fps)
						} else if st.codec != "" {
							shortMeta = strings.ToUpper(string(st.codec))
						} else if fps > 0 {
							shortMeta = fmt.Sprintf("%dfps", fps)
						}
						if shortMeta != "" {
							ui.Text(c, "· "+shortMeta).FontSize(11).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
						}
					} else if !compact && st.phase == remoteDesktopConnecting {
						ui.Text(c, "· "+tx.RemoteDesktopConnecting()).FontSize(11).TextColor(ch.amber).SingleLine().MaxWidth(150).Ellipsis("…")
					}
					wsChevronDownIcon.standardView(c, ch.fgMuted).Shrink(0)
				})
			})
			infoAnchor.OnClick(func() {
				next := !st.menusA.infoMenuOpen
				st.closeMenus()
				st.menusA.infoMenuOpen = next
				a.invalidateAllWindows()
			})

			// Single compact Display/Window dropdown pill (never dumps 20 wrapped buttons).
			if (st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady) && (len(st.displays) > 0 || len(st.windows) > 0) {
				targetLbl := a.remoteDesktopActiveTargetLabel(tx)
				targetMaxW := float32(210)
				if compact {
					targetMaxW = 116
				}
				targetAnchor = ui.ButtonBase(c.Key("rd-target-btn")).
					Height(26).MaxWidth(targetMaxW).Padding(0, 9).Radius(13).Center().Shrink(1).MinWidth(0).
					Background(ch.pillBg).Border(0.5, ch.pillBorder).
					Label(tx.RemoteDesktopSwitchTarget()).Tooltip(tx.RemoteDesktopSwitchTarget()).
					AccessSelected(st.menusA.targetMenuOpen)
				hasTargetAnchor = true
				if st.menusA.targetMenuOpen || targetAnchor.Hovered() {
					targetAnchor.Background(ch.pillHover)
				}
				targetAnchor.Children(func() {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						rdTargetIcon.standardView(c, ch.fgMuted).Shrink(0)
						ui.Text(c, targetLbl).FontSize(11.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
						wsChevronDownIcon.standardView(c, ch.fgMuted).Shrink(0)
					})
				})
				targetAnchor.OnClick(func() {
					next := !st.menusA.targetMenuOpen
					st.closeMenus()
					st.menusA.targetMenuOpen = next
					a.invalidateAllWindows()
				})
			}

			// Draggable middle spacer.
			spacerMinW := float32(12)
			if embedded {
				spacerMinW = 4
			}
			spacer := ui.Box(c).Grow(1).FillHeight().MinWidth(spacerMinW)
			if nativeWindow {
				spacer.DragWindow()
			}

			// Right-side clean native Screen Sharing action cluster.
			renderStreamActions := func() {
				// 1. Control / View-only status toggle pill.
				if st.target.Kind == "window" {
					ui.Box(c).Height(26).Padding(0, 10).Radius(13).Center().Shrink(0).
						Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							rdEyeIcon.standardView(c, ch.fgMuted)
							ui.Text(c, tx.RemoteDesktopViewOnly()).FontSize(11.5).FontWeight(500).TextColor(ch.fgMuted).SingleLine()
						})
					})
				} else if st.leaseID != "" {
					relBtn := ui.ButtonBase(c.Key("remote-desktop-release")).
						Height(26).Padding(0, 10).Radius(13).Center().Shrink(0).
						Background(ch.emeraldBg).Border(0.5, ch.emeraldRim).
						Label(tx.RemoteDesktopRelease()).Tooltip(tx.RemoteDesktopRelease())
					if relBtn.Hovered() {
						relBtn.Background(ch.dangerBg).Border(0.5, ch.dangerBorder)
					}
					relBtn.Children(func() {
						fg := ch.emerald
						lbl := tx.RemoteDesktopControlling()
						if relBtn.Hovered() {
							fg = ch.danger
							lbl = tx.RemoteDesktopRelease()
						}
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Size(6, 6).Radius(3).Background(fg).Shrink(0)
							ui.Text(c, lbl).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
						})
					})
					relBtn.OnClick(func() { a.remoteDesktopReleaseControl() })
				} else {
					acqBtn := ui.ButtonBase(c.Key("remote-desktop-acquire")).
						Height(26).Padding(0, 11).Radius(13).Center().Shrink(0).
						Background(ch.accent).Label(tx.RemoteDesktopAcquire()).Tooltip(tx.RemoteDesktopAcquire()).
						Disabled(st.busy || st.sessionID == "")
					acqBtn.Children(func() {
						ui.Text(c, tx.RemoteDesktopAcquire()).FontSize(11.5).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					acqBtn.OnClick(func() { a.remoteDesktopAcquireControl() })
				}

				// 2. Scale button (Fit <-> Actual Size 1:1 + fine zoom pill when zoomed).
				if !a.isRDToolbarItemHidden("scale") {
					if st.zoom > 1.01 {
						pct := strconv.Itoa(int(st.zoom*100 + 0.5))
						ui.Row(c).Height(26).Radius(13).Background(ch.pillBg).Border(0.5, ch.pillBorder).
							AlignItems(ui.Center).Shrink(0).Clip().Children(func() {
							zOut := ui.ButtonBase(c.Key("rd-zoom-out")).Size(24, 26).Center().Label(tx.RemoteDesktopZoomOut()).Tooltip(tx.RemoteDesktopZoomOut())
							if zOut.Hovered() {
								zOut.Background(ch.pillHover)
							}
							zOut.Children(func() { rdZoomOutIcon.standardView(c, ch.fgPrimary) })
							zOut.OnClick(func() { a.remoteDesktopStepZoom(-0.25) })

							zReset := ui.ButtonBase(c.Key("remote-desktop-reset-zoom")).Height(26).Padding(0, 7).Center().
								Label(tx.RemoteDesktopResetZoom(pct)).Tooltip(tx.RemoteDesktopFitWindow())
							if zReset.Hovered() {
								zReset.Background(ch.pillHover)
							}
							zReset.Children(func() {
								ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
									rdScaleFitIcon.standardView(c, ch.fgMuted)
									ui.Text(c, pct+"%").FontSize(11).FontWeight(600).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
								})
							})
							zReset.OnClick(func() { a.remoteDesktopToggleScale() })

							zIn := ui.ButtonBase(c.Key("rd-zoom-in")).Size(24, 26).Center().Label(tx.RemoteDesktopZoomIn()).Tooltip(tx.RemoteDesktopZoomIn()).Disabled(st.zoom >= 3.99)
							if zIn.Hovered() {
								zIn.Background(ch.pillHover)
							}
							zIn.Children(func() { rdZoomInIcon.standardView(c, ch.fgPrimary) })
							zIn.OnClick(func() { a.remoteDesktopStepZoom(0.25) })
						})
					} else {
						a.rdChromeIconBtn(c, "rd-scale-btn", ch, rdScaleActualIcon, tx.RemoteDesktopActualSize(), false, false, func() {
							a.remoteDesktopToggleScale()
						})
					}
				}

				// 2b. Zoom Mode toggle (open-screen-sharing: drag to pan, double-click Fit<->2x, wheel to zoom).
				if !a.isRDToolbarItemHidden("zoom_mode") {
					a.rdChromeIconBtn(c, "rd-zoom-mode-btn", ch, rdZoomInIcon, tx.RemoteDesktopZoomMode(), st.viewportHUD.zoomMode, false, func() {
						st.viewportHUD.zoomMode = !st.viewportHUD.zoomMode
						a.syncRemoteDesktopNativeInteraction()
						a.invalidateAllWindows()
					})
				}

				// 2c. Pointer Lock toggle (macOS native CGAssociateMouseAndMouseCursorPosition + Windows ClipCursor).
				if !a.isRDToolbarItemHidden("pointer_lock") && (runtime.GOOS == "darwin" || runtime.GOOS == "windows") && controlling && st.target.Kind == "display" {
					a.rdChromeIconBtn(c, "rd-pointer-lock-btn", ch, rdPointerLockIcon, tx.RemoteDesktopPointerLock(), st.viewportHUD.pointerLockDesired, false, func() {
						st.viewportHUD.pointerLockDesired = !st.viewportHUD.pointerLockDesired
						if st.viewportHUD.pointerLockDesired {
							st.viewportHUD.zoomMode = false
						}
						a.syncRemoteDesktopNativeInteraction()
						a.invalidateAllWindows()
					})
				}

				// 2d. Real-time Remote System Audio toggle.
				if !a.isRDToolbarItemHidden("audio") && st.target.Kind == "display" {
					auIcon := rdAudioOffIcon
					auTip := tx.RemoteDesktopAudioOff()
					if st.avDisplay.audioEnabled {
						auIcon = rdAudioOnIcon
						auTip = tx.RemoteDesktopAudioOn()
					}
					a.rdChromeIconBtn(c, "rd-audio-btn", ch, auIcon, auTip, st.avDisplay.audioEnabled, false, func() {
						a.remoteDesktopToggleAudio()
					})
				}

				// 3. Unified Clipboard Popover button (Auto-sync toggle + Send / Receive).
				if !a.isRDToolbarItemHidden("clipboard") {
					clipAnchor = a.rdChromeIconBtn(c, "rd-clip-btn", ch, rdClipboardIcon, tx.RemoteDesktopClipboard(), st.menusA.clipMenuOpen, false, func() {
						next := !st.menusA.clipMenuOpen
						st.closeMenus()
						st.menusA.clipMenuOpen = next
						a.invalidateAllWindows()
					})
					hasClipAnchor = true
				}

				// 4. Mac Commands, IME & Quick Input Popover button (⌘).
				if !a.isRDToolbarItemHidden("commands") {
					cmdAnchor = a.rdChromeIconBtn(c, "rd-cmd-btn", ch, rdCommandIcon, tx.RemoteDesktopCommands(), st.menusA.cmdMenuOpen, false, func() {
						next := !st.menusA.cmdMenuOpen
						st.closeMenus()
						st.menusA.cmdMenuOpen = next
						a.invalidateAllWindows()
					})
					hasCmdAnchor = true
				}

				// 5. Toggleable Performance / Debug HUD (open-screen-sharing style).
				if !a.isRDToolbarItemHidden("debug") {
					a.rdChromeIconBtn(c, "rd-debug-hud-btn", ch, rdGaugeIcon, tx.RemoteDesktopDebugPanel(), st.unlockUI.showDebugHUD, false, func() {
						st.unlockUI.showDebugHUD = !st.unlockUI.showDebugHUD
						if st.unlockUI.showDebugHUD && st.stream != nil {
							s := st.stream
							go func() { _ = s.Ping(time.Now().UnixMicro()) }()
						}
						a.invalidateAllWindows()
					})
				}
			}
			if st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady {
				if embedded {
					actScroll := ui.ScrollHorizontal(c.Key("rd-embedded-actions-scroll")).
						FillHeight().Shrink(1).MinWidth(0).Gap(barGap).AlignItems(ui.Center).
						TrackScroll(&st.connMeta.barScroll).ScrollbarAxes(false, false)
					actScrollSvcs := c.Services()
					actScroll.HandleInput(func(ev ui.InputEvent) bool {
						if ev.Kind != ui.InputScroll || ev.Mods&ui.Shift != 0 || st.connMeta.barScroll.MaxX <= 0.5 {
							return false
						}
						ax, ay := absF(ev.DX), absF(ev.DY)
						if ay > ax && ev.DY != 0 {
							next := st.connMeta.barScroll.X + ev.DY
							if next < 0 {
								next = 0
							} else if next > st.connMeta.barScroll.MaxX {
								next = st.connMeta.barScroll.MaxX
							}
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

			// 6. Native Fullscreen (+ Dock back to Right Panel) when in dedicated macOS window,
			// Pop-out to separate window button when embedded in the Right Panel split pane,
			// or close button in modal dialog.
			if nativeWindow {
				if a.remoteDesktopWorkspaceAnchorBlockID() != "" {
					a.rdChromeIconBtn(c, "rd-dock-sidebar-btn", ch, wsChangesPanelIcon, tx.RemoteDesktopDockInSidebar(), false, false, func() {
						a.dockRemoteDesktopToRightPanel()
					})
				}
				fsIcon := rdFullScreenIcon
				fsTip := tx.RemoteDesktopFullScreen()
				if a.isRemoteDesktopFullScreen() {
					fsIcon = rdExitFullIcon
					fsTip = tx.RemoteDesktopExitFullScreen()
				}
				a.rdChromeIconBtn(c, "rd-fullscreen-btn", ch, fsIcon, fsTip, false, false, func() {
					a.toggleRemoteDesktopFullScreen()
				})
			} else if embedded {
				if popOut != nil {
					a.rdChromeIconBtn(c, "rd-popout-btn", ch, externalOpenIcon, tx.RemoteDesktopPopOutWindow(), false, false, popOut)
				}
			} else {
				// Close / Disconnect button only when embedded inside a dialog.
				a.rdChromeIconBtn(c, "remote-desktop-close", ch, closeIcon, tx.RemoteDesktopClose(), false, true, closePanel)
			}
		})

		// Anchored crisp dark popovers for Info/Quality, Display/Window, Clipboard, and Mac Commands.
		if hasInfoAnchor {
			a.renderDesktopInfoPopover(c, ch, tx, infoAnchor)
		}
		if hasTargetAnchor {
			a.renderDesktopTargetPopover(c, ch, tx, targetAnchor)
		}
		if hasClipAnchor {
			a.renderDesktopClipboardPopover(c, ch, tx, clipAnchor)
		}
		if hasCmdAnchor {
			a.renderDesktopCommandsPopover(c, ch, tx, cmdAnchor)
		}

		// 2. Main edge-to-edge stage (95%+ of the entire window!).
		ui.Box(c.Key("rd-desktop-stage-wrap")).Grow(1).FillWidth().MinHeight(0).Children(func() {
			a.renderDesktopMainStage(c, p, ch, tx, closePanel)
			a.renderRDLockScreenBanner(c, ch, tx, 14)
		})
		a.renderRDUnlockModal(c, p, ch, tx)
	})
}

func (a *app) rdChromeIconBtn(c *ui.Context, key string, ch rdChromePalette, icon iconRef, tip string, active, dangerHover bool, onClick func()) ui.Element {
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
	btn.Children(func() { icon.standardView(c, fg) })
	btn.OnClick(onClick)
	return btn
}

func (a *app) renderDesktopInfoPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := a.remoteDesktopState()
	phonePopoverOrSheet(c, "rd-info-sheet", anchor, &st.menusA.infoMenuOpen, st.label, ch.popBg, ch.popBorder, nil, func(panel ui.Element, sheet bool) {
		renderContent := func() {
			// Header & status.
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				wsRemoteDesktopIcon.standardView(c, ch.accent).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, st.label).FontSize(13).FontWeight(600).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					ui.Text(c, a.remoteDesktopRouteSummary(tx)).FontSize(11).TextColor(ch.fgMuted).SingleLine()
				})
				statusLbl := tx.RemoteDesktopWatching()
				statusCol := ch.info
				if st.leaseID != "" {
					statusLbl = tx.RemoteDesktopControlling()
					statusCol = ch.emerald
				}
				ui.Text(c, statusLbl).FontSize(11).FontWeight(600).TextColor(statusCol).SingleLine()
			})

			// Structured 2-column telemetry card.
			ui.Column(c).FillWidth().Padding(8, 10).Gap(5).Radius(9).Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
				renderMetricRow := func(label, val string) {
					if val == "" {
						return
					}
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Text(c, label).Grow(1).FontSize(11).TextColor(ch.fgMuted).SingleLine()
						ui.Text(c, val).FontSize(11.5).FontWeight(500).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
					})
				}
				renderMetricRow(tx.RemoteDesktopMetricRoute(), a.remoteDesktopRouteSummary(tx))
				fps := st.decoder.measuredFPS
				if fps <= 0 {
					fps = st.decoder.streamFPS
				}
				videoVal := strings.ToUpper(string(st.codec))
				if fps > 0 {
					if videoVal != "" {
						videoVal += fmt.Sprintf(" · %d fps", fps)
					} else {
						videoVal = fmt.Sprintf("%d fps", fps)
					}
				}
				renderMetricRow(tx.RemoteDesktopMetricVideo(), videoVal)
				if st.decoder.frameW > 0 && st.decoder.frameH > 0 {
					renderMetricRow(tx.RemoteDesktopMetricResolution(), fmt.Sprintf("%d × %d", st.decoder.frameW, st.decoder.frameH))
				}
			})

			// Quality tier segmented selector.
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.RemoteDesktopQualityLabel()).FontSize(11).FontWeight(500).TextColor(ch.fgMuted)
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
							ui.Text(c, opt.label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
						})
						btn.OnClick(func() {
							st.menusA.infoMenuOpen = false
							a.remoteDesktopSetQuality(opt.id)
						})
					}
				})
			})

			// Frame rate cap segmented selector (60 / 120 / 144 fps).
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.RemoteDesktopFrameRateLabel()).FontSize(11).FontWeight(500).TextColor(ch.fgMuted)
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
							ui.Text(c, f.label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
						})
						btn.OnClick(func() {
							st.menusA.infoMenuOpen = false
							a.remoteDesktopSetFPS(f.fps)
						})
					}
				})
			})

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
						ui.Text(c, label).Grow(1).FontSize(11.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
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
			if st.target.Kind == "display" {
				renderPopSwitch("rd-info-audio", tx.RemoteDesktopAudioLabel(), st.avDisplay.audioEnabled, func() {
					a.remoteDesktopToggleAudio()
				})
				renderPopSwitch("rd-info-hdr", tx.RemoteDesktopHDR(), st.avDisplay.hdrEnabled, func() {
					st.menusA.infoMenuOpen = false
					a.remoteDesktopToggleHDR()
				})
				renderPopSwitch("rd-info-chroma444", tx.RemoteDesktopChroma444(), st.avDisplay.chroma444Enabled, func() {
					st.menusA.infoMenuOpen = false
					a.remoteDesktopToggleChroma444()
				})
			}

			// Collapsible Customize Toolbar section.
			custBtn := ui.ButtonBase(c.Key("rd-info-customize-toggle")).FillWidth().Height(26).Padding(0, 6).Radius(7).
				AlignItems(ui.Center).Label(tx.RemoteDesktopCustomizeToolbar())
			if custBtn.Hovered() {
				custBtn.Background(ch.pillHover)
			}
			custBtn.Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					rdSlidersIcon.standardView(c, ch.fgMuted).Shrink(0)
					ui.Text(c, tx.RemoteDesktopCustomizeToolbar()).Grow(1).FontSize(11.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
					if st.appShot.toolbarCustomOpen {
						rdChevronUpIcon.standardView(c, ch.fgMuted)
					} else {
						rdChevronDownIcon.standardView(c, ch.fgMuted)
					}
				})
			})
			custBtn.OnClick(func() {
				st.appShot.toolbarCustomOpen = !st.appShot.toolbarCustomOpen
				a.invalidateAllWindows()
			})
			if st.appShot.toolbarCustomOpen {
				ui.Column(c).FillWidth().Padding(4, 6).Gap(2).Radius(8).Background(ch.pillBg).Children(func() {
					for _, item := range []struct{ id, lbl string }{
						{"scale", tx.RemoteDesktopToolbarScale()},
						{"zoom_mode", tx.RemoteDesktopToolbarZoomMode()},
						{"pointer_lock", tx.RemoteDesktopToolbarPointerLock()},
						{"audio", tx.RemoteDesktopToolbarAudio()},
						{"clipboard", tx.RemoteDesktopToolbarClipboard()},
						{"commands", tx.RemoteDesktopToolbarCommands()},
						{"debug", tx.RemoteDesktopToolbarDebug()},
					} {
						it := item
						vis := !a.isRDToolbarItemHidden(it.id)
						renderPopSwitch("rd-tb-vis-"+it.id, it.lbl, vis, func() {
							a.toggleRDToolbarItemHidden(it.id)
							a.invalidateAllWindows()
						})
					}
				})
			}

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			// Quick recovery actions.
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				a.rdPopActionBtn(c, "rd-info-keyframe", ch, tx.RemoteDesktopKeyframeRefresh(), st.stream == nil, func() {
					if st.stream != nil {
						stream := st.stream
						go func() { _ = stream.RequestKeyframe() }()
					}
					st.menusA.infoMenuOpen = false
				})
				a.rdPopActionBtn(c, "rd-info-reconnect", ch, tx.RemoteDesktopReconnect(), false, func() {
					st.menusA.infoMenuOpen = false
					a.remoteDesktopRetryConnect()
				})
			})
		}
		if sheet {
			ui.Scroll(c.Key("rd-info-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(2, 0, 8, 0).Gap(10).Children(renderContent)
			})
			return
		}
		panel.Margin(6, 0, 0, 0).Width(284).Padding(12).Gap(10).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(renderContent)
	})
}

func (a *app) renderDesktopTargetPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := a.remoteDesktopState()
	phonePopoverOrSheet(c, "rd-target-sheet", anchor, &st.menusA.targetMenuOpen, tx.RemoteDesktopDisplays(), ch.popBg, ch.popBorder, nil, func(panel ui.Element, sheet bool) {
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
						ui.Text(c, tx.RemoteDesktopDisplays()).Padding(2, 6).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
						if st.status.RemoteDesktopControl && st.status.AccessibilityReady && !strings.EqualFold(st.status.Platform, "windows") {
							vdLabel := tx.RemoteDesktopVirtualDisplay()
							vdSub := ""
							if st.avDisplay.virtualDisplayOn {
								vdLabel = tx.RemoteDesktopVirtualDisplayOff()
								if st.avDisplay.virtualDisplayW > 0 && st.avDisplay.virtualDisplayH > 0 {
									vdSub = fmt.Sprintf("%d×%d", st.avDisplay.virtualDisplayW, st.avDisplay.virtualDisplayH)
								}
							}
							a.rdTargetRow(c, "rd-virtual-display-toggle", ch, vdLabel, vdSub, st.avDisplay.virtualDisplayOn, st.busy, func() {
								st.menusA.targetMenuOpen = false
								a.remoteDesktopToggleVirtualDisplay()
							})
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
							a.rdTargetRow(c, "remote-desktop-display-"+itoa(uint64(disp.ID)), ch, name, sub, selected, st.busy, func() {
								st.menusA.targetMenuOpen = false
								a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "display", DisplayID: disp.ID}, false)
							})
						}
					}
					if st.target.Kind == "display" && len(st.displayModes) > 0 && st.leaseID != "" {
						ui.Box(c).FillWidth().Height(0.5).Margin(4, 4).Background(ch.pillBorder)
						ui.Row(c).FillWidth().Padding(2, 6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.RemoteDesktopResolution()).Grow(1).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
							rst := ui.ButtonBase(c.Key("rd-res-reset")).Padding(2, 6).Radius(5).Label(tx.RemoteDesktopResolutionReset())
							if rst.Hovered() {
								rst.Background(ch.pillHover)
							}
							rst.Children(func() {
								ui.Text(c, tx.RemoteDesktopResolutionReset()).FontSize(10).TextColor(ch.accent).SingleLine()
							})
							rst.OnClick(func() {
								st.menusA.targetMenuOpen = false
								a.remoteDesktopRestoreDisplayModes()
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
							a.rdTargetRow(c, fmt.Sprintf("rd-res-mode-%d", idx), ch, lbl, sub, mode.Current, st.busy, func() {
								st.menusA.targetMenuOpen = false
								a.remoteDesktopSetDisplayMode(st.target.DisplayID, mode.Width, mode.Height, mode.HiDPI)
							})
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
						ui.Text(c, winHeader).Padding(2, 6).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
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
							a.rdDesktopWindowRow(c, "remote-desktop-window-"+itoa(uint64(win.ID)), ch, tx, name, spotLabel, selected, st.busy, canBring, brought, spot == rdSpotOnThisDisplay, func() {
								st.menusA.targetMenuOpen = false
								a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "window", WindowID: win.ID, PID: win.PID}, false)
							}, func() {
								st.menusA.targetMenuOpen = false
								if brought {
									a.remoteDesktopPutBackDesktopWindow(win)
								} else {
									a.remoteDesktopBringDesktopWindow(win, st.target.DisplayID)
								}
							})
						}
					}
					if len(st.displays) == 0 && len(st.windows) == 0 {
						ui.Text(c, tx.RemoteDesktopNoTargets()).Padding(8).FontSize(12).TextColor(ch.fgMuted)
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

func (a *app) rdTargetRow(c *ui.Context, key string, ch rdChromePalette, title, subtitle string, selected, disabled bool, onClick func()) {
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
				ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
				if subtitle != "" {
					ui.Text(c, subtitle).FontSize(10.5).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
				}
			})
			if selected {
				ui.Box(c).Size(7, 7).Radius(3.5).Background(ch.emerald).Shrink(0)
			}
		})
	})
	btn.OnClick(onClick)
}

func bindRemoteDesktopClipboardServices(st *remoteDesktopState, services ui.Services) {
	if st == nil {
		return
	}
	st.cursorClip.readClipboard = services.ReadClipboard
	st.cursorClip.writeClipboard = services.WriteClipboard
	st.cursorClip.readClipboardImage = func() []byte {
		d := services.ReadClipboardData(transfer.PNG)
		b, err := d.Read(transfer.PNG)
		if err != nil || len(b) == 0 {
			return nil
		}
		return b
	}
	st.cursorClip.writeClipboardImage = func(png []byte) {
		if len(png) == 0 {
			return
		}
		services.WriteClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, png))))
	}
}
