package workflows

import (
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/workflows/layout"
	"kong/locales"
)

// A node that does something is a card: who does it at the top (headH high)
// and a strip under it. A beginning, an end, and a place where ways meet are
// small.
const (
	cardW = float32(212)
	cardH = float32(84)
	headH = float32(52)
	pillH = float32(36)
)

// node is a node of a drawing on the canvas. x and y are its top left corner
// in the canvas's own units.
type node struct {
	agentproto.FlowNode
	x, y, w, h float32
	// A glide from one place to another: after the layout changed.
	fx, fy, tx, ty float32
	glide, wait    float32
	// born counts the seconds since the node came.
	born float32
	// hot and picked ease towards what the pointer does, bar is how far the
	// bar of actions over the node has come, and flash fades after the run
	// changed what the node does.
	hot, picked, bar, flash float32
	// What a run says of it: its state, its round, and its last visit that
	// counts.
	state string
	round int
	visit *agentproto.FlowVisit
	// team are the agents that do it together, where it is more than one.
	team []mate
}

func smallKind(kind string) bool {
	return kind == agentproto.FlowNodeStart || kind == agentproto.FlowNodeEnd || kind == agentproto.FlowNodeJoin
}

func (n *node) small() bool { return smallKind(n.Kind) }

// base is the height of a node that shows nothing more than usual.
func (n *node) base() float32 {
	if n.small() {
		return pillH
	}
	return cardH
}

// portY is the height at which the way forward goes through the node.
func (n *node) portY() float32 { return n.y + n.base()/2 }

func (n *node) in() kit.CanvasPoint  { return kit.CanvasPoint{X: n.x, Y: n.portY()} }
func (n *node) out() kit.CanvasPoint { return kit.CanvasPoint{X: n.x + n.w, Y: n.portY()} }

// down is where a way back leaves the node at its lower edge (from true) or
// comes into it.
func (n *node) down(from bool) kit.CanvasPoint {
	x := n.x + n.w/2
	if !n.small() {
		if from {
			x += 18
		} else {
			x -= 18
		}
	}
	return kit.CanvasPoint{X: x, Y: n.y + n.h}
}

// up is where a way that gives up leaves the node at its top, or comes in.
func (n *node) up(from bool) kit.CanvasPoint {
	switch {
	case n.small():
		return kit.CanvasPoint{X: n.x + n.w/2, Y: n.y}
	case from:
		return kit.CanvasPoint{X: n.x + n.w - 58, Y: n.y}
	}
	return kit.CanvasPoint{X: n.x + 48, Y: n.y}
}

// wire leads from an exit of a node to another node. A way back goes under
// the row to an earlier node; one that gives up goes over it.
type wire struct {
	agentproto.FlowWire
	back, up bool
	// label is the word on its tag: why the work goes this way. A way
	// forward that is its node's only one has none. wide is the room it takes.
	label string
	wide  float32
	// born draws the wire in, hot lights it.
	born, hot float32
	// times is how often the run took it, and trip how far something is on
	// its way along it now, below zero for nothing.
	times int
	trip  float32
	// Worked out each frame: the lane, the line, where its own part ends
	// when several ways back share a lane, and how far along its node's
	// lower edge it leaves.
	lane, dx float32
	pts      []kit.CanvasPoint
	stub     int
}

// area is the part of the canvas whose nodes count for one stage of a task.
type area struct {
	stage string
	nodes []string
}

// pointer is where the pointer is and what it is over.
type pointer struct {
	x, y float32
	over bool
	node string
	// btn is the answer of an asking node it is on, tool the action of the
	// bar over a node, below zero for none.
	btn  string
	tool int
	// On a Workflow that can be changed: port is the node whose exit it is
	// on, wire the wire it is on, and act the button of that wire.
	port, wire, act string
}

// drag is what the pressed pointer does.
type drag struct {
	// mode is pan, node, or wire: a wire pulled out of the exit of a node.
	mode   string
	key    string
	x0, y0 float32
	// nx and ny are where a dragged node stood when it was pressed.
	nx, ny float32
	moved  bool
	// A pulled wire: where its end is on the canvas, the node it would go
	// into, and whether it would be a way back.
	wx, wy float32
	snap   string
	back   bool
	// exit is the exit the pulled wire would leave by.
	exit string
}

// minimap is the small map while it is pointed at: the view eases to to, and
// the map stands still so that the hand leads.
type minimap struct {
	to            *kit.CanvasPoint
	held          bool
	scale, ox, oy float32
}

// board is the canvas of one Workflow or one run of it.
type board struct {
	key shown
	// run is the run it follows, nil for a Workflow, entry what the app
	// holds of it, and seq the record it was last read at.
	run   *agentproto.Flow
	entry *agentchat.FlowEntry
	seq   int64
	// version is the version of the Workflow it shows.
	version int
	drawing agentproto.FlowDrawing
	graph   *agentproto.FlowGraph
	nodes   []*node
	wires   []*wire
	areas   []area

	view kit.CanvasView
	// rect is the canvas in the window, as last drawn.
	rect  ui.Rect
	last  time.Time
	clock float32
	// sized says every node has its width, placed its place, and fitted
	// that the view was put on the whole once. full has a phone show the
	// canvas in place of the list of nodes.
	sized, placed, fitted, full bool
	moving                      bool

	ptr  pointer
	sel  string
	drag drag
	// spots are the things that can be pressed, where they were last drawn.
	spots map[string]ui.Rect
	// bar is the node the bar of actions belongs to, and calm keeps it away
	// until the pointer has left that node.
	bar, calm string
	// at is the node the run was at when it was last read.
	at string
	// keep is the node that stays in sight while the room of the canvas
	// changes.
	keep string
	// shown is how far the panel of the picked node has come in.
	shown float32
	// far is how much the canvas shows as from far away: names only.
	far  float32
	mini minimap
	portrait
	// card asks how to send the run back, and before is the view the card
	// moved away from, which comes back when the card goes.
	card   *backCard
	before *look
	// ed is what can be and was changed on the canvas of a Workflow, and code
	// what its panels keep of rules and scripts.
	ed   edits
	code codeUI
	// past is the list of the Workflow's versions while it is open, fits the
	// list of what a run changed, and cost that of what it used.
	past *past
	fits *fitList
	cost *costList
	// unfold are the lists of a result that show all they have.
	unfold map[string]bool
	// marks say what does not add up in the Workflow, menu asks what a new
	// node is, and pill is the wire whose buttons show.
	marks []agentproto.FlowMark
	forUser
	sayings
	askedAgents
	menu *kindMenu
	pill string
}

// portrait is how the user looks, decoded once.
type portrait struct {
	picture ui.ImageSource
	tried   bool
}

// askedAgents says for which node the agents of computers were asked, and which
// computers were.
type askedAgents struct {
	agentsFor string
	agentsAt  map[string]bool
}

// forUser is what there is for the user: what an agent changed last, and of a
// run its question, or what came of it.
type forUser struct {
	news *news
	// ask is what the run asks now, while asks is set. write puts the caret
	// where the answer is written, and aim is the node that the written words
	// send the work back to.
	ask   agentproto.FlowDecision
	asks  bool
	write bool
	aim   string
	// made is what came of a run that is over, and reads says that the user
	// reads all of it.
	made  *agentproto.FlowOutcome
	reads bool
	// seen is the visit whose node was picked to show one of them.
	seen string
}

// look is a view: a zoom and the place in its middle.
type look struct{ z, cx, cy float32 }

func newBoard(key shown) *board {
	return &board{key: key, view: kit.NewCanvasView(), spots: map[string]ui.Rect{}, ptr: pointer{tool: -1}}
}

// home is the computer that keeps what the canvas shows.
func (b *board) home() string {
	if b.entry != nil {
		return b.entry.ServerID
	}
	return b.key.server
}

// kept is the computer that has the Workflow of what the canvas shows, and
// with it the Workflows and the user's own nodes inside.
func (b *board) kept(d *pen) string {
	if b.entry != nil {
		_, at, _ := d.ctl.flows().TemplateOf(b.entry)
		return at
	}
	return b.key.server
}

// isStart reports whether a node is the Start.
func (b *board) isStart(id string) bool {
	n := b.node(id)
	return n != nil && n.Kind == agentproto.FlowNodeStart
}

func (b *board) node(id string) *node {
	for _, n := range b.nodes {
		if n.ID == id {
			return n
		}
	}
	return nil
}

// load takes a drawing onto the canvas. Nodes and wires that were there keep
// their place and what they were doing; new ones come in.
func (b *board) load(d agentproto.FlowDrawing, tx locales.Messages) {
	first := b.graph == nil
	old := map[string]*node{}
	for _, n := range b.nodes {
		old[n.ID] = n
	}
	oldWires := map[string]*wire{}
	ways := map[[2]string]bool{}
	for _, w := range b.wires {
		oldWires[w.ID] = w
		if !w.back {
			ways[[2]string{w.From, w.To}] = true
		}
	}
	b.drawing, b.graph = d, d.Graph()
	b.marks = nil
	if b.key.run == "" {
		b.marks = d.Marks()
	}
	// Without places of its own, a drawing is laid out again whenever a node
	// came, went, or changed its size, and whenever the way forward changed.
	placed, changed := d.HasPlaces(), len(old) != len(d.Nodes)
	for _, w := range d.Wires {
		if !b.graph.Back(w.ID) {
			if way := [2]string{w.From, w.To}; ways[way] {
				delete(ways, way)
			} else {
				changed = true
			}
		}
	}
	changed = changed || len(ways) > 0
	b.nodes = b.nodes[:0]
	for _, dn := range d.Nodes {
		n := old[dn.ID]
		switch {
		case n == nil:
			n = &node{FlowNode: dn, glide: 1}
			if first {
				n.born = 9
			}
			changed, b.sized = true, false
		case n.Name != dn.Name || n.Kind != dn.Kind || n.Reaches != dn.Reaches:
			n.FlowNode, n.w = dn, 0
			changed, b.sized = true, false
		case n.Kind == agentproto.FlowNodeJoin && b.waysInto(n.ID) != waysInto(d, n.ID):
			// It has a dot for every way in, and is as wide as they need.
			n.FlowNode, n.w, b.sized = dn, 0, false
		default:
			n.FlowNode = dn
		}
		n.team = teamOf(dn)
		if x, y := float32(dn.X), float32(dn.Y); placed {
			// A node that was somewhere else goes to its place; one that
			// comes, and all of them the first time, are there.
			if px, py := n.place(); first || old[dn.ID] == nil || !b.placed {
				n.x, n.y, n.glide = x, y, 1
			} else if px != x || py != y {
				n.fx, n.fy, n.tx, n.ty, n.glide, n.wait = n.x, n.y, x, y, 0, 0
			}
		}
		if n.h == 0 {
			n.h = n.base()
		}
		b.nodes = append(b.nodes, n)
	}
	// A drawing that gave its places back is laid out again.
	b.placed = placed || (b.placed && !changed && !b.ed.had)
	b.ed.had = placed
	b.wires = b.wires[:0]
	for _, dw := range d.Wires {
		w := oldWires[dw.ID]
		if w == nil {
			w = &wire{trip: -1}
			if first {
				w.born = 1
			}
		}
		w.FlowWire = dw
		w.back = b.graph.Back(dw.ID)
		w.up = w.back && dw.Exit == agentproto.FlowExitStuck
		said := w.label
		if w.label = b.wireLabel(dw, w.back, tx); !w.back && w.label != said {
			b.sized, b.placed = false, placed // its nodes make room for the word
		}
		b.wires = append(b.wires, w)
	}
	b.areas = b.areas[:0]
	for _, dn := range d.Nodes {
		if dn.Stage == "" || smallKind(dn.Kind) {
			continue
		}
		i := slices.IndexFunc(b.areas, func(a area) bool { return a.stage == dn.Stage })
		if i < 0 {
			b.areas, i = append(b.areas, area{stage: dn.Stage}), len(b.areas)
		}
		b.areas[i].nodes = append(b.areas[i].nodes, dn.ID)
	}
	if b.node(b.sel) == nil {
		b.sel = ""
	}
}

// wireLabel is the word on a wire's tag. A way back says why the work goes
// back; a way forward says its answer when its node has several.
func (b *board) wireLabel(w agentproto.FlowWire, back bool, tx locales.Messages) string {
	if w.Why != "" {
		return say(tx, w.Why)
	}
	n, _ := b.graph.Node(w.From)
	if back {
		return exitName(tx, n, w.Exit)
	}
	if exits := agentproto.FlowExitsOf(n); w.Exit == agentproto.FlowExitOK || len(exits) < 2 {
		return ""
	}
	if n.Kind != agentproto.FlowNodeBranch && n.Kind != agentproto.FlowNodeAsk && n.Kind != agentproto.FlowNodeScript {
		return ""
	}
	return exitName(tx, n, w.Exit)
}

// follow takes what a run says of its nodes and wires onto the canvas.
func (b *board) follow(e *agentchat.FlowEntry, f *agentproto.Flow) {
	seen := b.run != nil
	b.run, b.entry, b.seq = f, e, f.LastSeq
	b.ask, b.asks = f.Decision()
	if b.made = nil; f.State == agentproto.FlowOver {
		if out, ok := f.Outcome(); ok {
			b.made = &out
		}
	}
	states := map[string]agentproto.FlowNodeState{}
	for _, s := range f.Nodes {
		states[s.Node] = s
	}
	visits := map[string]*agentproto.FlowVisit{}
	for i := range f.Visits {
		visits[f.Visits[i].ID] = &f.Visits[i]
	}
	for _, n := range b.nodes {
		s := states[n.ID]
		if seen && (s.State != n.state || s.Round != n.round) {
			n.flash = 1
		}
		n.state, n.round, n.visit = s.State, s.Round, visits[s.Visit]
		if n.Off && n.state == agentproto.FlowNodeTodo {
			n.state = agentproto.FlowNodeOff
		}
	}
	for _, w := range b.wires {
		times := 0
		for _, u := range f.Wires {
			if u.Wire == w.ID {
				times = u.Times
			}
		}
		if seen && times > w.times {
			w.trip = 0 // something goes along it now
		}
		w.times = times
	}
	if c := b.card; c != nil && b.node(c.to) == nil {
		b.card = nil
	}
	// The view goes along with the run while the user watches where it is:
	// with the node it left in sight, the one it came to is brought in. A
	// picked node keeps the view: the user reads its panel.
	was, at := b.node(b.at), b.focus()
	if b.at = ""; at != nil {
		b.at = at.ID
	}
	if seen && b.fitted && b.sel == "" && at != nil && at != was && (was == nil || b.inView(was)) && !b.inView(at) {
		cx, cy := b.around(at, b.view.Z)
		b.view.GlideTo(b.view.Z, cx, cy, b.rect.W, b.rect.H, .5)
	}
}

// focus is the node a run is at: one that asks the user first, then one that
// works or waits. A Workflow, and a run that is over, have none.
func (b *board) focus() *node {
	var at *node
	for _, n := range b.nodes {
		switch n.state {
		case agentproto.FlowNodeAsking:
			return n
		case agentproto.FlowNodeRunning, agentproto.FlowNodeIdle:
			if at == nil {
				at = n
			}
		}
	}
	return at
}

// place is where a node stands, or is on its way to.
func (n *node) place() (x, y float32) {
	if n.glide < 1 {
		return n.tx, n.ty
	}
	return n.x, n.y
}

// inView reports whether all of a node shows.
func (b *board) inView(n *node) bool { return b.whole(n, b.rect.W, b.rect.H) }

// whole reports whether all of a node shows in a canvas of a size.
func (b *board) whole(n *node, w, h float32) bool {
	x, y := n.place()
	x0, y0 := b.view.Screen(x, y)
	x1, y1 := b.view.Screen(x+n.w, y+n.base())
	return x0 >= 0 && y0 >= 0 && x1 <= w && y1 <= h
}

// resized keeps in sight what the user looks at while the room of the canvas
// changes, as it does when a chat opens beside it and when the window is
// made smaller: the picked node, else the node the run is at, where it
// showed whole before the change began.
func (b *board) resized(was ui.Rect) {
	n := b.node(b.keep)
	if n == nil {
		if n = b.node(b.sel); n == nil {
			n = b.focus()
		}
		if n == nil || b.card != nil || b.drag.mode != "" || !b.whole(n, was.W, was.H) {
			return
		}
		b.keep = n.ID
	}
	b.reveal(n, .3)
}

// around is the middle of a view at a zoom that shows a node, with no more
// of the empty room beside the nodes than it has to. Without a node it shows
// where the nodes begin.
func (b *board) around(n *node, z float32) (cx, cy float32) {
	all := b.bounds(true)
	halfW, halfH := b.rect.W/z/2, b.rect.H/z/2
	cx, cy = all.X0+halfW, (all.Y0+all.Y1)/2
	if n != nil {
		x, y := n.place()
		cx, cy = x+n.w/2, y+n.base()/2
	}
	within := func(at, from, to, half float32) float32 {
		if to-from <= 2*half {
			return (from + to) / 2
		}
		return max(from+half, min(at, to-half))
	}
	return within(cx, all.X0, all.X1, halfW), within(cy, all.Y0, all.Y1, halfH)
}

// pick opens the panel of a node and brings the node in sight.
func (b *board) pick(n *node) {
	b.sel = n.ID
	b.reveal(n, .35)
}

// reveal moves the view by as little as shows a node whole: clear of the
// edges, and of the panel where one is open.
func (b *board) reveal(n *node, dur float32) {
	const edge = 24
	room := b.rect.W
	if b.sel != "" && room >= panelW+120 {
		room -= panelW + 14
	}
	x, y := n.place()
	x0, y0 := b.view.Screen(x, y)
	x1, y1 := b.view.Screen(x+n.w, y+n.base())
	// by is how far the view has to move along one side for a stretch to lie
	// between two edges; a stretch too long for them keeps its beginning.
	by := func(from, to, least, most float32) float32 {
		switch {
		case from < least || to-from > most-least:
			return from - least
		case to > most:
			return to - most
		}
		return 0
	}
	dx, dy := by(x0, x1, edge, room-edge), by(y0, y1, edge+34, b.rect.H-edge) // its bar stands over it
	if dx != 0 || dy != 0 {
		cx, cy := b.view.World(b.rect.W/2, b.rect.H/2)
		b.view.GlideTo(b.view.Z, cx+dx/b.view.Z, cy+dy/b.view.Z, b.rect.W, b.rect.H, dur)
	}
}

// goTo brings a node into the middle of the view, at a size that can be read.
func (b *board) goTo(n *node) {
	z := max(b.view.Z, readable)
	cx, cy := b.around(n, z)
	b.view.GlideTo(z, cx, cy, b.rect.W, b.rect.H, .45)
}

// readable is the least zoom of the first view: smaller, and what the nodes
// say cannot be read.
const readable = .8

// open is the first view: all of it where that can be read, and else, at a
// size that can, the part a run is at, or where a Workflow begins.
func (b *board) open() {
	all := b.bounds(true)
	z, cx, cy := kit.CanvasFit(all, b.rect.W, b.rect.H, 70, 110, 1.1)
	if z < readable && !all.Empty() {
		z = readable
		cx, cy = b.around(b.focus(), z)
	}
	b.view.Look(z, cx, cy+b.lift()/z, b.rect.W, b.rect.H)
}

// bounds is the room the nodes take, with their ways back. target takes the
// places they glide to.
func (b *board) bounds(target bool) kit.CanvasBounds {
	out := kit.CanvasBounds{}
	for _, n := range b.nodes {
		x, y := n.x, n.y
		if target && n.glide < 1 {
			x, y = n.tx, n.ty
		}
		out = out.Add(x, y, n.w, n.base())
	}
	if out.Empty() {
		return out
	}
	out.X0, out.Y0, out.X1, out.Y1 = out.X0-40, out.Y0-96, out.X1+40, out.Y1+110
	return out
}

// fit glides to where all of it shows, or goes there at once for no time.
func (b *board) fit(dur float32) {
	z, cx, cy := kit.CanvasFit(b.bounds(true), b.rect.W, b.rect.H, 70, 110, 1.1)
	b.view.GlideTo(z, cx, cy+b.lift()/z, b.rect.W, b.rect.H, dur)
}

// lift is how far over the middle of the canvas the nodes stand: the ways back
// are under them.
func (b *board) lift() float32 { return 14 }

// tidy asks the layout library where the nodes go. With glide they move
// there; without, they are there.
func (b *board) tidy(glide bool) {
	var nodes []layout.Node
	for _, n := range b.nodes {
		nodes = append(nodes, layout.Node{ID: n.ID, W: n.w, H: n.base()})
	}
	var wires []layout.Wire
	for _, w := range b.wires {
		if !w.back {
			wires = append(wires, layout.Wire{From: w.From, To: w.To, Word: w.wide})
		}
	}
	at, err := layout.Places(nodes, wires)
	if err != nil || len(at) != len(nodes) {
		// Without the library the nodes stand in a row, in their order.
		at = map[string][2]float32{}
		x := float32(0)
		for _, n := range b.nodes {
			at[n.ID] = [2]float32{x + n.w/2, 0}
			x += n.w + 52
		}
	}
	order := slices.Clone(b.nodes)
	for _, n := range b.nodes {
		c := at[n.ID]
		n.tx, n.ty = float32(math.Round(float64(c[0]-n.w/2))), float32(math.Round(float64(c[1]-n.base()/2)))
	}
	slices.SortStableFunc(order, func(x, y *node) int { return int(x.tx - y.tx) })
	for i, n := range order {
		if !glide || n.born < 1 {
			n.x, n.y, n.glide = n.tx, n.ty, 1
			continue
		}
		n.fx, n.fy, n.glide, n.wait = n.x, n.y, 0, float32(i)*.022
	}
	b.placed = true
}

// hit is the node at a place of the canvas, the one drawn last first.
func (b *board) hit(wx, wy float32) *node {
	for i := len(b.nodes) - 1; i >= 0; i-- {
		if n := b.nodes[i]; wx >= n.x && wx <= n.x+n.w && wy >= n.y && wy <= n.y+n.h {
			return n
		}
	}
	return nil
}

// tick moves everything on to now and reports whether anything still moves.
func (b *board) tick(now time.Time, still bool) bool {
	dt := float32(0)
	if !b.last.IsZero() {
		dt = float32(now.Sub(b.last).Seconds())
	}
	b.last = now
	dt = max(0, min(dt, .05))
	if still {
		// Without motion everything is where it goes at once.
		dt = 10
	}
	b.clock += dt
	if l := b.before; l != nil && b.card == nil {
		b.before = nil
		b.view.GlideTo(l.z, l.cx, l.cy, b.rect.W, b.rect.H, .4)
	}
	moving := b.drag.mode != "" || b.view.Tick(dt, b.rect.W, b.rect.H)
	step := func(v *float32, to, rate float32) {
		if d := *v - to; d > .004 || d < -.004 {
			*v, moving = kit.EaseToward(*v, to, dt, rate), true
		} else {
			*v = to
		}
	}
	if at := b.mini.to; at != nil {
		cx, cy := b.view.World(b.rect.W/2, b.rect.H/2)
		cx, cy = kit.EaseToward(cx, at.X, dt, 14), kit.EaseToward(cy, at.Y, dt, 14)
		b.view.Look(b.view.Z, cx, cy, b.rect.W, b.rect.H)
		if d := (cx - at.X) + (cy - at.Y); !b.mini.held && d < .5 && d > -.5 {
			b.mini.to = nil
		}
		moving = true
	}
	far := float32(0)
	if b.view.Z < .62 {
		far = 1
	}
	step(&b.far, far, 12)
	if b.sel == "" {
		b.shown = 0
	}
	step(&b.shown, 1, 14)
	for _, n := range b.nodes {
		if n.born < 2 {
			n.born += dt
			moving = true
		}
		if n.glide < 1 {
			if n.wait > 0 {
				n.wait -= dt
			} else {
				n.glide = min(1, n.glide+dt/.5)
				q := kit.EaseOutCubic(n.glide)
				n.x, n.y = n.fx+(n.tx-n.fx)*q, n.fy+(n.ty-n.fy)*q
			}
			moving = true
		}
		hot, picked, bar := float32(0), float32(0), float32(0)
		if b.ptr.node == n.ID || (b.drag.mode == "wire" && (b.drag.key == n.ID || b.drag.snap == n.ID)) {
			hot = 1
		}
		if b.sel == n.ID {
			picked = 1
		}
		if b.bar == n.ID {
			bar = 1
		}
		step(&n.hot, hot, 16)
		step(&n.picked, picked, 20)
		step(&n.bar, bar, 18)
		step(&n.flash, 0, 3)
		step(&n.h, b.height(n), 13)
		if n.state == agentproto.FlowNodeRunning || n.state == agentproto.FlowNodeAsking {
			moving = true // its light turns, its ring beats
		}
	}
	for _, w := range b.wires {
		if w.born < 1 {
			w.born, moving = min(1, w.born+dt/.38), true
		}
		if w.trip >= 0 {
			if w.trip += dt / .7; w.trip >= 1 {
				w.trip = -1
			}
			moving = true
		}
		hot := float32(0)
		switch {
		case b.ptr.wire == w.ID:
			hot = 1
		case b.run == nil && b.drag.mode == "" && (b.ptr.node == w.From || b.ptr.node == w.To):
			hot = 1
		case b.aims(w):
			hot = 1 // the way the written words send the work
		}
		step(&w.hot, hot, 14)
		if w.hot > 0 && w.back {
			moving = true // its dashes walk
		}
	}
	if c := b.card; c != nil && c.born < 1 {
		c.born, moving = min(1, c.born+dt/.16), true
	}
	if m := b.menu; m != nil && m.born < 1 {
		m.born, moving = min(1, m.born+dt/.14), true
	}
	b.moving = moving
	return moving
}

// waysInto is how many ways lead into a node, and of a board into one it shows.
func waysInto(d agentproto.FlowDrawing, id string) (ways int) {
	for _, w := range d.Wires {
		if w.To == id {
			ways++
		}
	}
	return ways
}

func (b *board) waysInto(id string) (ways int) {
	for _, w := range b.wires {
		if w.To == id {
			ways++
		}
	}
	return ways
}

// height is how tall a node wants to be now: it grows while it asks, while a
// check works off its conditions, and when it is looked at closely.
func (b *board) height(n *node) float32 {
	h := n.base()
	if n.small() {
		return h
	}
	if b.run != nil {
		switch {
		case n.state == agentproto.FlowNodeAsking && len(b.answers(n)) > 0:
			return headH + 4 + 30 + 12 + b.askLine(n)
		case n.state == agentproto.FlowNodeRunning && n.Kind == agentproto.FlowNodeCheck && len(n.Holds) > 0:
			return headH + 22*float32(len(n.Holds)) + 18
		}
		return h
	}
	if lines := len(n.Holds); b.view.Z >= 1.22 && n.Kind == agentproto.FlowNodeCheck && lines > 1 {
		return headH + 12 + 18*float32(lines) + 6
	}
	return h
}
