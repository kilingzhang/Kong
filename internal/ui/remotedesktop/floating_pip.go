package remotedesktop

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

func rdFloatingPiPTargetSize(frameW, frameH int) (int, int) {
	const w = 400
	if frameW <= 0 || frameH <= 0 {
		return w, 250
	}
	h := w * frameH / frameW
	if h < 180 {
		h = 180
	}
	if h > 320 {
		h = 320
	}
	return w, h
}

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
	if st.connMeta.embeddedRPBlockID != "" {
		if r.host.IsDesktopPlatform() && !r.host.PhoneWorkspace() {
			r.popOutRemoteDesktopToWindow()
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
	st.appLib.miniMonitor.savedViewMode = savedMode
	st.appLib.miniMonitor.savedUserView = st.decoder.userViewOnly
	st.appLib.miniMonitor.savedAppModeHome = st.appLib.appModeHome
	st.appLib.miniMonitor.savedFPS = st.decoder.targetFPS
	st.appLib.miniMonitor.active = true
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
			st.appLib.miniMonitor.savedW, st.appLib.miniMonitor.savedH = dw.Size()
			st.appLib.miniMonitor.savedAlwaysOnTop = dw.IsAlwaysOnTop()
			dw.SetMinimumSize(280, 175)
			dw.SetAlwaysOnTop(true)
			dw.SetVisibleOnAllWorkspaces(true)
			w, h := rdFloatingPiPTargetSize(st.decoder.frameW, st.decoder.frameH)
			dw.SetSize(w, h)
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
		if dw := r.host.DedicatedWindow(); dw != nil && !dw.IsDestroyed() {
			dw.SetMinimumSize(680, 440)
			dw.SetAlwaysOnTop(saved.savedAlwaysOnTop)
			dw.SetVisibleOnAllWorkspaces(false)
			if saved.savedW > 0 && saved.savedH > 0 {
				dw.SetSize(saved.savedW, saved.savedH)
			}
		}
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

	root := ui.Box(c.Key("rd-floating-pip-root")).Fill().Background(ch.stageBg)
	hovered := root.Hovered()
	root.Children(func() {
		c.OnShortcut(ui.Cmd|ui.Shift, ui.KeyW, func() {
			r.DisconnectSession(st.connMeta.sessionKey, true)
		})
		if !controlling {
			c.OnShortcut(0, ui.KeyEscape, func() {
				r.exitRDFloatingPiP(st)
			})
		}

		// Borderless full-bleed canvas; double-click when read-only restores full window.
		r.renderDesktopMainStage(c, args.p, ch, tx, args.closePanel)

		if st.residency.reconnecting {
			r.renderRDReconnectingPill(c, ch, tx, st)
		}

		// Translucent floating micro-bar: compact and unobtrusive when idle, bright on hover.
		barAlpha := float32(0.58)
		if hovered {
			barAlpha = 0.90
		}
		hostName := strings.TrimSpace(st.label)
		if hostName == "" {
			hostName = tx.RemoteDesktopTitle()
		}
		dotCol := ch.info
		if controlling {
			dotCol = ch.emerald
		} else if st.residency.reconnecting {
			dotCol = ch.amber
		}

		ui.Box(c.Key("rd-pip-microbar-wrap")).Absolute().PassThrough().Top(8).Left(8).Right(8).
			AlignItems(ui.End).Children(func() {
			ui.Row(c.Key("rd-pip-microbar")).Height(26).Padding(0, 8).Gap(6).Radius(13).
				AlignItems(ui.Center).
				Background(ui.RGBA(17, 19, 27, barAlpha)).
				Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
				Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.32)).Children(func() {
				ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(dotCol).Shrink(0)
				ui.Text(c, hostName).FontSize(11).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine().MaxWidth(110).Ellipsis("…")
				ui.Text(c, tx.RemoteDesktopMiniMonitorBadge()).FontSize(10).TextColor(ui.Hex("#FFFFFF").Alpha(0.68)).SingleLine()
				if fps := st.decoder.measuredFPS; fps > 0 {
					ui.Text(c, fmt.Sprintf("· %dfps", fps)).FontSize(10).FontFeatures("tnum").TextColor(ui.Hex("#FFFFFF").Alpha(0.68)).SingleLine()
				}

				if st.target.Kind == "display" && st.phase == remoteDesktopStreaming {
					ctrlLbl := tx.RemoteDesktopPipTempControl()
					ctrlBg := ui.RGBA(255, 255, 255, 0.12)
					ctrlFg := ui.Hex("#FFFFFF").Alpha(0.88)
					if controlling {
						ctrlLbl = tx.RemoteDesktopPipViewOnly()
						ctrlBg = ch.emeraldBg
						ctrlFg = ch.emerald
					}
					ctrlBtn := ui.ButtonBase(c.Key("rd-pip-temp-control-btn")).Height(20).Padding(0, 7).Radius(10).
						Center().Background(ctrlBg).Label(ctrlLbl).Tooltip(ctrlLbl)
					ctrlBtn.Children(func() {
						ui.Text(c, ctrlLbl).FontSize(10.5).FontWeight(500).TextColor(ctrlFg).SingleLine()
					})
					ctrlBtn.OnClick(func() {
						r.toggleRDFloatingPiPTempControl(st)
					})
				}

				restoreBtn := ui.ButtonBase(c.Key("rd-mini-monitor-btn")).Height(20).Padding(0, 8).Radius(10).
					Center().Background(ch.accent).Label(tx.RemoteDesktopMiniMonitorExit()).Tooltip(tx.RemoteDesktopMiniMonitorExit())
				restoreBtn.Children(func() {
					ui.Text(c, tx.RemoteDesktopMiniMonitorExit()).FontSize(10.5).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
				})
				restoreBtn.OnClick(func() {
					r.exitRDFloatingPiP(st)
				})

				discBtn := ui.ButtonBase(c.Key("rd-pip-disconnect-btn")).Size(20, 20).Radius(10).Center().
					Label(tx.RemoteDesktopDisconnect()).Tooltip(tx.RemoteDesktopDisconnect())
				if discBtn.Hovered() {
					discBtn.Background(ch.dangerBg)
				}
				discBtn.Children(func() {
					fg := ui.Hex("#FFFFFF").Alpha(0.75)
					if discBtn.Hovered() {
						fg = ch.danger
					}
					kit.CloseIcon.StandardView(c, fg)
				})
				discBtn.OnClick(func() {
					r.DisconnectSession(st.connMeta.sessionKey, true)
				})
			})
		})
	})
}
