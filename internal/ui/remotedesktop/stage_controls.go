package remotedesktop

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"runtime"
	"strconv"
	"strings"
	"sync"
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

// rdToolbarFit is how much of itself the toolbar can afford to show.
type rdToolbarFit struct{ compact, tight, nameless bool }

func (r *Controller) renderRDDesktopInfoAndTarget(
	c *ui.Context,
	ch rdChromePalette,
	st *remoteDesktopState,
	tx locales.Messages,
	fit rdToolbarFit,
	controlling bool,
) (infoAnchor ui.Element, hasInfo bool, targetAnchor ui.Element, hasTarget bool) {
	dotColor := ch.fgFaint
	switch {
	case controlling:
		dotColor = ch.emerald
	case st.phase == remoteDesktopStreaming && !st.hasVisualFrameReady():
		dotColor = ch.amber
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
	if fit.compact {
		hostMaxW = 104
	}
	if fit.nameless {
		infoAnchor.Shrink(0)
	}
	infoAnchor.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			kit.RenderStatusDot(c, 7, dotColor)
			if !fit.nameless {
				ui.Text(c, hostTitle).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(ch.fgPrimary).SingleLine().MaxWidth(hostMaxW).Ellipsis("…")
			}
			if !fit.compact && st.phase == remoteDesktopStreaming {
				fps := st.decoder.measuredFPS
				if fps <= 0 && (st.decoder.hasDecodedFrame || (st.stream == nil && !st.isAppleShare())) {
					fps = st.decoder.streamFPS
				}
				codecTag := strings.ToUpper(string(st.codec))
				if codecTag == "" && st.isAppleShare() {
					codecTag = "RFB"
				}
				shortMeta := ""
				if codecTag != "" && fps > 0 {
					shortMeta = fmt.Sprintf("%s %dfps", codecTag, fps)
				} else if codecTag != "" {
					shortMeta = codecTag
				} else if fps > 0 {
					shortMeta = fmt.Sprintf("%dfps", fps)
				}
				if shortMeta != "" {
					ui.Text(c, "· "+shortMeta).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
				}
			} else if !fit.compact && st.phase == remoteDesktopConnecting {
				ui.Text(c, "· "+tx.RemoteDesktopConnecting()).FontSize(kit.FontCaption).TextColor(ch.amber).SingleLine().MaxWidth(150).Ellipsis("…")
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
		targetMaxW, targetShrink, tip := float32(210), float32(1), tx.RemoteDesktopSwitchTarget()
		if fit.compact {
			targetMaxW = 116
		}
		if fit.tight {
			targetShrink, tip = 0, tip+" · "+targetLbl
		}
		targetAnchor = ui.ButtonBase(c.Key("rd-target-btn")).
			Height(26).MaxWidth(targetMaxW).Padding(0, 9).Radius(13).Center().Shrink(targetShrink).MinWidth(0).
			Background(ch.pillBg).Border(0.5, ch.pillBorder).
			Label(tx.RemoteDesktopSwitchTarget()).Tooltip(tip).
			AccessSelected(st.menusA.targetMenuOpen)
		hasTarget = true
		if st.menusA.targetMenuOpen || targetAnchor.Hovered() {
			targetAnchor.Background(ch.pillHover)
		}
		targetAnchor.Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				kit.RDTargetIcon.StandardView(c, ch.fgMuted).Shrink(0)
				if !fit.tight {
					ui.Text(c, targetLbl).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
				}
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
	tight bool,
	controlling bool,
) (clipAnchor ui.Element, hasClip bool, cmdAnchor ui.Element, hasCmd bool) {
	if st.target.Kind == "window" {
		ui.Box(c).Height(26).Padding(0, 10).Radius(13).Center().Shrink(0).
			Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				kit.RDEyeIcon.StandardView(c, ch.fgMuted)
				ui.Text(c, tx.RemoteDesktopViewOnly()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgMuted).SingleLine()
			})
		})
	} else if controlling {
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
				kit.RenderStatusDot(c, 6, fg)
				ui.Text(c, lbl).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
			})
		})
		relBtn.OnClick(func() { r.remoteDesktopReleaseControl() })
	} else if st.leaseID != "" {
		ui.Box(c.Key("rd-starting-pill")).Height(26).Padding(0, 10).Radius(13).Center().Shrink(0).
			Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				kit.RenderStatusDot(c, 6, ch.amber)
				ui.Text(c, tx.RemoteDesktopConnecting()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgMuted).SingleLine()
			})
		})
	} else {
		acqBtn := ui.ButtonBase(c.Key("remote-desktop-acquire")).
			Height(26).Padding(0, 11).Radius(13).Center().Shrink(0).
			Background(ch.accent).Label(tx.RemoteDesktopAcquire()).Tooltip(tx.RemoteDesktopAcquire()).
			Disabled(st.busy || st.sessionID == "")
		acqBtn.Children(func() {
			ui.Text(c, tx.RemoteDesktopAcquire()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ui.Hex("#FFFFFF")).SingleLine()
		})
		acqBtn.OnClick(func() { r.remoteDesktopAcquireControl() })
	}

	if !r.host.IsToolbarItemHidden("scale") {
		if st.zoom > 1.01 {
			pct := strconv.Itoa(int(st.zoom*100 + 0.5))
			ui.Row(c).Height(26).Radius(13).Background(ch.pillBg).Border(0.5, ch.pillBorder).
				AlignItems(ui.Center).Shrink(0).Clip().Children(func() {
				if !tight {
					zOut := ui.ButtonBase(c.Key("rd-zoom-out")).Size(24, 26).Center().Label(tx.RemoteDesktopZoomOut()).Tooltip(tx.RemoteDesktopZoomOut())
					if zOut.Hovered() {
						zOut.Background(ch.pillHover)
					}
					zOut.Children(func() { kit.RDZoomOutIcon.StandardView(c, ch.fgPrimary) })
					zOut.OnClick(func() { r.remoteDesktopStepZoom(-0.25) })
				}

				zReset := ui.ButtonBase(c.Key("remote-desktop-reset-zoom")).Height(26).Padding(0, 7).Center().
					Label(tx.RemoteDesktopResetZoom(pct)).Tooltip(tx.RemoteDesktopFitWindow())
				if zReset.Hovered() {
					zReset.Background(ch.pillHover)
				}
				zReset.Children(func() {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						kit.RDScaleFitIcon.StandardView(c, ch.fgMuted)
						ui.Text(c, pct+"%").FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
					})
				})
				zReset.OnClick(func() { r.remoteDesktopToggleScale() })

				if !tight {
					zIn := ui.ButtonBase(c.Key("rd-zoom-in")).Size(24, 26).Center().Label(tx.RemoteDesktopZoomIn()).Tooltip(tx.RemoteDesktopZoomIn()).Disabled(st.zoom >= 3.99)
					if zIn.Hovered() {
						zIn.Background(ch.pillHover)
					}
					zIn.Children(func() { kit.RDZoomInIcon.StandardView(c, ch.fgPrimary) })
					zIn.OnClick(func() { r.remoteDesktopStepZoom(0.25) })
				}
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

	if (!st.isAppleShare() || st.appleShareSupportsAudio()) && !r.host.IsToolbarItemHidden("audio") && st.target.Kind == "display" {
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

	if !st.isAppleShare() && !r.host.IsToolbarItemHidden("privacy") && st.target.Kind == "display" {
		r.renderRDDesktopPrivacyControl(c, ch, st, tx)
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

	if !r.host.IsToolbarItemHidden("mini_monitor") {
		r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-mini-monitor-btn", ch: ch, icon: kit.RDPiPIcon, tip: tx.RemoteDesktopMiniMonitor(), active: st.appLib.miniMonitor.active, onClick: func() {
			r.remoteDesktopToggleMiniMonitor()
		}})
	}

	if !r.host.IsToolbarItemHidden("debug") {
		r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-debug-hud-btn", ch: ch, icon: kit.RDGaugeIcon, tip: tx.RemoteDesktopDebugPanel(), active: st.unlockUI.showDebugHUD, onClick: func() {
			st.unlockUI.showDebugHUD = !st.unlockUI.showDebugHUD
			st.syncTelemetryFlags()
			if st.stream != nil {
				st.stream.SetTelemetryEnabled(st.unlockUI.showDebugHUD)
				if st.unlockUI.showDebugHUD {
					s := st.stream
					go func() { _ = s.Ping(time.Now().UnixMicro()) }()
				}
			}
			r.host.InvalidateAllWindows()
		}})
	}
	return clipAnchor, hasClip, cmdAnchor, hasCmd
}

func (r *Controller) renderRDDesktopWindowButtons(c *ui.Context, args rdDesktopStageArgs, ch rdChromePalette) {
	tx := args.tx
	st := r.remoteDesktopState()
	if args.nativeWindow {
		if dock := r.dockAction(); dock != nil {
			if rdToolbarRoom(c, st) >= 1140 {
				r.renderRDDockPill(c, ch, tx, dock)
			} else {
				r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-dock-sidebar-btn", ch: ch, icon: kit.WSChangesPanelIcon, tip: tx.RemoteDesktopDockInSidebar(), onClick: dock})
			}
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
		r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-disconnect-btn", ch: ch, icon: kit.CloseIcon, tip: tx.RemoteDesktopDisconnect(), dangerHover: true, onClick: func() {
			r.DisconnectSession(st.connMeta.sessionKey, true)
		}})
		return
	}
	if args.embedded {
		if args.popOut != nil && r.host.IsDesktopPlatform() {
			r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-popout-btn", ch: ch, icon: kit.ExternalOpenIcon, tip: tx.RemoteDesktopPopOutWindow(), onClick: args.popOut})
		}
		r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "rd-disconnect-btn", ch: ch, icon: kit.CloseIcon, tip: tx.RemoteDesktopDisconnect(), dangerHover: true, onClick: func() {
			r.DisconnectSession(st.connMeta.sessionKey, true)
		}})
		return
	}
	r.rdChromeIconBtn(c, rdChromeIconBtnOpts{key: "remote-desktop-close", ch: ch, icon: kit.CloseIcon, tip: tx.RemoteDesktopClose(), dangerHover: true, onClick: args.closePanel})
}

// dockAction moves the screen in this window back to the main window's side
// panel; nil where there is none to take it.
func (r *Controller) dockAction() func() {
	if dock := r.host.MainAppDock(); dock != nil {
		return dock
	}
	if r.host.WorkspaceAnchorBlockID() != "" {
		return r.dockRemoteDesktopToRightPanel
	}
	return nil
}

func (r *Controller) renderRDDockPill(c *ui.Context, ch rdChromePalette, tx locales.Messages, dock func()) {
	btn := ui.ButtonBase(c.Key("rd-dock-sidebar-btn")).Height(26).Padding(0, 10).Radius(13).Center().Shrink(0).
		Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopDockInSidebar())
	if btn.Hovered() || btn.Pressed() {
		btn.Background(ch.pillHover)
	}
	btn.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			kit.WSChangesPanelIcon.StandardView(c, ch.fgMuted)
			ui.Text(c, tx.RemoteDesktopDockInSidebar()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
		})
	})
	btn.OnClick(dock)
}

type rdPrivacyUIState struct {
	mu               sync.Mutex
	menuOpen         bool
	loading          bool
	mode             kongproto.RemoteHostPrivacyMode
	hostMuted        bool
	supportedModes   []kongproto.RemoteHostPrivacyMode
	ends             kongproto.RemoteHostCoverEnd
	fetchedForClient *kongrpc.Client
	fetchedSessionID string
	// asked numbers the questions to the computer, and answered is the newest
	// one whose answer shows: answers may overtake each other.
	asked, answered uint64
}

func (r *Controller) privacyUIState() *rdPrivacyUIState {
	return r.remoteDesktopState().ensurePrivacyUIState()
}

func (r *Controller) renderRDDesktopPrivacyControl(
	c *ui.Context,
	ch rdChromePalette,
	st *remoteDesktopState,
	tx locales.Messages,
) {
	ps := r.privacyUIState()
	if st.menusA.infoMenuOpen || st.menusA.targetMenuOpen || st.menusA.clipMenuOpen || st.menusA.cmdMenuOpen {
		ps.menuOpen = false
	}

	ps.mu.Lock()
	needFetch := st.phase == remoteDesktopStreaming && st.client != nil &&
		(ps.fetchedForClient != st.client || ps.fetchedSessionID != st.sessionID)
	if needFetch {
		ps.fetchedForClient = st.client
		ps.fetchedSessionID = st.sessionID
	}
	active := (ps.mode != "" && ps.mode != kongproto.RemoteHostPrivacyOff) || ps.hostMuted
	ps.mu.Unlock()

	if needFetch {
		r.remoteDesktopRefreshPrivacyStatus()
	}

	title := tx.RemoteDesktopPrivacyTitle()
	anchor := r.rdChromeIconBtn(c, rdChromeIconBtnOpts{
		key:    "rd-privacy-btn",
		ch:     ch,
		icon:   kit.RDEyeIcon,
		tip:    title,
		active: active || ps.menuOpen,
		onClick: func() {
			next := !ps.menuOpen
			st.closeMenus()
			ps.menuOpen = next
			if next {
				r.remoteDesktopRefreshPrivacyStatus()
			}
			r.host.InvalidateAllWindows()
		},
	})
	r.renderDesktopPrivacyPopover(c, ch, tx, ps, anchor)
}

func (r *Controller) renderDesktopPrivacyPopover(
	c *ui.Context,
	ch rdChromePalette,
	tx locales.Messages,
	ps *rdPrivacyUIState,
	anchor ui.Element,
) {
	ps.mu.Lock()
	curMode := ps.mode
	hostMuted := ps.hostMuted
	loading := ps.loading
	ends := ps.ends
	supported := append([]kongproto.RemoteHostPrivacyMode(nil), ps.supportedModes...)
	ps.mu.Unlock()

	title := tx.RemoteDesktopPrivacyTitle()
	st := r.remoteDesktopState()
	canMutate := st.client != nil && !loading

	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key:       "rd-privacy-sheet",
		Open:      &ps.menuOpen,
		Title:     title,
		SheetBg:   ch.popBg,
		BorderCol: ch.popBorder,
	}, func(panel ui.Element, sheet bool) {
		renderContent := func() {
			ui.Text(c, title).Padding(0, 4).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ch.fgFaint)
			modes := supported
			if len(modes) == 0 {
				modes = []kongproto.RemoteHostPrivacyMode{
					kongproto.RemoteHostPrivacyOff,
					kongproto.RemoteHostPrivacyCurtain,
					kongproto.RemoteHostPrivacyScreenOff,
				}
			}
			for _, m := range modes {
				mode := m
				lbl := rdPrivacyModeLabel(tx, mode)
				selected := curMode == mode || (curMode == "" && mode == kongproto.RemoteHostPrivacyOff)
				btn := ui.ButtonBase(c.Key("rd-privacy-mode-"+string(mode))).
					FillWidth().Height(28).Padding(0, 8).Radius(6).
					AlignItems(ui.Center).AccessSelected(selected).Disabled(!canMutate)
				if selected {
					btn.Background(ch.accent)
				} else if btn.Hovered() {
					btn.Background(ch.pillHover)
				} else {
					btn.Background(ch.pillBg)
				}
				fg := ch.fgPrimary
				if selected {
					fg = ui.Hex("#FFFFFF")
				}
				btn.Children(func() {
					ui.Text(c, lbl).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
				})
				btn.OnClick(func() {
					ps.menuOpen = false
					r.chooseCover(st, mode)
				})
			}
			if words := coverEndText(tx, ends); words != "" && rdCovers(curMode) {
				ui.Text(c, words).Padding(0, 4).FontSize(kit.FontCaption).TextColor(ch.fgMuted)
			}

			muteLbl := tx.RemoteDesktopHostAudioMute()
			if hostMuted {
				muteLbl = tx.RemoteDesktopHostAudioUnmute()
			}
			muteBtn := ui.ButtonBase(c.Key("rd-privacy-host-mute")).
				FillWidth().Height(28).Padding(0, 8).Radius(6).
				AlignItems(ui.Center).AccessSelected(hostMuted).Disabled(!canMutate)
			if hostMuted {
				muteBtn.Background(ch.accent)
			} else if muteBtn.Hovered() {
				muteBtn.Background(ch.pillHover)
			} else {
				muteBtn.Background(ch.pillBg)
			}
			muteFg := ch.fgPrimary
			if hostMuted {
				muteFg = ui.Hex("#FFFFFF")
			}
			muteBtn.Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					icon := kit.RDAudioOnIcon
					if hostMuted {
						icon = kit.RDAudioOffIcon
					}
					icon.StandardView(c, muteFg)
					ui.Text(c, muteLbl).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(muteFg).SingleLine().Ellipsis("…")
				})
			})
			muteBtn.OnClick(func() {
				r.remoteDesktopSetHostAudioMute(!hostMuted)
			})
		}
		if sheet {
			ui.Column(c).FillWidth().Padding(2, 0, 8, 0).Gap(6).Children(renderContent)
			return
		}
		panel.Margin(6, 0, 0, 0).Width(220).Padding(10).Gap(6).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(renderContent)
	})
}

func rdPrivacyModeLabel(tx locales.Messages, mode kongproto.RemoteHostPrivacyMode) string {
	switch mode {
	case kongproto.RemoteHostPrivacyCurtain:
		return tx.RemoteDesktopPrivacyCurtain()
	case kongproto.RemoteHostPrivacyScreenOff:
		return tx.RemoteDesktopPrivacyScreenOff()
	default:
		return tx.RemoteDesktopPrivacyOff()
	}
}

func (r *Controller) remoteDesktopRefreshPrivacyStatus() {
	r.askPrivacy(r.remoteDesktopState(), "remotehost.privacy.status", map[string]any{}, nil)
}

// endsHow is what becomes of the cover after the user left.
func (ps *rdPrivacyUIState) endsHow() kongproto.RemoteHostCoverEnd {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.ends
}

// chooseCover covers or uncovers the computer's screen for the user, whose
// choice stands from then on.
func (r *Controller) chooseCover(st *remoteDesktopState, mode kongproto.RemoteHostPrivacyMode) {
	st.phone.cover.byHand = mode
	r.remoteDesktopSetPrivacyMode(mode)
}

// coversOnUnlock reports whether the computer hides its own screen before it
// opens for this device. Nobody sits at a locked computer, so a phone wants it
// covered unless the user decided otherwise.
func (r *Controller) coversOnUnlock(st *remoteDesktopState) bool {
	if choice := st.phone.cover.byHand; choice != "" {
		return rdCovers(choice)
	}
	return r.host.AutoCover() && !r.host.IsDesktopPlatform()
}

// coverEndText says what becomes of the cover after the user left. A computer
// with an earlier version does not tell.
func coverEndText(tx locales.Messages, end kongproto.RemoteHostCoverEnd) string {
	switch end {
	case kongproto.RemoteHostCoverLocks:
		return tx.RemoteDesktopCoverLocks()
	case kongproto.RemoteHostCoverStays:
		return tx.RemoteDesktopCoverStays()
	}
	return ""
}

func (r *Controller) remoteDesktopSetPrivacyMode(mode kongproto.RemoteHostPrivacyMode) {
	r.callPrivacyRPC("remotehost.privacy.set", map[string]any{"mode": mode})
}

func (r *Controller) remoteDesktopSetHostAudioMute(muted bool) {
	r.callPrivacyRPC("remotehost.audio.host_mute", map[string]any{"muted": muted})
}

func (r *Controller) callPrivacyRPC(method string, payload map[string]any) {
	st := r.remoteDesktopState()
	if st.client == nil {
		return
	}
	setLoading := func(st *remoteDesktopState, on bool) {
		ps := st.ensurePrivacyUIState()
		ps.mu.Lock()
		ps.loading = on
		ps.mu.Unlock()
	}
	setLoading(st, true)
	r.host.InvalidateAllWindows()
	r.askPrivacy(st, method, payload, func(cur *remoteDesktopState, _ error) bool {
		setLoading(cur, false)
		return true
	})
}

// askPrivacy asks the computer about its cover and sound, or changes them, and
// shows the answer unless a later question was answered already. Before that,
// then sees how it went and may refuse the answer.
func (r *Controller) askPrivacy(st *remoteDesktopState, method string, payload map[string]any, then func(cur *remoteDesktopState, err error) bool) {
	client := st.client
	if client == nil {
		return
	}
	gen := st.gen
	ps := st.ensurePrivacyUIState()
	ps.mu.Lock()
	ps.asked++
	number := ps.asked
	ps.mu.Unlock()
	go func() {
		var res kongproto.RemoteHostPrivacyState
		err := client.Call(context.Background(), method, payload, &res)
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if then != nil && !then(cur, err) || err != nil {
				return
			}
			applyPrivacyResultToState(cur.ensurePrivacyUIState(), number, res)
		})
	}()
}

func applyPrivacyResultToState(ps *rdPrivacyUIState, number uint64, res kongproto.RemoteHostPrivacyState) {
	mode := res.Mode
	if mode == "" {
		mode = kongproto.RemoteHostPrivacyOff
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if number < ps.answered {
		return
	}
	ps.answered = number
	ps.mode = mode
	ps.hostMuted = res.HostMuted
	ps.ends = res.Ends
	if len(res.SupportedModes) > 0 {
		ps.supportedModes = append([]kongproto.RemoteHostPrivacyMode(nil), res.SupportedModes...)
	}
}
