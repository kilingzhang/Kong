package remotedesktop

import (
	"runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/remoteview"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The phone's own keyboard while a computer shows. On an iPhone or iPad the
// native view that draws the picture holds it; elsewhere a hidden field does.

var phoneViewHoldsKeyboard = runtime.GOOS == "ios"

// nativeKeyboard reports whether the view that draws the picture also holds the
// phone's keyboard.
func (st *remoteDesktopState) nativeKeyboard() bool {
	return phoneViewHoldsKeyboard && st.svc != nil && st.usesNativeVideoSurface()
}

func (st *remoteDesktopState) hasVisualFrameReady() bool {
	if st == nil {
		return false
	}
	return (!st.codec.IsVideo() && !st.isAppleShare()) || st.decoder.hasDecodedFrame || st.decoder.jpeg != nil || st.decoder.videoBitmap != nil
}

func (r *Controller) closeMobileSoftKeyboard(st *remoteDesktopState) {
	if st == nil {
		return
	}
	st.softKB.keyboardOpen = false
	st.phone.keys = rdKeysState{}
	st.phone.field.known = false
	r.syncRemoteDesktopNativeInteraction()
	if st.nativeKeyboard() {
		_ = st.svc.SetKeyboardVisible(false)
	}
}

// openPhoneKeyboard brings the keyboard up and asks where the next letter goes,
// so that the picture can keep that place in view.
func (r *Controller) openPhoneKeyboard(st *remoteDesktopState) {
	st.softKB.keyboardOpen = true
	st.menusA.mobileSheetOpen = false
	st.phone.closePanel()
	r.askTextField(st, 0)
	r.syncRemoteDesktopNativeInteraction()
	if st.nativeKeyboard() {
		_ = st.svc.SetKeyboardVisible(true)
	}
}

// slideOnSpaceBar moves the text cursor of the computer as a finger slides on
// the phone's space bar. A modifier that is held for one key, as ⇧ to select,
// holds for the whole slide.
func (r *Controller) slideOnSpaceBar(st *remoteDesktopState, act remoteview.InputAction) {
	if !act.Active {
		st.phone.slide = remoteview.Slide{}
		r.remoteDesktopConsumeStickyModifiers()
		return
	}
	var presses []kongproto.RemoteHostInputEvent
	mods := remoteDesktopEventModifiers(st, 0)
	for _, key := range st.phone.slide.Arrows(act.DeltaX, act.DeltaY) {
		for _, kind := range [...]string{"key_down", "key_up"} {
			presses = append(presses, kongproto.RemoteHostInputEvent{Kind: kind, DisplayID: st.target.DisplayID, Key: key, Modifiers: mods})
		}
	}
	if len(presses) > 0 && st.leaseID != "" && st.target.Kind == "display" {
		r.sendRemoteDesktopInput(presses)
	}
}

func (r *Controller) toggleMobileSoftKeyboard(st *remoteDesktopState) {
	if st.softKB.keyboardOpen {
		r.closeMobileSoftKeyboard(st)
	} else {
		r.openPhoneKeyboard(st)
	}
	r.host.InvalidateAllWindows()
}

func (r *Controller) openMobileControlSheet(st *remoteDesktopState) {
	if st == nil {
		return
	}
	st.closeMenus()
	st.menusA.mobileSheetOpen = true
	r.closeMobileSoftKeyboard(st)
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

// renderRDMobileKBInput is the field that holds the phone's keyboard where the
// picture's view does not. It lasts while the keyboard is up, and what is typed
// goes on to the computer at once.
func (r *Controller) renderRDMobileKBInput(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, floating bool) {
	if st.nativeKeyboard() {
		return
	}
	typed := ui.NewSignal("")
	field := kit.AsTyped(ui.TextInputBase(typed)).ReturnKey(ui.ReturnSend).
		OnPaste(func(text string) bool {
			if text != "" {
				r.remoteDesktopDispatchVirtualText(text)
			}
			return true
		}).
		OnTextKey(func(k ui.TextKey) bool {
			name := remoteDesktopKeyName(k.Key)
			if name == "" {
				return false
			}
			r.remoteDesktopSendKeyTap(name, remoteDesktopModifierList(k.Mods)...)
			return true
		}).
		OnChange(func() {
			text := typed.Peek()
			typed.Set("")
			if text != "" {
				r.remoteDesktopDispatchVirtualText(text)
			}
		}).
		OnSubmit(func() { r.remoteDesktopSendKeyTap("return") })
	place := s.Of(s.Width(s.Fill), s.Height(2))
	if floating {
		place = s.Of(s.Position(s.Absolute), s.Top(0), s.Left(0), rdSize(2, 2))
	}
	field.Key("rd-mobile-kb-input").Label(tx.RemoteDesktopKeyboardInput()).Style(place, s.Padding(0), s.Opacity(0), s.FontSize(kit.FontReading), s.TextColor(ch.fgPrimary)).
		OnFocus(func(in bool) {
			if !in && st.softKB.keyboardOpen {
				r.closeMobileSoftKeyboard(st) // the system put the keyboard away
			}
		})
	field.Focus()
}
