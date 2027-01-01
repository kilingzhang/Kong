package kit

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// While a divider is dragged a shield lies over the pages, which keep their
// width until the pointer rests.
func TestADraggedDividerHoldsThePages(t *testing.T) {
	wv := &ui.TestWebView{}
	width := ui.NewSignal(float32(500))
	var window *ui.Context
	var wrap, page ui.Element
	var moving bool
	tt := ui.NewTesterWith(func() {
		window = ui.Current()
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Style(s.Grow(1), s.Height(s.Fill))
			ui.Box().Style(s.Dynamic(func() s.Attr { return s.Width(width.Get()) }), s.Height(s.Fill), s.NoShrink(true), s.Overflow(s.Clip)).Children(func() {
				wrap = RenderResizeSmoothSurface("page", func() bool { return true }, ResizeSmoothWebViewOpts{Radius: 8, Background: s.RGB(255, 255, 255)}, func() ui.Element {
					page = ui.WebView(wv)
					return page
				})
			})
		})
		RenderWorkspaceResizeOverlay()
		ui.Effect(func() { moving = WorkspaceResizeMoving() })
	}, 900, 600, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	settle := func() {
		for range 3 {
			tt.Frame()
		}
	}
	settle()
	if tt.WebViewAt(ui.Point{X: 650, Y: 300}) != wv || page.Bounds().W != 500 || moving {
		t.Fatalf("at rest the page is %v wide, moving %v", page.Bounds().W, moving)
	}
	if tt.FrameRequested() {
		t.Fatal("frames are asked for at rest")
	}

	window.Post(func() { SetWorkspaceResizePhase(ResizeAxisHorizontal) })
	width.Set(320)
	settle()
	if tt.WebViewAt(ui.Point{X: 750, Y: 300}) != nil || tt.Cursor() == s.CursorDefault {
		t.Fatalf("no shield lies over the page while it is dragged, cursor %v", tt.Cursor())
	}
	if !moving || page.Bounds().W != 500 || wrap.Bounds().W != 320 {
		t.Fatalf("moving %v, the page is %v wide in %v", moving, page.Bounds().W, wrap.Bounds().W)
	}

	// The pointer rests, still down.
	tt.Advance(ResizePauseSettleDelay + 20*time.Millisecond)
	settle()
	if moving || page.Bounds().W != 320 {
		t.Fatalf("after a pause it moves %v, the page is %v wide", moving, page.Bounds().W)
	}
	if tt.WebViewAt(ui.Point{X: 750, Y: 300}) != nil {
		t.Fatal("the shield is gone while the pointer is down")
	}

	window.Post(ClearWorkspaceResizePhase)
	settle()
	if tt.WebViewAt(ui.Point{X: 750, Y: 300}) != wv || tt.FrameRequested() {
		t.Fatalf("after the drag the page does not get the pointer, or frames go on: %v", tt.FrameRequested())
	}
}

// The window's edge being dragged holds the pages as a divider does, without a
// shield. One jump does not.
func TestTheWindowsEdgeHoldsThePages(t *testing.T) {
	wv := &ui.TestWebView{}
	var window *ui.Context
	var wrap, page ui.Element
	var moving bool
	tt := ui.NewTesterWith(func() {
		window = ui.Current()
		wrap = RenderResizeSmoothSurface("page", func() bool { return true }, ResizeSmoothWebViewOpts{Background: s.RGB(255, 255, 255)}, func() ui.Element {
			page = ui.WebView(wv)
			return page
		}).Style(s.Height(s.Fill))
		RenderWorkspaceResizeOverlay()
		ui.Effect(func() { moving = WorkspaceResizeMoving() })
	}, 900, 600, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	tt.Frame()
	if moving || page.Bounds().W != 900 {
		t.Fatalf("at first it moves %v, the page is %v wide", moving, page.Bounds().W)
	}
	tt.Resize(720, 600)
	tt.Frame()
	if moving || page.Bounds().W != 720 {
		t.Fatalf("after one jump it moves %v, the page is %v wide", moving, page.Bounds().W)
	}
	tt.Resize(660, 600)
	tt.Frame()
	if !moving || page.Bounds().W != 720 || wrap.Bounds().W != 660 {
		t.Fatalf("while the edge is dragged it moves %v, the page is %v wide in %v", moving, page.Bounds().W, wrap.Bounds().W)
	}
	if tt.WebViewAt(ui.Point{X: 300, Y: 300}) != wv {
		t.Fatal("a shield lies over the page")
	}
	tt.Advance(ResizePauseSettleDelay + 20*time.Millisecond)
	tt.Frame()
	tt.Frame()
	if moving || page.Bounds().W != 660 || tt.FrameRequested() {
		t.Fatalf("after a pause it moves %v, the page is %v wide, frames go on %v", moving, page.Bounds().W, tt.FrameRequested())
	}

	// Something dragged over the pages has the shield, and holds nothing.
	window.Post(func() { SetPointerDragShield(ResizeAxisGrab) })
	tt.Frame()
	tt.MoveTo(ui.Point{X: 300, Y: 300})
	if moving || tt.WebViewAt(ui.Point{X: 300, Y: 300}) != nil || tt.Cursor() != s.CursorGrabbing {
		t.Fatalf("over a drag: moves %v, page %v, cursor %v", moving, tt.WebViewAt(ui.Point{X: 300, Y: 300}), tt.Cursor())
	}
	window.Post(ClearWorkspaceResizePhase)
	tt.Frame()
	tt.Frame()
	if tt.WebViewAt(ui.Point{X: 300, Y: 300}) != wv || tt.FrameRequested() {
		t.Fatal("the shield stays, or frames go on")
	}
}

// A scrubber follows the pointer wherever it goes, over a page as well.
func TestAScrubberFollowsThePointer(t *testing.T) {
	wv := &ui.TestWebView{}
	at := -1.0
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Style(s.Height(200), s.Width(s.Fill)).Children(func() { ui.WebView(wv).Style(s.Width(s.Fill), s.Height(s.Fill)) })
			ui.Row().Style(s.Height(40), s.Width(s.Fill)).Children(func() {
				BindScrubberDrag(ui.ButtonBase().Style(s.Width(400), s.Height(20)).Label("Seek"), func() bool { return true }, func(frac float64) { at = frac })
			})
		})
		RenderWorkspaceResizeOverlay()
	}, 400, 300, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	over := ui.Point{X: 200, Y: 100}
	tt.Frame()
	if tt.WebViewAt(over) != wv {
		t.Fatal("the page does not get the pointer")
	}
	tt.Press(ui.Point{X: 100, Y: 210}, 0)
	tt.Frame()
	if tt.WebViewAt(over) != nil || at < .24 || at > .26 {
		t.Fatalf("pressed at a quarter it stands at %v, the page under it is %v", at, tt.WebViewAt(over))
	}
	if tt.MoveTo(ui.Point{X: 300, Y: 60}); at < .74 || at > .76 {
		t.Fatalf("far above three quarters it stands at %v", at)
	}
	if tt.MoveTo(ui.Point{X: 500, Y: 60}); at != 1 {
		t.Fatalf("past the end it stands at %v", at)
	}
	tt.Release(ui.Point{X: 500, Y: 60})
	tt.Frame()
	tt.Frame()
	if tt.WebViewAt(over) != wv || tt.FrameRequested() {
		t.Fatal("after it the page does not get the pointer, or frames go on")
	}
}
