package remotedesktop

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

func (r *Controller) renderRDMobileModeAndQualitySections(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, controlling bool) {
	// 0. Connection Mode Segmented Control (Kong Server | Apple Screen Sharing).
	r.renderRDConnectionModeSwitch(c, ch, tx, st, true)
	if st.isAppleShare() {
		r.renderRDAppleShareInfoControls(c, ch, tx, st)
	} else {
		// 0b. View Mode Segmented Control (Desktop | Apps — PC/iPad default Desktop, Phone default Apps).
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.RemoteDesktopViewMode()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ch.fgMuted)
			ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
				isApp := r.remoteDesktopIsAppMode(st)
				r.rdMobileSegment(c, "rd-viewmode-desktop", ch, tx.RemoteDesktopViewModeDesktop(), !isApp, func() {
					r.remoteDesktopSetViewMode(rdViewModeDesktop)
					st.menusA.mobileSheetOpen = false
					r.host.InvalidateAllWindows()
				})
				r.rdMobileSegment(c, "rd-viewmode-app", ch, tx.RemoteDesktopViewModeApp(), isApp, func() {
					r.remoteDesktopSetViewMode(rdViewModeApp)
					st.menusA.mobileSheetOpen = false
					r.host.InvalidateAllWindows()
				})
			})
		})

		// 0b. Snug Default App Text Size (ZoomBook default steps, clears per-app overrides)
		// & quick Restore All Windows when in App Mode.
		if r.remoteDesktopIsAppMode(st) {
			curDefZoom := rdEffectiveDefaultZoom(st)
			ui.Column(c).FillWidth().Gap(6).Children(func() {
				ui.Text(c, tx.RemoteDesktopAppDefaultTextSize()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ch.fgMuted)
				ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
					for _, step := range []int{0, 1, 2, 3, 4} {
						s := step
						lbl := "0"
						if s > 0 {
							lbl = fmt.Sprintf("+%d", s)
						}
						r.rdMobileSegment(c, fmt.Sprintf("rd-def-zoom-%d", s), ch, lbl, curDefZoom == s, func() {
							r.remoteDesktopSetDefaultZoom(s)
						})
					}
				})
			})
			if st.appLib.appModeUsed {
				r.rdMobileActionTile(c, "rd-m-app-restore-all", ch, kit.RefreshIcon, tx.RemoteDesktopAppRestoreWindows(), false, func() {
					st.menusA.mobileSheetOpen = false
					r.remoteDesktopRestoreAppWindows(true)
				})
			}
		}
	}

	// 1. Interaction Mode Segmented Control (Trackpad | Direct | View-only).
	if st.target.Kind == "display" {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.RemoteDesktopControlMode()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ch.fgMuted)
			ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
				r.rdMobileSegment(c, "rd-mode-trackpad", ch, tx.RemoteDesktopTrackpad(), controlling && st.cursorClip.trackpadMode, func() {
					st.cursorClip.trackpadMode = true
					if st.leaseID == "" {
						r.remoteDesktopAcquireControl()
					}
					r.host.InvalidateAllWindows()
				})
				r.rdMobileSegment(c, "rd-mode-direct", ch, tx.RemoteDesktopDirectTouch(), controlling && !st.cursorClip.trackpadMode, func() {
					st.cursorClip.trackpadMode = false
					if st.leaseID == "" {
						r.remoteDesktopAcquireControl()
					}
					r.host.InvalidateAllWindows()
				})
				r.rdMobileSegment(c, "rd-mode-view", ch, tx.RemoteDesktopViewOnly(), st.leaseID == "", func() {
					if st.leaseID != "" {
						r.remoteDesktopReleaseControl()
					}
					r.host.InvalidateAllWindows()
				})
			})
			hint := tx.RemoteDesktopTouchHintDirect()
			if st.cursorClip.trackpadMode {
				hint = tx.RemoteDesktopTouchHintTrackpad()
			}
			ui.Text(c, hint).FontSize(kit.FontCaption).TextColor(ch.fgFaint)
		})
	}

	// 2. Quality Segmented Control (Kong Server only).
	if !st.isAppleShare() {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.RemoteDesktopQualityLabel()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ch.fgMuted)
			ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
				r.rdMobileSegment(c, "rd-mq-high", ch, tx.RemoteDesktopQualityHigh(), st.quality == rdQualityHigh || st.quality == "", func() {
					st.menusA.mobileSheetOpen = false
					r.remoteDesktopSetQuality(rdQualityHigh)
				})
				r.rdMobileSegment(c, "rd-mq-bal", ch, tx.RemoteDesktopQualityBalanced(), st.quality == rdQualityBalanced, func() {
					st.menusA.mobileSheetOpen = false
					r.remoteDesktopSetQuality(rdQualityBalanced)
				})
				r.rdMobileSegment(c, "rd-mq-low", ch, tx.RemoteDesktopQualityLow(), st.quality == rdQualityLow, func() {
					st.menusA.mobileSheetOpen = false
					r.remoteDesktopSetQuality(rdQualityLow)
				})
			})
		})

		// 2a. Frame Rate Cap Segmented Control (60 / 120 / 144 fps).
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.RemoteDesktopFrameRateLabel()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ch.fgMuted)
			curFPS := remoteDesktopEffectiveMaxFPS(st.decoder.targetFPS)
			ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
				r.rdMobileSegment(c, "rd-mfps-60", ch, "60 fps", curFPS == rdFPS60, func() {
					st.menusA.mobileSheetOpen = false
					r.remoteDesktopSetFPS(rdFPS60)
				})
				r.rdMobileSegment(c, "rd-mfps-120", ch, "120 fps", curFPS == rdFPS120, func() {
					st.menusA.mobileSheetOpen = false
					r.remoteDesktopSetFPS(rdFPS120)
				})
				r.rdMobileSegment(c, "rd-mfps-144", ch, "144 fps", curFPS == rdFPS144, func() {
					st.menusA.mobileSheetOpen = false
					r.remoteDesktopSetFPS(rdFPS144)
				})
			})
		})
	}

	// 2b. Pointer Size Segmented Control (1x / 1.5x / 2x) for small mobile screens.
	if st.target.Kind == "display" {
		cScale := remoteDesktopEffectiveCursorScale(st.cursorClip.cursorScale)
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.RemoteDesktopCursorScale()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ch.fgMuted)
			ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
				r.rdMobileSegment(c, "rd-mc-1x", ch, "1×", cScale < 1.25, func() {
					r.remoteDesktopSetCursorScale(1.0)
				})
				r.rdMobileSegment(c, "rd-mc-15x", ch, "1.5×", cScale >= 1.25 && cScale < 1.75, func() {
					r.remoteDesktopSetCursorScale(1.5)
				})
				r.rdMobileSegment(c, "rd-mc-2x", ch, "2×", cScale >= 1.75, func() {
					r.remoteDesktopSetCursorScale(2.0)
				})
			})
		})
	}

}

func (r *Controller) renderRDMobileDisplaysAndWindowsSection(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, controlling bool) {
	// 3. Screens & Windows list.
	if !st.isAppleShare() && (len(st.displays) > 0 || len(st.windows) > 0) {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.RemoteDesktopDisplays()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ch.fgMuted)
			if st.status.RemoteDesktopControl && st.status.AccessibilityReady {
				vdLabel := tx.RemoteDesktopVirtualDisplay()
				vdSub := ""
				if st.avDisplay.virtualDisplayOn {
					vdLabel = tx.RemoteDesktopVirtualDisplayOff()
					if st.avDisplay.virtualDisplayW > 0 && st.avDisplay.virtualDisplayH > 0 {
						vdSub = fmt.Sprintf("%d×%d", st.avDisplay.virtualDisplayW, st.avDisplay.virtualDisplayH)
					}
				}
				r.rdTargetRow(c, rdTargetRowOpts{key: "rd-m-virtual-display", ch: ch, title: vdLabel, subtitle: vdSub, selected: st.avDisplay.virtualDisplayOn, disabled: st.busy, onClick: func() {
					st.menusA.mobileSheetOpen = false
					r.remoteDesktopToggleVirtualDisplay()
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
				r.rdTargetRow(c, rdTargetRowOpts{key: "remote-desktop-display-" + itoa(uint64(disp.ID)), ch: ch, title: name, subtitle: sub, selected: selected, disabled: st.busy, onClick: func() {
					st.menusA.mobileSheetOpen = false
					r.remoteDesktopSelectDisplay(disp)
				}})
			}
			if len(st.windows) > 0 {
				canBring := st.target.Kind == "display" && st.target.DisplayID != 0 && controlling && st.status.AccessibilityReady
				winHeader := tx.RemoteDesktopWindows() + " · " + tx.RemoteDesktopViewOnly()
				if canBring {
					winHeader = tx.RemoteDesktopWindows()
				}
				ui.Text(c, winHeader).Margin(6, 0, 0, 0).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ch.fgFaint)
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
					r.rdDesktopWindowRow(c, rdDesktopWindowRowOpts{
						key: "remote-desktop-window-" + itoa(uint64(win.ID)), ch: ch, tx: tx,
						title: name, spotLabel: spotLabel, selected: selected, disabled: st.busy,
						canBring: canBring, brought: brought, onThisDisplay: spot == rdSpotOnThisDisplay,
						onViewOnly: func() {
							st.menusA.mobileSheetOpen = false
							r.startRemoteDesktopTarget(kongproto.RemoteHostTarget{Kind: "window", WindowID: win.ID, PID: win.PID}, false)
						},
						onBringOrPutBack: func() {
							st.menusA.mobileSheetOpen = false
							if brought {
								r.remoteDesktopPutBackDesktopWindow(win)
							} else {
								r.remoteDesktopBringDesktopWindow(win, st.target.DisplayID)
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
				ui.Text(c, tx.RemoteDesktopResolution()).Grow(1).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ch.fgMuted)
				rst := ui.ButtonBase(c.Key("rd-m-res-reset")).Padding(4, 8).Radius(6).Label(tx.RemoteDesktopResolutionReset())
				rst.Children(func() {
					ui.Text(c, tx.RemoteDesktopResolutionReset()).FontSize(kit.FontCaption).TextColor(ch.accent).SingleLine()
				})
				rst.OnClick(func() {
					st.menusA.mobileSheetOpen = false
					r.remoteDesktopRestoreDisplayModes()
				})
			})
			for idx, m := range st.displayModes {
				mode := m
				lbl := fmt.Sprintf("%d × %d", mode.Width, mode.Height)
				sub := ""
				if mode.HiDPI {
					sub = "HiDPI"
				}
				r.rdTargetRow(c, rdTargetRowOpts{key: fmt.Sprintf("rd-m-res-%d", idx), ch: ch, title: lbl, subtitle: sub, selected: mode.Current, disabled: st.busy, onClick: func() {
					st.menusA.mobileSheetOpen = false
					r.remoteDesktopSetDisplayMode(st.target.DisplayID, mode.Width, mode.Height, mode.HiDPI)
				}})
			}
		})
	}

	// 3c. Quick Input custom macros (1-tap typing).
	quickInputs := r.host.QuickInputs()
	if len(quickInputs) > 0 && controlling {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.RemoteDesktopQuickInput()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ch.fgMuted)
			ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
				for _, qi := range quickInputs {
					item := qi
					lbl := item.Label
					if lbl == "" {
						lbl = item.Text
					}
					chip := ui.ButtonBase(c.Key("rd-m-qi-"+item.ID)).Height(34).Padding(0, 12).Radius(17).
						Background(ch.pillBg).Border(0.5, ch.pillBorder).Center().Label(lbl)
					chip.Children(func() {
						ui.Text(c, lbl).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine().MaxWidth(160).Ellipsis("…")
					})
					chip.OnClick(func() {
						kit.PlayTouchHapticLight(c)
						st.menusA.mobileSheetOpen = false
						r.remoteDesktopDispatchVirtualText(item.Text)
					})
				}
			})
		})
	}

}

func (r *Controller) renderRDMobileHostSecuritySection(c *ui.Context, ch rdChromePalette, st *remoteDesktopState) {
	// 3b. UU-aligned Security Section (Auto-Unlock button + Auto-Lock + Keep Awake).
	if st.status.RemoteDesktopControl && !st.isAppleShare() {
		rhText := func(key string) string {
			return locales.Catalog.Format(r.host.EffectiveLocale(c), "remoteHost"+key, nil)
		}
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			ui.Text(c, rhText("SecuritySection")).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ch.fgMuted)
			ui.Column(c).FillWidth().Padding(10, 12).Gap(10).Radius(12).Background(ch.pillBg).Children(func() {
				// Auto-Unlock row (Button Enable -> password modal; when ON -> Password + Disable).
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, rhText("AutoUnlock")).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(ch.fgPrimary).SingleLine()
						sub := rhText("AutoUnlockDetail")
						if st.status.AutoUnlockEnabled && st.status.AutoUnlockPasswordSet {
							sub = rhText("AutoUnlockReady")
						}
						ui.Text(c, sub).FontSize(kit.FontCaption).TextColor(ch.fgMuted).SingleLine().Ellipsis("…")
					})
					if !st.status.AutoUnlockEnabled {
						btn := ui.ButtonBase(c.Key("rd-m-autounlock-enable")).Height(32).Padding(0, 14).Radius(8).Center().Shrink(0).
							Background(ch.accent).Label(rhText("AutoUnlockEnable")).Disabled(st.unlockUI.unlockBusy)
						btn.Children(func() {
							ui.Text(c, rhText("AutoUnlockEnable")).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(ui.Hex("#FFFFFF")).SingleLine()
						})
						btn.OnClick(func() {
							kit.PlayTouchHapticSelection(c)
							st.menusA.mobileSheetOpen = false
							r.remoteDesktopOpenUnlockModal("configure")
						})
					} else {
						editBtn := ui.ButtonBase(c.Key("rd-m-autounlock-edit")).Height(32).Padding(0, 11).Radius(9).Center().Shrink(0).
							Background(ch.pillHover).Label(rhText("UnlockPasswordEdit")).Disabled(st.unlockUI.unlockBusy)
						editBtn.Children(func() {
							ui.Text(c, rhText("UnlockPasswordEdit")).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
						})
						editBtn.OnClick(func() {
							kit.PlayTouchHapticSelection(c)
							st.menusA.mobileSheetOpen = false
							r.remoteDesktopOpenUnlockModal("configure")
						})
						offBtn := ui.ButtonBase(c.Key("rd-m-autounlock-off")).Height(32).Padding(0, 11).Radius(9).Center().Shrink(0).
							Background(ch.pillHover).Label(rhText("AutoUnlockDisable")).Disabled(st.unlockUI.unlockBusy)
						offBtn.Children(func() {
							ui.Text(c, rhText("AutoUnlockDisable")).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgMuted).SingleLine()
						})
						offBtn.OnClick(func() {
							kit.PlayTouchHapticSelection(c)
							off := false
							r.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{AutoUnlockEnabled: &off})
						})
					}
				})
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
				// Auto-lock on disconnect toggle.
				autoLock := st.status.AutoLockOnDisconnect
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, rhText("AutoLockOnDisconnect")).Grow(1).FontSize(kit.FontBody).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					kit.SettingsSwitchKeyed(c.Key("rd-m-autolock"), &autoLock).
						Disabled(st.unlockUI.unlockBusy).
						OnChange(func() {
							v := autoLock
							r.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{AutoLockOnDisconnect: &v})
						})
				})
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
				// Keep Mac awake toggle.
				keepAwake := st.status.KeepAwake
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, rhText("KeepAwake")).Grow(1).FontSize(kit.FontBody).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					kit.SettingsSwitchKeyed(c.Key("rd-m-keepawake"), &keepAwake).
						Disabled(st.unlockUI.unlockBusy).
						OnChange(func() {
							v := keepAwake
							r.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{KeepAwake: &v})
						})
				})
			})
		})
	}

}

func (r *Controller) renderRDMobileQuickActionTiles(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, controlling bool) {
	// 4. 2-Column 44pt Quick Action Tiles.
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		if st.target.Kind == "display" && st.appleShareSupportsAudio() {
			auIc := kit.RDAudioOffIcon
			auLbl := tx.RemoteDesktopAudioOff()
			if st.avDisplay.audioEnabled {
				auIc = kit.RDAudioOnIcon
				auLbl = tx.RemoteDesktopAudioOn()
			}
			r.rdMobileActionTile(c, "rd-m-audio", ch, auIc, auLbl, false, func() {
				r.remoteDesktopToggleAudio()
			})
		}
		if st.target.Kind == "display" && !st.isAppleShare() {
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				auIc := kit.RDAudioOffIcon
				auLbl := tx.RemoteDesktopAudioOff()
				if st.avDisplay.audioEnabled {
					auIc = kit.RDAudioOnIcon
					auLbl = tx.RemoteDesktopAudioOn()
				}
				r.rdMobileActionTile(c, "rd-m-audio", ch, auIc, auLbl, false, func() {
					r.remoteDesktopToggleAudio()
				})
				r.rdMobileActionTile(c, "rd-m-hdr", ch, kit.RDHDRIcon, tx.RemoteDesktopHDR(), false, func() {
					st.menusA.mobileSheetOpen = false
					r.remoteDesktopToggleHDR()
				})
			})
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				r.rdMobileActionTile(c, "rd-m-chroma444", ch, kit.RDChroma444Icon, tx.RemoteDesktopChroma444(), false, func() {
					st.menusA.mobileSheetOpen = false
					r.remoteDesktopToggleChroma444()
				})
				if runtime.GOOS == "ios" {
					pipLbl := tx.RemoteDesktopPiP()
					if st.appShot.pipActive {
						pipLbl = tx.RemoteDesktopPiPActive()
					}
					r.rdMobileActionTile(c, "rd-m-pip", ch, kit.RDPiPIcon, pipLbl, st.phase != remoteDesktopStreaming, func() {
						st.menusA.mobileSheetOpen = false
						r.remoteDesktopStartPiP()
					})
				}
			})
		}
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			r.rdMobileActionTile(c, "remote-desktop-sync-clipboard", ch, kit.RDClipboardIcon, tx.RemoteDesktopSyncClipboard(), !controlling, func() {
				st.menusA.mobileSheetOpen = false
				r.remoteDesktopSyncClipboardToHost()
			})
			r.rdMobileActionTile(c, "rd-mobile-pull-clip", ch, kit.RDClipboardIcon, tx.RemoteDesktopPullClipboard(), !st.hasActiveStreamOrApple(), func() {
				st.menusA.mobileSheetOpen = false
				r.remoteDesktopPullClipboardFromHost()
			})
		})
		isWindowsHost := r.remoteDesktopHostPlatform(st) == "windows"
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			if !isWindowsHost {
				r.rdMobileActionTile(c, "rd-m-spotlight", ch, kit.RDCommandIcon, tx.RemoteDesktopCmdSpotlight(), !controlling, func() {
					st.menusA.mobileSheetOpen = false
					r.remoteDesktopSendKeyTap("space", "cmd")
				})
			}
			lockLabel := tx.RemoteDesktopCmdLockScreen()
			if st.status.ScreenLocked && !isWindowsHost {
				lockLabel = locales.Catalog.Format(r.host.EffectiveLocale(c), "remoteHostUnlockNow", nil)
			}
			r.rdMobileActionTile(c, "rd-m-lock", ch, kit.RDLockIcon, lockLabel, !controlling && !(st.status.ScreenLocked && !isWindowsHost), func() {
				st.menusA.mobileSheetOpen = false
				if st.status.ScreenLocked && !isWindowsHost {
					r.remoteDesktopOpenUnlockModal("unlock")
				} else {
					r.remoteDesktopLockScreen()
				}
			})
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			r.rdMobileActionTile(c, "rd-m-zoom-mode", ch, kit.RDZoomInIcon, tx.RemoteDesktopZoomMode(), false, func() {
				st.viewportHUD.zoomMode = !st.viewportHUD.zoomMode
				st.menusA.mobileSheetOpen = false
				r.syncRemoteDesktopNativeInteraction()
				r.host.InvalidateAllWindows()
			})
			r.rdMobileActionTile(c, "rd-m-debug", ch, kit.RDGaugeIcon, tx.RemoteDesktopDebugPanel(), false, func() {
				st.unlockUI.showDebugHUD = !st.unlockUI.showDebugHUD
				st.menusA.mobileSheetOpen = false
				r.host.InvalidateAllWindows()
			})
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			scaleLbl := tx.RemoteDesktopActualSize()
			scaleIc := kit.RDScaleActualIcon
			if st.zoom > 1.01 {
				scaleLbl = tx.RemoteDesktopFitWindow()
				scaleIc = kit.RDScaleFitIcon
			}
			r.rdMobileActionTile(c, "rd-m-scale", ch, scaleIc, scaleLbl, false, func() {
				st.menusA.mobileSheetOpen = false
				r.remoteDesktopToggleScale()
			})
			r.rdMobileActionTile(c, "remote-desktop-snapshot", ch, kit.RDTargetIcon, tx.RemoteDesktopSnapshot(), st.busy, func() {
				st.menusA.mobileSheetOpen = false
				r.startRemoteDesktopTarget(st.target, true)
			})
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			r.rdMobileActionTile(c, "rd-m-reconnect", ch, kit.RefreshIcon, tx.RemoteDesktopReconnect(), false, func() {
				st.menusA.mobileSheetOpen = false
				r.remoteDesktopRetryConnect()
			})
		})
	})
}

func (r *Controller) renderMobileControlSheet(c *ui.Context, ch rdChromePalette, tx locales.Messages) {
	st := r.remoteDesktopState()
	if !st.menusA.mobileSheetOpen {
		return
	}
	controlling := st.phase == remoteDesktopStreaming && st.leaseID != "" && st.target.Kind == "display" && st.hasVisualFrameReady()
	closeSheet := func() {
		st.menusA.mobileSheetOpen = false
		r.host.InvalidateAllWindows()
	}
	ui.DialogBase(c.Key("rd-mobile-control-sheet"), &st.menusA.mobileSheetOpen, func(backdrop, panel ui.Element) {
		sheet, bodyMaxH, dismissed := r.host.BindAdaptiveDialog(c, backdrop, panel, AdaptiveDialogConfig{
			Key:              "rd-mobile-control-sheet",
			MaxWidth:         520,
			BorderColor:      ch.popBorder,
			DesktopRadius:    22,
			TopPad:           12,
			HorizPad:         16,
			BottomPad:        16,
			Open:             &st.menusA.mobileSheetOpen,
			OnDismiss:        closeSheet,
			BaseAlpha:        0.45,
			DragHeaderHeight: 68,
			TrackUnderlay:    true,
		})
		panel.Background(ch.popBg).Gap(14).Clip()
		if !sheet {
			panel.MaxHeightPercent(78).Shadow(0, -12, 36, 0, ui.RGBA(0, 0, 0, 0.6))
		}
		if dismissed {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeSheet)
			if !sheet {
				ui.Box(c).FillWidth().Center().Children(func() {
					ui.Box(c).Size(36, 4).Radius(2).Background(ui.RGBA(255, 255, 255, 0.22))
				})
			}
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
				kit.WSRemoteDesktopIcon.StandardView(c, ch.accent).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, st.label).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					sub := r.remoteDesktopRouteSummary(tx)
					if meta := r.remoteDesktopTelemetrySummary(tx); meta != "" {
						sub += " · " + meta
					}
					ui.Text(c, sub).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine().Ellipsis("…")
				})
				cls := ui.ButtonBase(c.Key("rd-mobile-sheet-close")).Size(34, 34).Radius(17).Center().
					Background(ch.pillBg).Label(tx.RemoteDesktopClose())
				cls.Children(func() { kit.CloseIcon.StandardView(c, ch.fgPrimary) })
				cls.OnClick(closeSheet)
			})

			sc := ui.Scroll(c.Key("rd-mobile-sheet-scroll")).FillWidth().Grow(1).MinHeight(0)
			if bodyMaxH > 120 {
				sc.MaxHeight(max(float32(220), bodyMaxH))
			}
			sc.Children(func() {
				ui.Column(c).FillWidth().Gap(14).Children(func() {
					r.renderRDMobileModeAndQualitySections(c, ch, tx, st, controlling)
					r.renderRDMobileDisplaysAndWindowsSection(c, ch, tx, st, controlling)
					r.renderRDMobileHostSecuritySection(c, ch, st)
					r.renderRDMobileQuickActionTiles(c, ch, tx, st, controlling)
				})
			})
		})
	})
}

func (r *Controller) rdMobileSegment(c *ui.Context, key string, ch rdChromePalette, label string, active bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Grow(1).Height(36).Radius(9).Center().Label(label).AccessSelected(active)
	fg := ch.fgMuted
	if active {
		btn.Background(ch.accent)
		fg = ui.Hex("#FFFFFF")
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
	})
	btn.OnClick(onClick)
}

func (r *Controller) rdMobileActionTile(c *ui.Context, key string, ch rdChromePalette, icon kit.IconRef, label string, disabled bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Grow(1).Height(44).Padding(0, 14).Radius(12).
		Background(ch.pillBg).AlignItems(ui.Center).Justify(ui.Start).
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
			ui.Text(c, label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine().Ellipsis("…")
		})
	})
	btn.OnClick(onClick)
}

func (r *Controller) renderRDMobileFnKeyRow(c *ui.Context, ch rdChromePalette, glassBg, glassBorder ui.Color, refocusKB func()) {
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
						ui.Text(c, lbl).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
					})
					btn.OnClick(func() {
						kit.PlayTouchHapticLight(c)
						r.remoteDesktopSendKeyTap(key)
						refocusKB()
					})
				}
			})
		})
	})
}

func (r *Controller) renderRDMobileModifierKeys(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, refocusKB func()) {
	minW := float32(34)
	if r.remoteDesktopHostPlatform(st) == "windows" {
		minW = 46
	}
	for _, m := range []struct{ id, key, symbol string }{
		{"ctrl", "control", r.remoteDesktopModifierSymbol(st, tx, "ctrl")},
		{"alt", "alt", r.remoteDesktopModifierSymbol(st, tx, "alt")},
		{"shift", "shift", r.remoteDesktopModifierSymbol(st, tx, "shift")},
		{"cmd", "command", r.remoteDesktopModifierSymbol(st, tx, "cmd")},
	} {
		mod := m
		active := st.softKB.modifiers[mod.id]
		locked := st.softKB.modLocked[mod.id]
		btn := ui.ButtonBase(c.Key("remote-desktop-mod-"+mod.id)).MinWidth(minW).Height(34).Padding(0, 9).Radius(17).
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
				ui.Text(c, mod.symbol).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
				if locked {
					// Crisp white underline indicator bar for double-tap locked modifier!
					ui.Box(c).Size(12, 2).Radius(1).Background(ui.Hex("#FFFFFF"))
				}
			})
		})
		btn.HandleInput(func(ev ui.InputEvent) bool {
			switch ev.Kind {
			case ui.InputPointerDown:
				if ev.Canceled {
					return false
				}
				if st.softKB.modPointerHandled == nil {
					st.softKB.modPointerHandled = map[string]bool{}
				}
				st.softKB.modPointerHandled[mod.id] = true
				kit.PlayTouchHapticSelection(c)
				r.remoteDesktopModifierPressDown(mod.id, mod.key, ev.Time)
				refocusKB()
				r.host.InvalidateAllWindows()
				return true
			case ui.InputPointerUp:
				if ev.Canceled {
					delete(st.softKB.modPointerHandled, mod.id)
					r.remoteDesktopModifierPressCancel(mod.id, mod.key)
				} else {
					r.remoteDesktopModifierPressUp(mod.id, mod.key, ev.Time)
				}
				refocusKB()
				r.host.InvalidateAllWindows()
				return true
			}
			return false
		})
		// Keep OnClick wired for keyboard/accessibility/ui.Tester activation.
		btn.OnClick(func() {
			if st.softKB.modPointerHandled[mod.id] {
				delete(st.softKB.modPointerHandled, mod.id)
				return
			}
			if _, pending := st.softKB.modHoldStart[mod.id]; pending {
				return
			}
			kit.PlayTouchHapticSelection(c)
			r.remoteDesktopTapModifier(mod.id, mod.key, time.Now())
			refocusKB()
			r.host.InvalidateAllWindows()
		})
	}
}

func (r *Controller) remoteDesktopMobileShortcutBar(c *ui.Context, ch rdChromePalette, tx locales.Messages) {
	st := r.remoteDesktopState()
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
			r.renderRDMobileFnKeyRow(c, ch, glassBg, glassBorder, refocusKB)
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
							ui.Text(c, label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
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
						r.remoteDesktopSendKeyTap("escape")
						refocusKB()
					})
					renderCapBtn("remote-desktop-tap-tab", tx.RemoteDesktopKeyTab(), 36, false, false, func() {
						kit.PlayTouchHapticLight(c)
						r.remoteDesktopSendKeyTap("tab")
						refocusKB()
					})
					r.renderRDMobileModifierKeys(c, ch, tx, st, refocusKB)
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
							r.remoteDesktopSendKeyTap(arrow.key)
							refocusKB()
						})
					}
				})

				// Capsule 3: Quick Mac shortcuts + Fn toggle.
				ui.Row(c.Key("rd-kb-cap-quick")).Height(40).Padding(3, 5).Gap(2).Radius(20).
					AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).Children(func() {
					type quickShortcut struct {
						id, lbl, key string
						mods         []string
					}
					quick := []quickShortcut{
						{"cmd-space", "⌘Space", "space", []string{"cmd"}},
						{"cmd-tab", "⌘Tab", "tab", []string{"cmd"}},
						{"cmd-c", "⌘C", "c", []string{"cmd"}},
						{"cmd-v", "⌘V", "v", []string{"cmd"}},
						{"cmd-z", "⌘Z", "z", []string{"cmd"}},
						{"cmd-w", "⌘W", "w", []string{"cmd"}},
					}
					if r.remoteDesktopHostPlatform(st) == "windows" {
						win := r.remoteDesktopModifierLabel(st, tx, "cmd")
						ctrl := r.remoteDesktopModifierLabel(st, tx, "ctrl")
						shift := r.remoteDesktopModifierLabel(st, tx, "shift")
						quick = []quickShortcut{
							{"win-l", win + "+L", "l", []string{"cmd"}},
							{"ctrl-c", ctrl + "+C", "c", []string{"ctrl"}},
							{"ctrl-v", ctrl + "+V", "v", []string{"ctrl"}},
							{"ctrl-z", ctrl + "+Z", "z", []string{"ctrl"}},
							{"ctrl-w", ctrl + "+W", "w", []string{"ctrl"}},
							{"task-manager", ctrl + "+" + shift + "+Esc", "escape", []string{"ctrl", "shift"}},
						}
					}
					for _, sc := range quick {
						item := sc
						renderCapBtn("rd-kb-"+item.id, item.lbl, 40, false, false, func() {
							kit.PlayTouchHapticLight(c)
							r.remoteDesktopSendKeyTap(item.key, item.mods...)
							refocusKB()
						})
					}
					renderCapBtn("rd-kb-fn-toggle", "Fn", 36, st.unlockUI.fnKeysOpen, false, func() {
						kit.PlayTouchHapticSelection(c)
						st.unlockUI.fnKeysOpen = !st.unlockUI.fnKeysOpen
						refocusKB()
						r.host.InvalidateAllWindows()
					})
				})

				// Capsule 4: Dismiss keyboard button.
				dis := ui.ButtonBase(c.Key("rd-kb-dismiss")).Size(40, 40).Radius(20).Center().Shrink(0).
					Background(glassBg).Border(0.5, glassBorder).Label(tx.RemoteDesktopHideKeyboard())
				dis.Children(func() { kit.RDKeyboardHideIcon.StandardView(c, ch.fgPrimary) })
				dis.OnClick(func() {
					r.closeMobileSoftKeyboard(c, st)
					r.host.InvalidateAllWindows()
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
