package kit

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// ResizePauseSettleDelay is how long pointer movement must pause during an
// active split or sidebar drag before panes reflow to the paused width.
const ResizePauseSettleDelay = 140 * time.Millisecond

// WorkspaceResizeAxis identifies which axis a workspace drag-resize moves.
type WorkspaceResizeAxis uint8

const (
	ResizeAxisNone WorkspaceResizeAxis = iota
	ResizeAxisHorizontal
	ResizeAxisVertical
)

// Cursor returns the platform resize cursor corresponding to a.
func (a WorkspaceResizeAxis) Cursor() ui.Cursor {
	switch a {
	case ResizeAxisHorizontal:
		return ui.CursorResizeEW
	case ResizeAxisVertical:
		return ui.CursorResizeNS
	default:
		return ui.CursorDefault
	}
}

// WorkspaceResizePhase publishes the active drag-resize phase across panes on a window root.
type WorkspaceResizePhase struct {
	Active      bool
	Moving      bool
	Axis        WorkspaceResizeAxis
	LastMoveAt  time.Time
	seenInFrame bool
}

type workspaceResizePhaseKey struct{}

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

// SetWorkspaceResizePhase marks a drag-resize interaction active for the current frame.
func SetWorkspaceResizePhase(c *ui.Context, axis WorkspaceResizeAxis, moving bool, lastMoveAt time.Time) {
	st := workspaceResizePhaseState(c)
	if st == nil {
		return
	}
	st.Active = true
	st.Moving = moving
	st.Axis = axis
	st.LastMoveAt = lastMoveAt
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

// WorkspaceResizeMoving reports whether a workspace or split divider is actively sliding.
func WorkspaceResizeMoving(c *ui.Context) bool {
	st := workspaceResizePhaseState(c)
	return st != nil && st.Active && st.Moving
}

// ResizeSmoothWebViewOpts configures a WebView wrapper that avoids synchronous
// DOM reflow during active split/sidebar dragging while preserving visual clip and rounding.
type ResizeSmoothWebViewOpts struct {
	Radius     float32
	Background ui.Color
}

type webViewResizeFreeze struct {
	frozen  bool
	frozenW float32
	frozenH float32
}

// RenderResizeSmoothWebView wraps wv in a clipping container that holds the
// inner WebView layout size steady while a workspace divider is actively sliding,
// then snaps back to Fill once dragging pauses or finishes.
func RenderResizeSmoothWebView(c *ui.Context, key string, wv ui.NativeWebView, opts ResizeSmoothWebViewOpts) ui.Element {
	wrap := ui.Box(c.Key(key)).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Clip()
	if opts.Background.A > 0 {
		wrap.Background(opts.Background)
	}
	if opts.Radius > 0 {
		wrap.Radius(opts.Radius)
	}
	st := ui.Local(wrap, "wv-resize-freeze", func() webViewResizeFreeze {
		return webViewResizeFreeze{}
	})
	if WorkspaceResizeMoving(c) {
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
		web := ui.WebView(c.Key(key+"-wv"), wv)
		if st.frozen && st.frozenW > 1 && st.frozenH > 1 {
			// Hold the inner WKWebView frame constant so only the parent clip layer
			// resizes via CoreAnimation without synchronous DOM layout IPC.
			web.Absolute().Left(0).Top(0).Width(st.frozenW).Height(st.frozenH)
			return
		}
		web.Fill()
		if opts.Radius > 0 {
			web.Radius(opts.Radius).Clip()
		}
	})
	return wrap
}
