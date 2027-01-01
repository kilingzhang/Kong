package remotedesktop

import (
	"context"
	"math"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// Where the user types on the computer. A tap into a text field there opens the
// phone's keyboard by itself, and while the keyboard is up the picture keeps
// the place of the next letter in view.

const (
	// rdFieldAfterTap gives the computer time to move its focus after a tap.
	rdFieldAfterTap = 220 * time.Millisecond
	// rdFieldEvery is how often the place is asked while the user types.
	rdFieldEvery = 700 * time.Millisecond
	// rdFieldTapSpan is how far the finger may wander, as a part of the picture.
	rdFieldTapSpan = 0.015
)

type rdFieldState struct {
	downX, downY float64
	down         bool
	asking       bool
	// again is set when something happened while the last answer was awaited.
	again bool
	// opens is set after a tap, whose answer may open the keyboard.
	opens bool
	// known is set while the computer tells the place of the next letter, given
	// as a part of the picture.
	known bool
	x, y  float64
	// unknownTo is a computer that cannot tell.
	unknownTo *kongrpc.Client
}

// noteInput watches what goes to the computer for a tap, after which a text
// field may have the focus, and for typing, which moves the next letter.
func (r *Controller) noteInput(st *remoteDesktopState, events []kongproto.RemoteHostInputEvent) {
	if r.host.IsDesktopPlatform() || st.isAppleShare() || st.client == nil || st.phone.field.unknownTo == st.client {
		return
	}
	f := &st.phone.field
	for _, ev := range events {
		switch ev.Kind {
		case "mouse_down":
			f.down, f.downX, f.downY = ev.Button == "left", ev.X, ev.Y
		case "mouse_up":
			if f.down && math.Hypot(ev.X-f.downX, ev.Y-f.downY) < rdFieldTapSpan {
				f.opens = true
				r.askTextField(st, rdFieldAfterTap)
			}
			f.down = false
		case "text", "key_up":
			if st.softKB.keyboardOpen {
				r.askTextField(st, rdFieldEvery)
			}
		}
	}
}

// askTextField asks the computer after a while whether a text field has the
// focus, and where the next letter goes.
func (r *Controller) askTextField(st *remoteDesktopState, after time.Duration) {
	f := &st.phone.field
	if st.client == nil || f.unknownTo == st.client {
		return
	}
	if f.asking {
		f.again = true
		return
	}
	f.asking = true
	gen, client, display := st.gen, st.client, st.target.DisplayID
	go func() {
		time.Sleep(after)
		var out kongproto.RemoteHostTextField
		err := client.Call(context.Background(), "remotehost.text_field", kongproto.RemoteHostTextFieldInput{DisplayID: display}, &out)
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			f := &cur.phone.field
			f.asking = false
			if err != nil {
				f.opens, f.again, f.known = false, false, false
				if unknownToHost(err) {
					f.unknownTo = client
				}
				return
			}
			r.textFieldAnswer(cur, out)
		})
	}()
}

func (r *Controller) textFieldAnswer(st *remoteDesktopState, out kongproto.RemoteHostTextField) {
	f := &st.phone.field
	f.known, f.x, f.y = out.HasSpot, out.X, out.Y
	opens := f.opens
	f.opens = false
	if f.again {
		f.again = false
		f.opens = opens
		r.askTextField(st, rdFieldAfterTap)
		return
	}
	if opens && out.Editable && !st.softKB.keyboardOpen && st.leaseID != "" && st.phone.panel == rdPhoneNoPanel &&
		!st.menusA.mobileSheetOpen && !st.unlockUI.unlockModalOpen && !st.phone.appKeys.form.open {
		r.openPhoneKeyboard(st)
	}
	r.keepTypingInLook(st)
	r.syncRemoteDesktopNativeInteraction()
}
