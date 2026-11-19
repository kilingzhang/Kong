package agentsvc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

func TestCompactionTokensLiveBeforeCompleted(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("test", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "compact-test", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, err := svc.store.UpdateSession(sess.ID, func(s *Session) { s.SetActiveNativeThreadID("thr-compact-1") }); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	// 1. Active turn updates context usage to 449,500 tokens.
	win := int64(258400)
	svc.recordTokenUsage("thr-compact-1", protocol.ThreadTokenUsage{
		Total: protocol.TokenUsageBreakdown{
			TotalTokens:  1200000,
			InputTokens:  1150000,
			OutputTokens: 50000,
		},
		Last: protocol.TokenUsageBreakdown{
			TotalTokens:  449500,
			InputTokens:  448888,
			OutputTokens: 612,
		},
		ModelContextWindow: &win,
	})

	// 2. Compaction starts: captures 449,500 as CompactedFromTokens.
	started := TurnItem{
		ID:     "cmp_live_1",
		Kind:   "compaction",
		Status: "running",
	}
	svc.noteCompactionItemStarted(sess.ID, &started)
	if started.CompactedFromTokens != 449500 {
		t.Fatalf("started CompactedFromTokens = %d, want 449500", started.CompactedFromTokens)
	}

	// 3. Codex emits post-compaction token_usage_updated right BEFORE item/completed.
	svc.recordTokenUsage("thr-compact-1", protocol.ThreadTokenUsage{
		Total: protocol.TokenUsageBreakdown{
			TotalTokens:  1245499,
			InputTokens:  1150000,
			OutputTokens: 50000,
		},
		Last: protocol.TokenUsageBreakdown{
			TotalTokens:  45499,
			InputTokens:  0,
			OutputTokens: 0,
		},
		ModelContextWindow: &win,
	})

	// 4. Compaction completes: retains 449,500 -> 45,499 and duration.
	completed := TurnItem{
		ID:         "cmp_live_1",
		Kind:       "compaction",
		Status:     "completed",
		DurationMs: 26400,
	}
	svc.applyTrackedItemMeta(sess.ID, "turn-1", "", &completed)
	svc.noteCompactionItemCompleted(sess.ID, &completed)
	if completed.CompactedFromTokens != 449500 || completed.CompactedToTokens != 45499 {
		t.Fatalf("completed tokens = %d -> %d, want 449500 -> 45499", completed.CompactedFromTokens, completed.CompactedToTokens)
	}

	// 5. Subsequent hydrate overlays tracked compaction metadata onto SDK turn items.
	hydrated := []HydrateTurn{{
		TurnID: "turn-1",
		Status: "completed",
		Items: []TurnItem{{
			ID:     "cmp_live_1",
			Kind:   "compaction",
			Status: "completed",
		}},
	}}
	svc.overlayHydratedTurnMeta(sess.ID, nil, hydrated)
	got := hydrated[0].Items[0]
	if got.CompactedFromTokens != 449500 || got.CompactedToTokens != 45499 || got.DurationMs != 26400 {
		t.Fatalf("hydrated item = (%d -> %d, %dms), want (449500 -> 45499, 26400ms)",
			got.CompactedFromTokens, got.CompactedToTokens, got.DurationMs)
	}
}

func TestCompactionTokensWithoutItemStartedAndLateTokenUsage(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("test", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "compact-late", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, err := svc.store.UpdateSession(sess.ID, func(s *Session) { s.SetActiveNativeThreadID("thr-compact-2") }); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	svc.recordTokenUsage("thr-compact-2", protocol.ThreadTokenUsage{
		Last: protocol.TokenUsageBreakdown{
			TotalTokens:  242100,
			InputTokens:  241000,
			OutputTokens: 1100,
		},
	})

	// Suppose item/completed arrives BEFORE the post-compaction token_usage_updated.
	completed := TurnItem{
		ID:         "cmp_late_1",
		Kind:       "compaction",
		Status:     "completed",
		DurationMs: 14200,
	}
	svc.noteCompactionItemCompleted(sess.ID, &completed)
	if completed.CompactedFromTokens != 242100 {
		t.Fatalf("CompactedFromTokens = %d, want 242100", completed.CompactedFromTokens)
	}
	if completed.CompactedToTokens != 0 {
		t.Fatalf("CompactedToTokens = %d, want 0 before post-compaction usage arrives", completed.CompactedToTokens)
	}

	// Now post-compaction token_usage_updated arrives and backfills pending item meta.
	svc.recordTokenUsage("thr-compact-2", protocol.ThreadTokenUsage{
		Last: protocol.TokenUsageBreakdown{
			TotalTokens:  42700,
			InputTokens:  0,
			OutputTokens: 0,
		},
	})

	hydrated := []HydrateTurn{{
		TurnID: "turn-2",
		Status: "completed",
		Items:  []TurnItem{{ID: "cmp_late_1", Kind: "compaction", Status: "completed"}},
	}}
	svc.overlayHydratedTurnMeta(sess.ID, nil, hydrated)
	got := hydrated[0].Items[0]
	if got.CompactedFromTokens != 242100 || got.CompactedToTokens != 42700 || got.DurationMs != 14200 {
		t.Fatalf("backfilled hydrated item = (%d -> %d, %dms), want (242100 -> 42700, 14200ms)",
			got.CompactedFromTokens, got.CompactedToTokens, got.DurationMs)
	}
}

func TestHydrateCompactionItemsFromRollout(t *testing.T) {
	rolloutPath := filepath.Join(t.TempDir(), "rollout.jsonl")
	hugeHistory := strings.Repeat("x", 160*1024) // > 64KB scanner buffer
	lines := []string{
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":500000,"input_tokens":480000,"output_tokens":20000},"last_token_usage":{"total_tokens":242310,"input_tokens":241800,"output_tokens":510},"model_context_window":258400}}}`,
		`{"type":"compacted","payload":{"message":"","replacement_history":["` + hugeHistory + `"]}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":542710,"input_tokens":480000,"output_tokens":20000},"last_token_usage":{"total_tokens":42710,"input_tokens":0,"output_tokens":0},"model_context_window":258400}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-1","turn_id":"turn-1","started_at_ms":1700000000000,"completed_at_ms":1700000026300,"item":{"type":"ContextCompaction","id":"cmp_rollout_1"}}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":900000,"input_tokens":850000,"output_tokens":50000},"last_token_usage":{"total_tokens":310000,"input_tokens":308000,"output_tokens":2000},"model_context_window":258400}}}`,
		`{"type":"compacted","payload":{"message":"summary"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-1","turn_id":"turn-2","started_at_ms":1700000100000,"completed_at_ms":1700000118000,"item":{"type":"ContextCompaction","id":"cmp_rollout_2"}}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":951200,"input_tokens":850000,"output_tokens":50000},"last_token_usage":{"total_tokens":51200,"input_tokens":0,"output_tokens":0},"model_context_window":258400}}}`,
	}
	if err := os.WriteFile(rolloutPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	turns := []HydrateTurn{
		{
			TurnID: "turn-1",
			Items:  []TurnItem{{ID: "cmp_rollout_1", Kind: "compaction", Status: "completed"}},
		},
		{
			TurnID: "turn-2",
			Items:  []TurnItem{{ID: "cmp_rollout_2", Kind: "compaction", Status: "completed"}},
		},
	}
	hydrateCompactionItemsFromRollout(rolloutPath, turns)

	it1 := turns[0].Items[0]
	if it1.CompactedFromTokens != 242310 || it1.CompactedToTokens != 42710 || it1.DurationMs != 26300 {
		t.Fatalf("first compaction = (%d -> %d, %dms), want (242310 -> 42710, 26300ms)",
			it1.CompactedFromTokens, it1.CompactedToTokens, it1.DurationMs)
	}
	it2 := turns[1].Items[0]
	if it2.CompactedFromTokens != 310000 || it2.CompactedToTokens != 51200 || it2.DurationMs != 18000 {
		t.Fatalf("second compaction = (%d -> %d, %dms), want (310000 -> 51200, 18000ms)",
			it2.CompactedFromTokens, it2.CompactedToTokens, it2.DurationMs)
	}
}

func TestCompactionAbortedTurnSettlesFailedAndInterruptedItems(t *testing.T) {
	repoDir := t.TempDir()
	tr := &mockTransport{}
	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)
	m2BaseTransportHandlers(repoDir, tr, nil)

	var (
		evMu   sync.Mutex
		events []SessionEvent
	)
	svc, err := New(Options{
		StateDir: t.TempDir(),
		OnSessionEvent: func(ev SessionEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("Workspace", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Compact abort", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := svc.CompactSession(context.Background(), sess.ID); err != nil {
		t.Fatalf("CompactSession: %v", err)
	}

	svc.recordTokenUsage("thr-m2", protocol.ThreadTokenUsage{
		Last: protocol.TokenUsageBreakdown{
			TotalTokens:  312000,
			InputTokens:  311000,
			OutputTokens: 1000,
		},
	})

	// 1. Compaction turn starts and fails without item/completed.
	tr.emitNotify(context.Background(), "turn/started", map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": "turn-cmp-fail", "status": "inProgress", "items": []any{}},
	})
	tr.emitNotify(context.Background(), "item/started", map[string]any{
		"threadId":    "thr-m2",
		"turnId":      "turn-cmp-fail",
		"startedAtMs": int64(1700000000000),
		"item":        map[string]any{"type": "contextCompaction", "id": "cmp-fail-1", "startedAtMs": int64(1700000000000)},
	})
	tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-m2",
		"turn": map[string]any{
			"id":     "turn-cmp-fail",
			"status": "failed",
			"error":  map[string]any{"message": "remote compaction endpoint error"},
			"items":  []any{map[string]any{"type": "contextCompaction", "id": "cmp-fail-1", "startedAtMs": int64(1700000000000)}},
		},
	})

	// 2. Compaction turn starts and is interrupted without item/completed.
	tr.emitNotify(context.Background(), "turn/started", map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": "turn-cmp-stop", "status": "inProgress", "items": []any{}},
	})
	tr.emitNotify(context.Background(), "item/started", map[string]any{
		"threadId":    "thr-m2",
		"turnId":      "turn-cmp-stop",
		"startedAtMs": int64(1700000010000),
		"item":        map[string]any{"type": "contextCompaction", "id": "cmp-stop-1", "startedAtMs": int64(1700000010000)},
	})
	tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-m2",
		"turn": map[string]any{
			"id":     "turn-cmp-stop",
			"status": "interrupted",
			"items":  []any{map[string]any{"type": "contextCompaction", "id": "cmp-stop-1", "startedAtMs": int64(1700000010000)}},
		},
	})

	evMu.Lock()
	snapshot := append([]SessionEvent(nil), events...)
	evMu.Unlock()

	var (
		sawCompactEnqueueRunning bool
		sawStartedRunning        bool
		sawFailedItemCompleted   bool
		sawStoppedItemCompleted  bool
	)
	for _, ev := range snapshot {
		if ev.Type == "compacted" && ev.SessionID == sess.ID && ev.Status == "running" {
			sawCompactEnqueueRunning = true
		}
		if ev.Type == "item_started" && ev.ItemID == "cmp-fail-1" && ev.Item != nil {
			if ev.Item.Status == "running" && ev.Item.CompactedFromTokens == 312000 {
				sawStartedRunning = true
			}
		}
		if ev.Type == "item_completed" && ev.ItemID == "cmp-fail-1" && ev.Item != nil {
			if ev.Item.Status == "failed" && ev.Item.CompactedFromTokens == 312000 && ev.Item.CompactedToTokens == 0 {
				sawFailedItemCompleted = true
			}
		}
		if ev.Type == "item_completed" && ev.ItemID == "cmp-stop-1" && ev.Item != nil {
			if ev.Item.Status == "interrupted" && ev.Item.CompactedToTokens == 0 {
				sawStoppedItemCompleted = true
			}
		}
	}
	if !sawCompactEnqueueRunning || !sawStartedRunning || !sawFailedItemCompleted || !sawStoppedItemCompleted {
		t.Fatalf("unexpected compaction lifecycle events: enqueueRunning=%v startedRunning=%v failedDone=%v stoppedDone=%v events=%+v",
			sawCompactEnqueueRunning, sawStartedRunning, sawFailedItemCompleted, sawStoppedItemCompleted, snapshot)
	}

	hydrated := []HydrateTurn{
		{TurnID: "turn-cmp-fail", Status: "failed", Items: []TurnItem{{ID: "cmp-fail-1", Kind: "compaction", Status: "completed"}}},
		{TurnID: "turn-cmp-stop", Status: "interrupted", Items: []TurnItem{{ID: "cmp-stop-1", Kind: "compaction", Status: "completed"}}},
	}
	svc.overlayHydratedTurnMeta(sess.ID, nil, hydrated)
	if hydrated[0].Items[0].Status != "failed" {
		t.Fatalf("hydrated failed compaction status = %q, want failed", hydrated[0].Items[0].Status)
	}
	if hydrated[1].Items[0].Status != "interrupted" {
		t.Fatalf("hydrated interrupted compaction status = %q, want interrupted", hydrated[1].Items[0].Status)
	}
}

func TestCompactionRestoresInjectedDeveloperItemsAfterTurnCompleted(t *testing.T) {
	repoDir := t.TempDir()
	tr := &mockTransport{}
	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)

	var (
		injMu         sync.Mutex
		injectedCalls [][]json.RawMessage
		restoredCh    = make(chan struct{}, 2)
	)
	m2BaseTransportHandlers(repoDir, tr, func(_ context.Context, req protocol.Request) (protocol.Response, bool, error) {
		if req.Method == "thread/inject_items" {
			var p protocol.ThreadInjectItemsParams
			_ = json.Unmarshal(req.Params, &p)
			injMu.Lock()
			injectedCalls = append(injectedCalls, p.Items)
			callCount := len(injectedCalls)
			injMu.Unlock()
			if callCount >= 2 {
				select {
				case restoredCh <- struct{}{}:
				default:
				}
			}
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	svc, err := New(Options{
		StateDir: t.TempDir(),
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("Workspace", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Restore context", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	devItem := json.RawMessage(`{"type":"message","role":"developer","content":[{"type":"input_text","text":"dispatcher dynamic rules"}]}`)
	userItem := json.RawMessage(`{"type":"message","role":"user","content":[{"type":"input_text","text":"ordinary user item"}]}`)
	if err := svc.InjectThreadItems(context.Background(), sess.ID, []json.RawMessage{devItem, userItem}); err != nil {
		t.Fatalf("InjectThreadItems: %v", err)
	}

	// Start turn and complete compaction mid-turn: must NOT re-inject before turn/completed!
	tr.emitNotify(context.Background(), "turn/started", map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": "turn-restore-1", "status": "inProgress", "items": []any{}},
	})
	tr.emitNotify(context.Background(), "item/started", map[string]any{
		"threadId":    "thr-m2",
		"turnId":      "turn-restore-1",
		"startedAtMs": int64(1700000020000),
		"item":        map[string]any{"type": "contextCompaction", "id": "cmp-r1", "startedAtMs": int64(1700000020000)},
	})
	tr.emitNotify(context.Background(), "item/completed", map[string]any{
		"threadId":      "thr-m2",
		"turnId":        "turn-restore-1",
		"completedAtMs": int64(1700000035000),
		"item":          map[string]any{"type": "contextCompaction", "id": "cmp-r1", "startedAtMs": int64(1700000020000), "completedAtMs": int64(1700000035000)},
	})
	time.Sleep(30 * time.Millisecond)
	injMu.Lock()
	midTurnCalls := len(injectedCalls)
	injMu.Unlock()
	if midTurnCalls != 1 {
		t.Fatalf("expected no mid-turn thread/inject_items before turn/completed, got %d calls", midTurnCalls)
	}

	// Finish turn: developer context must now be re-injected asynchronously.
	tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-m2",
		"turn": map[string]any{
			"id":     "turn-restore-1",
			"status": "completed",
			"items":  []any{map[string]any{"type": "contextCompaction", "id": "cmp-r1", "startedAtMs": int64(1700000020000), "completedAtMs": int64(1700000035000)}},
		},
	})

	select {
	case <-restoredCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for post-compaction thread/inject_items restore")
	}

	injMu.Lock()
	defer injMu.Unlock()
	if len(injectedCalls) != 2 {
		t.Fatalf("expected 2 total thread/inject_items calls (initial + restore), got %d", len(injectedCalls))
	}
	if len(injectedCalls[1]) != 1 || !strings.Contains(string(injectedCalls[1][0]), "dispatcher dynamic rules") {
		t.Fatalf("expected only developer item restored after compaction, got %s", injectedCalls[1])
	}
}
