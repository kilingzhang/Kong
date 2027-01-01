package kit

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// ResizePauseSettleDelay is how long pointer movement must pause during an
// active split or sidebar drag before panes reflow to the paused width.
const ResizePauseSettleDelay = 140 * time.Millisecond

const windowLiveResizeBurstWindow = 180 * time.Millisecond

// WorkspaceResizeAxis identifies which axis a workspace drag-resize moves.
type WorkspaceResizeAxis uint8

const (
	ResizeAxisNone WorkspaceResizeAxis = iota
	ResizeAxisHorizontal
	ResizeAxisVertical
	ResizeAxisGrab
	ResizeAxisNWSE
)

// Cursor returns the platform resize cursor corresponding to a.
func (a WorkspaceResizeAxis) Cursor() s.CursorShape {
	switch a {
	case ResizeAxisHorizontal:
		return s.CursorResizeEW
	case ResizeAxisVertical:
		return s.CursorResizeNS
	case ResizeAxisGrab:
		return s.CursorGrabbing
	case ResizeAxisNWSE:
		return s.CursorResizeNWSE
	default:
		return s.CursorDefault
	}
}

// resizing is what a window knows about its panes being resized.
type resizing struct {
	moving ui.Signal[bool]                // a divider or the window's edge moves right now
	shield ui.Signal[bool]                // a drag is on, which web views are not to catch
	axis   ui.Signal[WorkspaceResizeAxis] // the cursor of that drag
	paused func()                         // stops the wait for a pause
}

// move tells that something moved, until it pauses.
func (r *resizing) move() {
	if r.paused != nil {
		r.paused()
	}
	r.moving.Set(true)
	r.paused = ui.Current().After(ResizePauseSettleDelay, r.rest)
}

func (r *resizing) rest() {
	if r.paused != nil {
		r.paused()
		r.paused = nil
	}
	r.moving.Set(false)
}

// SetWorkspaceResizePhase tells that a drag resized panes along axis. Call it for
// each move: once they pause, the panes take their new size, and
// ClearWorkspaceResizePhase ends the drag.
func SetWorkspaceResizePhase(axis WorkspaceResizeAxis) {
	r := &here().resizing
	r.move()
	r.shield.Set(true)
	r.axis.Set(axis)
}

// SetPointerDragShield tells that a drag is on that resizes no pane, as one that
// moves a window or a scrubber.
func SetPointerDragShield(axis WorkspaceResizeAxis) {
	r := &here().resizing
	r.rest()
	r.shield.Set(true)
	r.axis.Set(axis)
}

// ClearWorkspaceResizePhase ends the drag.
func ClearWorkspaceResizePhase() {
	r := &here().resizing
	r.rest()
	r.shield.Set(false)
}

// WorkspaceResizeMoving reports whether a divider or the window's edge moves.
func WorkspaceResizeMoving() bool { return here().resizing.moving.Get() }

// RenderWorkspaceResizeOverlay belongs into the window once. It keeps a drag from
// the web views it passes, and finds out when the window itself is resized.
func RenderWorkspaceResizeOverlay() {
	c := ui.Current()
	r := &here().resizing
	size := c.Size()
	var changed time.Time
	ui.Watch(size.Get, func(now, before ui.Size) {
		if before == (ui.Size{}) || AbsF(now.Width-before.Width) < 1 && AbsF(now.Height-before.Height) < 1 {
			return
		}
		// One change, as when the window is zoomed, is no resizing.
		if at := c.Now(); r.moving.Peek() || at.Sub(changed) <= windowLiveResizeBurstWindow && at != changed {
			r.move()
		}
		changed = c.Now()
	})
	ui.Show(r.shield.Get, func() {
		ui.Overlay(func() {
			ui.Box().Key("workspace-resize-shield").Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(9999), s.Dynamic(func() s.Attr { return s.Cursor(r.axis.Get().Cursor()) })).
				ObserveInput(func(ev ui.InputEvent) {
					if ev.Kind == ui.InputPointerUp {
						ClearWorkspaceResizePhase()
					}
				})
		})
	})
}

// ResizeSmoothWebViewOpts configures a surface wrapper that avoids synchronous
// child reflow during active divider/window dragging while preserving clip and rounding.
type ResizeSmoothWebViewOpts struct {
	Radius     float32
	Background s.Color
	// BackSwipe has a swipe from the screen's left edge go back over the
	// surface, which on a phone keeps every other finger to itself.
	BackSwipe bool
}

// RenderResizeSmoothSurface wraps what buildChild draws in a container that cuts
// it off. While a divider moves, and enabled holds, the child keeps its size:
// only the container is resized, and the child follows once the divider pauses.
func RenderResizeSmoothSurface(key string, enabled func() bool, opts ResizeSmoothWebViewOpts, buildChild func() ui.Element) ui.Element {
	wrap := ui.Box().Key(key).Style(s.Grow(1), s.Width(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Overflow(s.Clip))
	if opts.Background.A > 0 {
		wrap.Style(s.Background(opts.Background))
	}
	if opts.Radius > 0 {
		wrap.Style(s.Radius(opts.Radius))
	}
	held := ui.NewSignal(ui.Size{})
	enabled = live.Of(enabled)
	ui.Watch(func() bool { return WorkspaceResizeMoving() && enabled() }, func(hold, _ bool) {
		if b := wrap.LayoutBounds(); hold && b.W > 1 && b.H > 1 {
			held.Set(ui.Size{Width: b.W, Height: b.H})
		} else {
			held.Set(ui.Size{})
		}
	})
	wrap.Children(func() {
		child := buildChild().Style(s.Dynamic(func() s.Attr {
			if at := held.Get(); at.Width > 0 {
				return s.Of(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(at.Width), s.Height(at.Height))
			}
			return s.Of(s.Width(s.Fill), s.Height(s.Fill))
		}))
		if opts.Radius > 0 {
			child.Style(s.Radius(opts.Radius), s.Overflow(s.Clip))
		}
		if opts.BackSwipe {
			BackSwipeStrip(nil)
		}
	})
	return wrap
}

// RenderResizeSmoothWebView wraps wv in a clipping container that holds the
// inner WebView layout size steady while a workspace divider is actively sliding,
// then snaps back to Fill once dragging pauses or finishes.
func RenderResizeSmoothWebView(key string, wv ui.NativeWebView, opts ResizeSmoothWebViewOpts) ui.Element {
	return RenderResizeSmoothSurface(key, func() bool { return true }, opts, func() ui.Element {
		return ui.WebView(wv).Key(key + "-wv")
	})
}

// BindScrubberDrag has a press on scrub seek to where it is, and a drag from
// there go on seeking, wherever the pointer goes. It tells whether a drag is on.
func BindScrubberDrag(scrub ui.Element, enabled func() bool, seekFrac func(float64)) func() bool {
	dragging := ui.NewSignal(false)
	last := float32(0)
	ends := func() {
		if dragging.Peek() {
			dragging.Set(false)
			ClearWorkspaceResizePhase()
		}
	}
	ui.OnCleanup(ends)
	scrub.OnPointer(func(ev ui.PointerEvent) {
		w := scrub.LayoutBounds().W
		switch {
		case ev.Kind == ui.PointerRelease || ev.Kind == ui.PointerCancel:
			ends()
			return
		case ev.Button != 0 || w <= 0 || !enabled():
			return
		case ev.Kind == ui.PointerPress:
			dragging.Set(true)
			SetPointerDragShield(ResizeAxisNone)
		case ev.Kind != ui.PointerMove || !dragging.Peek() || AbsF(ev.X-last) < 0.5:
			return
		}
		last = ev.X
		seekFrac(float64(max(0, min(1, ev.X/w))))
	})
	scrub.DragAxis(s.Horizontal)
	return dragging.Get
}
