package chat

import (
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// TestFullscreenCardSwipesBack swipes a card in full screen away on the phone:
// from anywhere where Kong draws it, and from the left edge where its page is a
// web view, which has every other finger to itself.
func TestFullscreenCardSwipesBack(t *testing.T) {
	const w, h = 390, 844
	native := newNativeCardHarness(t, "swipe", writeNativeSpec(t, sampleNativeUISpec()), false, w, h)
	native.settle(t, "Full screen")
	if err := native.tt.Click("Full screen"); err != nil {
		t.Fatal(err)
	}
	native.tt.Frame()
	card := native.ctrl.cardFullscreenForBlock(native.blk.ID)
	if card == nil {
		t.Fatal("the card did not open")
	}
	page := new(mygo.WebView)
	html := &agentHTMLCardState{started: true, height: 2000, fullHeight: 2000, view: page, style: native.ctrl.agentHTMLCardStyleFor(false)}

	for _, kind := range []struct {
		name string
		open agentCardFullscreen
		web  bool
	}{
		{"native", agentCardFullscreen{blockID: card.blockID, title: "Report", native: card.native, nativePath: card.nativePath}, false},
		{"page", agentCardFullscreen{blockID: card.blockID, title: "Page", html: html}, true},
	} {
		tt := ui.NewTesterWith(func() {
			kit.InLook(func() { kit.SetWorkspacePresentation(true, false, false) }, func() {
				ui.Text("The chat")
				testPane(native.ctrl, native.blk, w).cardViewer()
			})
		}, w, h, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
		t.Cleanup(tt.Close)
		frames := func(n int) {
			for range n {
				tt.Advance(16 * time.Millisecond)
				tt.Frame()
			}
		}
		for _, from := range []struct {
			name     string
			x, y, dx float32
			web      bool // whether a web view has the finger there
		}{{"the middle", 130, 480, 230, true}, {"the header", 130, 30, 230, false}, {"the edge", 6, 420, 240, false}} {
			if kind.web && from.web {
				continue // The page has it: see TestBackSwipeStrip of kit.
			}
			open := kind.open
			native.ctrl.openCardFullscreen(&open)
			tells()
			frames(20)
			if native.ctrl.cardFullscreenForBlock(native.blk.ID) == nil {
				t.Fatalf("%s: did not open", kind.name)
			}
			tt.FingerDown(ui.Point{X: from.x, Y: from.y})
			frames(3)
			for i := range 10 {
				tt.Advance(16 * time.Millisecond)
				tt.FingerMove(ui.Point{X: from.x + from.dx*float32(i+1)/10, Y: from.y + 4})
				tt.Frame()
			}
			tt.FingerUp(ui.Point{X: from.x + from.dx, Y: from.y + 4})
			frames(30)
			if native.ctrl.cardFullscreenForBlock(native.blk.ID) != nil {
				t.Errorf("%s: a swipe from %s did not close it", kind.name, from.name)
			}
			native.ctrl.closeCardFullscreen()
			tells()
			frames(4)
		}
	}
}
