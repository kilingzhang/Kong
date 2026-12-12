// Package overview renders a desktop-only live overview of sessions.
package overview

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

const (
	overviewProgressKey = "session-overview-open"
	overviewLayerKey    = "session-overview-layer"
	overviewContentKey  = "session-overview-content"
)

// Controller owns the overview's open state, entrance animation, focus, and scroll position.
type Controller struct {
	Open         bool
	PendingFocus bool
	FocusHandle  ui.Handle
	Scroll       ui.ScrollState
	Filter       StatusFilter
	OpenedAt     time.Time
	// FocusRestorePending notes that the overview took the keyboard focus
	// and still owes it to the workspace once it has gone.
	FocusRestorePending bool
	// FocusHeld records whether the overview held the keyboard focus in its
	// last open frame, so the workspace only takes it back when it is free.
	FocusHeld bool
}

// New constructs a closed session overview controller.
func New() *Controller {
	return &Controller{}
}

// Start opens the overview and resets transient presentation state.
func (ctrl *Controller) Start(now time.Time) {
	if ctrl == nil || ctrl.Open {
		return
	}
	ctrl.Open = true
	ctrl.PendingFocus = true
	ctrl.FocusRestorePending = true
	ctrl.Scroll = ui.ScrollState{}
	ctrl.OpenedAt = now
}

// Stop closes the overview while retaining scroll state for the close animation.
func (ctrl *Controller) Stop(now time.Time) {
	if ctrl == nil || !ctrl.Open {
		return
	}
	ctrl.Open = false
	ctrl.PendingFocus = false
	ctrl.OpenedAt = now
}

// TakeFocusRestore reports once that a closed overview has to give the
// keyboard focus back to the workspace.
func (ctrl *Controller) TakeFocusRestore() bool {
	if ctrl == nil || ctrl.Open || !ctrl.FocusRestorePending {
		return false
	}
	ctrl.FocusRestorePending = false
	return true
}

// Toggle opens or closes the overview.
func (ctrl *Controller) Toggle(now time.Time) {
	if ctrl == nil {
		return
	}
	if ctrl.Open {
		ctrl.Stop(now)
		return
	}
	ctrl.Start(now)
}

// VisibilityProgress animates the overview's full-window entrance and exit.
func (ctrl *Controller) VisibilityProgress(root ui.Element, c *ui.Context, motionDisabled bool) float32 {
	target := kit.BoolToFloat(ctrl.Open)
	if motionDisabled {
		return root.Jump(overviewProgressKey, target)
	}
	return root.AnimateTo(overviewProgressKey, target, ui.Animation{
		Duration: 220 * time.Millisecond,
		Ease:     kit.MotionEaseOut,
	})
}

// TransitionLayer paints the overview while it opens or closes over the workspace.
func (ctrl *Controller) TransitionLayer(c *ui.Context, args RenderArgs, progress float32) {
	progress = max(0, min(1, progress))
	layer := ui.Box(c.Key(overviewLayerKey)).
		Absolute().Top(0).Right(0).Bottom(0).Left(0).
		Opacity(progress).Clip()
	if !args.MotionDisabled && progress < 0.999 {
		scale := 0.992 + 0.008*progress
		layer.Scale(scale, scale)
	}
	if !ctrl.Open {
		layer.IgnoreInput(true)
	}
	layer.Children(func() {
		ctrl.Render(c, args)
	})
}
