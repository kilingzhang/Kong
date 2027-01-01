package remotedesktop

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
)

// A press on a menu's own button closes the menu, and does not open it again as
// it lifts.
func TestMenuButtonClosesItsMenu(t *testing.T) {
	r, h := newTestController(t)
	st := r.remoteDesktopState()
	st.open, st.gen, st.label = true, 1, "Mac Studio"
	st.phase, st.sessionID, st.leaseID = remoteDesktopStreaming, "rhs", "lease"
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Name: "Studio Display", Width: 1920, Height: 1080, IsMain: true}}
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.decoder.jpeg = makeMockRemoteMacScreen(320, 180)
	tt := ui.NewTester(func() { r.WindowView() }, 1240, 780)
	tt.Frame()
	tx := h.Tx()
	for _, menu := range []struct {
		button string
		open   *bool
	}{
		{tx.RemoteDesktopCommands(), &st.menusA.cmdMenuOpen},
		{tx.RemoteDesktopPrivacyTitle(), &st.ensurePrivacyUIState().menuOpen},
	} {
		at, ok := tt.AccessNamed(menu.button)
		if !ok {
			t.Fatalf("no button %q; texts=%v", menu.button, tt.Texts())
		}
		for _, want := range []bool{true, false, true} {
			tt.ClickAt(ui.Point{X: at.Bounds.X + at.Bounds.W/2, Y: at.Bounds.Y + at.Bounds.H/2})
			tt.Advance(time.Second)
			if *menu.open != want {
				t.Fatalf("%q: open is %v after a press, want %v", menu.button, *menu.open, want)
			}
		}
		tt.Key(0, ui.KeyEscape)
		tt.Advance(time.Second)
		if *menu.open {
			t.Fatalf("Escape does not close %q", menu.button)
		}
	}
}

// A finger on the picture leaves the phone's keyboard up.
func TestTapKeepsThePhoneKeyboard(t *testing.T) {
	s := newPhoneScene(t, 390, 844, false)
	s.click(s.h.Tx().RemoteDesktopPhoneType())
	s.tt.SetInsets(59, 0, 336, 0)
	s.draw()
	picture := s.at(s.h.Tx().RemoteDesktopSurfaceLabel())
	at := ui.Point{X: picture.X + picture.W/2, Y: picture.Y + 60}
	s.tt.FingerDown(at)
	s.tt.FingerUp(at)
	s.draw()
	if typing, _ := s.tt.TextInputActive(); !typing || !s.st.softKB.keyboardOpen {
		t.Fatalf("a tap put the keyboard away: typing %v, open %v", typing, s.st.softKB.keyboardOpen)
	}
	s.click("esc")
	if typing, _ := s.tt.TextInputActive(); !typing || !s.st.softKB.keyboardOpen {
		t.Fatal("a key over the keyboard put it away")
	}
}
