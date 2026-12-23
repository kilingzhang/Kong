package remotedesktop

import (
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// rdMiniControlsIntro is how long the controls stay up after the mini monitor
// opens, so that they are found before they hide.
const rdMiniControlsIntro = 2500 * time.Millisecond

// rdMiniCursorScale shrinks the local pointer drawn over the mini monitor.
const rdMiniCursorScale = 0.5

func (r *Controller) enterRDFloatingPiP(st *remoteDesktopState) {
	if r == nil || st == nil || !st.open || st.appLib.miniMonitor.active {
		return
	}
	st.setParked(rdParkNone)
	if st.avDisplay.virtualResizeTimer != nil {
		st.avDisplay.virtualResizeTimer.Stop()
		st.avDisplay.virtualResizeTimer = nil
	}
	st.avDisplay.virtualResizeGen++
	// If currently docked in Right Panel, pop out cleanly on desktop or detach on mobile.
	fromPanel := false
	if st.connMeta.embeddedRPBlockID != "" {
		if r.host.IsDesktopPlatform() && !r.host.PhoneWorkspace() {
			fromPanel = true
			r.moveToOwnWindow(st)
		} else {
			prevRP := st.connMeta.embeddedRPBlockID
			prevSurf := st.connMeta.embeddedSurfaceID
			st.connMeta.embeddedRPBlockID = ""
			st.connMeta.embeddedSurfaceID = ""
			if prevRP != "" && prevSurf != "" {
				r.detachEmbeddedRemoteDesktopTab(prevRP, prevSurf)
			}
		}
	}

	r.closeMobileSoftKeyboard(nil, st)
	remoteDesktopDismissAppScreenshot(st)

	savedMode := st.appLib.viewMode
	if savedMode == "" {
		savedMode = r.remoteDesktopDefaultViewMode(nil)
	}
	st.appLib.miniMonitor = rdMiniMonitorState{
		active:           true,
		fromPanel:        fromPanel,
		savedViewMode:    savedMode,
		savedUserView:    st.decoder.userViewOnly,
		savedAppModeHome: st.appLib.appModeHome,
		savedFPS:         st.decoder.targetFPS,
		introUntil:       time.Now().Add(rdMiniControlsIntro),
		controlsShown:    true,
	}
	st.decoder.userViewOnly = true
	st.decoder.targetFPS = rdPiPLimitFPS
	st.appLib.viewMode = rdViewModeDesktop
	st.viewportHUD.hudMode = ""
	st.closeMenus()
	st.appLib.appModeHome = false

	if st.leaseID != "" && st.client != nil && st.sessionID != "" {
		releaseRemoteKeys(st.client, st.sessionID, st.leaseID, st.softKB.modifiers, st.target.DisplayID)
		r.remoteDesktopReleaseControl()
	} else {
		st.localLeaseClear()
	}

	if r.host.IsDesktopPlatform() && !r.host.PhoneWorkspace() && r.isActiveSession(st) {
		if dw := r.host.DedicatedWindow(); dw != nil && !dw.IsDestroyed() {
			r.mini.enter(dw, st.decoder.frameW, st.decoder.frameH)
		}
	}

	// Zero-flash tier downgrade: push 24fps/4Mbps/0.75x over WebSocket without restarting capture.
	r.applySessionResidencyTier(st)
	r.syncRemoteDesktopNativeInteraction()
	r.host.MarkVisibleActiveSessionRead()
	r.host.InvalidateAllWindows()
}

func (r *Controller) exitRDFloatingPiPStateOnly(st *remoteDesktopState) {
	saved := st.appLib.miniMonitor
	st.appLib.miniMonitor = rdMiniMonitorState{}
	st.avDisplay.pipArmed = false
	st.decoder.userViewOnly = saved.savedUserView
	if saved.savedViewMode != "" {
		st.appLib.viewMode = saved.savedViewMode
	}
	if st.appLib.viewMode == rdViewModeApp {
		st.appLib.appModeHome = saved.savedAppModeHome
	}
	if saved.savedFPS > 0 {
		st.decoder.targetFPS = saved.savedFPS
	} else {
		st.decoder.targetFPS = remoteDesktopEffectiveMaxFPS(r.host.MaxFPS())
	}
	if r.host.IsDesktopPlatform() && !r.host.PhoneWorkspace() {
		r.host.SetDedicatedWindowControlsHidden(false)
		r.mini.exit()
	}
}

func (r *Controller) exitRDFloatingPiP(st *remoteDesktopState) {
	if r == nil || st == nil || !st.appLib.miniMonitor.active {
		return
	}
	st.setParked(rdParkNone)
	savedUserView := st.appLib.miniMonitor.savedUserView
	r.exitRDFloatingPiPStateOnly(st)
	r.applySessionResidencyTier(st)
	if !savedUserView && st.leaseID == "" && r.remoteDesktopCanAutoAcquire(st) && (st.stream != nil || st.isAppleShare()) {
		r.remoteDesktopAcquireControl()
	}
	if r.remoteDesktopIsAppMode(st) {
		r.remoteDesktopEnsureAppLibraryRefreshLoopSession(st)
	}
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

func (r *Controller) toggleRDFloatingPiPTempControl(st *remoteDesktopState) {
	if st == nil || !st.open || st.target.Kind != "display" {
		return
	}
	if st.leaseID != "" {
		st.decoder.userViewOnly = true
		r.remoteDesktopReleaseControl()
		return
	}
	st.decoder.userViewOnly = false
	r.remoteDesktopAcquireControl()
}

func (r *Controller) renderRDFloatingPiPStage(
	c *ui.Context,
	args rdDesktopStageArgs,
	ch rdChromePalette,
	st *remoteDesktopState,
) {
	tx := args.tx
	controlling := st.phase == remoteDesktopStreaming && st.leaseID != ""
	live := st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady
	r.mini.fit(st.decoder.frameW, st.decoder.frameH)

	root := ui.Box(c.Key("rd-floating-pip-root")).Fill().Background(ch.stageBg)
	hovered := root.Hovered()
	root.Children(func() {
		c.OnShortcut(ui.Cmd|ui.Shift, ui.KeyW, func() {
			r.DisconnectSession(st.connMeta.sessionKey, true)
		})
		if !controlling {
			c.OnShortcut(0, ui.KeyEscape, func() {
				r.exitRDMiniMonitor(st)
			})
		}

		if live {
			// Borderless full-bleed canvas; double-click when read-only restores full window.
			r.renderDesktopMainStage(c, args.p, ch, tx, args.closePanel)
		} else {
			r.renderRDMiniStatus(c, ch, tx, st)
		}

		// Over the picture the controls stay out of the way until the pointer
		// comes, except on touch screens, which have none. While controlling,
		// the pointer is the remote Mac's, so only the dot in the corner calls
		// them up.
		intro := st.appLib.miniMonitor.introUntil.Sub(c.Now())
		if intro > 0 {
			c.After(intro)
		}
		pointerOver := hovered || st.appLib.miniMonitor.pointerInside
		wanted := !live || st.residency.reconnecting || !r.host.IsDesktopPlatform() || intro > 0 || (pointerOver && !controlling)
		r.renderRDMiniControls(c, ch, tx, st, wanted, controlling)
	})
}

func (r *Controller) renderRDMiniControls(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, wanted, controlling bool) {
	// The macOS window buttons take the left of the top edge.
	left := float32(8)
	if runtime.GOOS == "darwin" && r.host.IsDesktopPlatform() {
		left = 76
	}
	ui.Box(c.Key("rd-pip-microbar-wrap")).Absolute().PassThrough().Top(8).Left(left).Right(8).
		AlignItems(ui.End).Children(func() {
		anchor := ui.Row(c.Key("rd-pip-controls")).MaxWidthPercent(100).MinWidth(0)
		show := wanted || anchor.Hovered()
		if show != st.appLib.miniMonitor.controlsShown {
			st.appLib.miniMonitor.controlsShown = show
			r.host.SetDedicatedWindowControlsHidden(!show)
		}
		target := float32(0)
		if show {
			target = 1
		}
		alpha := anchor.Animate("rd-pip-fade", target, 160*time.Millisecond)
		anchor.Children(func() {
			switch {
			case alpha > 0.01:
				r.renderRDMiniBar(c, ch, tx, st, controlling, alpha)
			case controlling:
				ui.Box(c.Key("rd-pip-controlling-dot")).Size(20, 20).Margin(4, 4, 0, 0).Radius(10).Center().
					Background(ui.RGBA(17, 19, 27, 0.62)).Label(tx.RemoteDesktopControlling()).Children(func() {
					ui.Box(c).Size(7, 7).Radius(3.5).Background(ch.emerald)
				})
			}
		})
	})
}

func (r *Controller) renderRDMiniBar(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, controlling bool, alpha float32) {
	hostName := strings.TrimSpace(st.label)
	if hostName == "" {
		hostName = tx.RemoteDesktopTitle()
	}
	dotCol := ch.info
	switch {
	case controlling:
		dotCol = ch.emerald
	case st.residency.reconnecting || st.phase == remoteDesktopConnecting:
		dotCol = ch.amber
	case st.phase != remoteDesktopStreaming && st.phase != remoteDesktopReady:
		dotCol = ch.danger
	}
	white := ui.Hex("#FFFFFF")

	ui.Row(c.Key("rd-pip-microbar")).Height(28).Padding(0, 4, 0, 10).Gap(4).Radius(14).MinWidth(0).
		AlignItems(ui.Center).Opacity(alpha).
		Background(ui.RGBA(17, 19, 27, 0.86)).
		Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
		Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.32)).Children(func() {
		dot := func() { ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(dotCol).Shrink(0) }
		if !controlling {
			dot()
		}
		ui.Text(c, hostName).Margin(0, 4, 0, 2).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(white).SingleLine().
			Shrink(1).MinWidth(0).MaxWidth(120).Ellipsis("…")

		if st.target.Kind == "display" && st.phase == remoteDesktopStreaming {
			label, bg, fg := tx.RemoteDesktopPipTempControl(), ui.RGBA(255, 255, 255, 0.12), white
			if controlling {
				label, bg, fg = tx.RemoteDesktopPipViewOnly(), ch.emeraldBg, ch.emerald
			}
			btn := ui.ButtonBase(c.Key("rd-pip-temp-control-btn")).Height(20).Padding(0, 8).Radius(10).
				Center().Shrink(0).Background(bg).Label(label).Tooltip(label)
			btn.Children(func() {
				ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
			})
			btn.OnClick(func() { r.toggleRDFloatingPiPTempControl(st) })
		}

		iconBtn := func(key, label string, icon kit.IconRef, hoverBg, hoverFg ui.Color, onClick func()) {
			btn := ui.ButtonBase(c.Key(key)).Size(22, 22).Radius(11).Center().Shrink(0).Label(label).Tooltip(label)
			fg := white.Alpha(0.82)
			if btn.Hovered() {
				btn.Background(hoverBg)
				fg = hoverFg
			}
			btn.Children(func() { icon.StandardView(c, fg) })
			btn.OnClick(onClick)
		}
		iconBtn("rd-mini-monitor-btn", tx.RemoteDesktopMiniMonitorExit(), kit.RDFullScreenIcon,
			ui.RGBA(255, 255, 255, 0.16), white, func() { r.exitRDMiniMonitor(st) })
		iconBtn("rd-pip-disconnect-btn", tx.RemoteDesktopDisconnect(), kit.CloseIcon,
			ch.dangerBg, ch.danger, func() { r.DisconnectSession(st.connMeta.sessionKey, true) })
		// While controlling, the bar opens from the dot in the corner: the dot
		// stays under the pointer, so a click there does not disconnect.
		if controlling {
			ui.Box(c.Key("rd-pip-microbar-dot")).Size(20, 20).Center().Shrink(0).Children(dot)
		}
	})
}

// renderRDMiniStatus stands in for the picture while there is none. The full
// window's cards and forms do not fit here, so what needs typing sends the user
// back to the full window.
func (r *Controller) renderRDMiniStatus(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	var message string
	var retry func()
	busy := false
	switch st.phase {
	case remoteDesktopConnecting:
		busy = true
		switch {
		case st.residency.reconnecting:
			message = tx.RemoteDesktopReconnectingAttempt(strconv.Itoa(max(1, st.residency.reconnectAttempt)))
			retry = func() { r.TriggerImmediateReconnect(st.connMeta.sessionKey) }
		case st.client != nil:
			message = tx.RemoteDesktopStageStarting()
		default:
			message = tx.RemoteDesktopStageConnecting()
		}
	case remoteDesktopNotYours:
		message, retry = tx.DevicesNotYoursFmt(kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), st.label)), r.remoteDesktopRetryConnect
	case remoteDesktopAppleShareAuth:
		message = tx.RemoteDesktopAppleShareAuthTitle()
	case remoteDesktopUnsupported:
		message = tx.RemoteDesktopUnsupported()
	case remoteDesktopNeedsEncryption:
		message = tx.RemoteDesktopNeedsEncryptionTitle()
	case remoteDesktopPermissionNeeded, remoteDesktopNeedsRestart:
		message, retry = tx.RemoteDesktopPermissionTitle(), r.remoteDesktopRetryConnect
	case remoteDesktopRemoteDisabled:
		message, retry = tx.RemoteDesktopRemoteDisabledTitle(), r.remoteDesktopRetryConnect
	case remoteDesktopError:
		message, retry = r.remoteDesktopDetailText(tx), r.remoteDesktopRetryConnect
		if message == "" {
			message = st.errText
		}
	}

	ui.Column(c.Key("rd-mini-status")).Fill().Padding(40, 16, 12, 16).Gap(10).
		Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		if busy {
			kit.RenderPixelOrbitSpinner(c, 20, true, kit.Colors(true), r.host.MotionDisabled(c))
		}
		ui.Text(c, message).FontSize(kit.FontLabel).LineHeight(1.45).TextColor(ch.fgPrimary).TextAlign(ui.Center).MaxLines(3)
		ui.Row(c).Gap(8).Children(func() {
			button := func(key, label string, bg ui.Color, onClick func()) {
				btn := ui.ButtonBase(c.Key(key)).Height(26).Padding(0, 12).Radius(13).Center().
					Background(bg).Label(label)
				btn.Children(func() {
					ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ui.Hex("#FFFFFF")).SingleLine()
				})
				btn.OnClick(onClick)
			}
			if retry != nil {
				button("rd-mini-retry", tx.RemoteDesktopRetry(), ch.accent, retry)
			}
			if !busy {
				bg := ch.accent
				if retry != nil {
					bg = ui.RGBA(255, 255, 255, 0.12)
				}
				button("rd-mini-restore", tx.RemoteDesktopMiniMonitorExit(), bg, func() { r.exitRDMiniMonitor(st) })
			}
		})
	})
}
