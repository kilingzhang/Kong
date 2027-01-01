package kit

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TestBackSwipeStripLeavesWebPage checks that a finger from the screen's edge
// goes back over a web page, which has every other finger, and scrolls what
// the page stands in.
func TestBackSwipeStripLeavesWebPage(t *testing.T) {
	wv := &ui.TestWebView{}
	var swiped *Swiped
	scroll := ui.NewScrollState()
	left := 0
	tt := ui.NewTesterWith(func() {
		page := ui.Column().Key("page").Style(s.Width(s.Fill), s.Height(s.Fill))
		swiped = BackSwipe{Back: func() { left++ }}.Follow(page)
		page.Children(func() {
			RenderResizeSmoothWebView("wv", wv, ResizeSmoothWebViewOpts{BackSwipe: true})
			ui.Box().Key("scrolls").Style(s.Width(s.Fill), s.Height(300)).Children(func() {
				ui.ScrollView().Key("scroll").TrackScroll(scroll).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Box().Style(s.Width(s.Fill), s.Height(1200))
				})
				BackSwipeStrip(scroll)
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
		tt.FingerDown(ui.Point{X: x, Y: y})
		frames(2)
		for i := 1; i <= 8; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.FingerMove(ui.Point{X: x + dx*float32(i)/8, Y: y + dy*float32(i)/8})
			tt.Frame()
		}
		tt.FingerUp(ui.Point{X: x + dx, Y: y + dy})
		frames(30)
	}
	frames(3)
	if tt.WebViewAt(ui.Point{X: 5, Y: 200}) != nil || tt.WebViewAt(ui.Point{X: 60, Y: 200}) != wv {
		t.Fatalf("the edge belongs to %v, the rest to %v", tt.WebViewAt(ui.Point{X: 5, Y: 200}), tt.WebViewAt(ui.Point{X: 60, Y: 200}))
	}
	drag(5, 200, 240, 3)
	if left != 1 || swiped.X() != 0 {
		t.Fatalf("left %d times, at %v", left, swiped.X())
	}
	drag(5, 760, 3, -160)
	if left != 1 || scroll.Y() < 100 {
		t.Fatalf("a finger up the edge should scroll: left %d times, scrolled %v", left, scroll.Y())
	}
}

// TestBackSwipeSidewaysLeavesWideContent checks a page that scrolls both ways:
// a swipe goes back from anywhere while the content stands at its start and from
// the edge while it is scrolled, one elsewhere scrolls, and a button beside the
// edge keeps its taps.
func TestBackSwipeSidewaysLeavesWideContent(t *testing.T) {
	scroll := ui.NewScrollState()
	left, taps, wide := 0, 0, ui.NewSignal(float32(900))
	tt := ui.NewTesterWith(func() {
		SetWorkspacePresentation(true, false, false)
		page := ui.Box().Key("page").Style(s.Width(s.Fill), s.Height(s.Fill))
		BackSwipe{Back: func() { left++ }}.Follow(page)
		page.Children(func() {
			ui.ScrollView().Style(s.Overflow(s.ScrollBoth), s.Width(s.Fill), s.Height(s.Fill)).Key("scroll").TrackScroll(scroll).Children(func() {
				ui.Column().Style(s.Dynamic(func() s.Attr { return s.Width(wide.Get()) }), s.Height(2400)).Children(func() {
					// A finger beside a button goes to it: these stand all
					// along the edge, as a diff's line numbers do.
					for i := range 80 {
						ui.ButtonBase().Key(i).Style(s.Margin(0, 0, 0, 8), s.Width(80), s.Height(28)).OnClick(func() { taps++ })
					}
				})
			})
			BackSwipeSideways(scroll)
		})
	}, 390, 844, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
	frames := func(n int) {
		for range n {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	drag := func(x, y, dx, dy float32) {
		tt.FingerDown(ui.Point{X: x, Y: y})
		frames(2)
		for i := 1; i <= 8; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.FingerMove(ui.Point{X: x + dx*float32(i)/8, Y: y + dy*float32(i)/8})
			tt.Frame()
		}
		tt.FingerUp(ui.Point{X: x + dx, Y: y + dy})
		frames(60)
	}
	frames(3)
	tt.FingerDown(ui.Point{X: 14, Y: 314})
	frames(2)
	tt.FingerUp(ui.Point{X: 14, Y: 314})
	frames(4)
	if taps != 1 {
		t.Fatalf("a tap beside the edge reached the button %d times", taps)
	}
	drag(200, 500, -120, 2)
	if left != 0 || scroll.X() < 60 {
		t.Fatalf("a swipe on the content: left %d times, scrolled %v", left, scroll.X())
	}
	drag(4, 500, 2, -160)
	if left != 0 || scroll.Y() < 100 {
		t.Fatalf("a finger up the edge: left %d times, scrolled %v", left, scroll.Y())
	}
	drag(4, 500, 240, 3)
	if left != 1 {
		t.Fatalf("a swipe from the edge left %d times", left)
	}
	for range 5 {
		if scroll.X() > 0 {
			drag(150, 500, 200, 2)
		}
	}
	if left != 1 || scroll.X() != 0 {
		t.Fatalf("scrolling back to the start: left %d times, stands at %v", left, scroll.X())
	}
	drag(150, 500, 200, 2)
	if left != 2 {
		t.Fatalf("a swipe over content at its start left %d times", left-1)
	}
	// So it does over content that fits.
	wide.Set(300)
	frames(4)
	drag(200, 500, 240, 3)
	if left != 3 {
		t.Fatalf("a swipe over content that fits left %d times", left-2)
	}
}

// TestScrubberKeepsItsDragsOnASwipedPage drags a player's scrubber on a page
// that a swipe goes back from.
func TestScrubberKeepsItsDragsOnASwipedPage(t *testing.T) {
	var swiped *Swiped
	at, left := 0.0, false
	tt := ui.NewTesterWith(func() {
		page := ui.Column().Key("page").Style(s.Width(s.Fill), s.Height(s.Fill))
		swiped = BackSwipe{Back: func() { left = true }}.Follow(page)
		page.Children(func() {
			ui.Box().Style(s.Height(100))
			BindScrubberDrag(ui.ButtonBase().Key("scrub").Style(s.Width(s.Fill), s.Height(30)).Label("Seek"), func() bool { return true }, func(f float64) { at = f })
		})
	}, 400, 600, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
	tt.Frame()
	tt.FingerDown(ui.Point{X: 100, Y: 115})
	for x := float32(110); x <= 340; x += 10 {
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(ui.Point{X: x, Y: 116})
		tt.Frame()
	}
	if at < .8 || swiped.X() != 0 {
		t.Fatalf("the scrubber is at %v, the page at %v", at, swiped.X())
	}
	tt.FingerUp(ui.Point{X: 340, Y: 116})
	for range 20 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if left {
		t.Fatal("scrubbing left the page")
	}
}
