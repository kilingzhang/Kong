package workflows

import (
	"encoding/json"

	"kong/internal/agentproto"
	"kong/locales"
)

// diffWords say in a few words how a Workflow differs from the one it was made
// from: which node was changed, or how many places. Where the nodes stand is
// no difference. "" for none.
func diffWords(tx locales.Messages, was, is agentproto.FlowTemplate) string {
	old := map[string]agentproto.FlowNode{}
	for _, n := range was.Drawing.Nodes {
		old[n.ID] = n
	}
	n, word := 0, ""
	say := func(s string) {
		if n++; n == 1 {
			word = s
		}
	}
	moved := false
	for _, now := range is.Drawing.Nodes {
		before, there := old[now.ID]
		delete(old, now.ID)
		name := Say(tx, now.Name)
		switch {
		case !there:
			moved = true
			say(tx.FlowDiffAdded(name))
		case sameNode(before, now):
		default:
			off := now.Off
			if before.Off = off; !sameNode(before, now) {
				say(tx.FlowDiffChanged(name))
			} else if off {
				say(tx.FlowDiffOff(name))
			} else {
				say(tx.FlowDiffOn(name))
			}
		}
	}
	for _, gone := range was.Drawing.Nodes {
		if _, left := old[gone.ID]; left {
			moved = true
			say(tx.FlowDiffRemoved(Say(tx, gone.Name)))
		}
	}
	// A node that came or went took wires with it.
	if !moved && !same(was.Drawing.Wires, is.Drawing.Wires) {
		say(tx.FlowDiffWires())
	}
	if n == 0 && (was.Name != is.Name || was.About != is.About) {
		say(tx.FlowDiffName())
	}
	if n > 1 {
		return tx.FlowDiffMany(n)
	}
	return word
}

func sameNode(x, y agentproto.FlowNode) bool {
	x.X, x.Y, y.X, y.Y = 0, 0, 0, 0
	return same(x, y)
}

// same compares what two things are kept as.
func same(x, y any) bool {
	a, _ := json.Marshal(x)
	b, _ := json.Marshal(y)
	return string(a) == string(b)
}
