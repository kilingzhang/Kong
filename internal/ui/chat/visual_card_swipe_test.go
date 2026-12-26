package chat

import (
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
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
		tt := ui.NewTesterWith(func(c *ui.Context) {
			kit.SetWorkspacePresentation(c, true, false, false)
			p := kit.Colors(false)
			ui.Text(c, "The chat")
			native.ctrl.renderAgentCardFullscreenOverlay(c, &chatPaneRenderCtx{
				T: c.Theme(), P: p, Tones: kit.AgentChatTones(1, c.Theme(), p), Tx: locales.In("en"), Blk: native.blk, Pv: native.pv,
			})
		}, w, h, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
		frames := func(n int) {
			for range n {
				tt.Advance(16 * time.Millisecond)
				tt.Frame()
			}
		}
		for _, from := range []struct {
			name     string
			x, y, dx float32
			web      bool // whether a finger there reaches the web view
		}{{"the middle", 130, 480, 230, true}, {"the header", 130, 30, 230, false}, {"the edge", 6, 420, 240, false}} {
			open := kind.open
			native.ctrl.openCardFullscreen(&open)
			frames(20)
			if native.ctrl.cardFullscreenForBlock(native.blk.ID) == nil {
				t.Fatalf("%s: did not open", kind.name)
			}
			if kind.web {
				if got := tt.WebViewAt(from.x, from.y) != nil; got != from.web {
					t.Errorf("a finger at %s reaches the page: %v, want %v", from.name, got, from.web)
				}
				if from.web {
					continue
				}
			}
			tt.FingerDown(from.x, from.y)
			frames(3)
			for i := range 10 {
				tt.Advance(16 * time.Millisecond)
				tt.FingerMove(from.x+from.dx*float32(i+1)/10, from.y+4)
				tt.Frame()
			}
			tt.FingerUp(from.x+from.dx, from.y+4)
			frames(30)
			if native.ctrl.cardFullscreenForBlock(native.blk.ID) != nil {
				t.Errorf("%s: a swipe from %s did not close it", kind.name, from.name)
			}
			native.ctrl.closeCardFullscreen()
			frames(4)
		}
	}
}
