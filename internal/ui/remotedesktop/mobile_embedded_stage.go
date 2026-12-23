package remotedesktop

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
	"runtime"
	"time"
)

func (st *remoteDesktopState) hasVisualFrameReady() bool {
	if st == nil {
		return false
	}
	return (!st.codec.IsVideo() && !st.isAppleShare()) || st.decoder.hasDecodedFrame || st.decoder.jpeg != nil || st.decoder.videoBitmap != nil
}

func (r *Controller) closeMobileSoftKeyboard(c *ui.Context, st *remoteDesktopState) {
	if st == nil {
		return
	}
	wasOpen := st.softKB.keyboardOpen
	st.softKB.keyboardOpen = false
	st.unlockUI.fnKeysOpen = false
	st.softKB.kbFocusBind = false
	st.softKB.kbPendingFocus = false
	st.softKB.kbFocusedAt = time.Time{}
	r.syncRemoteDesktopNativeInteraction()
	if c != nil && wasOpen {
		r.host.BlurFocusedInputs(c)
	}
	if runtime.GOOS == "ios" && st.svc != nil && st.usesNativeVideoSurface() {
		_ = st.svc.SetKeyboardVisible(false)
	}
}

func (r *Controller) openMobileControlSheet(c *ui.Context, st *remoteDesktopState) {
	if st == nil {
		return
	}
	st.closeMenus()
	st.menusA.mobileSheetOpen = true
	r.closeMobileSoftKeyboard(c, st)
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

func (r *Controller) toggleMobileControlSheet(c *ui.Context, st *remoteDesktopState) {
	if st == nil {
		return
	}
	if !st.menusA.mobileSheetOpen {
		r.openMobileControlSheet(c, st)
		return
	}
	st.menusA.mobileSheetOpen = false
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

func (r *Controller) toggleMobileSoftKeyboard(c *ui.Context, st *remoteDesktopState) {
	if st == nil {
		return
	}
	kit.PlayTouchHapticSelection(c)
	if !st.softKB.keyboardOpen {
		st.softKB.keyboardOpen = true
		st.menusA.mobileSheetOpen = false
		st.menusA.mobileToolbarExpanded = false
		st.softKB.kbPendingFocus = true
		st.softKB.kbFocusBind = true
		st.softKB.kbFocusedAt = time.Time{}
		r.syncRemoteDesktopNativeInteraction()
	} else {
		r.closeMobileSoftKeyboard(c, st)
	}
	r.host.InvalidateAllWindows()
}

func (r *Controller) renderRDMobileEmbeddedStage(c *ui.Context, p kit.Palette, tx locales.Messages, paneW float32, closePanel func()) {
	st := r.remoteDesktopState()
	// Embedded split tabs always default to Desktop Mode with trackpad + zoom controls,
	// while still honoring an explicit manual switch to App Mode.
	if st.appLib.viewMode == "" {
		st.appLib.viewMode = rdViewModeDesktop
		st.appLib.appModeHome = false
		if !r.host.IsDesktopPlatform() {
			st.cursorClip.trackpadMode = true
		}
	}
	r.ensureRemoteDesktopDefaultViewMode(c)
	bindRemoteDesktopClipboardServices(st, c.Services())
	ch := remoteDesktopChrome(p)
	controlling := st.phase == remoteDesktopStreaming && st.leaseID != "" && st.hasVisualFrameReady()
	r.syncRemoteDesktopNativeInteraction()

	if st.appLib.miniMonitor.active {
		r.renderRDFloatingPiPStage(c, rdDesktopStageArgs{p: p, tx: tx, embedded: true, closePanel: closePanel}, ch, st)
		return
	}

	top, right, bottom, left := c.SafeArea()
	imeOpen := bottom >= kit.KeyboardIMEThreshold
	isAppMode := r.remoteDesktopIsAppMode(st)
	nativeIOSLift := runtime.GOOS == "ios" && st.surface != nil && st.usesNativeVideoSurface()
	viewW, viewH := r.host.ViewportSize(c)
	if paneW > 0 {
		viewW = paneW
	}
	appLibraryVisible := r.remoteDesktopShouldShowAppLibrary(st)
	if isAppMode && viewW > 0 && viewH > 0 {
		safeBottom := bottom
		if imeOpen {
			safeBottom = 0
		}
		headerH := float32(42)
		if appLibraryVisible {
			headerH = 0
		}
		homeBarH := float32(40) + max(float32(6), safeBottom)
		unobW := max(float32(200), viewW-left-right)
		unobH := max(float32(240), viewH-top-headerH-homeBarH)
		st.appStage.appStageW, st.appStage.appStageH = unobW, unobH
	}

	ui.Column(c.Key("rd-mobile-embedded-root")).Fill().Background(ch.stageBg).Gap(0).Children(func() {
		var targetAnchor ui.Element
		hasTargetAnchor := false
		if !appLibraryVisible {
			targetAnchor, hasTargetAnchor = r.renderRDMobileEmbeddedHeader(c, ch, st, tx, controlling)
		}

		bodyOpts := rdMobileStageBodyOpts{
			p: p, ch: ch, tx: tx,
			top: 0, right: right, bottom: bottom, left: left,
			controlling: controlling, isAppMode: isAppMode, imeOpen: imeOpen, nativeIOSLift: nativeIOSLift,
			closePanel: closePanel,
		}
		ui.Box(c.Key("rd-mobile-embedded-stage")).Grow(1).FillWidth().MinHeight(0).Clip().Children(func() {
			r.renderRDMobileStageCanvasAndKB(c, st, bodyOpts)
			if !st.menusA.mobileSheetOpen && !st.unlockUI.unlockModalOpen {
				r.renderRDLockScreenBanner(c, ch, tx, 12)
			}
			if appLibraryVisible {
				r.renderRDAppLibrary(c, p, ch, tx, true, closePanel)
			}
			if st.phase == remoteDesktopStreaming && st.hasVisualFrameReady() &&
				!st.softKB.keyboardOpen && !st.menusA.mobileSheetOpen &&
				!(isAppMode && st.appLib.appModeHome) && !st.appShot.appShotCropping && st.appShot.appShotBmp == nil {
				r.renderRDMobileFloatingThumbControls(c, st, bodyOpts)
			}
			if isAppMode && !st.appLib.appModeHome && !st.menusA.mobileSheetOpen && (st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady) {
				r.renderRDSnugScreenshotOverlays(c, rdSnugOverlayArgs{p: p, ch: ch, tx: tx, safeTop: 10, safeRight: right, safeBottom: bottom, safeLeft: left})
			}
			if isAppMode && !st.appLib.appModeHome && st.appStage.appNoticeTitle != "" &&
				!st.menusA.mobileSheetOpen && !st.unlockUI.unlockModalOpen && !st.appShot.appShotCropping {
				ui.Box(c.Key("rd-app-stage-notice-wrap")).Absolute().PassThrough().Top(10).Left(12).Right(12).Children(func() {
					r.renderSnugNoticeBanner(c, rdAppModeColors(p, c.Theme().Dark), tx, st)
				})
			}
			r.renderRDAppBusyOverlay(c, p, tx, st)
			r.renderRDHUDToast(c, ch, st)
		})

		r.renderMobileControlSheet(c, ch, tx)
		if hasTargetAnchor && st.menusA.targetMenuOpen {
			r.renderDesktopTargetPopover(c, ch, tx, targetAnchor)
		}
		r.renderRDUnlockModal(c, p, ch, tx)
	})
}

func (r *Controller) rdMobileEmbeddedStatusDot(ch rdChromePalette, st *remoteDesktopState, controlling bool) ui.Color {
	switch {
	case controlling:
		return ch.emerald
	case st.phase == remoteDesktopConnecting || (st.phase == remoteDesktopStreaming && !st.hasVisualFrameReady()):
		return ch.amber
	case st.phase == remoteDesktopStreaming:
		return ch.info
	case st.phase == remoteDesktopError || st.phase == remoteDesktopPermissionNeeded || st.phase == remoteDesktopRemoteDisabled:
		return ch.danger
	default:
		return ch.fgFaint
	}
}

func (r *Controller) renderRDMobileEmbeddedHeader(
	c *ui.Context,
	ch rdChromePalette,
	st *remoteDesktopState,
	tx locales.Messages,
	controlling bool,
) (ui.Element, bool) {
	var targetAnchor ui.Element
	hasTargetAnchor := false

	hostTitle := st.label
	if hostTitle == "" {
		hostTitle = tx.RemoteDesktopTitle()
	}
	dotCol := r.rdMobileEmbeddedStatusDot(ch, st, controlling)

	multiTarget := (st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady) && len(st.displays)+len(st.windows) > 1
	hostMaxW := float32(168)
	if multiTarget {
		hostMaxW = 104
	}

	ui.Row(c.Key("rd-mobile-embedded-bar")).FillWidth().Height(42).Shrink(0).
		Padding(0, 8).Gap(6).AlignItems(ui.Center).
		Background(ch.barBg).BorderWidth(0, 0, 0.5, 0).BorderColor(ch.pillBorder).Children(func() {
		infoBtn := ui.ButtonBase(c.Key("rd-info-btn")).
			Height(32).Padding(0, 10).Radius(16).Center().Shrink(1).MinWidth(0).
			Background(ch.pillBg).Border(0.5, ch.pillBorder).
			Label(tx.RemoteDesktopConnectionInfo()).AccessSelected(st.menusA.mobileSheetOpen)
		infoBtn.Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(7, 7).Radius(3.5).Background(dotCol).Shrink(0)
				ui.Text(c, hostTitle).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ch.fgPrimary).SingleLine().MaxWidth(hostMaxW).Ellipsis("…")
				kit.WSChevronDownIcon.StandardView(c, ch.fgMuted).Shrink(0)
			})
		})
		infoBtn.OnClick(func() {
			kit.PlayTouchHapticSelection(c)
			st.closeMenus()
			r.openMobileControlSheet(c, st)
		})

		if multiTarget {
			targetLbl := r.remoteDesktopActiveTargetLabel(tx)
			targetAnchor = ui.ButtonBase(c.Key("rd-target-btn")).
				Height(32).MaxWidth(106).Padding(0, 9).Radius(16).Center().Shrink(1).MinWidth(0).
				Background(ch.pillBg).Border(0.5, ch.pillBorder).
				Label(tx.RemoteDesktopSwitchTarget()).AccessSelected(st.menusA.targetMenuOpen)
			hasTargetAnchor = true
			targetAnchor.Children(func() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					kit.RDTargetIcon.StandardView(c, ch.fgMuted).Shrink(0)
					ui.Text(c, targetLbl).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
				})
			})
			targetAnchor.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				next := !st.menusA.targetMenuOpen
				st.closeMenus()
				st.menusA.targetMenuOpen = next
				r.host.InvalidateAllWindows()
			})
		}

		ui.Box(c).Grow(1).FillHeight().MinWidth(2)

		if st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady {
			r.renderRDMobileEmbeddedControlPill(c, ch, st, tx, controlling)

			scaleIcon := kit.RDScaleActualIcon
			scaleTip := tx.RemoteDesktopActualSize()
			if st.zoom > 1.01 {
				scaleIcon = kit.RDScaleFitIcon
				scaleTip = tx.RemoteDesktopFitWindow()
			}
			scaleBtn := ui.ButtonBase(c.Key("rd-mobile-scale")).Size(32, 32).Radius(16).Center().Shrink(0).
				Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(scaleTip).AccessSelected(st.zoom > 1.01)
			scaleBtn.Children(func() { scaleIcon.StandardView(c, ch.fgPrimary) })
			scaleBtn.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				r.remoteDesktopToggleScale()
			})
		}

		if st.phase == remoteDesktopStreaming && st.target.Kind == "display" {
			kbBtn := ui.ButtonBase(c.Key("rd-mobile-keyboard")).Size(32, 32).Radius(16).Center().Shrink(0).
				Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopKeyboard()).
				AccessSelected(st.softKB.keyboardOpen).Disabled(!controlling)
			kbFg := ch.fgPrimary
			if st.softKB.keyboardOpen {
				kbBtn.Background(ch.accent)
				kbFg = ui.Hex("#FFFFFF")
			} else if !controlling {
				kbFg = ch.fgFaint
			}
			kbBtn.Children(func() { kit.RDKeyboardIcon.StandardView(c, kbFg) })
			kbBtn.OnClick(func() { r.toggleMobileSoftKeyboard(c, st) })
		}

		moreBtn := ui.ButtonBase(c.Key("rd-mobile-more")).Size(32, 32).Radius(16).Center().Shrink(0).
			Background(ch.pillBg).Border(0.5, ch.pillBorder).
			Label(tx.RemoteDesktopMoreControls()).AccessSelected(st.menusA.mobileSheetOpen)
		moreBtn.Children(func() { kit.RDMoreIcon.StandardView(c, ch.fgPrimary) })
		moreBtn.OnClick(func() {
			kit.PlayTouchHapticSelection(c)
			r.toggleMobileControlSheet(c, st)
		})
	})
	return targetAnchor, hasTargetAnchor
}

func (r *Controller) renderRDMobileEmbeddedControlPill(
	c *ui.Context,
	ch rdChromePalette,
	st *remoteDesktopState,
	tx locales.Messages,
	controlling bool,
) {
	if st.target.Kind == "window" {
		ui.Box(c.Key("rd-mobile-viewonly")).Height(32).Padding(0, 9).Radius(16).Center().Shrink(0).
			Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
			kit.RDEyeIcon.StandardView(c, ch.fgMuted)
		})
		return
	}
	if controlling {
		relBtn := ui.ButtonBase(c.Key("remote-desktop-release")).
			Height(32).Padding(0, 10).Radius(16).Center().Shrink(0).
			Background(ch.emeraldBg).Border(0.5, ch.emeraldRim).Label(tx.RemoteDesktopRelease())
		relBtn.Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(ch.emerald).Shrink(0)
				ui.Text(c, tx.RemoteDesktopControlling()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ch.emerald).SingleLine()
			})
		})
		relBtn.OnClick(func() {
			kit.PlayTouchHapticLight(c)
			r.remoteDesktopReleaseControl()
		})
		return
	}
	if st.leaseID != "" {
		ui.Box(c.Key("rd-starting-pill")).Height(32).Padding(0, 9).Radius(16).Center().Shrink(0).
			Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(ch.amber).Shrink(0)
				ui.Text(c, tx.RemoteDesktopConnecting()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(ch.fgMuted).SingleLine()
			})
		})
		return
	}
	acqBtn := ui.ButtonBase(c.Key("remote-desktop-acquire")).
		Height(32).Padding(0, 10).Radius(16).Center().Shrink(0).
		Background(ch.accent).Label(tx.RemoteDesktopAcquire()).
		Disabled(st.busy || st.sessionID == "" || !st.hasVisualFrameReady())
	acqBtn.Children(func() {
		ui.Text(c, tx.RemoteDesktopAcquire()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ui.Hex("#FFFFFF")).SingleLine()
	})
	acqBtn.OnClick(func() {
		kit.PlayTouchHapticSelection(c)
		r.remoteDesktopAcquireControl()
	})
}
