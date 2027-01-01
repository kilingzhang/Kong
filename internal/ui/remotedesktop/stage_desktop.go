package remotedesktop

import (
	"fmt"
	"runtime"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The screen of a computer on a computer: a bar above the picture, in a window
// of its own, in the side panel, or over the whole window.

type rdDesktopStageArgs struct {
	p            kit.Palette
	tx           locales.Messages
	st           *remoteDesktopState
	nativeWindow bool
	embedded     bool
	// paneW is the width of the panel around it, 0 while it is not known.
	paneW              func() float32
	closePanel, popOut func()
}

// rdDarkTheme is the window's theme turned dark: the remote screen is dark in
// either appearance, and its forms and menus follow it.
func (r *Controller) rdDarkTheme() (*ui.Theme, kit.Palette) {
	p := r.host.ThemePalette(true, kit.Colors(true))
	return kit.DarkThemeLike(kit.Theme(), p), p
}

// remoteDesktopDialog shows the computer over the whole window where it has no
// window of its own: on a phone or a tablet, and in tests.
func (r *Controller) remoteDesktopDialog(st *remoteDesktopState) {
	tx, closePanel := r.host.Tx(), func() { r.closeRemoteDesktop(true) }
	if r.remoteDesktopUseMobileStage() {
		r.remoteDesktopMobileStage(tx, st, closePanel)
		return
	}
	ui.Overlay(func() {
		page := ui.Box().Key("remote-desktop").Style(rdCover(), s.Background(s.Hex("#07080C")), s.Overflow(s.Clip)).TabStop(false).FocusRing(false)
		page.Modal()
		page.Focus()
		page.Children(func() { r.renderRDDesktop(rdDesktopStageArgs{tx: tx, st: st, closePanel: closePanel}) })
	})
}

func (r *Controller) remoteDesktopEmbeddedStage(a rdDesktopStageArgs) {
	a.embedded = true
	if r.remoteDesktopUseMobileStage() || kit.IsPhoneWorkspace() && kit.UsesTouchControls() {
		r.renderRDMobileEmbeddedStage(a.tx, a.st, a.paneW, a.closePanel)
		return
	}
	r.renderRDDesktop(a)
}

func (r *Controller) renderRDDesktop(a rdDesktopStageArgs) {
	theme, p := r.rdDarkTheme()
	a.p = p
	st, ch, phone := a.st, remoteDesktopChrome(p), kit.IsPhoneWorkspace()
	live.Sync(func() {
		r.ensureRemoteDesktopDefaultViewMode(phone)
		r.syncRemoteDesktopNativeInteraction()
	})
	page := ui.Themed(theme).Style(rdFill())
	page.Children(func() {
		live.Show(func() bool { return st.appLib.miniMonitor.active }, func() { r.renderRDFloatingPiPStage(a, ch) }, func() {
			keys := func() {
				ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyW, func() { r.DisconnectSession(st.connMeta.sessionKey, true) })
			}
			if a.embedded {
				// The rest of the window has keys of its own.
				ui.Show(page.FocusWithin, keys)
			} else {
				keys()
				// While the user works on the computer, Escape is for it.
				live.Show(func() bool { return !st.inControl() }, func() { ui.Shortcut(0, ui.KeyEscape, func() { r.handleRDEscape(a) }) })
			}
			r.renderRDDesktopStage(a, ch)
		})
	})
}

func (r *Controller) renderRDDesktopStage(a rdDesktopStageArgs, ch rdChromePalette) {
	c, st := ui.Current(), a.st
	b := rdBar{rdDesktopStageArgs: a, ch: ch, fit: live.Memo(func() rdBarFit { return r.barFit(a, c.Size().Get().Width) })}
	shows := func() bool { return st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady }
	gap := s.GapX(func() float32 { return b.fit().gap })
	height, right := float32(40), float32(12)
	if a.embedded {
		height, right = 36, 8
	}
	ui.Column().Key("rd-desktop-root").Style(rdFill(), s.Background(ch.stageBg)).Children(func() {
		ui.Row().Key("rd-desktop-bar").Style(s.Width(s.Fill), s.Height(height), s.NoShrink(true), s.PaddingLeft(func() float32 { return b.fit().left }), s.PaddingRight(right), gap,
			s.Background(ch.barBg), s.BorderWidth(0, 0, .5, 0), s.BorderColor(ch.pillBorder)).Children(func() {
			r.renderRDInfoPill(b)
			live.Show(func() bool { return shows() && len(st.displays)+len(st.windows) > 0 }, func() { r.renderRDTargetPill(b) })
			room := ui.Box().Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(func() float32 {
				if a.embedded || b.fit().tight {
					return 4
				}
				return 12
			}))
			if a.nativeWindow {
				room.DragWindow()
			}
			live.Show(shows, func() {
				if !a.embedded {
					r.renderRDActions(b)
					return
				}
				across := ui.NewScrollState()
				rdAcross("rd-embedded-actions-scroll").Style(s.Height(s.Fill), s.Shrink(1), s.MinWidth(0)).TrackScroll(across).
					OnScroll(func(ev ui.ScrollEvent) bool { return rdWheelAcross(across, ev) }).Children(func() {
					ui.Row().Style(s.Height(s.Fill), gap).Children(func() { r.renderRDActions(b) })
				})
			})
			r.renderRDWindowButtons(b)
		})
		ui.Column().Key("rd-desktop-stage-wrap").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
			r.renderDesktopMainStage(a.p, ch, a.tx, st, false, a.closePanel)
			r.renderRDLockScreenBanner(ch, st, 14)
		})
		r.renderRDUnlockModal(a.p, ch, st)
	})
}

// rdWheelAcross has a wheel that only turns up and down move what scrolls
// sideways.
func rdWheelAcross(across *ui.ScrollState, ev ui.ScrollEvent) bool {
	if ev.Mods&ui.Shift != 0 || across.MaxX() <= .5 || ev.DY == 0 || kit.AbsF(ev.DY) <= kit.AbsF(ev.DX) {
		return false
	}
	to := max(0, min(across.MaxX(), across.X()+ev.DY))
	if to == across.X() {
		return false
	}
	across.ScrollTo(to, 0)
	return true
}

// handleRDEscape leaves full screen. It never ends a live screen in its own
// window, only an attempt that has not got that far.
func (r *Controller) handleRDEscape(a rdDesktopStageArgs) {
	st := a.st
	shown := st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady || st.residency.reconnecting
	switch {
	case a.nativeWindow && r.host.IsDedicatedFullScreen():
		r.host.ToggleDedicatedFullScreen()
	case a.nativeWindow && shown:
	case a.closePanel != nil:
		a.closePanel()
	}
}

// videoText says how the picture comes, as "H264 · 60 fps".
func (st *remoteDesktopState) videoText(tx locales.Messages) string {
	var parts []string
	if codec := strings.ToUpper(string(st.codec)); codec != "" {
		parts = append(parts, codec)
		if st.isAppleShare() && st.apple != nil && st.apple.hpStatus.Active && st.apple.hpStatus.Stripes > 1 {
			parts = append(parts, tx.RemoteDesktopAppleShareStripes(st.apple.hpStatus.Stripes))
		}
	}
	fps := st.decoder.measuredFPS
	if fps <= 0 {
		fps = st.decoder.streamFPS
	}
	if fps > 0 {
		parts = append(parts, fmt.Sprintf("%d fps", fps))
	}
	if len(parts) == 0 && st.isAppleShare() {
		return "Apple RFB"
	}
	return strings.Join(parts, " · ")
}

func (r *Controller) renderDesktopInfoFigures(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	line := func(label string, value func() string) {
		value = live.Of(value)
		ui.Show(func() bool { return value() != "" }, func() {
			ui.Row().Style(s.Width(s.Fill)).Children(func() {
				ui.Text(label).Style(s.Grow(1), s.FontSize(kit.FontCaption), s.TextColor(ch.fgMuted), s.SingleLine(true))
				ui.Text(value).Style(rdWords(kit.FontLabel, kit.WeightMedium, ch.fgPrimary), s.FontFeatures("tnum"))
			})
		})
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(5), s.Radius(9), s.Background(ch.pillBg), rdRim(ch.pillBorder)).Children(func() {
		line(tx.RemoteDesktopMetricRoute(), func() string { return r.remoteDesktopRouteSummary(tx) })
		line(tx.RemoteDesktopMetricVideo(), func() string { return st.videoText(tx) })
		line(tx.RemoteDesktopMetricResolution(), func() string {
			if st.decoder.frameW <= 0 || st.decoder.frameH <= 0 {
				return ""
			}
			return fmt.Sprintf("%d × %d", st.decoder.frameW, st.decoder.frameH)
		})
		line(tx.RemoteDesktopMetricTraffic(), func() string {
			if st.viewportHUD.txBytes == 0 && st.viewportHUD.rxBytes == 0 {
				return ""
			}
			return "↑ " + kit.FormatBytesIEC(st.viewportHUD.txBytes) + " · ↓ " + kit.FormatBytesIEC(st.viewportHUD.rxBytes)
		})
	})
}

// renderRDQuality chooses how sharp the picture is, and how often it changes.
func (r *Controller) renderRDQuality(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, tall bool) {
	quality := func(id, label string) rdChoice {
		return rdChoice{key: "rd-qual-" + id, label: label, on: func() bool { return st.quality == id || st.quality == "" && id == rdQualityHigh }, pick: func() {
			st.closeMenus()
			r.remoteDesktopSetQuality(id)
		}}
	}
	rate := func(fps int) rdChoice {
		return rdChoice{key: fmt.Sprintf("rd-fps-%d", fps), label: fmt.Sprintf("%d fps", fps), on: func() bool { return remoteDesktopEffectiveMaxFPS(st.decoder.targetFPS) == fps }, pick: func() {
			st.closeMenus()
			r.remoteDesktopSetFPS(fps)
		}}
	}
	rdChoices(ch, tall, tx.RemoteDesktopQualityLabel(), quality(rdQualityHigh, tx.RemoteDesktopQualityHigh()), quality(rdQualityBalanced, tx.RemoteDesktopQualityBalanced()),
		quality(rdQualityLow, tx.RemoteDesktopQualityLow()))
	rdChoices(ch, tall, tx.RemoteDesktopFrameRateLabel(), rate(rdFPS60), rate(rdFPS120), rate(rdFPS144))
}

// renderDesktopInfoCustomize chooses the buttons of the bar.
func (r *Controller) renderDesktopInfoCustomize(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	open := func() bool { return st.appShot.toolbarCustomOpen }
	ui.ButtonBase().Key("rd-info-customize-toggle").Label(tx.RemoteDesktopCustomizeToolbar()).Expanded(live.Of(open)).Style(s.Width(s.Fill), s.Height(26), s.Padding(0, 6), s.Radius(7), s.Gap(6),
		s.Align(s.Center), kit.Hovered(s.Background(ch.pillHover))).
		OnClick(func() { st.appShot.toolbarCustomOpen = !st.appShot.toolbarCustomOpen }).Children(func() {
		kit.RDSlidersIcon.StandardView(ch.fgMuted).Style(s.NoShrink(true))
		ui.Text(tx.RemoteDesktopCustomizeToolbar()).Style(s.Grow(1), rdWords(kit.FontLabel, kit.WeightMedium, ch.fgPrimary))
		live.Show(open, func() { kit.RDChevronUpIcon.StandardView(ch.fgMuted) }, func() { kit.RDChevronDownIcon.StandardView(ch.fgMuted) })
	})
	live.Show(open, func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(4, 6), s.Gap(2), s.Radius(8), s.Background(ch.pillBg)).Children(func() {
			for _, item := range []struct{ id, label string }{
				{"scale", tx.RemoteDesktopToolbarScale()},
				{"zoom_mode", tx.RemoteDesktopToolbarZoomMode()},
				{"pointer_lock", tx.RemoteDesktopToolbarPointerLock()},
				{"audio", tx.RemoteDesktopToolbarAudio()},
				{"privacy", tx.RemoteDesktopPrivacyTitle()},
				{"clipboard", tx.RemoteDesktopToolbarClipboard()},
				{"commands", tx.RemoteDesktopToolbarCommands()},
				{"mini_monitor", tx.RemoteDesktopMiniMonitor()},
				{"debug", tx.RemoteDesktopToolbarDebug()},
			} {
				rdSwitch{
					key: "rd-tb-vis-" + item.id, label: item.label, on: func() bool { return !r.host.IsToolbarItemHidden(item.id) },
					toggle: func() { r.host.ToggleToolbarItemHidden(item.id) },
				}.render(ch)
			}
		})
	})
}

func (r *Controller) renderDesktopInfoMenu(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, anchor ui.Element) {
	r.rdBarMenu(ch, anchor, rdBarMenu{key: "rd-info-sheet", title: tx.RemoteDesktopConnectionInfo(), open: &st.menusA.infoMenuOpen, width: 284, pad: 12, gap: 10, scrolls: true}, func(bool) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			kit.WSRemoteDesktopIcon.StandardView(ch.accent).Style(s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text(live.Of(func() string { return st.label })).Style(rdWords(kit.FontBody, kit.WeightStrong, ch.fgPrimary), s.Ellipsis("…"))
				ui.Text(live.Of(func() string { return r.remoteDesktopRouteSummary(tx) })).Style(s.FontSize(kit.FontCaption), s.TextColor(ch.fgMuted), s.SingleLine(true))
			})
			state, col := live.Two(func() (string, s.Color) {
				switch {
				case st.leaseID != "" && st.hasVisualFrameReady():
					return tx.RemoteDesktopControlling(), ch.emerald
				case st.leaseID != "" || st.phase == remoteDesktopStreaming && !st.hasVisualFrameReady():
					return tx.RemoteDesktopConnecting(), ch.amber
				}
				return tx.RemoteDesktopWatching(), ch.info
			})
			ui.Text(state).Style(rdWords(kit.FontCaption, kit.WeightStrong, col))
		})
		r.renderDesktopInfoFigures(ch, tx, st)
		r.renderRDConnectionMode(ch, tx, st, false)

		apple := live.Of(st.isAppleShare)
		ui.Show(func() bool { return !apple() }, func() { r.renderRDQuality(ch, tx, st, false) })
		rdLine(ch)
		set := func(key, label string, on func() bool, toggle func()) {
			rdSwitch{key: key, label: label, on: on, toggle: toggle}.render(ch)
		}
		after := func(do func()) func() {
			return func() {
				st.closeMenus()
				do()
			}
		}
		live.Show(func() bool { return apple() && st.appleShareSupportsAudio() || !apple() && st.target.Kind == "display" }, func() {
			set("rd-info-audio", tx.RemoteDesktopAudioLabel(), func() bool { return st.avDisplay.audioEnabled }, r.remoteDesktopToggleAudio)
		})
		live.Show(func() bool { return !apple() && st.target.Kind == "display" }, func() {
			set("rd-info-hdr", tx.RemoteDesktopHDR(), func() bool { return st.avDisplay.hdrEnabled }, after(r.remoteDesktopToggleHDR))
			set("rd-info-chroma444", tx.RemoteDesktopChroma444(), func() bool { return st.avDisplay.chroma444Enabled }, after(r.remoteDesktopToggleChroma444))
		})
		ui.Show(apple, func() { r.renderRDAppleShareControls(ch, tx, st) })
		set("rd-info-bg-fullfps", tx.RemoteDesktopKeepBackgroundFullFPS(), r.host.KeepBackgroundFullFPS, func() {
			r.host.SetKeepBackgroundFullFPS(!r.host.KeepBackgroundFullFPS())
			r.applySessionResidencyTier(st)
		})
		r.renderDesktopInfoCustomize(ch, tx, st)
		rdLine(ch)

		// What helps when the picture has a problem.
		ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Show(func() bool { return !apple() }, func() {
				if runtime.GOOS == "darwin" {
					live.Show(func() bool { return st.codec.IsVideo() && st.phase == remoteDesktopStreaming }, func() {
						rdMenuBtn("rd-native-pip-btn", ch, tx.RemoteDesktopSystemPiP(), func() bool { return st.svc == nil }, after(r.remoteDesktopStartPiP))
					})
				}
				rdMenuBtn("rd-info-keyframe", ch, tx.RemoteDesktopKeyframeRefresh(), func() bool { return st.stream == nil }, after(func() {
					if stream := st.stream; stream != nil {
						go func() { _ = stream.RequestKeyframe() }()
					}
				}))
			})
			rdMenuBtn("rd-info-reconnect", ch, tx.RemoteDesktopReconnect(), nil, after(r.remoteDesktopRetryConnect))
		})
	})
}

func (r *Controller) renderDesktopTargetMenu(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, anchor ui.Element) {
	heading := func(words func() string) ui.Element {
		return ui.Text(live.Of(words)).Style(s.Padding(2, 6), s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(ch.fgFaint))
	}
	parts := func() { ui.Box().Style(s.Height(.5), s.Margin(4), s.Background(ch.pillBorder)) }
	displays, windows := live.Two(func() (bool, bool) { return len(st.displays) > 0, len(st.windows) > 0 })
	r.rdBarMenu(ch, anchor, rdBarMenu{key: "rd-target-sheet", title: tx.RemoteDesktopDisplays(), open: &st.menusA.targetMenuOpen, width: 280, tallest: 368, pad: 8, gap: 4, scrolls: true}, func(bool) {
		ui.Show(displays, func() {
			heading(live.Just(tx.RemoteDesktopDisplays()))
			r.renderRDDisplayRows(ch, tx, st)
		})
		live.Show(func() bool { return rdPicksMode(st) }, func() {
			parts()
			ui.Row().Style(s.Width(s.Fill), s.Padding(2, 6)).Children(func() {
				heading(live.Just(tx.RemoteDesktopResolution())).Style(s.Grow(1), s.Padding(0))
				r.renderRDModeReset(ch, tx, st, kit.FontMicro)
			})
			r.renderRDModeRows(ch, st)
		})
		ui.Show(windows, func() {
			ui.Show(displays, parts)
			heading(func() string { return rdWindowsTitle(tx, st) })
			r.renderRDWindowRows(ch, tx, st)
		})
		ui.Show(func() bool { return !displays() && !windows() }, func() {
			ui.Text(tx.RemoteDesktopNoTargets()).Style(s.Padding(8), s.FontSize(kit.FontLabel), s.TextColor(ch.fgMuted))
		})
	})
}
