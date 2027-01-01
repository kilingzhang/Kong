package remotedesktop

import (
	"slices"
	"strings"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/remoteview"
)

// slideOver is a finger on the space bar that goes the given ways and lifts.
func (s *phoneScene) slideOver(ways ...[2]float64) {
	s.t.Helper()
	for _, w := range ways {
		s.r.handleRemoteDesktopPointerOrKeyAction(s.st, remoteview.InputAction{Kind: "slide", DeltaX: w[0], DeltaY: w[1], Active: true})
	}
	s.r.handleRemoteDesktopPointerOrKeyAction(s.st, remoteview.InputAction{Kind: "slide"})
}

func (s *phoneScene) expectTyped(want ...string) {
	s.t.Helper()
	for i, w := range want {
		if got := s.typed(); got != w {
			s.t.Fatalf("key %d of %v was %s", i, want, got)
		}
	}
}

func TestSlideOnTheSpaceBarMovesTheCursor(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	s.slideOver([2]float64{12, 1}, [2]float64{12, 1}, [2]float64{0, -30})
	s.expectTyped("<arrowright>", "<arrowright>", "<arrowup>")

	// What is left of one slide does not count for the next.
	s.slideOver([2]float64{-9, 0})
	s.slideOver([2]float64{-9, 0})
	s.r.remoteDesktopDispatchVirtualText("a")
	s.expectTyped("a")

	// ⇧ holds for all of a slide, and for nothing after it.
	s.st.softKB.modifiers["shift"] = true
	s.slideOver([2]float64{-22, 0}, [2]float64{-10, 0})
	s.r.remoteDesktopDispatchVirtualText("b")
	s.expectTyped("<shift+arrowleft>", "<shift+arrowleft>", "<shift+arrowleft>", "b")
}

// newIPhoneScene is a phone whose picture is a native view.
func newIPhoneScene(t *testing.T) (*phoneScene, *fakeRemoteViewService) {
	t.Helper()
	was := phoneViewHoldsKeyboard
	phoneViewHoldsKeyboard = true
	t.Cleanup(func() { phoneViewHoldsKeyboard = was })
	s := newPhoneScene(t, 390, 844, true)
	view := &fakeRemoteViewService{}
	s.st.svc = view
	s.st.codec = kongproto.RemoteHostCodecH264
	return s, view
}

func TestTheKeyRowLeavesTheBarFree(t *testing.T) {
	s, _ := newIPhoneScene(t)
	s.st.surface = fakeRemoteSurface{h: 1}
	msg := s.h.Tx()
	esc := strings.ToLower(msg.RemoteDesktopKeyEsc())
	s.click(msg.RemoteDesktopPhoneType())

	// With a real keyboard no other one comes up, and the bar stays in use.
	key, bar := s.at(esc), s.at(msg.RemoteDesktopPhoneType())
	if key.Y+key.H > bar.Y {
		t.Fatalf("the keys at %v lie over the bar at %v", key, bar)
	}

	s.tt.SetInsets(59, 0, 336, 0)
	s.draw()
	if key = s.at(esc); key.Y+key.H > 844-336 {
		t.Fatalf("the keys at %v lie under the keyboard", key)
	}
	if _, found := s.tt.AccessNamed(msg.RemoteDesktopPhoneType()); found {
		t.Fatal("the bar shines through the keyboard")
	}
}

func TestTheViewOfThePictureHoldsTheKeyboard(t *testing.T) {
	s, view := newIPhoneScene(t)

	s.click(s.h.Tx().RemoteDesktopPhoneType())
	s.draw()
	if !s.st.softKB.keyboardOpen || !slices.Equal(view.keyboard, []bool{true}) {
		t.Fatalf("open %v, asked %v", s.st.softKB.keyboardOpen, view.keyboard)
	}
	if _, found := s.tt.Find(s.h.Tx().RemoteDesktopKeyboardInput()); found {
		t.Fatal("a second field waits for the keyboard")
	}
	s.click(strings.ToLower(s.h.Tx().RemoteDesktopKeyEsc()))
	s.expectTyped("<escape>")
	if len(view.keyboard) != 1 {
		t.Fatalf("a key of Kong's row moved the keyboard: %v", view.keyboard)
	}

	// The phone puts it away, as with the key on an iPad.
	s.r.handleRemoteDesktopStateAction(s.st, s.st.gen, remoteview.InputAction{Kind: "keyboard"})
	s.draw()
	if s.st.softKB.keyboardOpen {
		t.Fatal("the keys stay without a keyboard")
	}
}
