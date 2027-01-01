package remotedesktop

import (
	"cmp"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/remoteview"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func (r *Controller) renderDesktopClipboardPopover(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, anchor ui.Element) {
	r.rdBarMenu(ch, anchor, rdBarMenu{key: "rd-clip-sheet", title: tx.RemoteDesktopClipboard(), open: &st.menusA.clipMenuOpen, width: 240, pad: 10, gap: 8}, func(bool) {
		rdSmallHeading(ch, tx.RemoteDesktopClipboard())
		rdSwitch{
			key: "rd-clip-auto-toggle", label: tx.RemoteDesktopClipboardAutoSync(), tall: true,
			on:     func() bool { return !st.cursorClip.clipboardSyncDisabled },
			toggle: func() { st.cursorClip.clipboardSyncDisabled = !st.cursorClip.clipboardSyncDisabled },
		}.render(ch)
		rdLine(ch)
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			rdMenuBtn("rd-clip-send", ch, tx.RemoteDesktopSyncClipboard(), func() bool { return st.leaseID == "" || st.target.Kind != "display" }, func() {
				st.menusA.clipMenuOpen = false
				r.remoteDesktopSyncClipboardToHost()
			})
			rdMenuBtn("rd-clip-pull", ch, tx.RemoteDesktopPullClipboard(), func() bool { return !st.hasActiveStreamOrApple() }, func() {
				st.menusA.clipMenuOpen = false
				r.remoteDesktopPullClipboardFromHost()
			})
		})
	})
}

// rdBarMenu is a menu of the bar, which a phone shows as a sheet.
type rdBarMenu struct {
	key             string
	title           string
	open            *bool
	width, pad, gap float32
	// scrolls is set for one that may be taller than the window, or than
	// tallest where that is given.
	scrolls bool
	tallest float32
}

func (r *Controller) rdBarMenu(ch rdChromePalette, anchor ui.Element, o rdBarMenu, content func(sheet bool)) {
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key: o.key, Open: live.Field(func() *bool { return o.open }), Title: o.title, SheetBg: ch.popBg, BorderCol: ch.popBorder, Place: rdUnderBar,
	}, func(panel ui.Element, sheet bool) {
		body := func(box ui.Element, pad s.Attr) {
			box.Style(s.Width(s.Fill), s.Gap(o.gap), s.NoShrink(true), pad).Children(func() { content(sheet) })
		}
		if !sheet {
			panel.Style(rdMenuPanel(ch, o.width))
			if o.tallest > 0 {
				panel.Style(s.MaxHeight(o.tallest))
			}
		}
		switch {
		case !o.scrolls && sheet:
			body(ui.Column(), s.Padding(2, 0, 8, 0))
		case !o.scrolls:
			panel.Children(func() { body(ui.Column(), s.Padding(o.pad)) })
		case sheet:
			ui.ScrollView().Key(o.key+"-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() { body(ui.Column(), s.Padding(2, 0, 8, 0)) })
		default:
			panel.Children(func() {
				ui.ScrollView().Key(o.key+"-scroll").Style(s.Width(s.Fill), s.Shrink(1), s.MinHeight(0)).Children(func() { body(ui.Column(), s.Padding(o.pad)) })
			})
		}
	})
}

// rdNotice is what stands in place of a picture that does not come.
type rdNotice struct {
	title, detail func() string
	retry, close  func()
}

// renderDesktopMainStage shows the computer's picture, or the card that says
// why there is none.
func (r *Controller) renderDesktopMainStage(p kit.Palette, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, phone bool, closePanel func()) {
	live.From(func() remoteDesktopPhase {
		switch st.phase {
		case remoteDesktopReady, remoteDesktopStreaming:
			return remoteDesktopIdle // the picture either way
		}
		return st.phase
	}, func(phase remoteDesktopPhase) {
		notice := func(title, detail string, retry func()) {
			r.renderRDNoticeStage(ch, tx, st, rdNotice{title: live.Just(title), detail: live.Just(detail), retry: retry, close: closePanel})
		}
		switch phase {
		case remoteDesktopConnecting:
			r.renderRDConnectingStage(ch, tx, st, closePanel)
		case remoteDesktopUnsupported:
			notice(tx.RemoteDesktopUnsupported(), "", nil)
		case remoteDesktopNeedsEncryption:
			notice(tx.RemoteDesktopNeedsEncryptionTitle(), tx.RemoteDesktopNeedsEncryptionDetail(), nil)
		case remoteDesktopPermissionNeeded:
			notice(tx.RemoteDesktopPermissionTitle(), tx.RemoteDesktopPermissionDetail(), r.remoteDesktopRetryConnect)
		case remoteDesktopNeedsRestart:
			notice(tx.RemoteDesktopPermissionTitle(), tx.RemoteDesktopNeedsRestart(), r.remoteDesktopRetryConnect)
		case remoteDesktopRemoteDisabled:
			notice(tx.RemoteDesktopRemoteDisabledTitle(), tx.RemoteDesktopRemoteDisabledDetail(), r.remoteDesktopRetryConnect)
		case remoteDesktopNotYours:
			r.renderRDNoticeStage(ch, tx, st, rdNotice{
				title: func() string {
					return tx.DevicesNotYoursFmt(kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), st.label))
				},
				detail: live.Just(tx.RemoteDesktopNotYoursDetail()), retry: r.remoteDesktopRetryConnect, close: closePanel,
			})
		case remoteDesktopAppleShareAuth:
			r.renderRDAppleShareAuthStage(p, ch, tx, st, closePanel)
		case remoteDesktopError:
			r.renderRDNoticeStage(ch, tx, st, rdNotice{
				title:  live.Just(tx.RemoteDesktopTitle()),
				detail: func() string { return kit.FirstNonEmptyString(st.detailText(tx), st.errText) },
				retry:  r.remoteDesktopRetryConnect, close: closePanel,
			})
		default:
			r.renderRDVideoCanvas(ch, tx, st, phone)
		}
	})
}

// rdCardStage centers a card on the remote stage. The card never outgrows its
// space: in a narrow panel or a short window it narrows and scrolls.
func rdCardStage(ch rdChromePalette, key string, maxW float32, look s.Attr, content func()) {
	ui.Column().Key(key).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Padding(16), rdCenter()).Children(func() {
		ui.ScrollView().Key(key+"-card").Style(s.Width(s.Fill), s.MaxWidth(maxW), s.Shrink(1), s.MinHeight(0), s.Radius(16), s.Background(ch.popBg),
			s.BorderWidth(1), s.BorderColor(ch.popBorder), s.Shadow(s.BoxShadow{Y: 20, Blur: 48, Color: s.RGBA(0, 0, 0, 0.45)}), look).Children(content)
	})
}

func (r *Controller) renderRDConnectingStage(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, closePanel func()) {
	// It says what it waits for, and offers to wake a computer that did not
	// wake by itself.
	state := func() (msg string, retry bool) {
		if st.client != nil {
			return tx.RemoteDesktopStageStarting(), false
		}
		if conn, ok := r.host.HostConnSnapshot(st.recordID); ok {
			if away := hostAwayText(tx, conn); away != "" {
				return away, conn.Wake == gateway.WakeFailed
			}
		}
		return tx.RemoteDesktopStageConnecting(), false
	}
	msg, retry := live.Two(state)
	rdCardStage(ch, "rd-connecting-stage", 360, s.Of(s.Padding(24), s.Gap(14), s.Align(s.Center)), func() {
		kit.RenderPixelOrbitSpinner(26, true, kit.Colors(true), kit.MotionContextDisabled())
		ui.Column().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
			ui.Text(live.Of(func() string { return kit.FirstNonEmptyString(st.label, tx.RemoteDesktopTitle()) })).Style(rdWords(kit.FontHeading, kit.WeightStrong, ch.fgPrimary))
			ui.Text(msg).Style(s.FontSize(kit.FontBody), s.TextColor(ch.fgMuted), s.TextAlign(s.Center))
		})
		ui.Row().Style(s.Gap(8)).Children(func() {
			rdStageBtn("rd-connecting-cancel", ch, tx.ServerCancel(), 16, false, closePanel)
			live.Show(retry, func() {
				rdStageBtn("rd-connecting-wake", ch, tx.RemoteDesktopRetry(), 16, true, r.remoteDesktopRetryConnect)
			})
		})
	})
}

func (r *Controller) renderRDNoticeStage(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, o rdNotice) {
	detail := live.Of(o.detail)
	rdCardStage(ch, "remote-desktop-notice", 420, s.Of(s.Padding(22, 24), s.Gap(12), s.Align(s.Start)), func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			kit.WSRemoteDesktopIcon.StandardView(ch.accent).Style(s.NoShrink(true))
			ui.Text(live.Of(o.title)).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(ch.fgPrimary)).Selectable()
		})
		live.Show(func() bool { return detail() != "" }, func() {
			ui.Text(detail).Style(s.FontSize(kit.FontBody), s.LineHeight(1.5), s.TextColor(ch.fgMuted)).Selectable()
		})
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Justify(s.End), s.MarginTop(4)).Children(func() {
			r.renderRDNoticeModeSwitchButton(ch, tx, st)
			if o.close != nil {
				rdStageBtn("rd-notice-close", ch, tx.RemoteDesktopClose(), 14, false, o.close)
			}
			if o.retry != nil {
				rdStageBtn("remote-desktop-retry", ch, tx.RemoteDesktopRetry(), 16, true, o.retry)
			}
		})
	})
}

// rdPicture is what shows the computer: the system's own view, or a bitmap that
// Kong draws, on an upright phone twice.
type rdPicture struct {
	surface remoteview.Surface
	bitmap  *ui.Bitmap
	native  bool // the pictures are of the system's decoder, also where Kong draws them
	twice   bool
}

func (st *remoteDesktopState) picture(twice bool) rdPicture {
	native := st.usesNativeVideoSurface()
	switch {
	case native && st.surface != nil:
		return rdPicture{surface: st.surface, native: true}
	case native && (st.svc != nil || st.decoder.videoBitmap != nil):
		return rdPicture{bitmap: st.decoder.videoBitmap, native: true, twice: twice}
	}
	return rdPicture{bitmap: st.decoder.jpeg, twice: twice}
}

// lastPicture is the picture for the small card, which shows the last one there
// was, of whatever kind, rather than none.
func (st *remoteDesktopState) lastPicture() rdPicture {
	if st.surface != nil && st.usesNativeVideoSurface() {
		return rdPicture{surface: st.surface, native: true}
	}
	return rdPicture{bitmap: cmp.Or(st.decoder.videoBitmap, st.decoder.jpeg, st.appShot.appShotBmp)}
}

func (r *Controller) renderRDPicture(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, view func() ui.Rect) {
	look := func() (rdLookLayout, bool) { at := view(); return r.lookLayout(st, at.W, at.H) }
	live.From(func() rdPicture { _, twice := look(); return st.picture(twice) }, func(pic rdPicture) {
		switch {
		case pic.surface != nil:
			// The system's view takes the pointer, the keys and the fingers by
			// itself; what is drawn after it lies over it.
			ui.NativeView(pic.surface).Style(rdFill())
		case pic.bitmap != nil && pic.twice:
			r.renderLook(st, func() rdLookLayout { lay, _ := look(); return lay }, pic.bitmap)
		case pic.bitmap != nil:
			ui.Image(pic.bitmap).Fit(ui.Contain).Style(rdFill(),
				s.Scale(live.Of(func() float32 { return float32(max(1, st.zoom)) })),
				s.X(live.Of(func() float32 { return float32(st.softKB.panX) * view().W })), s.Y(live.Of(func() float32 { return float32(st.softKB.panY) * view().H })))
		case !pic.native:
			ui.Box().Style(rdFill(), rdCenter()).Children(func() {
				live.Show(func() bool { return st.phase == remoteDesktopReady && !st.busy && st.targetValid() }, func() {
					ui.ButtonBase().Key("remote-desktop-resume").Label(tx.RemoteDesktopRetry()).Style(s.Height(38), s.Padding(0, 18), s.Radius(19), rdCenter(), s.Background(ch.accent),
						rdInk(kit.FontBody, kit.WeightStrong, rdWhite)).
						OnClick(func() { r.startRemoteDesktopTarget(st.target, false) }).Children(func() { rdLabel(tx.RemoteDesktopRetry()) })
				}, func() { rdStarting(ch, tx) })
			})
		}
		if pic.native {
			live.Show(func() bool { return st.hasActiveStreamOrApple() && !st.decoder.hasDecodedFrame && !st.switching }, func() {
				ui.Box().Key("rd-awaiting-frame-overlay").IgnoreInput(true).Style(rdCover(), rdCenter()).Children(func() { rdStarting(ch, tx) })
			})
		}
	})

	// While another screen or quality comes, the last picture stays in view
	// under a shade instead of flashing black.
	live.Show(func() bool { return st.switching }, func() {
		ui.Box().Key("rd-switching-overlay").Style(rdCover(), rdCenter(), s.Background(s.RGBA(0, 0, 0, 0.55))).Children(func() {
			ui.Row().Style(s.Padding(10, 16), s.Gap(10), s.Radius(14), s.Align(s.Center), s.Background(s.RGBA(17, 19, 27, 0.88)), rdRim(ch.pillBorder)).Children(func() {
				kit.RenderPixelOrbitSpinner(16, true, kit.Colors(true), kit.MotionContextDisabled())
				ui.Text(tx.RemoteDesktopSwitching()).Style(rdWords(kit.FontLabel, kit.WeightMedium, ch.fgPrimary))
			})
		})
	}, func() { r.renderRDReconnectingPill(ch, tx, st) })
}

// renderRDTouchMarks shows, over a picture that Kong draws, where a finger that
// works as a trackpad has the pointer, and how long a finger has rested. The
// system's own views draw both themselves.
func renderRDTouchMarks(ch rdChromePalette, st *remoteDesktopState, view func() ui.Rect) {
	still := kit.MotionContextDisabled()
	pointer := func() (x, y float32, ok bool) {
		vp := st.transform(view())
		if vp.frameW <= 0 || vp.frameH <= 0 {
			vp.frameW, vp.frameH = 1920, 1080
		}
		return remoteDesktopPointToView(st.cursorClip.cursorNX, st.cursorClip.cursorNY, vp)
	}
	px, py, seen := live.Three(func() (float32, float32, bool) {
		x, y, ok := pointer()
		return x, y, ok && st.surface == nil && st.cursorClip.trackpadMode && st.leaseID != "" && st.target.Kind == "display"
	})
	live.Show(seen, func() {
		ripple := ui.NewAnimated(1, ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.Linear})
		ui.Watch(live.Of(func() time.Time { return st.leaseInput.lastClickAt }), func(now, was time.Time) {
			if !still && !was.Equal(now) {
				ripple.Jump(0)
				ripple.Set(1)
			}
		})
		ui.Show(func() bool { return ripple.Get() < 1 }, func() {
			ui.Box().Key("rd-cursor-ripple").IgnoreInput(true).Style(s.Position(s.Absolute), s.BorderWidth(1.5), s.Dynamic(func() s.Attr {
				f := ripple.Get()
				ring := 10 + f*14
				return s.Of(s.Left(px()-ring), s.Top(py()-ring), rdSize(ring*2, ring*2), s.Radius(ring), s.BorderColor(ch.accent.Alpha(1-f)))
			}))
		})
		ui.Box().Key("rd-virtual-cursor").IgnoreInput(true).Style(s.Position(s.Absolute), s.Left(func() float32 { return px() - 7 }), s.Top(func() float32 { return py() - 7 }),
			rdSize(14, 14), s.Radius(7), rdCenter(), s.Background(s.RGBA(17, 19, 27, 0.85)), s.BorderWidth(2), s.BorderColor(rdWhite),
			s.Shadow(s.BoxShadow{Y: 2, Blur: 6, Color: s.RGBA(0, 0, 0, 0.7)})).Children(func() { kit.RenderStatusDot(4, ch.accent) })
	})

	if still {
		return
	}
	const holdDelay = 150 * time.Millisecond
	rest := ui.NewAnimated(0, ui.Animation{Delay: holdDelay, Duration: remoteDesktopLongPress - holdDelay, Ease: ui.Linear})
	ui.Watch(live.Of(func() bool {
		in := &st.leaseInput
		return st.surface == nil && in.pressActive && in.pressTouch && !in.pressDragged && !in.trackpadDrag
	}), func(rests, _ bool) {
		rest.Jump(0)
		if rests {
			rest.Set(1)
		}
	})
	ui.Show(func() bool { return rest.Get() > 0 }, func() {
		const outer = float32(22)
		x, y := live.Two(func() (float32, float32) {
			if st.cursorClip.trackpadMode {
				if x, y, ok := pointer(); ok {
					return x, y
				}
			}
			return st.leaseInput.pressX, st.leaseInput.pressY
		})
		ui.Box().Key("rd-press-indicator").IgnoreInput(true).Style(s.Position(s.Absolute), s.Left(func() float32 { return x() - outer }), s.Top(func() float32 { return y() - outer }),
			rdSize(outer*2, outer*2), s.Radius(outer), rdCenter(), s.Background(s.RGBA(0, 0, 0, 0.28)), s.BorderWidth(2.5),
			s.BorderColor(func() s.Color { return s.RGBA(255, 255, 255, .35+rest.Get()*.65) }), s.Shadow(s.BoxShadow{Y: 2, Blur: 8, Color: s.RGBA(0, 0, 0, 0.45)})).Children(func() {
			ui.Box().Style(s.Dynamic(func() s.Attr {
				d := 10 + rest.Get()*(outer*2-10)
				return s.Of(rdSize(d, d), s.Radius(d/2), s.Background(s.RGBA(255, 255, 255, .06+rest.Get()*.22)))
			}))
		})
	})
}

// renderRDNotes shows what is said over the picture.
func (r *Controller) renderRDNotes(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, phone bool, dropOver func() bool) {
	live.Show(func() bool { return st.cursorClip.dropHover || dropOver() }, func() { r.renderDropHint(ch, tx, st) })

	live.From(func() string {
		if !st.unlockUI.showDebugHUD || st.phase != remoteDesktopStreaming {
			return ""
		}
		return kit.FirstNonEmptyString(st.viewportHUD.hudMode, rdHUDModeExpanded)
	}, func(mode string) {
		switch mode {
		case "":
		case rdHUDModeCompact:
			r.renderRDCompactHUD(ch, tx, st, phone)
		default:
			r.renderRDDebugHUD(ch, tx, st, phone)
		}
	})

	// How to let go of the mouse, for a moment after the computer took it.
	live.Sync(func() {
		if left := time.Until(st.viewportHUD.pointerLockHintUntil); left > 0 {
			live.Again(left)
		}
	})
	live.Show(func() bool {
		return st.viewportHUD.pointerLocked && time.Now().Before(st.viewportHUD.pointerLockHintUntil)
	}, func() {
		ui.Row().Key("rd-pointer-lock-hint").IgnoreInput(true).Style(s.Position(s.Absolute), s.Top(14), s.Left(16), s.Right(16), s.Justify(s.Center)).Children(func() {
			ui.Box().Style(s.Padding(7, 14), rdNote(ch, 16)).Children(func() {
				ui.Text(live.Of(func() string {
					if r.remoteDesktopHostPlatform(st) == "windows" {
						return tx.RemoteDesktopPointerLockHintCtrlAlt()
					}
					return kit.PlatformCmdKeyText(tx.RemoteDesktopPointerLockHint(), tx.RemoteDesktopPointerLockHintCtrlAlt())
				})).Style(rdWords(kit.FontLabel, kit.WeightMedium, ch.fgPrimary))
			})
		})
	})

	if !phone {
		r.renderRDHUDToast(ch, st)
	}

	// What stands in the way of control, until the user puts it away.
	live.Show(func() bool { return st.detail != "" }, func() {
		c := ui.Current()
		ui.Row().Key("rd-detail-banner").Style(s.Position(s.Absolute), s.Bottom(live.Of(func() float32 { return r.noticeFloor(st) })), s.Left(14),
			s.MaxWidth(func() float32 { return max(32, min(520, c.Size().Get().Width-28)) }), s.Padding(8, 10, 8, 12), s.Gap(8), s.Align(s.Center), rdNote(ch, 10)).Children(func() {
			ui.Text(live.Of(func() string { return st.detailText(tx) })).Style(s.Shrink(1), s.MinWidth(0), s.FontSize(kit.FontLabel), s.TextColor(ch.fgPrimary), s.MaxLines(3))
			ui.ButtonBase().Key("rd-detail-dismiss").Label(tx.RemoteDesktopClose()).Style(rdSize(20, 20), s.Radius(10), rdCenter(), s.NoShrink(true), kit.Hovered(s.Background(ch.pillHover))).
				OnClick(func() { st.detail = "" }).Children(func() { kit.CloseIcon.StandardView(ch.fgMuted) })
		})
	})
}

func (r *Controller) renderRDHUDToast(ch rdChromePalette, st *remoteDesktopState) {
	kb := &st.softKB
	live.Sync(func() {
		if left := time.Until(kb.toastUntil); kb.toastText != "" && left > 0 && left < rdToastNoEnd/2 {
			live.Again(left)
		}
	})
	live.Show(func() bool {
		return !st.appShot.appShotCropping && kb.toastText != "" && time.Now().Before(kb.toastUntil)
	}, func() {
		ui.Row().Key("rd-hud-toast-row").IgnoreInput(true).Style(s.Position(s.Absolute), s.Left(16), s.Right(16), s.Justify(s.Center), s.Bottom(live.Of(func() float32 {
			up := r.noticeFloor(st) + 4
			if !r.host.IsDesktopPlatform() && st.appShot.appShotBmp != nil {
				up += 68 // clear of the screenshot's own picture
			}
			return up
		}))).Children(func() {
			ui.Box().Style(s.Padding(7, 14), rdNote(ch, 16)).Children(func() {
				ui.Text(live.Of(func() string { return kb.toastText })).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(ch.fgPrimary), s.TextAlign(s.Center))
			})
		})
	})
}

// renderRDVideoCanvas shows the computer and takes what the user does on it.
// phone is set for the phone's own screen, which says some things itself.
func (r *Controller) renderRDVideoCanvas(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, phone bool) {
	live.Sync(r.syncRemoteDesktopNativeInteraction)
	controls := func() bool {
		return !st.nativeHands() && st.phase == remoteDesktopStreaming && st.leaseID != "" && st.target.Kind == "display"
	}
	live.From(controls, func(controls bool) {
		// A press gives it the focus itself (pressRDCanvas): while the phone's
		// keyboard is up, the focus is the keyboard's.
		canvas := ui.Box().Key("remote-desktop-surface").Label(tx.RemoteDesktopSurfaceLabel()).Focusable().KeepFocus().FocusRing(false)
		canvas.Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(120), s.Background(s.Hex("#000000")), s.Overflow(s.Clip),
			s.Cursor(live.Of(func() s.CursorShape { return remoteDesktopUICursor(st.cursorClip.cursorShape) })))
		view := func() ui.Rect { at := canvas.Size().Get(); return ui.Rect{W: at.Width, H: at.Height} }
		ui.Watch(view, func(at, _ ui.Rect) {
			if at.W > 0 && at.H > 0 {
				st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH = at.W, at.H
				live.Changed()
			}
		})
		live.Sync(func() { r.syncLook(st, st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH) })
		live.Sync(func() {
			if st.cursorClip.canvasPendingFocus && st.phase == remoteDesktopStreaming && !st.softKB.keyboardOpen {
				st.cursorClip.canvasPendingFocus = false
				canvas.Focus()
				if st.svc != nil && st.usesNativeVideoSurface() {
					_ = st.svc.Focus()
				}
			}
		})
		r.takeRDHands(st, canvas)
		dropOver := ui.NewSignal(false)
		if controls {
			typing := &rdTyping{r: r, canvas: canvas}
			if r.host.IsDesktopPlatform() {
				canvas.TextClient(typing)
			}
			// While an input method of this device composes, the keys are its own.
			// So are the shortcuts of its window.
			c := ui.Current()
			canvas.OnKey(func(ev ui.KeyEvent) bool {
				return typing.composing == "" && !c.ShortcutTakes(ev.Mods, ev.Key) && r.remoteDesktopKey(ev, true)
			}).
				OnKeyUp(func(ev ui.KeyEvent) bool { return typing.composing == "" && r.remoteDesktopKey(ev, false) })
			canvas.OnFileDrop(func(paths []string) { r.sendFiles(paths, nil) }).OnFileDragOver(func(over bool) { dropOver.Set(over) })
			canvas.OnDataDrop(transfer.DropOptions{Formats: []transfer.Format{transfer.URIList, transfer.FileList}, Operations: transfer.Copy}, func(drop transfer.Drop) {
				if paths := remoteDesktopTransferPaths(drop.Data); len(paths) > 0 {
					r.sendFiles(paths, nil)
				}
			}).OnDataDragOver(func(_ transfer.Offer, over bool) { dropOver.Set(over) })
		}
		canvas.Children(func() {
			r.renderRDPicture(ch, tx, st, view)
			if phone {
				renderRDTouchMarks(ch, st, view)
			}
			r.renderRDNotes(ch, tx, st, phone, dropOver.Get)
		})
	})
}
