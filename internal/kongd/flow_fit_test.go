//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// fitsOf is the differences of a run in a line: node:how, with "+" where
// its Workflow has them too.
func fitsOf(f agentproto.Flow) string {
	var out []string
	for _, fit := range f.Fits {
		text := fit.Node + ":" + fit.How
		if fit.Kept {
			text += "+"
		}
		out = append(out, text)
	}
	return strings.Join(out, " ")
}

// TestARunFitsItsWorkflow runs a Workflow of the person's own on a whole
// server. The session of a node leaves a node out and adds one, with the
// reason. The run says so to the app and to agents; the person puts one back
// with a press, and no agent leaves it out again without their words; what
// the run changed goes into the Workflow, from the app and from a chat
// (docs/specs/workflows.md 4.3, 4.5).
func TestARunFitsItsWorkflow(t *testing.T) {
	b := newFlowBench(t)
	var created struct {
		Session agentproto.Session `json:"session"`
	}
	callInto(t, b.ctx, b.hs.rpc, "agent.session.create", map[string]any{"project_id": b.projectID, "engine": agentproto.EngineFake, "title": "Chat"}, &created)
	chat := created.Session
	callInto(t, b.ctx, b.hs.rpc, "agent.turn.start", map[string]any{
		"session_id": chat.ID, "skip_translation": true,
		"prompt": "Run my fix on the typo. Leave my acceptance out this time. Keep that for the next runs too. Take the tidy node out again.",
	}, nil)
	eventually(t, "the chat's turn to settle", func() bool { return !b.hs.agent.HasActiveTurn(chat.ID) })
	b.hs.engine.setHold(true)
	b.seen = b.turns()

	small, err := b.hs.agent.Flows().Template(flow.BuiltInSmallFix, 0)
	if err != nil {
		t.Fatal(err)
	}
	small.Name = "My fix"
	var kept agentproto.FlowTemplateOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.template.save", agentproto.FlowTemplateSaveInput{Template: small, Changed: "Made my own."}, &kept)
	own := kept.Template
	started := b.must(chat.ID, map[string]any{"action": "start", "workflow": "My fix", "wanted": "Fix the typo.", "said": "Run my fix on the typo"})
	id := started.Run
	builder := b.working(id, "build", 1)

	// The session of the node fits the run to the work, and says why.
	changed := b.must(builder, map[string]any{"action": "change", "text": "A one-word fix needs no acceptance, and the file has to be tidied.", "ops": []map[string]any{
		{"op": "off", "id": "accept"},
		{"op": "add", "node": map[string]any{"kind": "agent", "name": "Tidy", "work": "Tidy the file up."}},
		{"op": "unwire", "id": "build-ok-check"},
		{"op": "wire", "wire": map[string]any{"from": "build", "exit": "ok", "to": "#1"}},
		{"op": "wire", "wire": map[string]any{"from": "#1", "exit": "ok", "to": "check"}},
	}})
	var read struct {
		Differs []struct {
			Node, Name, How, By, Why string
			InWorkflow               bool `json:"in_workflow"`
		} `json:"differs_from_workflow"`
	}
	if err := json.Unmarshal([]byte(changed.raw), &read); err != nil || len(read.Differs) != 2 {
		t.Fatalf("the tool lists what differs: %v\n%s", err, changed.raw)
	}
	if d := read.Differs[0]; d.Node != "accept" || d.Name != "You accept" || d.How != agentproto.FlowFitOut || !strings.Contains(d.By, builder) || !strings.Contains(d.Why, "needs no acceptance") || d.InWorkflow {
		t.Fatalf("left out: %+v", d)
	}
	if d := read.Differs[1]; d.Node != "n1" || d.Name != "Tidy" || d.How != agentproto.FlowFitAdded {
		t.Fatalf("added: %+v", d)
	}
	// A changed node is handed in with what is to be different alone, named in
	// either place: a real agent was refused three times over a node that it
	// did not write out in full. The rest of the node stays.
	b.must(builder, map[string]any{"action": "change", "text": "Tidy it with care.", "ops": []map[string]any{
		{"op": "set", "id": "n1", "node": map[string]any{"work": "Tidy the file up, with care."}},
	}})
	if f, err := b.hs.agent.Flows().Flow(id); err != nil {
		t.Fatal(err)
	} else if n, _ := f.Drawing.Node("n1"); n.Name != "Tidy" || n.Kind != agentproto.FlowNodeAgent || n.Work != "Tidy the file up, with care." {
		t.Fatalf("after a change of its work alone: %+v", n)
	}
	b.refused(builder, `there is no node "n9"`, map[string]any{"action": "change", "text": "x", "ops": []map[string]any{{"op": "set", "id": "n9", "node": map[string]any{"work": "x"}}}})

	var got agentproto.FlowOutput
	get := func() agentproto.Flow {
		t.Helper()
		got = agentproto.FlowOutput{}
		callInto(t, b.ctx, b.hs.rpc, "agent.flow.get", agentproto.FlowGetInput{ID: id}, &got)
		return got.Flow
	}
	f := get()
	if fitsOf(f) != "accept:out n1:added" || f.Fits[0].By.Kind != agentproto.IssueBySession || f.Fits[0].By.ID != builder || f.Fits[0].AtMs == 0 {
		t.Fatalf("the app is shown what differs: %s, %+v", fitsOf(f), f.Fits)
	}

	// The person puts their acceptance back with one press.
	got = agentproto.FlowOutput{}
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.act", agentproto.FlowAct{Flow: id, Change: "back-1", Do: agentproto.FlowDoRestore, Node: "accept"}, &got)
	if n, _ := got.Flow.Drawing.Node("accept"); n.Off || fitsOf(got.Flow) != "n1:added" {
		t.Fatalf("after putting it back: off %v, %s", n.Off, fitsOf(got.Flow))
	}
	// No agent leaves it out again by itself, also after a restart of the
	// rules: the records say who put it back.
	off := map[string]any{"action": "change", "run": id, "text": "Still not needed.", "ops": []map[string]any{{"op": "off", "id": "accept"}}}
	b.refused(builder, `put "You accept" into this run themselves`, off)
	b.refused(chat.ID, `put "You accept" into this run themselves`, off)
	off["said"] = "Leave my acceptance out this time"
	if out := b.must(chat.ID, off); !strings.Contains(out.raw, `"how":"out"`) {
		t.Fatalf("with the person's words: %s", out.raw)
	}
	off["said"] = "Leave out whatever you like"
	b.refused(chat.ID, "", off)

	// What the run added goes into the Workflow, from now on.
	var taken agentproto.FlowTemplateOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.template.take", agentproto.FlowTakeInput{Flow: id, Node: "n1"}, &taken)
	if taken.Template.ID != own.ID || taken.Template.Version != 2 || taken.Template.Changed != "From a run: added Tidy." || len(taken.Marks) != 0 {
		t.Fatalf("taken: %+v, marks %+v", taken.Template, taken.Marks)
	}
	if _, ok := taken.Template.Drawing.Node("n1"); !ok || slices.ContainsFunc(taken.Template.Drawing.Wires, func(w agentproto.FlowWire) bool { return w.From == "build" && w.To == "check" }) {
		t.Fatalf("the Workflow has Tidy between Build and Check: %+v", taken.Template.Drawing.Wires)
	}
	if f = get(); fitsOf(f) != "accept:out n1:added+" {
		t.Fatalf("the run says its Workflow has it: %s", fitsOf(f))
	}
	if _, err := b.hs.rpc.CallRaw(b.ctx, "agent.flow.template.take", agentproto.FlowTakeInput{Flow: id, Node: "n1"}); err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("taken twice: %v", err)
	}

	// A chat does the same in the person's words, and names the node as
	// the person does.
	take := map[string]any{"action": "save_template", "run": id, "node": "you accept"}
	b.refused(chat.ID, "only the person can", take)
	take["said"] = "Keep that for the next runs too"
	if out := b.must(chat.ID, take); !strings.Contains(out.raw, `"version":3`) || !strings.Contains(out.raw, "From a run: left out You accept.") {
		t.Fatalf("taken by a chat: %s", out.raw)
	}
	if f = get(); fitsOf(f) != "accept:out+ n1:added+" {
		t.Fatalf("both are in the Workflow: %s", fitsOf(f))
	}
	// A chat that reads the run is told so too.
	seen := b.must(chat.ID, map[string]any{"action": "read", "run": id})
	read.Differs = nil
	if err := json.Unmarshal([]byte(seen.raw), &read); err != nil || len(read.Differs) != 2 || !read.Differs[0].InWorkflow || !read.Differs[1].InWorkflow {
		t.Fatalf("the tool says the Workflow has both: %v\n%s", err, seen.raw)
	}
	newest, _ := b.hs.agent.Flows().Template(own.ID, 0)
	if n, _ := newest.Drawing.Node("accept"); !n.Off || newest.Version != 3 {
		t.Fatalf("the newest version: %d, accept off %v", newest.Version, n.Off)
	}
	take["node"] = "Build"
	b.refused(chat.ID, "differs_from_workflow", take)

	// A chat puts a node back in the person's words; the node's own
	// session moves nothing by hand.
	restore := map[string]any{"action": "restore", "run": id, "node": "Tidy"}
	b.refused(chat.ID, "only the person can", restore)
	restore["said"] = "Take the tidy node out again"
	b.refused(builder, "does a node of the run", restore)
	if out := b.must(chat.ID, restore); strings.Contains(out.raw, `"name":"Tidy"`) {
		t.Fatalf("Tidy is out of the run: %s", out.raw)
	}
	f = get()
	if _, ok := f.Drawing.Node("n1"); ok || !slices.ContainsFunc(f.Drawing.Wires, func(w agentproto.FlowWire) bool { return w.From == "build" && w.To == "check" }) {
		t.Fatalf("Build leads to Check again: %+v", f.Drawing.Wires)
	}
	// Against the Workflow it began as, the run differs in one node again,
	// and the Workflow has gone its own way since.
	if fitsOf(f) != "accept:out+" {
		t.Fatalf("at the end: %s", fitsOf(f))
	}
	restore["node"] = "nobody"
	b.refused(chat.ID, "differs_from_workflow", restore)
}

// An agent moves Workflows through its tool, which shows the person's words
// for it: the calls of the app that write as the person are closed to it.
func TestTheAppsWorkflowCallsAreClosedToAgents(t *testing.T) {
	srv, ctx := startKongAPITestServer(t)
	sid := kongAPITestHelper(t, srv, kongAPITestBot(t, srv, ctx, "Assistant", true))
	for _, method := range []string{
		"agent.flow.begin", "agent.flow.begin_in_chat", "agent.flow.act", "agent.flow.remove", "agent.flow.template.save", "agent.flow.template.delete", "agent.flow.template.take",
		"agent.flow.template.decline", "agent.flow.kind.save", "agent.flow.kind.delete", "agent.flow.try", "agent.flow.write", "agent.flow.answer_in_chat", "agent.flow.choose", "agent.flow.draw",
	} {
		if _, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"call","method":"`+method+`"}`); err == nil || !strings.Contains(err.Error(), "wiring") {
			t.Errorf("call %s = %v, want it refused", method, err)
		}
	}
	started := `{"action":"call","method":"agent.session.create","params":{"project_id":"p","workflow":{"template":"build"},"initial_turn":{"prompt":"Do it."}}}`
	if _, err := kongAPICallJSON(t, srv, ctx, sid, started); err == nil || !strings.Contains(err.Error(), "use the flow tool") {
		t.Errorf("a new session that starts a Workflow = %v, want it refused", err)
	}
	// Reading is open.
	if _, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"call","method":"agent.flow.list"}`); err != nil {
		t.Errorf("listing the runs: %v", err)
	}
}
