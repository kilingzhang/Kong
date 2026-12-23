package remotedesktop

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
	"runtime"
	"strconv"
	"time"
)

// ---------------------------------------------------------------------------
// 10/10 Mobile Stage (open-screen-sharing Letterbox-Aware ToolbarDock Craft)
// Full-Bleed Canvas + Smart Letterbox-Docked / Pull-Handle Glass Capsule Bar
// + Virtual Cursor + Portrait Trackpad Zone + 4-Capsule Keyboard Accessory Bar
// ---------------------------------------------------------------------------

type rdMobileDockMode int

const (
	rdDockOverlay rdMobileDockMode = iota // Video fills edge-to-edge -> 34x14 chevron pull-handle
	rdDockTop                             // Generous top black letterbox (Portrait) -> dock horizontally in letterbox
	rdDockLeft                            // Generous left black pillarbox -> dock vertically in letterbox
)

func remoteDesktopMobileDockMode(viewW, viewH, safeTop, safeLeft float32, frameW, frameH int, zoom float64) (rdMobileDockMode, float32, float32) {
	if viewW <= 0 || viewH <= 0 || zoom > 1.01 {
		return rdDockOverlay, 0, 0
	}
	if frameW <= 0 || frameH <= 0 {
		frameW, frameH = 1920, 1080
	}
	lx, ly, _, _ := remoteDesktopLetterbox(viewW, viewH, frameW, frameH)
	if lx-safeLeft >= 56 {
		return rdDockLeft, lx, ly
	}
	if ly-safeTop >= 62 {
		return rdDockTop, lx, ly
	}
	return rdDockOverlay, lx, ly
}

type rdMobileStageBodyOpts struct {
	p             kit.Palette
	ch            rdChromePalette
	tx            locales.Messages
	top           float32
	right         float32
	bottom        float32
	left          float32
	controlling   bool
	isAppMode     bool
	imeOpen       bool
	nativeIOSLift bool
	closePanel    func()
}

func (r *Controller) renderRDMobileStageCanvasAndKB(c *ui.Context, st *remoteDesktopState, opts rdMobileStageBodyOpts) {
	p, ch, tx := opts.p, opts.ch, opts.tx
	appWindowActive := opts.isAppMode && !st.appLib.appModeHome && (st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady)
	ui.Column(c).Fill().Children(func() {
		// In App Mode viewing a placed window, keep the Mac app cleanly below
		// the Dynamic Island / notch and above the docked Home Bar so neither
		// the window titlebar nor bottom input bars are ever occluded.
		if appWindowActive && opts.top > 0 {
			ui.Box(c.Key("rd-app-top-safe")).FillWidth().Height(opts.top).Shrink(0).Background(ch.stageBg)
		}
		if st.phase != remoteDesktopStreaming && st.phase != remoteDesktopReady {
			r.renderDesktopMainStage(c, p, ch, tx, opts.closePanel)
		} else {
			ui.Box(c.Key("rd-mobile-canvas-slot")).Grow(1).FillWidth().MinHeight(0).
				Padding(0, opts.right, 0, opts.left).Children(func() {
				r.renderRDVideoCanvas(c, p, ch, tx, true)
			})
		}
		if appWindowActive && !st.softKB.keyboardOpen && !st.menusA.mobileSheetOpen && !st.appShot.appShotCropping {
			r.renderRDAppModeHomeBar(c, p, ch, tx, true)
		}

		// Hidden native iOS soft-keyboard text bridge + 4-capsule Mac accessory bar.
		if opts.controlling && st.softKB.keyboardOpen && st.target.Kind == "display" && !opts.nativeIOSLift {
			r.renderRDMobileKBInput(c, ch, tx, st, false)
			r.remoteDesktopMobileShortcutBar(c, ch, tx)
		}
	})

	// On iOS native surface, mount the MyGo UITextInput bridge (SurfaceWindow)
	// and float the 4-capsule Mac accessory bar directly above the keyboard
	// without shrinking the video frame.
	if opts.controlling && st.softKB.keyboardOpen && st.target.Kind == "display" && opts.nativeIOSLift {
		kbBot := float32(0)
		if opts.imeOpen {
			kbBot = opts.bottom
		}
		ui.Box(c.Key("rd-mobile-kb-float")).Absolute().Left(0).Right(0).Bottom(kbBot).Children(func() {
			r.renderRDMobileKBInput(c, ch, tx, st, true)
			r.remoteDesktopMobileShortcutBar(c, ch, tx)
		})
	}
}

func (r *Controller) renderRDMobileKBInput(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, floating bool) {
	kbIn := ui.TextInputBase(c.Key("rd-mobile-kb-input"), &st.softKB.kbInput).
		Bind(&st.softKB.kbHandle).FocusBind(&st.softKB.kbFocusBind, true)
	if floating {
		kbIn.Absolute().Top(0).Left(0).Size(2, 2).Padding(0).Opacity(0)
	} else {
		kbIn.FillWidth().Height(2).Padding(0).Opacity(0)
	}
	kbIn.FontSize(kit.FontReading).TextColor(ch.fgPrimary).
		Label(tx.RemoteDesktopKeyboardInput()).
		ReturnKey(ui.ReturnSend).
		OnPaste(func(text string) bool {
			if text != "" {
				r.remoteDesktopDispatchVirtualText(text)
			}
			return true
		}).
		OnTextKey(func(k ui.TextKey) bool {
			name := remoteDesktopKeyName(k.Key)
			if name == "" {
				return false
			}
			r.remoteDesktopSendKeyTap(name, remoteDesktopModifierList(k.Mods)...)
			return true
		}).
		OnChange(func() {
			txt := st.softKB.kbInput
			st.softKB.kbInput = ""
			if txt != "" {
				r.remoteDesktopDispatchVirtualText(txt)
			}
		}).
		OnSubmit(func() {
			r.remoteDesktopSendKeyTap("return")
		})
	if st.softKB.kbPendingFocus {
		st.softKB.kbPendingFocus = false
		st.softKB.kbFocusBind = true
		st.softKB.kbFocusedAt = time.Time{}
		st.softKB.kbHandle.Focus(c)
	} else if st.softKB.kbFocusBind {
		if st.softKB.kbFocusedAt.IsZero() {
			st.softKB.kbFocusedAt = time.Now()
		}
	} else if !st.softKB.kbFocusedAt.IsZero() {
		r.closeMobileSoftKeyboard(c, st)
		r.host.InvalidateAllWindows()
	}
}

func (r *Controller) renderRDMobileFloatingThumbControls(c *ui.Context, st *remoteDesktopState, opts rdMobileStageBodyOpts) {
	ch, tx := opts.ch, opts.tx
	safeBot := max(float32(16), opts.bottom+10)
	if opts.isAppMode {
		// Clear the docked Snug Home Bar cleanly.
		safeBot = max(float32(52), opts.bottom+46)
	}
	if st.target.Kind == "display" && st.leaseID == "" {
		// Floating primary "Take control" pill at bottom center.
		ui.Row(c).Absolute().PassThrough().Bottom(safeBot).Left(16).Right(16).Justify(ui.Center).Children(func() {
			acq := ui.ButtonBase(c.Key("remote-desktop-acquire")).
				Height(44).Padding(0, 22).Radius(22).Center().
				Background(ch.accent).Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).
				Label(tx.RemoteDesktopAcquire()).Disabled(st.busy || st.sessionID == "")
			acq.Children(func() {
				ui.Text(c, tx.RemoteDesktopAcquire()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(ui.Hex("#FFFFFF")).SingleLine()
			})
			acq.OnClick(func() {
				kit.PlayTouchHapticLight(c)
				r.remoteDesktopAcquireControl()
			})
		})
		return
	}
	if !opts.controlling || st.target.Kind != "display" {
		return
	}
	// Bottom-left compact zoom pill ONLY when zoomed.
	if st.zoom > 1.01 {
		pct := strconv.Itoa(int(st.zoom*100 + 0.5))
		ui.Row(c.Key("rd-mobile-zoom-pill")).Absolute().Bottom(safeBot).Left(max(12, opts.left+12)).
			Height(40).Padding(0, 4).Radius(20).AlignItems(ui.Center).
			Background(ui.RGBA(17, 19, 27, 0.84)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
			Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.45)).Children(func() {
			zOut := ui.ButtonBase(c.Key("rd-mobile-zoom-out")).Size(34, 34).Radius(17).Center().Label(tx.RemoteDesktopZoomOut())
			zOut.Children(func() { kit.RDZoomOutIcon.StandardView(c, ch.fgPrimary) })
			zOut.OnClick(func() { r.remoteDesktopStepZoom(-0.5) })

			zReset := ui.ButtonBase(c.Key("remote-desktop-reset-zoom")).Height(34).Padding(0, 6).Center().Label(tx.RemoteDesktopResetZoom(pct))
			zReset.Children(func() {
				ui.Text(c, pct+"%").FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
			})
			zReset.OnClick(func() { r.remoteDesktopToggleScale() })

			zIn := ui.ButtonBase(c.Key("rd-mobile-zoom-in")).Size(34, 34).Radius(17).Center().Label(tx.RemoteDesktopZoomIn()).Disabled(st.zoom >= 3.99)
			zIn.Children(func() { kit.RDZoomInIcon.StandardView(c, ch.fgPrimary) })
			zIn.OnClick(func() { r.remoteDesktopStepZoom(0.5) })
		})
	}

	// Bottom-right sleek floating thumb capsule: Desktop Mode only
	// (Snug App Mode has native single-finger scroll & long-press right-click).
	if !opts.isAppMode {
		ui.Row(c.Key("rd-mobile-thumb-capsule")).Absolute().Bottom(safeBot).Right(max(12, opts.right+12)).
			Height(44).Padding(4, 5).Gap(5).Radius(22).AlignItems(ui.Center).
			Background(ui.RGBA(17, 19, 27, 0.86)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
			Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
			rcBtn := ui.ButtonBase(c.Key("rd-mobile-right-click")).
				Height(36).Padding(0, 12).Radius(18).Center().KeepFocus().
				Background(ch.pillBg).Label(tx.RemoteDesktopRightClick())
			rcBtn.Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					kit.RDRightClickIcon.StandardView(c, ch.fgPrimary)
					ui.Text(c, tx.RemoteDesktopRightClick()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
				})
			})
			rcBtn.OnClick(func() {
				kit.PlayTouchHapticLight(c)
				r.remoteDesktopSendRightClickAtCursor()
			})

			// Unambiguous 2-segment mode pill: active icon is clearly highlighted.
			ui.Row(c).Height(36).Padding(2).Gap(2).Radius(18).Background(ch.pillBg).AlignItems(ui.Center).Children(func() {
				tpBtn := ui.ButtonBase(c.Key("rd-thumb-trackpad")).
					Size(34, 32).Radius(16).Center().KeepFocus().
					Label(tx.RemoteDesktopTrackpad()).AccessSelected(st.cursorClip.trackpadMode)
				tpFg := ch.fgMuted
				if st.cursorClip.trackpadMode {
					tpBtn.Background(ch.accent)
					tpFg = ui.Hex("#FFFFFF")
				}
				tpBtn.Children(func() { kit.RDCursorIcon.StandardView(c, tpFg) })
				tpBtn.OnClick(func() {
					kit.PlayTouchHapticSelection(c)
					st.cursorClip.trackpadMode = true
					st.leaseInput.trackpadDrag = false
					r.host.InvalidateAllWindows()
				})

				dirBtn := ui.ButtonBase(c.Key("rd-thumb-direct")).
					Size(34, 32).Radius(16).Center().KeepFocus().
					Label(tx.RemoteDesktopDirectTouch()).AccessSelected(!st.cursorClip.trackpadMode)
				dirFg := ch.fgMuted
				if !st.cursorClip.trackpadMode {
					dirBtn.Background(ch.accent)
					dirFg = ui.Hex("#FFFFFF")
				}
				dirBtn.Children(func() { kit.RDTouchIcon.StandardView(c, dirFg) })
				dirBtn.OnClick(func() {
					kit.PlayTouchHapticSelection(c)
					st.cursorClip.trackpadMode = false
					st.leaseInput.trackpadDrag = false
					r.host.InvalidateAllWindows()
				})
			})
		})
	}
}

func (r *Controller) remoteDesktopMobileStage(c *ui.Context, p kit.Palette, tx locales.Messages, closePanel func()) {
	st := r.remoteDesktopState()
	r.ensureRemoteDesktopDefaultViewMode(c)
	ch := remoteDesktopChrome(p)
	top, right, bottom, left := c.SafeArea()
	imeOpen := bottom >= kit.KeyboardIMEThreshold
	controlling := st.phase == remoteDesktopStreaming && st.leaseID != "" && st.hasVisualFrameReady()
	isAppMode := r.remoteDesktopIsAppMode(st)

	viewW, viewH := r.host.ViewportSize(c)
	if st.viewportHUD.lastCanvasW > 0 && st.viewportHUD.lastCanvasH > 0 && !isAppMode {
		viewW, viewH = st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH
	}
	// Record exact unobstructed App Mode video canvas size (between top safe area
	// and docked bottom Home Bar) BEFORE the video surface lays out so virtual
	// display creation immediately matches the exact unobstructed aspect ratio.
	if isAppMode && viewW > 0 && viewH > 0 {
		safeBottom := bottom
		if imeOpen {
			safeBottom = 0
		}
		homeBarH := float32(40) + max(float32(6), safeBottom)
		unobW := max(float32(200), viewW-left-right)
		unobH := max(float32(240), viewH-top-homeBarH)
		st.appStage.appStageW, st.appStage.appStageH = unobW, unobH
	}
	dockMode, letterX, letterY := remoteDesktopMobileDockMode(viewW, viewH, top, left, st.decoder.frameW, st.decoder.frameH, max(1, st.zoom))
	if st.phase != remoteDesktopStreaming && st.phase != remoteDesktopReady {
		dockMode = rdDockTop
		letterY = max(float32(96), top+80)
	}

	ui.DialogBase(c.Key("remote-desktop"), &st.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ch.stageBg).Padding(0).AlignItems(ui.Stretch).Justify(ui.Start)
		panel.Column().Fill().Background(ch.stageBg).Padding(0).Gap(0).Clip()
		panel.Children(func() {
			// Anchor modal focus on a neutral sibling so dismissing the iOS soft
			// keyboard cannot bounce focus back into rd-mobile-kb-input.
			kit.RenderModalFocusAnchor(c, "rd-mobile-focus-anchor")
			if !controlling {
				c.OnShortcut(0, ui.KeyEscape, closePanel)
			}

			// 1. Main full-bleed stage. On iOS with native RemoteSurface, ViewIOS.swift
			// uses keyboardLayoutGuide + liftAboveKeyboard() so the remote screen shifts
			// smoothly without squishing; non-native fallback shrinks above the keyboard.
			nativeIOSLift := runtime.GOOS == "ios" && st.surface != nil && st.usesNativeVideoSurface()
			stageTopPad := float32(0)
			if st.phase != remoteDesktopStreaming && st.phase != remoteDesktopReady {
				stageTopPad = top
			}
			stageBottomPad := float32(0)
			if imeOpen && !nativeIOSLift {
				stageBottomPad = bottom
			}
			bodyOpts := rdMobileStageBodyOpts{
				p: p, ch: ch, tx: tx,
				top: top, right: right, bottom: bottom, left: left,
				controlling: controlling, isAppMode: isAppMode, imeOpen: imeOpen, nativeIOSLift: nativeIOSLift,
				closePanel: closePanel,
			}
			ui.Box(c.Key("rd-mobile-stage-wrap")).Grow(1).FillWidth().MinHeight(0).
				Padding(stageTopPad, 0, stageBottomPad, 0).Children(func() {
				r.renderRDMobileStageCanvasAndKB(c, st, bodyOpts)

				// 2. Letterbox-Aware Smart Glass Capsule Toolbar (Desktop Mode only;
				// Snug App Mode keeps the screen clean and places navigation in the bottom Home Bar).
				if !st.menusA.mobileSheetOpen && !isAppMode {
					r.renderMobileSmartToolbar(c, rdMobileToolbarArgs{
						ch: ch, tx: tx, dockMode: dockMode, safeTop: top, safeRight: right, safeLeft: left,
						letterX: letterX, letterY: letterY, controlling: controlling, closePanel: closePanel,
					})
				}

				// 2a. UU-aligned non-blocking Lock Screen / Auto-Unlock banner.
				if !st.menusA.mobileSheetOpen && !st.unlockUI.unlockModalOpen {
					r.renderRDLockScreenBanner(c, ch, tx, max(float32(58), top+52))
				}

				// 2a-bis. Floating Return-to-Chat / Agent-Replied capsule for instant PiP shrink.
				r.renderMobileReturnToChatPill(c, rdMobileReturnPillArgs{
					p: p, ch: ch, tx: tx,
					dockMode: dockMode, isAppMode: isAppMode,
					safeTop: top, safeRight: right, safeLeft: left, letterY: letterY,
				})

				// 2b. Snug App Library full-screen home overlay (covers the mobile stage cleanly
				// when in App Mode Home).
				if r.remoteDesktopShouldShowAppLibrary(st) {
					r.renderRDAppLibrary(c, p, ch, tx, true, closePanel)
				}

				// 3. Floating Ergonomic Thumb Controls (hidden while keyboard, sheet, screenshot, or App Library home is up).
				if st.phase == remoteDesktopStreaming && st.hasVisualFrameReady() && !st.softKB.keyboardOpen && !st.menusA.mobileSheetOpen && !(isAppMode && st.appLib.appModeHome) && !st.appShot.appShotCropping && st.appShot.appShotBmp == nil {
					r.renderRDMobileFloatingThumbControls(c, st, bodyOpts)
				}

				// 4. Snug Lossless Screenshot floating thumbnail / notice above Home Bar &
				// full-screen interactive 8-handle CropView overlay (above thumb controls).
				if isAppMode && !st.appLib.appModeHome && !st.menusA.mobileSheetOpen && (st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady) {
					r.renderRDSnugScreenshotOverlays(c, rdSnugOverlayArgs{p: p, ch: ch, tx: tx, safeTop: top, safeRight: right, safeBottom: bottom, safeLeft: left})
				}

				if isAppMode && !st.appLib.appModeHome && st.appStage.appNoticeTitle != "" &&
					!st.menusA.mobileSheetOpen && !st.unlockUI.unlockModalOpen && !st.appShot.appShotCropping {
					ui.Box(c.Key("rd-app-stage-notice-wrap")).Absolute().PassThrough().Top(max(float32(12), top+8)).Left(12).Right(12).Children(func() {
						r.renderSnugNoticeBanner(c, rdAppModeColors(p, c.Theme().Dark), tx, st)
					})
				}

				r.renderRDAppBusyOverlay(c, p, tx, st)
				r.renderRDHUDToast(c, ch, st)
			})

			// 4. Apple Control-Center Style Quick Control Sheet overlay.
			r.renderMobileControlSheet(c, ch, tx)

			// 5. UU-aligned Unlock / Auto-Unlock password modal.
			r.renderRDUnlockModal(c, p, ch, tx)
		})
	})
}

type rdMobileToolbarArgs struct {
	ch          rdChromePalette
	tx          locales.Messages
	dockMode    rdMobileDockMode
	safeTop     float32
	safeRight   float32
	safeLeft    float32
	letterX     float32
	letterY     float32
	controlling bool
	closePanel  func()
}

func (r *Controller) renderMobileSmartToolbarCapsule(c *ui.Context, args rdMobileToolbarArgs, vertical bool) {
	ch, tx, controlling, closePanel := args.ch, args.tx, args.controlling, args.closePanel
	st := r.remoteDesktopState()
	glassBg := ui.RGBA(24, 27, 38, 0.84)
	glassBorder := ui.RGBA(255, 255, 255, 0.17)
	glassShadow := ui.RGBA(0, 0, 0, 0.55)

	capsuleBtn := func(key string, icon kit.IconRef, label string, active, disabled bool, onClick func()) {
		btn := ui.ButtonBase(c.Key(key)).Size(38, 34).Radius(17).Center().Shrink(0).
			Label(label).Disabled(disabled).AccessSelected(active)
		fg := ch.fgPrimary
		if disabled {
			fg = ch.fgFaint
		} else if active {
			btn.Background(ch.accent)
			fg = ui.Hex("#FFFFFF")
		} else if btn.Pressed() {
			btn.Background(ch.pillHover)
		}
		btn.Children(func() { icon.StandardView(c, fg) })
		btn.OnClick(onClick)
	}

	cls := ui.ButtonBase(c.Key("remote-desktop-close")).Size(40, 40).Radius(20).Center().Shrink(0).
		Background(glassBg).Border(0.5, glassBorder).Shadow(0, 8, 22, 0, glassShadow).
		Label(tx.RemoteDesktopClose())
	cls.Children(func() { kit.CloseIcon.StandardView(c, ch.fgPrimary) })
	cls.OnClick(closePanel)

	var capBox ui.Element
	if vertical {
		capBox = ui.Column(c.Key("rd-mobile-glass-capsule")).Padding(5, 3).Gap(4).Radius(20).
			AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).
			Shadow(0, 8, 24, 0, glassShadow)
	} else {
		capBox = ui.Row(c.Key("rd-mobile-glass-capsule")).Height(40).Padding(3, 5).Gap(3).Radius(20).
			AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).
			Shadow(0, 8, 24, 0, glassShadow)
	}
	capBox.Children(func() {
		if len(st.displays) > 0 || len(st.windows) > 0 {
			capsuleBtn("rd-mob-bar-displays", kit.RDTargetIcon, tx.RemoteDesktopDisplays(), false, false, func() {
				kit.PlayTouchHapticSelection(c)
				r.openMobileControlSheet(c, st)
			})
		}

		if st.target.Kind == "display" {
			hasLease := st.leaseID != ""
			obsTip := tx.RemoteDesktopAcquire()
			if hasLease {
				obsTip = tx.RemoteDesktopRelease()
			}
			capsuleBtn("rd-mob-bar-mode", kit.RDEyeIcon, obsTip, !hasLease, st.busy || (st.sessionID == "" && !hasLease), func() {
				kit.PlayTouchHapticSelection(c)
				if st.leaseID != "" {
					r.remoteDesktopReleaseControl()
				} else {
					r.remoteDesktopAcquireControl()
				}
			})
		}

		scaleIcon := kit.RDScaleActualIcon
		scaleTip := tx.RemoteDesktopActualSize()
		if st.zoom > 1.01 {
			scaleIcon = kit.RDScaleFitIcon
			scaleTip = tx.RemoteDesktopFitWindow()
		}
		capsuleBtn("rd-mob-bar-scale", scaleIcon, scaleTip, st.zoom > 1.01, false, func() {
			kit.PlayTouchHapticSelection(c)
			r.remoteDesktopToggleScale()
		})

		if st.target.Kind == "display" {
			capsuleBtn("rd-mobile-keyboard", kit.RDKeyboardIcon, tx.RemoteDesktopKeyboard(), st.softKB.keyboardOpen, !controlling, func() {
				r.toggleMobileSoftKeyboard(c, st)
			})
		}

		capsuleBtn("rd-mob-bar-clip", kit.RDClipboardIcon, tx.RemoteDesktopClipboard(), false, !controlling, func() {
			kit.PlayTouchHapticLight(c)
			r.remoteDesktopSyncClipboardToHost()
		})
	})

	more := ui.ButtonBase(c.Key("rd-mobile-more")).Size(40, 40).Radius(20).Center().Shrink(0).
		Background(glassBg).Border(0.5, glassBorder).Shadow(0, 8, 22, 0, glassShadow).
		Label(tx.RemoteDesktopMoreControls()).AccessSelected(st.menusA.mobileSheetOpen)
	more.Children(func() { kit.RDMoreIcon.StandardView(c, ch.fgPrimary) })
	more.OnClick(func() {
		kit.PlayTouchHapticSelection(c)
		r.toggleMobileControlSheet(c, st)
	})
}

func (r *Controller) renderMobileSmartToolbar(c *ui.Context, args rdMobileToolbarArgs) {
	ch, tx, dockMode, safeTop, safeRight, safeLeft, letterX, letterY, controlling :=
		args.ch, args.tx, args.dockMode, args.safeTop, args.safeRight, args.safeLeft, args.letterX, args.letterY, args.controlling
	st := r.remoteDesktopState()

	dotColor := ch.fgFaint
	switch {
	case controlling:
		dotColor = ch.emerald
	case st.phase == remoteDesktopStreaming:
		dotColor = ch.info
	case st.phase == remoteDesktopConnecting:
		dotColor = ch.amber
	}
	hostLabel := kit.FirstDisplayHostLabel(st.label)
	if hostLabel == "" {
		hostLabel = tx.RemoteDesktopTitle()
	}

	switch dockMode {
	case rdDockLeft:
		dockLeft := max(float32(8), safeLeft+(letterX-safeLeft-40)/2)
		ui.Column(c.Key("rd-mobile-dock-left")).Absolute().PassThrough().Left(dockLeft).Top(max(12, safeTop+8)).Bottom(12).
			Justify(ui.Center).AlignItems(ui.Center).Gap(10).Children(func() {
			r.renderMobileSmartToolbarCapsule(c, args, true)
		})

	case rdDockTop:
		barTop := max(float32(10), safeTop+6)
		if letterY-barTop >= 88 {
			barTop = safeTop + (letterY-safeTop-68)/2
		}
		ui.Column(c.Key("rd-mobile-dock-top")).Absolute().PassThrough().Top(barTop).Left(max(8, safeLeft+8)).Right(max(8, safeRight+8)).
			AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(dotColor).Shrink(0)
				ui.Text(c, hostLabel).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ch.fgPrimary).SingleLine().MaxWidth(170).Ellipsis("…")
				if meta := r.remoteDesktopTelemetrySummary(tx); meta != "" && st.phase == remoteDesktopStreaming {
					ui.Text(c, "· "+meta).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
				}
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				r.renderMobileSmartToolbarCapsule(c, args, false)
			})
		})

	default:
		if !st.menusA.mobileToolbarExpanded {
			pullTop := max(float32(0), safeTop)
			ui.Row(c.Key("rd-mobile-pull-row")).Absolute().PassThrough().Top(pullTop).Left(0).Right(0).Justify(ui.Center).Children(func() {
				handle := ui.ButtonBase(c.Key("rd-mobile-pull-handle")).Size(88, 44).
					Justify(ui.Center).AlignItems(ui.Start).Padding(4, 0, 0, 0).
					Label(tx.RemoteDesktopExpandHUD())
				handle.Children(func() {
					ui.Row(c).Size(44, 16).Radius(8).Center().Gap(4).
						Background(ui.RGBA(20, 23, 32, 0.72)).Border(0.5, ui.RGBA(255, 255, 255, 0.20)).
						Shadow(0, 3, 10, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
						ui.Box(c).Size(5, 5).Radius(2.5).Background(dotColor)
						kit.RDChevronDownIcon.StandardView(c, ui.RGBA(255, 255, 255, 0.85))
					})
				})
				handle.OnClick(func() {
					kit.PlayTouchHapticSelection(c)
					st.menusA.mobileToolbarExpanded = true
					r.host.InvalidateAllWindows()
				})
			})
			return
		}
		pillTop := max(float32(8), safeTop+6)
		ui.Column(c.Key("rd-mobile-overlay-bar")).Absolute().PassThrough().Top(pillTop).Left(max(8, safeLeft+8)).Right(max(8, safeRight+8)).
			AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				r.renderMobileSmartToolbarCapsule(c, args, false)
			})
			colBtn := ui.ButtonBase(c.Key("rd-mobile-toolbar-collapse")).Size(44, 18).Radius(9).Center().
				Background(ui.RGBA(20, 23, 32, 0.76)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
				Label(tx.RemoteDesktopCollapseHUD())
			colBtn.Children(func() { kit.RDChevronUpIcon.StandardView(c, ch.fgMuted) })
			colBtn.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				st.menusA.mobileToolbarExpanded = false
				r.host.InvalidateAllWindows()
			})
		})
	}
}
