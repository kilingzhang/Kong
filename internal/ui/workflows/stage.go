package workflows

import (
	"math"
	"slices"
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// eye is a canvas as it stands in the window. What moves on it is painted anew
// with every frame while it moves, and nothing around the canvas with it: that
// follows the few things here.
type eye struct {
	d *pen
	b *board
	// canvas is where it is painted, and small the small map, once there is one.
	canvas, small ui.Element
	// loop moves things on, for as long as they move.
	loop *ui.FrameLoop
	// zoom is the zoom in percent, and cursor what the pointer looks like.
	zoom   *ui.Signal[int]
	cursor *ui.Signal[s.CursorShape]
}

// stage is the canvas with what floats over it. What floats lies beside the
// canvas, not inside it: the canvas takes every press that reaches it.
func (d *pen) stage(b *board) {
	e := &eye{d: d, b: b, zoom: ui.NewSignal(b.percent()), cursor: ui.NewSignal(b.cursor())}
	e.paint()
	e.controls()
	e.minimap()
	d.placeBar(b)
	d.newsBar(b)
	d.backCard(b)
	d.pauseNote(b)
	if d.phone {
		// The panel of a node and the menu of kinds are sheets there.
		d.toNodes(b)
		return
	}
	d.inspector(b)
	d.asidePanel(b, d.pastAside(b))
	d.asidePanel(b, d.fitsAside(b))
	d.asidePanel(b, d.costAside(b))
	d.kindMenu(b)
}

// paint is the canvas itself.
func (e *eye) paint() {
	d, b := e.d, e.b
	e.canvas = ui.Box().Style(s.Position(s.Absolute), s.Insets(0), s.Cursor(e.cursor.Get)).Label(d.tx.FlowCanvas())
	e.canvas.Draw(func(p *ui.Painter, r ui.Rect) { d.draw(p, r, b) })
	e.loop = ui.OnFrame(e.step)
	// What the canvas shows is said all over the app: each change has one more
	// look at it.
	live.Sync(e.wake)
	ui.Watch(e.canvas.Size().Get, func(now, was ui.Size) {
		if now != was {
			live.Changed() // the panels over it have other room
			e.wake()
		}
	})

	at := func(x, y float32) { b.ptr.x, b.ptr.y = x, y }
	moves := func() {
		live.Quiet()
		e.wake()
	}
	e.canvas.OnPointerMove(func(x, y float32) {
		at(x, y)
		b.ptr.over = true
		moves()
	})
	e.canvas.OnHover(func(in bool) {
		b.ptr.over = in
		moves()
	})
	e.canvas.DragAxis().OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button == 0 {
				at(ev.X, ev.Y)
				b.ptr.over = true
				d.press(b, ev)
			}
		case ui.PointerMove:
			b.dragTo(ev.X, ev.Y)
			at(ev.X, ev.Y)
			moves()
		case ui.PointerRelease:
			at(ev.X, ev.Y)
			d.release(b)
		case ui.PointerCancel:
			b.drag = drag{}
		}
	})
	e.canvas.OnScroll(func(ev ui.ScrollEvent) bool {
		b.mini.to = nil
		b.view.Scroll(ev)
		moves()
		return true
	})
	e.canvas.OnPinch(func(ev ui.Pinch) {
		b.mini.to = nil
		b.view.Pinch(ev)
		moves()
	})
}

// wake has things move on from the next frame.
func (e *eye) wake() { e.loop.Start() }

// step moves things on to a frame, and reports whether more is to move.
func (e *eye) step(f ui.Frame) bool {
	live.Quiet()
	b := e.b
	if b.rect.W <= 0 || b.rect.H <= 0 {
		return false // its first frame tells how large it is
	}
	if !b.grew {
		b.keep = ""
	}
	b.grew = false
	moves := e.d.moveOn(b, f.Now)
	e.canvas.Repaint()
	e.small.Repaint()
	e.zoom.Set(b.percent())
	e.cursor.Set(b.cursor())
	return moves && !e.d.still
}

// percent is the zoom in percent.
func (b *board) percent() int { return int(math.Round(float64(b.view.Z * 100))) }

// cursor is what the pointer looks like over what it is on.
func (b *board) cursor() s.CursorShape {
	switch {
	case b.drag.mode == "wire" || b.ptr.port != "":
		return s.CursorCrosshair
	case b.drag.mode != "" && b.drag.moved:
		return s.CursorGrabbing
	case b.ptr.btn != "" || b.ptr.tool >= 0 || b.ptr.act != "":
		return s.CursorPointer
	}
	return s.CursorDefault
}

// goTo brings a node before the user: into the middle of the canvas, and as
// its sheet where a phone shows the nodes as a list.
func (d *pen) goTo(b *board, n *node) {
	if d.phone && !b.full {
		b.sel = n.ID
		return
	}
	b.goTo(n)
}

// controls is the corner with the zoom and fitting.
func (e *eye) controls() {
	d, b := e.d, e.b
	between := func() {
		ui.Box().Style(s.Width(.5), s.Height(16), s.Margin(0, 4), s.Background(d.p.Text.Alpha(.14)), stays)
	}
	d.float(ui.Row().Style(s.Position(s.Absolute), s.Left(dockGap), s.Bottom(dockGap), s.Height(36), s.Padding(0, 4), s.Radius(11), s.Gap(1), middle)).Children(func() {
		d.iconButton("minus", minusIcon, 28, 13, d.tx.FlowZoomOut(), d.tones.Secondary).OnClick(func() { b.view.ZoomStep(1/1.25, b.rect.W, b.rect.H) })
		ui.Box().Style(s.Width(40), centre).Children(func() {
			d.line(func() string { return strconv.Itoa(e.zoom.Get()) + "%" }, kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Style(digits)
		})
		d.iconButton("plus", kit.NewTabIcon, 28, 12, d.tx.FlowZoomIn(), d.tones.Secondary).OnClick(func() { b.view.ZoomStep(1.25, b.rect.W, b.rect.H) })
		between()
		d.iconButton("fit", fitIcon, 28, 13, d.tx.FlowFit(), d.tones.Secondary).OnClick(func() { b.fit(.45) })
		// A Workflow that can be changed: one more node, back, forward, and
		// the layout's own places again once the user gave nodes theirs. The
		// canvas of a phone has back and forward alone.
		live.Show(func() bool { return b.ed.can }, func() {
			between()
			step := func(key string, ic kit.IconRef, label string, can func() bool, run func()) {
				live.From(can, func(can bool) {
					tone := d.tones.Secondary
					if !can {
						tone = d.tones.Tertiary.Alpha(.6)
					}
					d.iconButton(key, ic, 28, 13, label, tone).Disabled(!can).OnClick(run)
				})
			}
			if b.hands() {
				d.iconButton("add", kit.NewTabIcon, 28, 12, d.tx.FlowAddNode(), d.tones.Secondary).OnClick(func() { d.askAlone(b) })
			}
			step("undo", backIcon, d.tx.FlowUndo(), func() bool { return len(b.ed.undo) > 0 }, func() { d.ctl.undo(b, d.tx) })
			step("redo", redoIcon, d.tx.FlowRedo(), func() bool { return len(b.ed.redo) > 0 }, func() { d.ctl.redo(b, d.tx) })
			live.Show(func() bool { return b.hands() && b.drawing.HasPlaces() }, func() {
				d.iconButton("tidy", tidyIcon, 28, 13, d.tx.FlowTidy(), d.tones.Secondary).OnClick(func() { d.ctl.tidyUp(b, d.tx) })
			})
		})
	})
}

// The small map, and where the canvas lies in it.
const (
	miniW = float32(172)
	miniH = float32(98)
)

// miniPlace is the scale of the small map, and where the canvas's origin lies in
// it, for all there is and the part in view.
func (b *board) miniPlace() (scale, ox, oy float32) {
	all := b.bounds(false)
	vx0, vy0 := b.view.World(0, 0)
	vx1, vy1 := b.view.World(b.rect.W, b.rect.H)
	x0, y0, x1, y1 := min(all.X0, vx0), min(all.Y0, vy0), max(all.X1, vx1), max(all.Y1, vy1)
	scale = min((miniW-12)/(x1-x0), (miniH-12)/(y1-y0))
	return scale, (miniW-(x1-x0)*scale)/2 - x0*scale, (miniH-(y1-y0)*scale)/2 - y0*scale
}

// minimap is the small map of a run: everything, and the part in view. Dragging
// in it moves the view.
func (e *eye) minimap() {
	d, b := e.d, e.b
	if b.key.run == "" {
		return
	}
	// Without the room it is not there, nor where the node's panel stands.
	live.Show(func() bool { return b.rect.W >= 560 && b.sel == "" }, func() {
		box := d.float(ui.Box().Style(s.Position(s.Absolute), s.Right(14), s.Bottom(14), s.Width(miniW), s.Height(miniH), s.Radius(11), s.Overflow(s.Clip))).Label(d.tx.FlowMap())
		e.small = box
		box.DragAxis().OnPointer(func(ev ui.PointerEvent) {
			live.Quiet()
			b.mini.point(b, ev)
			e.wake()
		})
		box.Draw(func(p *ui.Painter, r ui.Rect) { d.drawMini(p, r, b) })
	})
}

// point has the view go where the pointer is on the small map.
func (m *minimap) point(b *board, ev ui.PointerEvent) {
	switch ev.Kind {
	case ui.PointerPress:
		m.scale, m.ox, m.oy = b.miniPlace()
		m.held = true
	case ui.PointerRelease, ui.PointerCancel:
		m.held = false
		return
	}
	// While it is dragged the map stands still, so that the hand leads.
	if m.held {
		m.to = &kit.CanvasPoint{X: (ev.X - m.ox) / m.scale, Y: (ev.Y - m.oy) / m.scale}
	}
}

func (d *pen) drawMini(p *ui.Painter, r ui.Rect, b *board) {
	scale, ox, oy := b.miniPlace()
	if b.mini.to != nil {
		scale, ox, oy = b.mini.scale, b.mini.ox, b.mini.oy
	}
	for _, n := range b.nodes {
		p.Fill(ui.Rect{X: r.X + ox + n.x*scale, Y: r.Y + oy + n.y*scale, W: max(n.w*scale, 3), H: max(n.h*scale, 3)}, d.mapTone(b, n), 1.5)
	}
	vx0, vy0 := b.view.World(0, 0)
	vx1, vy1 := b.view.World(b.rect.W, b.rect.H)
	view := ui.Rect{X: r.X + ox + vx0*scale, Y: r.Y + oy + vy0*scale, W: (vx1 - vx0) * scale, H: (vy1 - vy0) * scale}
	p.Fill(view, d.p.Text.Alpha(.05), 4)
	p.Border(view, d.p.Text.Alpha(.36), 1, 4)
}

// mapTone is the colour of a node on the small map: what it does in the run.
func (d *pen) mapTone(b *board, n *node) s.Color {
	if b.run == nil {
		if b.sel == n.ID {
			return d.p.Text.Alpha(.8)
		}
		return d.p.Text.Alpha(.28)
	}
	switch n.state {
	case agentproto.FlowNodeRunning:
		if b.run.State == agentproto.FlowPaused {
			return d.p.Text.Alpha(.5)
		}
		return d.st.Running
	case agentproto.FlowNodeAsking:
		return d.st.Pending
	case agentproto.FlowNodeDone, agentproto.FlowNodeKept:
		return d.p.Success.Alpha(.8)
	case agentproto.FlowNodeFailed:
		return d.st.Pending.Alpha(.7)
	case agentproto.FlowNodeTodo, agentproto.FlowNodeOff, agentproto.FlowNodePassed:
		return d.p.Text.Alpha(.16)
	}
	return d.p.Text.Alpha(.28)
}

// moveOn brings the canvas to a moment: where its nodes and the view are, and
// what the pointer is over. It reports whether anything still moves.
func (d *pen) moveOn(b *board, now time.Time) bool {
	b.loadPicture(d)
	k := &ink{d: d, b: b}
	if !b.sized {
		k.size()
	}
	if !b.placed {
		b.tidy(b.fitted)
	}
	if n := b.node(b.ed.fresh); n != nil && b.fitted {
		b.ed.fresh = ""
		b.reveal(n, .35)
	}
	if !b.fitted {
		b.open()
		b.fitted = true
	}
	moves := b.tick(now, d.still)
	b.hover()
	b.route()
	return moves
}

// ready reports whether every node has its size and its place, and the view was
// put on them.
func (b *board) ready() bool { return b.sized && b.placed && b.fitted }

// sits takes the room the canvas has. What the user looks at stays in sight, in
// the same frame.
func (d *pen) sits(b *board, w, h float32, now time.Time) {
	was := b.rect
	b.rect = ui.Rect{W: w, H: h}
	if w <= 0 || h <= 0 {
		return
	}
	if b.fitted && was.W > 0 && was != b.rect {
		b.grew = true
		b.resized(was)
	}
	d.moveOn(b, now)
}

// kindMenu asks what the new node is. A sentence is enough: a model draws what
// it takes, and without one it is a session that is told it.
func (d *pen) kindMenu(b *board) {
	const w, rowH = float32(280), float32(34)
	live.From(func() *kindMenu { return b.menu }, func(m *kindMenu) {
		if m == nil {
			return
		}
		// The sentence, the user's own kinds, those of Kong, and making a new
		// one, with a line between each.
		own := live.Of(func() int { return len(d.ctl.flows().Kinds(b.key.server)) })
		top := func() float32 {
			h := 10 + 32 + 7 + rowH*float32(len(offeredKinds(m))+own()+1) + 7
			if own() > 0 {
				h += 7
			}
			y := m.y
			if m.low {
				y -= h
			}
			return max(8, min(y, b.rect.H-h-8))
		}
		menu := d.float(ui.Column().Style(s.Position(s.Absolute), s.Width(w), s.Radius(12), s.Overflow(s.Clip),
			s.Left(live.Of(func() float32 { return max(8, min(m.x, b.rect.W-w-8)) })), s.Top(live.Of(top)), s.MaxHeight(live.Of(func() float32 { return max(120, b.rect.H-16) }))))
		d.comesUp(menu.Label(d.tx.FlowAddNode()), 6, 140*time.Millisecond)
		ui.Shortcut(0, ui.KeyEscape, func() { b.menu = nil })
		menu.Children(func() {
			// The sentence stays; a user with many kinds of their own scrolls
			// through the kinds under it.
			ui.Column().Style(wide, s.Padding(5, 5, 0, 5), stays).Children(func() {
				d.kindSay(b, m, rowH, true)
				d.kindRule()
			})
			ui.ScrollView().Style(wide, s.Shrink(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(wide, s.Padding(0, 5, 5, 5)).Children(func() {
					live.View(func() { d.kindList(b, m, rowH) })
				})
			})
		})
	})
}

// offeredKinds are the kinds a new node can be of.
func offeredKinds(m *kindMenu) []string {
	if m.wire != "" {
		// Nothing leads on from an End, so none goes between two nodes.
		return slices.DeleteFunc(slices.Clone(kinds), func(k string) bool { return k == agentproto.FlowNodeEnd })
	}
	return kinds
}
