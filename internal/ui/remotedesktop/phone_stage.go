package remotedesktop

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The phone's screen for a computer: the computer's picture, what leads out of
// it beside the camera, and one bar that is the same everywhere.

const (
	rdPhoneBarH = float32(64)
	// rdPhoneStripH is the strip beside the camera where the phone has none.
	rdPhoneStripH = float32(44)
	// rdPhoneSideH is the height under which a phone lies on its side.
	rdPhoneSideH = float32(600)
	// rdPhoneEndW and rdPhoneSideBarW are the columns of a phone on its side.
	rdPhoneEndW     = float32(59)
	rdPhoneSideBarW = float32(56)
)

// rdPhoneArgs is what every part of the phone's screen is given.
type rdPhoneArgs struct {
	p        kit.Palette
	ch       rdChromePalette
	tx       locales.Messages
	embedded bool
	// leave goes back to the chat and keeps the computer; end disconnects.
	leave func()
	end   func()
	// sideways is how the phone is held, for the parts that are made anew as it
	// turns.
	sideways bool
	room     func() rdPhoneRoom
}

// rdPhoneRoom is the space the phone's screen has, and what takes of it.
type rdPhoneRoom struct {
	w, h                     float32
	top, right, bottom, left float32
	// home is what the system keeps at the bottom while no keyboard is up.
	home        float32
	sideways    bool
	controlling bool
	// typing is set while the phone's keyboard is up, and keysFloat where the
	// system moves the picture over it by itself.
	typing    bool
	keysFloat bool
	// keyboardUp is set while the phone's keyboard is on the screen, which it is
	// not while a real one is connected.
	keyboardUp bool
}

func (r *Controller) phoneRoom(st *remoteDesktopState, embedded bool, size ui.Size, safe ui.Insets) rdPhoneRoom {
	m := rdPhoneRoom{w: size.Width, h: size.Height, top: safe.Top, right: safe.Right, bottom: safe.Bottom, left: safe.Left, home: safe.Bottom}
	if embedded {
		m.top = 0
	}
	m.keyboardUp = m.bottom >= kit.KeyboardIMEThreshold
	if m.keyboardUp {
		m.home = st.phone.homeLine
	}
	m.sideways = !embedded && m.w > m.h && m.h < rdPhoneSideH
	m.controlling = st.phase == remoteDesktopStreaming && st.leaseID != "" && st.target.Kind == "display" && st.hasVisualFrameReady()
	m.typing = m.controlling && st.softKB.keyboardOpen
	m.keysFloat = st.surface != nil && st.nativeKeyboard()
	return m
}

// stripH is the height of the strip beside the camera.
func (m rdPhoneRoom) stripH() float32 { return max(rdPhoneStripH, m.top) }

// phoneStageSize is the size of the computer's picture's space.
func (r *Controller) phoneStageSize(st *remoteDesktopState, m rdPhoneRoom) (float32, float32) {
	if !m.sideways {
		return m.w, max(120, m.h-m.stripH()-r.phoneKeysRowH(st, m)-rdPhoneBarH-m.home)
	}
	end := max(rdPhoneEndW, m.left)
	most := max(200, m.w-end-rdPhoneSideBarW-max(8, m.right))
	fw, fh := st.decoder.frameW, st.decoder.frameH
	if r.remoteDesktopIsAppMode(st) || fw <= 0 || fh <= 0 {
		return most, m.h
	}
	return min(most, m.h*float32(fw)/float32(fh)), m.h
}

// phoneHasBar reports whether the bar has something to act on: a computer that
// refused has only its message on the screen.
func phoneHasBar(st *remoteDesktopState) bool {
	switch st.phase {
	case remoteDesktopStreaming, remoteDesktopReady:
		return true
	case remoteDesktopConnecting:
		return st.client != nil
	}
	return false
}

// followPhone keeps what follows from the phone's screen: the shape of the
// computer's screen made for apps, the apps on the bar, and how much of the
// picture is covered.
func (r *Controller) followPhone(st *remoteDesktopState, m rdPhoneRoom) {
	st.phone.homeLine = m.home
	w, h := r.phoneStageSize(st, m)
	st.phone.upright = !m.sideways && w < rdPhoneSideH && h > w
	if r.remoteDesktopIsAppMode(st) {
		// Known before the picture is laid out, so that the display made for
		// apps has the phone's shape from the start.
		st.appStage.appStageW, st.appStage.appStageH = max(200, w), max(200, h)
	}
	if !st.isAppleShare() { // Screen Sharing knows no apps
		st.phone.room = rdDockSize
		if !m.sideways && m.w < 360 {
			st.phone.room = rdDockSize - 1
		}
		st.phone.syncDock(rdOpenApps(st))
	}
	r.keepPhoneFresh(st)
	st.phone.keysRoom = 0
	if r.phoneKeysApp(st) == "" {
		st.phone.keysRoom = r.phoneKeysRowH(st, m)
	}
	covered := float32(0)
	if st.phone.panel == rdPhoneTalk {
		covered = st.phone.talk.h
		if !m.sideways {
			covered = max(0, covered-r.phoneKeysRowH(st, m)-rdPhoneBarH-m.home)
		}
	}
	if kit.AbsF(covered-st.phone.coveredBottom) > 0.5 {
		st.phone.coveredBottom = covered
	}
	r.syncRemoteDesktopNativeInteraction()
}

// rdPhoneFoot is what stands beside or under the picture.
type rdPhoneFoot uint8

const (
	rdFootNothing rdPhoneFoot = iota
	rdFootSideBar
	rdFootKeys          // the keyboard and its keys take their room from the picture
	rdFootUnderKeyboard // the keyboard lies over the bar, which would shine through it
	rdFootBar
	rdFootHomeLine
)

func phoneFoot(st *remoteDesktopState, m rdPhoneRoom) rdPhoneFoot {
	bar := phoneHasBar(st)
	switch {
	case m.sideways && bar:
		return rdFootSideBar
	case m.sideways:
		return rdFootNothing
	case m.typing && !m.keysFloat:
		return rdFootKeys
	case m.typing && m.keyboardUp:
		return rdFootUnderKeyboard
	case bar:
		return rdFootBar
	}
	return rdFootHomeLine
}

func (r *Controller) renderRDPhone(st *remoteDesktopState, a rdPhoneArgs, size func() ui.Size) {
	c := ui.Current()
	a.ch = remoteDesktopChrome(a.p)
	a.room = live.Memo(func() rdPhoneRoom { return r.phoneRoom(st, a.embedded, size(), c.SafeArea().Get()) })
	follow := func() { r.followPhone(st, a.room()) }
	live.Sync(follow)
	ui.Watch(a.room, func(now, before rdPhoneRoom) {
		if now != before {
			follow()
			live.Changed()
		}
	})

	room := func(h func(m rdPhoneRoom) float32) {
		ui.Box().Style(s.Width(s.Fill), s.Height(func() float32 { return h(a.room()) }), s.NoShrink(true))
	}
	ui.Box().Key("rd-phone").Style(rdFill(), s.Background(a.ch.barBg), live.Style(func() s.Attr {
		if a.room().sideways {
			return s.Direction(s.Horizontal)
		}
		return s.Direction(s.Vertical)
	})).Children(func() {
		live.Show(func() bool { return a.room().sideways }, func() { r.renderPhoneEndColumn(st, a) }, func() { r.renderPhoneStrip(st, a) })
		ui.Box().Key("rd-phone-stage").Style(s.MinWidth(0), s.MinHeight(0), s.Overflow(s.Clip), s.Background(a.ch.stageBg), live.Style(func() s.Attr {
			m := a.room()
			switch {
			case !m.sideways:
				return s.Of(s.Width(s.Fill), s.Grow(1))
			case !phoneHasBar(st):
				return s.Of(s.Height(s.Fill), s.Grow(1))
			}
			w, _ := r.phoneStageSize(st, m)
			return s.Of(rdSize(w, m.h), s.NoShrink(true))
		})).Children(func() { r.renderPhoneStage(st, a) })
		live.From(func() rdPhoneFoot { return phoneFoot(st, a.room()) }, func(foot rdPhoneFoot) {
			switch foot {
			case rdFootSideBar:
				r.renderPhoneSideBar(st, a)
			case rdFootKeys:
				r.renderRDMobileKBInput(a.ch, a.tx, st, false)
				r.renderPhoneKeys(st, a)
				room(func(m rdPhoneRoom) float32 { return m.bottom })
			case rdFootUnderKeyboard:
				room(func(m rdPhoneRoom) float32 { return r.phoneKeysRowH(st, m) + rdPhoneBarH + m.home })
			case rdFootBar:
				r.renderPhoneAppKeys(st, a)
				r.renderPhoneBar(st, a)
			case rdFootHomeLine:
				room(func(m rdPhoneRoom) float32 { return m.home })
			}
		})
	})
	live.Show(func() bool {
		m := a.room()
		return m.typing && (m.keysFloat || m.sideways)
	}, func() {
		ui.Column().Key("rd-phone-keys-float").Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(func() float32 {
			switch m := a.room(); {
			case m.keyboardUp:
				return m.bottom
			case !m.sideways:
				return rdPhoneBarH + m.home
			}
			return 0
		})).Children(func() {
			r.renderRDMobileKBInput(a.ch, a.tx, st, true)
			r.renderPhoneKeys(st, a)
		})
	})
	live.Show(func() bool { return st.phone.panel == rdPhoneTalk }, func() { r.renderPhoneTalk(st, a) })
	r.renderMobileControlSheet(a.ch, a.tx, st)
	r.renderRDUnlockModal(a.p, a.ch, st)
	r.renderKeyForm(a.p, a.tx, st)
}

// renderPhoneStage draws the computer's picture and what lies over it.
func (r *Controller) renderPhoneStage(st *remoteDesktopState, a rdPhoneArgs) {
	shows := func() bool { return st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady }
	inApp := func() bool { return r.remoteDesktopIsAppMode(st) && !st.appLib.appModeHome }
	library := func() bool { return r.remoteDesktopShouldShowAppLibrary(st) }
	free := func() bool {
		return st.phone.panel == rdPhoneNoPanel && !st.menusA.mobileSheetOpen && !st.unlockUI.unlockModalOpen && !st.phone.appKeys.form.open
	}
	ui.Column().Key("rd-phone-picture").Style(s.Position(s.Absolute), s.Left(0), s.Right(0), live.Style(func() s.Attr {
		if lift, h := r.phoneLift(st, a.room()); h > 0 {
			return s.Of(s.Top(-lift), s.Height(h))
		}
		return s.Of(s.Top(0), s.Bottom(0))
	})).Children(func() { r.renderDesktopMainStage(a.p, a.ch, a.tx, st, true, a.end) })
	live.Show(library, func() { r.renderRDAppLibrary(a.p, a.tx, st) })
	live.Show(free, func() { r.renderRDLockScreenBanner(a.ch, st, 12) })
	live.Show(func() bool { return free() && shows() && !st.appShot.appShotCropping && r.phoneOffersControl(st) }, func() {
		r.renderPhoneTakeControl(a)
	})
	live.Show(func() bool { return inApp() && shows() && (free() || st.appShot.appShotCropping) }, func() {
		r.renderRDShot(a.p, a.tx, st)
	})
	live.Show(func() bool {
		return free() && shows() && st.appStage.appNoticeTitle != "" && !library() && !st.appShot.appShotCropping
	}, func() {
		ui.Box().Key("rd-app-stage-notice-wrap").PassThrough(true).Style(s.Position(s.Absolute), s.Top(10), s.Left(12), s.Right(12)).Children(func() {
			r.renderSnugNoticeBanner(rdAppModeColors(a.p, true), a.tx, st)
		})
	})
	r.renderRDAppBusyOverlay(a.p, a.tx, st)
	live.From(func() rdPhonePanel { return st.phone.panel }, func(panel rdPhonePanel) {
		switch panel {
		case rdPhoneWindows:
			r.renderPhoneWindows(st, a)
		case rdPhoneMore:
			r.renderPhoneMore(st, a)
		case rdPhoneKeyMenu:
			r.renderPhoneKeyMenu(st, a)
		}
	})
	r.renderRDHUDToast(a.ch, st)
}

// phoneLift is how far a picture drawn by Kong itself moves up to keep the place
// of the next letter over the keyboard or the voice panel, and the height it
// keeps meanwhile. The iPhone's video layer does the same by itself, and the
// whole computer's part at reading size takes the room that is left instead.
func (r *Controller) phoneLift(st *remoteDesktopState, m rdPhoneRoom) (lift, h float32) {
	const margin = float32(28)
	covered := st.phone.coveredBottom
	if m.typing {
		covered = m.bottom + st.phone.keys.height()
		if !m.sideways {
			// Nothing is covered yet while the keyboard only begins to come.
			covered = max(0, covered-r.phoneKeysRowH(st, m)-rdPhoneBarH-m.home)
		}
	}
	if m.keysFloat || covered <= 0 && !m.typing || r.lookWanted(st) {
		return 0, 0
	}
	w, h := r.phoneStageSize(st, m)
	x, y := st.phone.field.x, st.phone.field.y
	if !st.phone.field.known {
		x, y = st.cursorClip.cursorNX, st.cursorClip.cursorNY // the last tap
	}
	vp := rdViewportTransform{view: ui.Rect{W: w, H: h}, frameW: st.decoder.frameW, frameH: st.decoder.frameH, zoom: max(1, st.zoom), panX: st.softKB.panX, panY: st.softKB.panY}
	_, spot, ok := remoteDesktopPointToView(x, y, vp)
	_, end, _ := remoteDesktopPointToView(x, 1, vp)
	if !ok {
		return 0, h
	}
	room := h - covered
	return min(max(0, spot-(room-margin)), max(0, end-room)), h
}

// phoneOffersControl reports whether the phone offers control where a touch does
// not take it: the user chose to only watch, or the computer refused.
func (r *Controller) phoneOffersControl(st *remoteDesktopState) bool {
	if r.host.IsDesktopPlatform() || st.target.Kind != "display" || st.leaseID != "" || st.leaseInput.acquiringLease ||
		st.busy || st.sessionID == "" || !st.hasVisualFrameReady() || r.remoteDesktopShouldShowAppLibrary(st) {
		return false
	}
	return !r.remoteDesktopCanAutoAcquire(st) || st.detail != ""
}

// noticeFloor is how far words over the picture stay above its lower edge. They
// lie above the button that offers control, which they often speak about.
func (r *Controller) noticeFloor(st *remoteDesktopState) float32 {
	if r.phoneOffersControl(st) {
		return 72
	}
	return 14
}

func (r *Controller) renderPhoneTakeControl(a rdPhoneArgs) {
	label := a.tx.RemoteDesktopAcquire()
	ui.Row().Key("rd-phone-take").PassThrough(true).Style(s.Position(s.Absolute), s.Bottom(16), s.Left(16), s.Right(16), s.Justify(s.Center)).Children(func() {
		ui.ButtonBase().Key("remote-desktop-acquire").Label(label).Style(s.Height(44), s.Padding(0, 22), s.Radius(22), rdCenter(),
			s.Background(a.ch.accent), s.Shadow(s.BoxShadow{Y: 8, Blur: 22, Color: s.RGBA(0, 0, 0, 0.5)}), rdInk(kit.FontReading, kit.WeightStrong, rdWhite)).
			OnClick(func() {
				kit.PlayTouchHapticLight()
				r.remoteDesktopAcquireControl()
			}).Children(func() { rdLabel(label) })
	})
}

// rdPhoneEnd is one of the two buttons beside the camera: the way back, and
// the end.
type rdPhoneEnd struct {
	key    string
	label  func() string
	access func() string // what it is called for somebody who listens
	icon   *kit.IconRef
	col    func() s.Color
	press  func()
}

// phoneEnds are the way back, which says where it leads, and the end.
func (r *Controller) phoneEnds(a rdPhoneArgs) (back, end rdPhoneEnd) {
	arrow, power := kit.NavBackIcon, kit.DevPowerIcon
	back = rdPhoneEnd{
		key: "rd-phone-back", icon: &arrow, col: live.Just(a.ch.fgPrimary),
		label: live.Of(func() string {
			label, _ := r.phoneBack(a)
			return label
		}),
		access: live.Of(func() string {
			label, news := r.phoneBack(a)
			if news {
				return a.tx.MobileRDReturnAgentReplied()
			}
			return label
		}),
		press: func() {
			kit.PlayTouchHapticSelection()
			a.leave()
		},
	}
	end = rdPhoneEnd{
		key: "remote-desktop-close", icon: &power, col: live.Just(a.ch.danger),
		label: live.Just(a.tx.RemoteDesktopPhoneEnd()), access: live.Just(a.tx.RemoteDesktopDisconnect()), press: a.end,
	}
	return back, end
}

// phoneBack names what the way back leads to, and whether something new
// waits there.
func (r *Controller) phoneBack(a rdPhoneArgs) (label string, news bool) {
	open, news := r.host.ChatBehind()
	if !open {
		return a.tx.RemoteDesktopPhoneBack(), false
	}
	return a.tx.RemoteDesktopPhoneChat(), news
}

// phoneCovered reports whether the computer's own screen shows nothing.
func phoneCovered(st *remoteDesktopState) bool {
	if st.privacy == nil {
		return false
	}
	st.privacy.mu.Lock()
	defer st.privacy.mu.Unlock()
	return rdCovers(st.privacy.mode)
}

func (r *Controller) renderPhoneStrip(st *remoteDesktopState, a rdPhoneArgs) {
	pill := func(o rdPhoneEnd, icon bool) {
		ui.ButtonBase().Key(o.key).Label(o.access).Style(s.Height(34), s.Padding(0, 13), s.Radius(17), s.Gap(5), rdCenter(), s.NoShrink(true),
			s.Background(a.ch.pillBg), s.Pressed(s.Background(a.ch.pillHover)), rdInk(kit.FontReading, kit.WeightMedium, o.col)).
			OnClick(o.press).Children(func() {
			if icon {
				o.icon.StandardView(s.Color{})
			}
			rdLabel(o.label)
		})
	}
	back, end := r.phoneEnds(a)
	ui.Row().Key("rd-phone-strip").Style(s.Width(s.Fill), s.NoShrink(true), live.Style(func() s.Attr {
		h := a.room().stripH()
		side, pad := float32(12), (h-34)/2
		if h >= 55 {
			// The pills stand level with the camera, clear of the round corners. A
			// phone with a taller strip has its camera lower by as much.
			side, pad = 22, 12+max(0, h-59)
		}
		return s.Of(s.Height(h), s.Padding(pad, side, h-34-pad, side))
	})).Children(func() {
		if a.embedded {
			// The page around it has its own way back.
			ui.Text(live.Of(func() string { return kit.FirstDisplayHostLabelOr(a.tx.RemoteDesktopTitle(), st.label) })).
				Style(s.Shrink(1), s.MinWidth(0), rdWords(kit.FontReading, kit.WeightMedium, a.ch.fgPrimary), s.Ellipsis("…"))
		} else {
			ui.Box().Style(s.NoShrink(true)).Children(func() {
				pill(back, true)
				live.Show(func() bool {
					_, news := r.phoneBack(a)
					return news
				}, func() {
					kit.RenderBadgeDot(7, 2, a.ch.emerald, a.ch.barBg).Key("rd-phone-news").Style(s.Position(s.Absolute), s.Right(0), s.Top(0))
				})
			})
		}
		ui.Box().Style(s.Grow(1))
		live.Show(func() bool { return phoneCovered(st) }, func() {
			// The crossed eye of a computer whose screen is covered leads to the
			// switch.
			ui.ButtonBase().Key("rd-phone-covered").Label(a.tx.RemoteDesktopPhoneCovered()).Style(rdSize(28, 34), s.Margin(0, 5, 0, 0), rdCenter(), s.NoShrink(true)).
				OnClick(func() { r.openPhonePanel(st, rdPhoneMore) }).
				Children(func() { kit.EyeSlashIcon.DrawView(17, a.ch.fgMuted, kit.EyeSlashIcon.Weight, true) })
		})
		pill(end, false)
	})
}

// renderPhoneEndColumn is the strip of a phone on its side: the way back above
// the camera and the end below it.
func (r *Controller) renderPhoneEndColumn(st *remoteDesktopState, a rdPhoneArgs) {
	btn := func(o rdPhoneEnd) {
		ui.ButtonBase().Key(o.key).Label(o.access).Style(rdSize(52, 62), s.Radius(13), s.Direction(s.Vertical), s.Gap(4), rdCenter(), s.NoShrink(true),
			s.Pressed(s.Background(a.ch.pillHover)), rdInk(kit.FontLabel, kit.WeightMedium, o.col)).
			OnClick(o.press).Children(func() {
			o.icon.DrawView(19, s.Color{}, o.icon.Weight, true)
			rdLabel(o.label)
		})
	}
	back, end := r.phoneEnds(a)
	back.col = live.Of(func() s.Color {
		if _, news := r.phoneBack(a); news {
			return a.ch.emerald
		}
		return a.ch.fgPrimary
	})
	ui.Column().Key("rd-phone-end").Style(s.Width(func() float32 { return max(rdPhoneEndW, a.room().left) }), s.Height(s.Fill), s.NoShrink(true), s.Padding(26, 0),
		s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		btn(back)
		btn(end)
	})
}

// remoteDesktopMobileStage shows the computer on the whole phone.
func (r *Controller) remoteDesktopMobileStage(tx locales.Messages, st *remoteDesktopState, closePanel func()) {
	c := ui.Current()
	theme, p := r.rdDarkTheme()
	phone := kit.IsPhoneWorkspace()
	live.Sync(func() { r.ensureRemoteDesktopDefaultViewMode(phone) })
	a := rdPhoneArgs{p: p, tx: tx, end: closePanel, leave: func() { r.enterRDFloatingPiP(st) }}
	ui.Overlay(func() {
		page := ui.Themed(theme).Key("remote-desktop").Style(rdCover(), s.Background(remoteDesktopChrome(p).stageBg), s.Overflow(s.Clip))
		// The page itself takes the focus: with the keyboard put away, nothing
		// may give it back to the field that holds it.
		page.TabStop(false).FocusRing(false)
		page.Modal()
		page.Focus()
		page.Children(func() {
			live.Show(func() bool {
				return st.phase != remoteDesktopStreaming || st.leaseID == "" || st.target.Kind != "display" || !st.hasVisualFrameReady()
			}, func() { ui.Shortcut(0, ui.KeyEscape, closePanel) })
			r.renderRDPhone(st, a, c.Size().Get)
		})
	})
}

// renderRDMobileEmbeddedStage shows the computer in a page of the workspace.
func (r *Controller) renderRDMobileEmbeddedStage(tx locales.Messages, st *remoteDesktopState, paneW func() float32, closePanel func()) {
	c := ui.Current()
	theme, p := r.rdDarkTheme()
	phone := kit.IsPhoneWorkspace()
	live.Sync(func() {
		r.ensureRemoteDesktopDefaultViewMode(phone)
		r.syncRemoteDesktopNativeInteraction()
	})
	live.Show(func() bool { return st.appLib.miniMonitor.active }, func() {
		r.renderRDFloatingPiPStage(rdDesktopStageArgs{p: p, tx: tx, st: st, embedded: true, closePanel: closePanel}, remoteDesktopChrome(p))
	}, func() {
		ui.Themed(theme).Style(rdFill()).Children(func() {
			page := ui.Box().Key("rd-mobile-embedded-root").Style(rdFill())
			size := func() ui.Size {
				if at := page.Size().Get(); at.Width > 0 && at.Height > 0 {
					return at
				}
				window := c.Size().Get()
				if w := paneW(); w > 0 {
					window.Width = w
				}
				return window
			}
			page.Children(func() { r.renderRDPhone(st, rdPhoneArgs{p: p, tx: tx, embedded: true, end: closePanel}, size) })
		})
	})
}
