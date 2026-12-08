package kongd

import (
	"encoding/json"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

func outboxFrames(t *testing.T, frames [][]byte) []kongproto.EventMessage {
	t.Helper()
	out := make([]kongproto.EventMessage, 0, len(frames))
	for _, f := range frames {
		var ev kongproto.EventMessage
		if err := json.Unmarshal(f, &ev); err != nil {
			t.Fatalf("bad frame %q: %v", f, err)
		}
		out = append(out, ev)
	}
	return out
}

func TestEventOutboxResumesFromCursor(t *testing.T) {
	o := newEventOutbox()
	for range 5 {
		o.push("", "terminal_event", json.RawMessage(`{}`))
	}
	frames, last, reset := o.next(0)
	if len(frames) != 5 || last != 5 || reset {
		t.Fatalf("first read = %d frames, last %d, reset %v", len(frames), last, reset)
	}
	o.push("", "terminal_event", json.RawMessage(`{}`))
	o.push("", "terminal_event", json.RawMessage(`{}`))

	// The stream dropped after the client had read through 3.
	start, resumed := o.resume(3)
	if start != 3 || !resumed {
		t.Fatalf("resume(3) = %d, %v", start, resumed)
	}
	frames, last, reset = o.next(start)
	evs := outboxFrames(t, frames)
	if len(evs) != 4 || evs[0].Seq != 4 || last != 7 || reset {
		t.Fatalf("replay after 3 = %+v, last %d, reset %v", evs, last, reset)
	}

	if _, resumed := o.resume(100); resumed {
		t.Fatal("a cursor ahead of the outbox must not resume")
	}
}

func TestEventOutboxKeepsNewestSnapshotOfState(t *testing.T) {
	o := newEventOutbox()
	for i := range outboxBudgetEvents + 1 {
		raw, _ := json.Marshal(map[string]int{"revision": i})
		o.push("", "agent_index_changed", raw)
	}
	frames, _, reset := o.next(0)
	evs := outboxFrames(t, frames)
	if reset || len(evs) != 1 {
		t.Fatalf("expected one snapshot and no reset, got %d frames, reset %v", len(evs), reset)
	}
	var got map[string]int
	if json.Unmarshal(evs[0].Payload.Payload, &got) != nil || got["revision"] != outboxBudgetEvents {
		t.Fatalf("kept snapshot %s, want the newest", evs[0].Payload.Payload)
	}
}

func TestEventOutboxTradesSessionDeltasForResync(t *testing.T) {
	o := newEventOutbox()
	delta, err := json.Marshal(agentproto.SessionEvent{Type: "agent_delta", SessionID: "sess-1", Delta: "text"})
	if err != nil {
		t.Fatal(err)
	}
	for range outboxBudgetEvents + 1 {
		o.push("", "agent_session_event", delta)
	}
	frames, _, reset := o.next(0)
	evs := outboxFrames(t, frames)
	if reset || len(evs) != 1 {
		t.Fatalf("expected one resync marker, got %d frames, reset %v", len(evs), reset)
	}
	var sev agentproto.SessionEvent
	if json.Unmarshal(evs[0].Payload.Payload, &sev) != nil || sev.Type != "stream_resync_required" || sev.SessionID != "sess-1" {
		t.Fatalf("got %s, want stream_resync_required for sess-1", evs[0].Payload.Payload)
	}

	// Later deltas of the session are dropped until the client attached again.
	o.push("", "agent_session_event", delta)
	if o.pending(evs[0].Seq) {
		t.Fatal("a delta queued while its session waits for a refetch")
	}
	o.clearResync("sess-1")
	o.push("", "agent_session_event", delta)
	if !o.pending(evs[0].Seq) {
		t.Fatal("deltas did not flow again after the refetch")
	}
}

func TestEventOutboxResetsWhenNothingElseFits(t *testing.T) {
	o := newEventOutbox()
	for range outboxBudgetEvents + 1 {
		o.push("", "terminal_event", json.RawMessage(`{}`))
	}
	frames, last, reset := o.next(0)
	if !reset || len(frames) != 0 || last != outboxBudgetEvents+1 {
		t.Fatalf("expected a lone reset through %d, got %d frames, last %d, reset %v", outboxBudgetEvents+1, len(frames), last, reset)
	}
	if _, resumed := o.resume(0); resumed {
		t.Fatal("a cursor before evicted events must not resume")
	}
	// After the reset the outbox carries on normally.
	o.push("", "terminal_event", json.RawMessage(`{}`))
	frames, _, reset = o.next(last)
	if reset || len(frames) != 1 {
		t.Fatalf("after reset: %d frames, reset %v", len(frames), reset)
	}
}
