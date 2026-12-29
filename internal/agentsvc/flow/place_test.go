//go:build !ios && !android

package flow

import (
	"testing"

	"kong/internal/agentproto"
)

// TestAChangeFindsRoomForItsNodes: on a canvas whose nodes have places, a node
// that comes without one stands behind what leads to it and covers nothing, and
// one that is changed stays where it is (docs/specs/workflows.md 4.6).
func TestAChangeFindsRoomForItsNodes(t *testing.T) {
	node := func(id, kind string, x, y float64) agentproto.FlowNode {
		return agentproto.FlowNode{ID: id, Kind: kind, Name: id, X: x, Y: y}
	}
	wire := func(from, to string) agentproto.FlowWire {
		return agentproto.FlowWire{ID: from + "-" + to, From: from, Exit: agentproto.FlowExitOK, To: to}
	}
	was := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{node("start", agentproto.FlowNodeStart, 0, 24), node("build", agentproto.FlowNodeAgent, 100, 0), node("look", agentproto.FlowNodeReview, 376, 0), node("join", agentproto.FlowNodeJoin, 652, 24), node("end", agentproto.FlowNodeEnd, 800, 24)},
		Wires: []agentproto.FlowWire{wire("start", "build"), wire("build", "look"), wire("look", "join"), wire("join", "end")},
	}
	add := func(id, kind string) agentproto.FlowOp {
		n := node(id, kind, 0, 0)
		return agentproto.FlowOp{Op: agentproto.FlowOpAdd, Node: &n}
	}
	join := func(from, to string) agentproto.FlowOp {
		w := wire(from, to)
		return agentproto.FlowOp{Op: agentproto.FlowOpWire, Wire: &w}
	}
	changed := node("look", agentproto.FlowNodeReview, 0, 0)
	changed.Work = "Look closer."
	got, err := Edit(was, []agentproto.FlowOp{
		// Beside the review, between two nodes that have the room.
		add("safe", agentproto.FlowNodeReview), join("build", "safe"), join("safe", "join"),
		// Between two that stand next to each other: what is behind moves on.
		add("ask", agentproto.FlowNodeAsk), {Op: agentproto.FlowOpUnwire, ID: "join-end"}, join("join", "ask"), join("ask", "end"),
		{Op: agentproto.FlowOpSet, Node: &changed},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]float64{
		"start": {0, 24}, "build": {100, 0}, "look": {376, 0}, "safe": {376, 112}, "join": {652, 24}, "ask": {928, 0}, "end": {1204, 24},
	}
	for _, n := range got.Nodes {
		if at := [2]float64{n.X, n.Y}; at != want[n.ID] {
			t.Errorf("%s stands at %v, want %v", n.ID, at, want[n.ID])
		}
	}
	// Without places the canvas lays everything out, the new node too.
	bare := was.Clone()
	for i := range bare.Nodes {
		bare.Nodes[i].X, bare.Nodes[i].Y = 0, 0
	}
	if got, err = Edit(bare, []agentproto.FlowOp{add("safe", agentproto.FlowNodeReview), join("build", "safe")}); err != nil || got.HasPlaces() {
		t.Fatalf("a drawing without places got some: %+v, %v", got.Nodes, err)
	}
}

// TestALooseNodeComesToItsPlace: a node that stood by itself, wherever there was
// room, goes between the two that a change puts it between. One whose ways run
// forward from where it stands is left there.
func TestALooseNodeComesToItsPlace(t *testing.T) {
	node := func(id, kind string, x, y float64) agentproto.FlowNode {
		return agentproto.FlowNode{ID: id, Kind: kind, Name: id, X: x, Y: y}
	}
	wire := func(from, to string) *agentproto.FlowWire {
		return &agentproto.FlowWire{ID: from + "-" + to, From: from, Exit: agentproto.FlowExitOK, To: to}
	}
	was := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{node("start", agentproto.FlowNodeStart, 0, 24), node("merge", agentproto.FlowNodeAgent, 100, 0), node("post", agentproto.FlowNodeScript, 376, 0), node("end", agentproto.FlowNodeEnd, 652, 24),
			node("which", agentproto.FlowNodeBranch, 500, 150)},
		Wires: []agentproto.FlowWire{*wire("start", "merge"), *wire("merge", "post"), *wire("post", "end")},
	}
	for name, one := range map[string]struct {
		ops  []agentproto.FlowOp
		want map[string][2]float64
	}{
		"between two that stand before it": {
			ops:  []agentproto.FlowOp{{Op: agentproto.FlowOpUnwire, ID: "merge-post"}, {Op: agentproto.FlowOpWire, Wire: wire("merge", "which")}, {Op: agentproto.FlowOpWire, Wire: wire("which", "post")}},
			want: map[string][2]float64{"merge": {100, 0}, "which": {376, 0}, "post": {652, 0}, "end": {928, 24}},
		},
		"on the way as it stands": {
			ops:  []agentproto.FlowOp{{Op: agentproto.FlowOpWire, Wire: wire("merge", "which")}, {Op: agentproto.FlowOpWire, Wire: wire("which", "end")}},
			want: map[string][2]float64{"merge": {100, 0}, "which": {500, 150}, "post": {376, 0}, "end": {652, 24}},
		},
	} {
		got, err := Edit(was, one.ops)
		if err != nil {
			t.Fatal(err)
		}
		for id, want := range one.want {
			if n, _ := got.Node(id); n.X != want[0] || n.Y != want[1] {
				t.Errorf("%s: %s stands at %v, %v, want %v", name, id, n.X, n.Y, want)
			}
		}
	}
}
