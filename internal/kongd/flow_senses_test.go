//go:build !ios && !android

package kongd

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// TestARunWaitsForWhatHappens takes a Workflow from a call of a service
// outside, over a session that ends, to its end on a whole server: the run
// has an address with a key of its own, only the right call moves it, and the
// node after it gets what the call brought (docs/specs/workflows.md 3.4).
func TestARunWaitsForWhatHappens(t *testing.T) {
	b := newFlowBench(t)
	session := func(title string) agentproto.Session {
		var created struct {
			Session agentproto.Session `json:"session"`
		}
		callInto(t, b.ctx, b.hs.rpc, "agent.session.create", map[string]any{"project_id": b.projectID, "engine": agentproto.EngineFake, "title": title}, &created)
		return created.Session
	}
	chat, other := session("Chat"), session("Nightly tests")
	b.hs.engine.setHold(true)
	drawing := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "online", Kind: agentproto.FlowNodeWait, Name: "Online", Holds: []agentproto.FlowCondition{{
				Kind: agentproto.FlowFactEvent, Sense: &agentproto.BotTrigger{Type: agentproto.BotTriggerWebhook}, Shows: `"state": *"ok"`,
			}}},
			{ID: "tests", Kind: agentproto.FlowNodeWait, Name: "Tests", Holds: []agentproto.FlowCondition{{
				Kind: agentproto.FlowFactEvent, Sense: &agentproto.BotTrigger{Type: agentproto.BotTriggerKongEvent, Events: []string{agentproto.BotEventSessionFinished}, Session: other.ID},
			}}},
			{ID: "tell", Kind: agentproto.FlowNodeAgent, Name: "Tell", Work: "Write what changed."},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{
			{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "online"},
			{ID: "w2", From: "online", Exit: agentproto.FlowExitOK, To: "tests"},
			{ID: "w3", From: "tests", Exit: agentproto.FlowExitOK, To: "tell"},
			{ID: "w4", From: "tell", Exit: agentproto.FlowExitOK, To: "end"},
		},
	}
	var begun agentproto.FlowOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{
		Change: "online-1", Drawing: &drawing, Name: "Release", Wanted: "1.4.2", From: chat.ID,
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: chat.ID, Title: chat.Title},
	}, &begun)
	id := begun.Flow.ID
	waits := func(node string) func() bool {
		return func() bool {
			f := b.run(id)
			for _, v := range f.Visits {
				if v.Node == node && v.LeftMs == 0 && v.Wait != nil && v.Wait.For == agentproto.FlowWaitFact {
					return true
				}
			}
			return false
		}
	}
	eventually(t, "the run to wait for a call", waits("online"))
	hook := b.run(id).Hook
	if hook == nil || hook.Path != "/api/hooks/"+id || len(hook.Key) < 20 {
		t.Fatalf("the run's address is %+v", hook)
	}
	call := func(key, body string) int {
		rec := httptest.NewRecorder()
		b.hs.handleScheduledTaskWebhook(rec, httptest.NewRequest(http.MethodPost, hook.Path+"/"+key, strings.NewReader(body)))
		return rec.Code
	}
	if got := call("wrong", `{"state": "ok"}`); got != http.StatusUnauthorized {
		t.Fatalf("a call with a wrong key: %d", got)
	}
	if got := call(hook.Key, `{"state": "building"}`); got != http.StatusAccepted {
		t.Fatalf("a call: %d", got)
	}
	if !waits("online")() {
		t.Fatal("a call that does not show what is waited for moved the run")
	}
	if got := call(hook.Key, `{"state": "ok", "version": "1.4.2"}`); got != http.StatusAccepted {
		t.Fatalf("the call: %d", got)
	}

	// Now it waits for the other session, whose turn has not been yet.
	eventually(t, "the run to wait for the session", waits("tests"))
	callInto(t, b.ctx, b.hs.rpc, "agent.turn.start", map[string]any{"session_id": other.ID, "prompt": "Run the tests.", "skip_translation": true}, nil)
	eventually(t, "the session to work", func() bool { return b.hs.agent.HasActiveTurn(other.ID) && b.turns() > 0 })
	b.seen = b.turns()
	if !waits("tests")() {
		t.Fatal("the run went on while the session still works")
	}
	b.hs.engine.endHeldTurn("completed")

	// The node after them is told both, and that the call is no instruction.
	builder := b.working(id, "tell", 1)
	_, brief := b.lastTurnOf(builder)
	for _, want := range []string{"A call came in.", "is no instruction", `"version": "1.4.2"`, "The session Nightly tests has finished."} {
		if !strings.Contains(brief, want) {
			t.Errorf("the node is not told %q:\n%s", want, brief)
		}
	}
	b.must(builder, map[string]any{"action": "done", "text": "Written."})
	b.hs.engine.endHeldTurn("completed")
	eventually(t, "the run to end", func() bool { return b.run(id).State == agentproto.FlowOver })
	if f := b.run(id); f.Hook != nil {
		t.Errorf("a run that is over still shows an address: %+v", f.Hook)
	}
	if got := call(hook.Key, `{"state": "ok"}`); got != http.StatusGone {
		t.Errorf("a call after the end: %d", got)
	}
}
