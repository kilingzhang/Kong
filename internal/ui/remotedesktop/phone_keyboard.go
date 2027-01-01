package remotedesktop

import (
	"runtime"
	"time"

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

func (r *Controller) closeMobileSoftKeyboard(c *ui.Context, st *remoteDesktopState) {
	if st == nil {
		return
	}
	wasOpen := st.softKB.keyboardOpen
	st.softKB.keyboardOpen = false
	st.phone.keys = rdKeysState{}
	st.phone.field.known = false
	st.softKB.kbFocusBind = false
	st.softKB.kbPendingFocus = false
	st.softKB.kbFocusedAt = time.Time{}
	r.syncRemoteDesktopNativeInteraction()
	if c != nil && wasOpen {
		r.host.BlurFocusedInputs(c)
	}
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
		return
	}
	st.softKB.kbPendingFocus = true
	st.softKB.kbFocusBind = true
	st.softKB.kbFocusedAt = time.Time{}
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

func (r *Controller) toggleMobileSoftKeyboard(c *ui.Context, st *remoteDesktopState) {
	if st.softKB.keyboardOpen {
		r.closeMobileSoftKeyboard(c, st)
	} else {
		r.openPhoneKeyboard(st)
	}
	r.host.InvalidateAllWindows()
}

func (r *Controller) openMobileControlSheet(c *ui.Context, st *remoteDesktopState) {
	if st == nil {
		return
	}
	st.closeMenus()
	st.menusA.mobileSheetOpen = true
	r.closeMobileSoftKeyboard(c, st)
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

// renderRDMobileKBInput is the field that holds the phone's keyboard where the
// picture's view does not. What is typed goes on to the computer at once.
func (r *Controller) renderRDMobileKBInput(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, floating bool) {
	if st.nativeKeyboard() {
		return
	}
	kbIn := ui.TextInputBase(c.Key("rd-mobile-kb-input"), &st.softKB.kbInput).
		Bind(&st.softKB.kbHandle).FocusBind(&st.softKB.kbFocusBind, true)
	if floating {
		kbIn.Absolute().Top(0).Left(0).Size(2, 2).Padding(0).Opacity(0)
	} else {
		kbIn.FillWidth().Height(2).Padding(0).Opacity(0)
	}
	kbIn.FontSize(kit.FontReading).TextColor(ch.fgPrimary).
		Label(tx.RemoteDesktopKeyboardInput()).
		ReturnKey(ui.ReturnSend).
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
			txt := st.softKB.kbInput
			st.softKB.kbInput = ""
			if txt != "" {
				r.remoteDesktopDispatchVirtualText(txt)
			}
		}).
		OnSubmit(func() {
			r.remoteDesktopSendKeyTap("return")
		})
	if st.softKB.kbPendingFocus {
		st.softKB.kbPendingFocus = false
		st.softKB.kbFocusBind = true
		st.softKB.kbFocusedAt = time.Time{}
		st.softKB.kbHandle.Focus(c)
	} else if st.softKB.kbFocusBind {
		if st.softKB.kbFocusedAt.IsZero() {
			st.softKB.kbFocusedAt = time.Now()
		}
	} else if !st.softKB.kbFocusedAt.IsZero() {
		r.closeMobileSoftKeyboard(c, st)
		r.host.InvalidateAllWindows()
	}
}
