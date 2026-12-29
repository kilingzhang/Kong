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

// Arrangement is how the tiles of the wall are laid out.
type Arrangement uint8

const (
	// ArrangeEven shares the window evenly among the tiles.
	ArrangeEven Arrangement = iota
	// ArrangeFocus gives the first tile the full height at the left.
	ArrangeFocus
)

// tileDrag is a tile held by its title line.
type tileDrag struct {
	id           string
	grabX, grabY float32
	fromX, fromY float32
	moved        bool
	// edge is the end of the wall the pointer is at: -1 left, 1 right.
	edge int
}

// seamDrag is a seam held by the pointer: the one after kid i of node.
type seamDrag struct {
	node *wallNode
	i    int
	grab float32
}

// Controller owns the overview's open state, what is on the wall and where,
// and the messages being written on it.
type Controller struct {
	Open         bool
	PendingFocus bool
	FocusHandle  ui.Handle
	Filter       StatusFilter
	Project      string
	Page         int
	Arrange      Arrangement
	MaximizedID  string
	ComposingID  string
	Drafts       map[string]*string
	Panel        bool
	PanelScroll  ui.ScrollState
	OpenedAt     time.Time

	// FocusRestorePending notes that the overview took the keyboard focus
	// and still owes it to the workspace once it has gone.
	FocusRestorePending bool
	// FocusHeld records whether the overview held the keyboard focus in its
	// last open frame, so the workspace only takes it back when it is free.
	FocusHeld bool

	// own is what the user made of a view of the wall by dragging. It outlives
	// the overview, so the next opening shows it again.
	own  map[string]*wallNode
	wall wallState
	tile tileDrag
	seam *seamDrag
}

// wallState is what stands on the wall. A session keeps its place while the
// overview is open, whatever becomes of its state.
type wallState struct {
	root *wallNode
	// view names the sessions in view: the filter, the project and the page.
	view string
	// shape is the shape of the window the tiles were dealt for.
	shape [2]int
	// order is every session of the wall, on all pages, in the order they came.
	order []string
	// put and gone are the sessions the user put on the wall or took off it.
	put, gone map[string]bool
	w, h      float32
	// covered is set once a tile at full size hides the others.
	covered bool
}

// New constructs a closed session overview controller.
func New() *Controller { return &Controller{} }

// Start opens the overview with the sessions there are now.
func (ctrl *Controller) Start(now time.Time) {
	if ctrl == nil || ctrl.Open {
		return
	}
	ctrl.Open = true
	ctrl.PendingFocus = true
	ctrl.FocusRestorePending = true
	ctrl.deal()
	ctrl.OpenedAt = now
}

// deal makes the next frame choose the sessions of the wall again.
func (ctrl *Controller) deal() {
	ctrl.wall = wallState{}
	ctrl.Page = 0
	ctrl.MaximizedID, ctrl.ComposingID, ctrl.Panel = "", "", false
	ctrl.tile, ctrl.seam = tileDrag{}, nil
}

// Stop closes the overview while retaining layout state for the close animation.
func (ctrl *Controller) Stop(now time.Time) {
	if ctrl == nil || !ctrl.Open {
		return
	}
	ctrl.Open = false
	ctrl.PendingFocus = false
	ctrl.ComposingID, ctrl.Panel = "", false
	ctrl.tile, ctrl.seam = tileDrag{}, nil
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

// SetFilter chooses which sessions the wall shows.
func (ctrl *Controller) SetFilter(filter StatusFilter) {
	if ctrl == nil {
		return
	}
	ctrl.Filter = filter
	ctrl.deal()
}

// SetProject restricts the wall to one project, or to none with "".
func (ctrl *Controller) SetProject(project string) {
	if ctrl == nil {
		return
	}
	ctrl.Project = project
	ctrl.deal()
}

// keepOwn remembers what the user made of this view of the wall.
func (ctrl *Controller) keepOwn() {
	if ctrl.own == nil {
		ctrl.own = map[string]*wallNode{}
	}
	ctrl.own[ctrl.wall.view] = ctrl.wall.root
}

// SetArrange lays the tiles out evenly, or with the first one at full height.
func (ctrl *Controller) SetArrange(arrange Arrangement) {
	if ctrl == nil {
		return
	}
	ctrl.Arrange = arrange
	delete(ctrl.own, ctrl.wall.view)
	ctrl.wall.root = nil
	ctrl.MaximizedID, ctrl.Panel = "", false
}

// TakeOff takes a session off the wall; its neighbors grow into the room.
func (ctrl *Controller) TakeOff(id string) {
	if ctrl == nil || id == "" {
		return
	}
	if ctrl.wall.gone == nil {
		ctrl.wall.gone = map[string]bool{}
	}
	ctrl.wall.gone[id] = true
	delete(ctrl.wall.put, id)
	if ctrl.MaximizedID == id {
		ctrl.MaximizedID = ""
	}
	if ctrl.ComposingID == id {
		ctrl.ComposingID = ""
	}
}

// PutUp puts a session on the wall that the filter leaves out.
func (ctrl *Controller) PutUp(id string) {
	if ctrl == nil || id == "" {
		return
	}
	if ctrl.wall.put == nil {
		ctrl.wall.put = map[string]bool{}
	}
	ctrl.wall.put[id] = true
	delete(ctrl.wall.gone, id)
}

// ToggleMaximize gives one tile the whole wall, or puts it back.
func (ctrl *Controller) ToggleMaximize(id string) {
	if ctrl == nil || id == "" {
		return
	}
	ctrl.Panel, ctrl.tile, ctrl.wall.covered = false, tileDrag{}, false
	if ctrl.MaximizedID == id {
		id = ""
	}
	ctrl.MaximizedID = id
}

// StartComposing opens the message box of a tile.
func (ctrl *Controller) StartComposing(id string) {
	if ctrl == nil || id == "" {
		return
	}
	ctrl.ComposingID, ctrl.Panel = id, false
}

// StopComposing closes the open message box and keeps what was written.
func (ctrl *Controller) StopComposing() {
	if ctrl != nil {
		ctrl.ComposingID = ""
	}
}

// draft is what is being written to a session.
func (ctrl *Controller) draft(id string) *string {
	if ctrl.Drafts == nil {
		ctrl.Drafts = map[string]*string{}
	}
	if ctrl.Drafts[id] == nil {
		ctrl.Drafts[id] = new(string)
	}
	return ctrl.Drafts[id]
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
