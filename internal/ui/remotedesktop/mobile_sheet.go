package remotedesktop

import (
	"fmt"
	"runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The sheet with all the settings of a computer's screen on a phone or a
// tablet.

func (r *Controller) renderMobileControlSheet(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	kit.Dialog(live.Field(func() *bool { return &st.menusA.mobileSheetOpen }), kit.DialogOpts{
		Key: "rd-mobile-control-sheet", Title: tx.RemoteDesktopPhoneAllSettings(), Width: 520, Radius: 22, Ground: ch.popBg, Edge: ch.popBorder,
		Top: 12, Side: 16, Bottom: 16, Gap: 14, Shade: .45, Shadow: s.BoxShadow{Y: -12, Blur: 36, Color: s.RGBA(0, 0, 0, 0.6)}, Head: 68, Shut: st.closeMenus,
	}, func(panel ui.Element, room kit.DialogRoom) {
		if !room.Sheet {
			panel.Style(s.MaxHeight(s.Percent(78)))
			ui.Box().Style(rdSize(36, 4), s.AlignSelf(s.Center), s.NoShrink(true), s.Radius(2), s.Background(rdWhite.Alpha(.22)))
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
			kit.WSRemoteDesktopIcon.StandardView(ch.accent).Style(s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text(live.Of(func() string { return st.label })).Style(rdWords(kit.FontHeading, kit.WeightStrong, ch.fgPrimary), s.Ellipsis("…"))
				ui.Text(live.Of(func() string {
					route, picture := r.remoteDesktopRouteSummary(tx), r.remoteDesktopTelemetrySummary(tx)
					if picture == "" {
						return route
					}
					return route + " · " + picture
				})).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(ch.fgMuted), s.SingleLine(true), s.Ellipsis("…"))
			})
			ui.ButtonBase().Key("rd-mobile-sheet-close").Label(tx.RemoteDesktopClose()).Style(rdSize(34, 34), s.Radius(17), rdCenter(), s.NoShrink(true), s.Background(ch.pillBg)).
				OnClick(st.closeMenus).Children(func() { kit.CloseIcon.StandardView(ch.fgPrimary) })
		})
		ui.ScrollView().Key("rd-mobile-sheet-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MaxHeight(func() float32 { return max(220, room.Height()) })).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
				screen := live.Of(func() bool { return st.target.Kind == "display" })
				r.renderRDConnectionMode(ch, tx, st, true)
				live.Show(st.isAppleShare, func() { r.renderRDAppleShareControls(ch, tx, st) }, func() {
					live.Show(func() bool { return r.remoteDesktopIsAppMode(st) }, func() { r.renderSheetApps(ch, tx, st) })
				})
				ui.Show(screen, func() { r.renderSheetControl(ch, tx, st) })
				live.Show(func() bool { return !st.isAppleShare() }, func() { r.renderRDQuality(ch, tx, st, true) })
				ui.Show(screen, func() { r.renderSheetPointer(ch, tx, st) })
				r.renderSheetTargets(ch, tx, st)
				r.renderSheetQuickInputs(ch, tx, st)
				live.Show(func() bool { return st.status.RemoteDesktopControl && !st.isAppleShare() }, func() { r.renderSheetSecurity(ch, tx, st) })
				r.renderSheetTiles(ch, tx, st)
			})
		})
	})
}

// rdSheetPart is a part of the sheet under its heading.
func rdSheetPart(ch rdChromePalette, title string, gap float32, content func()) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(gap)).Children(func() {
		rdSheetHeading(ch, title)
		content()
	})
}

func rdSheetHeading(ch rdChromePalette, title string) ui.Element {
	return ui.Text(title).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(ch.fgMuted))
}

// takesControl reports whether a phone's fingers reach the computer.
func (st *remoteDesktopState) takesControl() bool {
	return st.inControl() && st.target.Kind == "display"
}

// renderSheetApps sets how large the text of apps is where the phone has not
// chosen for one of them, and puts back the windows it moved.
func (r *Controller) renderSheetApps(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	var sizes []rdChoice
	for step := range 5 {
		label := "0"
		if step > 0 {
			label = fmt.Sprintf("+%d", step)
		}
		sizes = append(sizes, rdChoice{key: fmt.Sprintf("rd-def-zoom-%d", step), label: label, on: func() bool { return rdEffectiveDefaultZoom(st) == step }, pick: func() { r.remoteDesktopSetDefaultZoom(step) }})
	}
	rdChoices(ch, true, tx.RemoteDesktopAppDefaultTextSize(), sizes...)
	live.Show(func() bool { return st.appLib.appModeUsed }, func() {
		rdTile{key: "rd-m-app-restore-all", icon: kit.RefreshIcon, label: tx.RemoteDesktopAppRestoreWindows(), press: func() { r.remoteDesktopRestoreAppWindows(true) }}.render(ch, st)
	})
}

// renderSheetControl chooses how the fingers work the computer, if at all.
func (r *Controller) renderSheetControl(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	hands := func(trackpad bool) func() {
		return func() {
			st.cursorClip.trackpadMode = trackpad
			if st.leaseID == "" {
				r.remoteDesktopAcquireControl()
			}
		}
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		rdChoices(ch, true, tx.RemoteDesktopControlMode(),
			rdChoice{key: "rd-mode-trackpad", label: tx.RemoteDesktopTrackpad(), on: func() bool { return st.takesControl() && st.cursorClip.trackpadMode }, pick: hands(true)},
			rdChoice{key: "rd-mode-direct", label: tx.RemoteDesktopDirectTouch(), on: func() bool { return st.takesControl() && !st.cursorClip.trackpadMode }, pick: hands(false)},
			rdChoice{key: "rd-mode-view", label: tx.RemoteDesktopViewOnly(), on: func() bool { return st.leaseID == "" }, pick: func() {
				if st.leaseID != "" {
					r.remoteDesktopReleaseControl()
				}
			}})
		ui.Text(live.Of(func() string {
			if st.cursorClip.trackpadMode {
				return tx.RemoteDesktopTouchHintTrackpad()
			}
			return tx.RemoteDesktopTouchHintDirect()
		})).Style(s.FontSize(kit.FontCaption), s.TextColor(ch.fgFaint))
	})
}

func (r *Controller) renderSheetPointer(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	size := func(key, label string, scale float64) rdChoice {
		return rdChoice{key: key, label: label, on: func() bool {
			now := remoteDesktopEffectiveCursorScale(st.cursorClip.cursorScale)
			return now >= scale-.25 && now < scale+.25
		}, pick: func() { r.remoteDesktopSetCursorScale(scale) }}
	}
	rdChoices(ch, true, tx.RemoteDesktopCursorScale(), size("rd-mc-1x", "1×", 1), size("rd-mc-15x", "1.5×", 1.5), size("rd-mc-2x", "2×", 2))
}

func (r *Controller) renderSheetTargets(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	live.Show(func() bool { return !st.isAppleShare() && len(st.displays)+len(st.windows) > 0 }, func() {
		rdSheetPart(ch, tx.RemoteDesktopDisplays(), 6, func() {
			r.renderRDDisplayRows(ch, tx, st)
			live.Show(func() bool { return len(st.windows) > 0 }, func() {
				ui.Text(live.Of(func() string { return rdWindowsTitle(tx, st) })).Style(s.MarginTop(6), s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(ch.fgFaint))
				r.renderRDWindowRows(ch, tx, st)
			})
		})
	})
	live.Show(func() bool { return rdPicksMode(st) }, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Width(s.Fill)).Children(func() {
				rdSheetHeading(ch, tx.RemoteDesktopResolution()).Style(s.Grow(1))
				r.renderRDModeReset(ch, tx, st, kit.FontCaption).Style(s.Padding(4, 8))
			})
			r.renderRDModeRows(ch, st)
		})
	})
}

// renderSheetQuickInputs offers the user's own texts, typed on the computer by
// one tap.
func (r *Controller) renderSheetQuickInputs(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	live.Show(func() bool { return st.takesControl() && len(r.host.QuickInputs()) > 0 }, func() {
		rdSheetPart(ch, tx.RemoteDesktopQuickInput(), 6, func() {
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
				live.Each(r.host.QuickInputs, func(item QuickInput) string { return item.ID }, func(id string, item func() QuickInput) {
					label := live.Of(func() string { return kit.FirstNonEmptyString(item().Label, item().Text) })
					ui.ButtonBase().Key("rd-m-qi-"+id).Label(label).Style(s.Height(34), s.Padding(0, 12), s.Radius(17), rdCenter(), s.Background(ch.pillBg), rdRim(ch.pillBorder),
						rdInk(kit.FontLabel, kit.WeightMedium, ch.fgPrimary)).
						OnClick(func() {
							kit.PlayTouchHapticLight()
							st.closeMenus()
							r.remoteDesktopDispatchVirtualText(item().Text)
						}).Children(func() { rdLabel(label).Style(s.MaxWidth(160)) })
				})
			})
		})
	})
}

// renderSheetSecurity sets how the computer locks, unlocks and covers itself.
func (r *Controller) renderSheetSecurity(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	busy := live.Of(func() bool { return st.unlockUI.unlockBusy })
	button := func(key, label string, pad, round float32, look s.Attr, press func()) {
		ui.ButtonBase().Key(key).Label(label).Disabled(busy).Style(s.Height(32), s.Padding(0, pad), s.Radius(round), rdCenter(), s.NoShrink(true), look).
			OnClick(func() {
				kit.PlayTouchHapticSelection()
				press()
			}).Children(func() { rdLabel(label) })
	}
	password := func() {
		st.closeMenus()
		r.remoteDesktopOpenUnlockModal("configure")
	}
	toggle := func(o rdSecuritySwitch, held func() bool) {
		rdSheetLine(ch)
		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Text(o.label).Style(s.Grow(1), s.FontSize(kit.FontBody), s.TextColor(ch.fgPrimary), s.SingleLine(true), s.Ellipsis("…"))
			on := live.Copy(o.on)
			kit.SettingsSwitch(on).Key("rd-m-" + o.key).Label(o.label).Disabled(held).OnChange(func() { o.set(on.Peek()) })
		})
	}
	rdSheetPart(ch, r.hostText("SecuritySection"), 8, func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(10), s.Radius(12), s.Background(ch.pillBg)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(r.hostText("AutoUnlock")).Style(rdWords(kit.FontBody, kit.WeightStrong, ch.fgPrimary))
					ui.Text(live.Of(func() string {
						if st.status.AutoUnlockEnabled && st.status.AutoUnlockPasswordSet {
							return r.hostText("AutoUnlockReady")
						}
						return r.hostText("AutoUnlockDetail")
					})).Style(s.FontSize(kit.FontCaption), s.TextColor(ch.fgMuted), s.SingleLine(true), s.Ellipsis("…"))
				})
				live.Show(func() bool { return st.status.AutoUnlockEnabled }, func() {
					quiet := func(col s.Color) s.Attr {
						return s.Of(s.Background(ch.pillHover), rdInk(kit.FontLabel, kit.WeightMedium, col))
					}
					button("rd-m-autounlock-edit", r.hostText("UnlockPasswordEdit"), 11, 9, quiet(ch.fgPrimary), password)
					button("rd-m-autounlock-off", r.hostText("AutoUnlockDisable"), 11, 9, quiet(ch.fgMuted), func() {
						off := false
						r.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{AutoUnlockEnabled: &off})
					})
				}, func() {
					button("rd-m-autounlock-enable", r.hostText("AutoUnlockEnable"), 14, 8, s.Of(s.Background(ch.accent), rdInk(kit.FontBody, kit.WeightStrong, rdWhite)), password)
				})
			})
			autoLock, keepAwake := r.securitySwitches(st)
			toggle(autoLock, busy)
			live.Show(func() bool { return rdCoverMode(st) != "" }, func() {
				toggle(rdSecuritySwitch{key: "autocover", label: tx.RemoteDesktopPhoneAutoCover(), on: r.host.AutoCover, set: r.host.SetAutoCover}, live.Just(false))
			})
			toggle(keepAwake, busy)
		})
	})
}

// rdTile is one thing to do, as large as a finger. It puts the sheet away.
type rdTile struct {
	key, label string
	icon       kit.IconRef
	off        func() bool
	press      func()
}

func (o rdTile) render(ch rdChromePalette, st *remoteDesktopState) {
	live.Else(&o.off, false)
	ui.ButtonBase().Key(o.key).Label(o.label).Disabled(live.Of(o.off)).Style(s.Grow(1), s.MinWidth(0), s.Height(44), s.Padding(0, 14), s.Radius(12), s.Gap(8), s.Align(s.Center), s.Justify(s.Start),
		s.Background(ch.pillBg), rdInk(kit.FontBody, kit.WeightMedium, ch.fgPrimary), s.Pressed(s.Background(ch.pillHover)), s.Disabled(s.TextColor(ch.fgFaint))).
		OnClick(func() {
			st.closeMenus()
			o.press()
		}).Children(func() {
		o.icon.StandardView(s.Color{}).Style(s.NoShrink(true))
		rdLabel(o.label).Style(s.Shrink(1), s.MinWidth(0))
	})
}

// rdTileScale is what the tile for the picture's size does next.
type rdTileScale uint8

const (
	rdScaleActual rdTileScale = iota
	rdScaleReading
	rdScaleFit
)

// rdSheetPicture is what the picture's two tiles follow.
type rdSheetPicture struct {
	scale rdTileScale
	inApp bool
}

func (r *Controller) renderSheetTiles(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	row := func(tiles ...rdTile) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			for _, t := range tiles {
				t.render(ch, st)
			}
		})
	}
	watching := func() bool { return !st.takesControl() }
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		live.Show(func() bool { return st.target.Kind == "display" && !st.isAppleShare() }, func() {
			row(rdTile{key: "rd-m-hdr", icon: kit.RDHDRIcon, label: tx.RemoteDesktopHDR(), press: r.remoteDesktopToggleHDR},
				rdTile{key: "rd-m-chroma444", icon: kit.RDChroma444Icon, label: tx.RemoteDesktopChroma444(), press: r.remoteDesktopToggleChroma444})
			if runtime.GOOS == "ios" {
				live.From(func() bool { return st.appShot.pipActive }, func(on bool) {
					label := tx.RemoteDesktopPiP()
					if on {
						label = tx.RemoteDesktopPiPActive()
					}
					row(rdTile{key: "rd-m-pip", icon: kit.RDPiPIcon, label: label, off: func() bool { return st.phase != remoteDesktopStreaming }, press: r.remoteDesktopStartPiP})
				})
			}
		})
		row(rdTile{key: "remote-desktop-sync-clipboard", icon: kit.RDClipboardIcon, label: tx.RemoteDesktopSyncClipboard(), off: watching, press: r.remoteDesktopSyncClipboardToHost},
			rdTile{key: "rd-mobile-pull-clip", icon: kit.RDClipboardIcon, label: tx.RemoteDesktopPullClipboard(), off: func() bool { return !st.hasActiveStreamOrApple() }, press: r.remoteDesktopPullClipboardFromHost})
		live.Show(func() bool { return r.remoteDesktopHostPlatform(st) != "windows" }, func() {
			row(rdTile{key: "rd-m-spotlight", icon: kit.RDCommandIcon, label: tx.RemoteDesktopCmdSpotlight(), off: watching, press: func() { r.remoteDesktopSendKeyTap("space", "cmd") }})
		})
		row(rdTile{key: "rd-m-zoom-mode", icon: kit.RDZoomInIcon, label: tx.RemoteDesktopZoomMode(), press: func() { r.toggleZoomMode(st) }},
			rdTile{key: "rd-m-debug", icon: kit.RDGaugeIcon, label: tx.RemoteDesktopDebugPanel(), press: func() { toggleFigures(st) }})
		live.From(func() rdSheetPicture {
			now := rdSheetPicture{inApp: r.remoteDesktopIsAppMode(st) && st.appLib.activeAppWindow != nil && !st.appLib.appModeHome}
			switch {
			case st.phone.lookKey != "" && st.viewportHUD.scaleActual:
				now.scale = rdScaleReading
			case st.phone.lookKey == "" && st.zoom > 1.01:
				now.scale = rdScaleFit
			}
			return now
		}, func(now rdSheetPicture) {
			size := rdTile{key: "rd-m-scale", icon: kit.RDScaleFitIcon, press: r.remoteDesktopToggleScale}
			switch now.scale {
			case rdScaleReading:
				size.label = tx.RemoteDesktopPhoneReadingSize()
			case rdScaleFit:
				size.label = tx.RemoteDesktopFitWindow()
			default:
				size.icon, size.label = kit.RDScaleActualIcon, tx.RemoteDesktopActualSize()
			}
			shot := rdTile{key: "remote-desktop-snapshot", icon: kit.RDTargetIcon, label: tx.RemoteDesktopSnapshot(), off: func() bool { return st.busy }, press: func() { r.startRemoteDesktopTarget(st.target, true) }}
			if now.inApp {
				shot.key, shot.label, shot.press = "rd-m-shot", tx.RemoteDesktopAppSnapshot(), r.remoteDesktopTakeLosslessSnapshot
			}
			row(size, shot)
		})
		row(rdTile{key: "rd-m-reconnect", icon: kit.RefreshIcon, label: tx.RemoteDesktopReconnect(), press: r.remoteDesktopRetryConnect})
	})
}
