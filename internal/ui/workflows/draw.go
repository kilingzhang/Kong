package workflows

import (
	"math"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// draw paints one frame of the canvas. Everything on it is painted by Kong's
// own painter in one pass.
func (d *pen) draw(p *ui.Painter, r ui.Rect, b *board) {
	was := b.rect
	b.rect = r
	k := &ink{d: d, p: p, b: b, r: r, ground: d.ground(), amber: d.st.Pending, mono: d.ctl.host.MonoFontFamily()}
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
	switch {
	case !b.fitted:
		if r.W > 0 && r.H > 0 {
			b.open()
			b.fitted = true
		}
	case was.W != r.W || was.H != r.H:
		b.resized(was)
	default:
		b.keep = ""
	}
	b.tick(p.Now(), d.still)
	b.hover()
	// What can be pressed is found anew with every frame.
	clear(b.spots)
	b.route()
	k.z = b.view.Z
	k.kz = float32(math.Sqrt(float64(max(.55, min(b.view.Z, 1.6)))))
	b.loadPicture(d)
	p.Clip(r, 0, func() {
		k.grid()
		k.areas()
		for pass := range 2 {
			for _, w := range b.wires {
				k.wire(w, pass)
			}
		}
		k.cardAim()
		for _, n := range b.nodes {
			k.node(n)
		}
		k.pulled()
		k.ports()
		k.wirePill()
		k.runBar()
	})
}

// loadPicture decodes how the user looks, once.
func (b *board) loadPicture(d *pen) {
	if b.tried {
		return
	}
	b.tried = true
	if u := d.ctl.host.UserPicture(); len(u.Data) > 0 {
		if src, err := ui.DecodeImage(u.Data); err == nil {
			b.picture = src
		}
	}
}

// marksOf are the faults of a node of the Workflow on the canvas.
func (b *board) marksOf(id string) []agentproto.FlowMark {
	var out []agentproto.FlowMark
	for _, m := range b.marks {
		if m.Node == id {
			out = append(out, m)
		}
	}
	return out
}

// faulty reports whether a wire is one that does not add up.
func (b *board) faulty(wire string) bool {
	for _, m := range b.marks {
		if m.Wire == wire {
			return true
		}
	}
	return false
}

// flag marks a node that does not add up yet, on its corner.
func (k *ink) flag(rect ui.Rect, z float32) {
	d := k.d
	r := max(7.5*z, 6)
	cx, cy := rect.X+rect.W-5*z, rect.Y+5*z
	k.disc(cx, cy, r+2, d.p.SurfaceRaised)
	k.disc(cx, cy, r, d.p.Danger)
	k.p.Line(cx, cy-r*.52, cx, cy+r*.12, r*.24, white)
	k.disc(cx, cy+r*.5, r*.14, white)
}

// plus draws a plus around a point.
func (k *ink) plus(cx, cy, r, width float32, col ui.Color) {
	k.p.Line(cx-r, cy, cx+r, cy, width, col)
	k.p.Line(cx, cy-r, cx, cy+r, width, col)
}

// ports are the exits of the nodes of a Workflow that can be changed. The
// node under the pointer and the picked one show where a wire is pulled out;
// while one is pulled, the others show where it would come in.
func (k *ink) ports() {
	b, d := k.b, k.d
	if !b.hands() || b.far > .6 || b.menu != nil {
		return
	}
	tone := d.p.Text
	pulling := b.drag.mode == "wire"
	var from *node
	var behind map[string]bool
	if pulling {
		if from = b.node(b.drag.key); from == nil {
			return
		}
		behind = b.graph.Behind(from.ID)
	}
	for _, n := range b.nodes {
		if n.born < 1 {
			continue
		}
		lift := 1.2 * n.hot * k.kz
		if pulling && n != from {
			// Every node the wire can lead to shows where it would come in: at
			// its side as a way on, at its lower or upper edge as a way back.
			exit, ok := b.wayOut(from, n.ID, behind[n.ID])
			if n.Kind == agentproto.FlowNodeStart || !b.drag.moved || !ok {
				continue
			}
			at, col, a := n.in(), tone, float32(.38)
			switch {
			case behind[n.ID] && exit == agentproto.FlowExitStuck:
				at, col = n.up(false), k.amber
			case behind[n.ID]:
				at, col = n.down(false), k.amber
			}
			if b.drag.snap == n.ID {
				a = 1
			}
			k.disc(k.x(at.X), k.y(at.Y)-lift, 4.4*k.kz, d.p.SurfaceRaised)
			k.ring(k.x(at.X), k.y(at.Y)-lift, 4.4*k.kz, 1.5*k.kz, col.Alpha(a))
			continue
		}
		a := max(n.hot, n.picked)
		if a < .02 || n.Kind == agentproto.FlowNodeEnd || (b.drag.mode == "node" && b.drag.moved) {
			continue
		}
		at := n.out()
		cx, cy := k.x(at.X), k.y(at.Y)-lift
		if b.ptr.port == n.ID || pulling {
			k.disc(cx, cy, 13*k.kz, tone.Alpha(.12))
			k.disc(cx, cy, 9*k.kz, tone)
			k.plus(cx, cy, 4*k.kz, 1.6*k.kz, d.p.SurfaceRaised)
			continue
		}
		k.disc(cx, cy, 5.2*k.kz, d.p.SurfaceRaised.Alpha(a))
		k.ring(cx, cy, 5.2*k.kz, 1.6*k.kz, tone.Alpha(.62*a))
	}
}

// pulled is the wire that follows the pointer out of a node's exit, and the
// one that stays while the menu asks what comes where it was let go.
func (k *ink) pulled() {
	b, d := k.b, k.d
	tone := d.p.Text.Alpha(.74)
	loose := func(a *node, wx, wy float32, walk float32) {
		path := k.line(kit.CanvasCurve(a.out(), kit.CanvasPoint{X: wx, Y: wy}))
		path.Dash(walk, 4*k.kz, 4*k.kz)
		k.p.StrokePath(path, 1.8*k.kz, tone)
		k.disc(k.x(wx), k.y(wy), 5*k.kz, d.p.SurfaceRaised)
		k.ring(k.x(wx), k.y(wy), 5*k.kz, 1.6*k.kz, tone)
	}
	if b.drag.mode != "wire" || !b.drag.moved {
		if m := b.menu; m != nil && m.at && m.from != "" {
			if a := b.node(m.from); a != nil {
				loose(a, m.wx, m.wy, 0)
			}
		}
		return
	}
	a, to := b.node(b.drag.key), b.node(b.drag.snap)
	switch {
	case a == nil:
	case to != nil && b.drag.back:
		// As a way back it runs along a lane of its own, under every drawn
		// one; one that gives up runs over them.
		up := b.drag.exit == agentproto.FlowExitStuck
		lane := b.lane(min(a.x, to.x), max(a.x+a.w, to.x+to.w), farther(a.edge(up), to.edge(up), up), up)
		for _, w := range b.wires {
			switch {
			case !w.back || w.up != up || len(w.pts) < 2:
			case up:
				lane = min(lane, w.lane-laneStep)
			default:
				lane = max(lane, w.lane+laneStep)
			}
		}
		from, end := a.down(true), to.down(false)
		if up {
			from, end = a.up(true), to.up(false)
		}
		pts, _ := kit.CanvasLane(from, end, lane)
		k.p.StrokePath(k.line(pts), 2*k.kz, k.amber)
		k.head(pts, k.amber, 6*k.kz)
		// What the wire will stand for is said where it comes in.
		size := max(kit.FontCaption*k.z, kit.FontMicro)
		word := d.tx.FlowPullBack(exitName(d.tx, a.FlowNode, b.drag.exit))
		ty := k.y(end.Y) + 7*k.z
		if up {
			ty = k.y(end.Y) - 7*k.z - size*1.3
		}
		k.text(k.x(end.X)+9*k.kz, ty, word, size, kit.WeightMedium, k.amber.Mix(d.p.Text, .3))
	case to != nil:
		pts := kit.CanvasCurve(a.out(), to.in())
		k.p.StrokePath(k.line(pts), 2*k.kz, d.p.Text)
		k.head(pts, d.p.Text, 6*k.kz)
	default:
		walk := float32(0)
		if !d.still {
			walk = -b.clock * 30
		}
		loose(a, b.drag.wx, b.drag.wy, walk)
	}
}

// wirePill are the buttons of the wire under the pointer, in its middle: a
// node between, where the wire is a way forward, and cutting it.
func (k *ink) wirePill() {
	b, d, p := k.b, k.d, k.p
	var w *wire
	for _, o := range b.wires {
		if o.ID == b.pill {
			w = o
		}
	}
	if w == nil || !b.hands() || len(w.pts) < 2 || b.drag.mode != "" || b.menu != nil || w.hot < .05 {
		return
	}
	acts := []string{wireCut}
	if !w.back {
		acts = []string{wirePlus, wireCut}
	}
	a, u := w.hot, max(.86, min(k.kz, 1.15))
	cell := 24 * u
	bw, bh := cell*float32(len(acts))+6*u, cell+6*u
	at := kit.CanvasAlong(w.pts, .5)
	cx, cy := k.x(at.X), k.y(at.Y)
	if w.label != "" && !w.back {
		cy -= 9*k.z + bh/2 + 4 // over the word in its middle
	}
	box := ui.Rect{X: cx - bw/2, Y: cy - bh/2, W: bw, H: bh}
	p.Shadow(box, bh/2, 0, 3*u, 10*u, 0, ui.RGBA(15, 18, 30, .13*a))
	p.Fill(box, d.p.SurfaceRaised.Alpha(a), bh/2)
	p.Stroke(box, d.p.Text.Alpha(.14*a), bh/2, .75)
	for i, act := range acts {
		c := ui.Rect{X: box.X + 3*u + float32(i)*cell, Y: box.Y + 3*u, W: cell, H: cell}
		tone := d.tones.Secondary
		if on := b.ptr.wire == w.ID && b.ptr.act == act; on {
			if tone = d.p.Text; act == wireCut {
				tone = d.p.Danger
			}
			p.Fill(c, tone.Alpha(.13*a), cell/2)
		}
		mx, my := c.X+c.W/2, c.Y+c.H/2
		if act == wirePlus {
			k.plus(mx, my, 4.2*u, 1.5*u, tone.Alpha(a))
		} else {
			k.cross(mx, my, 3.3*u, 1.5*u, tone.Alpha(a))
		}
		k.spot("wire:"+act, c)
	}
	// The pointer may go from the wire to its buttons without losing them.
	k.spot("pill", ui.Rect{X: box.X - 8, Y: box.Y - 8, W: box.W + 16, H: box.H + 16 + 13*k.z})
}

// size gives every node its width, which follows its name.
func (k *ink) size() {
	b, d := k.b, k.d
	for _, n := range b.nodes {
		if n.w > 0 {
			continue
		}
		name := say(d.tx, n.Name)
		switch {
		case n.Kind == agentproto.FlowNodeJoin:
			ways := 0
			for _, in := range b.graph.In(n.ID) {
				if !b.graph.Back(in.ID) {
					ways++
				}
			}
			n.w = float32(math.Ceil(float64(k.width(name, kit.FontLabel, kit.WeightMedium) + 30 + float32(max(ways, 2))*11)))
		case n.small():
			n.w = float32(math.Ceil(float64(k.width(name, kit.FontLabel, kit.WeightMedium) + 33 + 18)))
		default:
			w := k.width(name, kit.FontReading, kit.WeightStrong) + 56 + 22
			if n.Reaches {
				w += 62
			}
			n.w = max(float32(math.Ceil(float64(w/4)))*4, cardW)
		}
	}
	b.sized = true
}

func (k *ink) grid() {
	step := 24 * k.z
	for step < 15 {
		step *= 2
	}
	v := &k.b.view
	dot := k.d.p.Text.Alpha(.105)
	x0 := k.r.X + float32(math.Mod(float64(v.OX), float64(step))) - step
	y0 := k.r.Y + float32(math.Mod(float64(v.OY), float64(step))) - step
	for y := y0; y < k.r.Y+k.r.H+step; y += step {
		for x := x0; x < k.r.X+k.r.W+step; x += step {
			k.p.Fill(ui.Rect{X: x - .8, Y: y - .8, W: 1.6, H: 1.6}, dot, .8)
		}
	}
}

// areas draws the room of each stage of a task under its nodes, with the
// stage's name.
func (k *ink) areas() {
	b, d := k.b, k.d
	for _, a := range b.areas {
		box := kit.CanvasBounds{}
		for _, id := range a.nodes {
			if n := b.node(id); n != nil && n.born > .05 {
				box = box.Add(n.x, n.y, n.w, n.h)
			}
		}
		if box.Empty() {
			continue
		}
		x0, y0, x1, y1 := box.X0-20, box.Y0-42, box.X1+20, box.Y1+24
		rect := ui.Rect{X: k.x(x0), Y: k.y(y0), W: (x1 - x0) * k.z, H: (y1 - y0) * k.z}
		k.p.Fill(rect, d.p.Text.Alpha(.03), 20*k.z)
		k.p.Stroke(rect, d.p.Text.Alpha(.045), 20*k.z, .75)
		size := max(kit.FontCaption*k.z, kit.FontMicro)
		col := d.tones.Tertiary.Mix(d.tones.Secondary, b.far)
		k.text(rect.X+15*k.z, rect.Y+11*k.z, stageName(d.tx, a.stage), size, kit.WeightMedium, col)
	}
}

// wire draws one wire. The first pass has those at rest, the second those
// that are lit or walked now.
func (k *ink) wire(w *wire, pass int) {
	b, d, p := k.b, k.d, k.p
	if len(w.pts) < 2 || w.born <= 0 {
		return
	}
	strong := w.hot > .02 || w.trip >= 0
	if strong != (pass == 1) {
		return
	}
	col, width := d.p.Text.Alpha(.25), 1.5*k.kz
	if w.back {
		col, width = k.amber.Alpha(.66), 1.35*k.kz
	}
	switch {
	case b.faulty(w.ID):
		col, width = d.p.Danger.Alpha(.7+.3*w.hot), width+.5*k.kz*w.hot
	case b.card != nil && b.card.wire == w:
		col, width = k.amber, width+.45*k.kz*w.hot
	case b.run != nil && w.times == 0 && w.trip < 0:
		col = col.Alpha(.5)
	case b.run != nil && !w.back:
		col = d.p.Text.Alpha(.5)
	case b.run != nil:
		col = k.amber.Alpha(.9)
	case w.back:
		col = k.amber.Alpha(.66 + .34*w.hot)
		width += .5 * k.kz * w.hot
	default:
		col = col.Mix(d.p.Text.Alpha(.8), w.hot)
		width += .5 * k.kz * w.hot
	}
	if c := b.card; c != nil && c.wire != nil && c.wire != w && w.back {
		col = col.Alpha(.35)
	}
	pts := w.pts
	if w.back && !strong && w.stub > 0 && w.stub < len(pts)-1 {
		pts = pts[:w.stub+1]
	}
	path := k.line(pts)
	if w.back {
		walk := float32(0)
		if !d.still {
			walk = -b.clock * 26 * w.hot
		}
		path.Dash(walk, 5*k.kz, 4.5*k.kz)
	}
	if w.born < 1 {
		path.Trim(0, kit.EaseOutCubic(w.born))
	}
	p.StrokePath(path, width, col)
	if w.born >= 1 && len(pts) == len(w.pts) {
		k.head(w.pts, col, 5.6*k.kz)
	}
	if !w.back && w.label != "" && b.far < .5 {
		k.wireWord(w)
	}
	if w.trip >= 0 {
		run := d.st.Running
		if w.back {
			run = k.amber
		}
		trail := k.line(w.pts)
		trail.Trim(max(0, w.trip-.42), w.trip)
		p.StrokePath(trail, 2.4*k.kz, run)
		at := kit.CanvasAlong(w.pts, w.trip)
		k.disc(k.x(at.X), k.y(at.Y), 8*k.kz, run.Alpha(.20))
		k.disc(k.x(at.X), k.y(at.Y), 3.8*k.kz, run)
	}
}

// wireWord writes the answer a way forward stands for in its middle.
func (k *ink) wireWord(w *wire) {
	d := k.d
	at := kit.CanvasAlong(w.pts, .5)
	size := kit.FontMicro * k.z
	tw := k.width(w.label, size, kit.WeightMedium)
	box := ui.Rect{X: k.x(at.X) - tw/2 - 7*k.z, Y: k.y(at.Y) - 9*k.z, W: tw + 14*k.z, H: 18 * k.z}
	k.p.Fill(box, k.ground, 9*k.z)
	k.p.Stroke(box, d.p.Text.Alpha(.14), 9*k.z, .75)
	k.text(box.X+7*k.z, k.y(at.Y)-size*.66, w.label, size, kit.WeightMedium, d.tones.Secondary)
}

// cardAim shows on the canvas what the open card would do: the node the run
// would go back to, and the way there.
func (k *ink) cardAim() {
	b := k.b
	c := b.card
	if c == nil {
		return
	}
	to := b.node(c.to)
	if to == nil {
		return
	}
	box := ui.Rect{X: k.x(to.x) - 5, Y: k.y(to.y) - 5, W: to.w*k.z + 10, H: to.h*k.z + 10}
	k.p.Stroke(box, k.amber.Alpha(.22), 16*k.z+7, 4)
	k.p.Stroke(box, k.amber, 16*k.z+5, 1.5)
	from := b.node(c.from)
	if from == nil || c.wire != nil {
		return
	}
	// No drawn way leads there: one is shown under every drawn one.
	lane := b.lane(min(from.x, to.x), max(from.x+from.w, to.x+to.w), max(from.edge(false), to.edge(false)), false)
	for _, w := range b.wires {
		if w.back && !w.up && len(w.pts) > 1 {
			lane = max(lane, w.lane+laneStep)
		}
	}
	pts, _ := kit.CanvasLane(from.down(true), to.down(false), lane)
	path := k.line(pts)
	path.Dash(0, 5*k.kz, 4.5*k.kz)
	k.p.StrokePath(path, 1.8*k.kz, k.amber)
	k.head(pts, k.amber, 6*k.kz)
}
