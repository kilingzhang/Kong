package agentproto

import (
	"slices"
	"strings"
	"testing"
)

// drawn is a drawing of nodes named by their kinds and of wires as "a>b", with
// "a!b" for the way back out of "no".
func drawn(nodes []FlowNode, wires string) FlowDrawing {
	d := FlowDrawing{Nodes: nodes}
	for _, w := range strings.Fields(wires) {
		if from, to, ok := strings.Cut(w, ">"); ok {
			d.Wires = append(d.Wires, FlowWire{ID: w, From: from, Exit: FlowExitOK, To: to})
		} else if from, to, ok := strings.Cut(w, "!"); ok {
			d.Wires = append(d.Wires, FlowWire{ID: w, From: from, Exit: FlowExitNo, To: to})
		}
	}
	return d
}

func TestWhichNodesChangeFilesSideBySide(t *testing.T) {
	agent := func(id string) FlowNode { return FlowNode{ID: id, Kind: FlowNodeAgent} }
	kind := func(id, kind string) FlowNode { return FlowNode{ID: id, Kind: kind} }
	script := func(id string, g FlowGrants) FlowNode {
		return FlowNode{ID: id, Kind: FlowNodeScript, Script: &FlowScript{Grants: g}}
	}
	off := agent("b")
	off.Off = true
	ends := []FlowNode{kind("start", FlowNodeStart), agent("a"), kind("join", FlowNodeJoin), agent("z"), kind("end", FlowNodeEnd)}
	const parts = "start>a a>b a>c b>join c>join join>z z>end"
	branch := func(d FlowDrawing) FlowDrawing {
		for i := range d.Wires {
			if d.Wires[i].From == "a" {
				d.Wires[i].Exit = d.Wires[i].To // a way for each
			}
		}
		return d
	}
	if g := branch(drawn(append([]FlowNode{agent("b"), agent("c")}, kind("start", FlowNodeStart), kind("a", FlowNodeBranch), kind("end", FlowNodeEnd)), "start>a a>b a>c b>end c>end")).Graph(); g.Beside("b") || g.Beside("c") {
		t.Error("a Branch takes one of its ways")
	}
	for _, tc := range []struct {
		name  string
		more  []FlowNode
		wires string
		want  string
	}{
		{"one after the other", []FlowNode{agent("b"), agent("c")}, "start>a a>b b>c c>z z>end", ""},
		{"two writers", []FlowNode{agent("b"), agent("c")}, parts, "b c"},
		{"a judge changes nothing", []FlowNode{agent("b"), kind("c", FlowNodeReview)}, parts, "c"},
		{"one is switched off", []FlowNode{off, agent("c")}, parts, "b"},
		{"a script that only reads", []FlowNode{agent("b"), script("c", FlowGrants{Tell: true})}, parts, "c"},
		{"a script that writes", []FlowNode{agent("b"), script("c", FlowGrants{Files: true})}, parts, "b c"},
		{"a script that runs commands", []FlowNode{agent("b"), script("c", FlowGrants{Commands: []string{"make"}})}, parts, "b c"},
		{"one that has runs inside", []FlowNode{agent("b"), kind("c", FlowNodeEach)}, parts, "b c"},
		{"a whole way beside another", []FlowNode{agent("b"), agent("c"), agent("d"), kind("e", FlowNodeCheck)}, "start>a a>b a>c c>d d>e b>join e>join join>z z>end", "b c d e"},
		{"a way back is no second way", []FlowNode{agent("b"), kind("c", FlowNodeCheck)}, "start>a a>b b>c c>z c!b z>end", ""},
		{"ways to choose from", []FlowNode{kind("b", FlowNodeCheck), agent("c"), agent("d")}, "start>a a>b b>z b!c b!d c>z d>z z>end", ""},
		{"another exit is no second way", []FlowNode{kind("b", FlowNodeCheck), agent("c"), agent("d")}, "start>a a>b b>c b!d c>z d>z z>end", ""},
		{"ways that meet without a Join", []FlowNode{agent("b"), agent("c")}, "start>a a>b a>c b>z c>z z>end", "b c"},
	} {
		g := drawn(append(slices.Clone(ends), tc.more...), tc.wires).Graph()
		var got []string
		for _, id := range []string{"start", "a", "b", "c", "d", "e", "join", "z", "end"} {
			if _, ok := g.Node(id); ok && g.Beside(id) {
				got = append(got, id)
			}
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%s: beside a writer are %v, want %s", tc.name, got, tc.want)
		}
	}
}
