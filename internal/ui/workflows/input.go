package workflows

import (
	"fmt"
	"math"
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// backCard asks how to send a run back: where to, going on from what is
// there or starting over, and why.
type backCard struct {
	// from is the node that asked the user and heard "change it"; "" when
	// the user picked the node to go back to, which then is the only one.
	from string
	to   string
	// targets are the nodes the drawn ways back of from lead to, the one its
	// answer alone would take first.
	targets []string
	// wire is the drawn way from from to to, nil when none leads there.
	wire *wire
	// over puts the work back to how it was before the node, and a fresh
	// session does it.
	over bool
	why  string
	born float32
	busy bool
}

// hover finds what the pointer is over while nothing is dragged, and which
// node has the bar of actions.
func (b *board) hover() {
	b.ptr.node, b.ptr.btn, b.ptr.tool = "", "", -1
	b.ptr.port, b.ptr.wire, b.ptr.act = "", "", ""
	if b.drag.mode != "" {
		return
	}
	// While the menu of kinds is open, nothing under it answers the pointer.
	if b.ptr.over && b.menu == nil {
		for i := range len(b.toolsOf(b.bar)) {
			if b.on(fmt.Sprintf("tool:%d", i)) {
				b.ptr.node, b.ptr.tool = b.bar, i
				return
			}
		}
		if b.on("bar") {
			b.ptr.node = b.bar
			return
		}
		wx, wy := b.view.World(b.ptr.x, b.ptr.y)
		if !b.hoverEdit(wx, wy) {
			if n := b.hit(wx, wy); n != nil {
				b.ptr.node, b.ptr.btn = n.ID, b.button(n, wx, wy)
			} else if b.hands() {
				b.ptr.wire = b.wireAt(wx, wy)
			}
		}
	}
	b.pill = b.ptr.wire
	switch {
	case b.ptr.node == "":
		// With nothing under the pointer, the picked node has the bar: a
		// finger has no pointer to hold over a node.
		b.bar, b.calm = b.sel, ""
	case b.calm == b.ptr.node:
		b.bar = ""
	default:
		b.bar, b.calm = b.ptr.node, ""
	}
}

// portReach is how near the exit of a node the pointer takes it, and
// wireReach how near a wire, both as the window measures.
const (
	portReach = float32(13)
	wireReach = float32(9)
)

// hoverEdit finds what the pointer is on that changes a Workflow: a button
// of the wire it was on, or the exit of a node, which is taken a little
// outside the node too.
func (b *board) hoverEdit(wx, wy float32) bool {
	if !b.hands() {
		return false
	}
	for _, act := range []string{wirePlus, wireCut} {
		if b.on("wire:" + act) {
			b.ptr.wire, b.ptr.act = b.pill, act
			return true
		}
	}
	if b.on("pill") {
		b.ptr.wire = b.pill
		return true
	}
	for i := len(b.nodes) - 1; i >= 0; i-- {
		n := b.nodes[i]
		if n.Kind == agentproto.FlowNodeEnd || n.born < 1 {
			continue
		}
		o := n.out()
		if math.Hypot(float64(wx-o.X), float64(wy-o.Y)) < float64(portReach/b.view.Z) {
			b.ptr.node, b.ptr.port = n.ID, n.ID
			return true
		}
	}
	return false
}

// shownPts is the part of a wire's line that is drawn while nothing lights
// it: of ways back that share a lane, all but one show only where they leave.
func (w *wire) shownPts() []kit.CanvasPoint {
	if w.back && w.hot <= .02 && w.trip < 0 && w.stub > 0 && w.stub < len(w.pts)-1 {
		return w.pts[:w.stub+1]
	}
	return w.pts
}

// wireAt is the wire at a place of the canvas, "" for none.
func (b *board) wireAt(wx, wy float32) string {
	reach := wireReach / b.view.Z
	for i := len(b.wires) - 1; i >= 0; i-- {
		if w := b.wires[i]; len(w.pts) > 1 && w.born >= 1 && kit.CanvasNear(w.shownPts(), wx, wy) < reach {
			return w.ID
		}
	}
	return ""
}

// The buttons of a wire.
const (
	wirePlus = "plus"
	wireCut  = "cut"
)

// toolsOf are the tools of the node with an ID, none for no node.
func (b *board) toolsOf(id string) []tool {
	if n := b.node(id); n != nil {
		return b.tools(n)
	}
	return nil
}

// input takes what the pointer does on the canvas.
func (d *pen) input(b *board, ev ui.InputEvent) bool {
	switch ev.Kind {
	case ui.InputScroll, ui.InputZoom:
		b.mini.to = nil
		return b.view.Input(ev)
	case ui.InputPointerMove:
		b.dragTo(ev.X, ev.Y)
		b.ptr.x, b.ptr.y = ev.X, ev.Y
		return true
	case ui.InputPointerDown:
		if ev.Button != 0 {
			return false
		}
		b.ptr.x, b.ptr.y, b.ptr.over = ev.X, ev.Y, true
		d.press(b, ev)
		return true
	case ui.InputPointerUp:
		b.ptr.x, b.ptr.y = ev.X, ev.Y
		d.release(b)
		return true
	}
	return false
}

func (d *pen) press(b *board, ev ui.InputEvent) {
	if b.menu != nil {
		b.menu = nil // a press beside the menu puts it away
		return
	}
	b.hover()
	b.mini.to = nil
	n := b.node(b.ptr.node)
	switch {
	case n != nil && b.ptr.tool >= 0:
		if tools := b.tools(n); b.ptr.tool < len(tools) {
			d.doTool(b, n, tools[b.ptr.tool].do)
		}
	case n != nil && b.ptr.btn == answerMore:
		b.sel = n.ID // its panel has every answer
	case n != nil && b.ptr.btn != "":
		d.answer(b, n, b.ptr.btn)
	case n != nil && b.ptr.port != "":
		b.drag = drag{mode: "wire", key: n.ID, x0: ev.X, y0: ev.Y}
		b.drag.wx, b.drag.wy = b.view.World(ev.X, ev.Y)
	case b.ptr.act == wirePlus:
		d.askInto(b, b.ptr.wire)
	case b.ptr.act == wireCut:
		d.ctl.cutWire(b, d.tx, b.ptr.wire)
	case n != nil:
		nx, ny := n.place()
		b.drag = drag{mode: "node", key: n.ID, x0: ev.X, y0: ev.Y, nx: nx, ny: ny}
	case ev.Clicks >= 2:
		b.fit(.5)
	default:
		b.drag = drag{mode: "pan", x0: ev.X, y0: ev.Y}
	}
}

// hands reports whether the canvas itself changes the Workflow: its nodes
// are moved, and its wires pulled, cut, and added to. The canvas of a phone
// only shows it, where a finger that moves the view would move a node; there
// the list and the sheets change it.
func (b *board) hands() bool { return b.ed.can && !b.full }

// dragTo moves with the pressed pointer: a node of a Workflow that can be
// changed, while the others keep their places, and else the view. Where the
// nodes of a run stand is the layout's.
func (b *board) dragTo(x, y float32) {
	dr := &b.drag
	if dr.mode == "" {
		return
	}
	if !dr.moved && math.Hypot(float64(x-dr.x0), float64(y-dr.y0)) <= 3 {
		return
	}
	dr.moved = true
	n := b.node(dr.key)
	switch {
	case dr.mode == "wire":
		b.pull(n, x, y)
	case dr.mode == "node" && b.hands() && n != nil:
		n.x, n.y, n.glide = dr.nx+(x-dr.x0)/b.view.Z, dr.ny+(y-dr.y0)/b.view.Z, 1
	default:
		b.view.Pan(x-b.ptr.x, y-b.ptr.y)
	}
}

// snapReach is how near a node the end of a pulled wire goes into it.
const snapReach = float32(40)

// pull moves the end of a wire pulled out of a node. Near a node it can lead
// to, the wire goes into it: as a way back when that node stands before.
func (b *board) pull(from *node, x, y float32) {
	dr := &b.drag
	dr.wx, dr.wy = b.view.World(x, y)
	dr.snap, dr.back, dr.exit = "", false, ""
	if from == nil {
		return
	}
	best := snapReach
	for _, n := range b.nodes {
		if n == from || n.Kind == agentproto.FlowNodeStart {
			continue
		}
		gx, gy := max(n.x-dr.wx, 0, dr.wx-(n.x+n.w)), max(n.y-dr.wy, 0, dr.wy-(n.y+n.h))
		if g := float32(math.Hypot(float64(gx), float64(gy))); g < best {
			back := b.leadsBack(from.ID, n.ID)
			if exit, ok := b.wayOut(from, n.ID, back); ok {
				best, dr.snap, dr.back, dr.exit = g, n.ID, back, exit
			}
		}
	}
}

// askAfter opens the menu of kinds for what comes behind a node. When the
// node leads on to one other, the new one goes between the two.
func (d *pen) askAfter(b *board, n *node) {
	o := n.out()
	sx, sy := b.view.Screen(o.X, o.Y)
	m := &kindMenu{from: n.ID, x: sx + 18, y: sy - 22}
	var on []agentproto.FlowWire
	for _, w := range b.graph.Out(n.ID, "") {
		if !b.graph.Back(w.ID) && !agentproto.FlowExitFails(w.Exit) {
			on = append(on, w)
		}
	}
	if len(on) == 1 {
		m.from, m.wire = "", on[0].ID
	}
	b.menu = m
}

// askInto opens the menu of kinds for a node in the middle of a wire.
func (d *pen) askInto(b *board, id string) {
	for _, w := range b.wires {
		if w.ID == id && len(w.pts) > 1 {
			at := kit.CanvasAlong(w.pts, .5)
			sx, sy := b.view.Screen(at.X, at.Y)
			b.menu = &kindMenu{wire: id, x: sx + 14, y: sy + 14}
		}
	}
}

// askAlone opens the menu of kinds for a node that stands alone, in the
// middle of what the canvas shows.
func (d *pen) askAlone(b *board) {
	wx, wy := b.view.World(b.rect.W/2, b.rect.H/2)
	b.menu = &kindMenu{x: 62, y: b.rect.H - b.corner() - 48, wx: wx, wy: wy, at: true, low: true}
}

// endPull is what letting a pulled wire go does: into a node it draws the
// wire; in empty room it asks what comes there; and a press on the exit that
// went nowhere asks what comes next.
func (d *pen) endPull(b *board, dr drag) {
	from := b.node(dr.key)
	switch {
	case from == nil || !b.ed.can:
	case !dr.moved:
		d.askAfter(b, from)
	case dr.snap != "":
		d.ctl.connect(b, d.tx, from.ID, dr.snap)
	case b.hit(dr.wx, dr.wy) != nil:
		// Let go on a node it cannot lead to: nothing comes of it.
	default:
		b.menu = &kindMenu{from: from.ID, x: b.ptr.x + 12, y: b.ptr.y - 18, wx: dr.wx, wy: dr.wy, at: true}
	}
}

func (d *pen) release(b *board) {
	dr := b.drag
	b.drag = drag{}
	if dr.mode == "wire" {
		d.endPull(b, dr)
		return
	}
	if dr.moved && dr.mode == "node" && b.hands() {
		d.ctl.moved(b, d.tx) // the node stays where it was let go
	}
	if dr.mode == "" || dr.moved {
		return
	}
	switch c := b.card; {
	case dr.mode == "node" && c != nil && c.from != "" && b.canGoBack(c.from, dr.key):
		// With the card open, a press on an earlier node picks that one.
		b.aim(dr.key)
	case dr.mode == "node" && b.starts() && b.isStart(dr.key):
		d.ctl.host.FocusStart()
	case dr.mode == "node":
		b.card = nil
		if b.sel == dr.key {
			b.sel = ""
			b.calm = dr.key // pressed away: its bar stays away too
		} else if n := b.node(dr.key); n != nil {
			b.pick(n)
		}
	default:
		b.sel, b.card = "", nil
	}
}

// doTool does what a button of the bar over a node says.
func (d *pen) doTool(b *board, n *node, do string) {
	// The bar goes at once: what it offered is no longer what can be done.
	b.calm, n.bar = n.ID, 0
	switch do {
	case agentproto.FlowDoBack:
		b.card = &backCard{to: n.ID}
		b.sel = n.ID
		b.frame()
	case agentproto.FlowDoGive:
		b.pick(n) // its panel asks to which one
	case toolSwitch:
		d.ctl.switchNode(b, d.tx, n.ID)
	case toolDelete:
		d.ctl.removeNode(b, d.tx, n.ID)
	case toolOpen:
		if v := n.visit; v != nil && v.Session != nil && b.entry != nil {
			if !d.ctl.host.OpenChat(b.entry.ServerID, *v.Session) {
				d.ctl.host.QueueToast("info", d.tx.FlowSessionGone(), "")
			}
		}
	default:
		d.act(b, agentproto.FlowAct{Do: do, Node: n.ID})
	}
}

// answer gives the user's answer to a node that asks. "Change it" asks first
// where the work goes back to, and how.
// asksWhere reports whether an answer of a node that asks sends the work
// back along a drawn way, so that the user is asked where to.
func (b *board) asksWhere(n *node, exit string) bool {
	return n.Kind == agentproto.FlowNodeAsk && exit == agentproto.FlowExitNo && len(b.graph.Out(n.ID, exit)) > 0
}

func (d *pen) answer(b *board, n *node, exit string) {
	if b.asksWhere(n, exit) {
		c := &backCard{from: n.ID}
		ways := b.graph.Out(n.ID, exit)
		// The way that is taken when no reason is given comes first.
		slices.SortStableFunc(ways, func(x, y agentproto.FlowWire) int {
			switch {
			case x.Default && !y.Default:
				return -1
			case y.Default && !x.Default:
				return 1
			}
			return 0
		})
		for _, w := range ways {
			if !slices.Contains(c.targets, w.To) {
				c.targets = append(c.targets, w.To)
			}
		}
		b.card, b.sel = c, n.ID
		b.aim(c.targets[0])
		return
	}
	d.act(b, agentproto.FlowAct{Do: agentproto.FlowDoAnswer, Node: n.ID, Exit: exit})
}

// aim points the open card at a node.
func (b *board) aim(to string) {
	c := b.card
	if c == nil {
		return
	}
	c.to, c.wire = to, nil
	for _, w := range b.wires {
		if w.From == c.from && w.To == to && w.back {
			c.wire = w
		}
	}
	b.frame()
}

// frame brings both ends of the way the card would send the run into view
// above the card, no larger than they show now.
func (b *board) frame() {
	c := b.card
	if c == nil {
		return
	}
	const under = 260 // the card stands over the lower part of the canvas
	box, whole := kit.CanvasBounds{}, true
	for _, id := range []string{c.from, c.to} {
		n := b.node(id)
		if n == nil {
			continue
		}
		x, y := n.place()
		box = box.Add(x, y, n.w, n.base())
		_, y1 := b.view.Screen(x, y+n.base())
		whole = whole && b.inView(n) && y1 <= b.rect.H-under
	}
	if whole || box.Empty() || b.rect.H < under+160 {
		return
	}
	if c.wire != nil {
		for _, p := range c.wire.pts {
			box = box.Add(p.X, p.Y, 0, 0)
		}
	}
	if b.before == nil {
		cx, cy := b.view.World(b.rect.W/2, b.rect.H/2)
		b.before = &look{b.view.Z, cx, cy}
	}
	z, cx, cy := kit.CanvasFit(box, b.rect.W, b.rect.H-under, 96, 96, b.before.z)
	b.view.GlideTo(z, cx, cy+under/2/z, b.rect.W, b.rect.H, .4)
}

// canGoBack reports whether a run may be sent back from a node that asks to
// another: one that stands before it and that the run has passed.
func (b *board) canGoBack(from, to string) bool {
	n := b.node(to)
	if n == nil || from == to || n.visit == nil || n.small() {
		return false
	}
	return b.graph.Behind(from)[to]
}

// goBack does what the card says.
func (d *pen) goBack(b *board) {
	c := b.card
	if c == nil || c.busy {
		return
	}
	in := agentproto.FlowAct{Do: agentproto.FlowDoBack, Node: c.to, Text: c.why}
	if c.over {
		in.How = agentproto.FlowStartOver
	}
	if c.from != "" && !c.over && len(c.targets) > 0 && c.targets[0] == c.to {
		// The answer alone takes the drawn way.
		in = agentproto.FlowAct{Do: agentproto.FlowDoAnswer, Node: c.from, Exit: agentproto.FlowExitNo, Text: c.why}
	}
	c.busy = true
	d.actThen(b, in, func(ok bool) {
		c.busy = false
		if ok && b.card == c {
			// The view the card moved away from comes back at the node the
			// run went back to.
			if to := b.node(c.to); to != nil && b.before != nil {
				b.before.cx, b.before.cy = b.around(to, b.before.z)
			}
			b.card = nil
		}
	})
}

// act does something to the run by hand, and says so when its home refuses.
func (d *pen) act(b *board, in agentproto.FlowAct) { d.actThen(b, in, nil) }

func (d *pen) actThen(b *board, in agentproto.FlowAct, then func(ok bool)) {
	ctl, title := d.ctl, d.tx.FlowActFailed()
	in.Flow = b.key.run
	ctl.flows().Act(in, func(_ *agentchat.FlowEntry, err error) {
		if err != nil {
			ctl.host.QueueToast("error", title, ctl.host.FormatError(err))
		}
		if then != nil {
			then(err == nil)
		}
	})
}
