//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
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
				kind:   agentproto.TurnItemSourceExtensionEvent,
				prompt: agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceExtensionEvent, Title: "Review", Detail: "artideck", Body: "Approved"}),
				title:  "Review",
			},
			{
				kind:   agentproto.TurnItemSourceSchedulerRelay,
				prompt: agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSchedulerRelay, Title: "Swarm update", Detail: "swarm", Body: "All done"}),
				title:  "Swarm update",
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

	if _, _, err := svc.StartTurnWithOptions(context.Background(), target.ID, "Long running turn", agentproto.TurnOptions{SkipTranslation: true}); err != nil {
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
