package remotedesktop

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// The keys a phone's keyboard lacks, in one row above it. The everyday ones
// fit without swiping; those of the app on the screen follow in the same row.

const (
	rdPhoneKeysH = float32(54)
	// rdPhoneArrowsH and rdPhoneFnH are the rows that open over it.
	rdPhoneArrowsH = float32(48)
	rdPhoneFnH     = float32(44)
	// rdPhoneRepeatAfter and rdPhoneRepeatEvery are how a held arrow repeats.
	rdPhoneRepeatAfter = 400 * time.Millisecond
	rdPhoneRepeatEvery = 90 * time.Millisecond
)

// rdPhoneKeyRow is the second row over the keys, for keys that need room.
type rdPhoneKeyRow uint8

const (
	rdPhoneNoKeyRow rdPhoneKeyRow = iota
	rdPhoneArrowRow
	rdPhoneFnRow
)

type rdKeysState struct {
	row rdPhoneKeyRow
	// held is the arrow under the finger, next when it repeats.
	held string
	next time.Time
	// touched keeps the end of a press from also counting as a click.
	touched bool
}

// height is how much room the keys take over the phone's keyboard.
func (k rdKeysState) height() float32 {
	switch k.row {
	case rdPhoneArrowRow:
		return rdPhoneKeysH + rdPhoneArrowsH
	case rdPhoneFnRow:
		return rdPhoneKeysH + rdPhoneFnH
	}
	return rdPhoneKeysH
}

type rdPhoneKeyOpts struct {
	id     string
	label  string
	w      float32
	icon   *kit.IconRef
	filled bool
	on     func() bool // nil for a key that stays off
	word   bool        // a name, which needs less size than a sign
}

func (r *Controller) phoneKey(a rdPhoneArgs, o rdPhoneKeyOpts, press func()) ui.Element {
	live.Else(&o.on, false)
	on, size := live.Of(o.on), float32(kit.FontHeading)
	if o.word {
		size = kit.FontBody
	}
	b := ui.ButtonBase().Key(o.id).KeepFocus().Label(o.label).AccessSelected(on).Style(s.MinWidth(o.w), s.Height(38), s.Radius(11), rdCenter(), s.NoShrink(true),
		rdInk(size, kit.WeightMedium, a.ch.fgPrimary), s.Pressed(s.Background(a.ch.pillHover)), kit.Holds(on, s.Background(a.ch.accent), s.TextColor(rdWhite)))
	if o.filled {
		b.Style(s.Background(a.ch.pillHover))
	}
	if o.word {
		b.Style(s.Padding(0, 8))
	}
	if press != nil {
		b.OnClick(func() {
			kit.PlayTouchHapticLight()
			press()
		})
	}
	return b.Children(func() {
		if o.icon != nil {
			o.icon.DrawView(20, s.Color{}, o.icon.Weight, true)
			return
		}
		rdLabel(o.label)
	})
}

func (r *Controller) renderPhoneKeys(st *remoteDesktopState, a rdPhoneArgs) {
	keys := &st.phone.keys
	tap := func(key string, mods ...string) func() {
		return func() { r.remoteDesktopSendKeyTap(key, mods...) }
	}
	openRow := func(row rdPhoneKeyRow) func() {
		return func() {
			if keys.row == row {
				keys.row = rdPhoneNoKeyRow
			} else {
				keys.row = row
			}
			keys.held = ""
			r.syncRemoteDesktopNativeInteraction()
		}
	}
	shows := func(row rdPhoneKeyRow) func() bool { return func() bool { return keys.row == row } }
	const (
		pasteW, hideW, side, gap = float32(54), float32(46), float32(8), float32(6)
	)
	ui.Column().Key("rd-phone-keys").Style(s.Width(s.Fill), s.NoShrink(true), s.Background(a.ch.barBg), s.BorderColor(a.ch.pillBorder), s.BorderWidth(0.5, 0, 0, 0)).Children(func() {
		live.From(func() rdPhoneKeyRow { return keys.row }, func(row rdPhoneKeyRow) {
			switch row {
			case rdPhoneArrowRow:
				r.renderPhoneArrowKeys(st, a)
			case rdPhoneFnRow:
				rdAcross("rd-phone-fn-row").Style(s.Width(s.Fill), s.Height(rdPhoneFnH)).Children(func() {
					ui.Row().Style(s.Padding(6, side, 0, side), s.Gap(4), s.Align(s.Center)).Children(func() {
						for i := 1; i <= 12; i++ {
							name := fmt.Sprintf("%d", i)
							r.phoneKey(a, rdPhoneKeyOpts{id: "rd-kb-fn-F" + name, label: "F" + name, w: 42}, tap("f"+name))
						}
					})
				})
			}
		})
		ui.Row().Key("rd-phone-key-row").Style(s.Width(s.Fill), s.Height(rdPhoneKeysH), s.Padding(0, side), s.Gap(gap), s.Align(s.Center)).Children(func() {
			r.phoneKey(a, rdPhoneKeyOpts{id: "rd-phone-paste", label: a.tx.TerminalKeyPaste(), w: pasteW, filled: true}, r.remoteDesktopPasteFromPhone)
			rdAcross("rd-phone-keys-scroll").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
				ui.Row().Style(s.Height(s.Fill), s.Gap(gap), s.Align(s.Center)).Children(func() {
					ui.Row().Key("rd-phone-keys-first").Style(s.Width(func() float32 { return max(220, a.room().w-2*side-2*gap-pasteW-hideW) }), s.NoShrink(true),
						s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
						r.phoneKey(a, rdPhoneKeyOpts{id: "remote-desktop-tap-esc", label: strings.ToLower(a.tx.RemoteDesktopKeyEsc()), w: 38}, tap("escape"))
						r.phoneKey(a, rdPhoneKeyOpts{id: "remote-desktop-tap-tab", label: strings.ToLower(a.tx.RemoteDesktopKeyTab()), w: 38}, tap("tab"))
						live.From(func() bool { return r.remoteDesktopHostPlatform(st) == "windows" }, func(windows bool) { r.renderPhoneModifiers(st, a, windows) })
						arrows := rdArrowsIcon
						r.phoneKey(a, rdPhoneKeyOpts{id: "rd-phone-arrows", label: a.tx.RemoteDesktopPhoneArrows(), w: 36, icon: &arrows, on: shows(rdPhoneArrowRow)}, openRow(rdPhoneArrowRow))
					})
					live.From(func() []rdAppKeyItem { return r.phoneAppKeyRow(st, a.tx) }, func(row []rdAppKeyItem) {
						for _, k := range row {
							r.phoneKey(a, rdPhoneKeyOpts{id: "rd-kb-app-" + itoa(uint64(k.at)), label: k.name, w: 46, word: true}, tap(k.combo.key, k.combo.mods...))
						}
					})
					r.phoneKey(a, rdPhoneKeyOpts{id: "rd-kb-fn-toggle", label: "Fn", w: 40, on: shows(rdPhoneFnRow)}, openRow(rdPhoneFnRow))
				})
			})
			hide := kit.RDKeyboardHideIcon
			r.phoneKey(a, rdPhoneKeyOpts{id: "rd-kb-dismiss", label: a.tx.RemoteDesktopHideKeyboard(), w: hideW, icon: &hide, filled: true}, func() { r.closeMobileSoftKeyboard(st) })
		})
	})
}

var rdArrowsIcon = kit.IconRef{Weight: kit.RDMoreIcon.Weight, SVG: ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor"><path d="M8 .9l2.500 3.400h-5zM8 15.100l-2.500-3.400h5zM.9 8l3.400-2.500v5zM15.100 8l-3.400 2.500v-5z"/><circle cx="8" cy="8" r="1.300"/></svg>`))}

func (r *Controller) renderPhoneArrowKeys(st *remoteDesktopState, a rdPhoneArgs) {
	c, keys := ui.Current(), &st.phone.keys
	live.Sync(func() {
		// A held arrow repeats.
		if keys.held == "" {
			return
		}
		left := keys.next.Sub(c.Now())
		if left <= 0 {
			r.remoteDesktopSendKeyTap(keys.held)
			left = rdPhoneRepeatEvery
			keys.next = c.Now().Add(left)
		}
		live.Again(left)
	})
	ui.Row().Key("rd-phone-arrow-row").Style(s.Width(s.Fill), s.Height(rdPhoneArrowsH), s.Padding(6, 8, 0, 8), s.Gap(6)).Children(func() {
		for _, arrow := range []struct{ id, sign, key string }{
			{"left", "◀", "arrowleft"}, {"down", "▼", "arrowdown"}, {"up", "▲", "arrowup"}, {"right", "▶", "arrowright"},
		} {
			b := r.phoneKey(a, rdPhoneKeyOpts{id: "rd-kb-" + arrow.id, label: arrow.sign, filled: true}, nil)
			b.Style(s.Grow(1), s.Basis(0), s.Height(42)).DragAxis().OnPointer(func(ev ui.PointerEvent) {
				switch ev.Kind {
				case ui.PointerPress:
					kit.PlayTouchHapticLight()
					r.remoteDesktopSendKeyTap(arrow.key)
					keys.held, keys.next, keys.touched = arrow.key, c.Now().Add(rdPhoneRepeatAfter), true
				case ui.PointerMove:
					live.Quiet()
				default:
					keys.held = ""
				}
			}).OnClick(func() {
				// For a keyboard, assistive use, and tests.
				if keys.touched {
					keys.touched = false
					return
				}
				r.remoteDesktopSendKeyTap(arrow.key)
			})
		}
	})
}

func (r *Controller) renderPhoneModifiers(st *remoteDesktopState, a rdPhoneArgs, windows bool) {
	size := float32(kit.FontHeading)
	if windows {
		size = kit.FontLabel // names in place of signs
	}
	c, kb := ui.Current(), &st.softKB
	for _, mod := range []struct{ id, key string }{{"ctrl", "control"}, {"alt", "alt"}, {"shift", "shift"}, {"cmd", "command"}} {
		sign, on := r.remoteDesktopModifierSymbol(st, a.tx, mod.id), live.Of(func() bool { return kb.modifiers[mod.id] })
		ui.ButtonBase().Key("remote-desktop-mod-"+mod.id).KeepFocus().Label(sign).AccessSelected(on).Style(s.MinWidth(33), s.Height(38), s.Radius(11),
			s.Direction(s.Vertical), s.Gap(1.5), rdCenter(), s.NoShrink(true), rdInk(size, kit.WeightMedium, a.ch.fgPrimary),
			s.Pressed(s.Background(a.ch.pillHover)), kit.Holds(on, s.Background(a.ch.accent), s.TextColor(rdWhite))).
			OnPointer(func(ev ui.PointerEvent) {
				switch ev.Kind {
				case ui.PointerPress:
					if kb.modPointerHandled == nil {
						kb.modPointerHandled = map[string]bool{}
					}
					kb.modPointerHandled[mod.id] = true
					kit.PlayTouchHapticSelection()
					r.remoteDesktopModifierPressDown(mod.id, mod.key, c.Now())
				case ui.PointerRelease:
					r.remoteDesktopModifierPressUp(mod.id, mod.key, c.Now())
				case ui.PointerCancel:
					delete(kb.modPointerHandled, mod.id)
					r.remoteDesktopModifierPressCancel(mod.id, mod.key)
				default:
					live.Quiet()
				}
			}).
			OnClick(func() {
				// For a keyboard, assistive use, and tests.
				if kb.modPointerHandled[mod.id] {
					delete(kb.modPointerHandled, mod.id)
					return
				}
				if _, pending := kb.modHoldStart[mod.id]; pending {
					return
				}
				kit.PlayTouchHapticSelection()
				r.remoteDesktopTapModifier(mod.id, mod.key, c.Now())
			}).Children(func() {
			rdLabel(sign)
			live.Show(func() bool { return kb.modLocked[mod.id] }, func() {
				// Pressed twice: it stays until it is pressed again.
				ui.Box().Style(rdSize(12, 2), s.Radius(1), s.Background(rdWhite))
			})
		})
	}
}

// remoteDesktopPasteFromPhone types what the phone has on its clipboard: the
// computer gets the clipboard first and then pastes it, so that pictures and
// long texts arrive whole.
func (r *Controller) remoteDesktopPasteFromPhone() {
	st := r.remoteDesktopState()
	if st.cursorClip.clipboardSyncDisabled {
		r.remoteDesktopSyncClipboardToHost() // the user asked for this one
	}
	mod := "cmd"
	if r.remoteDesktopHostPlatform(st) == "windows" {
		mod = "ctrl"
	}
	r.remoteDesktopSendKeyTap("v", mod)
}
