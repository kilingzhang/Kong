package agentproto

import (
	"encoding/json"
	"testing"
	"time"
)

func TestEmbeddedStructWireJSONFlatCompatibility(t *testing.T) {
	pinned := int64(1700000123)
	readAt := int64(1700000456)
	sess := Session{
		ID:        "s1",
		ProjectID: "p1",
		Status:    "idle",
		SessionUnreadState: SessionUnreadState{
			HasUnread:      true,
			LastUnreadKey:  "turn:1",
			AckedUnreadKey: "turn:0",
			LastReadAt:     &readAt,
		},
		SessionBackgroundState: SessionBackgroundState{
			BackgroundTaskCount:          2,
			BackgroundTaskStalledSinceMs: 999,
			BackgroundTaskItemID:         "toolu_a",
			BackgroundTaskItemIDs:        []string{"toolu_a", "toolu_b"},
			TurnStall:                    &SessionStallState{Kind: StallKindSilentOutput, SinceMs: 888},
			BackgroundWakeupPending:      true,
		},
		SessionPinState: SessionPinState{
			PinnedAt:    &pinned,
			PinOrderKey: "pin-a",
		},
		SessionErrorState: SessionErrorState{
			LastError:          "boom",
			LastErrorActionURL: "https://example.invalid/fix",
		},
	}

	rawSess, err := json.Marshal(sess)
	if err != nil {
		t.Fatalf("marshal Session: %v", err)
	}
	var sessMap map[string]any
	if err := json.Unmarshal(rawSess, &sessMap); err != nil {
		t.Fatalf("unmarshal Session map: %v", err)
	}
	for _, key := range []string{
		"has_unread", "last_unread_key", "acked_unread_key", "last_read_at",
		"background_task_count", "background_task_stalled_since_ms", "background_task_item_id", "background_task_item_ids", "turn_stall", "background_wakeup_pending",
		"pinned_at", "pin_order_key",
		"last_error", "last_error_action_url",
	} {
		if _, ok := sessMap[key]; !ok {
			t.Fatalf("expected top-level JSON key %q in Session, got keys: %v", key, sessMap)
		}
	}
	var roundSess Session
	if err := json.Unmarshal(rawSess, &roundSess); err != nil {
		t.Fatalf("unmarshal Session: %v", err)
	}
	if !roundSess.HasUnread || roundSess.LastUnreadKey != "turn:1" || roundSess.AckedUnreadKey != "turn:0" ||
		roundSess.LastReadAt == nil || *roundSess.LastReadAt != readAt ||
		roundSess.BackgroundTaskCount != 2 || !roundSess.BackgroundWakeupPending ||
		roundSess.BackgroundTaskItemID != "toolu_a" ||
		len(roundSess.BackgroundTaskItemIDs) != 2 || roundSess.BackgroundTaskItemIDs[0] != "toolu_a" || roundSess.BackgroundTaskItemIDs[1] != "toolu_b" ||
		roundSess.PinnedAt == nil || *roundSess.PinnedAt != pinned || roundSess.PinOrderKey != "pin-a" ||
		roundSess.LastError != "boom" || roundSess.LastErrorActionURL != "https://example.invalid/fix" {
		t.Fatalf("Session round-trip mismatch: %+v", roundSess)
	}

	ev := SessionEvent{
		SessionID: "s1",
		Type:      "error",
		SessionEventChunk: SessionEventChunk{
			ChunkIndex: 1,
			ChunkTotal: 3,
		},
		SessionEventErrorMeta: SessionEventErrorMeta{
			WarningKey:      "rate_limit",
			VerificationURL: "https://example.invalid/verify",
			ResetAt:         "2026-11-29T20:00:00Z",
		},
		SessionEventRetry: SessionEventRetry{
			WillRetry:        true,
			RetryAttempt:     2,
			RetryMaxAttempts: 5,
			RetryDelayMs:     1500,
		},
		SessionEventExtensions: SessionEventExtensions{
			Overlay:    &TurnItemOverlay{PluginID: "plugin-1"},
			SwarmDelta: &SwarmBoardDelta{SwarmID: "sw-1"},
		},
	}

	rawEv, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal SessionEvent: %v", err)
	}
	var evMap map[string]any
	if err := json.Unmarshal(rawEv, &evMap); err != nil {
		t.Fatalf("unmarshal SessionEvent map: %v", err)
	}
	for _, key := range []string{
		"chunk_index", "chunk_total",
		"warning_key", "verification_url", "reset_at",
		"will_retry", "retry_attempt", "retry_max_attempts", "retry_delay_ms",
		"overlay", "swarm_delta",
	} {
		if _, ok := evMap[key]; !ok {
			t.Fatalf("expected top-level JSON key %q in SessionEvent, got keys: %v", key, evMap)
		}
	}
	var roundEv SessionEvent
	if err := json.Unmarshal(rawEv, &roundEv); err != nil {
		t.Fatalf("unmarshal SessionEvent: %v", err)
	}
	if roundEv.ChunkIndex != 1 || roundEv.ChunkTotal != 3 ||
		roundEv.WarningKey != "rate_limit" || roundEv.VerificationURL != "https://example.invalid/verify" || roundEv.ResetAt != "2026-11-29T20:00:00Z" ||
		!roundEv.WillRetry || roundEv.RetryAttempt != 2 || roundEv.RetryMaxAttempts != 5 || roundEv.RetryDelayMs != 1500 ||
		roundEv.Overlay == nil || roundEv.Overlay.PluginID != "plugin-1" ||
		roundEv.SwarmDelta == nil || roundEv.SwarmDelta.SwarmID != "sw-1" {
		t.Fatalf("SessionEvent round-trip mismatch: %+v", roundEv)
	}
}

func TestClearUnreadRecordsReadTimeAndClonesIt(t *testing.T) {
	const readAt = int64(1760000000123)
	sess := Session{
		ID:        "s1",
		ProjectID: "p1",
		SessionUnreadState: SessionUnreadState{
			HasUnread:      true,
			LastUnreadKey:  "turn:1",
			AckedUnreadKey: "turn:0",
		},
	}

	if !sess.ClearUnreadAt(readAt) {
		t.Fatal("expected ClearUnreadAt to report a change")
	}
	if sess.LastReadAt == nil || *sess.LastReadAt != readAt {
		t.Fatalf("LastReadAt = %v, want %d", sess.LastReadAt, readAt)
	}
	if sess.HasUnread || sess.AckedUnreadKey != "turn:1" {
		t.Fatalf("unread state not cleared: %+v", sess.SessionUnreadState)
	}
	if sess.ClearUnreadAt(readAt + 1) {
		t.Fatal("expected a second ClearUnreadAt to be a no-op")
	}
	if *sess.LastReadAt != readAt {
		t.Fatalf("no-op ClearUnreadAt changed LastReadAt to %d", *sess.LastReadAt)
	}

	clone := CloneSession(sess)
	if clone.LastReadAt == nil || clone.LastReadAt == sess.LastReadAt {
		t.Fatal("expected CloneSession to deep-copy LastReadAt")
	}
	*clone.LastReadAt = readAt + 2
	if *sess.LastReadAt != readAt {
		t.Fatalf("mutating the clone changed the source LastReadAt to %d", *sess.LastReadAt)
	}

	wallSess := Session{SessionUnreadState: SessionUnreadState{HasUnread: true}}
	before := time.Now().UnixMilli()
	if !wallSess.ClearUnread() {
		t.Fatal("expected ClearUnread to report a change")
	}
	if wallSess.LastReadAt == nil || *wallSess.LastReadAt < before {
		t.Fatalf("ClearUnread recorded LastReadAt = %v, want >= %d", wallSess.LastReadAt, before)
	}
}
