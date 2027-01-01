package remotedesktop

import (
	"cmp"
	"runtime"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

	r.closeMobileSoftKeyboard(st)
	remoteDesktopDismissAppScreenshot(st)

	savedMode := st.appLib.viewMode
	if savedMode == "" {
		savedMode = r.remoteDesktopDefaultViewModeFor(st, r.host.PhoneWorkspace())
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

// renderRDFloatingPiPStage is the mini monitor: the picture to its edges, and
// over it a small bar that comes with the pointer.
func (r *Controller) renderRDFloatingPiPStage(a rdDesktopStageArgs, ch rdChromePalette) {
	c, st, mini := ui.Current(), a.st, &a.st.appLib.miniMonitor
	controlling := live.Of(func() bool { return st.phase == remoteDesktopStreaming && st.leaseID != "" })
	shows := live.Of(func() bool { return st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady })
	// intro is how much longer the bar stays up after the monitor has opened.
	intro := func() time.Duration { return mini.introUntil.Sub(c.Now()) }
	live.Sync(func() {
		r.mini.fit(st.decoder.frameW, st.decoder.frameH)
		if d := intro(); d > 0 {
			live.Again(d)
		}
	})
	root := ui.Box().Key("rd-floating-pip-root").Style(rdFill(), s.Background(ch.stageBg))
	over := kit.Over(root)
	root.Children(func() {
		ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyW, func() { r.DisconnectSession(st.connMeta.sessionKey, true) })
		ui.Show(func() bool { return !controlling() }, func() { ui.Shortcut(0, ui.KeyEscape, func() { r.exitRDMiniMonitor(st) }) })
		ui.Show(shows, func() { r.renderDesktopMainStage(a.p, ch, a.tx, st, kit.IsPhoneWorkspace(), a.closePanel) }, func() { r.renderRDMiniStatus(ch, a.tx, st) })

		// Over the picture the controls stay out of the way until the pointer
		// comes, except on touch screens, which have none. While controlling,
		// the pointer is the remote Mac's, so only the dot in the corner calls
		// them up.
		r.renderRDMiniControls(ch, a.tx, st, live.Of(func() bool {
			pointer := (over() || mini.pointerInside) && !controlling()
			return pointer || !shows() || st.residency.reconnecting || !r.host.IsDesktopPlatform() || intro() > 0
		}), controlling)
	})
}

func (r *Controller) renderRDMiniControls(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, wanted, controlling func() bool) {
	// The macOS window buttons take the left of the top edge.
	left := float32(8)
	if runtime.GOOS == "darwin" && r.host.IsDesktopPlatform() {
		left = 76
	}
	ui.Box().Key("rd-pip-microbar-wrap").PassThrough(true).Style(s.Position(s.Absolute), s.Top(8), s.Left(left), s.Right(8), s.Align(s.End)).Children(func() {
		bar := ui.Row().Key("rd-pip-controls").Style(s.MaxWidth(s.Fill), s.MinWidth(0))
		over := kit.Over(bar)
		show := func() bool { return wanted() || over() }
		ui.Watch(show, func(now, _ bool) {
			if mini := &st.appLib.miniMonitor; mini.controlsShown != now {
				mini.controlsShown = now
				r.host.SetDedicatedWindowControlsHidden(!now)
			}
		})
		alpha := kit.Moving(func() float32 { return kit.BoolToFloat(show()) }, ui.Animation{Duration: 160 * time.Millisecond, Ease: ui.EaseOut}, kit.MotionContextDisabled())
		bar.Children(func() {
			ui.Show(func() bool { return alpha.Get() > .01 }, func() { r.renderRDMiniBar(ch, tx, st, controlling, alpha.Get) }, func() {
				ui.Show(controlling, func() {
					ui.Box().Key("rd-pip-controlling-dot").Label(tx.RemoteDesktopControlling()).Style(rdSize(20, 20), s.Margin(4, 4, 0, 0), s.Radius(10), rdCenter(), s.Background(s.RGBA(17, 19, 27, .62))).
						Children(func() { kit.RenderStatusDot(7, ch.emerald) })
				})
			})
		})
	})
}

func (r *Controller) renderRDMiniBar(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, controlling func() bool, alpha func() float32) {
	dot := func() {
		kit.RenderStatusDot(6, live.Of(func() s.Color {
			switch {
			case controlling():
				return ch.emerald
			case st.residency.reconnecting || st.phase == remoteDesktopConnecting:
				return ch.amber
			case st.phase != remoteDesktopStreaming && st.phase != remoteDesktopReady:
				return ch.danger
			}
			return ch.info
		}))
	}
	ui.Row().Key("rd-pip-microbar").Style(s.Height(28), s.Padding(0, 4, 0, 10), s.Gap(4), s.Radius(14), s.MinWidth(0), s.Opacity(alpha),
		s.Background(s.RGBA(17, 19, 27, .86)), rdRim(rdWhite.Alpha(.16)), s.Shadow(s.BoxShadow{Y: 4, Blur: 14, Color: s.RGBA(0, 0, 0, .32)})).Children(func() {
		ui.Show(func() bool { return !controlling() }, dot)
		ui.Text(live.Of(func() string { return cmp.Or(strings.TrimSpace(st.label), tx.RemoteDesktopTitle()) })).
			Style(s.Margin(0, 4, 0, 2), rdWords(kit.FontCaption, kit.WeightStrong, rdWhite), s.Shrink(1), s.MinWidth(0), s.MaxWidth(120), s.Ellipsis("…"))
		live.Show(func() bool { return st.target.Kind == "display" && st.phase == remoteDesktopStreaming }, func() {
			label := func() string {
				if controlling() {
					return tx.RemoteDesktopPipViewOnly()
				}
				return tx.RemoteDesktopPipTempControl()
			}
			ui.ButtonBase().Key("rd-pip-temp-control-btn").Label(label).Tooltip(label).Style(s.Height(20), s.Padding(0, 8), s.Radius(10), rdCenter(), s.NoShrink(true),
				s.Background(rdWhite.Alpha(.12)), rdInk(kit.FontCaption, kit.WeightStrong, rdWhite), s.When(controlling, s.Background(ch.emeraldBg), s.TextColor(ch.emerald))).
				OnClick(func() { r.toggleRDFloatingPiPTempControl(st) }).Children(func() { rdLabel(label) })
		})
		button := func(key, label string, icon kit.IconRef, ground, col s.Color, press func()) {
			ui.ButtonBase().Key(key).Label(label).Tooltip(label).Style(rdSize(22, 22), s.Radius(11), rdCenter(), s.NoShrink(true), s.TextColor(rdWhite.Alpha(.82)),
				kit.Hovered(s.Background(ground), s.TextColor(col))).OnClick(press).Children(func() { icon.StandardView(s.Color{}) })
		}
		button("rd-mini-monitor-btn", tx.RemoteDesktopMiniMonitorExit(), kit.RDFullScreenIcon, rdWhite.Alpha(.16), rdWhite, func() { r.exitRDMiniMonitor(st) })
		button("rd-pip-disconnect-btn", tx.RemoteDesktopDisconnect(), kit.CloseIcon, ch.dangerBg, ch.danger, func() { r.DisconnectSession(st.connMeta.sessionKey, true) })
		// While controlling, the bar opens from the dot in the corner: the dot
		// stays under the pointer, so a click there does not disconnect.
		ui.Show(controlling, func() {
			ui.Box().Key("rd-pip-microbar-dot").Style(rdSize(20, 20), rdCenter(), s.NoShrink(true)).Children(dot)
		})
	})
}

// rdMiniSays is what the mini monitor says while there is no picture.
type rdMiniSays struct {
	text        string
	busy, retry bool
}

func (r *Controller) miniSays(tx locales.Messages, st *remoteDesktopState) rdMiniSays {
	switch st.phase {
	case remoteDesktopConnecting:
		switch {
		case st.residency.reconnecting:
			return rdMiniSays{text: tx.RemoteDesktopReconnectingAttempt(strconv.Itoa(max(1, st.residency.reconnectAttempt))), busy: true, retry: true}
		case st.client != nil:
			return rdMiniSays{text: tx.RemoteDesktopStageStarting(), busy: true}
		}
		return rdMiniSays{text: tx.RemoteDesktopStageConnecting(), busy: true}
	case remoteDesktopNotYours:
		return rdMiniSays{text: tx.DevicesNotYoursFmt(kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), st.label)), retry: true}
	case remoteDesktopAppleShareAuth:
		return rdMiniSays{text: tx.RemoteDesktopAppleShareAuthTitle()}
	case remoteDesktopUnsupported:
		return rdMiniSays{text: tx.RemoteDesktopUnsupported()}
	case remoteDesktopNeedsEncryption:
		return rdMiniSays{text: tx.RemoteDesktopNeedsEncryptionTitle()}
	case remoteDesktopPermissionNeeded, remoteDesktopNeedsRestart:
		return rdMiniSays{text: tx.RemoteDesktopPermissionTitle(), retry: true}
	case remoteDesktopRemoteDisabled:
		return rdMiniSays{text: tx.RemoteDesktopRemoteDisabledTitle(), retry: true}
	case remoteDesktopError:
		return rdMiniSays{text: cmp.Or(st.detailText(tx), st.errText), retry: true}
	}
	return rdMiniSays{}
}

// renderRDMiniStatus stands in for the picture while there is none. The full
// window's cards and forms do not fit here, so what needs typing sends the user
// back to the full window.
func (r *Controller) renderRDMiniStatus(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	button := func(key, label string, ground s.Color, press func()) {
		ui.ButtonBase().Key(key).Label(label).Style(s.Height(26), s.Padding(0, 12), s.Radius(13), rdCenter(), s.Background(ground), rdInk(kit.FontLabel, kit.WeightStrong, rdWhite)).
			OnClick(press).Children(func() { rdLabel(label) })
	}
	live.From(func() rdMiniSays { return r.miniSays(tx, st) }, func(now rdMiniSays) {
		ui.Column().Key("rd-mini-status").Style(rdFill(), s.Padding(40, 16, 12, 16), s.Gap(10), rdCenter()).Children(func() {
			if now.busy {
				kit.RenderPixelOrbitSpinner(20, true, kit.Colors(true), kit.MotionContextDisabled())
			}
			ui.Text(now.text).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.45), s.TextColor(ch.fgPrimary), s.TextAlign(s.Center), s.MaxLines(3))
			ui.Row().Style(s.Gap(8)).Children(func() {
				restore := ch.accent
				if now.retry {
					restore = rdWhite.Alpha(.12)
					button("rd-mini-retry", tx.RemoteDesktopRetry(), ch.accent, func() {
						if st.phase == remoteDesktopConnecting {
							r.TriggerImmediateReconnect(st.connMeta.sessionKey)
						} else {
							r.remoteDesktopRetryConnect()
						}
					})
				}
				if !now.busy {
					button("rd-mini-restore", tx.RemoteDesktopMiniMonitorExit(), restore, func() { r.exitRDMiniMonitor(st) })
				}
			})
		})
	})
}
