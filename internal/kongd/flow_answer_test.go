//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// TestAMessageAnswersAWorkflow: the user writes under the question what is
// wrong. The run goes back with their words, the chat keeps the message, and
// its agent gets no turn for it (docs/specs/workflows.md 7.2).
func TestAMessageAnswersAWorkflow(t *testing.T) {
	b := newFlowBench(t)
	b.hs.engine.setHold(true)
	var began startedByMessage
	callInto(t, b.ctx, b.hs.rpc, "agent.session.create", smallFixMessage(b, "Fix the typo in the title.", nil), &began)
	chat, id := began.Session, began.Flow.ID
	builder := b.working(id, "build", 1)
	if err := os.WriteFile(filepath.Join(b.run(id).Folder, "title.txt"), []byte("Title\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.refused(builder, "reads only what you give them", map[string]any{"action": "done", "text": "Fixed it in title.txt."})
	b.refused(builder, "it names web/title.txt, which means nothing to them", map[string]any{"action": "done", "text": "Fixed it.", "short": "The title in web/title.txt is right."})
	b.must(builder, map[string]any{"action": "done", "text": "Fixed it in title.txt.", "short": "The title is spelled right now.", "pictures": []string{"after.png"}})
	b.hs.engine.endHeldTurn("completed")
	eventually(t, "the run to ask", func() bool { d, ok := b.run(id).Decision(); return ok && d.Node == "accept" })
	d, _ := b.run(id).Decision()
	if d.Checks != 1 || len(d.Answers) != 2 || !slices.Equal(d.Answers[0].Covers, []string{"merge"}) {
		t.Fatalf("the user is asked %+v", d)
	}
	if d.Short != "The title is spelled right now." || len(d.Pictures) != 1 || !strings.HasSuffix(d.Pictures[0].Path, "/after.png") || !strings.HasPrefix(d.Pictures[0].Path, b.run(id).Folder) {
		t.Fatalf("the user is shown %+v", d.FlowShown)
	}
	eventually(t, "the chat to hear that it is asked", func() bool { return len(b.toldTo(chat.ID)) == 1 })
	b.hs.engine.endHeldTurn("completed")
	eventually(t, "the chat to be idle", func() bool { return b.hs.idle(chat.ID) })
	told := 1

	params := map[string]any{
		"session_id": chat.ID, "client_message_id": "msg-2",
		"message": map[string]any{"prompt": "The subtitle has one too.", "attachments": []string{"/tmp/shots/subtitle.png"}},
		"answer":  agentproto.FlowAnswerInChat{Act: agentproto.FlowAct{Flow: id, Do: agentproto.FlowDoAnswer, Node: "accept", Exit: agentproto.FlowExitNo}},
	}
	var first, again agentproto.FlowChatOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.answer_in_chat", params, &first)
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.answer_in_chat", params, &again)
	if first.Message.Item.ID == "" || again.Message.Item.ID != first.Message.Item.ID || first.Message.Item.Source != agentproto.TurnItemSourceFlowAnswer {
		t.Fatalf("sent twice, the chat keeps %+v and %+v", first.Message.Item, again.Message.Item)
	}
	eventually(t, "the work to go back", func() bool { return b.visit(id, "build", 2).ID != "" })
	if v := b.visit(id, "build", 2); len(v.Given) != 1 || !strings.Contains(v.Given[0].Text, "The subtitle has one too.") || !strings.Contains(v.Given[0].Text, "/tmp/shots/subtitle.png") {
		t.Fatalf("the node is given %+v", v.Given)
	}
	if now := b.toldTo(chat.ID); len(now) != told {
		t.Fatalf("the chat's agent got a turn for it: %q", now[told:])
	}
	if said := userWords(t, b.ctx, b.hs.rpc, chat.ID); !slices.Equal(said, []string{"Fix the typo in the title.", "The subtitle has one too."}) {
		t.Fatalf("the chat says %q", said)
	}
	b.hs.engine.setHold(false)
	callInto(t, b.ctx, b.hs.rpc, "agent.turn.start", map[string]any{"session_id": chat.ID, "prompt": "How does it stand?", "skip_translation": true}, nil)
	eventually(t, "the chat's turn to settle", func() bool { return b.hs.idle(chat.ID) })
	if _, context := b.lastTurnOf(chat.ID); !strings.Contains(context, "answered what a Workflow run asked them") || !strings.Contains(context, "The subtitle has one too.") {
		t.Fatalf("the agent is not told of the answer:\n%s", context)
	}

	params["client_message_id"] = "msg-3"
	params["answer"] = agentproto.FlowAnswerInChat{Act: agentproto.FlowAct{Flow: id, Do: agentproto.FlowDoEnd}}
	if _, err := b.hs.rpc.CallRaw(b.ctx, "agent.flow.answer_in_chat", params); err == nil {
		t.Fatal("a message ended the run")
	}
}

// TestAModelSaysWhatTheWordsMean: what the user writes stands for one of the
// choices the app lists, and for nothing else.
func TestAModelSaysWhatTheWordsMean(t *testing.T) {
	b := newFlowBench(t)
	choose := func(in agentproto.FlowChoose) (out agentproto.FlowChosen, err error) {
		raw, err := b.hs.rpc.CallRaw(b.ctx, "agent.flow.choose", in)
		if err == nil {
			err = json.Unmarshal(raw, &out)
		}
		return out, err
	}
	in := agentproto.FlowChoose{For: agentproto.FlowChooseWorkflow, Text: "The button is too wide.", Options: []agentproto.FlowChoice{
		{Key: flow.BuiltInDevelopment, Name: "Development", About: "Plan, build, check, review."}, {Key: flow.BuiltInSmallFix, Name: "Small fix"},
	}}
	if _, err := choose(in); err == nil || !strings.Contains(err.Error(), "AI provider") {
		t.Fatalf("without a provider: %v", err)
	}
	m := newModelStub(t, b.hs)
	m.say(`Sure: {"key": "builtin:small-fix", "why": "One place in the interface."}`)
	got, err := choose(in)
	if err != nil || got.Key != flow.BuiltInSmallFix || got.Why != "One place in the interface" {
		t.Fatalf("chose %+v, %v", got, err)
	}
	for _, want := range []string{"The button is too wide.", `builtin:development, "Development": Plan, build, check, review.`, "the shortest one"} {
		if !strings.Contains(m.asked, want) {
			t.Fatalf("the model was not told %q:\n%s", want, m.asked)
		}
	}
	// What is not on the list is not taken.
	m.say(`{"key": "merge", "why": "x"}`)
	in.For, in.About = agentproto.FlowChooseAnswer, "Is this what you wanted?"
	if got, err := choose(in); err == nil || got.Key != "" {
		t.Fatalf("a choice that is not there: %+v, %v", got, err)
	}
	if !strings.Contains(m.asked, "there is no choice") || !strings.Contains(m.asked, "Is this what you wanted?") {
		t.Fatalf("the model is not told what was wrong:\n%s", m.asked)
	}
}
