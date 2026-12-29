package kit

import (
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// TestBackSwipeStripLeavesWebPage checks that a finger from the screen's edge
// goes back over a web page, which has every other finger, and scrolls what
// the page stands in.
func TestBackSwipeStripLeavesWebPage(t *testing.T) {
	wv := &mygo.WebView{}
	var offset ui.Point
	var scroll ui.ScrollState
	left := 0
	tt := ui.NewTesterWith(func(c *ui.Context) {
		page := ui.Column(c.Key("page")).Fill()
		if _, back := (BackSwipe{Offset: &offset}).Follow(c, page); back {
			left++
		}
		page.Children(func() {
			RenderResizeSmoothWebView(c, "wv", wv, ResizeSmoothWebViewOpts{BackSwipe: true})
			ui.Box(c.Key("scrolls")).FillWidth().Height(300).Children(func() {
				ui.Scroll(c.Key("scroll")).TrackScroll(&scroll).Fill().Children(func() {
					ui.Box(c).FillWidth().Height(1200)
				})
				BackSwipeStrip(c, "strip", &scroll)
			})
		})
	}, 390, 844, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
	frames := func(n int) {
		for range n {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	drag := func(x, y, dx, dy float32) {
		tt.FingerDown(x, y)
		frames(2)
		for i := 1; i <= 8; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.FingerMove(x+dx*float32(i)/8, y+dy*float32(i)/8)
			tt.Frame()
		}
		tt.FingerUp(x+dx, y+dy)
		frames(30)
	}
	frames(3)
	if tt.WebViewAt(5, 200) != nil || tt.WebViewAt(60, 200) != wv {
		t.Fatalf("the edge belongs to %v, the rest to %v", tt.WebViewAt(5, 200), tt.WebViewAt(60, 200))
	}
	drag(5, 200, 240, 3)
	if left != 1 || offset != (ui.Point{}) {
		t.Fatalf("left %d times, at %v", left, offset)
	}
	drag(5, 760, 3, -160)
	if left != 1 || scroll.Y < 100 {
		t.Fatalf("a finger up the edge should scroll: left %d times, scrolled %v", left, scroll.Y)
	}
}

// TestBackSwipeSidewaysLeavesWideContent checks a page that scrolls both ways:
// a swipe goes back from anywhere while the content stands at its start and from
// the edge while it is scrolled, one elsewhere scrolls, and a button beside the
// edge keeps its taps.
func TestBackSwipeSidewaysLeavesWideContent(t *testing.T) {
	var offset ui.Point
	var scroll ui.ScrollState
	left, taps, wide := 0, 0, float32(900)
	tt := ui.NewTesterWith(func(c *ui.Context) {
		SetWorkspacePresentation(c, true, false, false)
		page := ui.Box(c.Key("page")).Fill()
		if _, back := (BackSwipe{Offset: &offset}).Follow(c, page); back {
			left++
		}
		page.Children(func() {
			ui.ScrollBoth(c.Key("scroll")).TrackScroll(&scroll).Fill().Children(func() {
				ui.Column(c).Width(wide).Height(2400).Children(func() {
					// A finger beside a button goes to it: these stand all
					// along the edge, as a diff's line numbers do.
					for i := range 80 {
						ui.ButtonBase(c.Key(i)).Margin(0, 0, 0, 8).Size(80, 28).OnClick(func() { taps++ })
					}
				})
			})
			BackSwipeSideways(c, "strip", &scroll)
		})
	}, 390, 844, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
	frames := func(n int) {
		for range n {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	drag := func(x, y, dx, dy float32) {
		tt.FingerDown(x, y)
		frames(2)
		for i := 1; i <= 8; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.FingerMove(x+dx*float32(i)/8, y+dy*float32(i)/8)
			tt.Frame()
		}
		tt.FingerUp(x+dx, y+dy)
		frames(60)
	}
	frames(3)
	tt.FingerDown(14, 314)
	frames(2)
	tt.FingerUp(14, 314)
	frames(4)
	if taps != 1 {
		t.Fatalf("a tap beside the edge reached the button %d times", taps)
	}
	drag(200, 500, -120, 2)
	if left != 0 || scroll.X < 60 {
		t.Fatalf("a swipe on the content: left %d times, scrolled %v", left, scroll.X)
	}
	drag(4, 500, 2, -160)
	if left != 0 || scroll.Y < 100 {
		t.Fatalf("a finger up the edge: left %d times, scrolled %v", left, scroll.Y)
	}
	drag(4, 500, 240, 3)
	if left != 1 {
		t.Fatalf("a swipe from the edge left %d times", left)
	}
	for range 5 {
		if scroll.X > 0 {
			drag(150, 500, 200, 2)
		}
	}
	if left != 1 || scroll.X != 0 {
		t.Fatalf("scrolling back to the start: left %d times, stands at %v", left, scroll.X)
	}
	drag(150, 500, 200, 2)
	if left != 2 {
		t.Fatalf("a swipe over content at its start left %d times", left-1)
	}
	// So it does over content that fits.
	wide = 300
	frames(4)
	drag(200, 500, 240, 3)
	if left != 3 {
		t.Fatalf("a swipe over content that fits left %d times", left-2)
	}
}

// TestScrubberKeepsItsDragsOnASwipedPage drags a player's scrubber on a page
// that a swipe goes back from.
func TestScrubberKeepsItsDragsOnASwipedPage(t *testing.T) {
	var offset ui.Point
	at, left := 0.0, false
	tt := ui.NewTesterWith(func(c *ui.Context) {
		page := ui.Column(c.Key("page")).Fill()
		_, back := BackSwipe{Offset: &offset}.Follow(c, page)
		left = left || back
		page.Children(func() {
			ui.Box(c).Height(100)
			BindScrubberDrag(c, ui.ButtonBase(c.Key("scrub")).FillWidth().Height(30).Label("Seek"), true, func(f float64) { at = f })
		})
	}, 400, 600, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
	tt.Frame()
	tt.FingerDown(100, 115)
	for x := float32(110); x <= 340; x += 10 {
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(x, 116)
		tt.Frame()
	}
	if at < .8 || offset.X != 0 {
		t.Fatalf("the scrubber is at %v, the page at %v", at, offset)
	}
	tt.FingerUp(340, 116)
	for range 20 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if left {
		t.Fatal("scrubbing left the page")
	}
}
