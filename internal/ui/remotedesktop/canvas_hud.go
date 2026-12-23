package remotedesktop

import (
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
	"runtime"
	"time"
)

func (r *Controller) renderDesktopClipboardPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := r.remoteDesktopState()
	controlling := st.leaseID != "" && st.target.Kind == "display"
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{Key: "rd-clip-sheet", Open: &st.menusA.clipMenuOpen, Title: tx.RemoteDesktopClipboard(), SheetBg: ch.popBg, BorderCol: ch.popBorder}, func(panel ui.Element, sheet bool) {
		renderContent := func() {
			ui.Text(c, tx.RemoteDesktopClipboard()).Padding(0, 4).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ch.fgFaint)

			// Auto-sync clipboard toggle row.
			autoOn := !st.cursorClip.clipboardSyncDisabled
			syncRow := ui.ButtonBase(c.Key("rd-clip-auto-toggle")).FillWidth().Height(32).Padding(0, 8).Radius(8).
				AlignItems(ui.Center).Label(tx.RemoteDesktopClipboardAutoSync()).AccessSelected(autoOn)
			if syncRow.Hovered() {
				syncRow.Background(ch.pillHover)
			}
			syncRow.Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.RemoteDesktopClipboardAutoSync()).Grow(1).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
					trackCol := ch.pillBg
					knobAlign := ui.Start
					if autoOn {
						trackCol = ch.emerald
						knobAlign = ui.End
					}
					ui.Row(c).Size(30, 17).Padding(2).Radius(8.5).Background(trackCol).AlignItems(ui.Center).Justify(knobAlign).Shrink(0).Children(func() {
						ui.Box(c).Size(13, 13).Radius(6.5).Background(ui.Hex("#FFFFFF"))
					})
				})
			})
			syncRow.OnClick(func() {
				st.cursorClip.clipboardSyncDisabled = !st.cursorClip.clipboardSyncDisabled
				r.host.InvalidateAllWindows()
			})

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			ui.Column(c).FillWidth().Gap(6).Children(func() {
				r.rdPopActionBtn(c, "rd-clip-send", ch, tx.RemoteDesktopSyncClipboard(), !controlling, func() {
					st.menusA.clipMenuOpen = false
					r.remoteDesktopSyncClipboardToHost()
				})
				r.rdPopActionBtn(c, "rd-clip-pull", ch, tx.RemoteDesktopPullClipboard(), !st.hasActiveStreamOrApple(), func() {
					st.menusA.clipMenuOpen = false
					r.remoteDesktopPullClipboardFromHost()
				})
			})
		}
		if sheet {
			ui.Column(c).FillWidth().Padding(2, 0, 8, 0).Gap(8).Children(renderContent)
			return
		}
		panel.Margin(6, 0, 0, 0).Width(240).Padding(10).Gap(8).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(renderContent)
	})
}

func (r *Controller) rdPopActionBtn(c *ui.Context, key string, ch rdChromePalette, label string, disabled bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Grow(1).Height(28).Padding(0, 8).Radius(7).Center().
		Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(label).Disabled(disabled)
	fg := ch.fgPrimary
	if disabled {
		fg = ch.fgFaint
	} else if btn.Hovered() {
		btn.Background(ch.pillHover)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine().Ellipsis("…")
	})
	btn.OnClick(onClick)
}

func (r *Controller) renderDesktopMainStage(c *ui.Context, p kit.Palette, ch rdChromePalette, tx locales.Messages, closePanel func()) {
	st := r.remoteDesktopState()
	switch st.phase {
	case remoteDesktopConnecting:
		r.renderRDConnectingStage(c, p, ch, tx, closePanel)
	case remoteDesktopUnsupported:
		r.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopUnsupported(), "", nil, closePanel)
	case remoteDesktopNeedsEncryption:
		r.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopNeedsEncryptionTitle(), tx.RemoteDesktopNeedsEncryptionDetail(), nil, closePanel)
	case remoteDesktopPermissionNeeded:
		r.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopPermissionTitle(), tx.RemoteDesktopPermissionDetail(), r.remoteDesktopRetryConnect, closePanel)
	case remoteDesktopNeedsRestart:
		r.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopPermissionTitle(), tx.RemoteDesktopNeedsRestart(), r.remoteDesktopRetryConnect, closePanel)
	case remoteDesktopRemoteDisabled:
		r.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopRemoteDisabledTitle(), tx.RemoteDesktopRemoteDisabledDetail(), r.remoteDesktopRetryConnect, closePanel)
	case remoteDesktopNotYours:
		r.renderRDNoticeStage(c, ch, tx, tx.DevicesNotYoursFmt(kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), st.label)), tx.RemoteDesktopNotYoursDetail(), r.remoteDesktopRetryConnect, closePanel)
	case remoteDesktopAppleShareAuth:
		r.renderRDAppleShareAuthStage(c, p, ch, tx, closePanel)
	case remoteDesktopError:
		errMsg := r.remoteDesktopDetailText(tx)
		if errMsg == "" {
			errMsg = st.errText
		}
		r.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopTitle(), errMsg, r.remoteDesktopRetryConnect, closePanel)
	default:
		r.renderRDVideoCanvas(c, p, ch, tx, false)
	}
}

// rdCardStage centers a card on the remote stage. The card never outgrows its
// space: in a narrow panel or a short window it narrows and scrolls.
func rdCardStage(c *ui.Context, ch rdChromePalette, key string, maxW float32, build func(card ui.Element)) {
	ui.Column(c.Key(key)).Grow(1).FillWidth().MinHeight(0).Padding(16).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		build(ui.Scroll(c.Key(key+"-card")).FillWidth().MaxWidth(maxW).Shrink(1).MinHeight(0).
			Radius(16).Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 20, 48, 0, ui.RGBA(0, 0, 0, 0.45)))
	})
}

func (r *Controller) renderRDConnectingStage(c *ui.Context, p kit.Palette, ch rdChromePalette, tx locales.Messages, closePanel func()) {
	st := r.remoteDesktopState()
	stageMsg := tx.RemoteDesktopStageConnecting()
	if st.client != nil {
		stageMsg = tx.RemoteDesktopStageStarting()
	}
	rdCardStage(c, ch, "rd-connecting-stage", 360, func(card ui.Element) {
		card.Padding(24).Gap(14).AlignItems(ui.Center).Children(func() {
			darkP := kit.Colors(true)
			kit.RenderPixelOrbitSpinner(c, 26, true, darkP, r.host.MotionDisabled(c))
			ui.Column(c).Gap(4).AlignItems(ui.Center).Children(func() {
				title := st.label
				if title == "" {
					title = tx.RemoteDesktopTitle()
				}
				ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(ch.fgPrimary).SingleLine()
				ui.Text(c, stageMsg).FontSize(kit.FontBody).TextColor(ch.fgMuted).TextAlign(ui.Center)
			})
			ui.ButtonBase(c.Key("rd-connecting-cancel")).Height(32).Padding(0, 16).Radius(8).Center().
				Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.ServerCancel()).
				OnClick(closePanel).Children(func() {
				ui.Text(c, tx.ServerCancel()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
			})
		})
	})
}

func (r *Controller) renderRDNoticeStage(c *ui.Context, ch rdChromePalette, tx locales.Messages, title, detail string, retry, closePanel func()) {
	rdCardStage(c, ch, "remote-desktop-notice", 420, func(card ui.Element) {
		card.Padding(22, 24).Gap(12).AlignItems(ui.Start).Selectable().Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				kit.WSRemoteDesktopIcon.StandardView(c, ch.accent).Shrink(0)
				ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(ch.fgPrimary)
			})
			if detail != "" {
				ui.Text(c, detail).FontSize(kit.FontBody).LineHeight(1.5).TextColor(ch.fgMuted)
			}
			ui.Row(c).FillWidth().Wrap().Gap(8).Justify(ui.End).Margin(4, 0, 0, 0).Children(func() {
				r.renderRDNoticeModeSwitchButton(c, ch, tx, r.remoteDesktopState())
				if closePanel != nil {
					btn := ui.ButtonBase(c.Key("rd-notice-close")).Height(32).Padding(0, 14).Radius(8).Center().
						Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopClose())
					btn.Children(func() {
						ui.Text(c, tx.RemoteDesktopClose()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
					})
					btn.OnClick(closePanel)
				}
				if retry != nil {
					btn := ui.ButtonBase(c.Key("remote-desktop-retry")).Height(32).Padding(0, 16).Radius(8).Center().
						Background(ch.accent).Label(tx.RemoteDesktopRetry())
					btn.Children(func() {
						ui.Text(c, tx.RemoteDesktopRetry()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					btn.OnClick(retry)
				}
			})
		})
	})
}

func (r *Controller) renderRDVideoCanvasContent(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	switch {
	case st.surface != nil && st.usesNativeVideoSurface():
		// Embed the native open-screen-sharing RemoteSurface directly so AppKit
		// (macOS) and UIKit (iOS) receive raw pointer, scroll, magnify, touch,
		// pointer-lock, and hardware keyboard events natively, while MyGo
		// overlays rendered below sit in Covers above it.
		ui.NativeView(c, st.surface).Fill()
		if st.hasActiveStreamOrApple() && !st.decoder.hasDecodedFrame && !st.switching {
			ui.Box(c.Key("rd-awaiting-frame-overlay")).Absolute().Fill().IgnoreInput(true).Center().Children(func() {
				ui.Column(c).Gap(10).AlignItems(ui.Center).Children(func() {
					kit.RenderPixelOrbitSpinner(c, 22, true, kit.Colors(true), r.host.MotionDisabled(c))
					ui.Text(c, tx.RemoteDesktopStageStarting()).FontSize(kit.FontLabel).TextColor(ch.fgMuted)
				})
			})
		}
	case st.surface == nil && (st.svc != nil || st.decoder.videoBitmap != nil) && st.usesNativeVideoSurface():
		if st.decoder.videoBitmap != nil {
			img := ui.Image(c, st.decoder.videoBitmap).Fill().Fit(ui.Contain)
			if zoom := max(1.0, st.zoom); zoom > 1.001 && st.viewportHUD.lastCanvasW > 0 && st.viewportHUD.lastCanvasH > 0 {
				txPan := float32(st.softKB.panX * float64(st.viewportHUD.lastCanvasW))
				tyPan := float32(st.softKB.panY * float64(st.viewportHUD.lastCanvasH))
				img.TransformOrigin(0.5, 0.5).Scale(float32(zoom), float32(zoom)).Translate(txPan, tyPan)
			}
		}
		if st.hasActiveStreamOrApple() && !st.decoder.hasDecodedFrame && !st.switching {
			ui.Box(c.Key("rd-awaiting-frame-overlay")).Absolute().Fill().IgnoreInput(true).Center().Children(func() {
				ui.Column(c).Gap(10).AlignItems(ui.Center).Children(func() {
					kit.RenderPixelOrbitSpinner(c, 22, true, kit.Colors(true), r.host.MotionDisabled(c))
					ui.Text(c, tx.RemoteDesktopStageStarting()).FontSize(kit.FontLabel).TextColor(ch.fgMuted)
				})
			})
		}
	case st.decoder.jpeg != nil:
		ui.Image(c, st.decoder.jpeg).Fill().Fit(ui.Contain)
	default:
		ui.Box(c).Fill().Center().Children(func() {
			if st.phase == remoteDesktopReady && !st.busy && st.targetValid() {
				btn := ui.ButtonBase(c.Key("remote-desktop-resume")).Height(38).Padding(0, 18).Radius(19).Center().
					Background(ch.accent).Label(tx.RemoteDesktopRetry())
				btn.Children(func() {
					ui.Text(c, tx.RemoteDesktopRetry()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(ui.Hex("#FFFFFF")).SingleLine()
				})
				btn.OnClick(func() { r.startRemoteDesktopTarget(st.target, false) })
				return
			}
			ui.Column(c).Gap(10).AlignItems(ui.Center).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 22, true, kit.Colors(true), r.host.MotionDisabled(c))
				ui.Text(c, tx.RemoteDesktopStageStarting()).FontSize(kit.FontLabel).TextColor(ch.fgMuted)
			})
		})
	}

	// Dimmed transition overlay while switching display or quality
	// so the previous frame stays subtly visible instead of flashing black.
	if st.switching {
		ui.Box(c.Key("rd-switching-overlay")).Absolute().Fill().
			Background(ui.RGBA(0, 0, 0, 0.55)).Center().Children(func() {
			ui.Row(c).Padding(10, 16).Gap(10).Radius(14).AlignItems(ui.Center).
				Background(ui.RGBA(17, 19, 27, 0.88)).Border(0.5, ch.pillBorder).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 16, true, kit.Colors(true), r.host.MotionDisabled(c))
				ui.Text(c, tx.RemoteDesktopSwitching()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
			})
		})
	} else if st.residency.reconnecting {
		r.renderRDReconnectingPill(c, ch, tx, st)
	}
}

func (r *Controller) renderRDVirtualCursorAndHold(c *ui.Context, ch rdChromePalette, st *remoteDesktopState, bounds ui.Rect) {
	// High-contrast virtual cursor reticle fallback ONLY for JPEG/headless
	// mode. Native video renders a crisp macOS vector cursor at 120Hz via
	// CursorOverlayLayer + PointerLoupeView directly in CoreAnimation.
	if st.surface == nil && st.cursorClip.trackpadMode && st.leaseID != "" && st.target.Kind == "display" {
		fw, fh := st.decoder.frameW, st.decoder.frameH
		if fw <= 0 || fh <= 0 {
			fw, fh = 1920, 1080
		}
		vp := rdViewportTransform{view: bounds, frameW: fw, frameH: fh, zoom: max(1, st.zoom), panX: st.softKB.panX, panY: st.softKB.panY}
		if cx, cy, ok := remoteDesktopPointToView(st.cursorClip.cursorNX, st.cursorClip.cursorNY, vp); ok {
			// Subtle tap ripple ring on click (200ms, zero idle timers).
			if !st.leaseInput.lastClickAt.IsZero() {
				age := time.Since(st.leaseInput.lastClickAt)
				if age < 200*time.Millisecond && !r.host.MotionDisabled(c) {
					tFrac := float32(age.Seconds() / 0.2)
					ringR := 10 + tFrac*14
					ui.Box(c.Key("rd-cursor-ripple")).Absolute().IgnoreInput(true).
						Left(cx-ringR).Top(cy-ringR).Size(ringR*2, ringR*2).Radius(ringR).
						Border(1.5, ch.accent.Alpha(1-tFrac))
					c.AnimationFrame()
				}
			}
			// Crisp obsidian-center + white-ring pointer indicator.
			ui.Box(c.Key("rd-virtual-cursor")).Absolute().IgnoreInput(true).
				Left(cx-7).Top(cy-7).Size(14, 14).Radius(7).
				Background(ui.RGBA(17, 19, 27, 0.85)).Border(2, ui.Hex("#FFFFFF")).
				Shadow(0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.7)).Center().Children(func() {
				ui.Box(c).Size(4, 4).Radius(2).Background(ch.accent)
			})
		}
	}

	// Tactile long-press circular progress ring (fallback for JPEG/headless
	// mode; native iOS video renders PressIndicatorView directly in UIKit).
	if st.surface == nil && st.leaseInput.pressActive && st.leaseInput.pressTouch && !st.leaseInput.pressDragged && !st.leaseInput.trackpadDrag && !st.leaseInput.pressAt.IsZero() {
		elapsed := time.Since(st.leaseInput.pressAt)
		const holdDelay = 150 * time.Millisecond
		if elapsed >= holdDelay {
			prog := float32((elapsed - holdDelay).Seconds() / (remoteDesktopLongPress - holdDelay).Seconds())
			if prog > 1 {
				prog = 1
			}
			ix, iy := st.leaseInput.pressX, st.leaseInput.pressY
			if st.cursorClip.trackpadMode {
				fw, fh := st.decoder.frameW, st.decoder.frameH
				if fw <= 0 || fh <= 0 {
					fw, fh = 1920, 1080
				}
				vp := rdViewportTransform{view: bounds, frameW: fw, frameH: fh, zoom: max(1, st.zoom), panX: st.softKB.panX, panY: st.softKB.panY}
				if cx, cy, ok := remoteDesktopPointToView(st.cursorClip.cursorNX, st.cursorClip.cursorNY, vp); ok {
					ix, iy = cx, cy
				}
			}
			outerR := float32(22)
			innerD := 10 + prog*(outerR*2-10)
			ringAlpha := float32(0.35) + prog*0.65
			fillAlpha := float32(0.06) + prog*0.22
			ui.Box(c.Key("rd-press-indicator")).Absolute().IgnoreInput(true).
				Left(ix-outerR).Top(iy-outerR).Size(outerR*2, outerR*2).Radius(outerR).
				Background(ui.RGBA(0, 0, 0, 0.28)).Border(2.5, ui.RGBA(255, 255, 255, ringAlpha)).
				Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.45)).Center().Children(func() {
				ui.Box(c).Size(innerD, innerD).Radius(innerD / 2).Background(ui.RGBA(255, 255, 255, fillAlpha))
			})
			if prog < 1 && !r.host.MotionDisabled(c) {
				c.AnimationFrame()
			}
		} else if !r.host.MotionDisabled(c) {
			c.After(holdDelay - elapsed)
		}
	}
}

// remoteDesktopPortraitTrackpadZoneRect reports the rounded thumb pad etched
// into the empty lower letterbox in portrait trackpad mode. The native iOS
// surface pins a zoomed frame with vertical slack to the top edge, so the
// entire unused band stays below the video and remains thumb-reachable.
func remoteDesktopPortraitTrackpadZoneRect(st *remoteDesktopState, bounds ui.Rect, topAnchoredZoom bool) (ui.Rect, bool) {
	if st == nil || !st.cursorClip.trackpadMode || st.leaseID == "" ||
		st.target.Kind != "display" || st.softKB.keyboardOpen {
		return ui.Rect{}, false
	}
	if bounds.W <= 0 || bounds.H <= 0 || bounds.H <= bounds.W {
		return ui.Rect{}, false
	}
	fw, fh := st.decoder.frameW, st.decoder.frameH
	if fw <= 0 || fh <= 0 {
		fw, fh = 1920, 1080
	}
	_, ly, _, lh := remoteDesktopLetterbox(bounds.W, bounds.H, fw, fh)
	imageBottom := ly + lh
	if st.zoom > 1.01 {
		if !topAnchoredZoom {
			return ui.Rect{}, false
		}
		imageBottom = lh * float32(st.zoom)
	}
	emptyBottom := bounds.H - imageBottom
	if emptyBottom < 170 {
		return ui.Rect{}, false
	}
	padTop := imageBottom + 14
	padH := emptyBottom - 86
	if padH < 96 {
		return ui.Rect{}, false
	}
	return ui.Rect{X: 16, Y: padTop, W: bounds.W - 32, H: padH}, true
}

func renderRDPortraitTrackpadZone(c *ui.Context, tx locales.Messages, st *remoteDesktopState, bounds ui.Rect) {
	topAnchoredZoom := st.surface != nil && st.usesNativeVideoSurface()
	zone, ok := remoteDesktopPortraitTrackpadZoneRect(st, bounds, topAnchoredZoom)
	if !ok {
		return
	}
	// In mobile Portrait Trackpad mode, gently etch the empty lower letterbox
	// region as a dedicated MacBook Trackpad zone so the user's thumb never
	// blocks the remote Mac screen.
	ui.Box(c.Key("rd-portrait-trackpad-zone")).Absolute().IgnoreInput(true).
		Left(zone.X).Top(zone.Y).Size(zone.W, zone.H).Radius(18).
		Background(ui.RGBA(255, 255, 255, 0.025)).Border(0.5, ui.RGBA(255, 255, 255, 0.08)).
		Center().Padding(12).Children(func() {
		ui.Column(c).Gap(6).AlignItems(ui.Center).Children(func() {
			kit.RDCursorIcon.StandardView(c, ui.RGBA(243, 245, 250, 0.24))
			ui.Text(c, tx.RemoteDesktopTrackpadGuide()).FontSize(kit.FontCaption).TextColor(ui.RGBA(243, 245, 250, 0.34)).TextAlign(ui.Center)
		})
	})
}

func (r *Controller) renderRDVideoCanvasOverlays(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, showVirtualCursor, dropOver bool) {
	// Native Drag-and-Drop "Send to remote Desktop" visual overlay.
	if st.cursorClip.dropHover || dropOver {
		ui.Box(c.Key("rd-drop-overlay")).Absolute().Fill().IgnoreInput(true).
			Padding(12).Background(ui.RGBA(12, 16, 28, 0.56)).Center().Children(func() {
			ui.Box(c).Fill().Radius(14).Border(2, ch.accent).Center().Children(func() {
				ui.Row(c).Padding(12, 20).Gap(10).Radius(16).AlignItems(ui.Center).
					Background(ui.RGBA(17, 19, 27, 0.92)).Border(1, ch.accent.Alpha(0.65)).
					Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.6)).Children(func() {
					kit.RDDropFileIcon.StandardView(c, ch.accent).Shrink(0)
					ui.Text(c, tx.RemoteDesktopDropOverlay()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(ch.fgPrimary).SingleLine()
				})
			})
		})
	}

	// Toggleable monospace Performance / Debug HUD (Compact 8-line or Expanded diagnostics).
	if st.unlockUI.showDebugHUD && st.phase == remoteDesktopStreaming {
		if st.viewportHUD.hudMode == rdHUDModeCompact {
			r.renderRDCompactHUD(c, ch, tx, showVirtualCursor)
		} else {
			r.renderRDDebugHUD(c, ch, tx, showVirtualCursor)
		}
	}

	// Direct-touch anti-drag vs classic left-drag mode toggle pill on non-native touch canvases.
	if showVirtualCursor && !(st.svc != nil && st.surface != nil && st.codec.IsVideo() && runtime.GOOS == "ios") && !st.cursorClip.trackpadMode && st.leaseID != "" && st.target.Kind == "display" &&
		st.phase == remoteDesktopStreaming && !st.softKB.keyboardOpen && !st.menusA.mobileSheetOpen &&
		!st.appLib.miniMonitor.active && !(r.remoteDesktopIsAppMode(st) && st.appLib.appModeHome) {
		r.renderRDTouchGesturePill(c, ch, tx, st)
	}

	// Pointer Lock 3-second floating release hint (open-screen-sharing style).
	if st.viewportHUD.pointerLocked && time.Now().Before(st.viewportHUD.pointerLockHintUntil) {
		ui.Row(c.Key("rd-pointer-lock-hint")).Absolute().IgnoreInput(true).Top(14).Left(16).Right(16).Justify(ui.Center).Children(func() {
			ui.Box(c).Padding(7, 14).Radius(16).
				Background(ui.RGBA(17, 19, 27, 0.90)).Border(0.5, ch.pillBorder).
				Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
				hint := kit.PlatformCmdKeyText(tx.RemoteDesktopPointerLockHint(), tx.RemoteDesktopPointerLockHintCtrlAlt())
				if r.remoteDesktopHostPlatform(st) == "windows" {
					hint = tx.RemoteDesktopPointerLockHintCtrlAlt()
				}
				ui.Text(c, hint).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
			})
		})
	}

	if !showVirtualCursor {
		r.renderRDHUDToast(c, ch, st)
	}

	// Subtle dismissible transient status banner (e.g. window read-only, accessibility needed, or lease conflict).
	if st.detail != "" {
		safeBottom := float32(14)
		bannerMaxW := float32(520)
		if !r.host.IsDesktopPlatform() {
			_, _, bot, _ := c.SafeArea()
			if bot >= kit.KeyboardIMEThreshold {
				bot = 0
			}
			safeBottom = max(safeBottom, bot+14)
			if st.phase == remoteDesktopStreaming && !st.softKB.keyboardOpen && !st.menusA.mobileSheetOpen {
				clearOffset := bot + 66
				if r.remoteDesktopIsAppMode(st) && !st.appLib.appModeHome {
					clearOffset = bot + 102
				}
				safeBottom = max(safeBottom, clearOffset)
			}
		}
		if vw, _ := r.host.ViewportSize(c); vw > 60 {
			bannerMaxW = min(bannerMaxW, vw-28)
		}
		ui.Row(c.Key("rd-detail-banner")).Absolute().Bottom(safeBottom).Left(14).MaxWidth(bannerMaxW).
			Padding(8, 10, 8, 12).Gap(8).Radius(10).AlignItems(ui.Center).
			Background(ui.RGBA(17, 19, 27, 0.90)).Border(0.5, ch.pillBorder).
			Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
			ui.Text(c, r.remoteDesktopDetailText(tx)).Shrink(1).MinWidth(0).FontSize(kit.FontLabel).TextColor(ch.fgPrimary).MaxLines(3)
			dis := ui.ButtonBase(c.Key("rd-detail-dismiss")).Size(20, 20).Radius(10).Center().Shrink(0).
				Label(tx.RemoteDesktopClose())
			if dis.Hovered() {
				dis.Background(ch.pillHover)
			}
			dis.Children(func() { kit.CloseIcon.StandardView(c, ch.fgMuted) })
			dis.OnClick(func() {
				st.detail = ""
				r.host.InvalidateAllWindows()
			})
		})
	}
}

func (r *Controller) renderRDHUDToast(c *ui.Context, ch rdChromePalette, st *remoteDesktopState) {
	if st == nil || st.appShot.appShotCropping || st.softKB.toastText == "" || !time.Now().Before(st.softKB.toastUntil) {
		return
	}
	botOffset := float32(18)
	if !r.host.IsDesktopPlatform() {
		_, _, bot, _ := c.SafeArea()
		if bot >= kit.KeyboardIMEThreshold {
			bot = 0
		}
		if r.remoteDesktopIsAppMode(st) && !st.appLib.appModeHome && !st.softKB.keyboardOpen {
			botOffset = max(float32(56), bot+48)
		} else {
			botOffset = max(float32(18), bot+12)
		}
		if st.appShot.appShotBmp != nil {
			botOffset += 68
		}
	}
	ui.Row(c.Key("rd-hud-toast-row")).Absolute().IgnoreInput(true).Bottom(botOffset).Left(16).Right(16).Justify(ui.Center).Children(func() {
		ui.Box(c).Padding(7, 14).Radius(16).
			Background(ui.RGBA(17, 19, 27, 0.90)).Border(0.5, ch.pillBorder).
			Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
			ui.Text(c, st.softKB.toastText).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
		})
	})
}

func (r *Controller) renderRDVideoCanvas(c *ui.Context, p kit.Palette, ch rdChromePalette, tx locales.Messages, showVirtualCursor bool) {
	st := r.remoteDesktopState()
	r.syncRemoteDesktopNativeInteraction()
	controlling := st.phase == remoteDesktopStreaming && st.leaseID != "" && st.target.Kind == "display"
	surface := ui.Box(c.Key("remote-desktop-surface")).
		Bind(&st.cursorClip.canvasHandle).
		Grow(1).FillWidth().MinHeight(120).
		Background(ui.Hex("#000000")).Clip()
	if st.surface == nil && controlling && st.cursorClip.localIME {
		surface.HandleTextInput(r.ensureRemoteDesktopIMEClient(st))
	} else {
		surface.HandleTextInput(nil)
	}
	surface.Cursor(remoteDesktopUICursor(st.cursorClip.cursorShape)).
		Focusable().Label(tx.RemoteDesktopSurfaceLabel())
	if st.cursorClip.canvasPendingFocus && st.phase == remoteDesktopStreaming && !st.softKB.keyboardOpen {
		st.cursorClip.canvasPendingFocus = false
		st.cursorClip.canvasHandle.Focus(c)
		if st.svc != nil && st.usesNativeVideoSurface() {
			_ = st.svc.Focus()
		}
	}
	surface.HandleInput(func(ev ui.InputEvent) bool {
		nativeSurface := st.svc != nil && st.surface != nil && st.usesNativeVideoSurface() && (runtime.GOOS == "darwin" || runtime.GOOS == "ios")
		if ev.Kind == ui.InputPointerDown {
			if st.appLib.miniMonitor.active && st.leaseID == "" && ev.Button == 0 && ev.Clicks >= 2 {
				r.exitRDMiniMonitor(st)
				return true
			}
			if r.isEmbeddedRemoteDesktop() {
				r.focusEmbeddedRemoteDesktop()
			}
			if st.menusA.infoMenuOpen || st.menusA.targetMenuOpen || st.menusA.clipMenuOpen || st.menusA.cmdMenuOpen {
				st.closeMenus()
				r.host.InvalidateAllWindows()
			}
			// Tapping the picture while the mobile overlay toolbar is open
			// dismisses it immediately and returns focus to the remote Mac.
			if showVirtualCursor && st.menusA.mobileToolbarExpanded {
				st.menusA.mobileToolbarExpanded = false
				r.host.InvalidateAllWindows()
			}
			if !st.softKB.keyboardOpen {
				st.cursorClip.canvasHandle.Focus(c)
			}
			if nativeSurface {
				return false
			}
			// Automatically re-acquire control when clicking the display after an
			// idle lease timeout, unless the user explicitly chose View-Only or Mini Monitor.
			if st.leaseID == "" && !st.decoder.userViewOnly && !st.appLib.miniMonitor.active && st.target.Kind == "display" &&
				st.status.RemoteDesktopControl && st.status.AccessibilityReady && !st.busy && st.sessionID != "" {
				r.remoteDesktopAcquireControl()
			}
		}
		if nativeSurface {
			return false
		}
		bounds := st.cursorClip.canvasHandle.Bounds(c)
		if r.remoteDesktopHandleTouchInput(ev, bounds) {
			return true
		}
		return r.remoteDesktopInput(ev, bounds)
	})
	surface.Children(func() {
		bounds := st.cursorClip.canvasHandle.Bounds(c)
		if bounds.W > 0 && bounds.H > 0 {
			st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH = bounds.W, bounds.H
		}
		dropOver := false
		if st.surface == nil && controlling {
			if files := surface.DroppedFiles(); len(files) > 0 {
				r.remoteDesktopUploadDroppedFiles(files)
			}
			dropOpts := transfer.DropOptions{
				Formats:    []transfer.Format{transfer.URIList, transfer.FileList},
				Operations: transfer.Copy,
			}
			if drop, ok := ui.DropData(surface, dropOpts); ok {
				if paths := remoteDesktopTransferPaths(drop.Data); len(paths) > 0 {
					r.remoteDesktopUploadDroppedFiles(paths)
				}
			}
			_, dataOver := ui.DataDragOver(surface, dropOpts)
			dropOver = surface.FileDragOver() || dataOver
		}
		r.renderRDVideoCanvasContent(c, ch, tx, st)

		// Note: In mobile App Mode, App Library and docked bottom Home Bar are
		// rendered cleanly at the mobile stage level (non-overlapping with video).

		if showVirtualCursor {
			r.renderRDVirtualCursorAndHold(c, ch, st, bounds)
			renderRDPortraitTrackpadZone(c, tx, st, bounds)
		}

		r.renderRDVideoCanvasOverlays(c, ch, tx, st, showVirtualCursor, dropOver)
	})
}
