//go:build !ios && !android

package flow

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// A run in a list says with a letter each how far its nodes are, in the order
// of the work: only the nodes in which something is done count, and one that is
// switched off does not.
func TestARunInAListSaysHowFarItIs(t *testing.T) {
	d := dev()
	g := d.Graph()
	var order []string
	for _, n := range g.Steps() {
		order = append(order, n.ID)
	}
	if got := strings.Join(order, " "); got != "plan agree build check review look accept merge" {
		t.Fatalf("the steps of Development are %s", got)
	}

	steps := func(w *world) string { return w.s.Summary().Steps }
	w := newWorld(t, d, true)
	w.answer = func(node string, round int, _ bool) string {
		if node == "agree" && round == 1 || node == "accept" {
			return ""
		}
		return agentproto.FlowExitOK
	}
	if !w.run(200) {
		t.Fatalf("the run did not come to rest")
	}
	if got := steps(w); got != "dw......" {
		t.Fatalf("while it asks whether the plan is right the steps are %q", got)
	}
	v := w.s.NodeState("agree")
	recs, err := w.s.Answer(v.Visit, agentproto.FlowExitOK, "", nil, nil)
	w.must(you, recs, err)
	if !w.run(200) {
		t.Fatalf("the run did not come to rest")
	}
	if got := steps(w); got != "ddddddw." {
		t.Fatalf("while it asks for the result the steps are %q", got)
	}

	// Without the node that looks there is one step less.
	d = d.Clone()
	for i := range d.Nodes {
		if d.Nodes[i].ID == "look" {
			d.Nodes[i].Off = true
		}
	}
	if got := steps(newWorld(t, d, true)); got != strings.Repeat(".", 7) {
		t.Fatalf("with a node switched off the steps are %q", got)
	}
}
