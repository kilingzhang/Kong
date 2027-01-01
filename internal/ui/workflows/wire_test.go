//go:build !ios && !android

package workflows

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/ui/kit"
)

// exit is where the exit of a node lies in the window.
func (s *screen) exit(id string) (x, y float32) {
	s.t.Helper()
	b := s.ctl.board
	n := b.node(id)
	if n == nil {
		s.t.Fatalf("the canvas has no node %q", id)
	}
	r, o := s.canvas(), n.out()
	sx, sy := b.view.Screen(o.X, o.Y)
	return r.X + sx, r.Y + sy
}

// grab presses the exit of a node and pulls a wire to a point of the window,
// without letting it go.
func (s *screen) grab(id string, x, y float32) {
	s.t.Helper()
	px, py := s.exit(id)
	s.MoveTo(ui.Point{X: px - 30, Y: py})
	s.MoveTo(ui.Point{X: px, Y: py})
	s.settle()
	s.Press(ui.Point{X: px, Y: py}, 0)
	s.MoveTo(ui.Point{X: (px + x) / 2, Y: (py + y) / 2})
	s.MoveTo(ui.Point{X: x, Y: y})
	s.settle()
}

// pull pulls a wire out of a node and lets it go on another.
func (s *screen) pull(from, to string) {
	s.t.Helper()
	x, y := s.at(to, .5, .5)
	s.grab(from, x, y)
	s.Release(ui.Point{X: x, Y: y})
	s.settle()
}

// wire is the wire of the canvas that leads a way.
func (s *screen) wire(from, exit, to string) *wire {
	s.t.Helper()
	for _, w := range s.ctl.board.wires {
		if w.From == from && w.Exit == exit && w.To == to {
			return w
		}
	}
	s.t.Fatalf("no wire leads %s.%s>%s, the ways are %s", from, exit, to, ways(s.ctl.board.drawing))
	return nil
}

// onWire holds the pointer on a wire and presses one of its buttons.
func (s *screen) onWire(w *wire, act string) {
	s.t.Helper()
	b, r := s.ctl.board, s.canvas()
	at := kit.CanvasAlong(w.shownPts(), .5)
	x, y := b.view.Screen(at.X, at.Y)
	if x < 40 || y < 40 || x > r.W-40 || y > r.H-40 {
		// Out of sight: the user moves the canvas there first.
		b.goTo(b.node(w.From))
		s.settle()
		at = kit.CanvasAlong(w.shownPts(), .5)
		x, y = b.view.Screen(at.X, at.Y)
	}
	s.MoveTo(ui.Point{X: r.X + 3, Y: r.Y + 3})
	s.MoveTo(ui.Point{X: r.X + x, Y: r.Y + y})
	s.settle()
	if b.ptr.wire != w.ID {
		s.t.Fatalf("the pointer is on wire %q, want %q", b.ptr.wire, w.ID)
	}
	s.pressSpot("wire:" + act)
}

// kinds are the kinds the open menu offers.
func (s *screen) kinds() string {
	var out []string
	for _, k := range kinds {
		if s.offered(kindName(tx, k)) {
			out = append(out, k)
		}
	}
	return strings.Join(out, " ")
}

func codes(marks []agentproto.FlowMark) string {
	var out []string
	for _, m := range marks {
		out = append(out, m.Code)
	}
	return strings.Join(out, " ")
}

// Nodes are added and wired on the canvas: a press on an exit puts a node
// behind it, a pulled wire leads to another node or asks what comes where it
// was let go, and a wire takes a node into its middle or is cut. What does
// not add up is marked, and such a Workflow cannot be started.
func TestNodesAreAddedAndWired(t *testing.T) {
	a := newFakeApp()
	s := showOwn(t, a, flow.BuiltInReport, 1280, 800)
	b := func() *board { return s.ctl.board }
	first := ways(b().drawing)

	// A press on the exit of a node that leads on to one other: the new node
	// goes between the two. Nothing leads on from an End, so none is offered.
	x, y := s.exit("compose")
	s.MoveTo(ui.Point{X: x - 30, Y: y})
	s.MoveTo(ui.Point{X: x, Y: y})
	s.settle()
	if b().ptr.port != "compose" {
		t.Fatalf("the pointer is on the exit of %q", b().ptr.port)
	}
	s.ClickAt(ui.Point{X: x, Y: y})
	s.settle()
	if got := s.kinds(); got != "agent check review ask branch script join" {
		t.Fatalf("between two nodes the menu offers %q", got)
	}
	s.shot("wire-menu")
	s.press(kindName(tx, agentproto.FlowNodeCheck))
	if got := s.kept(); got != changedAdded {
		t.Fatalf("adding was kept as %q", got)
	}
	d := s.own().Drawing
	if got := ways(d); !strings.Contains(got, "compose.ok>check-1") || !strings.Contains(got, "check-1.ok>verify") || strings.Contains(got, "compose.ok>verify") {
		t.Fatalf("the ways are %s", got)
	}
	if d.HasPlaces() {
		t.Error("a node put between two gave the drawing places of its own")
	}
	if n := b().node("check-1"); n == nil || n.Stage != "" || !b().inView(n) || b().sel != "check-1" {
		t.Errorf("the new node is %+v, picked is %q", n, b().sel)
	}
	// It has nothing to judge by yet: it is marked, and the Workflow cannot
	// be started until it has.
	if got := codes(b().marks); got != agentproto.FlowMarkNoCondition || s.offered(tx.FlowStart()) {
		t.Fatalf("the marks are %q, and it can be started: %v", got, s.offered(tx.FlowStart()))
	}
	if s.offered(tx.FlowStart()) {
		t.Error("a Workflow that does not add up can be started")
	}
	s.has(tx.FlowMarkNoCondition())
	s.shot("wire-added-between")
	s.press(tx.FlowUndo())
	if a.takeCalls(); ways(b().drawing) != first || len(b().marks) != 0 || !s.offered(tx.FlowStart()) {
		t.Fatalf("undo left the ways %s and the marks %q", ways(b().drawing), codes(b().marks))
	}

	// A wire pulled to an earlier node is a way back, by the exit that says
	// the node did not hold. The second from the same exit needs a reason.
	vx, vy := s.at("collect", .5, .5)
	s.grab("verify", vx, vy)
	if dr := b().drag; dr.snap != "collect" || !dr.back || dr.exit != agentproto.FlowExitNo {
		t.Fatalf("the pulled wire would go into %q, back %v, by %q", dr.snap, dr.back, dr.exit)
	}
	s.shot("wire-pulled-back")
	s.Release(ui.Point{X: vx, Y: vy})
	s.settle()
	if got := s.kept(); got != changedWired || !strings.Contains(ways(b().drawing), "verify.no>collect") {
		t.Fatalf("the wire was kept as %q, the ways are %s", got, ways(b().drawing))
	}
	if w := s.wire("verify", "no", "collect"); !w.back {
		t.Error("the wire to an earlier node is no way back")
	}
	if got := codes(b().marks); got != agentproto.FlowMarkWays {
		t.Fatalf("the marks are %q", got)
	}
	// The same way is not drawn twice, and no wire leads into Start.
	s.pull("verify", "compose")
	s.pull("verify", "start")
	if calls := a.takeCalls(); len(calls) != 0 || b().menu != nil {
		t.Fatalf("a wire that cannot be drawn told the computer %v", calls)
	}
	// Cutting it puts the Workflow right again.
	s.onWire(s.wire("verify", "no", "collect"), wireCut)
	if got := s.kept(); got != changedCut || ways(b().drawing) != first || len(b().marks) != 0 {
		t.Fatalf("cutting was kept as %q, the ways are %s", got, ways(b().drawing))
	}

	// A wire let go in empty room asks what comes there. A sentence is a node
	// too: a session that is told it. The node stands where the wire was let
	// go, so from now on every node has its place.
	r := s.canvas()
	sx, sy := s.at("send", .5, 1)
	s.grab("send", sx+40, sy+150)
	wx, wy := b().view.World(sx+40-r.X, sy+150-r.Y)
	s.Release(ui.Point{X: sx + 40, Y: sy + 150})
	s.settle()
	if got := s.kinds(); got != "agent check review ask branch script join end" {
		t.Fatalf("in empty room the menu offers %q", got)
	}
	s.shot("wire-let-go")
	s.Type("Tell the team that the report went out and where it is.")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.kept(); got != changedAdded {
		t.Fatalf("adding was kept as %q", got)
	}
	told := b().node("agent-1")
	if told == nil || told.Work != "Tell the team that the report went out and where it is." || told.Name != "Tell the team that the…" || told.Stage != agentproto.IssueStageDeploy {
		t.Fatalf("the new node is %+v", told)
	}
	if dx, dy := told.x-wx, told.portY()-wy; dx*dx+dy*dy > 4 {
		t.Errorf("the new node stands %v,%v from where the wire was let go", dx, dy)
	}
	if d = s.own().Drawing; !d.HasPlaces() || !strings.Contains(ways(d), "send.ok>agent-1") || len(b().marks) != 0 {
		t.Fatalf("places %v, ways %s, marks %q", d.HasPlaces(), ways(d), codes(b().marks))
	}
	// A wire pulled on to a later node is a way forward.
	s.pull("agent-1", "end")
	if got := s.kept(); got != changedWired || !strings.Contains(ways(b().drawing), "agent-1.ok>end") || len(b().marks) != 0 {
		t.Fatalf("the wire was kept as %q, ways %s, marks %q", got, ways(b().drawing), codes(b().marks))
	}

	// The plus on a wire puts a node into it. Where the nodes have places,
	// those behind it make room.
	was := b().node("compose").x
	s.onWire(s.wire("collect", "ok", "compose"), wirePlus)
	s.press(kindName(tx, agentproto.FlowNodeAsk))
	if got := s.kept(); got != changedAdded {
		t.Fatalf("adding was kept as %q", got)
	}
	ask := b().node("ask-1")
	if got := ways(b().drawing); ask == nil || !strings.Contains(got, "collect.ok>ask-1") || !strings.Contains(got, "ask-1.ok>compose") {
		t.Fatalf("the ways are %s", got)
	}
	if moved := b().node("compose").x - was; ask.x != was || moved < cardW+50 {
		t.Errorf("the new node stands at %v, want %v, and the next moved on by %v", ask.x, was, moved)
	}
	if say(tx, ask.Name) != tx.FlowWordYouAgree() || ask.Work == "" || len(b().marks) != 0 {
		t.Errorf("the new node is %+v, marks %q", ask.FlowNode, codes(b().marks))
	}
	s.shot("wire-node-in-wire")

	// A node of its own from the corner: no way leads to it yet, and a Join
	// needs more than one. The strip says how much is to be put right, and a
	// press goes there.
	s.press(tx.FlowPanelClose())
	s.press(tx.FlowAddNode())
	s.press(kindName(tx, agentproto.FlowNodeJoin))
	if got := s.kept(); got != changedAdded || b().node("join-1") == nil {
		t.Fatalf("adding was kept as %q", got)
	}
	if got := codes(b().marks); got != agentproto.FlowMarkUnreached+" "+agentproto.FlowMarkJoin {
		t.Fatalf("the marks are %q", got)
	}
	s.press(tx.FlowPanelClose())
	s.press(tx.FlowMarksCount(2))
	if b().sel != "join-1" {
		t.Fatalf("the press on what is to be put right picked %q", b().sel)
	}
	s.has(tx.FlowMarkUnreached(), tx.FlowMarkJoin())
	s.shot("wire-marks")
	s.edit("join-1", toolDelete)
	if a.takeCalls(); len(b().marks) != 0 || !s.offered(tx.FlowStart()) {
		t.Fatalf("with the node gone the marks are %q", codes(b().marks))
	}

	// A press beside the menu puts it away, and nothing is added.
	s.press(tx.FlowAddNode())
	if b().menu == nil {
		t.Fatal("the corner opened no menu")
	}
	s.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + 40})
	s.settle()
	if calls := a.takeCalls(); b().menu != nil || len(calls) != 0 {
		t.Fatalf("a press beside the menu left it open, or told the computer %v", calls)
	}
}

// The nodes of a run have no exits to pull at: a press there is a press on
// the node.
func TestARunHasNoWiresToPull(t *testing.T) {
	a := newFakeApp()
	a.development("run-1", wanted, play("build"))
	s := showPage(t, a, 1280, 800)
	b := s.ctl.board
	x, y := s.exit("build")
	s.MoveTo(ui.Point{X: x - 30, Y: y})
	s.MoveTo(ui.Point{X: x - 2, Y: y})
	s.settle()
	if b.ptr.port != "" {
		t.Fatal("a node of a run offers its exit")
	}
	s.Press(ui.Point{X: x - 2, Y: y}, 0)
	s.MoveTo(ui.Point{X: x + 60, Y: y + 80})
	s.Release(ui.Point{X: x + 60, Y: y + 80})
	s.settle()
	if calls := a.takeCalls(); b.menu != nil || len(calls) != 0 {
		t.Fatalf("pulling at a run told the computer %v", calls)
	}
}
