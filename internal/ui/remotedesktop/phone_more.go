package remotedesktop

import (
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// What the bar's last button opens: the screen's cover, the sound, sending
// something from the phone, the lock, and the way to everything else.

// phoneBox is a panel above the bar. It keeps to the bar's side of a wide
// picture.
func (r *Controller) phoneBox(c *ui.Context, a rdPhoneArgs, key string) ui.Element {
	box := ui.Column(c.Key(key)).Absolute().Right(8).Bottom(8).Radius(20).Clip().
		Background(a.ch.popBg).Border(1, a.ch.popBorder).Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.5))
	if a.sideways || a.w > 520 {
		return box.Width(420)
	}
	return box.Left(8)
}

func (r *Controller) renderPhoneMore(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	r.renderPhoneDim(c, st)
	r.phoneBox(c, a, "rd-phone-more").Padding(4, 16).Children(func() {
		first := true
		line := func() {
			if !first {
				ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(a.ch.pillBorder)
			}
			first = false
		}
		words := func(title, sub string) ui.Element {
			return ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightMedium).TextColor(a.ch.fgPrimary).SingleLine().Ellipsis("…")
				if sub != "" {
					ui.Text(c, sub).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(a.ch.fgMuted).SingleLine().Ellipsis("…")
				}
			})
		}
		toggle := func(key, title, sub string, on bool, change func()) {
			line()
			ui.Row(c.Key(key + "-row")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				// The whole line takes a tap. The switch speaks for it.
				words(title, sub).MinHeight(62).Justify(ui.Center).AccessHidden(true).OnClick(func() {
					kit.PlayTouchHapticSelection(c)
					change()
				})
				v := on
				kit.SettingsSwitchKeyed(c.Key(key), &v).Label(title).Description(sub).OnChange(change)
			})
		}
		open := func(key, title, sub string, onClick func()) {
			line()
			b := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(62).Label(title)
			if b.Pressed() {
				b.Opacity(0.6)
			}
			b.Children(func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					words(title, sub)
					kit.ChevronRightIcon.StandardView(c, a.ch.fgFaint)
				})
			})
			b.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				onClick()
			})
		}

		if mode := rdCoverMode(st); mode != "" {
			sub := ""
			if r.host.AutoCover() {
				sub = a.tx.RemoteDesktopPhoneCoverAuto()
			}
			covered := phoneCovered(st)
			if words := coverEndText(a.tx, st.privacy.endsHow()); covered && words != "" {
				sub = words
			}
			toggle("rd-phone-cover", a.tx.RemoteDesktopPhoneCover(), sub, covered, func() {
				if covered {
					mode = kongproto.RemoteHostPrivacyOff
				}
				r.chooseCover(st, mode)
			})
		}
		if !st.isAppleShare() || st.appleShareSupportsAudio() {
			title := a.tx.RemoteDesktopPhoneSound()
			if !r.host.PhoneWorkspace() {
				title = a.tx.RemoteDesktopTabletSound()
			}
			toggle("rd-phone-sound", title, "", st.avDisplay.audioEnabled, r.remoteDesktopToggleAudio)
		}
		if st.client != nil {
			line()
			ui.Row(c.Key("rd-phone-send")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				words(a.tx.RemoteDesktopPhoneSend(), a.tx.RemoteDesktopPhoneSendSub()).MinHeight(62).Justify(ui.Center)
				send := func(key, title string, pick func(func([]string))) {
					b := ui.ButtonBase(c.Key(key)).Height(40).Padding(0, 16).Radius(12).Background(a.ch.pillBg).Border(0.5, a.ch.pillBorder).
						Center().Shrink(0).Label(a.tx.RemoteDesktopPhoneSend() + ", " + title)
					if b.Pressed() {
						b.Opacity(0.6)
					}
					b.Children(func() {
						ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(a.ch.fgPrimary).SingleLine()
					})
					b.OnClick(func() {
						kit.PlayTouchHapticSelection(c)
						r.closePhonePanel(st)
						pick(func(paths []string) { r.sendFiles(paths, nil) })
					})
				}
				send("rd-phone-send-photos", a.tx.RemoteDesktopPhoneSendPhotos(), r.host.PickPhotos)
				send("rd-phone-send-files", a.tx.RemoteDesktopPhoneSendFiles(), r.host.PickFiles)
			})
		}
		if st.status.ScreenLocked && r.remoteDesktopHostPlatform(st) != "windows" {
			open("rd-phone-lock", locales.Catalog.Format(r.host.EffectiveLocale(c), "remoteHostUnlockNow", nil), "", func() {
				r.closePhonePanel(st)
				r.remoteDesktopOpenUnlockModal("unlock")
			})
		} else {
			open("rd-phone-lock", a.tx.RemoteDesktopPhoneLock(), "", func() {
				r.closePhonePanel(st)
				if st.client == nil {
					r.remoteDesktopSendKeyTap("q", "ctrl", "cmd")
					return
				}
				r.remoteDesktopLockScreen()
			})
		}
		open("rd-phone-all-settings", a.tx.RemoteDesktopPhoneAllSettings(), r.phoneRoute(st, a), func() {
			r.openMobileControlSheet(c, st)
		})
	})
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
