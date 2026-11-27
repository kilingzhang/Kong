package main

import (
	"context"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
)

func TestAgentMarkBackgroundRunningTools(t *testing.T) {
	sv := &agentSessionView{items: []*agentRenderItem{
		{ID: "cmd-1", Kind: "command", TurnID: "t1", Status: "running"},
		{ID: "cmd-done", Kind: "command", TurnID: "t1", Status: "completed", Completed: true},
		{ID: "cmd-other", Kind: "command", TurnID: "t2", Status: "running"},
		{ID: "thought", Kind: "thought", TurnID: "t1", Status: "running"},
	}}
	if !markAgentBackgroundRunningTools(sv, "t1") {
		t.Fatal("expected running command of the turn to be marked")
	}
	if !sv.items[0].Background {
		t.Fatal("running command of the turn must be background")
	}
	if sv.items[1].Background {
		t.Fatal("completed command must not be marked background")
	}
	if sv.items[2].Background {
		t.Fatal("command from another turn must not be marked background")
	}

	sv2 := &agentSessionView{items: []*agentRenderItem{
		{ID: "a", Kind: "command", TurnID: "t1", Status: "running"},
		{ID: "th", Kind: "thought", TurnID: "t1"},
		{ID: "b", Kind: "command", TurnID: "t1", Status: "running"},
		{ID: "c", Kind: "command", TurnID: "t2", Status: "running"},
		{ID: "ans", Kind: "assistant", TurnID: "t2"},
	}}
	recomputeAgentBackgroundRunningTools(sv2)
	if !sv2.items[0].Background {
		t.Fatal("command followed by a model step must be background")
	}
	if sv2.items[2].Background {
		t.Fatal("command after the last model step of its turn must stay foreground")
	}
	if !sv2.items[3].Background {
		t.Fatal("command followed by an answer of its own turn must be background")
	}
}

func TestAgentBackgroundRunningCommandRow(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.agent.sidebarShelves.workingExpanded = true
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("background-row", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Background row", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)
	tt := newTester(t, a)
	a.bindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydration.hydrated = true
	sv.status = "running"
	sv.activeTurnID = "t1"
	sv.items = []*agentRenderItem{{
		ID: "cmd-bg", TurnID: "t1", Kind: "command", Command: "rg needles /tmp",
		Status: "running", Background: true,
	}}
	a.invalidateAllWindows()
	tt.Frame()

	if _, ok := tt.AccessByRole(ui.RoleButton, "Running rg needles /tmp in background"); !ok {
		t.Fatalf("expected background running label, texts=%v", tt.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "background-01-running-row.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Running rg needles /tmp"); ok {
		t.Fatal("background row must not use the normal running label")
	}

	// Once the process exits, the row returns to the ordinary completed label.
	sv.items[0].Completed = true
	sv.items[0].Status = "completed"
	a.invalidateAllWindows()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "Ran rg needles /tmp"); !ok {
		t.Fatalf("expected completed label after the background command exits, texts=%v", tt.Texts())
	}
}

func TestAgentTurnEndKeepsBackgroundCommandRunning(t *testing.T) {
	a := newApp()
	sv := a.agent.ensureSessionView("sess-bg-turn-end")
	sv.status = "running"
	sv.activeTurnID = "t1"
	sv.items = []*agentRenderItem{
		{ID: "cmd-bg", TurnID: "t1", Kind: "command", Status: "running", Background: true},
		{ID: "cmd-fg", TurnID: "t1", Kind: "command", Status: "running"},
	}
	sv.itemByID = map[string]*agentRenderItem{
		"cmd-bg": sv.items[0],
		"cmd-fg": sv.items[1],
	}
	a.applyAgentSessionEvent(agentsvc.SessionEvent{
		Type:       "turn_completed",
		SessionID:  "sess-bg-turn-end",
		TurnID:     "t1",
		Status:     "completed",
		DurationMs: 4000,
	})
	if sv.itemByID["cmd-bg"].Completed {
		t.Fatal("background command must keep running after the turn ends")
	}
	if !sv.itemByID["cmd-fg"].Completed || sv.itemByID["cmd-fg"].Status != "completed" {
		t.Fatalf("foreground leftover = %+v, want settled completed", sv.itemByID["cmd-fg"])
	}

	// An interrupted turn settles its leftovers, including background rows.
	sv2 := a.agent.ensureSessionView("sess-bg-interrupted")
	sv2.status = "running"
	sv2.activeTurnID = "t2"
	sv2.items = []*agentRenderItem{
		{ID: "cmd-bg", TurnID: "t2", Kind: "command", Status: "running", Background: true},
	}
	sv2.itemByID = map[string]*agentRenderItem{"cmd-bg": sv2.items[0]}
	a.applyAgentSessionEvent(agentsvc.SessionEvent{
		Type:      "turn_completed",
		SessionID: "sess-bg-interrupted",
		TurnID:    "t2",
		Status:    "interrupted",
	})
	if !sv2.itemByID["cmd-bg"].Completed || sv2.itemByID["cmd-bg"].Status != "interrupted" {
		t.Fatalf("interrupted leftover = %+v, want settled interrupted", sv2.itemByID["cmd-bg"])
	}
}

func TestAgentSettledTraceKeepsBackgroundRowVisible(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.agent.sidebarShelves.workingExpanded = true
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("background-summary", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Background summary", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)
	tt := newTester(t, a)
	a.bindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydration.hydrated = true
	sv.status = "idle"
	sv.activeTurnID = ""
	sv.disclosures.turnDurationMs = map[string]int64{"t1": 4000}
	sv.items = []*agentRenderItem{
		{ID: "th", TurnID: "t1", Kind: "thought", ThoughtSummary: "thinking", Status: "completed", Completed: true},
		{ID: "cmd-bg", TurnID: "t1", Kind: "command", Command: "rg needles /tmp", Status: "running", Background: true},
	}
	sv.itemByID = map[string]*agentRenderItem{"th": sv.items[0], "cmd-bg": sv.items[1]}
	a.invalidateAllWindows()
	tt.Frame()

	if !tt.HasText("Worked for 4s") {
		t.Fatalf("expected settled trace summary, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Running rg needles /tmp in background"); !ok {
		t.Fatalf("expected background row under the summary, texts=%v", tt.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "background-02-settled-summary.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
	}

	// Once the process exits, the row folds back into the disclosure.
	sv.items[1].Completed = true
	sv.items[1].Status = "completed"
	a.invalidateAllWindows()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "Running rg needles /tmp in background"); ok {
		t.Fatal("background row must fold away once the process exits")
	}
	if !tt.HasText("Worked for 4s") {
		t.Fatalf("summary must stay after the background command exits, texts=%v", tt.Texts())
	}
}

func TestAgentContinuationTurnPreservesEarlierBackgroundCommand(t *testing.T) {
	a := newApp()
	sv := a.agent.ensureSessionView("sess-bg-continuation")
	sv.status = "idle"
	sv.items = []*agentRenderItem{
		{ID: "cmd-bg-1", TurnID: "t1", Kind: "command", Command: "xcodebuild", Status: "running", Background: true},
		{ID: "cmd-bg-2", TurnID: "t1", Kind: "command", Command: "go test ./...", Status: "running", Background: true},
		{ID: "ans-1", TurnID: "t1", Kind: "assistant", Text: "Waiting on background builds.", Status: "completed", Completed: true},
	}
	sv.itemByID = map[string]*agentRenderItem{
		"cmd-bg-1": sv.items[0],
		"cmd-bg-2": sv.items[1],
		"ans-1":    sv.items[2],
	}

	// Background task #1 completes on its original turn, then an out-of-turn wakeup starts Turn 2
	// while background task #2 is still running.
	a.applyAgentSessionEvent(agentsvc.SessionEvent{
		Type:      "item_completed",
		SessionID: "sess-bg-continuation",
		TurnID:    "t1",
		ItemID:    "cmd-bg-1",
		Status:    "command",
		Item: &agentsvc.TurnItem{
			ID:      "cmd-bg-1",
			Kind:    "command",
			Command: "xcodebuild",
			Status:  "completed",
			Output:  "BUILD SUCCEEDED",
		},
	})
	a.applyAgentSessionEvent(agentsvc.SessionEvent{
		Type:      "turn_started",
		SessionID: "sess-bg-continuation",
		TurnID:    "t2-wakeup",
		Status:    "inProgress",
	})

	if !sv.itemByID["cmd-bg-1"].Completed || sv.itemByID["cmd-bg-1"].Status != "completed" || sv.itemByID["cmd-bg-1"].Output != "BUILD SUCCEEDED" {
		t.Fatalf("expected cmd-bg-1 completed with output, got %+v", sv.itemByID["cmd-bg-1"])
	}
	if sv.itemByID["cmd-bg-2"].Completed || sv.itemByID["cmd-bg-2"].Status != "running" {
		t.Fatalf("starting continuation turn must not mark still-running background cmd-bg-2 interrupted, got %+v", sv.itemByID["cmd-bg-2"])
	}

	// Background task #2 later finishes while Turn 2 is active and updates in place on t1.
	a.applyAgentSessionEvent(agentsvc.SessionEvent{
		Type:      "item_completed",
		SessionID: "sess-bg-continuation",
		TurnID:    "t1",
		ItemID:    "cmd-bg-2",
		Status:    "command",
		Item: &agentsvc.TurnItem{
			ID:      "cmd-bg-2",
			Kind:    "command",
			Command: "go test ./...",
			Status:  "completed",
			Output:  "ok all",
		},
	})
	if !sv.itemByID["cmd-bg-2"].Completed || sv.itemByID["cmd-bg-2"].Status != "completed" || sv.itemByID["cmd-bg-2"].Output != "ok all" {
		t.Fatalf("expected cmd-bg-2 settled cleanly on t1, got %+v", sv.itemByID["cmd-bg-2"])
	}
}

func TestAgentBackgroundTaskSidebarAndComposerBanner(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.agent.sidebarShelves.workingExpanded = true
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("bg-banner-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Release Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	// Mark session idle with 1 active finite background task and an existing TurnStartedAt.
	bgStartMs := time.Now().Add(-12 * time.Minute).UnixMilli()
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == sess.ID {
			snap.Sessions[i].Status = "idle"
			snap.Sessions[i].MessageCount = 1
			snap.Sessions[i].BackgroundTaskCount = 1
			snap.Sessions[i].TurnStartedAt = &bgStartMs
		}
	}
	tt := newTester(t, a)
	a.bindActivePaneToSession(sess.ID)
	a.applyAgentIndex(snap)
	// A turn_completed -> setAgentSessionStatus("idle") while BackgroundTaskCount > 0 must preserve TurnStartedAt.
	a.setAgentSessionStatus(sess.ID, "idle", "")
	if cur, ok := a.agentFindSession(sess.ID); !ok || cur.TurnStartedAt == nil || *cur.TurnStartedAt != bgStartMs {
		t.Fatalf("expected TurnStartedAt=%d preserved while BackgroundTaskCount=1, got %+v", bgStartMs, cur.TurnStartedAt)
	}
	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydration.hydrated = true
	sv.status = "idle"
	sv.items = []*agentRenderItem{
		{ID: "u-1", TurnID: "t1", Kind: "user", Text: "publish release", Status: "completed", Completed: true},
		{ID: "cmd-bg", TurnID: "t1", Kind: "command", Command: "./script/publish-release.sh --publish", Status: "running", Background: true},
		{ID: "ans-1", TurnID: "t1", Kind: "assistant", Text: "Publishing in background.", Status: "completed", Completed: true},
	}
	a.invalidateAllWindows()
	tt.Frame()

	// Session must stay in the sidebar Working shelf with active running styling
	// (live timer + spinner, not muted Waiting) and show the composer background banner + Stop button.
	working, _, _, _, anyRunning := a.agentSidebarShelfBuckets()
	if !anyRunning || len(working) != 1 || working[0].ID != sess.ID {
		t.Fatalf("expected session with BackgroundTaskCount=1 in sidebar Working shelf, got working=%+v anyRunning=%v", working, anyRunning)
	}
	if tt.HasText("Waiting") {
		t.Fatalf("expected healthy background task to render active running status rather than muted Waiting, texts=%v", tt.Texts())
	}
	if !tt.HasText("1 background task running") {
		t.Fatalf("expected composer background task banner, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Stop"); !ok {
		t.Fatalf("expected Stop button on background task banner, texts=%v", tt.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "background-03-composer-banner.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
	}

	// Once a finite background task goes silent past the stall threshold, the banner switches
	// to warning copy showing the silent duration while keeping the Stop button.
	stalledSinceMs := time.Now().Add(-10*time.Minute - 5*time.Second).UnixMilli()
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == sess.ID {
			snap.Sessions[i].BackgroundTaskStalledSinceMs = stalledSinceMs
		}
	}
	a.applyAgentIndex(snap)
	a.invalidateAllWindows()
	tt.Frame()
	if !tt.HasText("1 background task · No output for 10m") {
		t.Fatalf("expected stalled warning banner with silent duration, texts=%v", tt.Texts())
	}
	if !tt.HasText("Waiting") {
		t.Fatalf("expected sidebar Waiting badge to remain while stalled, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Stop"); !ok {
		t.Fatalf("expected Stop button on stalled warning banner, texts=%v", tt.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "background-04-stalled-banner.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
	}

	// While BackgroundWakeupPending is true (between detached tool exit and wakeup turn start),
	// the session stays in the Working shelf without the composer background task banner.
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == sess.ID {
			snap.Sessions[i].BackgroundTaskCount = 0
			snap.Sessions[i].BackgroundTaskStalledSinceMs = 0
			snap.Sessions[i].BackgroundWakeupPending = true
			snap.Sessions[i].TurnStartedAt = &bgStartMs
		}
	}
	a.applyAgentIndex(snap)
	a.setAgentSessionStatus(sess.ID, "idle", "")
	if cur, ok := a.agentFindSession(sess.ID); !ok || cur.TurnStartedAt == nil || *cur.TurnStartedAt != bgStartMs || cur.HasUnread {
		t.Fatalf("expected TurnStartedAt preserved and HasUnread=false during BackgroundWakeupPending, got %+v", cur)
	}
	a.invalidateAllWindows()
	tt.Frame()
	working, _, recents, _, anyRunning := a.agentSidebarShelfBuckets()
	if !anyRunning || len(working) != 1 || working[0].ID != sess.ID || len(recents) != 0 {
		t.Fatalf("expected idle session with BackgroundWakeupPending=true to stay in Working shelf, got working=%+v recents=%+v anyRunning=%v", working, recents, anyRunning)
	}
	if !a.hasActiveAgentTurn() || a.runningSessionCount() != 1 {
		t.Fatalf("expected active turn & running count == 1 during BackgroundWakeupPending, got active=%v count=%d", a.hasActiveAgentTurn(), a.runningSessionCount())
	}
	if got := a.screensaverRunningSessionCount(); got != 1 {
		t.Fatalf("expected screensaverRunningSessionCount() == 1 during BackgroundWakeupPending, got %d", got)
	}
	if tt.HasText("1 background task running") || tt.HasText("1 background task · No output for 10m") {
		t.Fatalf("expected composer background task banner to disappear when BackgroundTaskCount=0")
	}

	// A turn_completed event carrying BackgroundTaskCount / BackgroundWakeupPending must
	// keep the session running even if it arrives before the matching agent_index_changed,
	// survive a concurrent multi-host rebuildMergedAgentIndex, keep the working OS activity
	// assertion alive, and suppress prompt suggestions.
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == sess.ID {
			snap.Sessions[i].Status = "running"
			snap.Sessions[i].BackgroundTaskCount = 0
			snap.Sessions[i].BackgroundWakeupPending = false
			snap.Sessions[i].TurnStartedAt = &bgStartMs
		}
	}
	a.recordLocalAgentIndex(snap)
	a.notifyAgentTurnStarted(sess.ID)
	actID := agentWorkingActivityID(sess.ID)
	a.applyAgentSessionEvent(agentsvc.SessionEvent{
		Type:                    "turn_completed",
		SessionID:               sess.ID,
		TurnID:                  "t-bg-race",
		Status:                  "completed",
		CompletedAtMs:           bgStartMs + 133_000,
		WillContinue:            true,
		BackgroundTaskCount:     1,
		BackgroundWakeupPending: false,
	})
	if sv := a.agent.sessions[sess.ID]; sv == nil || sv.disclosures.turnCompletedAtMs["t-bg-race"] != bgStartMs+133_000 {
		t.Fatalf("expected turn_completed to preserve server CompletedAtMs=%d, got %v", bgStartMs+133_000, sv.disclosures.turnCompletedAtMs["t-bg-race"])
	}
	if cur, ok := a.agentFindSession(sess.ID); !ok || cur.Status != "running" || !cur.HasActiveWork() || cur.BackgroundTaskCount != 1 || cur.HasUnread || cur.TurnStartedAt == nil {
		t.Fatalf("expected turn_completed with BackgroundTaskCount=1 to keep running without flicker, got %+v", cur)
	}
	// Simulating another host's agent_index_changed rebuild must not wipe BackgroundTaskCount.
	a.rebuildMergedAgentIndex()
	if cur, ok := a.agentFindSession(sess.ID); !ok || cur.Status != "running" || cur.BackgroundTaskCount != 1 {
		t.Fatalf("expected rebuildMergedAgentIndex to preserve BackgroundTaskCount=1 & Status=running, got %+v", cur)
	}
	a.subsystems.notices.mu.Lock()
	_, actActive := a.subsystems.notices.events[actID]
	a.subsystems.notices.mu.Unlock()
	if !actActive {
		t.Fatal("expected working activity to remain active while BackgroundTaskCount=1")
	}
	a.prefs.Developer.PromptSuggestions = true
	a.applyAgentSessionEvent(agentsvc.SessionEvent{
		Type:      "prompt_suggestion",
		SessionID: sess.ID,
		TurnID:    "t-bg-race",
		Text:      "Run follow-up?",
	})
	if sv := a.agent.sessions[sess.ID]; sv != nil && sv.promptSuggestion != nil {
		t.Fatalf("expected prompt_suggestion suppressed while BackgroundTaskCount=1, got %+v", sv.promptSuggestion)
	}

	// Once BackgroundWakeupPending clears too, the session moves cleanly back to Recents
	// and releases its working activity.
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == sess.ID {
			snap.Sessions[i].Status = "idle"
			snap.Sessions[i].BackgroundTaskCount = 0
			snap.Sessions[i].BackgroundWakeupPending = false
			snap.Sessions[i].TurnStartedAt = nil
		}
	}
	a.applyAgentIndex(snap)
	a.subsystems.notices.mu.Lock()
	_, actStillPresent := a.subsystems.notices.events[actID]
	a.subsystems.notices.mu.Unlock()
	if actStillPresent {
		t.Fatal("expected working activity to clear once background work settled")
	}
	a.invalidateAllWindows()
	tt.Frame()
	working, _, recents, _, anyRunning = a.agentSidebarShelfBuckets()
	if anyRunning || len(working) != 0 || len(recents) != 1 || recents[0].ID != sess.ID {
		t.Fatalf("expected idle session to move to Recents once BackgroundWakeupPending clears, got working=%+v recents=%+v anyRunning=%v", working, recents, anyRunning)
	}
}

type stopTaskCall struct {
	sessionID string
	taskID    string
}

type stopTaskSpyService struct {
	mu    sync.Mutex
	calls []stopTaskCall
}

func (s *stopTaskSpyService) attach(gw *FakeGateway) {
	gw.Handle("provider.task.stop", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			SessionID string `json:"session_id"`
			TaskID    string `json:"task_id"`
		}
		_ = json.Unmarshal(raw, &in)
		s.mu.Lock()
		s.calls = append(s.calls, stopTaskCall{sessionID: in.SessionID, taskID: in.TaskID})
		s.mu.Unlock()
		return map[string]any{"ok": true}, nil
	})
}

func (s *stopTaskSpyService) snapshot() []stopTaskCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]stopTaskCall(nil), s.calls...)
}

func TestAgentBackgroundStopButtonGatingAndTwoStepConfirm(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	spy := &stopTaskSpyService{}
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.agent.sidebarShelves.workingExpanded = true
	gw := a.setTestAgentService(h.svc)
	spy.attach(gw)
	proj, _, err := h.svc.AddProject("bg-stop-gating", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}

	codexSess, snap, err := h.svc.CreateSessionWithOptions(agentsvc.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Codex bg session",
		Engine:    agentsvc.EngineCodex,
	})
	if err != nil {
		t.Fatal(err)
	}
	claudeSess, snap, err := h.svc.CreateSessionWithOptions(agentsvc.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Claude bg session",
		Engine:    agentsvc.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tx := a.msg()

	// 1. Codex session must NOT render the Claude-only Stop button on background commands.
	a.bindActivePaneToSession(codexSess.ID)
	tt.Frame()
	codexSV := a.agent.ensureSessionView(codexSess.ID)
	codexSV.hydration.hydrated = true
	codexSV.status = "running"
	codexSV.activeTurnID = "t-codex"
	codexSV.items = []*agentRenderItem{{
		ID: "cmd-bg-codex", TurnID: "t-codex", Kind: "command",
		Command: "sleep 30", Status: "running", Background: true,
	}}
	codexSV.indexRenderItem(codexSV.items[0])
	a.invalidateAllWindows()
	tt.Frame()

	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentStopTaskAction()); ok {
		t.Fatalf("Codex background command must not render Stop button, texts=%v", tt.Texts())
	}

	// 2. Claude session renders Stop and requires inline two-step confirmation.
	a.bindActivePaneToSession(claudeSess.ID)
	tt.Frame()
	claudeSV := a.agent.ensureSessionView(claudeSess.ID)
	claudeSV.hydration.hydrated = true
	claudeSV.status = "running"
	claudeSV.activeTurnID = "t-claude"
	claudeSV.items = []*agentRenderItem{{
		ID: "cmd-bg-claude", TurnID: "t-claude", Kind: "command",
		Command: "npm run dev", Status: "running", Background: true,
	}}
	claudeSV.indexRenderItem(claudeSV.items[0])
	a.invalidateAllWindows()
	tt.Frame()

	saveSnapshot := func(name string) {
		dir := os.Getenv("KONG_RENDER_DIR")
		if dir == "" {
			return
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentStopTaskAction()); !ok {
		t.Fatalf("Claude background command must render Stop button, texts=%v", tt.Texts())
	}
	saveSnapshot("background-05-claude-stop.png")

	// First click enters inline confirmation without calling StopClaudeTask.
	click(t, tt, tx.AgentStopTaskAction())
	saveSnapshot("background-06-claude-stop-confirm.png")
	if calls := spy.snapshot(); len(calls) != 0 {
		t.Fatalf("first click on Stop must not execute StopClaudeTask, got %+v", calls)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentStopTaskConfirmAction()); !ok {
		t.Fatalf("expected inline Confirm Stop button after first click, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.ServerCancel()); !ok {
		t.Fatalf("expected inline Cancel button after first click, texts=%v", tt.Texts())
	}

	// Clicking Cancel resets back to Stop without invoking StopClaudeTask.
	click(t, tt, tx.ServerCancel())
	if calls := spy.snapshot(); len(calls) != 0 {
		t.Fatalf("Cancel must not invoke StopClaudeTask, got %+v", calls)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentStopTaskConfirmAction()); ok {
		t.Fatalf("expected Confirm Stop to disappear after Cancel, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentStopTaskAction()); !ok {
		t.Fatalf("expected Stop button to return after Cancel, texts=%v", tt.Texts())
	}

	// Leaving confirmation unconfirmed for >4s auto-resets back to Stop.
	click(t, tt, tx.AgentStopTaskAction())
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentStopTaskConfirmAction()); !ok {
		t.Fatalf("expected Confirm Stop before timeout, texts=%v", tt.Texts())
	}
	tt.Advance(4100 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentStopTaskConfirmAction()); ok {
		t.Fatalf("expected Confirm Stop to auto-reset after timeout, texts=%v", tt.Texts())
	}
	if calls := spy.snapshot(); len(calls) != 0 {
		t.Fatalf("timeout reset must not invoke StopClaudeTask, got %+v", calls)
	}

	// Second click (Confirm Stop) executes StopClaudeTask once and resets UI.
	click(t, tt, tx.AgentStopTaskAction())
	click(t, tt, tx.AgentStopTaskConfirmAction())
	Deadline := time.Now().Add(2 * time.Second)
	var calls []stopTaskCall
	for time.Now().Before(Deadline) {
		calls = spy.snapshot()
		if len(calls) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(calls) != 1 || calls[0].sessionID != claudeSess.ID || calls[0].taskID != "cmd-bg-claude" {
		t.Fatalf("expected 1 StopClaudeTask call for (%q, %q), got %+v", claudeSess.ID, "cmd-bg-claude", calls)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentStopTaskConfirmAction()); ok {
		t.Fatalf("expected Confirm Stop to clear after confirmation, texts=%v", tt.Texts())
	}
}

func TestAgentSubagentRowStopTwoStepConfirm(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	spy := &stopTaskSpyService{}
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.agent.sidebarShelves.workingExpanded = true
	gw := a.setTestAgentService(h.svc)
	spy.attach(gw)
	proj, _, err := h.svc.AddProject("subagent-stop-confirm", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	claudeSess, snap, err := h.svc.CreateSessionWithOptions(agentsvc.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Claude parent",
		Engine:    agentsvc.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tx := a.msg()
	a.bindActivePaneToSession(claudeSess.ID)
	tt.Frame()

	sv := a.agent.ensureSessionView(claudeSess.ID)
	sv.hydration.hydrated = true
	sv.status = "running"
	sv.activeTurnID = "t-sub"
	sv.items = []*agentRenderItem{{
		ID: "subagent:task-sub-1", TurnID: "t-sub", Kind: "subagent",
		Status: agentsvc.SubagentStatusRunning,
		Subagents: []agentsvc.SubagentStateMeta{{
			SubagentID: "claude:task-sub-1",
			Title:      "Explorer",
			Status:     agentsvc.SubagentStatusRunning,
		}},
	}}
	sv.indexRenderItem(sv.items[0])
	a.invalidateAllWindows()
	tt.Frame()

	click(t, tt, tx.AgentStopTaskAction())
	if calls := spy.snapshot(); len(calls) != 0 {
		t.Fatalf("first click on subagent Stop must not invoke StopClaudeTask, got %+v", calls)
	}
	click(t, tt, tx.AgentStopTaskConfirmAction())
	deadline := time.Now().Add(2 * time.Second)
	var calls []stopTaskCall
	for time.Now().Before(deadline) {
		calls = spy.snapshot()
		if len(calls) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(calls) != 1 || calls[0].sessionID != claudeSess.ID || calls[0].taskID != "task-sub-1" {
		t.Fatalf("expected 1 StopClaudeTask call for subagent (%q, %q), got %+v", claudeSess.ID, "task-sub-1", calls)
	}
}
