package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"runtime"
	"strconv"
	"time"
)

func (a *app) renderRDMobileModeAndQualitySections(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, controlling bool) {
	// 0. View Mode Segmented Control (Desktop | Apps — PC/iPad default Desktop, Phone default Apps).
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Text(c, tx.RemoteDesktopViewMode()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
		ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
			isApp := a.remoteDesktopIsAppMode(st)
			a.rdMobileSegment(c, "rd-viewmode-desktop", ch, tx.RemoteDesktopViewModeDesktop(), !isApp, func() {
				a.remoteDesktopSetViewMode(rdViewModeDesktop)
				st.menusA.mobileSheetOpen = false
				a.invalidateAllWindows()
			})
			a.rdMobileSegment(c, "rd-viewmode-app", ch, tx.RemoteDesktopViewModeApp(), isApp, func() {
				a.remoteDesktopSetViewMode(rdViewModeApp)
				st.menusA.mobileSheetOpen = false
				a.invalidateAllWindows()
			})
		})
	})

	// 0b. Snug Default App Text Size (ZoomBook default steps, clears per-app overrides)
	// & quick Restore All Windows when in App Mode.
	if a.remoteDesktopIsAppMode(st) {
		curDefZoom := rdEffectiveDefaultZoom(st)
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.RemoteDesktopAppDefaultTextSize()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
			ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
				for _, step := range []int{0, 1, 2, 3, 4} {
					s := step
					lbl := "0"
					if s > 0 {
						lbl = fmt.Sprintf("+%d", s)
					}
					a.rdMobileSegment(c, fmt.Sprintf("rd-def-zoom-%d", s), ch, lbl, curDefZoom == s, func() {
						a.remoteDesktopSetDefaultZoom(s)
					})
				}
			})
		})
		if st.appLib.appModeUsed {
			a.rdMobileActionTile(c, "rd-m-app-restore-all", ch, kit.RefreshIcon, tx.RemoteDesktopAppRestoreWindows(), false, func() {
				st.menusA.mobileSheetOpen = false
				a.remoteDesktopRestoreAppWindows(true)
			})
		}
	}

	// 1. Interaction Mode Segmented Control (Trackpad | Direct | View-only).
	if st.target.Kind == "display" {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.RemoteDesktopControlMode()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
			ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
				a.rdMobileSegment(c, "rd-mode-trackpad", ch, tx.RemoteDesktopTrackpad(), controlling && st.cursorClip.trackpadMode, func() {
					st.cursorClip.trackpadMode = true
					if st.leaseID == "" {
						a.remoteDesktopAcquireControl()
					}
					a.invalidateAllWindows()
				})
				a.rdMobileSegment(c, "rd-mode-direct", ch, tx.RemoteDesktopDirectTouch(), controlling && !st.cursorClip.trackpadMode, func() {
					st.cursorClip.trackpadMode = false
					if st.leaseID == "" {
						a.remoteDesktopAcquireControl()
					}
					a.invalidateAllWindows()
				})
				a.rdMobileSegment(c, "rd-mode-view", ch, tx.RemoteDesktopViewOnly(), st.leaseID == "", func() {
					if st.leaseID != "" {
						a.remoteDesktopReleaseControl()
					}
					a.invalidateAllWindows()
				})
			})
			hint := tx.RemoteDesktopTouchHintDirect()
			if st.cursorClip.trackpadMode {
				hint = tx.RemoteDesktopTouchHintTrackpad()
			}
			ui.Text(c, hint).FontSize(11).TextColor(ch.fgFaint)
		})
	}

	// 2. Quality Segmented Control.
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Text(c, tx.RemoteDesktopQualityLabel()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
		ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
			a.rdMobileSegment(c, "rd-mq-high", ch, tx.RemoteDesktopQualityHigh(), st.quality == rdQualityHigh || st.quality == "", func() {
				st.menusA.mobileSheetOpen = false
				a.remoteDesktopSetQuality(rdQualityHigh)
			})
			a.rdMobileSegment(c, "rd-mq-bal", ch, tx.RemoteDesktopQualityBalanced(), st.quality == rdQualityBalanced, func() {
				st.menusA.mobileSheetOpen = false
				a.remoteDesktopSetQuality(rdQualityBalanced)
			})
			a.rdMobileSegment(c, "rd-mq-low", ch, tx.RemoteDesktopQualityLow(), st.quality == rdQualityLow, func() {
				st.menusA.mobileSheetOpen = false
				a.remoteDesktopSetQuality(rdQualityLow)
			})
		})
	})

	// 2a. Frame Rate Cap Segmented Control (60 / 120 / 144 fps).
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Text(c, tx.RemoteDesktopFrameRateLabel()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
		curFPS := remoteDesktopEffectiveMaxFPS(st.decoder.targetFPS)
		ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
			a.rdMobileSegment(c, "rd-mfps-60", ch, "60 fps", curFPS == rdFPS60, func() {
				st.menusA.mobileSheetOpen = false
				a.remoteDesktopSetFPS(rdFPS60)
			})
			a.rdMobileSegment(c, "rd-mfps-120", ch, "120 fps", curFPS == rdFPS120, func() {
				st.menusA.mobileSheetOpen = false
				a.remoteDesktopSetFPS(rdFPS120)
			})
			a.rdMobileSegment(c, "rd-mfps-144", ch, "144 fps", curFPS == rdFPS144, func() {
				st.menusA.mobileSheetOpen = false
				a.remoteDesktopSetFPS(rdFPS144)
			})
		})
	})

	// 2b. Pointer Size Segmented Control (1x / 1.5x / 2x) for small mobile screens.
	if st.target.Kind == "display" {
		cScale := remoteDesktopEffectiveCursorScale(st.cursorClip.cursorScale)
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.RemoteDesktopCursorScale()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
			ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
				a.rdMobileSegment(c, "rd-mc-1x", ch, "1×", cScale < 1.25, func() {
					a.remoteDesktopSetCursorScale(1.0)
				})
				a.rdMobileSegment(c, "rd-mc-15x", ch, "1.5×", cScale >= 1.25 && cScale < 1.75, func() {
					a.remoteDesktopSetCursorScale(1.5)
				})
				a.rdMobileSegment(c, "rd-mc-2x", ch, "2×", cScale >= 1.75, func() {
					a.remoteDesktopSetCursorScale(2.0)
				})
			})
		})
	}

}

func (a *app) renderRDMobileDisplaysAndWindowsSection(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, controlling bool) {
	// 3. Screens & Windows list.
	if len(st.displays) > 0 || len(st.windows) > 0 {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.RemoteDesktopDisplays()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
			if st.status.RemoteDesktopControl && st.status.AccessibilityReady {
				vdLabel := tx.RemoteDesktopVirtualDisplay()
				vdSub := ""
				if st.avDisplay.virtualDisplayOn {
					vdLabel = tx.RemoteDesktopVirtualDisplayOff()
					if st.avDisplay.virtualDisplayW > 0 && st.avDisplay.virtualDisplayH > 0 {
						vdSub = fmt.Sprintf("%d×%d", st.avDisplay.virtualDisplayW, st.avDisplay.virtualDisplayH)
					}
				}
				a.rdTargetRow(c, rdTargetRowOpts{key: "rd-m-virtual-display", ch: ch, title: vdLabel, subtitle: vdSub, selected: st.avDisplay.virtualDisplayOn, disabled: st.busy, onClick: func() {
					st.menusA.mobileSheetOpen = false
					a.remoteDesktopToggleVirtualDisplay()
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
				a.rdTargetRow(c, rdTargetRowOpts{key: "remote-desktop-display-" + itoa(uint64(disp.ID)), ch: ch, title: name, subtitle: sub, selected: selected, disabled: st.busy, onClick: func() {
					st.menusA.mobileSheetOpen = false
					a.startRemoteDesktopTarget(kongproto.RemoteHostTarget{Kind: "display", DisplayID: disp.ID}, false)
				}})
			}
			if len(st.windows) > 0 {
				canBring := st.target.Kind == "display" && st.target.DisplayID != 0 && controlling && st.status.AccessibilityReady
				winHeader := tx.RemoteDesktopWindows() + " · " + tx.RemoteDesktopViewOnly()
				if canBring {
					winHeader = tx.RemoteDesktopWindows()
				}
				ui.Text(c, winHeader).Margin(6, 0, 0, 0).FontSize(11).FontWeight(600).TextColor(ch.fgFaint)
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
					a.rdDesktopWindowRow(c, rdDesktopWindowRowOpts{
						key: "remote-desktop-window-" + itoa(uint64(win.ID)), ch: ch, tx: tx,
						title: name, spotLabel: spotLabel, selected: selected, disabled: st.busy,
						canBring: canBring, brought: brought, onThisDisplay: spot == rdSpotOnThisDisplay,
						onViewOnly: func() {
							st.menusA.mobileSheetOpen = false
							a.startRemoteDesktopTarget(kongproto.RemoteHostTarget{Kind: "window", WindowID: win.ID, PID: win.PID}, false)
						},
						onBringOrPutBack: func() {
							st.menusA.mobileSheetOpen = false
							if brought {
								a.remoteDesktopPutBackDesktopWindow(win)
							} else {
								a.remoteDesktopBringDesktopWindow(win, st.target.DisplayID)
							}
						},
					})
				}
			}
		})
	}

	// 3b. Resolution selector when viewing a display under control.
	if st.target.Kind == "display" && len(st.displayModes) > 0 && controlling {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.RemoteDesktopResolution()).Grow(1).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
				rst := ui.ButtonBase(c.Key("rd-m-res-reset")).Padding(4, 8).Radius(6).Label(tx.RemoteDesktopResolutionReset())
				rst.Children(func() {
					ui.Text(c, tx.RemoteDesktopResolutionReset()).FontSize(11).TextColor(ch.accent).SingleLine()
				})
				rst.OnClick(func() {
					st.menusA.mobileSheetOpen = false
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
				a.rdTargetRow(c, rdTargetRowOpts{key: fmt.Sprintf("rd-m-res-%d", idx), ch: ch, title: lbl, subtitle: sub, selected: mode.Current, disabled: st.busy, onClick: func() {
					st.menusA.mobileSheetOpen = false
					a.remoteDesktopSetDisplayMode(st.target.DisplayID, mode.Width, mode.Height, mode.HiDPI)
				}})
			}
		})
	}

	// 3c. Quick Input custom macros (1-tap typing).
	if len(a.prefs.RemoteDesktop.QuickInputs) > 0 && controlling {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.RemoteDesktopQuickInput()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
			ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
				for _, qi := range a.prefs.RemoteDesktop.QuickInputs {
					item := qi
					lbl := item.Label
					if lbl == "" {
						lbl = item.Text
					}
					chip := ui.ButtonBase(c.Key("rd-m-qi-"+item.ID)).Height(34).Padding(0, 12).Radius(17).
						Background(ch.pillBg).Border(0.5, ch.pillBorder).Center().Label(lbl)
					chip.Children(func() {
						ui.Text(c, lbl).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine().MaxWidth(160).Ellipsis("…")
					})
					chip.OnClick(func() {
						kit.PlayTouchHapticLight(c)
						st.menusA.mobileSheetOpen = false
						a.remoteDesktopDispatchVirtualText(item.Text)
					})
				}
			})
		})
	}

}

func (a *app) renderRDMobileHostSecuritySection(c *ui.Context, ch rdChromePalette, st *remoteDesktopState) {
	// 3b. UU-aligned Security Section (Auto-Unlock button + Auto-Lock + Keep Awake).
	if st.status.RemoteDesktopControl {
		rhText := func(key string) string {
			return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil)
		}
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			ui.Text(c, rhText("SecuritySection")).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
			ui.Column(c).FillWidth().Padding(10, 12).Gap(10).Radius(12).Background(ch.pillBg).Children(func() {
				// Auto-Unlock row (Button Enable -> password modal; when ON -> Password + Disable).
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, rhText("AutoUnlock")).FontSize(13).FontWeight(600).TextColor(ch.fgPrimary).SingleLine()
						sub := rhText("AutoUnlockDetail")
						if st.status.AutoUnlockEnabled && st.status.AutoUnlockPasswordSet {
							sub = rhText("AutoUnlockReady")
						}
						ui.Text(c, sub).FontSize(11).TextColor(ch.fgMuted).SingleLine().Ellipsis("…")
					})
					if !st.status.AutoUnlockEnabled {
						btn := ui.ButtonBase(c.Key("rd-m-autounlock-enable")).Height(32).Padding(0, 14).Radius(8).Center().Shrink(0).
							Background(ch.accent).Label(rhText("AutoUnlockEnable")).Disabled(st.unlockUI.unlockBusy)
						btn.Children(func() {
							ui.Text(c, rhText("AutoUnlockEnable")).FontSize(12.5).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
						})
						btn.OnClick(func() {
							kit.PlayTouchHapticSelection(c)
							st.menusA.mobileSheetOpen = false
							a.remoteDesktopOpenUnlockModal("configure")
						})
					} else {
						editBtn := ui.ButtonBase(c.Key("rd-m-autounlock-edit")).Height(30).Padding(0, 10).Radius(8).Center().Shrink(0).
							Background(ch.pillHover).Border(0.5, ch.pillBorder).Label(rhText("UnlockPasswordEdit")).Disabled(st.unlockUI.unlockBusy)
						editBtn.Children(func() {
							ui.Text(c, rhText("UnlockPasswordEdit")).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
						})
						editBtn.OnClick(func() {
							kit.PlayTouchHapticSelection(c)
							st.menusA.mobileSheetOpen = false
							a.remoteDesktopOpenUnlockModal("configure")
						})
						offBtn := ui.ButtonBase(c.Key("rd-m-autounlock-off")).Height(30).Padding(0, 10).Radius(8).Center().Shrink(0).
							Background(ch.pillHover).Border(0.5, ch.pillBorder).Label(rhText("AutoUnlockDisable")).Disabled(st.unlockUI.unlockBusy)
						offBtn.Children(func() {
							ui.Text(c, rhText("AutoUnlockDisable")).FontSize(12).FontWeight(500).TextColor(ch.fgMuted).SingleLine()
						})
						offBtn.OnClick(func() {
							kit.PlayTouchHapticSelection(c)
							off := false
							a.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{AutoUnlockEnabled: &off})
						})
					}
				})
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
				// Auto-lock on disconnect toggle.
				autoLock := st.status.AutoLockOnDisconnect
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, rhText("AutoLockOnDisconnect")).Grow(1).FontSize(13).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					kit.SettingsSwitchKeyed(c.Key("rd-m-autolock"), &autoLock).
						Disabled(st.unlockUI.unlockBusy).
						OnChange(func() {
							v := autoLock
							a.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{AutoLockOnDisconnect: &v})
						})
				})
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
				// Keep Mac awake toggle.
				keepAwake := st.status.KeepAwake
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, rhText("KeepAwake")).Grow(1).FontSize(13).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					kit.SettingsSwitchKeyed(c.Key("rd-m-keepawake"), &keepAwake).
						Disabled(st.unlockUI.unlockBusy).
						OnChange(func() {
							v := keepAwake
							a.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{KeepAwake: &v})
						})
				})
			})
		})
	}

}

func (a *app) renderRDMobileQuickActionTiles(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, controlling bool) {
	// 4. 2-Column 44pt Quick Action Tiles.
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		if st.target.Kind == "display" {
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				auIc := kit.RDAudioOffIcon
				auLbl := tx.RemoteDesktopAudioOff()
				if st.avDisplay.audioEnabled {
					auIc = kit.RDAudioOnIcon
					auLbl = tx.RemoteDesktopAudioOn()
				}
				a.rdMobileActionTile(c, "rd-m-audio", ch, auIc, auLbl, false, func() {
					a.remoteDesktopToggleAudio()
				})
				a.rdMobileActionTile(c, "rd-m-hdr", ch, kit.RDHDRIcon, tx.RemoteDesktopHDR(), false, func() {
					st.menusA.mobileSheetOpen = false
					a.remoteDesktopToggleHDR()
				})
			})
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				a.rdMobileActionTile(c, "rd-m-chroma444", ch, kit.RDChroma444Icon, tx.RemoteDesktopChroma444(), false, func() {
					st.menusA.mobileSheetOpen = false
					a.remoteDesktopToggleChroma444()
				})
				if runtime.GOOS == "ios" {
					pipLbl := tx.RemoteDesktopPiP()
					if st.appShot.pipActive {
						pipLbl = tx.RemoteDesktopPiPActive()
					}
					a.rdMobileActionTile(c, "rd-m-pip", ch, kit.RDPiPIcon, pipLbl, st.phase != remoteDesktopStreaming, func() {
						st.menusA.mobileSheetOpen = false
						a.remoteDesktopStartPiP()
					})
				}
			})
		}
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			a.rdMobileActionTile(c, "remote-desktop-sync-clipboard", ch, kit.RDClipboardIcon, tx.RemoteDesktopSyncClipboard(), !controlling, func() {
				st.menusA.mobileSheetOpen = false
				a.remoteDesktopSyncClipboardToHost()
			})
			a.rdMobileActionTile(c, "rd-mobile-pull-clip", ch, kit.RDClipboardIcon, tx.RemoteDesktopPullClipboard(), st.stream == nil, func() {
				st.menusA.mobileSheetOpen = false
				a.remoteDesktopPullClipboardFromHost()
			})
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			a.rdMobileActionTile(c, "rd-m-spotlight", ch, kit.RDCommandIcon, tx.RemoteDesktopCmdSpotlight(), !controlling, func() {
				st.menusA.mobileSheetOpen = false
				a.remoteDesktopSendKeyTap("space", "cmd")
			})
			lockLabel := tx.RemoteDesktopCmdLockScreen()
			if st.status.ScreenLocked {
				lockLabel = locales.Catalog.Format(a.effectiveLocale(c), "remoteHostUnlockNow", nil)
			}
			a.rdMobileActionTile(c, "rd-m-lock", ch, kit.RDLockIcon, lockLabel, !controlling && !st.status.ScreenLocked, func() {
				st.menusA.mobileSheetOpen = false
				if st.status.ScreenLocked {
					a.remoteDesktopOpenUnlockModal("unlock")
				} else {
					a.remoteDesktopLockScreen()
				}
			})
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			a.rdMobileActionTile(c, "rd-m-zoom-mode", ch, kit.RDZoomInIcon, tx.RemoteDesktopZoomMode(), false, func() {
				st.viewportHUD.zoomMode = !st.viewportHUD.zoomMode
				st.menusA.mobileSheetOpen = false
				a.syncRemoteDesktopNativeInteraction()
				a.invalidateAllWindows()
			})
			a.rdMobileActionTile(c, "rd-m-debug", ch, kit.RDGaugeIcon, tx.RemoteDesktopDebugPanel(), false, func() {
				st.unlockUI.showDebugHUD = !st.unlockUI.showDebugHUD
				st.menusA.mobileSheetOpen = false
				a.invalidateAllWindows()
			})
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			scaleLbl := tx.RemoteDesktopActualSize()
			scaleIc := kit.RDScaleActualIcon
			if st.zoom > 1.01 {
				scaleLbl = tx.RemoteDesktopFitWindow()
				scaleIc = kit.RDScaleFitIcon
			}
			a.rdMobileActionTile(c, "rd-m-scale", ch, scaleIc, scaleLbl, false, func() {
				st.menusA.mobileSheetOpen = false
				a.remoteDesktopToggleScale()
			})
			a.rdMobileActionTile(c, "remote-desktop-snapshot", ch, kit.RDTargetIcon, tx.RemoteDesktopSnapshot(), st.busy, func() {
				st.menusA.mobileSheetOpen = false
				a.startRemoteDesktopTarget(st.target, true)
			})
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			a.rdMobileActionTile(c, "rd-m-reconnect", ch, kit.RefreshIcon, tx.RemoteDesktopReconnect(), false, func() {
				st.menusA.mobileSheetOpen = false
				a.remoteDesktopRetryConnect()
			})
		})
	})
}

func (a *app) renderMobileControlSheet(c *ui.Context, ch rdChromePalette, tx locales.Messages, safeBottom float32) {
	st := a.remoteDesktopState()
	controlling := st.leaseID != "" && st.target.Kind == "display"
	ui.Box(c.Key("rd-mobile-sheet-backdrop")).Absolute().Fill().
		Background(ui.RGBA(0, 0, 0, 0.45)).Justify(ui.End).AlignItems(ui.Stretch).
		OnClick(func() {
			st.menusA.mobileSheetOpen = false
			a.invalidateAllWindows()
		}).Children(func() {
		sheet := ui.Column(c.Key("rd-mobile-sheet")).FillWidth().MaxHeightPercent(78).
			Padding(12, 16, max(16, safeBottom+12), 16).Gap(14).
			Radius(22, 22, 0, 0).Background(ch.popBg).
			BorderWidth(1, 0, 0, 0).BorderColor(ch.popBorder).
			Shadow(0, -12, 36, 0, ui.RGBA(0, 0, 0, 0.6))
		sheet.OnClick(func() {})
		sheet.Children(func() {
			ui.Box(c).FillWidth().Center().Children(func() {
				ui.Box(c).Size(36, 4).Radius(2).Background(ui.RGBA(255, 255, 255, 0.22))
			})
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				kit.WSRemoteDesktopIcon.StandardView(c, ch.accent).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, st.label).FontSize(15).FontWeight(600).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					sub := a.remoteDesktopRouteSummary(tx)
					if meta := a.remoteDesktopTelemetrySummary(tx); meta != "" {
						sub += " · " + meta
					}
					ui.Text(c, sub).FontSize(11.5).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine().Ellipsis("…")
				})
				cls := ui.ButtonBase(c.Key("rd-mobile-sheet-close")).Size(34, 34).Radius(17).Center().
					Background(ch.pillBg).Label(tx.RemoteDesktopClose())
				cls.Children(func() { kit.CloseIcon.StandardView(c, ch.fgPrimary) })
				cls.OnClick(func() {
					st.menusA.mobileSheetOpen = false
					a.invalidateAllWindows()
				})
			})

			ui.Scroll(c.Key("rd-mobile-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Gap(14).Children(func() {
					a.renderRDMobileModeAndQualitySections(c, ch, tx, st, controlling)
					a.renderRDMobileDisplaysAndWindowsSection(c, ch, tx, st, controlling)
					a.renderRDMobileHostSecuritySection(c, ch, st)
					a.renderRDMobileQuickActionTiles(c, ch, tx, st, controlling)
				})
			})
		})
	})
}

func (a *app) rdMobileSegment(c *ui.Context, key string, ch rdChromePalette, label string, active bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Grow(1).Height(36).Radius(9).Center().Label(label).AccessSelected(active)
	fg := ch.fgMuted
	if active {
		btn.Background(ch.accent)
		fg = ui.Hex("#FFFFFF")
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(12.5).FontWeight(600).TextColor(fg).SingleLine()
	})
	btn.OnClick(onClick)
}

func (a *app) rdMobileActionTile(c *ui.Context, key string, ch rdChromePalette, icon kit.IconRef, label string, disabled bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Grow(1).Height(44).Padding(0, 14).Radius(12).
		Background(ch.pillBg).Border(0.5, ch.pillBorder).AlignItems(ui.Center).Justify(ui.Start).
		Label(label).Disabled(disabled)
	fg := ch.fgPrimary
	if disabled {
		fg = ch.fgFaint
	} else if btn.Pressed() {
		btn.Background(ch.pillHover)
	}
	btn.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			icon.StandardView(c, fg).Shrink(0)
			ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…")
		})
	})
	btn.OnClick(onClick)
}

func (a *app) renderRDMobileFnKeyRow(c *ui.Context, ch rdChromePalette, glassBg, glassBorder ui.Color, refocusKB func()) {
	ui.ScrollHorizontal(c.Key("rd-mobile-fn-bar")).FillWidth().Height(36).Children(func() {
		ui.Row(c).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Height(34).Padding(2, 5).Gap(2).Radius(17).AlignItems(ui.Center).
				Background(glassBg).Border(0.5, glassBorder).Children(func() {
				for i := 1; i <= 12; i++ {
					fnIdx := i
					lbl := fmt.Sprintf("F%d", fnIdx)
					key := fmt.Sprintf("f%d", fnIdx)
					btn := ui.ButtonBase(c.Key("rd-kb-fn-"+lbl)).MinWidth(34).Height(28).Padding(0, 8).Radius(14).
						Center().Shrink(0).KeepFocus().Label(lbl)
					if btn.Pressed() {
						btn.Background(ch.pillHover)
					}
					btn.Children(func() {
						ui.Text(c, lbl).FontSize(11.5).FontWeight(500).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
					})
					btn.OnClick(func() {
						kit.PlayTouchHapticLight(c)
						a.remoteDesktopSendKeyTap(key)
						refocusKB()
					})
				}
			})
		})
	})
}

func (a *app) renderRDMobileModifierKeys(c *ui.Context, ch rdChromePalette, st *remoteDesktopState, refocusKB func()) {
	for _, m := range []struct{ id, key, symbol string }{
		{"ctrl", "control", "⌃"},
		{"alt", "alt", "⌥"},
		{"shift", "shift", "⇧"},
		{"cmd", "command", "⌘"},
	} {
		mod := m
		active := st.softKB.modifiers[mod.id]
		locked := st.softKB.modLocked[mod.id]
		btn := ui.ButtonBase(c.Key("remote-desktop-mod-"+mod.id)).MinWidth(34).Height(34).Padding(0, 9).Radius(17).
			Center().Shrink(0).KeepFocus().Label(mod.symbol).AccessSelected(active)
		fg := ch.fgPrimary
		if active {
			btn.Background(ch.accent)
			fg = ui.Hex("#FFFFFF")
		} else if btn.Pressed() {
			btn.Background(ch.pillHover)
		}
		btn.Children(func() {
			ui.Column(c).AlignItems(ui.Center).Gap(1.5).Children(func() {
				ui.Text(c, mod.symbol).FontSize(12.5).FontWeight(500).TextColor(fg).SingleLine()
				if locked {
					// Crisp white underline indicator bar for double-tap locked modifier!
					ui.Box(c).Size(12, 2).Radius(1).Background(ui.Hex("#FFFFFF"))
				}
			})
		})
		btn.HandleInput(func(ev ui.InputEvent) bool {
			switch ev.Kind {
			case ui.InputPointerDown:
				kit.PlayTouchHapticSelection(c)
				a.remoteDesktopModifierPressDown(mod.id, mod.key, ev.Time)
				refocusKB()
				a.invalidateAllWindows()
				return true
			case ui.InputPointerUp:
				a.remoteDesktopModifierPressUp(mod.id, mod.key, ev.Time)
				refocusKB()
				a.invalidateAllWindows()
				return true
			}
			return false
		})
		// Keep OnClick wired for keyboard/accessibility/ui.Tester activation.
		btn.OnClick(func() {
			if _, pending := st.softKB.modHoldStart[mod.id]; pending {
				return
			}
			kit.PlayTouchHapticSelection(c)
			a.remoteDesktopTapModifier(mod.id, mod.key, time.Now())
			refocusKB()
			a.invalidateAllWindows()
		})
	}
}

func (a *app) remoteDesktopMobileShortcutBar(c *ui.Context, ch rdChromePalette, tx locales.Messages) {
	st := a.remoteDesktopState()
	if st.softKB.modifiers == nil {
		st.softKB.modifiers = map[string]bool{}
	}
	refocusKB := func() {
		if st.softKB.keyboardOpen {
			st.softKB.kbFocusBind = true
			st.softKB.kbHandle.Focus(c)
		}
	}
	glassBg := ui.RGBA(26, 29, 41, 0.90)
	glassBorder := ui.RGBA(255, 255, 255, 0.16)

	ui.Column(c.Key("rd-mobile-kb-wrap")).FillWidth().Shrink(0).
		Background(ui.RGBA(12, 14, 20, 0.94)).BorderWidth(0.5, 0, 0, 0).BorderColor(ch.pillBorder).
		Padding(5, 0, 5, 0).Gap(5).Children(func() {
		// Optional expandable F1–F12 glass capsule row.
		if st.unlockUI.fnKeysOpen {
			a.renderRDMobileFnKeyRow(c, ch, glassBg, glassBorder, refocusKB)
		}

		// Main 4-group frosted glass-capsule Keyboard Accessory Bar (open-screen-sharing style).
		ui.ScrollHorizontal(c.Key("rd-mobile-kb-bar")).FillWidth().Height(44).Children(func() {
			ui.Row(c).Padding(0, 10).Gap(9).AlignItems(ui.Center).Children(func() {
				renderCapBtn := func(key, label string, minW float32, active, locked bool, onClick func()) {
					btn := ui.ButtonBase(c.Key(key)).MinWidth(minW).Height(34).Padding(0, 9).Radius(17).
						Center().Shrink(0).KeepFocus().Label(label).AccessSelected(active)
					fg := ch.fgPrimary
					if active {
						btn.Background(ch.accent)
						fg = ui.Hex("#FFFFFF")
					} else if btn.Pressed() {
						btn.Background(ch.pillHover)
					}
					btn.Children(func() {
						ui.Column(c).AlignItems(ui.Center).Gap(1.5).Children(func() {
							ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(fg).SingleLine()
							if locked {
								// Crisp white underline indicator bar for double-tap locked modifier!
								ui.Box(c).Size(12, 2).Radius(1).Background(ui.Hex("#FFFFFF"))
							}
						})
					})
					btn.OnClick(onClick)
				}

				// Capsule 1: Esc + Tab + 3-state Modifiers (⌃ ⌥ ⇧ ⌘).
				ui.Row(c.Key("rd-kb-cap-mods")).Height(40).Padding(3, 5).Gap(2).Radius(20).
					AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).Children(func() {
					renderCapBtn("remote-desktop-tap-esc", tx.RemoteDesktopKeyEsc(), 38, false, false, func() {
						kit.PlayTouchHapticLight(c)
						a.remoteDesktopSendKeyTap("escape")
						refocusKB()
					})
					renderCapBtn("remote-desktop-tap-tab", tx.RemoteDesktopKeyTab(), 36, false, false, func() {
						kit.PlayTouchHapticLight(c)
						a.remoteDesktopSendKeyTap("tab")
						refocusKB()
					})
					a.renderRDMobileModifierKeys(c, ch, st, refocusKB)
				})

				// Capsule 2: Arrow keys (◀ ▲ ▼ ▶).
				ui.Row(c.Key("rd-kb-cap-arrows")).Height(40).Padding(3, 5).Gap(2).Radius(20).
					AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).Children(func() {
					for _, ar := range []struct{ id, lbl, key string }{
						{"left", "◀", "arrowleft"},
						{"up", "▲", "arrowup"},
						{"down", "▼", "arrowdown"},
						{"right", "▶", "arrowright"},
					} {
						arrow := ar
						renderCapBtn("rd-kb-"+arrow.id, arrow.lbl, 32, false, false, func() {
							kit.PlayTouchHapticLight(c)
							a.remoteDesktopSendKeyTap(arrow.key)
							refocusKB()
						})
					}
				})

				// Capsule 3: Quick Mac shortcuts + Fn toggle.
				ui.Row(c.Key("rd-kb-cap-quick")).Height(40).Padding(3, 5).Gap(2).Radius(20).
					AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).Children(func() {
					for _, sc := range []struct {
						id, lbl, key string
						mods         []string
					}{
						{"cmd-space", "⌘Space", "space", []string{"cmd"}},
						{"cmd-tab", "⌘Tab", "tab", []string{"cmd"}},
						{"cmd-c", "⌘C", "c", []string{"cmd"}},
						{"cmd-v", "⌘V", "v", []string{"cmd"}},
						{"cmd-z", "⌘Z", "z", []string{"cmd"}},
						{"cmd-w", "⌘W", "w", []string{"cmd"}},
					} {
						item := sc
						renderCapBtn("rd-kb-"+item.id, item.lbl, 40, false, false, func() {
							kit.PlayTouchHapticLight(c)
							a.remoteDesktopSendKeyTap(item.key, item.mods...)
							refocusKB()
						})
					}
					renderCapBtn("rd-kb-fn-toggle", "Fn", 36, st.unlockUI.fnKeysOpen, false, func() {
						kit.PlayTouchHapticSelection(c)
						st.unlockUI.fnKeysOpen = !st.unlockUI.fnKeysOpen
						refocusKB()
						a.invalidateAllWindows()
					})
				})

				// Capsule 4: Dismiss keyboard button.
				dis := ui.ButtonBase(c.Key("rd-kb-dismiss")).Size(40, 40).Radius(20).Center().Shrink(0).
					Background(glassBg).Border(0.5, glassBorder).Label(tx.RemoteDesktopHideKeyboard())
				dis.Children(func() { kit.RDKeyboardHideIcon.StandardView(c, ch.fgPrimary) })
				dis.OnClick(func() {
					st.softKB.keyboardOpen = false
					st.unlockUI.fnKeysOpen = false
					st.softKB.kbFocusBind = false
					if runtime.GOOS == "ios" && st.svc != nil && st.codec.IsVideo() {
						_ = st.svc.SetKeyboardVisible(false)
					} else {
						a.blurFocusedInputs(c)
					}
					a.invalidateAllWindows()
				})
			})
		})
	})
}

// ---------------------------------------------------------------------------
// Input Event Routing (Desktop 1:1 Pointer/Keyboard + Mobile Trackpad/Direct)
// ---------------------------------------------------------------------------

func remoteDesktopButtonName(btn int) string {
	switch btn {
	case 1:
		return "right"
	case 2:
		return "middle"
	default:
		return "left"
	}
}
