//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func TestSystemEventNormalizationAndLocalHistoryDedup(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	wakePrompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:            agentproto.TurnItemSourceSessionWake,
		Status:          agentproto.SubagentStatusCompleted,
		Title:           "Mobile WT2",
		SourceSessionID: "sess-wt2",
		Detail:          agentproto.SubagentStatusCompleted,
		Body:            "Implemented thread nav cleanly.",
	})
	wtPrompt := FormatWorktreeHandoffPrompt("feat/mobile", "/tmp/wt/mobile", "Continue in worktree")

	t.Run("steered_system_and_worktree_events_normalize", func(t *testing.T) {
		steeredWake := agentproto.TurnItem{
			ID:    "steer-wake",
			Kind:  "user",
			Phase: "steer",
			Text:  wakePrompt,
		}
		svc.DecorateTurnItemAttribution("sess-1", "turn-1", &steeredWake)
		if steeredWake.Kind != agentproto.TurnItemKindNotification ||
			steeredWake.Source != agentproto.TurnItemSourceSessionWake ||
			steeredWake.Phase != "" ||
			steeredWake.Text != "Mobile WT2" ||
			steeredWake.Query != "sess-wt2" {
			t.Fatalf("expected steered session_wake normalized with empty Phase, got %+v", steeredWake)
		}

		steeredWT := agentproto.TurnItem{
			ID:    "steer-wt",
			Kind:  "user",
			Phase: "steer",
			Text:  wtPrompt,
		}
		svc.ApplyTrackedItemMeta("sess-1", "turn-1", "", &steeredWT)
		if steeredWT.Kind != agentproto.TurnItemKindNotification ||
			steeredWT.Source != agentproto.TurnItemSourceWorktreeHandoff ||
			steeredWT.Phase != "" ||
			steeredWT.Text != "feat/mobile" {
			t.Fatalf("expected steered worktree_handoff normalized with empty Phase, got %+v", steeredWT)
		}

		hyd := agentproto.HydrateResult{
			Session: agentproto.Session{ID: "sess-1"},
			Turns: []agentproto.HydrateTurn{{
				TurnID: "turn-1",
				Items: []agentproto.TurnItem{
					{ID: "u-primary", Kind: "user", Text: "Parent prompt"},
					{ID: "u-steered", Kind: "user", Phase: "steer", Text: wakePrompt},
				},
			}},
		}
		svc.DecorateHydrateResultAttribution(&hyd)
		gotSteer := hyd.Turns[0].Items[1]
		if gotSteer.Kind != agentproto.TurnItemKindNotification || gotSteer.Phase != "" || gotSteer.Source != agentproto.TurnItemSourceSessionWake {
			t.Fatalf("expected hydrated steered item normalized, got %+v", gotSteer)
		}
	})

	t.Run("local_history_snapshot_no_duplicate_on_system_event_sources", func(t *testing.T) {
		sources := []struct {
			kind   string
			prompt string
			title  string
		}{
			{
				kind:   agentproto.TurnItemSourceSessionWake,
				prompt: wakePrompt,
				title:  "Mobile WT2",
			},
			{
				kind:   agentproto.TurnItemSourceSessionMessage,
				prompt: agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSessionMessage, Title: "Sibling", SourceSessionID: "sess-sib", Body: "Ping"}),
				title:  "Sibling",
			},
			{
				kind:   agentproto.TurnItemSourceSchedulerRelay,
				prompt: agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSchedulerRelay, Title: "Goal update", Detail: "goal", Body: "All done"}),
				title:  "Goal update",
			},
		}
		for _, tc := range sources {
			tr := &activeTurnTracking{prompt: tc.prompt, startedAtMs: 1000}
			ev := agentproto.SessionEvent{
				TurnID: "turn-sys-" + tc.kind,
				Status: "completed",
				TurnItems: []agentproto.TurnItem{
					{
						ID:     "u-live",
						Kind:   agentproto.TurnItemKindNotification,
						Source: tc.kind,
						Text:   tc.title,
						Status: agentproto.SubagentStatusCompleted,
					},
					{ID: "a-live", Kind: "assistant", Text: "Acknowledged."},
				},
			}
			if tc.kind == agentproto.TurnItemSourceSessionWake {
				ev.TurnItems[0].Query = "sess-wt2"
			} else if tc.kind == agentproto.TurnItemSourceSessionMessage {
				ev.TurnItems[0].Query = "sess-sib"
			}
			snap, built := svc.buildCompletedProviderTurnSnapshot("sess-sys", agentproto.Session{ID: "sess-sys"}, ev, tr)
			if !built || snap == nil || len(snap.Items) != 2 {
				t.Fatalf("%s: expected 2 items without duplicate primary item, got %+v", tc.kind, snap)
			}
			if snap.Items[0].Kind != agentproto.TurnItemKindNotification || snap.Items[0].Source != tc.kind {
				t.Fatalf("%s: unexpected first item %+v", tc.kind, snap.Items[0])
			}
		}

		// Also verify trackedSteers normalize and deduplicate when persistence runs.
		trSteer := &activeTurnTracking{
			prompt: "Parent human turn",
			steeredUsers: []agentproto.TurnItem{{
				ID:    "steer-item-1",
				Kind:  "user",
				Phase: "steer",
				Text:  wakePrompt,
			}},
		}
		snap, built := svc.buildCompletedProviderTurnSnapshot("sess-steer", agentproto.Session{ID: "sess-steer"}, agentproto.SessionEvent{
			TurnID: "turn-steer",
			Status: "completed",
			TurnItems: []agentproto.TurnItem{
				{ID: "u-human", Kind: "user", Text: "Parent human turn"},
				{ID: "a-reply", Kind: "assistant", Text: "Handled wake."},
			},
		}, trSteer)
		if !built || snap == nil || len(snap.Items) != 3 {
			t.Fatalf("expected 3 items with normalized steer notification, got %+v", snap)
		}
		if snap.Items[2].Kind != agentproto.TurnItemKindNotification || snap.Items[2].Phase != "" || snap.Items[2].Source != agentproto.TurnItemSourceSessionWake {
			t.Fatalf("expected trackedSteer normalized to notification, got %+v", snap.Items[2])
		}
	})
}

func TestSystemEventChannelSeparationAndDrain(t *testing.T) {
	var evMu sync.Mutex
	var events []agentproto.SessionEvent
	svc, err := New(Options{
		StateDir: t.TempDir(),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	drv := &crossEngineSteerMockDriver{name: agentproto.DriverClaude}
	svc.RegisterDriver(drv)
	proj, _, err := svc.AddProject("SysEventChan", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	caller, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Worker Session",
		Engine:      agentproto.EngineClaude,
		Model:       "claude-sonnet-4-5",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateSession caller: %v", err)
	}
	target, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Coordinator Session",
		Engine:      agentproto.EngineClaude,
		Model:       "claude-sonnet-4-5",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateSession target: %v", err)
	}

	if _, _, err := svc.StartTurnWithOptions(context.Background(), target.ID, "Long running turn", agentproto.TurnOptions{Translation: agentproto.TranslationSkip}); err != nil {
		t.Fatalf("StartTurn target: %v", err)
	}
	waitUntilWake(t, 2*time.Second, func() bool {
		drv.mu.Lock()
		defer drv.mu.Unlock()
		return drv.activeSessions[target.ID] != nil
	}, "target turn did not start")

	rawResp, err := svc.HandleSessionSendMCP(context.Background(), caller.ID, json.RawMessage(`{"session_id":"`+target.ID+`","action":"message","prompt":"Finished task X"}`))
	if err != nil {
		t.Fatalf("HandleSessionSendMCP: %v", err)
	}
	var sendRes struct {
		Dispatched bool `json:"dispatched"`
		QueueLen   int  `json:"queue_len"`
	}
	if err := json.Unmarshal(rawResp, &sendRes); err != nil || sendRes.Dispatched || sendRes.QueueLen != 1 {
		t.Fatalf("unexpected HandleSessionSendMCP response: %s (%v)", string(rawResp), err)
	}

	if q := svc.QueuedTurns(target.ID); len(q) != 0 {
		t.Fatalf("expected user QueuedTurns empty when system message pending, got %+v", q)
	}
	pending := svc.PendingSystemEvents(target.ID)
	if len(pending) != 1 {
		t.Fatalf("expected 1 PendingSystemEvent, got %+v", pending)
	}
	if pending[0].Kind != agentproto.TurnItemSourceSessionMessage ||
		pending[0].SourceSessionID != caller.ID ||
		pending[0].Title != "Worker Session" ||
		pending[0].Body != "Finished task X" ||
		strings.Contains(pending[0].Title, "<kong_system_event>") {
		t.Fatalf("unexpected PendingSystemEvent summary: %+v", pending[0])
	}

	evMu.Lock()
	var sawSysUpdated, sawBadQueueEvent bool
	for _, ev := range events {
		if ev.SessionID != target.ID {
			continue
		}
		if ev.Type == "system_events_updated" && len(ev.PendingSystemEvents) == 1 {
			sawSysUpdated = true
		}
		if ev.Type == "queue_updated" || ev.Type == "queued_turn_dispatched" {
			sawBadQueueEvent = true
		}
	}
	evMu.Unlock()
	if !sawSysUpdated || sawBadQueueEvent {
		t.Fatalf("expected system_events_updated without queue_updated/queued_turn_dispatched (sawSysUpdated=%v, sawBadQueueEvent=%v)", sawSysUpdated, sawBadQueueEvent)
	}

	drv.mu.Lock()
	ps := drv.activeSessions[target.ID]
	drv.mu.Unlock()
	ps.finishTurn("completed")

	waitUntilWake(t, 2*time.Second, func() bool {
		drv.mu.Lock()
		n := len(drv.startedPrompts)
		drv.mu.Unlock()
		return n >= 2 && len(svc.PendingSystemEvents(target.ID)) == 0
	}, "expected pending system event to drain and clear")
}

func TestSystemEventBatchDrainAndRestore(t *testing.T) {
	t.Run("parallel_wakes_drain_into_single_turn_and_normalize_multi_row", func(t *testing.T) {
		svc, err := New(Options{StateDir: t.TempDir()})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = svc.Close() }()

		drv := &crossEngineSteerMockDriver{name: agentproto.DriverClaude}
		svc.RegisterDriver(drv)
		proj, _, err := svc.AddProject("BatchWake", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Batch Parent",
			Engine:      agentproto.EngineClaude,
			Model:       "claude-sonnet-4-5",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession parent: %v", err)
		}

		if _, _, err := svc.StartTurnWithOptions(context.Background(), parent.ID, "Parent busy turn", agentproto.TurnOptions{Translation: agentproto.TranslationSkip}); err != nil {
			t.Fatalf("StartTurn parent: %v", err)
		}
		waitUntilWake(t, 2*time.Second, func() bool {
			drv.mu.Lock()
			defer drv.mu.Unlock()
			return drv.activeSessions[parent.ID] != nil
		}, "parent turn did not start")

		// Wake watchers (a bot's sessions report back this way); asks are
		// grouped by the asking turn instead (TestAsksSentTogetherWakeOnce).
		var childIDs []string
		for _, title := range []string{"Child 1", "Child 2", "Child 3"} {
			child, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
				ProjectID: proj.ID,
				Title:     title,
				Engine:    agentproto.EngineClaude,
				Model:     "claude-sonnet-4-5",
				Lineage:   &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: parent.ID, WakeParentSessionID: parent.ID},
			})
			if err != nil {
				t.Fatalf("CreateSession %s: %v", title, err)
			}
			svc.registerSessionWakeOnDone(child.ID, "", parent.ID, title)
			if _, _, err := svc.StartTurnWithOptions(context.Background(), child.ID, "Work", agentproto.TurnOptions{Translation: agentproto.TranslationSkip}); err != nil {
				t.Fatalf("StartTurn %s: %v", title, err)
			}
			childIDs = append(childIDs, child.ID)
		}

		waitUntilWake(t, 2*time.Second, func() bool {
			drv.mu.Lock()
			defer drv.mu.Unlock()
			for _, cid := range childIDs {
				if drv.activeSessions[cid] == nil {
					return false
				}
			}
			return true
		}, "child turns did not start")

		drv.mu.Lock()
		parentPS := drv.activeSessions[parent.ID]
		drv.mu.Unlock()

		for idx, cid := range childIDs {
			drv.mu.Lock()
			cps := drv.activeSessions[cid]
			drv.mu.Unlock()
			cps.finishTurn("completed")
			wantCount := idx + 1
			waitUntilWake(t, 2*time.Second, func() bool {
				return len(svc.PendingSystemEvents(parent.ID)) == wantCount
			}, "expected wake event enqueued sequentially")
		}

		parentPS.finishTurn("completed")
		waitUntilWake(t, 3*time.Second, func() bool {
			if len(svc.PendingSystemEvents(parent.ID)) != 0 {
				return false
			}
			for _, cid := range childIDs {
				c, _, ok := svc.FindSession(cid)
				if !ok || c.Lineage.WakeParentSessionID != "" {
					return false
				}
			}
			drv.mu.Lock()
			defer drv.mu.Unlock()
			return len(drv.startedPrompts) == 5
		}, "expected 3 pending wakes to drain in a single batched turn")

		drv.mu.Lock()
		batchedPrompt := drv.startedPrompts[4]
		drv.mu.Unlock()
		for _, title := range []string{"Child 1", "Child 2", "Child 3"} {
			if !strings.Contains(batchedPrompt, "title: "+title) {
				t.Fatalf("expected batched wakeup prompt to contain %q, got:\n%s", title, batchedPrompt)
			}
		}

		item := agentproto.TurnItem{ID: "u-batch", Kind: "user", Text: batchedPrompt}
		svc.DecorateTurnItemAttribution(parent.ID, "turn-batch", &item)
		if item.Kind != agentproto.TurnItemKindNotification || len(item.SystemEvents) != 3 {
			t.Fatalf("expected batched item normalized with 3 SystemEvents, got kind=%q count=%d item=%+v", item.Kind, len(item.SystemEvents), item)
		}
		if item.SystemEvents[0].Title != "Child 1" || item.SystemEvents[1].Title != "Child 2" || item.SystemEvents[2].Title != "Child 3" {
			t.Fatalf("unexpected batched SystemEvents order/titles: %+v", item.SystemEvents)
		}
	})

	t.Run("incompatible_worktree_handoff_and_override_stay_unmerged", func(t *testing.T) {
		svc, err := New(Options{StateDir: t.TempDir()})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = svc.Close() }()

		proj, _, err := svc.AddProject("BatchCompat", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Compat Sess",
			Engine:      agentproto.EngineClaude,
			Model:       "claude-sonnet-4-5",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		svc.queue.queueMu.Lock()
		svc.queue.pendingSysEvents[sess.ID] = []pendingSystemEventRecord{
			{
				Event:  agentproto.PendingSystemEvent{ID: "e1", Kind: agentproto.TurnItemSourceSessionWake, Title: "W1"},
				Prompt: agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSessionWake, Title: "W1", Body: "B1"}),
			},
			{
				Event:  agentproto.PendingSystemEvent{ID: "e2", Kind: agentproto.TurnItemSourceSessionWake, Title: "W2"},
				Prompt: agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSessionWake, Title: "W2", Body: "B2"}),
			},
			{
				Event:  agentproto.PendingSystemEvent{ID: "e3", Kind: agentproto.TurnItemSourceWorktreeHandoff, Title: "wt/branch"},
				Prompt: FormatWorktreeHandoffPrompt("wt/branch", "/tmp/wt", "Resume"),
			},
		}
		batch, _, _, _, ok, popErr := svc.popNextDrainCandidateLocked(sess.ID)
		remaining := len(svc.queue.pendingSysEvents[sess.ID])
		svc.queue.queueMu.Unlock()
		if popErr != nil || !ok || len(batch) != 2 || remaining != 1 {
			t.Fatalf("expected 2 compatible events popped and 1 worktree_handoff left: ok=%v popErr=%v batch=%d rem=%d", ok, popErr, len(batch), remaining)
		}

		// ProfileOverride prevents batching into an earlier compatible record.
		svc.queue.queueMu.Lock()
		svc.queue.pendingSysEvents[sess.ID] = []pendingSystemEventRecord{
			{
				Event:  agentproto.PendingSystemEvent{ID: "e4", Kind: agentproto.TurnItemSourceSessionWake, Title: "W4"},
				Prompt: agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSessionWake, Title: "W4", Body: "B4"}),
			},
			{
				Event:  agentproto.PendingSystemEvent{ID: "e5", Kind: agentproto.TurnItemSourceSessionWake, Title: "W5"},
				Prompt: agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSessionWake, Title: "W5", Body: "B5"}),
				Opts:   agentproto.TurnOptions{ProfileOverride: &agentproto.ExecutionProfile{Driver: agentproto.DriverCodex}},
			},
		}
		batch2, _, _, _, ok2, _ := svc.popNextDrainCandidateLocked(sess.ID)
		remaining2 := len(svc.queue.pendingSysEvents[sess.ID])
		svc.queue.queueMu.Unlock()
		if !ok2 || len(batch2) != 1 || remaining2 != 1 {
			t.Fatalf("expected ProfileOverride to stop batching: ok=%v batch=%d rem=%d", ok2, len(batch2), remaining2)
		}
	})

	t.Run("failed_batch_drain_restores_all_events_in_order", func(t *testing.T) {
		svc, err := New(Options{StateDir: t.TempDir()})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = svc.Close() }()

		// No driver registered for claude so StartTurnWithOptions fails when draining.
		proj, _, err := svc.AddProject("BatchRestore", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Restore Sess",
			Engine:      agentproto.EngineClaude,
			Model:       "claude-sonnet-4-5",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}

		batch := []pendingSystemEventRecord{
			{
				Event:  agentproto.PendingSystemEvent{ID: "r1", Kind: agentproto.TurnItemSourceSessionWake, Title: "First"},
				Prompt: agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSessionWake, Title: "First", Body: "1"}),
			},
			{
				Event:  agentproto.PendingSystemEvent{ID: "r2", Kind: agentproto.TurnItemSourceSessionWake, Title: "Second"},
				Prompt: agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSessionWake, Title: "Second", Body: "2"}),
			},
		}
		restRec := pendingSystemEventRecord{
			Event:  agentproto.PendingSystemEvent{ID: "r3", Kind: agentproto.TurnItemSourceSessionWake, Title: "Third"},
			Prompt: agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSessionWake, Title: "Third", Body: "3"}),
		}
		svc.queue.queueMu.Lock()
		svc.queue.pendingSysEvents[sess.ID] = []pendingSystemEventRecord{restRec}
		svc.queue.queueMu.Unlock()

		_, _, drainErr := svc.drainPendingSystemEvents(sess.ID, sess, batch, []pendingSystemEventRecord{restRec})
		if drainErr == nil {
			t.Fatal("expected drainPendingSystemEvents to fail without registered driver")
		}
		restored := svc.PendingSystemEvents(sess.ID)
		if len(restored) != 3 || restored[0].ID != "r1" || restored[1].ID != "r2" || restored[2].ID != "r3" {
			t.Fatalf("expected original batch order restored ahead of r3, got %+v", restored)
		}
	})

	t.Run("failed_system_drain_keeps_priority_arrival_ahead", func(t *testing.T) {
		svc, err := New(Options{StateDir: t.TempDir()})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = svc.Close() }()

		drv := &crossEngineSteerMockDriver{name: agentproto.DriverClaude, startErr: errors.New("mock start failure")}
		svc.RegisterDriver(drv)
		proj, _, err := svc.AddProject("SysPriorityRestore", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Priority Restore",
			Engine:      agentproto.EngineClaude,
			Model:       "claude-sonnet-4-5",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}

		normalPrompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
			Kind: agentproto.TurnItemSourceSessionMessage, Title: "normal", Body: "normal-body",
		})
		if _, _, err := svc.enqueuePendingSystemEvent(sess.ID, normalPrompt, agentproto.TurnOptions{Translation: agentproto.TranslationSkip}, false, nil); err != nil {
			t.Fatalf("enqueue normal: %v", err)
		}

		var once sync.Once
		drv.onOpenHook = func() {
			once.Do(func() {
				priorityPrompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
					Kind: agentproto.TurnItemSourceSessionMessage, Title: "priority", Body: "priority-body",
				})
				if _, _, err := svc.enqueuePendingSystemEvent(sess.ID, priorityPrompt, agentproto.TurnOptions{Translation: agentproto.TranslationSkip}, true, nil); err != nil {
					t.Errorf("enqueue priority during failing start: %v", err)
				}
			})
		}

		svc.DrainNextQueuedTurn(sess.ID)

		restored := svc.PendingSystemEvents(sess.ID)
		if len(restored) != 2 || restored[0].Title != "priority" || restored[1].Title != "normal" {
			t.Fatalf("expected priority arrival ahead of the restored batch, got %+v", restored)
		}
	})

	t.Run("failed_user_drain_keeps_priority_arrival_ahead", func(t *testing.T) {
		svc, err := New(Options{StateDir: t.TempDir()})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = svc.Close() }()

		drv := &crossEngineSteerMockDriver{name: agentproto.DriverClaude, startErr: errors.New("mock start failure")}
		svc.RegisterDriver(drv)
		proj, _, err := svc.AddProject("UserPriorityRestore", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Priority Restore",
			Engine:      agentproto.EngineClaude,
			Model:       "claude-sonnet-4-5",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}

		svc.queue.queueMu.Lock()
		svc.queue.queuedBySession[sess.ID] = []agentproto.QueuedTurn{{
			ID: "qturn-normal", Prompt: "normal", SkipTranslation: true,
		}}
		svc.queue.queueMu.Unlock()

		var once sync.Once
		drv.onOpenHook = func() {
			once.Do(func() {
				if _, err := svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{
					SessionID: sess.ID, Prompt: "priority", Priority: true, SkipTranslation: true,
				}); err != nil {
					t.Errorf("enqueue priority during failing start: %v", err)
				}
			})
		}

		svc.DrainNextQueuedTurn(sess.ID)

		restored := svc.QueuedTurns(sess.ID)
		if len(restored) != 2 || restored[0].Prompt != "priority" || !restored[0].Priority || restored[1].Prompt != "normal" {
			t.Fatalf("expected priority arrival ahead of the restored turn, got %+v", restored)
		}
	})
}
