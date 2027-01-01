package remotedesktop

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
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

type rdPhoneArgs struct {
	p        kit.Palette
	ch       rdChromePalette
	tx       locales.Messages
	embedded bool
	// w and h are the whole space the screen has.
	w, h                     float32
	top, right, bottom, left float32
	// leave goes back to the chat and keeps the computer; end disconnects.
	leave func()
	end   func()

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

func (r *Controller) phoneArgs(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) rdPhoneArgs {
	a.ch = remoteDesktopChrome(a.p)
	a.top, a.right, a.bottom, a.left = c.SafeArea()
	if a.embedded {
		a.top = 0
	}
	a.keyboardUp = a.bottom >= kit.KeyboardIMEThreshold
	if !a.keyboardUp {
		st.phone.homeLine = a.bottom
	}
	a.sideways = !a.embedded && a.w > a.h && a.h < rdPhoneSideH
	a.controlling = st.phase == remoteDesktopStreaming && st.leaseID != "" && st.target.Kind == "display" && st.hasVisualFrameReady()
	a.typing = a.controlling && st.softKB.keyboardOpen
	a.keysFloat = st.surface != nil && st.nativeKeyboard()
	return a
}

// stripH is the height of the strip beside the camera.
func (a rdPhoneArgs) stripH() float32 { return max(rdPhoneStripH, a.top) }

// stage is the size of the computer's picture's space.
func (r *Controller) phoneStageSize(st *remoteDesktopState, a rdPhoneArgs) (float32, float32) {
	if !a.sideways {
		return a.w, max(120, a.h-a.stripH()-r.phoneKeysRowH(st, a)-rdPhoneBarH-st.phone.homeLine)
	}
	end := max(rdPhoneEndW, a.left)
	most := max(200, a.w-end-rdPhoneSideBarW-max(8, a.right))
	fw, fh := st.decoder.frameW, st.decoder.frameH
	if r.remoteDesktopIsAppMode(st) || fw <= 0 || fh <= 0 {
		return most, a.h
	}
	return min(most, a.h*float32(fw)/float32(fh)), a.h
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

func (r *Controller) renderRDPhone(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	w, h := r.phoneStageSize(st, a)
	st.phone.upright = !a.sideways && w < rdPhoneSideH && h > w
	if r.remoteDesktopIsAppMode(st) {
		// Known before the picture is laid out, so that the display made for
		// apps has the phone's shape from the start.
		st.appStage.appStageW, st.appStage.appStageH = max(200, w), max(200, h)
	}
	r.keepPhoneFresh(st)
	bar := phoneHasBar(st)
	st.phone.keysRoom = 0
	if r.phoneKeysApp(st) == "" {
		st.phone.keysRoom = r.phoneKeysRowH(st, a)
	}

	line := ui.Column
	if a.sideways {
		line = ui.Row
	}
	line(c.Key("rd-phone")).Fill().Background(a.ch.barBg).Children(func() {
		if a.sideways {
			r.renderPhoneEndColumn(c, st, a)
		} else {
			r.renderPhoneStrip(c, st, a)
		}
		stage := ui.Box(c.Key("rd-phone-stage")).Shrink(1).MinWidth(0).MinHeight(0).Clip().Background(a.ch.stageBg)
		if a.sideways {
			stage.FillHeight()
			if bar {
				stage.Width(w).Shrink(0)
			} else {
				stage.Grow(1)
			}
		} else {
			stage.FillWidth().Grow(1)
		}
		stage.Children(func() { r.renderPhoneStage(c, st, a) })
		switch {
		case a.sideways && bar:
			r.renderPhoneSideBar(c, st, a)
		case a.sideways:
		case a.typing && !a.keysFloat:
			// The picture gives the keyboard its room.
			r.renderRDMobileKBInput(c, a.ch, a.tx, st, false)
			r.renderPhoneKeys(c, st, a)
			ui.Box(c.Key("rd-phone-keyboard")).FillWidth().Height(a.bottom).Shrink(0)
		case a.typing && a.keyboardUp:
			// The keyboard lies over the bar, which would shine through it.
			ui.Box(c.Key("rd-phone-under-keyboard")).FillWidth().Height(r.phoneKeysRowH(st, a) + rdPhoneBarH + st.phone.homeLine).Shrink(0)
		case bar:
			r.renderPhoneAppKeys(c, st, a)
			r.renderPhoneBar(c, st, a)
		default:
			ui.Box(c.Key("rd-phone-home-line")).FillWidth().Height(st.phone.homeLine).Shrink(0)
		}
	})
	if a.typing && (a.keysFloat || a.sideways) {
		up := float32(0)
		switch {
		case a.keyboardUp:
			up = a.bottom
		case !a.sideways:
			up = rdPhoneBarH + st.phone.homeLine
		}
		ui.Column(c.Key("rd-phone-keys-float")).Absolute().Left(0).Right(0).Bottom(up).Children(func() {
			r.renderRDMobileKBInput(c, a.ch, a.tx, st, true)
			r.renderPhoneKeys(c, st, a)
		})
	}
	covered := float32(0)
	if st.phone.panel == rdPhoneTalk {
		r.renderPhoneTalk(c, st, a)
		covered = st.phone.talk.at.Bounds(c).H
		if !a.sideways {
			covered = max(0, covered-r.phoneKeysRowH(st, a)-rdPhoneBarH-st.phone.homeLine)
		}
	}
	if kit.AbsF(covered-st.phone.coveredBottom) > 0.5 {
		st.phone.coveredBottom = covered
		r.syncRemoteDesktopNativeInteraction()
	}
	r.renderMobileControlSheet(c, a.ch, a.tx)
	r.renderRDUnlockModal(c, a.p, a.ch, a.tx)
	r.renderKeyForm(c, a.p, a.tx)
}

// renderPhoneStage draws the computer's picture and what lies over it.
func (r *Controller) renderPhoneStage(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	live := st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady
	inApp := r.remoteDesktopIsAppMode(st) && !st.appLib.appModeHome
	free := st.phone.panel == rdPhoneNoPanel && !st.menusA.mobileSheetOpen && !st.unlockUI.unlockModalOpen && !st.phone.appKeys.form.open
	picture := ui.Column(c.Key("rd-phone-picture")).Absolute().Left(0).Right(0)
	if lift, h := r.phoneLift(st, a); h > 0 {
		picture.Top(-lift).Height(h)
	} else {
		picture.Top(0).Bottom(0)
	}
	picture.Children(func() {
		if live {
			r.renderRDVideoCanvas(c, a.p, a.ch, a.tx, true)
		} else {
			r.renderDesktopMainStage(c, a.p, a.ch, a.tx, a.end)
		}
	})
	if r.remoteDesktopShouldShowAppLibrary(st) {
		r.renderRDAppLibrary(c, a.p, a.tx)
	}
	if free {
		r.renderRDLockScreenBanner(c, a.ch, 12)
	}
	if free && live && !st.appShot.appShotCropping {
		r.renderPhoneTakeControl(c, st, a)
	}
	if inApp && live && (free || st.appShot.appShotCropping) {
		r.renderRDSnugScreenshotOverlays(c, rdSnugOverlayArgs{p: a.p, ch: a.ch, tx: a.tx, safeTop: 10})
	}
	if free && live && st.appStage.appNoticeTitle != "" && !r.remoteDesktopShouldShowAppLibrary(st) && !st.appShot.appShotCropping {
		ui.Box(c.Key("rd-app-stage-notice-wrap")).Absolute().PassThrough().Top(10).Left(12).Right(12).Children(func() {
			r.renderSnugNoticeBanner(c, rdAppModeColors(a.p, c.Theme().Dark), a.tx, st)
		})
	}
	r.renderRDAppBusyOverlay(c, a.p, a.tx, st)
	switch st.phone.panel {
	case rdPhoneWindows:
		r.renderPhoneWindows(c, st, a)
	case rdPhoneMore:
		r.renderPhoneMore(c, st, a)
	case rdPhoneKeyMenu:
		r.renderPhoneKeyMenu(c, st, a)
	}
	r.renderRDHUDToast(c, a.ch, st)
}

// phoneLift is how far a picture drawn by Kong itself moves up to keep the place
// of the next letter over the keyboard or the voice panel, and the height it
// keeps meanwhile. The iPhone's video layer does the same by itself, and the
// whole computer's part at reading size takes the room that is left instead.
func (r *Controller) phoneLift(st *remoteDesktopState, a rdPhoneArgs) (lift, h float32) {
	const margin = float32(28)
	covered := st.phone.coveredBottom
	if a.typing {
		covered = a.bottom + st.phone.keys.height()
		if !a.sideways {
			// Nothing is covered yet while the keyboard only begins to come.
			covered = max(0, covered-r.phoneKeysRowH(st, a)-rdPhoneBarH-st.phone.homeLine)
		}
	}
	if a.keysFloat || covered <= 0 && !a.typing || r.lookWanted(st) {
		return 0, 0
	}
	w, h := r.phoneStageSize(st, a)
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

func (r *Controller) renderPhoneTakeControl(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	if !r.phoneOffersControl(st) {
		return
	}
	ui.Row(c.Key("rd-phone-take")).Absolute().PassThrough().Bottom(16).Left(16).Right(16).Justify(ui.Center).Children(func() {
		b := ui.ButtonBase(c.Key("remote-desktop-acquire")).Height(44).Padding(0, 22).Radius(22).Center().
			Background(a.ch.accent).Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).
			Label(a.tx.RemoteDesktopAcquire())
		b.Children(func() {
			ui.Text(c, a.tx.RemoteDesktopAcquire()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(ui.Hex("#FFFFFF")).SingleLine()
		})
		b.OnClick(func() {
			kit.PlayTouchHapticLight(c)
			r.remoteDesktopAcquireControl()
		})
	})
}

// rdPhoneEnd is one of the two buttons beside the camera: the way back, and
// the end.
type rdPhoneEnd struct {
	key, label string
	access     string // what it is called for somebody who listens
	icon       *kit.IconRef
	col        ui.Color
	onClick    func()
}

func rdPhonePill(c *ui.Context, a rdPhoneArgs, o rdPhoneEnd) {
	b := ui.ButtonBase(c.Key(o.key)).Height(34).Padding(0, 13).Radius(17).Center().Shrink(0).Background(a.ch.pillBg).Label(o.access)
	if b.Pressed() {
		b.Background(a.ch.pillHover)
	}
	b.Children(func() {
		ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
			if o.icon != nil {
				o.icon.StandardView(c, o.col)
			}
			ui.Text(c, o.label).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(o.col).SingleLine()
		})
	})
	b.OnClick(o.onClick)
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

func (r *Controller) renderPhoneStrip(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	h := a.stripH()
	side := float32(12)
	pad := (h - 34) / 2
	if h >= 55 {
		// The pills stand level with the camera, clear of the round corners. A
		// phone with a taller strip has its camera lower by as much.
		side, pad = 22, 12+max(0, h-59)
	}
	ui.Row(c.Key("rd-phone-strip")).FillWidth().Height(h).Shrink(0).Padding(pad, side, h-34-pad, side).AlignItems(ui.Center).Children(func() {
		if a.embedded {
			// The page around it has its own way back.
			ui.Text(c, kit.FirstDisplayHostLabelOr(a.tx.RemoteDesktopTitle(), st.label)).Shrink(1).MinWidth(0).
				FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(a.ch.fgPrimary).SingleLine().Ellipsis("…")
		} else {
			label, news := r.phoneBack(a)
			back := kit.NavBackIcon
			access := label
			if news {
				access = a.tx.MobileRDReturnAgentReplied()
			}
			ui.Box(c).Shrink(0).Children(func() {
				rdPhonePill(c, a, rdPhoneEnd{key: "rd-phone-back", label: label, access: access, icon: &back, col: a.ch.fgPrimary, onClick: func() {
					kit.PlayTouchHapticSelection(c)
					a.leave()
				}})
				if news {
					kit.RenderBadgeDot(c.Key("rd-phone-news"), 7, 2, a.ch.emerald, a.ch.barBg).Absolute().Right(0).Top(0)
				}
			})
		}
		ui.Box(c).Grow(1)
		if phoneCovered(st) {
			r.renderPhoneCoveredMark(c, st, a).Margin(0, 5, 0, 0)
		}
		rdPhonePill(c, a, rdPhoneEnd{key: "remote-desktop-close", label: a.tx.RemoteDesktopPhoneEnd(), access: a.tx.RemoteDesktopDisconnect(), col: a.ch.danger, onClick: a.end})
	})
}

// renderPhoneCoveredMark is the crossed eye of a computer whose screen is
// covered. It leads to the switch.
func (r *Controller) renderPhoneCoveredMark(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) ui.Element {
	b := ui.ButtonBase(c.Key("rd-phone-covered")).Size(28, 34).Center().Shrink(0).Label(a.tx.RemoteDesktopPhoneCovered())
	b.Children(func() {
		kit.EyeSlashIcon.DrawView(c, 17, a.ch.fgMuted, kit.EyeSlashIcon.Weight, true)
	})
	b.OnClick(func() { r.openPhonePanel(st, rdPhoneMore) })
	return b
}

// renderPhoneEndColumn is the strip of a phone on its side: the way back above
// the camera and the end below it.
func (r *Controller) renderPhoneEndColumn(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	btn := func(o rdPhoneEnd) {
		b := ui.ButtonBase(c.Key(o.key)).Size(52, 62).Radius(13).Center().Shrink(0).Label(o.access)
		if b.Pressed() {
			b.Background(a.ch.pillHover)
		}
		b.Children(func() {
			ui.Column(c).Gap(4).AlignItems(ui.Center).Children(func() {
				o.icon.DrawView(c, 19, o.col, o.icon.Weight, true)
				ui.Text(c, o.label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(o.col).SingleLine()
			})
		})
		b.OnClick(o.onClick)
	}
	ui.Column(c.Key("rd-phone-end")).Width(max(rdPhoneEndW, a.left)).FillHeight().Shrink(0).Padding(26, 0).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		label, news := r.phoneBack(a)
		access, col := label, a.ch.fgPrimary
		if news {
			access, col = a.tx.MobileRDReturnAgentReplied(), a.ch.emerald
		}
		back, power := kit.NavBackIcon, kit.DevPowerIcon
		btn(rdPhoneEnd{key: "rd-phone-back", label: label, access: access, icon: &back, col: col, onClick: func() {
			kit.PlayTouchHapticSelection(c)
			a.leave()
		}})
		btn(rdPhoneEnd{key: "remote-desktop-close", label: a.tx.RemoteDesktopPhoneEnd(), access: a.tx.RemoteDesktopDisconnect(), icon: &power, col: a.ch.danger, onClick: a.end})
	})
}

// remoteDesktopMobileStage shows the computer on the whole phone.
func (r *Controller) remoteDesktopMobileStage(c *ui.Context, tx locales.Messages, closePanel func()) {
	st := r.remoteDesktopState()
	r.ensureRemoteDesktopDefaultViewMode(c)
	theme, p := r.rdDarkTheme(c)
	w, h := r.host.ViewportSize(c)
	a := r.phoneArgs(c, st, rdPhoneArgs{p: p, tx: tx, w: w, h: h, end: closePanel, leave: func() { r.enterRDFloatingPiP(st) }})
	r.phoneShown = true
	ui.DialogBase(c.Key("remote-desktop"), &st.open, func(backdrop, panel ui.Element) {
		backdrop.Background(a.ch.stageBg).Padding(0).AlignItems(ui.Stretch).Justify(ui.Start)
		panel.Column().Fill().Background(a.ch.stageBg).Padding(0).Gap(0).Clip()
		panel.Children(func() {
			// Anchor modal focus on a neutral sibling so dismissing the iOS soft
			// keyboard cannot bounce focus back into rd-mobile-kb-input.
			kit.RenderModalFocusAnchor(c, "rd-mobile-focus-anchor")
			if !a.controlling {
				c.OnShortcut(0, ui.KeyEscape, closePanel)
			}
			ui.Themed(c, theme).Fill().Children(func() { r.renderRDPhone(c, st, a) })
		})
	})
}

// renderRDMobileEmbeddedStage shows the computer in a page of the workspace.
func (r *Controller) renderRDMobileEmbeddedStage(c *ui.Context, tx locales.Messages, paneW float32, closePanel func()) {
	st := r.remoteDesktopState()
	r.ensureRemoteDesktopDefaultViewMode(c)
	bindRemoteDesktopClipboardServices(st, c.Services())
	theme, p := r.rdDarkTheme(c)
	r.syncRemoteDesktopNativeInteraction()
	if st.appLib.miniMonitor.active {
		r.renderRDFloatingPiPStage(c, rdDesktopStageArgs{p: p, tx: tx, embedded: true, closePanel: closePanel}, remoteDesktopChrome(p), st)
		return
	}
	w, h := r.host.ViewportSize(c)
	if paneW > 0 {
		w = paneW
	}
	if b := st.phone.pageAt.Bounds(c); b.W > 0 && b.H > 0 {
		w, h = b.W, b.H
	}
	a := r.phoneArgs(c, st, rdPhoneArgs{p: p, tx: tx, embedded: true, w: w, h: h, end: closePanel})
	ui.Themed(c, theme).Fill().Children(func() {
		ui.Box(c.Key("rd-mobile-embedded-root")).Bind(&st.phone.pageAt).Fill().Children(func() { r.renderRDPhone(c, st, a) })
	})
}
