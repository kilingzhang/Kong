package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	settingsui "kong/internal/ui/settings"
)

// enableCodexDiagStateForTest points diagnostics at an isolated state dir and
// turns client log collection on, returning the state dir and client.log path.
func enableAgentDiagStateForTest(t *testing.T, a *app) (string, string) {
	t.Helper()
	stateDir := t.TempDir()
	t.Setenv("KONG_STATE_DIR", stateDir)
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(stateDir, "preferences.json"))
	a.server.Cfg.StateDir = stateDir
	a.prefs.Developer.Enabled = true
	a.shell().SyncDiagnosticsCollection()
	t.Cleanup(a.shell().CloseDiagnostics)
	return stateDir, filepath.Join(stateDir, "diagnostics", "client.log")
}

// enableCodexDiagForTest points diagnostics at an isolated state dir and turns
// client log collection on, returning the client.log path.
func enableAgentDiagForTest(t *testing.T, a *app) string {
	t.Helper()
	_, logPath := enableAgentDiagStateForTest(t, a)
	return logPath
}

func readAgentDiagLog(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read diagnostics log: %v", err)
	}
	return string(data)
}

func TestAgentViewDiagnosticsRecordShrinkAndMissingAnswer(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	logPath := enableAgentDiagForTest(t, a)

	// Seed a richer in-memory view, then apply a sparse backend hydration: the
	// view shrinks and that must be recorded so a vanishing transcript can be
	// explained from the bundle.
	sv := a.chatCtrl().State.EnsureSessionView("sess-diag")
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Text: "hi"},
		{ID: "t1", TurnID: "turn-1", Kind: "thought", ThoughtSummary: "thinking"},
		{ID: "c1", TurnID: "turn-1", Kind: "command", Command: "ls"},
	}
	sv.ItemByID = map[string]*chat.AgentRenderItem{"u1": sv.Items[0], "t1": sv.Items[1], "c1": sv.Items[2]}

	diagSess := agentproto.Session{ID: "sess-diag", Status: "idle"}
	diagSess.SetActiveNativeThreadID("thr-diag")
	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: diagSess,
		Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-1",
			Status: "completed",
			Items:  []agentproto.TurnItem{{ID: "u1", Kind: "user", Text: "hi"}},
		}},
	})

	// A completed turn with items but no final answer is the exact signature of
	// the "Worked for Ns and nothing rendered" report.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:       "turn_completed",
		SessionID:  "sess-diag",
		ThreadID:   "thr-diag",
		TurnID:     "turn-1",
		Status:     "completed",
		DurationMs: 2000,
	})

	logText := readAgentDiagLog(t, logPath)
	for _, want := range []string{
		`"event":"view_hydrated"`,
		`"event":"view_shrank"`,
		`"shrink":true`,
		`"before_items":3`,
		`"backend_items":1`,
		`"event":"turn_completed"`,
		`"event":"turn_answer_missing"`,
		`"turn_has_answer":false`,
	} {
		if !strings.Contains(logText, want) {
			t.Fatalf("diagnostics log missing %s:\n%s", want, logText)
		}
	}
}

func TestAgentViewDiagnosticsSkipAnswerMissingWhenAnswerArrives(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	logPath := enableAgentDiagForTest(t, a)

	sv := a.chatCtrl().State.EnsureSessionView("sess-ok")
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Text: "hi"},
		{ID: "t1", TurnID: "turn-1", Kind: "thought", ThoughtSummary: "thinking"},
		{ID: "a1", TurnID: "turn-1", Kind: "assistant", Text: "done", Status: "completed", Completed: true},
	}
	sv.ItemByID = map[string]*chat.AgentRenderItem{"u1": sv.Items[0], "t1": sv.Items[1], "a1": sv.Items[2]}

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:       "turn_completed",
		SessionID:  "sess-ok",
		ThreadID:   "thr-ok",
		TurnID:     "turn-1",
		Status:     "completed",
		DurationMs: 1200,
	})

	logText := readAgentDiagLog(t, logPath)
	if !strings.Contains(logText, `"turn_has_answer":true`) {
		t.Fatalf("expected turn_has_answer in diagnostics:\n%s", logText)
	}
	if strings.Contains(logText, `"event":"turn_answer_missing"`) {
		t.Fatalf("turn with an answer must not be flagged missing:\n%s", logText)
	}
}

func TestAgentTraceRenderDiagDedupesByDecision(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	logPath := enableAgentDiagForTest(t, a)

	sv := a.chatCtrl().State.EnsureSessionView("sess-render")
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Text: "hi"},
		{ID: "c1", TurnID: "turn-1", Kind: "command", Command: "ls", Completed: true, Status: "completed"},
	}
	seg := chat.AgentTurnSegment{TurnID: "turn-1", TraceItems: sv.Items[1:]}
	groups := chat.BuildAgentTimelineGroups(seg.TraceItems)
	sum := chat.AnalyzeAgentTurnTrace(sv, seg)

	// Rendering is called every frame; identical decisions must log once.
	for range 5 {
		a.chatCtrl().RecordAgentTraceRenderDiag(chat.AgentTraceDiagArgs{SessionID: "sess-render", Sv: sv, TraceKey: "turn-1", Seg: seg, Groups: groups, Sum: sum})
	}
	first := strings.Count(readAgentDiagLog(t, logPath), `"event":"turn_trace"`)
	if first != 1 {
		t.Fatalf("expected one turn_trace entry for an unchanged render decision, got %d", first)
	}

	// A changed decision (the answer arrives) writes one more entry.
	seg.AnswerItem = &chat.AgentRenderItem{ID: "a1", TurnID: "turn-1", Kind: "assistant", Text: "done", Status: "completed", Completed: true}
	a.chatCtrl().RecordAgentTraceRenderDiag(chat.AgentTraceDiagArgs{SessionID: "sess-render", Sv: sv, TraceKey: "turn-1", Seg: seg, Groups: groups, Sum: sum})
	second := strings.Count(readAgentDiagLog(t, logPath), `"event":"turn_trace"`)
	if second != 2 {
		t.Fatalf("expected a second turn_trace entry after the decision changed, got %d", second)
	}

	// Items added to a later turn must NOT invalidate an earlier settled turn's
	// trace signature or re-log turn_trace on every streaming update.
	sv.Items = append(sv.Items, &chat.AgentRenderItem{ID: "u2", TurnID: "turn-2", Kind: "user", Text: "next"})
	sv.Items = append(sv.Items, &chat.AgentRenderItem{ID: "c2", TurnID: "turn-2", Kind: "command", Command: "pwd"})
	a.chatCtrl().RecordAgentTraceRenderDiag(chat.AgentTraceDiagArgs{SessionID: "sess-render", Sv: sv, TraceKey: "turn-1", Seg: seg, Groups: groups, Sum: sum})
	third := strings.Count(readAgentDiagLog(t, logPath), `"event":"turn_trace"`)
	if third != 2 {
		t.Fatalf("expected unchanged earlier turn not to re-log when later turns grow sv.Items, got %d", third)
	}
}

func TestAgentRunningToolDiagnostics(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	logPath := enableAgentDiagForTest(t, a)

	sessID := "sess-tool-diag"
	sv := a.chatCtrl().State.EnsureSessionView(sessID)
	sv.Status = "running"
	sv.ActiveTurnID = "t1"

	started := func(itemID, kind, command string) {
		a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
			Type:      "item_started",
			SessionID: sessID,
			TurnID:    "t1",
			ItemID:    itemID,
			Status:    kind,
			Item:      &agentproto.TurnItem{ID: itemID, Kind: kind, Command: command, Status: "inProgress"},
		})
	}
	started("cmd-1", "command", "rg needles ~/dev")
	started("th-1", "thought", "")

	logText := readAgentDiagLog(t, logPath)
	if !strings.Contains(logText, `"event":"tools_running_on_model_step"`) {
		t.Fatalf("expected model step running-tools entry:\n%s", logText)
	}
	for _, want := range []string{`"running_count":1`, `"id":"cmd-1"`, `"first_report":true`, `"step_kind":"thought"`} {
		if !strings.Contains(logText, want) {
			t.Fatalf("missing %s in diagnostics:\n%s", want, logText)
		}
	}

	// The completion arrives later: the log records how long the row had been
	// reported, which separates a delayed event from a long background run.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sessID,
		TurnID:    "t1",
		ItemID:    "cmd-1",
		Status:    "command",
		Item:      &agentproto.TurnItem{ID: "cmd-1", Kind: "command", Command: "rg needles ~/dev", Status: "completed"},
	})
	logText = readAgentDiagLog(t, logPath)
	for _, want := range []string{`"event":"tool_completed_after_model_step"`, `"item_id":"cmd-1"`, `"previous_status":"running"`, `"reported_ms":`} {
		if !strings.Contains(logText, want) {
			t.Fatalf("missing %s in diagnostics:\n%s", want, logText)
		}
	}

	// A row that never completes is recorded at turn end before the settle pass.
	started("cmd-2", "command", "find /")
	started("th-2", "thought", "")
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sessID,
		TurnID:    "t1",
		ItemID:    "u-steer",
		Status:    "user",
		Phase:     "steer",
		Text:      "check the other directory too",
		Item:      &agentproto.TurnItem{ID: "u-steer", Kind: "user", Phase: "steer", Text: "check the other directory too", Status: "completed"},
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:       "turn_completed",
		SessionID:  sessID,
		TurnID:     "t1",
		Status:     "completed",
		DurationMs: 5000,
	})
	logText = readAgentDiagLog(t, logPath)
	for _, want := range []string{`"event":"steer_applied"`, `"running_tools":1`, `"event":"tools_unsettled_at_turn_end"`, `"id":"cmd-2"`, `"leftovers"`} {
		if !strings.Contains(logText, want) {
			t.Fatalf("missing %s in diagnostics:\n%s", want, logText)
		}
	}
}

func TestSettledBackgroundCommandDoesNotRemainGhostRunning(t *testing.T) {
	a := newApp()
	sessID := "sess-bg-ghost"
	a.chatCtrl().State.Index = agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{
			{
				ID:                  sessID,
				UserSelection:       agentproto.ExecutionProfile{Driver: agentproto.DriverACP, ProviderInstanceID: "acp:antigravity"},
				Status:              "running",
				BackgroundTaskCount: 1,
			},
		},
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: sessID,
		TurnID:    "t1",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: sessID,
		TurnID:    "t1",
		ItemID:    "cmd-bg-1",
		Status:    "command",
		Item:      &agentproto.TurnItem{ID: "cmd-bg-1", Kind: "command", Command: "keel-browser", Status: "running"},
	})
	// Later model step marks cmd-bg-1 as background-running.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: sessID,
		TurnID:    "t1",
		ItemID:    "th-1",
		Status:    "thought",
		Item:      &agentproto.TurnItem{ID: "th-1", Kind: "thought", Status: "running"},
	})
	sv := a.chatCtrl().State.Sessions[sessID]
	if sv == nil {
		t.Fatal("expected session view")
	}
	it := sv.LookupRenderItem("t1", "cmd-bg-1")
	if it == nil || !chat.AgentItemBackgroundRunning(it) {
		t.Fatalf("expected cmd-bg-1 to be background-running before turn_completed, got %+v", it)
	}

	// turn_completed carries authoritative TurnItems with cmd-bg-1 already settled to "interrupted".
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: sessID,
		TurnID:    "t1",
		Status:    "completed",
		TurnItems: []agentproto.TurnItem{
			{ID: "cmd-bg-1", Kind: "command", Command: "keel-browser", Status: "interrupted"},
			{ID: "th-1", Kind: "thought", Status: "completed"},
		},
	})
	if !it.Completed || it.Status != "interrupted" || it.Background || chat.AgentItemBackgroundRunning(it) {
		t.Fatalf("expected cmd-bg-1 settled cleanly on turn_completed TurnItems, got completed=%v status=%q bg=%v bgRunning=%v",
			it.Completed, it.Status, it.Background, chat.AgentItemBackgroundRunning(it))
	}

	// Also verify finalizeAgentStaleTurnItemsForSession clears orphaned background commands
	// when an Antigravity session is idle with BackgroundTaskCount == 0.
	orphan := &chat.AgentRenderItem{
		ID:         "cmd-bg-orphan",
		TurnID:     "t0",
		Kind:       "command",
		Status:     "running",
		Background: true,
		Completed:  false,
	}
	sv.Items = append(sv.Items, orphan)
	sv.IndexRenderItem(orphan)
	if !chat.FinalizeAgentStaleTurnItemsForSession(sv, agentproto.Session{
		ID:                  sessID,
		UserSelection:       agentproto.ExecutionProfile{Driver: agentproto.DriverACP, ProviderInstanceID: "acp:antigravity"},
		Status:              "idle",
		BackgroundTaskCount: 0,
	}) {
		t.Fatal("expected finalizeAgentStaleTurnItemsForSession to settle orphaned background command")
	}
	if !orphan.Completed || orphan.Background || chat.AgentItemBackgroundRunning(orphan) {
		t.Fatalf("expected orphaned background command settled, got %+v", orphan)
	}
}

func stSize(st os.FileInfo) int64 {
	if st == nil {
		return -1
	}
	return st.Size()
}

func TestLogsSettingsClearButtonClearsLogs(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	_, logPath := enableAgentDiagStateForTest(t, a)

	a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	tt := testpreview.NewTester(t, a.settingsView, 900, 580)
	tt.Frame()
	var btn ui.AccessInfo
	ok := false
	for range 6 {
		info, found := tt.AccessByRole(ui.RoleButton, "Clear Logs")
		if found && info.Bounds.Y >= 40 && info.Bounds.Y+info.Bounds.H <= 575 {
			btn, ok = info, true
			break
		}
		tt.Scroll(500, 300, 0, 500)
		tt.Frame()
	}
	if !ok {
		t.Fatalf("missing Clear Logs button in Logs & Diagnostics; texts=%v", tt.Texts())
	}
	tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
	tt.Frame()

	logText := readAgentDiagLog(t, logPath)
	if !strings.Contains(logText, `"event":"logs_cleared"`) {
		t.Fatalf("Clear Logs button did not clear logs:\n%s", logText)
	}
}
