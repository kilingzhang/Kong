package overview

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	// seamGrip is how wide a seam is for the pointer.
	seamGrip = float32(9)
	// wallEdge is the strip at both ends of the wall where a tile that is let
	// go gets the full height.
	wallEdge = float32(28)
	// dragStart is how far the pointer moves before a press holds a tile.
	dragStart = float32(5)
)

// holdTile follows a press on the title line of a tile, which moves the tile. A
// double click gives it the whole wall.
func (ctrl *Controller) holdTile(f *overviewFrame, id string, ev ui.PointerEvent) {
	x, y := ev.Window.X, ev.Window.Y-f.top
	d := &ctrl.tile
	switch {
	case ev.Button != 0:
	case ev.Kind == ui.PointerPress && ev.Clicks == 2:
		ctrl.ToggleMaximize(id)
	case ev.Kind == ui.PointerPress:
		if len(f.page) > 1 && ctrl.MaximizedID == "" {
			r := f.rects[id]
			*d = tileDrag{id: id, grabX: x - r.X, grabY: y - r.Y, fromX: x, fromY: y, x: x, y: y}
		}
	case d.id != id:
	case ev.Kind == ui.PointerMove:
		d.x, d.y = x, y
		ctrl.dragTile(f)
	default:
		if ev.Kind == ui.PointerRelease && d.moved && d.edge != 0 {
			ctrl.wall.root = ctrl.wall.root.stand(id, d.edge > 0)
			ctrl.keepOwn()
		}
		*d = tileDrag{}
	}
}

// dragTile lets the other tiles make room under the one that is held.
func (ctrl *Controller) dragTile(f *overviewFrame) {
	d := &ctrl.tile
	if !d.moved && max(d.x-d.fromX, d.fromX-d.x)+max(d.y-d.fromY, d.fromY-d.y) < dragStart {
		return
	}
	d.moved, d.edge = true, 0
	if len(f.page) > 2 {
		switch {
		case d.x < wallEdge:
			d.edge = -1
		case d.x > f.w-wallEdge:
			d.edge = 1
		}
	}
	if d.edge != 0 {
		return
	}
	for id, r := range f.rects {
		// Well inside only, or tiles of different sizes would change places to
		// and fro under a pointer that rests on their border.
		inner := wallRect{r.X + r.W*0.18, r.Y + r.H*0.12, r.W * 0.64, r.H * 0.76}
		if id != d.id && inner.has(d.x, d.y) {
			ctrl.wall.root.swap(d.id, id)
			ctrl.keepOwn()
			return
		}
	}
}

// holdSeam follows a press on a seam, which moves it. A double click shares the
// room evenly again.
func (ctrl *Controller) holdSeam(f *overviewFrame, at wallSeamAt, ev ui.PointerEvent) {
	x, y := ev.Window.X, ev.Window.Y-f.top
	switch {
	case ev.Button != 0:
	case ev.Kind == ui.PointerPress && ev.Clicks == 2:
		for _, k := range at.Node.Kids {
			k.Share = 1
		}
		ctrl.seam = nil
	case ev.Kind == ui.PointerPress:
		grab := x - at.Line.X
		if at.Node.Down {
			grab = y - at.Line.Y
		}
		ctrl.seam = &seamDrag{node: at.Node, i: at.I, grab: grab}
	case !ctrl.holds(at):
	case ev.Kind == ui.PointerMove:
		at.pull(x-ctrl.seam.grab, y-ctrl.seam.grab)
		ctrl.keepOwn()
	default:
		ctrl.seam = nil
	}
}

func (ctrl *Controller) holds(at wallSeamAt) bool {
	return ctrl.seam != nil && ctrl.seam.node == at.Node && ctrl.seam.i == at.I
}

// renderSeams draws the grips over the lines between the tiles.
func (ctrl *Controller) renderSeams(f *overviewFrame) {
	accent := f.style.p.Accent
	live.Each(func() []wallSeamAt { return f.seams }, wallSeamAt.name, func(_ string, at func() wallSeamAt) {
		down := live.Read(func() bool { return at().Node.Down })
		cursor, line := s.CursorResizeEW, s.Of(s.Top(0), s.Bottom(0), s.Left(seamGrip/2-1), s.Width(2))
		if down {
			cursor, line = s.CursorResizeNS, s.Of(s.Left(0), s.Right(0), s.Top(seamGrip/2-1), s.Height(2))
		}
		grip := ui.Box().Role(ui.RoleSplitter).Label(f.style.tx.WorkspacePaneResize()).
			Style(s.Position(s.Absolute), s.ZIndex(overSeams), s.Cursor(cursor), live.Style(func() s.Attr {
				l := at().Line
				if down {
					return wallRect{l.X, l.Y - (seamGrip-wallSeam)/2, l.W, seamGrip}.place()
				}
				return wallRect{l.X - (seamGrip-wallSeam)/2, l.Y, seamGrip, l.H}.place()
			})).
			DragAxis().OnPointer(func(ev ui.PointerEvent) { ctrl.holdSeam(f, at(), ev) })
		over := kit.Over(grip)
		grip.Children(func() {
			live.Show(func() bool { return ctrl.holds(at()) || over() && !ctrl.tile.moved }, func() {
				ui.Box().Style(s.Position(s.Absolute), line, s.Background(accent))
			})
		})
	})
	live.From(func() int { return ctrl.tile.edge }, func(edge int) {
		if edge == 0 {
			return
		}
		side := s.Left(0)
		if edge > 0 {
			side = s.Right(0)
		}
		ui.Box().Key("session-overview-edge").Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), side, live.Style(func() s.Attr { return s.Width(wallFocusShare * f.w) }),
			s.ZIndex(overSeams), s.Background(accent.Alpha(0.10)), s.BorderWidth(1.5), s.BorderColor(accent.Alpha(0.7))).IgnoreInput(true)
	})
}
