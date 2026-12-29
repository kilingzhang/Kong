package workflows

import (
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// TestARunSaysWhatItsAgentIsDoing: wherever a run shows, the node that works
// says what its agent says it is doing, and only while it works.
func TestARunSaysWhatItsAgentIsDoing(t *testing.T) {
	const does = "正在改手机上的行距"
	sc := play("build")
	a := newFakeApp()
	a.inChat("run-1", flow.BuiltInDevelopment, sc)
	a.doing = map[string]string{"s-build": does, "s-plan": "正在读代码"}
	s := overBox(t, a, 760)
	s.has(tx.FlowWordBuild() + " · " + does)
	s.shot("doing-line")
	s.press(tx.FlowTitle() + " " + tx.FlowWordDevelopment())
	s.settle()
	s.has(does)
	s.hasNot("正在读代码")
	s.shot("doing-line-open")

	p := showPhone(t, a)
	p.press(tx.FlowListRuns())
	p.press(chatOwner.Title)
	p.has(does)
	p.hasNot("正在读代码")
	p.shot("doing-phone")

	sc.busy["build"] = false
	a.moved("run-1")
	s.settle()
	s.hasNot(does, tx.FlowWordBuild()+" · "+does)
}

// TestANodeAddedToARunLeavesRoomForNames: a reader the run adds while it works
// says that it is new and keeps its name, and the place where the ways meet
// grows by the dot of the new way.
func TestANodeAddedToARunLeavesRoomForNames(t *testing.T) {
	a := newFakeApp()
	a.development("run-1", wanted, play("review", "look"))
	s := showPage(t, a, 1280, 800)
	was := s.ctl.board.node("join").w

	d := s.ctl.board.drawing.Clone()
	review, _ := d.Node("review")
	extra := review
	extra.ID, extra.Name, extra.X, extra.Y = "extra", "Read the merge", 0, 0
	d.Nodes = append(d.Nodes, extra)
	d.Wires = append(d.Wires,
		agentproto.FlowWire{ID: "x1", From: "check", Exit: agentproto.FlowExitOK, To: "extra"},
		agentproto.FlowWire{ID: "x2", From: "extra", Exit: agentproto.FlowExitOK, To: "join"})
	s.ctl.board.run.Fits = []agentproto.FlowFit{{Node: "review", How: agentproto.FlowFitAdded, Why: "Read `main` too", AtMs: s.ctl.now().UnixMilli(), By: agentproto.IssueAuthor{Kind: agentproto.IssueBySession}}}
	s.ctl.board.load(d, tx)
	s.Frame()
	s.has("Read main too")
	s.shot("node-added")
	if got := s.ctl.board.node("join").w; got != was+11 {
		t.Fatalf("with one more way in, the place where they meet went from %v to %v wide", was, got)
	}
}

// TestAChangedRunOpensWhereItWorks: opened from the list, a run shows the node
// that works, also where an agent changed a node far from it. A change that
// comes while the user watches is brought into sight.
func TestAChangedRunOpensWhereItWorks(t *testing.T) {
	a := newFakeApp()
	a.development("run-1", wanted, play("build"))
	h := a.homes[devRemote]
	change := func() {
		h.must("run-1", byAgent, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{Why: "Someone else looks too", Ops: looksForHoles(h.runs["run-1"].Drawing())}}}, nil)
		a.moved("run-1")
	}
	sees := func(s *screen) (works, changed bool) {
		b := s.ctl.board
		for _, n := range b.nodes {
			if b.news.how(n.ID) == agentproto.FlowFitAdded {
				changed = b.inView(n)
			}
		}
		return b.inView(b.node("build")), changed
	}
	watching := showPage(t, a, 1000, 700)
	change()
	watching.settle()
	if _, changed := sees(watching); !changed {
		t.Fatal("a change that came while the user watched is out of sight")
	}
	opened := showPage(t, a, 1000, 700)
	if works, changed := sees(opened); !works || changed {
		t.Fatalf("a changed run opens with the working node in sight: %v, the changed one: %v", works, changed)
	}
	opened.shot("changed-opens-at-work")
}

// TestTheWordOnAWayForwardShowsWhole: in every Workflow that comes with Kong
// the answer a way stands for fits between the two nodes it joins.
func TestTheWordOnAWayForwardShowsWhole(t *testing.T) {
	s := showPage(t, newFakeApp(), 1280, 800)
	words := 0
	for _, w := range flow.BuiltIn() {
		s.ctl.ShowWorkflow(devRemote, w.ID)
		s.settle()
		b := s.ctl.board
		for _, w := range b.wires {
			if w.back || w.label == "" {
				continue
			}
			words++
			from, to := b.node(w.From), b.node(w.To)
			if gap := to.x - from.x - from.w; w.wide == 0 || gap < w.wide {
				t.Errorf("%s: %q is %v wide and has %v between %s and %s", b.key.template, w.label, w.wide, gap, w.From, w.To)
			}
		}
	}
	if words == 0 {
		t.Fatal("no way forward of any Workflow has a word")
	}
	s.ctl.ShowWorkflow(devRemote, flow.BuiltInCodeReview)
	s.settle()
	s.ctl.board.goTo(s.ctl.board.node("decide"))
	s.settle()
	s.shot("wire-words")
}
