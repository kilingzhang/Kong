package remotedesktop

import (
	"fmt"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// What the bar's last button opens: the screen's cover, the sound, sending
// something from the phone, the lock, and the way to everything else.

// phoneBox is a panel above the bar. It keeps to the bar's side of a wide
// picture.
func (r *Controller) phoneBox(a rdPhoneArgs, key string) ui.Element {
	return ui.Column().Key(key).Style(s.Position(s.Absolute), s.Right(8), s.Bottom(8), s.Radius(20), s.Overflow(s.Clip), s.Padding(4, 16),
		s.Background(a.ch.popBg), s.BorderWidth(1), s.BorderColor(a.ch.popBorder), s.Shadow(s.BoxShadow{Y: 16, Blur: 40, Color: s.RGBA(0, 0, 0, 0.5)}),
		live.Style(func() s.Attr {
			if m := a.room(); m.sideways || m.w > 520 {
				return s.Width(420)
			}
			return s.Left(8)
		}))
}

// rdSheetLine parts the lines of a panel or a sheet.
func rdSheetLine(ch rdChromePalette) {
	ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.NoShrink(true), s.Background(ch.pillBorder))
}

func (r *Controller) renderPhoneMore(st *remoteDesktopState, a rdPhoneArgs) {
	r.renderPhoneDim(st)
	r.phoneBox(a, "rd-phone-more").Children(func() {
		words := func(title string, sub func() string) ui.Element {
			sub = live.Of(sub)
			return ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(62), s.Gap(3), s.Justify(s.Center)).Children(func() {
				ui.Text(title).Style(rdWords(kit.FontHeading, kit.WeightMedium, a.ch.fgPrimary), s.Ellipsis("…"))
				ui.Show(func() bool { return sub() != "" }, func() {
					ui.Text(sub).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(a.ch.fgMuted), s.SingleLine(true), s.Ellipsis("…"))
				})
			})
		}
		toggle := func(key, title string, sub func() string, on func() bool, change func()) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
				// The whole line takes a tap. The switch speaks for it.
				words(title, sub).AccessHidden(true).OnClick(func() {
					kit.PlayTouchHapticSelection()
					change()
				})
				kit.SettingsSwitch(live.Copy(on)).Key(key).Label(title).Description(live.Of(sub)).OnChange(change)
			})
			rdSheetLine(a.ch)
		}
		open := func(key, title string, sub func() string, press func()) {
			ui.ButtonBase().Key(key).Label(title).Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center), s.Pressed(s.Opacity(0.6))).
				OnClick(func() {
					kit.PlayTouchHapticSelection()
					press()
				}).Children(func() {
				words(title, sub)
				kit.ChevronRightIcon.StandardView(a.ch.fgFaint)
			})
		}

		live.Show(func() bool { return rdCoverMode(st) != "" }, func() {
			toggle("rd-phone-cover", a.tx.RemoteDesktopPhoneCover(), func() string {
				if phoneCovered(st) {
					if words := coverEndText(a.tx, st.privacy.endsHow()); words != "" {
						return words
					}
				}
				if r.host.AutoCover() {
					return a.tx.RemoteDesktopPhoneCoverAuto()
				}
				return ""
			}, func() bool { return phoneCovered(st) }, func() {
				if phoneCovered(st) {
					r.chooseCover(st, kongproto.RemoteHostPrivacyOff)
				} else if mode := rdCoverMode(st); mode != "" {
					r.chooseCover(st, mode)
				}
			})
		})
		live.Show(func() bool { return !st.isAppleShare() || st.appleShareSupportsAudio() }, func() {
			title := a.tx.RemoteDesktopPhoneSound()
			if !r.host.PhoneWorkspace() {
				title = a.tx.RemoteDesktopTabletSound()
			}
			toggle("rd-phone-sound", title, live.Just(""), func() bool { return st.avDisplay.audioEnabled }, r.remoteDesktopToggleAudio)
		})
		live.Show(func() bool { return st.client != nil }, func() {
			ui.Row().Key("rd-phone-send").Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				words(a.tx.RemoteDesktopPhoneSend(), live.Just(a.tx.RemoteDesktopPhoneSendSub()))
				send := func(key, title string, pick func(func([]string))) {
					ui.ButtonBase().Key(key).Label(a.tx.RemoteDesktopPhoneSend()+", "+title).Style(s.Height(40), s.Padding(0, 16), s.Radius(12), rdCenter(), s.NoShrink(true),
						s.Background(a.ch.pillBg), rdRim(a.ch.pillBorder), rdInk(kit.FontBody, kit.WeightMedium, a.ch.fgPrimary), s.Pressed(s.Opacity(0.6))).
						OnClick(func() {
							kit.PlayTouchHapticSelection()
							r.closePhonePanel(st)
							pick(func(paths []string) { r.sendFiles(paths, nil) })
						}).Children(func() { rdLabel(title) })
				}
				send("rd-phone-send-photos", a.tx.RemoteDesktopPhoneSendPhotos(), r.host.PickPhotos)
				send("rd-phone-send-files", a.tx.RemoteDesktopPhoneSendFiles(), r.host.PickFiles)
			})
			rdSheetLine(a.ch)
		})
		live.Show(func() bool { return st.status.ScreenLocked && r.remoteDesktopHostPlatform(st) != "windows" }, func() {
			open("rd-phone-lock", r.hostText("UnlockNow"), live.Just(""), func() {
				r.closePhonePanel(st)
				r.remoteDesktopOpenUnlockModal("unlock")
			})
		}, func() {
			open("rd-phone-lock", a.tx.RemoteDesktopPhoneLock(), live.Just(""), func() {
				r.closePhonePanel(st)
				if st.client == nil {
					r.remoteDesktopSendKeyTap("q", "ctrl", "cmd")
					return
				}
				r.remoteDesktopLockScreen()
			})
		})
		rdSheetLine(a.ch)
		open("rd-phone-all-settings", a.tx.RemoteDesktopPhoneAllSettings(), func() string { return r.phoneRoute(st, a) }, func() {
			r.openMobileControlSheet(st)
		})
	})
}

// hostText is one of the words about the computer's own settings.
func (r *Controller) hostText(key string) string {
	return locales.Catalog.Format(r.host.EffectiveLocale(), "remoteHost"+key, nil)
}

// phoneRoute names the computer, the road to it, and how long that takes.
func (r *Controller) phoneRoute(st *remoteDesktopState, a rdPhoneArgs) string {
	out := kit.FirstDisplayHostLabelOr(a.tx.RemoteDesktopTitle(), st.label)
	route := kit.TransportBadgeText(a.tx, r.remoteDesktopLinkPath(st))
	if route == "" {
		route = r.remoteDesktopRouteSummary(a.tx)
	}
	out += " · " + route
	if st.viewportHUD.rttMs > 0 {
		out += fmt.Sprintf(" · %d ms", st.viewportHUD.rttMs)
	}
	return out
}

// rdPhoneCoverAgain is how often a computer that somebody used is asked again
// whether it can cover its screen now.
const rdPhoneCoverAgain = time.Minute

// rdCoverState is about the cover over the computer's own screen.
type rdCoverState struct {
	// byHand is what the user chose since the computer was opened. From then on
	// nothing covers or uncovers the screen by itself.
	byHand kongproto.RemoteHostPrivacyMode
	// session is the picture stream the cover was last seen to for: the
	// computer takes the cover off when nobody looks at it any more.
	session string
	asked   time.Time
	// unknownTo is a computer that cannot tell whether somebody uses it.
	unknownTo *kongrpc.Client
}

func rdCovers(mode kongproto.RemoteHostPrivacyMode) bool {
	return mode != "" && mode != kongproto.RemoteHostPrivacyOff
}

// rdCoverMode is how the computer covers its screen, or nothing where it
// cannot.
func rdCoverMode(st *remoteDesktopState) kongproto.RemoteHostPrivacyMode {
	if st.isAppleShare() || st.client == nil {
		return ""
	}
	ps := st.ensurePrivacyUIState()
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for _, mode := range []kongproto.RemoteHostPrivacyMode{kongproto.RemoteHostPrivacyCurtain, kongproto.RemoteHostPrivacyScreenOff} {
		if slices.Contains(ps.supportedModes, mode) {
			return mode
		}
	}
	return ""
}

// keepCovered covers the computer's screen while nobody uses it, and puts the
// user's own choice back after the connection came again.
func (r *Controller) keepCovered(st *remoteDesktopState) {
	if st.phase != remoteDesktopStreaming || st.sessionID == "" || st.client == nil || st.isAppleShare() {
		return
	}
	cover := &st.phone.cover
	if cover.session != st.sessionID {
		cover.session, cover.asked = st.sessionID, time.Time{}
		if rdCovers(cover.byHand) {
			r.remoteDesktopSetPrivacyMode(cover.byHand)
			return
		}
		r.remoteDesktopRefreshPrivacyStatus()
	}
	if cover.byHand != "" || !r.host.AutoCover() || cover.unknownTo == st.client || phoneCovered(st) ||
		st.status.ScreenLocked || time.Since(cover.asked) < rdPhoneCoverAgain {
		return
	}
	cover.asked = time.Now()
	client := st.client
	r.askPrivacy(st, "remotehost.privacy.cover_if_unused", map[string]any{}, func(cur *remoteDesktopState, err error) bool {
		if unknownToHost(err) {
			cur.phone.cover.unknownTo = client
		}
		return cur.phone.cover.byHand == "" // the user's own choice came first
	})
}

// keepPhoneFresh keeps what the phone's screen shows besides the picture up to
// date: the apps on the bar, the questions on the computer, and the cover.
func (r *Controller) keepPhoneFresh(st *remoteDesktopState) {
	r.restorePhoneSound(st)
	if st.client == nil || st.isAppleShare() || !phoneHasBar(st) {
		return
	}
	if st.phone.appsFrom != st.client && !st.busy {
		st.phone.appsFrom = st.client
		r.remoteDesktopRefreshAppLibrarySession(st)
	}
	r.remoteDesktopEnsureAppLibraryRefreshLoopSession(st)
	r.keepCovered(st)
}
