//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// Drawings in the flow tool (docs/specs/workflows.md 9). An agent has never
// seen one, so it is told how they are written, what it writes is read to the
// letter, and a drawing that does not add up is handed back with what is wrong.

// flowDrawingGuide is how a drawing is written. The agent of a chat that makes
// a new Workflow gets it with the user's words, and action guide begins with it.
const flowDrawingGuide = flowDrawingHow + `

A CHANGE to a drawing that is there goes into ops, one after another: {op: "add", node}, {op: "set", node: {id, and the fields that change}}, where what you leave out stays, null takes a field away, and a list such as holds comes whole, {op: "remove", id}, {op: "off", id} leaves a node out and {op: "on", id} brings it back, {op: "wire", wire: {from, exit, to}}, and {op: "unwire", id} with the id of a wire. To put a node between two others, unwire what joins them, add the node, and wire it on both sides, with a way back when it judges or asks:
[{"op": "unwire", "id": "w3"}, {"op": "add", "node": {"id": "look", "kind": "ask", "name": "You look", "work": "Is this the right way?"}}, {"op": "wire", "wire": {"from": "build", "exit": "ok", "to": "look"}}, {"op": "wire", "wire": {"from": "look", "exit": "ok", "to": "check"}}, {"op": "wire", "wire": {"from": "look", "exit": "no", "to": "build"}}]`

// flowDrawingHow is that without how one is changed. The model that changes a
// drawing at the user's word (flow_draw.go) is told that in its own way.
const flowDrawingHow = `A DRAWING is {nodes: [...], wires: [...]}.

A NODE is {id, kind, name, work, who, holds, needed, reaches, exits, rule, script}, with only what it needs. id is a short word that the wires use. name is what the person reads on the canvas: two or three words. Kinds:
- start and end: where it begins, once, and where it is over.
- agent: an agent does the piece of work that work tells it, in a session. Its folder, the findings, and what earlier nodes said come with it by themselves. It judges nothing: its ways are ok and stuck, and a check or a review behind it says whether the work holds.
- check: Kong judges facts itself, at no cost: holds, such as [{kind: "command", command: "make test", words: "The tests pass"}]. Only name commands this project has, as you find them in it.
- review: another session judges what was done and changes nothing. work says what it judges. It can run things too, such as the tests of a project that has no one command for them.
- ask: the person decides. work is the question they read. It has the ways ok and no, or its own in exits [{id, name}].
- wait: goes on once holds are true, such as a time or something that happens.
- branch: rule, such as {kind: "rule", words: "More than three files changed", rule: "files.length > 3"}, picks one of its exits. A node that judges has ways of its own and needs no branch behind it.
- join: ways that ran side by side meet again.
- each: rule gives a list, and the nodes in body {nodes, wires} are done once for each entry.
- script: code, for what the kinds above cannot do.
reaches: true belongs on a node whose work reaches others or cannot be undone, such as a merge, a message, or a payment. Kong asks the person before it, and an ask node right before it settles both at once: work they are to see goes before that ask node, not behind it. who {same: id} goes on in the session of an earlier node, and who {agent, model, effort, computer} names another agent.

A WIRE is {from, exit, to} with the ids of two nodes. exit is ok (it is done, it holds, the person agrees), no (it does not hold, or the person wants a change), stuck (the agent of the node says it cannot be done this way), or one the node names in exits. What fails goes back by a wire from no to an earlier node, and the findings go with it. Two wires from one exit run side by side.

EXAMPLE, a small change to code:
` + flowDrawingExample

// flowDrawingExample is a whole drawing that adds up.
const flowDrawingExample = `{"nodes": [
{"id": "start", "kind": "start", "name": "Start"},
{"id": "build", "kind": "agent", "name": "Build", "work": "Make the change. Say in a few lines what you changed and how you made sure of it."},
{"id": "check", "kind": "check", "name": "Check", "holds": [{"kind": "command", "command": "make test", "words": "The tests pass"}]},
{"id": "review", "kind": "review", "name": "Review", "work": "Does the change do what was asked, and is something broken?"},
{"id": "accept", "kind": "ask", "name": "You accept", "work": "Is this what you wanted?"},
{"id": "merge", "kind": "agent", "name": "Merge", "work": "Merge the change into the project's branch.", "reaches": true, "who": {"same": "build"}},
{"id": "end", "kind": "end", "name": "Done"}
], "wires": [
{"from": "start", "exit": "ok", "to": "build"},
{"from": "build", "exit": "ok", "to": "check"},
{"from": "check", "exit": "ok", "to": "review"},
{"from": "check", "exit": "no", "to": "build"},
{"from": "review", "exit": "ok", "to": "accept"},
{"from": "review", "exit": "no", "to": "build"},
{"from": "accept", "exit": "ok", "to": "merge"},
{"from": "accept", "exit": "no", "to": "build"},
{"from": "merge", "exit": "ok", "to": "end"}
]}`

// strictFlow refuses a drawing, a change, or a script with a word that Kong
// does not know. Passed over, a node would be kept without its work and a
// drawing without its wires, and the agent would believe they are there.
func strictFlow(rawArgs json.RawMessage) error {
	var in struct {
		Drawing, Ops, Script, Kind, Who json.RawMessage
	}
	if json.Unmarshal(rawArgs, &in) != nil {
		return nil
	}
	const drawing = "A drawing is {nodes, wires}, a node {id, kind, name, work, who, holds, needed, reaches, exits, rule, script}, and a wire {from, exit, to}. Action guide shows a whole one"
	for _, part := range []struct {
		name  string
		raw   json.RawMessage
		into  any
		shape string
	}{
		{"drawing", in.Drawing, &agentproto.FlowDrawing{}, drawing},
		{"ops", in.Ops, &[]agentproto.FlowOp{}, "A change is one of {op: add, node}, {op: set, node}, {op: remove, id}, {op: off, id}, {op: on, id}, {op: wire, wire}, and {op: unwire, id}. " + drawing},
		{"script", in.Script, &agentproto.FlowScript{}, "A script is {words, code, grants}. Action guide says more"},
		{"kind", in.Kind, &agentproto.FlowKind{}, "A node of the person's own is {id, name, about, mark, fields, script, exits}. Action guide says more"},
		{"who", in.Who, &agentproto.FlowAgent{}, "It is {agent, model, effort, computer}"},
	} {
		if len(part.raw) == 0 {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(part.raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(part.into); err != nil {
			return fmt.Errorf("nothing was done. In %s: %s. %s", part.name, strings.TrimPrefix(err.Error(), "json: "), part.shape)
		}
		if n := emptyNode(part.into); n > 0 {
			return fmt.Errorf("nothing was done. In %s, node %d came without its id or its kind. Write every node out in full, such as {\"id\": \"draft\", \"kind\": \"agent\", \"name\": \"Draft\", \"work\": \"Write the first version.\"}. %s", part.name, n, part.shape)
		}
	}
	return nil
}

// emptyNode is the place of the first node that names no id or no kind, from
// one, and 0 where there is none. The marks of a drawing would call two such
// nodes one ID, which tells an agent nothing. A node that a change adds may
// leave its id to Kong.
func emptyNode(v any) int {
	empty := func(n agentproto.FlowNode) bool { return n.ID == "" || n.Kind == "" }
	switch v := v.(type) {
	case *agentproto.FlowDrawing:
		return slices.IndexFunc(v.Nodes, empty) + 1
	case *[]agentproto.FlowOp:
		return slices.IndexFunc(*v, func(o agentproto.FlowOp) bool {
			return o.Op == agentproto.FlowOpAdd && o.Node != nil && o.Node.Kind == ""
		}) + 1
	}
	return 0
}

// addsUp hands an agent its drawing back while it does not add up: the user
// would find a Workflow on the canvas that cannot start. was is the drawing
// before, whose own faults are not this change's.
func (c flowCall) addsUp(was, now agentproto.FlowDrawing) error {
	if c.caller == nil {
		return nil
	}
	now = now.Clone()
	if err := c.sched.flows.mod.Own(&now); err != nil {
		return err
	}
	wrong := newFaults(was.Marks(), now)
	if len(wrong) == 0 {
		return nil
	}
	return errors.New("not kept yet, since it does not add up:\n- " + strings.Join(wrong, "\n- ") + "\nMend it and save it again. Action guide shows how a drawing is written")
}

// newFaults says what does not add up in a drawing and is not among the marks
// it had before.
func newFaults(before []agentproto.FlowMark, now agentproto.FlowDrawing) []string {
	var wrong []string
	for _, m := range now.Marks() {
		if !slices.ContainsFunc(before, func(o agentproto.FlowMark) bool { return o.Code == m.Code && o.Node == m.Node }) {
			wrong = append(wrong, now.MarkWords(m))
		}
	}
	return wrong
}

// talkedOf is the Workflow this chat stands beside when an agent keeps it once
// more as a whole, under its name and without saying which it is. That is its
// next version and no second Workflow of the same name.
func (c flowCall) talkedOf() string {
	if c.caller == nil || c.in.Drawing == nil || c.caller.Talk.About != agentproto.FlowTalkWorkflow || c.otherDevice(c.caller.Talk.Home) != "" {
		return ""
	}
	tpl, err := c.sched.flows.mod.Template(c.caller.Talk.ID, 0)
	if err != nil || tpl.BuiltIn || tpl.DeletedAtMs != 0 || !strings.EqualFold(strings.TrimSpace(tpl.Name), strings.TrimSpace(c.in.Name)) {
		return ""
	}
	return tpl.ID
}
