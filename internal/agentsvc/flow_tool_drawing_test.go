//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// TestTheExampleOfADrawingAddsUp: what an agent is shown before it draws a
// Workflow is one that Kong takes as it stands.
func TestTheExampleOfADrawingAddsUp(t *testing.T) {
	if err := strictFlow(json.RawMessage(`{"drawing":` + flowDrawingExample + `}`)); err != nil {
		t.Fatal(err)
	}
	var d agentproto.FlowDrawing
	if err := json.Unmarshal([]byte(flowDrawingExample), &d); err != nil {
		t.Fatal(err)
	}
	if marks := flow.NameWires(d).Marks(); len(marks) != 0 {
		t.Fatalf("the example does not add up: %+v", marks)
	}
	for _, kind := range agentproto.FlowNodeKinds {
		if kind != agentproto.FlowNodeFlow && !strings.Contains(flowDrawingGuide, "- "+kind+":") && !strings.Contains(flowDrawingGuide, "- start and end:") {
			t.Errorf("the guide does not say what %q is", kind)
		}
	}
}

// TestTheExampleOfAChangeAddsUp: the ops the guide shows can be done to the
// drawing it shows.
func TestTheExampleOfAChangeAddsUp(t *testing.T) {
	var d agentproto.FlowDrawing
	if err := json.Unmarshal([]byte(flowDrawingExample), &d); err != nil {
		t.Fatal(err)
	}
	d = flow.NameWires(d)
	i := slices.IndexFunc(d.Wires, func(w agentproto.FlowWire) bool { return w.From == "build" && w.To == "check" })
	d.Wires[i].ID = "w3"
	for j := range d.Wires {
		if j != i && d.Wires[j].ID == "w3" {
			d.Wires[j].ID = "w" + strconv.Itoa(len(d.Wires)+1)
		}
	}
	example := flowDrawingGuide[strings.LastIndex(flowDrawingGuide, "\n")+1:]
	if err := strictFlow(json.RawMessage(`{"ops":` + example + `}`)); err != nil {
		t.Fatal(err)
	}
	var ops []agentproto.FlowOp
	if err := json.Unmarshal([]byte(example), &ops); err != nil {
		t.Fatal(err)
	}
	next, err := flow.Edit(d, flow.NameOps(d, ops))
	if err != nil || len(next.Marks()) != 0 {
		t.Fatalf("the changed example: %v, %+v", err, next.Marks())
	}
}

// TestAWordKongDoesNotKnowIsRefused: a real agent wrote edges for wires and
// task for work, and was told its Workflow had been kept.
func TestAWordKongDoesNotKnowIsRefused(t *testing.T) {
	for _, c := range []struct{ args, says string }{
		{`{"drawing":{"nodes":[],"edges":[{"from":"a","to":"b"}]}}`, `In drawing: unknown field "edges"`},
		{`{"drawing":{"nodes":[{"id":"a","kind":"agent","task":"Do it."}]}}`, `In drawing: unknown field "task"`},
		{`{"drawing":{"nodes":[{"id":"a","kind":"each","body":{"nodes":[{"id":"b","about":"x"}]}}]}}`, `unknown field "about"`},
		{`{"ops":[{"op":"wire","wire":{"from":"a","to":"b","when":"it fails"}}]}`, `In ops: unknown field "when"`},
		{`{"script":{"javascript":"return 1"}}`, `In script: unknown field "javascript"`},
		{`{"who":{"name":"codex"}}`, `In who: unknown field "name"`},
		// A real agent handed in empty nodes and was told that two of them
		// had the same ID, over and over.
		{`{"drawing":{"nodes":[{"id":"start","kind":"start"},{}]}}`, `In drawing, node 2 came without its id or its kind`},
		{`{"ops":[{"op":"off","id":"a"},{"op":"add","node":{}}]}`, `In ops, node 2 came without its id or its kind`},
	} {
		err := strictFlow(json.RawMessage(c.args))
		if err == nil || !strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), "nothing was done") {
			t.Errorf("%s: %v", c.args, err)
		}
	}
	if err := strictFlow(json.RawMessage(`{"action":"find","query":"x"}`)); err != nil {
		t.Error(err)
	}
}
