//go:build !ios && !android

package flow

import (
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

var (
	planner = agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: "s-plan", Name: "Codex"}
	builder = agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: "s-build", Name: "Codex"}
)

// fitsSaid is the differences of a run in a line: node:how, with "(gone)"
// for a node that is no longer in the drawing.
func fitsSaid(fits []agentproto.FlowFit) string {
	var out []string
	for _, f := range fits {
		text := f.Node + ":" + f.How
		if f.Gone {
			text += "(gone)"
		}
		out = append(out, text)
	}
	return strings.Join(out, " ")
}

func fitOf(t *testing.T, fits []agentproto.FlowFit, node string) agentproto.FlowFit {
	t.Helper()
	i := slices.IndexFunc(fits, func(f agentproto.FlowFit) bool { return f.Node == node })
	if i < 0 {
		t.Fatalf("no difference at %q in %s", node, fitsSaid(fits))
	}
	return fits[i]
}

func mustEdit(t fataler, d agentproto.FlowDrawing, ops ...agentproto.FlowOp) agentproto.FlowDrawing {
	out, err := Edit(d, NameOps(d, ops))
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	return out
}

func wire(from, exit, to string, why ...string) agentproto.FlowOp {
	w := agentproto.FlowWire{From: from, Exit: exit, To: to}
	if len(why) > 0 {
		w.Why = why[0]
	}
	return agentproto.FlowOp{Op: agentproto.FlowOpWire, Wire: &w}
}

// unwire names a wire by where it leads, as the Workflows of Kong do.
func unwire(from, exit, to string) agentproto.FlowOp {
	return agentproto.FlowOp{Op: agentproto.FlowOpUnwire, ID: from + "-" + exit + "-" + to}
}

func nodes(w *world, why string, ops ...agentproto.FlowOp) []agentproto.FlowRecord {
	return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{Ops: NameOps(w.s.Drawing(), ops), Why: why}}}
}

// waysSaid is every wire of a drawing by where it leads, sorted.
func waysSaid(d agentproto.FlowDrawing) string {
	var out []string
	for _, w := range d.Wires {
		out = append(out, w.From+"-"+w.Exit+">"+w.To)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// fitted is a run of Development whose plan left the review out and added a
// node behind the user's acceptance, in which the user then rewrote what
// Build is told, and another session drew one more way back.
func fitted(t *testing.T) *world {
	t.Helper()
	w := newWorld(t, dev(), true)
	w.answer = func(node string, _ int, _ bool) string {
		if node == "agree" {
			return ""
		}
		return agentproto.FlowExitOK
	}
	w.run(100)
	if got := w.s.Fits(); len(got) != 0 {
		t.Fatalf("a run that changed nothing differs in nothing: %s", fitsSaid(got))
	}
	deploy := agent("", "Deploy to test", "Deploy it to the test environment.", agentproto.IssueStageTest)
	w.must(planner, nodes(w, "A config change needs no review, and has to be tried on test.",
		agentproto.FlowOp{Op: agentproto.FlowOpOff, ID: "review"},
		agentproto.FlowOp{Op: agentproto.FlowOpAdd, Node: &deploy},
		unwire("accept", agentproto.FlowExitOK, "merge"),
		wire("accept", agentproto.FlowExitOK, "#1"),
		wire("#1", agentproto.FlowExitOK, "merge"),
	), nil)
	build, _ := w.s.Drawing().Node("build")
	build.Work = "Do the items of the plan, and write a test for each."
	w.must(you, nodes(w, "", agentproto.FlowOp{Op: agentproto.FlowOpSet, Node: &build}), nil)
	w.must(builder, nodes(w, "The plan may turn out wrong at the end too.", wire("accept", agentproto.FlowExitNo, "plan", "The plan itself is wrong")), nil)
	return w
}

func TestARunSaysWhereItDiffersFromItsWorkflow(t *testing.T) {
	w := fitted(t)
	fits := w.s.Fits()
	// "You accept" leads to the new node now: that wire belongs to the node
	// that came, and only its new way back is its own.
	if got := fitsSaid(fits); got != "build:changed review:out accept:ways n1:added" {
		t.Fatalf("differences: %s", got)
	}
	for node, by := range map[string]agentproto.IssueAuthor{"build": you, "review": planner, "accept": builder, "n1": planner} {
		if f := fitOf(t, fits, node); !f.By.Same(by) || f.AtMs == 0 {
			t.Fatalf("%s is the doing of %+v, not of %+v", node, f.By, by)
		}
	}
	if f := fitOf(t, fits, "review"); f.Why != "A config change needs no review, and has to be tried on test." || f.Name != "Review" || f.Kind != agentproto.FlowNodeReview {
		t.Fatalf("the review: %+v", f)
	}
	if f := fitOf(t, fits, "n1"); f.Name != "Deploy to test" {
		t.Fatalf("the new node: %+v", f)
	}

	// Where a node lies on the canvas is no difference, and moving one
	// leaves every difference with the change that made it.
	review, _ := w.s.Drawing().Node("review")
	review.X, review.Y = 400, 80
	look, _ := w.s.Drawing().Node("look")
	look.X = 400
	moved := nodes(w, "", agentproto.FlowOp{Op: agentproto.FlowOpSet, Node: &review}, agentproto.FlowOp{Op: agentproto.FlowOpSet, Node: &look})
	moved[0].Nodes.Places = true
	w.must(you, moved, nil)
	after := w.s.Fits()
	if fitsSaid(after) != fitsSaid(fits) || !fitOf(t, after, "review").By.Same(planner) {
		t.Fatalf("after moving two nodes: %s", fitsSaid(after))
	}

	// A difference that a later change makes another one is that change's.
	build, _ := w.s.Drawing().Node("build")
	build.Work = "Do the items of the plan."
	w.must(builder, nodes(w, "No tests in this project.", agentproto.FlowOp{Op: agentproto.FlowOpSet, Node: &build}), nil)
	if f := fitOf(t, w.s.Fits(), "build"); !f.By.Same(builder) || f.Why != "No tests in this project." {
		t.Fatalf("build after a second change: %+v", f)
	}
	// And one that is changed back is none.
	build.Work = dev().Nodes[3].Work
	w.must(you, nodes(w, "", agentproto.FlowOp{Op: agentproto.FlowOpSet, Node: &build}), nil)
	if got := fitsSaid(w.s.Fits()); got != "review:out accept:ways n1:added" {
		t.Fatalf("after changing Build back: %s", got)
	}
	if view := w.s.View(); fitsSaid(view.Fits) != fitsSaid(w.s.Fits()) {
		t.Fatalf("the view shows them: %s", fitsSaid(view.Fits))
	}
	w.checkReplay()
}

func TestANodeIsPutBackWithOnePress(t *testing.T) {
	w := fitted(t)
	restore := func(node string) {
		t.Helper()
		recs, err := Act(w.s, agentproto.FlowAct{Do: agentproto.FlowDoRestore, Node: node}, "")
		w.must(you, recs, err)
	}
	restore("review")
	if n, _ := w.s.Drawing().Node("review"); n.Off || fitsSaid(w.s.Fits()) != "build:changed accept:ways n1:added" {
		t.Fatalf("the review is back: off %v, %s", n.Off, fitsSaid(w.s.Fits()))
	}

	// What the user put back themselves, an agent does not leave out again.
	off := nodes(w, "Still no review needed.", agentproto.FlowOp{Op: agentproto.FlowOpOff, ID: "review"})[0]
	off.By = planner
	if err := w.s.allows(off); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), `"Review"`) {
		t.Fatalf("an agent left out what the user brought back: %v", err)
	}
	review, _ := w.s.Drawing().Node("review")
	review.Off = true
	for _, op := range []agentproto.FlowOp{{Op: agentproto.FlowOpRemove, ID: "review"}, {Op: agentproto.FlowOpSet, Node: &review}} {
		rec := nodes(w, "Still no review needed.", op)[0]
		rec.By = planner
		if err := w.s.allows(rec); !errors.Is(err, ErrRefused) {
			t.Fatalf("%s got past: %v", op.Op, err)
		}
	}
	// It may change it, and leave out what the user did not put in.
	review.Off, review.Work = false, "Judge the change. Change nothing."
	for _, op := range []agentproto.FlowOp{{Op: agentproto.FlowOpSet, Node: &review}, {Op: agentproto.FlowOpOff, ID: "look"}} {
		rec := nodes(w, "Fits this work.", op)[0]
		rec.By = planner
		if err := w.s.allows(rec); err != nil {
			t.Fatalf("%s was refused: %v", op.Op, err)
		}
	}
	// With the user's words it leaves the node out, and then the node is
	// no longer held.
	off.Said = &agentproto.IssueQuote{SessionID: "s-plan", Text: "leave the review out after all"}
	if err := w.s.allows(off); err != nil {
		t.Fatalf("with the user's words: %v", err)
	}
	held := w.s.Clone()
	off.Seq, off.AtMs = held.LastSeq()+1, 1
	if err := held.Apply(off); err != nil || held.held["review"] {
		t.Fatalf("after the user's words the review is held no more: %v, %v", err, held.held)
	}
	off.Said, off.Seq = nil, held.LastSeq()+1
	on := off
	on.Nodes = &agentproto.FlowNodes{Ops: []agentproto.FlowOp{{Op: agentproto.FlowOpOn, ID: "review"}}, Why: "Needed again."}
	if err := held.Apply(on); err != nil || held.held["review"] {
		t.Fatalf("an agent that switches a node on does not hold it: %v, %v", err, held.held)
	}

	// A node the user added is held the same way.
	tryIt := agent("", "Try it", "Try the change by hand.", agentproto.IssueStageTest)
	w.must(you, nodes(w, "", agentproto.FlowOp{Op: agentproto.FlowOpAdd, Node: &tryIt},
		unwire("join", agentproto.FlowExitOK, "accept"), wire("join", agentproto.FlowExitOK, "#1"), wire("#1", agentproto.FlowExitOK, "accept")), nil)
	gone := nodes(w, "Not needed.", agentproto.FlowOp{Op: agentproto.FlowOpRemove, ID: "n2"})[0]
	gone.By = builder
	if err := w.s.allows(gone); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), `"Try it"`) {
		t.Fatalf("an agent took out a node the user added: %v", err)
	}
	// The user takes it out again: one press, and the row is joined.
	restore("n2")
	if _, ok := w.s.Drawing().Node("n2"); ok || !strings.Contains(waysSaid(w.s.Drawing()), "join-ok>accept") {
		t.Fatalf("the user's node is out again: %s", waysSaid(w.s.Drawing()))
	}

	// The node that came goes, and what led to it leads on as before.
	restore("n1")
	if _, ok := w.s.Drawing().Node("n1"); ok || !strings.Contains(waysSaid(w.s.Drawing()), "accept-ok>merge") {
		t.Fatalf("the new node is out: %s", waysSaid(w.s.Drawing()))
	}
	if got := fitsSaid(w.s.Fits()); got != "build:changed accept:ways" {
		t.Fatalf("differences: %s", got)
	}
	restore("build")
	restore("accept")
	if got := w.s.Fits(); len(got) != 0 || waysSaid(w.s.Drawing()) != waysSaid(dev()) {
		t.Fatalf("everything is as the run began: %s\n%s", fitsSaid(got), waysSaid(w.s.Drawing()))
	}
	if n, _ := w.s.Drawing().Node("build"); n.Work != dev().Nodes[3].Work {
		t.Fatalf("Build is told what it was told: %q", n.Work)
	}
	if _, err := Act(w.s, agentproto.FlowAct{Do: agentproto.FlowDoRestore, Node: "review"}, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "as the run began with it") {
		t.Fatalf("nothing is left to put back: %v", err)
	}
	if _, err := Act(w.s, agentproto.FlowAct{Do: agentproto.FlowDoRestore, Node: "nobody"}, ""); !errors.Is(err, ErrRefused) {
		t.Fatalf("a node that never was: %v", err)
	}
	w.checkReplay()

	// A Join whose other way in is still out comes back joined to what led
	// to that way.
	w.must(planner, nodes(w, "Look only.", agentproto.FlowOp{Op: agentproto.FlowOpRemove, ID: "review"}, agentproto.FlowOp{Op: agentproto.FlowOpRemove, ID: "join"},
		wire("look", agentproto.FlowExitOK, "accept")), nil)
	restore("join")
	if got := waysSaid(w.s.Drawing()); !strings.Contains(got, "check-ok>join") || !strings.Contains(got, "look-ok>join") || strings.Contains(got, "look-ok>accept") {
		t.Fatalf("the Join is back with two ways in: %s", got)
	}
	restore("review")
	if got := w.s.Fits(); len(got) != 0 || waysSaid(w.s.Drawing()) != waysSaid(dev()) {
		t.Fatalf("and with the review all is as it began: %s\n%s", fitsSaid(got), waysSaid(w.s.Drawing()))
	}
}

// TestPuttingBackWhatWouldNotAddUpIsRefused takes out a judge and the node
// its way back leads through. That node alone has nothing that leads to it.
func TestPuttingBackWhatWouldNotAddUpIsRefused(t *testing.T) {
	var b draft
	b.node(startNode)
	b.node(agent("a", "Build", "Build it.", ""))
	b.node(review("b", "Review", "Judge it.", ""))
	b.node(agent("fix", "Fix", "Fix what the review found.", ""))
	b.node(endNode)
	b.chain("start", "a", "b", "end")
	b.wire("b", agentproto.FlowExitNo, "fix")
	b.wire("fix", agentproto.FlowExitOK, "b")
	w := newWorld(t, b.d, true)
	w.work = func(string, int) (string, *agentproto.FlowVerdict) { return "", nil }
	w.run(20)
	w.must(planner, nodes(w, "Nothing to review.", agentproto.FlowOp{Op: agentproto.FlowOpRemove, ID: "b"}, agentproto.FlowOp{Op: agentproto.FlowOpRemove, ID: "fix"},
		wire("a", agentproto.FlowExitOK, "end")), nil)
	if _, err := Act(w.s, agentproto.FlowAct{Do: agentproto.FlowDoRestore, Node: "fix"}, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), `does not add up: "Fix": No way leads here from Start.`) {
		t.Fatalf("Fix came back with nothing that leads to it: %v", err)
	}
	// With its judge first, both come back.
	for _, node := range []string{"b", "fix"} {
		recs, err := Act(w.s, agentproto.FlowAct{Do: agentproto.FlowDoRestore, Node: node}, "")
		w.must(you, recs, err)
	}
	if got := w.s.Fits(); len(got) != 0 || waysSaid(w.s.Drawing()) != waysSaid(b.d) {
		t.Fatalf("as it began: %s\n%s", fitsSaid(got), waysSaid(w.s.Drawing()))
	}
}

// row is Start, three nodes in a row with a way back, and End.
func row() agentproto.FlowDrawing {
	var b draft
	b.node(startNode)
	b.node(agent("a", "Build", "Build it.", ""))
	b.node(review("b", "Review", "Judge it.", ""))
	b.node(agent("c", "Ship", "Ship it.", ""))
	b.node(endNode)
	b.chain("start", "a", "b", "c", "end")
	b.wire("b", agentproto.FlowExitNo, "a")
	return b.d
}

func carryInto(t *testing.T, from, to, into agentproto.FlowDrawing, node string) agentproto.FlowDrawing {
	t.Helper()
	ops, err := Carry(from, to, into, node)
	if err != nil {
		t.Fatalf("carry %s: %v", node, err)
	}
	out, err := Edit(into, ops)
	if err != nil {
		t.Fatalf("carry %s: %v in %+v", node, err, ops)
	}
	return out
}

func TestWhatARunChangedGoesIntoItsWorkflow(t *testing.T) {
	began := row()
	tryIt := agent("", "Try it", "Try it by hand.", "")
	// The run put a node between Build and Review, took Ship out and led
	// the review to the end, and rewrote what Build is told.
	now := mustEdit(t, began,
		agentproto.FlowOp{Op: agentproto.FlowOpAdd, Node: &tryIt},
		unwire("a", agentproto.FlowExitOK, "b"), wire("a", agentproto.FlowExitOK, "#1"), wire("#1", agentproto.FlowExitOK, "b"), wire("#1", agentproto.FlowExitStuck, "a"),
		agentproto.FlowOp{Op: agentproto.FlowOpRemove, ID: "c"}, wire("b", agentproto.FlowExitOK, "end"),
	)
	build, _ := now.Node("a")
	build.Work = "Build it, with tests."
	now = mustEdit(t, now, agentproto.FlowOp{Op: agentproto.FlowOpSet, Node: &build})
	if got := fitsSaid(Fit(began, now)); got != "a:changed n1:added c:out(gone)" {
		t.Fatalf("differences: %s", got)
	}

	// The Workflow moved on meanwhile: Review is told something else, and
	// Build lies elsewhere on the canvas.
	into := began.Clone()
	into.Nodes[1].X, into.Nodes[1].Y = 120, 40
	into.Nodes[2].Work = "Judge it strictly."

	withNode := carryInto(t, began, now, into, "n1")
	// The wire the node took the place of is gone.
	if got := waysSaid(withNode); got != "a-ok>n1 b-no>a b-ok>c c-ok>end n1-ok>b n1-stuck>a start-ok>a" {
		t.Fatalf("with the new node: %s", got)
	}
	if ops, err := Carry(began, now, withNode, "n1"); err != nil || len(ops) != 0 {
		t.Fatalf("the Workflow has the node already, and nothing is carried twice: %+v, %v", ops, err)
	}
	if n, _ := withNode.Node("b"); n.Work != "Judge it strictly." {
		t.Fatalf("what the Workflow changed itself stays: %q", n.Work)
	}

	without := carryInto(t, began, now, withNode, "c")
	if _, ok := without.Node("c"); ok || !strings.Contains(waysSaid(without), "b-ok>end") {
		t.Fatalf("without Ship: %s", waysSaid(without))
	}
	all := carryInto(t, began, now, without, "a")
	if n, _ := all.Node("a"); n.Work != "Build it, with tests." || n.X != 120 || n.Y != 40 {
		t.Fatalf("Build takes what it is told and stays where it lies: %+v", n)
	}
	// Only what the Workflow changed itself still differs from the run.
	if got := fitsSaid(Fit(now, all)); got != "b:changed" {
		t.Fatalf("the Workflow against the run: %s", got)
	}
	if marks := all.Marks(); len(marks) != 0 {
		t.Fatalf("it adds up: %+v", marks)
	}

	// Another node has the ID of the run's new node in the Workflow by now:
	// the new one gets an ID of its own, and its wires follow it.
	lint := agent("n1", "Lint", "Lint it.", "")
	taken := mustEdit(t, began, agentproto.FlowOp{Op: agentproto.FlowOpAdd, Node: &lint},
		unwire("c", agentproto.FlowExitOK, "end"), wire("c", agentproto.FlowExitOK, "n1"), wire("n1", agentproto.FlowExitOK, "end"))
	other := carryInto(t, began, now, taken, "n1")
	if n, ok := other.Node("n1-2"); !ok || n.Name != "Try it" || !strings.Contains(waysSaid(other), "a-ok>n1-2") || !strings.Contains(waysSaid(other), "n1-2-ok>b") {
		t.Fatalf("beside a node of the same ID: %s", waysSaid(other))
	}
	if n, _ := other.Node("n1"); n.Name != "Lint" {
		t.Fatalf("the Workflow's own node was overwritten: %+v", n)
	}
	// It is known again by its kind and name.
	if ops, err := Carry(began, now, other, "n1"); err != nil || len(ops) != 0 {
		t.Fatalf("carried twice under another ID: %+v, %v", ops, err)
	}

	// A node the Workflow has no more cannot take a change.
	gone := mustEdit(t, began, agentproto.FlowOp{Op: agentproto.FlowOpRemove, ID: "a"}, wire("start", agentproto.FlowExitOK, "b"))
	if _, err := Carry(began, now, gone, "a"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "any more") {
		t.Fatalf("a change to a node that is gone: %v", err)
	}
	// One that went there too needs nothing.
	gone = mustEdit(t, began, agentproto.FlowOp{Op: agentproto.FlowOpRemove, ID: "c"}, wire("b", agentproto.FlowExitOK, "end"))
	if ops, err := Carry(began, now, gone, "c"); err != nil || len(ops) != 0 {
		t.Fatalf("taking out what is out: %+v, %v", ops, err)
	}

	// Left out and switched on are carried as that.
	off := mustEdit(t, began, agentproto.FlowOp{Op: agentproto.FlowOpOff, ID: "b"})
	if got := fitsSaid(Fit(began, off)); got != "b:out" {
		t.Fatalf("switched off: %s", got)
	}
	if ops, _ := Carry(began, off, into, "b"); len(ops) != 1 || ops[0].Op != agentproto.FlowOpOff {
		t.Fatalf("carrying a node that was left out: %+v", ops)
	}
	if got := fitsSaid(Fit(off, began)); got != "b:on" {
		t.Fatalf("switched on: %s", got)
	}
	if ops, _ := Carry(off, began, off, "b"); len(ops) != 1 || ops[0].Op != agentproto.FlowOpOn {
		t.Fatalf("carrying a node that was switched on: %+v", ops)
	}
	for how, want := range map[string]string{
		agentproto.FlowFitAdded: "From a run: added Try it.", agentproto.FlowFitOut: "From a run: left out Try it.", agentproto.FlowFitOn: "From a run: switched on Try it.",
		agentproto.FlowFitChanged: "From a run: changed Try it.", agentproto.FlowFitWays: "From a run: new ways from Try it.",
	} {
		if got := FitChanged(agentproto.FlowFit{Name: "Try it", How: how}); got != want {
			t.Fatalf("%s: %q", how, got)
		}
	}
}

// TestNodesInARowArePutBackOneAtATime takes two nodes that stand behind one
// another out of a row, and adds two behind one another, and puts each back
// alone, in both orders: the row stays joined at every step.
func TestNodesInARowArePutBackOneAtATime(t *testing.T) {
	began := row()
	adds := func(d agentproto.FlowDrawing) agentproto.FlowDrawing {
		one, two := agent("x", "Deploy", "Deploy it.", ""), agent("y", "Notify", "Tell the team.", "")
		return mustEdit(t, d, agentproto.FlowOp{Op: agentproto.FlowOpAdd, Node: &one}, agentproto.FlowOp{Op: agentproto.FlowOpAdd, Node: &two},
			unwire("c", agentproto.FlowExitOK, "end"), wire("c", agentproto.FlowExitOK, "x"), wire("x", agentproto.FlowExitOK, "y"), wire("y", agentproto.FlowExitOK, "end"))
	}
	removes := func(d agentproto.FlowDrawing) agentproto.FlowDrawing {
		return mustEdit(t, d, agentproto.FlowOp{Op: agentproto.FlowOpRemove, ID: "b"}, agentproto.FlowOp{Op: agentproto.FlowOpRemove, ID: "c"}, wire("a", agentproto.FlowExitOK, "end"))
	}
	for name, now := range map[string]agentproto.FlowDrawing{"added": adds(began), "removed": removes(began)} {
		fits := Fit(began, now)
		if len(fits) != 2 {
			t.Fatalf("%s: %s", name, fitsSaid(fits))
		}
		for _, order := range [][]int{{0, 1}, {1, 0}} {
			cur := now
			for _, i := range order {
				ops, err := Restore(cur, began, fits[i].Node)
				if err != nil {
					t.Fatalf("%s, %s first: %v", name, fits[order[0]].Node, err)
				}
				if cur, err = Edit(cur, ops); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if marks := cur.Marks(); len(marks) != 0 {
					t.Fatalf("%s: after putting %s back the row is broken: %s\n%s", name, fits[i].Node, marks[0].Text, waysSaid(cur))
				}
			}
			if got := Fit(began, cur); len(got) != 0 || waysSaid(cur) != waysSaid(began) {
				t.Fatalf("%s, %s first: %s\n%s", name, fits[order[0]].Node, fitsSaid(got), waysSaid(cur))
			}
		}
		// Into the Workflow, in both orders, the end is the run's drawing.
		for _, order := range [][]int{{0, 1}, {1, 0}} {
			into := began
			for _, i := range order {
				into = carryInto(t, began, now, into, fits[i].Node)
			}
			if got := Fit(now, into); len(got) != 0 || waysSaid(into) != waysSaid(now) {
				t.Fatalf("%s into the Workflow, %s first: %s\n%s", name, fits[order[0]].Node, fitsSaid(got), waysSaid(into))
			}
		}
	}
}

// TestDifferencesAreCarriedInAnyOrder changes Development in several ways
// that do not depend on one another, in a random choice and order. Carried
// into the Workflow one at a time, in any order, they make it the run's
// drawing; put back one at a time, in any order, they leave what it began as.
func TestDifferencesAreCarriedInAnyOrder(t *testing.T) {
	began := dev()
	// Look is left out in this Workflow, so that a run can switch it on.
	began = mustEdit(t, began, agentproto.FlowOp{Op: agentproto.FlowOpOff, ID: "look"})
	changes := []func(d agentproto.FlowDrawing) agentproto.FlowDrawing{
		func(d agentproto.FlowDrawing) agentproto.FlowDrawing {
			return mustEdit(t, d, agentproto.FlowOp{Op: agentproto.FlowOpOff, ID: "review"})
		},
		func(d agentproto.FlowDrawing) agentproto.FlowDrawing {
			return mustEdit(t, d, agentproto.FlowOp{Op: agentproto.FlowOpOn, ID: "look"})
		},
		func(d agentproto.FlowDrawing) agentproto.FlowDrawing {
			n := agent("deploy", "Deploy to test", "Deploy it.", "")
			return mustEdit(t, d, agentproto.FlowOp{Op: agentproto.FlowOpAdd, Node: &n},
				unwire("merge", agentproto.FlowExitOK, "end"), wire("merge", agentproto.FlowExitOK, "deploy"), wire("deploy", agentproto.FlowExitOK, "end"))
		},
		func(d agentproto.FlowDrawing) agentproto.FlowDrawing {
			n, _ := d.Node("build")
			n.Work = "Do the items, with a test for each."
			return mustEdit(t, d, agentproto.FlowOp{Op: agentproto.FlowOpSet, Node: &n})
		},
		func(d agentproto.FlowDrawing) agentproto.FlowDrawing {
			return mustEdit(t, d, wire("accept", agentproto.FlowExitNo, "plan", "The plan itself is wrong"))
		},
		func(d agentproto.FlowDrawing) agentproto.FlowDrawing {
			return mustEdit(t, d, agentproto.FlowOp{Op: agentproto.FlowOpRemove, ID: "agree"}, wire("plan", agentproto.FlowExitOK, "build"))
		},
		func(d agentproto.FlowDrawing) agentproto.FlowDrawing {
			n := agent("tidy", "Tidy", "Tidy up.", "")
			return mustEdit(t, d, agentproto.FlowOp{Op: agentproto.FlowOpAdd, Node: &n},
				unwire("build", agentproto.FlowExitOK, "check"), wire("build", agentproto.FlowExitOK, "tidy"), wire("tidy", agentproto.FlowExitOK, "check"))
		},
	}
	for seed := int64(1); seed <= 300; seed++ {
		rng := rand.New(rand.NewSource(seed))
		now := began
		var did []int
		for _, i := range rng.Perm(len(changes)) {
			if rng.Intn(3) > 0 {
				now = changes[i](now)
				did = append(did, i)
			}
		}
		fits := Fit(began, now)
		if len(fits) != len(did) {
			t.Fatalf("seed %d: %d changes %v show as %s", seed, len(did), did, fitsSaid(fits))
		}
		say := fmt.Sprintf("seed %d, changes %v", seed, did)

		into := began
		for _, i := range rng.Perm(len(fits)) {
			into = carryInto(t, began, now, into, fits[i].Node)
		}
		if got := Fit(now, into); len(got) != 0 || waysSaid(into) != waysSaid(now) {
			t.Fatalf("%s: the Workflow is not the run's drawing: %s\n%s\n%s", say, fitsSaid(got), waysSaid(into), waysSaid(now))
		}
		for _, f := range fits {
			if ops, err := Carry(began, now, into, f.Node); err != nil || len(ops) != 0 {
				t.Fatalf("%s: %s is carried twice: %+v, %v", say, f.Node, ops, err)
			}
		}

		cur := now
		for _, i := range rng.Perm(len(fits)) {
			ops, err := Restore(cur, began, fits[i].Node)
			if err != nil || len(ops) == 0 {
				t.Fatalf("%s: put %s back: %+v, %v", say, fits[i].Node, ops, err)
			}
			if cur, err = Edit(cur, ops); err != nil {
				t.Fatalf("%s: put %s back: %v", say, fits[i].Node, err)
			}
			if marks := cur.Marks(); len(marks) != 0 {
				t.Fatalf("%s: after putting %s back: %s", say, fits[i].Node, marks[0].Text)
			}
			if slices.ContainsFunc(Fit(began, cur), func(f agentproto.FlowFit) bool { return f.Node == fits[i].Node }) {
				t.Fatalf("%s: %s still differs after it was put back", say, fits[i].Node)
			}
		}
		if got := Fit(began, cur); len(got) != 0 || waysSaid(cur) != waysSaid(began) {
			t.Fatalf("%s: not what it began as: %s\n%s", say, fitsSaid(got), waysSaid(cur))
		}
	}
}

func TestARunsChangeIsTakenIntoItsWorkflow(t *testing.T) {
	b := newBench(t)
	small, _ := b.m.Template(BuiltInSmallFix, 0)
	small.Name = "Small fix of mine"
	own, err := b.m.SaveTemplate(small, "Made my own.")
	if err != nil {
		t.Fatal(err)
	}
	start := func(tpl agentproto.FlowTemplate, change string) agentproto.Flow {
		t.Helper()
		f, err := b.m.Start(change, you, nil, agentproto.FlowStart{
			Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Name: tpl.Name, Template: tpl.ID, Version: tpl.Version, Drawing: tpl.Drawing,
		})
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		return f
	}
	change := func(id string, by agentproto.IssueAuthor, said *agentproto.IssueQuote, why string, ops ...agentproto.FlowOp) (agentproto.Flow, error) {
		f, _, err := b.m.Do(id, "", by, func(s *State) ([]agentproto.FlowRecord, error) {
			return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordNodes, Said: said, Nodes: &agentproto.FlowNodes{Ops: NameOps(s.Drawing(), ops), Why: why}}}, nil
		})
		return f, err
	}
	f := start(own, "one")
	lint := agentproto.FlowNode{Kind: agentproto.FlowNodeAgent, Name: "Lint", Work: "Run the linter and fix what it finds."}
	f, err = change(f.ID, planner, nil, "This project has a linter.",
		agentproto.FlowOp{Op: agentproto.FlowOpAdd, Node: &lint},
		unwire("build", agentproto.FlowExitOK, "check"), wire("build", agentproto.FlowExitOK, "#1"), wire("#1", agentproto.FlowExitOK, "check"),
		agentproto.FlowOp{Op: agentproto.FlowOpOff, ID: "accept"})
	if err != nil {
		t.Fatal(err)
	}
	if got := fitsSaid(f.Fits); got != "accept:out n1:added" || f.Fits[0].Kept || f.Fits[1].Kept {
		t.Fatalf("differences: %s, %+v", got, f.Fits)
	}

	if _, err := b.m.Take(f.ID, "build"); !errors.Is(err, ErrRefused) {
		t.Fatalf("a node the run did not change: %v", err)
	}
	tpl, err := b.m.Take(f.ID, "n1")
	if err != nil || tpl.ID != own.ID || tpl.Version != 2 || tpl.Changed != "From a run: added Lint." {
		t.Fatalf("taken: %+v, %v", tpl, err)
	}
	if n, ok := tpl.Drawing.Node("n1"); !ok || n.Name != "Lint" || !strings.Contains(waysSaid(tpl.Drawing), "build-ok>n1") || strings.Contains(waysSaid(tpl.Drawing), "build-ok>check") {
		t.Fatalf("the Workflow has the node between Build and Check: %s", waysSaid(tpl.Drawing))
	}
	if n, _ := tpl.Drawing.Node("accept"); n.Off {
		t.Fatal("what was not taken is not in the Workflow")
	}
	// The run says the Workflow has it now, and the other difference not.
	f, _ = b.m.Flow(f.ID)
	if !fitOf(t, f.Fits, "n1").Kept || fitOf(t, f.Fits, "accept").Kept {
		t.Fatalf("kept: %+v", f.Fits)
	}
	if _, err := b.m.Take(f.ID, "n1"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "already") {
		t.Fatalf("taken twice: %v", err)
	}
	// So does a run that began before and added the like of it.
	b.open()
	if f, _ = b.m.Flow(f.ID); !fitOf(t, f.Fits, "n1").Kept {
		t.Fatalf("after a restart: %+v", f.Fits)
	}
	// The next run begins with it and differs in nothing.
	newest, _ := b.m.Template(own.ID, 0)
	if next := start(newest, "two"); len(next.Fits) != 0 {
		t.Fatalf("a run of the new version: %s", fitsSaid(next.Fits))
	}

	// The user puts "You accept" back; an agent cannot leave it out again
	// without their words, and can with them.
	back, _, err := b.m.Do(f.ID, "", you, func(s *State) ([]agentproto.FlowRecord, error) {
		return Act(s, agentproto.FlowAct{Do: agentproto.FlowDoRestore, Node: "accept"}, "")
	})
	if err != nil || fitsSaid(back.Fits) != "n1:added" {
		t.Fatalf("put back: %s, %v", fitsSaid(back.Fits), err)
	}
	if _, err := change(f.ID, planner, nil, "Not needed.", agentproto.FlowOp{Op: agentproto.FlowOpOff, ID: "accept"}); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "You accept") {
		t.Fatalf("an agent left out what the user put back: %v", err)
	}
	b.open()
	if _, err := change(f.ID, planner, nil, "Not needed.", agentproto.FlowOp{Op: agentproto.FlowOpOff, ID: "accept"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("after a restart it is held no more: %v", err)
	}
	said := &agentproto.IssueQuote{SessionID: "s-plan", Text: "skip my acceptance this time"}
	if got, err := change(f.ID, planner, said, "The user said so.", agentproto.FlowOp{Op: agentproto.FlowOpOff, ID: "accept"}); err != nil || fitsSaid(got.Fits) != "accept:out n1:added" {
		t.Fatalf("with the user's words: %v", err)
	}

	// A run of a Workflow that comes with Kong, and one whose Workflow was
	// deleted, say what to do instead.
	kongs := b.start("three")
	if _, err := change(kongs.ID, planner, nil, "No acceptance.", agentproto.FlowOp{Op: agentproto.FlowOpOff, ID: "accept"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.m.Take(kongs.ID, "accept"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "comes with Kong") {
		t.Fatalf("into a Workflow of Kong: %v", err)
	}
	if err := b.m.DeleteTemplate(own.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.m.Take(f.ID, "accept"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "not there any more") {
		t.Fatalf("into a deleted Workflow: %v", err)
	}
	if f, _ = b.m.Flow(f.ID); fitOf(t, f.Fits, "n1").Kept {
		t.Fatal("a deleted Workflow keeps nothing")
	}
}
