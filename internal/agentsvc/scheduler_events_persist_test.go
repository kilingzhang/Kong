//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"testing"
)

func TestSchedulerEventsPersistAcrossServiceRestartAndHydrate(t *testing.T) {
	stateDir := t.TempDir()
	projRoot := t.TempDir()

	svc1, err := New(Options{StateDir: stateDir, Version: "test"})
	if err != nil {
		t.Fatalf("New(1): %v", err)
	}
	proj, _, err := svc1.AddProject("GoalPersistProj", projRoot)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc1.CreateSession(proj.ID, "Goal Testing", "gemini-4-hydrogen", "high")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, err := svc1.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.UserSelection.Driver = agentproto.DriverACP
		st.UserSelection.ProviderInstanceID = "acp:antigravity"
	}); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	// Simulate real /goal lifecycle:
	// 1. goal_set emitted just before Turn 1 starts (TargetTurnID empty).
	svc1.EmitSchedulerEvent(sess.ID, agentproto.SchedulerEventMeta{
		Module:      "goal",
		EventKind:   "goal_set",
		Title:       "Goal activated",
		Detail:      "Goal (Status: active | Turns: 0): 测试下 goal",
		CreatedAtMs: 1000,
	})
	// 2. Turn 1 persisted with StartPrompt, command, and final assistant text.
	svc1.saveLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID, PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "agy-thr-goal-1",
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:        "turn-1",
				Status:        "completed",
				StartedAtMs:   1050,
				CompletedAtMs: 2500,
				Items: []agentproto.TurnItem{
					{ID: "u-1", Kind: "user", Text: "Active goal set. Begin working toward the objective and call goal_complete({summary, evidence}) once verified: 测试下 goal", StartedAtMs: 1050, CompletedAtMs: 1050, Status: "completed"},
					{ID: "cmd-1", Kind: "command", Command: "git status --short", StartedAtMs: 1200, CompletedAtMs: 1500, Status: "completed"},
					{ID: "a-1", Kind: "assistant", Text: "已完成 goal 功能测试。", StartedAtMs: 2200, CompletedAtMs: 2500, Status: "completed"},
				},
			},
		},
	})
	// 3. goal_completed emitted mid-turn (after command, before final assistant reply).
	svc1.EmitSchedulerEvent(sess.ID, agentproto.SchedulerEventMeta{
		Module:       "goal",
		EventKind:    "goal_completed",
		Title:        "Goal completed",
		Detail:       "Summary: 已完成验证\nEvidence: git status 退出码 0",
		TargetTurnID: "turn-1",
		CreatedAtMs:  1900,
	})
	_ = svc1.Close()

	// Simulate full daemon/app restart by opening a fresh Service on the same StateDir.
	svc2, err := New(Options{StateDir: stateDir, Version: "test"})
	if err != nil {
		t.Fatalf("New(2): %v", err)
	}
	defer func() { _ = svc2.Close() }()

	hyd, err := svc2.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession after restart: %v", err)
	}
	if len(hyd.Turns) != 1 {
		t.Fatalf("expected 1 hydrated turn, got %d", len(hyd.Turns))
	}
	items := hyd.Turns[0].Items
	wantKinds := []string{"user", "scheduler_event", "command", "scheduler_event", "assistant"}
	if len(items) != len(wantKinds) {
		t.Fatalf("expected %d chronological items %v, got %d: %+v", len(wantKinds), wantKinds, len(items), items)
	}
	for i, want := range wantKinds {
		if items[i].Kind != want {
			t.Fatalf("item[%d] kind=%q, want %q (all=%+v)", i, items[i].Kind, want, items)
		}
	}
	if items[1].SchedulerEvent == nil || items[1].SchedulerEvent.EventKind != "goal_set" {
		t.Fatalf("expected item[1] goal_set metadata, got %+v", items[1].SchedulerEvent)
	}
	if items[3].SchedulerEvent == nil || items[3].SchedulerEvent.EventKind != "goal_completed" {
		t.Fatalf("expected item[3] goal_completed metadata, got %+v", items[3].SchedulerEvent)
	}
}

func TestRetiredPluginCardsAreDroppedOnLoad(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir(), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	proj, _, err := svc.AddProject("Cards", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := svc.CreateSession(proj.ID, "Old chat", "", "")
	if err != nil {
		t.Fatal(err)
	}
	raw := `[{"id":"card","turn_id":"t1","meta":{"module":"extension","event_kind":"card","title":"Old card"},"item":{"id":"card","kind":"card"}},` +
		`{"id":"goal","turn_id":"t1","meta":{"module":"goal","event_kind":"goal_set","title":"Goal activated"}}]`
	if err := svc.db.PutEngineSessionState("scheduler_events", schedulerEventsSessionKey(session.ID), raw, 1); err != nil {
		t.Fatal(err)
	}
	records := svc.loadPersistedSchedulerEvents(session.ID)
	if len(records) != 1 || records[0].ID != "goal" {
		t.Fatalf("want only the goal event, got %+v", records)
	}
}
