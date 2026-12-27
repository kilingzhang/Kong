package agentproto

import (
	"slices"
	"testing"
)

// line draws start -> a -> check -> end, with the check's "no" back to a.
func line() FlowDrawing {
	return FlowDrawing{
		Nodes: []FlowNode{
			{ID: "start", Kind: FlowNodeStart},
			{ID: "a", Kind: FlowNodeAgent, Name: "Build", Work: "Build it."},
			{ID: "check", Kind: FlowNodeCheck, Name: "Check", Holds: []FlowCondition{{Kind: FlowFactCommand, Command: "true"}}},
			{ID: "end", Kind: FlowNodeEnd},
		},
		Wires: []FlowWire{
			{ID: "w1", From: "start", Exit: FlowExitOK, To: "a"},
			{ID: "w2", From: "a", Exit: FlowExitOK, To: "check"},
			{ID: "w3", From: "check", Exit: FlowExitOK, To: "end"},
			{ID: "w4", From: "check", Exit: FlowExitNo, To: "a"},
		},
	}
}

func codes(d FlowDrawing) []string {
	var out []string
	for _, m := range d.Marks() {
		out = append(out, m.Code+"@"+m.Node)
	}
	slices.Sort(out)
	return out
}

func TestFlowGraphSortsTheWiresOut(t *testing.T) {
	g := line().Graph()
	if g.Start() != "start" || !g.Back("w4") || g.Back("w2") {
		t.Fatalf("start %q, w4 back %v, w2 back %v", g.Start(), g.Back("w4"), g.Back("w2"))
	}
	if ahead := g.Ahead("a"); len(ahead) != 2 || !ahead["check"] || !ahead["end"] {
		t.Fatalf("ahead of a: %v", ahead)
	}
	if behind := g.Behind("check"); len(behind) != 2 || !behind["a"] || !behind["start"] {
		t.Fatalf("behind check: %v", behind)
	}
	if got := g.NearestWorker("check"); got != "a" {
		t.Fatalf("nearest worker %q", got)
	}
	if exits := FlowExitsOf(FlowNode{Kind: FlowNodeAgent}); !slices.Equal(exits, []string{FlowExitOK, FlowExitStuck}) {
		t.Fatalf("exits of an agent: %v", exits)
	}
	if exits := FlowExitsOf(FlowNode{Kind: FlowNodeAsk, Exits: []FlowExit{{ID: "a"}, {ID: "b"}, {ID: "a"}}}); !slices.Equal(exits, []string{"a", "b"}) {
		t.Fatalf("exits of an ask with answers: %v", exits)
	}
}

func TestFlowMarksSayWhatDoesNotAddUp(t *testing.T) {
	if got := codes(line()); len(got) != 0 {
		t.Fatalf("a sound drawing has marks: %v", got)
	}
	change := func(f func(*FlowDrawing)) []string {
		d := line().Clone()
		f(&d)
		return codes(d)
	}
	cases := []struct {
		name string
		edit func(*FlowDrawing)
		want []string
	}{
		{"no start", func(d *FlowDrawing) { d.Nodes = d.Nodes[1:]; d.Wires = d.Wires[1:] }, []string{"no_start@"}},
		{"a node nothing leads to", func(d *FlowDrawing) {
			d.Nodes = append(d.Nodes, FlowNode{ID: "x", Kind: FlowNodeAgent, Name: "X", Work: "x"})
		}, []string{"unreached@x"}},
		{"a loop nobody judges", func(d *FlowDrawing) {
			d.Nodes = append(d.Nodes, FlowNode{ID: "b", Kind: FlowNodeAgent, Name: "B", Work: "b"})
			d.Wires = []FlowWire{
				{ID: "w1", From: "start", Exit: FlowExitOK, To: "a"},
				{ID: "w2", From: "a", Exit: FlowExitOK, To: "b"},
				{ID: "w3", From: "b", Exit: FlowExitOK, To: "a"},
			}
			d.Nodes = slices.DeleteFunc(d.Nodes, func(n FlowNode) bool { return n.ID == "check" || n.ID == "end" })
		}, []string{"loop_no_judge@b"}},
		{"a join with one way in", func(d *FlowDrawing) {
			d.Nodes = append(d.Nodes, FlowNode{ID: "j", Kind: FlowNodeJoin})
			d.Wires[2].To = "j"
			d.Wires = append(d.Wires, FlowWire{ID: "w5", From: "j", Exit: FlowExitOK, To: "end"})
		}, []string{"join_one_way@j"}},
		{"an exit the node does not have", func(d *FlowDrawing) { d.Wires[0].Exit = FlowExitNo }, []string{"wire@start"}},
		{"a wire into start", func(d *FlowDrawing) {
			d.Wires = append(d.Wires, FlowWire{ID: "w5", From: "a", Exit: FlowExitStuck, To: "start"})
		}, []string{"wire@a"}},
		{"a check with nothing to judge by", func(d *FlowDrawing) { d.Nodes[2].Holds = nil }, []string{"no_condition@check"}},
		{"an agent without words", func(d *FlowDrawing) { d.Nodes[1].Work = " " }, []string{"no_work@a"}},
		{"a node without a name", func(d *FlowDrawing) { d.Nodes[1].Name = "" }, []string{"no_name@a"}},
		{"two ways back without a reason", func(d *FlowDrawing) {
			d.Nodes = append(d.Nodes, FlowNode{ID: "p", Kind: FlowNodeAgent, Name: "Plan", Work: "p"})
			d.Wires[0].To = "p"
			d.Wires = append(d.Wires, FlowWire{ID: "w5", From: "p", Exit: FlowExitOK, To: "a"}, FlowWire{ID: "w6", From: "check", Exit: FlowExitNo, To: "p"})
		}, []string{"ways@check"}},
		{"ways side by side that meet without a join", func(d *FlowDrawing) {
			d.Nodes = append(d.Nodes, FlowNode{ID: "b", Kind: FlowNodeAgent, Name: "B", Work: "b"})
			d.Wires = append(d.Wires, FlowWire{ID: "w5", From: "start", Exit: FlowExitOK, To: "b"}, FlowWire{ID: "w6", From: "b", Exit: FlowExitOK, To: "check"})
		}, []string{"meet@check"}},
		{"a session that goes on from a node that is gone", func(d *FlowDrawing) {
			d.Nodes[1].Who = &FlowWorker{Same: "ghost"}
		}, []string{"same@a"}},
		{"a branch without a rule or ways", func(d *FlowDrawing) {
			d.Nodes[2] = FlowNode{ID: "check", Kind: FlowNodeBranch, Name: "Which"}
			d.Wires = d.Wires[:2]
			d.Nodes = d.Nodes[:3]
		}, []string{"no_exits@check", "no_rule@check"}},
	}
	for _, c := range cases {
		if got := change(c.edit); !slices.Equal(got, c.want) {
			t.Errorf("%s: marks %v, want %v", c.name, got, c.want)
		}
	}
	// Two ways back are fine when all but one say what they are for.
	d := line().Clone()
	d.Nodes = append(d.Nodes, FlowNode{ID: "p", Kind: FlowNodeAgent, Name: "Plan", Work: "p"})
	d.Wires[0].To = "p"
	d.Wires = append(d.Wires, FlowWire{ID: "w5", From: "p", Exit: FlowExitOK, To: "a"}, FlowWire{ID: "w6", From: "check", Exit: FlowExitNo, To: "p", Why: "The plan is wrong"})
	if got := codes(d); len(got) != 0 {
		t.Fatalf("two ways back with a reason: %v", got)
	}
}
