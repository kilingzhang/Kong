package chat

import (
	"fmt"
	"testing"

	"kong/internal/agentproto"
)

// TestWorkSessionPreviewPinsLiveSession checks that the sidebar's session
// detail keeps its session attached and hydrated, asks for redraws of its live
// updates, and stops both when the detail closes.
func TestWorkSessionPreviewPinsLiveSession(t *testing.T) {
	a, host, backend := newHistoryTestController(t)
	a.State.Index.Sessions = []agentproto.Session{
		{ID: "w1", Status: "running"},
		{ID: "other", Status: "idle"},
	}
	attaches := 0
	backend.call = func(method string, params, out any) error {
		if method != "agent.session.attach" {
			return fmt.Errorf("unexpected RPC %s", method)
		}
		p := params.(map[string]any)
		if p["session_id"] != "w1" {
			return fmt.Errorf("unexpected attach %v", p)
		}
		attaches++
		*out.(*agentproto.HydrateResult) = agentproto.HydrateResult{
			Session: agentproto.Session{ID: "w1", Status: "running"},
			LastSeq: 4,
			Turns: []agentproto.HydrateTurn{{
				TurnID: "t1", Status: "in_progress",
				Items: []agentproto.TurnItem{{ID: "a1", Kind: "assistant", Status: "completed", Text: "live work update"}},
			}},
		}
		return nil
	}

	delta := func(id string) agentproto.SessionEvent {
		return agentproto.SessionEvent{SessionID: id, Type: "agent_delta"}
	}
	if a.AgentSessionEventRequiresRedraw(delta("w1")) {
		t.Fatal("an unpinned hidden session should not force a redraw for deltas")
	}

	a.SetWorkSessionPreview("w1")
	awaitHistoryUIUpdate(t, host)
	if attaches == 0 {
		t.Fatal("pin should attach and hydrate the previewed session")
	}
	sv := a.State.EnsureSessionView("w1")
	if len(sv.Items) == 0 || sv.Items[len(sv.Items)-1].Text != "live work update" {
		t.Fatalf("previewed session was not hydrated, items=%+v", sv.Items)
	}
	if !a.AgentSessionEventRequiresRedraw(delta("w1")) {
		t.Fatal("pinned preview session should redraw on live deltas")
	}
	if a.AgentSessionEventRequiresRedraw(delta("other")) {
		t.Fatal("unrelated hidden session should not redraw for deltas")
	}

	a.SetWorkSessionPreview("")
	for range 2 {
		select {
		case update := <-host.updates:
			update()
		default:
		}
	}
	if a.AgentSessionEventRequiresRedraw(delta("w1")) {
		t.Fatal("releasing the preview should stop live redraws")
	}
}
