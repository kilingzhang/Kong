package remotedesktop

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type rdDesktopStageArgs struct {
	p            kit.Palette
	tx           locales.Messages
	nativeWindow bool
	embedded     bool
	paneW        float32
	closePanel   func()
	popOut       func()
}

func (r *Controller) renderRDDesktopInfoAndTarget(
	c *ui.Context,
	ch rdChromePalette,
	st *remoteDesktopState,
	tx locales.Messages,
	compact bool,
	controlling bool,
) (infoAnchor ui.Element, hasInfo bool, targetAnchor ui.Element, hasTarget bool) {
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
	hasInfo = true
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
			kit.WSChevronDownIcon.StandardView(c, ch.fgMuted).Shrink(0)
		})
	})
	infoAnchor.OnClick(func() {
		next := !st.menusA.infoMenuOpen
		st.closeMenus()
		st.menusA.infoMenuOpen = next
		r.host.InvalidateAllWindows()
	})

	if (st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady) && (len(st.displays) > 0 || len(st.windows) > 0) {
		targetLbl := r.remoteDesktopActiveTargetLabel(tx)
		targetMaxW := float32(210)
		if compact {
			targetMaxW = 116
		}
		targetAnchor = ui.ButtonBase(c.Key("rd-target-btn")).
			Height(26).MaxWidth(targetMaxW).Padding(0, 9).Radius(13).Center().Shrink(1).MinWidth(0).
			Background(ch.pillBg).Border(0.5, ch.pillBorder).
			Label(tx.RemoteDesktopSwitchTarget()).Tooltip(tx.RemoteDesktopSwitchTarget()).
			AccessSelected(st.menusA.targetMenuOpen)
		hasTarget = true
		if st.menusA.targetMenuOpen || targetAnchor.Hovered() {
			targetAnchor.Background(ch.pillHover)
		}
		targetAnchor.Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				kit.RDTargetIcon.StandardView(c, ch.fgMuted).Shrink(0)
				ui.Text(c, targetLbl).FontSize(11.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
				kit.WSChevronDownIcon.StandardView(c, ch.fgMuted).Shrink(0)
			})
		})
		targetAnchor.OnClick(func() {
			next := !st.menusA.targetMenuOpen
			st.closeMenus()
			st.menusA.targetMenuOpen = next
			r.host.InvalidateAllWindows()
		})
	}
	return infoAnchor, hasInfo, targetAnchor, hasTarget
}

func (r *Controller) renderRDDesktopStreamActions(
	c *ui.Context,
	ch rdChromePalette,
	st *remoteDesktopState,
	tx locales.Messages,
	controlling bool,
) (clipAnchor ui.Element, hasClip bool, cmdAnchor ui.Element, hasCmd bool) {
	if st.target.Kind == "window" {
		ui.Box(c).Height(26).Padding(0, 10).Radius(13).Center().Shrink(0).
			Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				kit.RDEyeIcon.StandardView(c, ch.fgMuted)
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
		relBtn.OnClick(func() { r.remoteDesktopReleaseControl() })
	} else {
		acqBtn := ui.ButtonBase(c.Key("remote-desktop-acquire")).
			Height(26).Padding(0, 11).Radius(13).Center().Shrink(0).
			Background(ch.accent).Label(tx.RemoteDesktopAcquire()).Tooltip(tx.RemoteDesktopAcquire()).
			Disabled(st.busy || st.sessionID == "")
		acqBtn.Children(func() {
			ui.Text(c, tx.RemoteDesktopAcquire()).FontSize(11.5).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
		})
		acqBtn.OnClick(func() { r.remoteDesktopAcquireControl() })
	}

	if !r.host.IsToolbarItemHidden("scale") {
		if st.zoom > 1.01 {
			pct := strconv.Itoa(int(st.zoom*100 + 0.5))
			ui.Row(c).Height(26).Radius(13).Background(ch.pillBg).Border(0.5, ch.pillBorder).
				AlignItems(ui.Center).Shrink(0).Clip().Children(func() {
				zOut := ui.ButtonBase(c.Key("rd-zoom-out")).Size(24, 26).Center().Label(tx.RemoteDesktopZoomOut()).Tooltip(tx.RemoteDesktopZoomOut())
				if zOut.Hovered() {
					zOut.Background(ch.pillHover)
				}
				zOut.Children(func() { kit.RDZoomOutIcon.StandardView(c, ch.fgPrimary) })
				zOut.OnClick(func() { r.remoteDesktopStepZoom(-0.25) })

				zReset := ui.ButtonBase(c.Key("remote-desktop-reset-zoom")).Height(26).Padding(0, 7).Center().
					Label(tx.RemoteDesktopResetZoom(pct)).Tooltip(tx.RemoteDesktopFitWindow())
				if zReset.Hovered() {
					zReset.Background(ch.pillHover)
				}
				zReset.Children(func() {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						kit.RDScaleFitIcon.StandardView(c, ch.fgMuted)
						ui.Text(c, pct+"%").FontSize(11).FontWeight(600).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
					})
				})
				zReset.OnClick(func() { r.remoteDesktopToggleScale() })

				zIn := ui.ButtonBase(c.Key("rd-zoom-in")).Size(24, 26).Center().Label(tx.RemoteDesktopZoomIn()).Tooltip(tx.RemoteDesktopZoomIn()).Disabled(st.zoom >= 3.99)
				if zIn.Hovered() {
					zIn.Background(ch.pillHover)
				}
				zIn.Children(func() { kit.RDZoomInIcon.StandardView(c, ch.fgPrimary) })
				zIn.OnClick(func() { r.remoteDesktopStepZoom(0.25) })
			})
		} else {
			r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-scale-btn", ch: ch, icon: kit.RDScaleActualIcon, tip: tx.RemoteDesktopActualSize(), onClick: func() {
				r.remoteDesktopToggleScale()
			}})
		}
	}

	if !r.host.IsToolbarItemHidden("zoom_mode") {
		r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-zoom-mode-btn", ch: ch, icon: kit.RDZoomInIcon, tip: tx.RemoteDesktopZoomMode(), active: st.viewportHUD.zoomMode, onClick: func() {
			st.viewportHUD.zoomMode = !st.viewportHUD.zoomMode
			r.syncRemoteDesktopNativeInteraction()
			r.host.InvalidateAllWindows()
		}})
	}

	if !r.host.IsToolbarItemHidden("pointer_lock") && (runtime.GOOS == "darwin" || runtime.GOOS == "windows") && controlling && st.target.Kind == "display" {
		r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-pointer-lock-btn", ch: ch, icon: kit.RDPointerLockIcon, tip: tx.RemoteDesktopPointerLock(), active: st.viewportHUD.pointerLockDesired, onClick: func() {
			st.viewportHUD.pointerLockDesired = !st.viewportHUD.pointerLockDesired
			if st.viewportHUD.pointerLockDesired {
				st.viewportHUD.zoomMode = false
			}
			r.syncRemoteDesktopNativeInteraction()
			r.host.InvalidateAllWindows()
		}})
	}

	if !r.host.IsToolbarItemHidden("audio") && st.target.Kind == "display" {
		auIcon := kit.RDAudioOffIcon
		auTip := tx.RemoteDesktopAudioOff()
		if st.avDisplay.audioEnabled {
			auIcon = kit.RDAudioOnIcon
			auTip = tx.RemoteDesktopAudioOn()
		}
		r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-audio-btn", ch: ch, icon: auIcon, tip: auTip, active: st.avDisplay.audioEnabled, onClick: func() {
			r.remoteDesktopToggleAudio()
		}})
	}

	if !r.host.IsToolbarItemHidden("clipboard") {
		clipAnchor = r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-clip-btn", ch: ch, icon: kit.RDClipboardIcon, tip: tx.RemoteDesktopClipboard(), active: st.menusA.clipMenuOpen, onClick: func() {
			next := !st.menusA.clipMenuOpen
			st.closeMenus()
			st.menusA.clipMenuOpen = next
			r.host.InvalidateAllWindows()
		}})
		hasClip = true
	}

	if !r.host.IsToolbarItemHidden("commands") {
		cmdAnchor = r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-cmd-btn", ch: ch, icon: kit.RDCommandIcon, tip: tx.RemoteDesktopCommands(), active: st.menusA.cmdMenuOpen, onClick: func() {
			next := !st.menusA.cmdMenuOpen
			st.closeMenus()
			st.menusA.cmdMenuOpen = next
			r.host.InvalidateAllWindows()
		}})
		hasCmd = true
	}

	if !r.host.IsToolbarItemHidden("debug") {
		r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-debug-hud-btn", ch: ch, icon: kit.RDGaugeIcon, tip: tx.RemoteDesktopDebugPanel(), active: st.unlockUI.showDebugHUD, onClick: func() {
			st.unlockUI.showDebugHUD = !st.unlockUI.showDebugHUD
			if st.unlockUI.showDebugHUD && st.stream != nil {
				s := st.stream
				go func() { _ = s.Ping(time.Now().UnixMicro()) }()
			}
			r.host.InvalidateAllWindows()
		}})
	}
	return clipAnchor, hasClip, cmdAnchor, hasCmd
}

func (r *Controller) renderRDDesktopWindowButtons(c *ui.Context, args rdDesktopStageArgs, ch rdChromePalette) {
	tx := args.tx
	if args.nativeWindow {
		if r.host.WorkspaceAnchorBlockID() != "" {
			r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-dock-sidebar-btn", ch: ch, icon: kit.WSChangesPanelIcon, tip: tx.RemoteDesktopDockInSidebar(), onClick: func() {
				r.dockRemoteDesktopToRightPanel()
			}})
		}
		fsIcon := kit.RDFullScreenIcon
		fsTip := tx.RemoteDesktopFullScreen()
		if r.host.IsDedicatedFullScreen() {
			fsIcon = kit.RDExitFullIcon
			fsTip = tx.RemoteDesktopExitFullScreen()
		}
		r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-fullscreen-btn", ch: ch, icon: fsIcon, tip: fsTip, onClick: func() {
			r.host.ToggleDedicatedFullScreen()
		}})
		return
	}
	if args.embedded {
		if args.popOut != nil {
			r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-popout-btn", ch: ch, icon: kit.ExternalOpenIcon, tip: tx.RemoteDesktopPopOutWindow(), onClick: args.popOut})
		}
		return
	}
	r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "remote-desktop-close", ch: ch, icon: kit.CloseIcon, tip: tx.RemoteDesktopClose(), dangerHover: true, onClick: args.closePanel})
}
