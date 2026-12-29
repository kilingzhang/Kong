package overview

import (
	"github.com/egoist/mygo/ui"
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

func (f *overviewFrame) pointer(c *ui.Context) (x, y float32, ok bool) {
	x, y, ok = c.Root().PointerPosition()
	return x, y - f.top, ok
}

// holdTile follows the press of a tile's title line.
func (ctrl *Controller) holdTile(c *ui.Context, f *overviewFrame, hdr ui.Element, id string) {
	btn, down := hdr.PressedButton()
	switch {
	case down && btn == 0 && ctrl.tile.id == "" && len(f.page) > 1:
		x, y, ok := f.pointer(c)
		if !ok {
			return
		}
		r := f.rects[id]
		ctrl.tile = tileDrag{id: id, grabX: x - r.X, grabY: y - r.Y, fromX: x, fromY: y}
		c.Invalidate()
	case down && ctrl.tile.id == id:
		hdr.PressedPointer() // asks for a frame as the pointer moves
	case !down && ctrl.tile.id == id:
		if d := ctrl.tile; d.moved && d.edge != 0 {
			ctrl.wall.root = ctrl.wall.root.stand(id, d.edge > 0)
			ctrl.keepOwn()
		}
		ctrl.tile = tileDrag{}
		c.Invalidate()
	}
}

// dragTile lets the other tiles make room under the one that is held.
func (ctrl *Controller) dragTile(c *ui.Context, f *overviewFrame) {
	d := &ctrl.tile
	x, y, ok := f.pointer(c)
	if d.id == "" || !ok {
		return
	}
	if !d.moved && max(x-d.fromX, d.fromX-x)+max(y-d.fromY, d.fromY-y) < dragStart {
		return
	}
	d.moved, d.edge = true, 0
	if len(f.page) > 2 {
		switch {
		case x < wallEdge:
			d.edge = -1
		case x > f.w-wallEdge:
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
		if id != d.id && inner.has(x, y) {
			ctrl.wall.root.swap(d.id, id)
			ctrl.keepOwn()
			return
		}
	}
}

func (ctrl *Controller) dragSeam(c *ui.Context, f *overviewFrame) {
	x, y, ok := f.pointer(c)
	if ctrl.seam == nil || !ok {
		return
	}
	for _, s := range f.seams {
		if s.Node == ctrl.seam.node && s.I == ctrl.seam.i {
			s.pull(x-ctrl.seam.grab, y-ctrl.seam.grab)
			ctrl.keepOwn()
			return
		}
	}
	ctrl.seam = nil
}

// renderSeams draws the grips over the lines between the tiles.
func (ctrl *Controller) renderSeams(c *ui.Context, f *overviewFrame) {
	for _, s := range f.seams {
		l, down := s.Line, s.Node.Down
		grip := ui.Box(c.Key("session-overview-seam-" + s.Node.Kids[s.I].ids()[0] + map[bool]string{true: "-down"}[down])).
			Absolute().Role(ui.RoleSplitter).Label(f.style.tx.WorkspacePaneResize())
		if down {
			grip.Left(l.X).Width(l.W).Top(l.Y - (seamGrip-wallSeam)/2).Height(seamGrip).Cursor(ui.CursorResizeNS)
		} else {
			grip.Top(l.Y).Height(l.H).Left(l.X - (seamGrip-wallSeam)/2).Width(seamGrip).Cursor(ui.CursorResizeEW)
		}
		held := ctrl.seam != nil && ctrl.seam.node == s.Node && ctrl.seam.i == s.I
		btn, pressed := grip.PressedButton()
		switch {
		case grip.DoubleClicked():
			for _, k := range s.Node.Kids {
				k.Share = 1
			}
			ctrl.seam = nil
			c.Invalidate()
		case pressed && btn == 0 && held:
			grip.PressedPointer()
		case pressed && btn == 0 && ctrl.seam == nil:
			x, y, _ := f.pointer(c)
			grab := x - l.X
			if down {
				grab = y - l.Y
			}
			ctrl.seam = &seamDrag{node: s.Node, i: s.I, grab: grab}
			c.Invalidate()
		case held:
			ctrl.seam = nil
		}
		if !held && (ctrl.tile.moved || !grip.Hovered()) {
			continue
		}
		grip.Children(func() {
			line := ui.Box(c).Absolute().Background(f.style.p.Accent)
			if down {
				line.Left(0).Right(0).Top(seamGrip/2 - 1).Height(2)
			} else {
				line.Top(0).Bottom(0).Left(seamGrip/2 - 1).Width(2)
			}
		})
	}
	if edge := ctrl.tile.edge; edge != 0 {
		mark := ui.Box(c.Key("session-overview-edge")).Absolute().Top(0).Bottom(0).
			Width(wallFocusShare*f.w).IgnoreInput(true).
			Background(f.style.p.Accent.Alpha(0.10)).Border(1.5, f.style.p.Accent.Alpha(0.7))
		if edge < 0 {
			mark.Left(0)
		} else {
			mark.Right(0)
		}
	}
}
