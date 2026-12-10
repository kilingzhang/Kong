package agentsvc_test

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCompactionTokensLiveBeforeCompleted(t *testing.T) {
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	defer svc.Close()

	proj, _, err := svc.AddProject("test", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "compact-test", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, err := svc.TestStore().UpdateSession(sess.ID, func(s *agentproto.Session) { s.SetActiveNativeThreadID("thr-compact-1") }); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	// 1. Active turn updates context usage to 449,500 tokens.
	win := int64(258400)
	svc.RecordCodexTokenUsage("thr-compact-1", "", agentproto.TokenUsageSnapshot{
		TotalTokens:         1200000,
		InputTokens:         1150000,
		OutputTokens:        50000,
		LastTurnTotalTokens: 449500,
		LastInputTokens:     448888,
		LastOutputTokens:    612,
		ModelContextWindow:  &win,
	})

	// 2. Compaction starts: captures 449,500 as CompactedFromTokens.
	started := agentproto.TurnItem{
		ID:     "cmp_live_1",
		Kind:   "compaction",
		Status: "running",
	}
	svc.NoteCompactionItemStarted(sess.ID, &started)
	if started.CompactedFromTokens != 449500 {
		t.Fatalf("started CompactedFromTokens = %d, want 449500", started.CompactedFromTokens)
	}

	// 3. Codex emits post-compaction token_usage_updated right BEFORE item/completed.
	svc.RecordCodexTokenUsage("thr-compact-1", "", agentproto.TokenUsageSnapshot{
		TotalTokens:         1245499,
		InputTokens:         1150000,
		OutputTokens:        50000,
		LastTurnTotalTokens: 45499,
		ModelContextWindow:  &win,
	})

	// 4. Compaction completes: retains 449,500 -> 45,499 and duration.
	completed := agentproto.TurnItem{
		ID:         "cmp_live_1",
		Kind:       "compaction",
		Status:     "completed",
		DurationMs: 26400,
	}
	svc.ApplyTrackedItemMeta(sess.ID, "turn-1", "", &completed)
	svc.NoteCompactionItemCompleted(sess.ID, &completed)
	if completed.CompactedFromTokens != 449500 || completed.CompactedToTokens != 45499 {
		t.Fatalf("completed tokens = %d -> %d, want 449500 -> 45499", completed.CompactedFromTokens, completed.CompactedToTokens)
	}

	// 5. Subsequent hydrate overlays tracked compaction metadata onto SDK turn items.
	hydrated := []agentproto.HydrateTurn{{
		TurnID: "turn-1",
		Status: "completed",
		Items: []agentproto.TurnItem{{
			ID:     "cmp_live_1",
			Kind:   "compaction",
			Status: "completed",
		}},
	}}
	svc.OverlayHydratedTurnMeta(sess.ID, nil, hydrated)
	got := hydrated[0].Items[0]
	if got.CompactedFromTokens != 449500 || got.CompactedToTokens != 45499 || got.DurationMs != 26400 {
		t.Fatalf("hydrated item = (%d -> %d, %dms), want (449500 -> 45499, 26400ms)",
			got.CompactedFromTokens, got.CompactedToTokens, got.DurationMs)
	}
}

func TestCompactionTokensWithoutItemStartedAndLateTokenUsage(t *testing.T) {
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	defer svc.Close()

	proj, _, err := svc.AddProject("test", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "compact-late", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, err := svc.TestStore().UpdateSession(sess.ID, func(s *agentproto.Session) { s.SetActiveNativeThreadID("thr-compact-2") }); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	svc.RecordCodexTokenUsage("thr-compact-2", "", agentproto.TokenUsageSnapshot{
		LastTurnTotalTokens: 242100,
		LastInputTokens:     241000,
		LastOutputTokens:    1100,
	})

	// Suppose item/completed arrives BEFORE the post-compaction token_usage_updated.
	completed := agentproto.TurnItem{
		ID:         "cmp_late_1",
		Kind:       "compaction",
		Status:     "completed",
		DurationMs: 14200,
	}
	svc.NoteCompactionItemCompleted(sess.ID, &completed)
	if completed.CompactedFromTokens != 242100 {
		t.Fatalf("CompactedFromTokens = %d, want 242100", completed.CompactedFromTokens)
	}
	if completed.CompactedToTokens != 0 {
		t.Fatalf("CompactedToTokens = %d, want 0 before post-compaction usage arrives", completed.CompactedToTokens)
	}

	// Now post-compaction token_usage_updated arrives and backfills pending item meta.
	svc.RecordCodexTokenUsage("thr-compact-2", "", agentproto.TokenUsageSnapshot{
		LastTurnTotalTokens: 42700,
	})

	hydrated := []agentproto.HydrateTurn{{
		TurnID: "turn-2",
		Status: "completed",
		Items:  []agentproto.TurnItem{{ID: "cmp_late_1", Kind: "compaction", Status: "completed"}},
	}}
	svc.OverlayHydratedTurnMeta(sess.ID, nil, hydrated)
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

	turns := []agentproto.HydrateTurn{
		{
			TurnID: "turn-1",
			Items:  []agentproto.TurnItem{{ID: "cmp_rollout_1", Kind: "compaction", Status: "completed"}},
		},
		{
			TurnID: "turn-2",
			Items:  []agentproto.TurnItem{{ID: "cmp_rollout_2", Kind: "compaction", Status: "completed"}},
		},
	}
	agentsvc.HydrateCompactionItemsFromRollout(rolloutPath, turns)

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
	tr := &codexMockTransport{}
	m2BaseTransportHandlers(repoDir, tr, nil)

	var (
		evMu   sync.Mutex
		events []agentproto.SessionEvent
	)
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: t.TempDir(),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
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

	svc.RecordCodexTokenUsage("thr-m2", "", agentproto.TokenUsageSnapshot{
		LastTurnTotalTokens: 312000,
		LastInputTokens:     311000,
		LastOutputTokens:    1000,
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
	snapshot := append([]agentproto.SessionEvent(nil), events...)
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

	hydrated := []agentproto.HydrateTurn{
		{TurnID: "turn-cmp-fail", Status: "failed", Items: []agentproto.TurnItem{{ID: "cmp-fail-1", Kind: "compaction", Status: "completed"}}},
		{TurnID: "turn-cmp-stop", Status: "interrupted", Items: []agentproto.TurnItem{{ID: "cmp-stop-1", Kind: "compaction", Status: "completed"}}},
	}
	svc.OverlayHydratedTurnMeta(sess.ID, nil, hydrated)
	if hydrated[0].Items[0].Status != "failed" {
		t.Fatalf("hydrated failed compaction status = %q, want failed", hydrated[0].Items[0].Status)
	}
	if hydrated[1].Items[0].Status != "interrupted" {
		t.Fatalf("hydrated interrupted compaction status = %q, want interrupted", hydrated[1].Items[0].Status)
	}
}

func TestCompactionRestoresInjectedDeveloperItemsAfterTurnCompleted(t *testing.T) {
	repoDir := t.TempDir()
	tr := &codexMockTransport{}

	var (
		injMu         sync.Mutex
		injectedCalls [][]json.RawMessage
		restoredCh    = make(chan struct{}, 2)
	)
	m2BaseTransportHandlers(repoDir, tr, func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		if req.Method == "thread/inject_items" {
			var p struct {
				ThreadID string            `json:"threadId"`
				Items    []json.RawMessage `json:"items"`
			}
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
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: t.TempDir(),
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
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
