package chat

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
)

func TestStreamedReplyKeepsPublishedTextAndAcceptsCorrection(t *testing.T) {
	var stream streamedReply
	reply := &AgentRenderItem{Text: "恢复的回复"}
	comment := &AgentRenderItem{}
	stream.append(reply, "：第一段")
	old := reply.Text
	stream.append(reply, "")
	if reply.Text != old || stream.item != reply {
		t.Fatal("empty delta changed the streaming reply")
	}
	for range 300 {
		stream.append(reply, "，继续")
	}
	reply.Text = "Corrected"
	stream.append(reply, " result")
	stream.append(comment, "Progress")
	stream.append(reply, " again")
	stream.append(comment, " update")
	stream.release()
	if old != "恢复的回复：第一段" || reply.Text != "Corrected result again" || comment.Text != "Progress update" {
		t.Fatalf("published text changed or a delta was lost: old=%q reply=%q comment=%q", old, reply.Text, comment.Text)
	}
	if stream.item != nil || stream.text.Cap() != 0 {
		t.Fatal("settled reply still holds its builder")
	}
}

func TestStreamedReplyReleasesOnItemCompletion(t *testing.T) {
	ctrl, _ := newTestChatController(newFakeChatHost())
	const sessionID = "streamed-reply"
	sv := ctrl.State.EnsureSessionView(sessionID)
	for _, delta := range []string{"Partial", " reply"} {
		ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "agent_delta", SessionID: sessionID, TurnID: "t", ItemID: "a", Delta: delta})
	}
	item := sv.LookupRenderItem("t", "a")
	if item == nil || item.Text != "Partial reply" || sv.streamedReply.item != item {
		t.Fatalf("live reply missing: %+v", item)
	}
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type: "item_completed", SessionID: sessionID, TurnID: "t", ItemID: "a",
		Item: &agentproto.TurnItem{ID: "a", Kind: "assistant", Status: "completed", Text: "Partial reply, now complete."},
	})
	if sv.streamedReply.item != nil || !item.Completed || item.Text != "Partial reply, now complete." {
		t.Fatalf("completion did not settle text and release the builder: %+v", item)
	}
}

func TestStreamedReplyResumesFromHydratedText(t *testing.T) {
	ctrl, _ := newTestChatController(newFakeChatHost())
	const sessionID = "hydrated-reply"
	sv := ctrl.State.EnsureSessionView(sessionID)
	delta := agentproto.SessionEvent{Type: "agent_delta", SessionID: sessionID, TurnID: "t", ItemID: "a", Delta: "Partial reply"}
	ctrl.ApplyAgentSessionEvent(delta)
	ctrl.ApplyAgentHydrateResultWithMode(agentproto.HydrateResult{
		Session:      agentproto.Session{ID: sessionID, Status: "running"},
		ActiveTurnID: "t",
		Turns: []agentproto.HydrateTurn{{
			TurnID: "t", Status: "running",
			Items: []agentproto.TurnItem{{ID: "a", Kind: "assistant", Status: "running", Text: "Restored reply"}},
		}},
	}, true)
	if sv.streamedReply.item != nil {
		t.Fatal("hydration retained the previous reply buffer")
	}
	delta.Delta = " continues"
	ctrl.ApplyAgentSessionEvent(delta)
	item := sv.LookupRenderItem("t", "a")
	if item == nil || item.Text != "Restored reply continues" {
		t.Fatalf("stream did not continue from hydrated text: %+v", item)
	}
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sessionID, TurnID: "t", Status: "completed"})
	if sv.streamedReply.item != nil {
		t.Fatal("completed turn retained a live reply buffer")
	}
}

func BenchmarkStreamedReplyAppend(b *testing.B) {
	delta := "Streamed update 000-0. "
	want := strings.Repeat(delta, 960)
	b.ReportAllocs()
	for b.Loop() {
		var stream streamedReply
		var item AgentRenderItem
		for range 960 {
			stream.append(&item, delta)
		}
		if item.Text != want {
			b.Fatal("streamed text differs")
		}
	}
}
