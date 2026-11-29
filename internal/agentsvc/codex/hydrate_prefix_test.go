//go:build !ios && !android

package codex

import (
	"kong/internal/agentproto"
	"testing"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

func TestMatchPaginatedKnownTurnPrefix(t *testing.T) {
	// newestFirst order: [newest ... oldest]
	mk := func(id string, st protocol.TurnStatus) protocol.Turn {
		return protocol.Turn{ID: id, Status: st}
	}

	// Exact match -> all 2 oldest turns skipped (0 delta items RPCs needed).
	newestFirst := []protocol.Turn{
		mk("t2", protocol.TurnStatusCompleted),
		mk("t1", protocol.TurnStatusCompleted),
	}
	known := []agentproto.KnownTurnFingerprint{
		{TurnID: "t0", Status: "completed", ItemCount: 2},
		{TurnID: "t1", Status: "completed", ItemCount: 3},
		{TurnID: "t2", Status: "completed", ItemCount: 4},
	}
	if got := matchPaginatedKnownTurnPrefix(newestFirst, known); got != 2 {
		t.Fatalf("exact match: got %d, want 2", got)
	}

	// New running turn t3 -> skip settled prefix t1..t2, load only t3.
	newestWithDelta := []protocol.Turn{
		mk("t3", protocol.TurnStatusInProgress),
		mk("t2", protocol.TurnStatusCompleted),
		mk("t1", protocol.TurnStatusCompleted),
	}
	if got := matchPaginatedKnownTurnPrefix(newestWithDelta, known); got != 2 {
		t.Fatalf("delta match: got %d, want 2", got)
	}

	// Rollback: server only has t1, client still had t1..t2 -> must return 0.
	rolledBack := []protocol.Turn{
		mk("t1", protocol.TurnStatusCompleted),
	}
	if got := matchPaginatedKnownTurnPrefix(rolledBack, known); got != 0 {
		t.Fatalf("rollback must disable prefix skip, got %d", got)
	}
}
