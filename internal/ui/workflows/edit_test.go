//go:build !ios && !android

package workflows

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// drag presses a node and lets it go a distance away, in the window's units.
func (s *screen) drag(id string, dx, dy float32) {
	s.t.Helper()
	x, y := s.at(id, .5, .2)
	s.Press(ui.Point{X: x, Y: y}, 0)
	s.MoveTo(ui.Point{X: x + dx/3, Y: y + dy/3})
	s.MoveTo(ui.Point{X: x + dx, Y: y + dy})
	s.Release(ui.Point{X: x + dx, Y: y + dy})
	s.settle()
}

// edit brings a node into view, as the user would by moving the canvas, and
// presses a button of the bar over it. The pointer comes from beside the
// node: a bar that was used stays away until the pointer has left its node.
func (s *screen) edit(id, do string) {
	s.t.Helper()
	b := s.ctl.board
	if n := b.node(id); n != nil && !b.inView(n) {
		b.goTo(n)
		s.settle()
	}
	r := s.canvas()
	s.MoveTo(ui.Point{X: r.X + 3, Y: r.Y + 3})
	s.settle()
	s.tool(id, do)
}

// own is the one Workflow of the user's own that the computer keeps.
func (s *screen) own() agentproto.FlowTemplate {
	s.t.Helper()
	own := s.app.homes[devRemote].own
	if len(own) != 1 {
		s.t.Fatalf("the computer keeps %d Workflows of the user's own", len(own))
	}
	return own[0]
}

// kept is the one change the computer was told of last, by its words.
func (s *screen) kept() string {
	s.t.Helper()
	calls := s.app.takeCalls()
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "template.save ") {
		s.t.Fatalf("one change expected, got %v", calls)
	}
	// The Workflow in the call still says what its last version changed; what
	// this one changes comes after it.
	words := calls[0][strings.LastIndex(calls[0], `"changed":"`)+len(`"changed":"`):]
	words, _, _ = strings.Cut(words, `"`)
	return words
}

func ways(d agentproto.FlowDrawing) string {
	var out []string
	for _, w := range d.Wires {
		out = append(out, w.From+"."+w.Exit+">"+w.To)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// A Workflow is changed on its canvas. Each change is kept by its computer as
// the next version, and every change can be taken back.
func TestAWorkflowIsChangedOnTheCanvas(t *testing.T) {
	a := newFakeApp()
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 800)
	b := func() *board { return s.ctl.board }
	if s.offered(tx.FlowUndo()) || s.offered(tx.FlowRedo()) || s.offered(tx.FlowTidy()) {
		t.Fatal("an untouched Workflow offers to take something back or to tidy")
	}

	// A dragged node goes with the pointer, the others stay.
	z := b().view.Z
	at := func(id string) [2]float32 { n := b().node(id); return [2]float32{n.x, n.y} }
	build, plan := at("build"), at("plan")
	s.drag("build", 48, 96)
	if got, want := at("build"), [2]float32{build[0] + 48/z, build[1] + 96/z}; math.Abs(float64(got[0]-want[0])) > 1 || math.Abs(float64(got[1]-want[1])) > 1 {
		t.Fatalf("the dragged node stands at %v, want %v", got, want)
	}
	if at("plan") != plan {
		t.Errorf("another node moved from %v to %v", plan, at("plan"))
	}
	if got := s.kept(); got != changedMoved {
		t.Errorf("the change says %q", got)
	}
	if own := s.own(); own.Version != 2 || !own.Drawing.HasPlaces() {
		t.Fatalf("the computer keeps version %d, with places %v", own.Version, own.Drawing.HasPlaces())
	}
	if b().sel != "" {
		t.Error("letting a dragged node go opened its panel")
	}
	s.shot("edit-moved")

	// Taking it back and making it again.
	s.press(tx.FlowUndo())
	if got := s.kept(); at("build") != build || got != changedUndone || s.own().Version != 3 {
		t.Fatalf("after undo the node stands at %v, want %v; kept as %q, version %d", at("build"), build, got, s.own().Version)
	}
	if s.own().Drawing.HasPlaces() || s.offered(tx.FlowUndo()) || !s.offered(tx.FlowRedo()) {
		t.Error("undo did not bring the first drawing back")
	}
	s.press(tx.FlowRedo())
	if at("build") == build || s.kept() != changedRedone {
		t.Fatal("redo did not move the node again")
	}
	// Tidying gives the places back to the layout.
	s.press(tx.FlowTidy())
	if at("build") != build || s.kept() != changedTidied || s.own().Drawing.HasPlaces() || s.offered(tx.FlowTidy()) {
		t.Fatalf("after tidying the node stands at %v, want %v", at("build"), build)
	}

	// A node is switched off and on from the bar over it. Start has no bar.
	if got := s.offers("start"); got != "" {
		t.Errorf("Start offers %q", got)
	}
	s.edit("review", toolSwitch)
	if got := s.kept(); got != changedOff || !b().node("review").Off {
		t.Fatalf("switching off was kept as %q", got)
	}
	s.shot("edit-switched-off")
	s.edit("review", toolSwitch)
	if got := s.kept(); got != changedOn || b().node("review").Off {
		t.Fatalf("switching on was kept as %q", got)
	}

	// Taking a node out leads the way on past it; its way back goes with it.
	before := ways(b().drawing)
	s.edit("agree", toolDelete)
	if got := s.kept(); got != changedRemoved || b().node("agree") != nil {
		t.Fatalf("taking out was kept as %q", got)
	}
	d := s.own().Drawing
	if got := ways(d); !strings.Contains(got, "plan.ok>build") || strings.Contains(got, "agree") {
		t.Fatalf("the ways are %s", got)
	}
	if marks := d.Marks(); len(marks) != 0 {
		t.Errorf("the drawing does not add up: %v", marks)
	}
	s.shot("edit-removed")
	s.press(tx.FlowUndo())
	if a.takeCalls(); b().node("agree") == nil || ways(b().drawing) != before {
		t.Fatalf("undo did not bring the node back with its ways: %s", ways(b().drawing))
	}
	// A node where ways part goes with all its wires.
	s.edit("check", toolDelete)
	if got := ways(s.own().Drawing); strings.Contains(got, "check") {
		t.Fatalf("the ways are %s", got)
	}
	s.press(tx.FlowUndo())
	a.takeCalls()

	// A computer that does not keep the change: the canvas shows what it has.
	a.refuse = errors.New("the disk is full")
	s.edit("review", toolDelete)
	s.settle()
	if b().node("review") == nil {
		t.Error("a change the computer refused stays on the canvas")
	}
	if len(a.toasts) != 1 || !strings.Contains(a.toasts[0], tx.FlowChangeFailed()) || !strings.Contains(a.toasts[0], "the disk is full") {
		t.Errorf("the refusal was told as %v", a.toasts)
	}
	// The same for a node that was dragged: it goes back where it stood.
	here := at("build")
	s.drag("build", 30, 60)
	s.settle()
	if at("build") != here || len(a.toasts) != 2 {
		t.Errorf("a move the computer refused left the node at %v, want %v", at("build"), here)
	}
	a.refuse = nil
	a.takeCalls()

	// A computer out of reach: nothing can be changed.
	a.away[devRemote] = true
	a.store.Rev()
	s.settle()
	if got := s.offers("review"); got != "" || s.offered(tx.FlowUndo()) {
		t.Errorf("out of reach the node offers %q", got)
	}
	here = at("build")
	s.drag("build", 30, 30)
	if at("build") != here || len(a.takeCalls()) != 0 {
		t.Error("out of reach a node was moved")
	}
}

// The nodes of a run keep the places the layout gave them: dragging one moves
// the view.
func TestTheNodesOfARunAreNotMoved(t *testing.T) {
	a := newFakeApp()
	a.development("run-1", wanted, play("build"))
	s := showPage(t, a, 1280, 800)
	b := s.ctl.board
	n := b.node("build")
	x, y, ox := n.x, n.y, b.view.OX
	s.drag("build", 40, 0)
	if n.x != x || n.y != y || b.view.OX == ox {
		t.Errorf("the node went from %v,%v to %v,%v and the view from %v to %v", x, y, n.x, n.y, ox, b.view.OX)
	}
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Errorf("dragging told the computer %v", calls)
	}
}
