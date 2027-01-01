package remotedesktop

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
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
	on     bool
	word   bool // a name, which needs less size than a sign
}

func (r *Controller) phoneKey(c *ui.Context, a rdPhoneArgs, o rdPhoneKeyOpts, onClick func()) ui.Element {
	b := ui.ButtonBase(c.Key(o.id)).MinWidth(o.w).Height(38).Radius(11).Center().Shrink(0).KeepFocus().Label(o.label).AccessSelected(o.on)
	fg := a.ch.fgPrimary
	if o.word {
		b.Padding(0, 8)
	}
	switch {
	case o.on:
		b.Background(a.ch.accent)
		fg = ui.Hex("#FFFFFF")
	case b.Pressed() || o.filled:
		b.Background(a.ch.pillHover)
	}
	b.Children(func() {
		if o.icon != nil {
			o.icon.DrawView(c, 20, fg, o.icon.Weight, true)
			return
		}
		size := float32(kit.FontHeading)
		if o.word {
			size = kit.FontBody
		}
		ui.Text(c, o.label).FontSize(size).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
	})
	if onClick != nil {
		b.OnClick(func() {
			kit.PlayTouchHapticLight(c)
			onClick()
		})
	}
	return b
}

// refocusPhoneKeyboard keeps the keyboard up after a key of Kong's own row.
func (r *Controller) refocusPhoneKeyboard(c *ui.Context, st *remoteDesktopState) {
	if st.softKB.keyboardOpen && !st.nativeKeyboard() {
		st.softKB.kbFocusBind = true
		st.softKB.kbHandle.Focus(c)
	}
}

func (r *Controller) renderPhoneKeys(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	if st.softKB.modifiers == nil {
		st.softKB.modifiers = map[string]bool{}
	}
	keys := &st.phone.keys
	windows := r.remoteDesktopHostPlatform(st) == "windows"
	tap := func(key string, mods ...string) func() {
		return func() {
			r.remoteDesktopSendKeyTap(key, mods...)
			r.refocusPhoneKeyboard(c, st)
		}
	}
	openRow := func(row rdPhoneKeyRow) func() {
		return func() {
			if keys.row == row {
				row = rdPhoneNoKeyRow
			}
			keys.row, keys.held = row, ""
			r.refocusPhoneKeyboard(c, st)
			r.host.InvalidateAllWindows()
		}
	}
	const (
		pasteW, hideW, side, gap = float32(54), float32(46), float32(8), float32(6)
	)
	mid := max(220, a.w-2*side-2*gap-pasteW-hideW)

	ui.Column(c.Key("rd-phone-keys")).FillWidth().Shrink(0).Background(a.ch.barBg).
		BorderWidth(0.5, 0, 0, 0).BorderColor(a.ch.pillBorder).Children(func() {
		switch keys.row {
		case rdPhoneArrowRow:
			r.renderPhoneArrowKeys(c, st, a)
		case rdPhoneFnRow:
			ui.ScrollHorizontal(c.Key("rd-phone-fn-row")).FillWidth().Height(rdPhoneFnH).Scrollbars(false).Children(func() {
				ui.Row(c).Padding(6, side, 0, side).Gap(4).AlignItems(ui.Center).Children(func() {
					for i := 1; i <= 12; i++ {
						name := fmt.Sprintf("f%d", i)
						r.phoneKey(c, a, rdPhoneKeyOpts{id: "rd-kb-fn-F" + name[1:], label: "F" + name[1:], w: 42}, tap(name))
					}
				})
			})
		}
		ui.Row(c.Key("rd-phone-key-row")).FillWidth().Height(rdPhoneKeysH).Padding(0, side).Gap(gap).AlignItems(ui.Center).Children(func() {
			r.phoneKey(c, a, rdPhoneKeyOpts{id: "rd-phone-paste", label: a.tx.TerminalKeyPaste(), w: pasteW, filled: true}, func() {
				r.remoteDesktopPasteFromPhone()
				r.refocusPhoneKeyboard(c, st)
			})
			ui.ScrollHorizontal(c.Key("rd-phone-keys-scroll")).Grow(1).MinWidth(0).FillHeight().Scrollbars(false).Children(func() {
				ui.Row(c).FillHeight().Gap(gap).AlignItems(ui.Center).Children(func() {
					ui.Row(c.Key("rd-phone-keys-first")).Width(mid).Shrink(0).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
						r.phoneKey(c, a, rdPhoneKeyOpts{id: "remote-desktop-tap-esc", label: strings.ToLower(a.tx.RemoteDesktopKeyEsc()), w: 38}, tap("escape"))
						r.phoneKey(c, a, rdPhoneKeyOpts{id: "remote-desktop-tap-tab", label: strings.ToLower(a.tx.RemoteDesktopKeyTab()), w: 38}, tap("tab"))
						r.renderPhoneModifiers(c, st, a, windows)
						arrows := rdArrowsIcon
						r.phoneKey(c, a, rdPhoneKeyOpts{
							id: "rd-phone-arrows", label: a.tx.RemoteDesktopPhoneArrows(), w: 36, icon: &arrows, on: keys.row == rdPhoneArrowRow,
						}, openRow(rdPhoneArrowRow))
					})
					for _, k := range r.phoneAppKeyRow(st, a.tx) {
						r.phoneKey(c, a, rdPhoneKeyOpts{id: "rd-kb-app-" + itoa(uint64(k.at)), label: k.name, w: 46, word: true}, tap(k.combo.key, k.combo.mods...))
					}
					r.phoneKey(c, a, rdPhoneKeyOpts{id: "rd-kb-fn-toggle", label: "Fn", w: 40, on: keys.row == rdPhoneFnRow}, openRow(rdPhoneFnRow))
				})
			})
			hide := kit.RDKeyboardHideIcon
			r.phoneKey(c, a, rdPhoneKeyOpts{id: "rd-kb-dismiss", label: a.tx.RemoteDesktopHideKeyboard(), w: hideW, icon: &hide, filled: true}, func() {
				r.closeMobileSoftKeyboard(c, st)
				r.host.InvalidateAllWindows()
			})
		})
	})
}

var rdArrowsIcon = kit.IconRef{Weight: kit.RDMoreIcon.Weight, SVG: ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor"><path d="M8 .9l2.500 3.400h-5zM8 15.100l-2.500-3.400h5zM.9 8l3.400-2.500v5zM15.100 8l-3.400 2.500v-5z"/><circle cx="8" cy="8" r="1.300"/></svg>`))}

func (r *Controller) renderPhoneArrowKeys(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	keys := &st.phone.keys
	if keys.held != "" {
		if keys.next.IsZero() {
			keys.next = c.Now().Add(rdPhoneRepeatAfter) // the time is known only while drawing
		}
		if left := keys.next.Sub(c.Now()); left > 0 {
			c.After(left)
		} else {
			r.remoteDesktopSendKeyTap(keys.held)
			keys.next = c.Now().Add(rdPhoneRepeatEvery)
			c.After(rdPhoneRepeatEvery)
		}
	}
	ui.Row(c.Key("rd-phone-arrow-row")).FillWidth().Height(rdPhoneArrowsH).Padding(6, 8, 0, 8).Gap(6).Children(func() {
		for _, ar := range []struct{ id, sign, key string }{
			{"left", "◀", "arrowleft"}, {"down", "▼", "arrowdown"}, {"up", "▲", "arrowup"}, {"right", "▶", "arrowright"},
		} {
			b := r.phoneKey(c, a, rdPhoneKeyOpts{id: "rd-kb-" + ar.id, label: ar.sign, filled: true}, nil).Grow(1).Basis(0).Height(42)
			b.HandleInput(func(ev ui.InputEvent) bool {
				switch ev.Kind {
				case ui.InputPointerDown:
					kit.PlayTouchHapticLight(c)
					r.remoteDesktopSendKeyTap(ar.key)
					keys.held, keys.next, keys.touched = ar.key, time.Time{}, true
				case ui.InputPointerUp:
					keys.held = ""
					r.refocusPhoneKeyboard(c, st)
				case ui.InputPointerMove:
					return keys.held == ar.key
				default:
					return false
				}
				r.host.InvalidateAllWindows()
				return true
			})
			b.OnClick(func() {
				if keys.touched {
					keys.touched = false
					return
				}
				r.remoteDesktopSendKeyTap(ar.key)
			})
		}
	})
}

func (r *Controller) renderPhoneModifiers(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs, windows bool) {
	size := float32(kit.FontHeading)
	if windows {
		size = kit.FontLabel // names in place of signs
	}
	for _, mod := range []struct{ id, key string }{{"ctrl", "control"}, {"alt", "alt"}, {"shift", "shift"}, {"cmd", "command"}} {
		sign := r.remoteDesktopModifierSymbol(st, a.tx, mod.id)
		on, locked := st.softKB.modifiers[mod.id], st.softKB.modLocked[mod.id]
		b := ui.ButtonBase(c.Key("remote-desktop-mod-" + mod.id)).MinWidth(33).Height(38).Radius(11).Center().Shrink(0).
			KeepFocus().Label(sign).AccessSelected(on)
		fg := a.ch.fgPrimary
		if on {
			b.Background(a.ch.accent)
			fg = ui.Hex("#FFFFFF")
		} else if b.Pressed() {
			b.Background(a.ch.pillHover)
		}
		b.Children(func() {
			ui.Column(c).AlignItems(ui.Center).Gap(1.5).Children(func() {
				ui.Text(c, sign).FontSize(size).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
				if locked {
					// Pressed twice: it stays until it is pressed again.
					ui.Box(c).Size(12, 2).Radius(1).Background(ui.Hex("#FFFFFF"))
				}
			})
		})
		b.HandleInput(func(ev ui.InputEvent) bool {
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
			case ui.InputPointerUp:
				if ev.Canceled {
					delete(st.softKB.modPointerHandled, mod.id)
					r.remoteDesktopModifierPressCancel(mod.id, mod.key)
				} else {
					r.remoteDesktopModifierPressUp(mod.id, mod.key, ev.Time)
				}
			default:
				return false
			}
			r.refocusPhoneKeyboard(c, st)
			r.host.InvalidateAllWindows()
			return true
		})
		// For a keyboard, assistive use, and tests.
		b.OnClick(func() {
			if st.softKB.modPointerHandled[mod.id] {
				delete(st.softKB.modPointerHandled, mod.id)
				return
			}
			if _, pending := st.softKB.modHoldStart[mod.id]; pending {
				return
			}
			kit.PlayTouchHapticSelection(c)
			r.remoteDesktopTapModifier(mod.id, mod.key, time.Now())
			r.refocusPhoneKeyboard(c, st)
			r.host.InvalidateAllWindows()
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
