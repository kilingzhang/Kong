package kongd

import (
	"encoding/json"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

func TestControlConnSlowSubscriberResyncOnDroppableDeltas(t *testing.T) {
	cc := &controlConn{
		inflight: make(map[string]struct{}),
		outCh:    make(chan []byte, 4),
		backlogBytes: kongproto.MaxEventBacklog - 16,
	}

	deltaRaw, err := json.Marshal(agentproto.SessionEvent{
		Type:      "agent_delta",
		SessionID: "sess-slow-1",
		TurnID:    "t1",
		ItemID:    "i1",
		Delta:     "0123456789abcdefghijklmnopqrstuvwxyz",
	})
	if err != nil {
		t.Fatal(err)
	}

	// First overflow on a droppable delta must not close the connection; it emits stream_resync_required.
	cc.enqueueNodeEvent("", "agent_session_event", deltaRaw)
	if cc.closed {
		t.Fatal("expected slow subscriber droppable delta to trigger resync instead of closing connection")
	}
	if len(cc.outCh) != 1 {
		t.Fatalf("expected 1 compact stream_resync_required frame enqueued, got %d", len(cc.outCh))
	}
	var wire kongproto.EventMessage
	if err := json.Unmarshal(<-cc.outCh, &wire); err != nil {
		t.Fatal(err)
	}
	var sev agentproto.SessionEvent
	if err := json.Unmarshal(wire.Payload.Payload, &sev); err != nil {
		t.Fatal(err)
	}
	if sev.Type != "stream_resync_required" || sev.SessionID != "sess-slow-1" {
		t.Fatalf("expected stream_resync_required for sess-slow-1, got %+v", sev)
	}

	// Subsequent deltas for the same session are dropped while resync is pending.
	cc.enqueueNodeEvent("", "agent_session_event", deltaRaw)
	if len(cc.outCh) != 0 || cc.closed {
		t.Fatalf("expected second delta silently dropped while resync pending (len=%d closed=%v)", len(cc.outCh), cc.closed)
	}

	// Re-attaching clears pending resync state.
	cc.clearSessionResync("sess-slow-1")
	cc.mu.Lock()
	pending := cc.resyncSessions["sess-slow-1"]
	cc.mu.Unlock()
	if pending {
		t.Fatal("expected clearSessionResync to clear pending resync flag")
	}
}
