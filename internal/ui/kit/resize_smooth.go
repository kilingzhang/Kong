package kit

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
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
func (a WorkspaceResizeAxis) Cursor() ui.Cursor {
	switch a {
	case ResizeAxisHorizontal:
		return ui.CursorResizeEW
	case ResizeAxisVertical:
		return ui.CursorResizeNS
	case ResizeAxisGrab:
		return ui.CursorGrabbing
	case ResizeAxisNWSE:
		return ui.CursorResizeNWSE
	default:
		return ui.CursorDefault
	}
}

// WorkspaceResizePhase publishes the active drag-resize phase across panes on a window root.
type WorkspaceResizePhase struct {
	Active      bool
	Moving      bool
	Shield      bool
	Axis        WorkspaceResizeAxis
	LastMoveAt  time.Time
	seenInFrame bool
}

type workspaceResizePhaseKey struct{}

type windowResizeTrackerKey struct{}

type windowResizeTracker struct {
	initialized  bool
	moving       bool
	lastW        float32
	lastH        float32
	lastChangeAt time.Time
}

func workspaceResizePhaseState(c *ui.Context) *WorkspaceResizePhase {
	if c == nil {
		return nil
	}
	return ui.Local(c.Root(), workspaceResizePhaseKey{}, func() WorkspaceResizePhase {
		return WorkspaceResizePhase{}
	})
}

// BeginWorkspaceResizeFrame starts per-frame drag-resize tracking on c's window root
// and settles Moving once pointer movement pauses for ResizePauseSettleDelay.
func BeginWorkspaceResizeFrame(c *ui.Context) {
	st := workspaceResizePhaseState(c)
	if st == nil {
		return
	}
	st.seenInFrame = false
	if st.Active && st.Moving && !st.LastMoveAt.IsZero() && c.Now().Sub(st.LastMoveAt) >= ResizePauseSettleDelay {
		st.Moving = false
	}
}

// ObserveWindowLiveResize detects continuous multi-frame OS window size changes
// and activates Moving freeze semantics without mounting a pointer shield.
func ObserveWindowLiveResize(c *ui.Context) {
	if c == nil {
		return
	}
	winW, winH := c.Size()
	if winW <= 0 || winH <= 0 {
		return
	}
	now := c.Now()
	tr := ui.Local(c.Root(), windowResizeTrackerKey{}, func() windowResizeTracker {
		return windowResizeTracker{}
	})
	if !tr.initialized {
		tr.initialized = true
		tr.lastW = winW
		tr.lastH = winH
		tr.lastChangeAt = now
		return
	}
	if math.Abs(float64(winW-tr.lastW)) >= 1 || math.Abs(float64(winH-tr.lastH)) >= 1 {
		dt := now.Sub(tr.lastChangeAt)
		if tr.moving || (dt > 0 && dt <= windowLiveResizeBurstWindow) {
			tr.moving = true
		}
		tr.lastW = winW
		tr.lastH = winH
		tr.lastChangeAt = now
	} else if tr.moving && now.Sub(tr.lastChangeAt) >= ResizePauseSettleDelay {
		tr.moving = false
	}
	if !tr.moving {
		return
	}
	st := workspaceResizePhaseState(c)
	if st == nil {
		return
	}
	st.Active = true
	st.Moving = true
	st.LastMoveAt = tr.lastChangeAt
	st.seenInFrame = true
}

// SetWorkspaceResizePhase marks a drag-resize interaction active for the current frame
// and requests the full-window pointer shield.
func SetWorkspaceResizePhase(c *ui.Context, axis WorkspaceResizeAxis, moving bool, lastMoveAt time.Time) {
	st := workspaceResizePhaseState(c)
	if st == nil {
		return
	}
	st.Active = true
	st.Moving = moving
	st.Shield = true
	st.Axis = axis
	st.LastMoveAt = lastMoveAt
	st.seenInFrame = true
}

// SetPointerDragShield activates the full-window pointer shield during move or
// scrubber drags without triggering pane-width resize freezes.
func SetPointerDragShield(c *ui.Context, axis WorkspaceResizeAxis) {
	st := workspaceResizePhaseState(c)
	if st == nil {
		return
	}
	st.Active = true
	st.Moving = false
	st.Shield = true
	st.Axis = axis
	st.LastMoveAt = time.Time{}
	st.seenInFrame = true
}

// ClearWorkspaceResizePhase resets active drag-resize state on c's window root.
func ClearWorkspaceResizePhase(c *ui.Context) {
	st := workspaceResizePhaseState(c)
	if st == nil {
		return
	}
	*st = WorkspaceResizePhase{}
}

// FinishWorkspaceResizeFrame clears stale drag-resize state if no active handle
// reported in this frame and returns the finalized phase for shield/timer scheduling.
func FinishWorkspaceResizeFrame(c *ui.Context) WorkspaceResizePhase {
	st := workspaceResizePhaseState(c)
	if st == nil {
		return WorkspaceResizePhase{}
	}
	if st.Active && !st.seenInFrame {
		*st = WorkspaceResizePhase{}
	}
	return *st
}

// RenderWorkspaceResizeOverlay finishes the per-frame resize phase, mounts the
// full-window drag shield overlay when requested, and schedules pause settle.
func RenderWorkspaceResizeOverlay(c *ui.Context) WorkspaceResizePhase {
	phase := FinishWorkspaceResizeFrame(c)
	if !phase.Active {
		return phase
	}
	if phase.Shield {
		ui.Overlay(c, func() {
			shield := ui.Box(c.Key("workspace-resize-shield")).Absolute().Fill().ZIndex(9999).Cursor(phase.Axis.Cursor())
			shield.ObserveInput(func(ev ui.InputEvent) {
				if ev.Kind == ui.InputPointerUp {
					ClearWorkspaceResizePhase(c)
				}
			})
		})
	}
	if phase.Moving {
		rem := ResizePauseSettleDelay - c.Now().Sub(phase.LastMoveAt)
		if rem > 0 {
			c.After(rem)
		} else {
			c.Invalidate()
		}
	}
	return phase
}

// WorkspaceResizeMoving reports whether a workspace or split divider is actively sliding.
func WorkspaceResizeMoving(c *ui.Context) bool {
	st := workspaceResizePhaseState(c)
	return st != nil && st.Active && st.Moving
}

// ResizeSmoothWebViewOpts configures a surface wrapper that avoids synchronous
// child reflow during active divider/window dragging while preserving clip and rounding.
type ResizeSmoothWebViewOpts struct {
	Radius     float32
	Background ui.Color
	// BackSwipe has a swipe from the screen's left edge go back over the
	// surface, which on a phone keeps every other finger to itself.
	BackSwipe bool
}

type webViewResizeFreeze struct {
	frozen  bool
	frozenW float32
	frozenH float32
}

// RenderResizeSmoothSurface wraps buildChild() in a clipping container that holds the
// child layout size constant while WorkspaceResizeMoving(c) is active (when enabled),
// then snaps back to Fill once dragging pauses or finishes.
func RenderResizeSmoothSurface(c *ui.Context, key string, enabled bool, opts ResizeSmoothWebViewOpts, buildChild func() ui.Element) ui.Element {
	wrap := ui.Box(c.Key(key)).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Clip()
	if opts.Background.A > 0 {
		wrap.Background(opts.Background)
	}
	if opts.Radius > 0 {
		wrap.Radius(opts.Radius)
	}
	st := ui.Local(wrap, "surf-resize-freeze", func() webViewResizeFreeze {
		return webViewResizeFreeze{}
	})
	if enabled && WorkspaceResizeMoving(c) {
		if !st.frozen {
			b := wrap.LayoutBounds()
			if b.W <= 1 || b.H <= 1 {
				b = wrap.Bounds()
			}
			if b.W > 1 && b.H > 1 {
				st.frozen = true
				st.frozenW = b.W
				st.frozenH = b.H
			}
		}
	} else {
		st.frozen = false
	}
	wrap.Children(func() {
		child := buildChild()
		if st.frozen && st.frozenW > 1 && st.frozenH > 1 {
			// Hold the inner surface frame constant so only the parent clip layer
			// resizes via CoreAnimation without synchronous child layout/IPC work.
			child.Absolute().Left(0).Top(0).Width(st.frozenW).Height(st.frozenH)
			return
		}
		child.Fill()
		if opts.Radius > 0 {
			child.Radius(opts.Radius).Clip()
		}
		if opts.BackSwipe {
			BackSwipeStrip(c, key+"-back", nil)
		}
	})
	return wrap
}

// RenderResizeSmoothWebView wraps wv in a clipping container that holds the
// inner WebView layout size steady while a workspace divider is actively sliding,
// then snaps back to Fill once dragging pauses or finishes.
func RenderResizeSmoothWebView(c *ui.Context, key string, wv ui.NativeWebView, opts ResizeSmoothWebViewOpts) ui.Element {
	return RenderResizeSmoothSurface(c, key, true, opts, func() ui.Element {
		return ui.WebView(c.Key(key+"-wv"), wv)
	})
}

type scrubberDragState struct {
	dragging bool
	lastX    float32
}

// BindScrubberDrag attaches single-pass, WebView-shielded horizontal scrubbing
// to scrub using PressedButton/PressedPointer and clamped X coordinates.
func BindScrubberDrag(c *ui.Context, scrub ui.Element, enabled bool, seekFrac func(float64)) bool {
	st := ui.Local(scrub, "scrub-drag", func() scrubberDragState {
		return scrubberDragState{}
	})
	btn, ok := scrub.PressedButton()
	pressed := enabled && ok && btn == 0
	seekAtCurrentX := func() {
		if !enabled || seekFrac == nil {
			return
		}
		b := scrub.LayoutBounds()
		if b.W <= 0 {
			return
		}
		px, _, _ := scrub.PointerPosition()
		seekFrac(max(0.0, min(1.0, float64(px)/float64(b.W))))
	}
	if pressed {
		scrub.PressedPointer()
		px, _, _ := scrub.PointerPosition()
		if !st.dragging || math.Abs(float64(px-st.lastX)) >= 0.5 {
			st.lastX = px
			if b := scrub.LayoutBounds(); b.W > 0 && seekFrac != nil {
				seekFrac(max(0.0, min(1.0, float64(px)/float64(b.W))))
			}
		}
		st.dragging = true
		SetPointerDragShield(c, ResizeAxisNone)
	} else if st.dragging {
		st.dragging = false
		ClearWorkspaceResizePhase(c)
	}
	scrub.OnClick(seekAtCurrentX)
	KeepSidewaysDrag(scrub)
	return pressed
}
