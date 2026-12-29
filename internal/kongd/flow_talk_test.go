//go:build !ios && !android

package kongd

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// talkChat starts a chat about a Workflow or a run with the user's first words.
func (b *flowBench) talkChat(talk agentproto.FlowTalk, words string) agentproto.Session {
	b.t.Helper()
	var created struct {
		Session agentproto.Session `json:"session"`
	}
	callInto(b.t, b.ctx, b.hs.rpc, "agent.session.create", map[string]any{
		"project_id": b.projectID, "engine": agentproto.EngineFake, "title": words, "flow_talk": talk,
		"initial_turn": map[string]any{"prompt": words, "skip_translation": true},
	}, &created)
	b.settled(created.Session.ID)
	return created.Session
}

func (b *flowBench) settled(sessionID string) {
	b.t.Helper()
	eventually(b.t, "the chat's turn to settle", func() bool { return !b.hs.agent.HasActiveTurn(sessionID) })
}

func (b *flowBench) says(sessionID, words string) {
	b.t.Helper()
	callInto(b.t, b.ctx, b.hs.rpc, "agent.turn.start", map[string]any{"session_id": sessionID, "prompt": words, "skip_translation": true}, nil)
	b.settled(sessionID)
}

func (b *flowBench) talkOf(sessionID string) agentproto.FlowTalk {
	b.t.Helper()
	sess, _, _ := b.hs.agent.FindSession(sessionID)
	return sess.Talk
}

// TestAWorkflowIsMadeByTalking: the user says in a chat what the work is, its
// agent is told to draw it, and from then on the chat is about what it drew.
// Each change says which agent made it and what it did to the nodes
// (docs/specs/workflows.md 4.8).
func TestAWorkflowIsMadeByTalking(t *testing.T) {
	b := newFlowBench(t)
	const words = "Every morning read my mail and send me what matters."
	chat := b.talkChat(agentproto.FlowTalk{About: agentproto.FlowTalkNew}, words)
	if _, told := b.lastTurnOf(chat.ID); !strings.Contains(told, "makes a new Workflow") || !strings.Contains(told, "save_template") {
		t.Fatalf("the agent was told %q", told)
	}
	drawing := map[string]any{
		"nodes": []map[string]any{{"id": "start", "kind": "start", "name": "Start"}, {"id": "read", "kind": "agent", "name": "Read the mail", "work": "Read it."}, {"id": "end", "kind": "end", "name": "Done"}},
		"wires": []map[string]any{{"from": "start", "exit": "ok", "to": "read"}, {"id": "b", "from": "read", "exit": "ok", "to": "end"}},
	}
	keep := map[string]any{"action": "save_template", "name": "Mail", "about": "What matters in the mail.", "said": words}
	// A drawing that does not add up is handed back with what is wrong, by the
	// names of the nodes, and nothing is kept: the canvas never shows one.
	keep["drawing"] = map[string]any{
		"nodes": []map[string]any{{"id": "start", "kind": "start", "name": "Start"}, {"id": "read", "kind": "agent", "name": "Read the mail"}, {"id": "end", "kind": "end", "name": "Done"}},
		"wires": []map[string]any{{"from": "start", "exit": "ok", "to": "read"}},
	}
	b.refused(chat.ID, `"Read the mail": The node does not say what to do`, keep)
	keep["drawing"] = map[string]any{"nodes": drawing["nodes"], "wires": append([]map[string]any{{"from": "read", "exit": "no", "to": "read"}}, drawing["wires"].([]map[string]any)...)}
	b.refused(chat.ID, `exit "no", to "read", and the exits of this node are ok, stuck`, keep)
	keep["drawing"] = map[string]any{"nodes": drawing["nodes"], "edges": drawing["wires"]}
	b.refused(chat.ID, `unknown field "edges"`, keep)
	if talk := b.talkOf(chat.ID); talk.About != agentproto.FlowTalkNew {
		t.Fatalf("the chat is about %+v with nothing kept", talk)
	}
	keep["drawing"] = drawing
	b.must(chat.ID, keep)
	talk := b.talkOf(chat.ID)
	made, err := b.hs.agent.Flows().Template(talk.ID, 0)
	if err != nil || talk.About != agentproto.FlowTalkWorkflow || made.Name != "Mail" || made.By == nil || made.By.ID != chat.ID || len(made.News) != 0 {
		t.Fatalf("the chat is about %+v, and the Workflow is %+v, %v", talk, made, err)
	}

	// The whole drawing once more under the same name, without saying which
	// Workflow it is, is its next version and no second one.
	keep["text"] = "The same again."
	if again := b.must(chat.ID, keep); !strings.Contains(again.raw, made.ID) || !strings.Contains(again.raw, `"version":2`) {
		t.Fatalf("kept a second time: %s", again.raw)
	}

	const more = "Have somebody else check the summary first."
	b.says(chat.ID, more)
	if _, told := b.lastTurnOf(chat.ID); !strings.Contains(told, `the Workflow "Mail" (`+made.ID+`), version 2`) || strings.Contains(told, "makes a new Workflow") {
		t.Fatalf("the agent was told %q", told)
	}
	edit := map[string]any{"action": "change", "workflow": made.ID, "said": more, "ops": []map[string]any{{"op": "remove_node", "id": "read"}}, "text": "Another agent checks the summary."}
	b.refused(chat.ID, "It is one of add, set, remove", edit)
	edit["ops"] = []map[string]any{
		{"op": "add", "node": map[string]any{"id": "check", "kind": "review", "name": "Check", "work": "Is it right?"}},
		{"op": "unwire", "id": "b"},
		{"op": "wire", "wire": map[string]any{"from": "read", "exit": "ok", "to": "check"}},
		{"op": "wire", "wire": map[string]any{"from": "check", "exit": "ok", "to": "end"}},
		{"op": "wire", "wire": map[string]any{"from": "check", "exit": "no", "to": "read"}},
	}
	delete(edit, "text")
	b.refused(chat.ID, "say in text what this version changes", edit)
	edit["text"] = "Another agent checks the summary."
	b.must(chat.ID, edit)
	now, err := b.hs.agent.Flows().Template(made.ID, 0)
	if err != nil || now.Version != 3 || now.Changed != "Another agent checks the summary." || len(now.News) != 1 || now.News["check"] != agentproto.FlowFitAdded {
		t.Fatalf("version %d says %q with the news %v, %v", now.Version, now.Changed, now.News, err)
	}

	// What the user changes themselves is no news to them.
	now.Name = "My mail"
	var saved agentproto.FlowTemplateOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.template.save", agentproto.FlowTemplateSaveInput{Template: now, Changed: "Renamed the Workflow."}, &saved)
	if saved.Template.Version != 4 || saved.Template.By != nil || saved.Template.News != nil {
		t.Fatalf("the user's version says %+v by %+v", saved.Template.News, saved.Template.By)
	}
}

// TestAWorkflowOfKongsIsChangedByTalking: the changed version stands in for the
// one that comes with Kong, and the chat goes on about that.
func TestAWorkflowOfKongsIsChangedByTalking(t *testing.T) {
	b := newFlowBench(t)
	const words = "Leave the check out."
	chat := b.talkChat(agentproto.FlowTalk{About: agentproto.FlowTalkWorkflow, ID: flow.BuiltInSmallFix}, words)
	if _, told := b.lastTurnOf(chat.ID); !strings.Contains(told, "It comes with Kong") {
		t.Fatalf("the agent was told %q", told)
	}
	of, err := b.hs.agent.Flows().Template(flow.BuiltInSmallFix, 0)
	if err != nil {
		t.Fatal(err)
	}
	left := ""
	for _, n := range of.Drawing.Nodes {
		if n.Kind == agentproto.FlowNodeCheck {
			left = n.ID
		}
	}
	b.must(chat.ID, map[string]any{"action": "save_template", "workflow": flow.BuiltInSmallFix, "everywhere": true, "said": words, "text": "Without the check.", "ops": []map[string]any{{"op": "off", "id": left}}})
	talk := b.talkOf(chat.ID)
	own, err := b.hs.agent.Flows().ForProject(flow.BuiltInSmallFix, nil)
	if err != nil || own.BuiltIn || talk.ID != own.ID || own.News[left] != agentproto.FlowFitOut {
		t.Fatalf("the chat is about %+v; the version for all is %s with the news %v, %v", talk, own.ID, own.News, err)
	}
	b.says(chat.ID, "Good.")
	if _, told := b.lastTurnOf(chat.ID); strings.Contains(told, "It comes with Kong") || !strings.Contains(told, own.ID) {
		t.Fatalf("the agent was told %q", told)
	}
}

// TestTheChatOfARunIsToldOfIt: while a run is under way, the agent of its chat
// knows that words about it change the run.
func TestTheChatOfARunIsToldOfIt(t *testing.T) {
	b := newFlowBench(t)
	b.hs.engine.setHold(true)
	var began startedByMessage
	callInto(t, b.ctx, b.hs.rpc, "agent.session.create", smallFixMessage(b, "Fix the typo in the title.", nil), &began)
	id := began.Flow.ID
	b.working(id, "build", 1)
	b.hs.engine.setHold(false)
	b.says(began.Session.ID, "Have somebody look at it too.")
	if _, told := b.lastTurnOf(began.Session.ID); !strings.Contains(told, "is under way") || !strings.Contains(told, id) || !strings.Contains(told, "change with run, ops, and text") {
		t.Fatalf("the agent was told %q", told)
	}
	// Sent back without a reason of the agent's own, the node hears the words of
	// the person.
	b.must(began.Session.ID, map[string]any{"action": "back", "run": id, "node": "build", "said": "Have somebody look at it too."})
	visits := b.run(id).Visits
	if v := visits[len(visits)-1]; v.Node != "build" || len(v.Given) != 1 || v.Given[0].Text != "Have somebody look at it too." {
		t.Fatalf("the last visit is %+v", v)
	}
	// A run that no chat started has a chat beside its canvas.
	chat := b.talkChat(agentproto.FlowTalk{About: agentproto.FlowTalkRun, ID: id}, "How is it going?")
	if _, told := b.lastTurnOf(chat.ID); !strings.Contains(told, "beside the canvas of the run") || !strings.Contains(told, id) {
		t.Fatalf("the agent was told %q", told)
	}
}
