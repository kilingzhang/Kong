package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	shellui "kong/internal/ui/shell"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestAgentMarkBackgroundRunningTools(t *testing.T) {
	sv := &chat.SessionView{
		SessionCore: agentchat.SessionCore{
			Items: []*chat.AgentRenderItem{
				{ID: "cmd-1", Kind: "command", TurnID: "t1", Status: "running"},
				{ID: "cmd-done", Kind: "command", TurnID: "t1", Status: "completed", Completed: true},
				{ID: "cmd-other", Kind: "command", TurnID: "t2", Status: "running"},
				{ID: "thought", Kind: "thought", TurnID: "t1", Status: "running"},
			},
		},
	}
	if !chat.MarkAgentBackgroundRunningTools(sv, "t1") {
		t.Fatal("expected running command of the turn to be marked")
	}
	if !sv.Items[0].Background {
		t.Fatal("running command of the turn must be background")
	}
	if sv.Items[1].Background {
		t.Fatal("completed command must not be marked background")
	}
	if sv.Items[2].Background {
		t.Fatal("command from another turn must not be marked background")
	}

	sv2 := &chat.SessionView{
		SessionCore: agentchat.SessionCore{
			Items: []*chat.AgentRenderItem{
				{ID: "a", Kind: "command", TurnID: "t1", Status: "running"},
				{ID: "th", Kind: "thought", TurnID: "t1"},
				{ID: "b", Kind: "command", TurnID: "t1", Status: "running"},
				{ID: "c", Kind: "command", TurnID: "t2", Status: "running"},
				{ID: "ans", Kind: "assistant", TurnID: "t2"},
			},
		},
	}
	chat.RecomputeAgentBackgroundRunningTools(sv2)
	if !sv2.Items[0].Background {
		t.Fatal("command followed by a model step must be background")
	}
	if sv2.Items[2].Background {
		t.Fatal("command after the last model step of its turn must stay foreground")
	}
	if !sv2.Items[3].Background {
		t.Fatal("command followed by an answer of its own turn must be background")
	}
}

func TestAgentBackgroundRunningCommandRow(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("background-row", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Background row", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "t1"
	sv.Items = []*chat.AgentRenderItem{{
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
	sv.Items[0].Completed = true
	sv.Items[0].Status = "completed"
	a.invalidateAllWindows()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "Ran rg needles /tmp"); !ok {
		t.Fatalf("expected completed label after the background command exits, texts=%v", tt.Texts())
	}
}

func TestAgentTurnEndKeepsBackgroundCommandRunning(t *testing.T) {
	a := newApp()
	sv := a.chatCtrl().State.EnsureSessionView("sess-bg-turn-end")
	sv.Status = "running"
	sv.ActiveTurnID = "t1"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "cmd-bg", TurnID: "t1", Kind: "command", Status: "running", Background: true},
		{ID: "cmd-fg", TurnID: "t1", Kind: "command", Status: "running"},
	}
	sv.ItemByID = map[string]*chat.AgentRenderItem{
		"cmd-bg": sv.Items[0],
		"cmd-fg": sv.Items[1],
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:       "turn_completed",
		SessionID:  "sess-bg-turn-end",
		TurnID:     "t1",
		Status:     "completed",
		DurationMs: 4000,
	})
	if sv.ItemByID["cmd-bg"].Completed {
		t.Fatal("background command must keep running after the turn ends")
	}
	if !sv.ItemByID["cmd-fg"].Completed || sv.ItemByID["cmd-fg"].Status != "completed" {
		t.Fatalf("foreground leftover = %+v, want settled completed", sv.ItemByID["cmd-fg"])
	}

	// An interrupted turn settles its leftovers, including background rows.
	sv2 := a.chatCtrl().State.EnsureSessionView("sess-bg-interrupted")
	sv2.Status = "running"
	sv2.ActiveTurnID = "t2"
	sv2.Items = []*chat.AgentRenderItem{
		{ID: "cmd-bg", TurnID: "t2", Kind: "command", Status: "running", Background: true},
	}
	sv2.ItemByID = map[string]*chat.AgentRenderItem{"cmd-bg": sv2.Items[0]}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: "sess-bg-interrupted",
		TurnID:    "t2",
		Status:    "interrupted",
	})
	if !sv2.ItemByID["cmd-bg"].Completed || sv2.ItemByID["cmd-bg"].Status != "interrupted" {
		t.Fatalf("interrupted leftover = %+v, want settled interrupted", sv2.ItemByID["cmd-bg"])
	}
}

func TestAgentSettledTraceKeepsBackgroundRowVisible(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("background-summary", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Background summary", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Disclosures.TurnDurationMs = map[string]int64{"t1": 4000}
	sv.Items = []*chat.AgentRenderItem{
		{ID: "th", TurnID: "t1", Kind: "thought", ThoughtSummary: "thinking", Status: "completed", Completed: true},
		{ID: "cmd-bg", TurnID: "t1", Kind: "command", Command: "rg needles /tmp", Status: "running", Background: true},
	}
	sv.ItemByID = map[string]*chat.AgentRenderItem{"th": sv.Items[0], "cmd-bg": sv.Items[1]}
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
	sv.Items[1].Completed = true
	sv.Items[1].Status = "completed"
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
	sv := a.chatCtrl().State.EnsureSessionView("sess-bg-continuation")
	sv.Status = "idle"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "cmd-bg-1", TurnID: "t1", Kind: "command", Command: "xcodebuild", Status: "running", Background: true},
		{ID: "cmd-bg-2", TurnID: "t1", Kind: "command", Command: "go test ./...", Status: "running", Background: true},
		{ID: "ans-1", TurnID: "t1", Kind: "assistant", Text: "Waiting on background builds.", Status: "completed", Completed: true},
	}
	sv.ItemByID = map[string]*chat.AgentRenderItem{
		"cmd-bg-1": sv.Items[0],
		"cmd-bg-2": sv.Items[1],
		"ans-1":    sv.Items[2],
	}

	// Background task #1 completes on its original turn, then an out-of-turn wakeup starts Turn 2
	// while background task #2 is still running.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: "sess-bg-continuation",
		TurnID:    "t1",
		ItemID:    "cmd-bg-1",
		Status:    "command",
		Item: &agentproto.TurnItem{
			ID:      "cmd-bg-1",
			Kind:    "command",
			Command: "xcodebuild",
			Status:  "completed",
			Output:  "BUILD SUCCEEDED",
		},
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: "sess-bg-continuation",
		TurnID:    "t2-wakeup",
		Status:    "inProgress",
	})

	if !sv.ItemByID["cmd-bg-1"].Completed || sv.ItemByID["cmd-bg-1"].Status != "completed" || sv.ItemByID["cmd-bg-1"].Output != "BUILD SUCCEEDED" {
		t.Fatalf("expected cmd-bg-1 completed with output, got %+v", sv.ItemByID["cmd-bg-1"])
	}
	if sv.ItemByID["cmd-bg-2"].Completed || sv.ItemByID["cmd-bg-2"].Status != "running" {
		t.Fatalf("starting continuation turn must not mark still-running background cmd-bg-2 interrupted, got %+v", sv.ItemByID["cmd-bg-2"])
	}

	// Background task #2 later finishes while Turn 2 is active and updates in place on t1.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: "sess-bg-continuation",
		TurnID:    "t1",
		ItemID:    "cmd-bg-2",
		Status:    "command",
		Item: &agentproto.TurnItem{
			ID:      "cmd-bg-2",
			Kind:    "command",
			Command: "go test ./...",
			Status:  "completed",
			Output:  "ok all",
		},
	})
	if !sv.ItemByID["cmd-bg-2"].Completed || sv.ItemByID["cmd-bg-2"].Status != "completed" || sv.ItemByID["cmd-bg-2"].Output != "ok all" {
		t.Fatalf("expected cmd-bg-2 settled cleanly on t1, got %+v", sv.ItemByID["cmd-bg-2"])
	}
}

func TestAgentBackgroundTaskSidebarAndComposerBanner(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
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
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	a.chatCtrl().ApplyAgentIndex(snap)
	// A turn_completed -> setAgentSessionStatus("idle") while BackgroundTaskCount > 0 must preserve TurnStartedAt.
	a.chatCtrl().SetAgentSessionStatus(sess.ID, "idle", "")
	if cur, ok := a.chatCtrl().AgentFindSession(sess.ID); !ok || cur.TurnStartedAt == nil || *cur.TurnStartedAt != bgStartMs {
		t.Fatalf("expected TurnStartedAt=%d preserved while BackgroundTaskCount=1, got %+v", bgStartMs, cur.TurnStartedAt)
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.Items = []*chat.AgentRenderItem{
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
	a.chatCtrl().ApplyAgentIndex(snap)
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
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().SetAgentSessionStatus(sess.ID, "idle", "")
	if cur, ok := a.chatCtrl().AgentFindSession(sess.ID); !ok || cur.TurnStartedAt == nil || *cur.TurnStartedAt != bgStartMs || cur.HasUnread {
		t.Fatalf("expected TurnStartedAt preserved and HasUnread=false during BackgroundWakeupPending, got %+v", cur)
	}
	a.invalidateAllWindows()
	tt.Frame()
	working, _, recents, _, anyRunning := a.agentSidebarShelfBuckets()
	if !anyRunning || len(working) != 1 || working[0].ID != sess.ID || len(recents) != 0 {
		t.Fatalf("expected idle session with BackgroundWakeupPending=true to stay in Working shelf, got working=%+v recents=%+v anyRunning=%v", working, recents, anyRunning)
	}
	if !a.hasActiveAgentTurn() || a.gwMgr().RunningSessionCount() != 1 {
		t.Fatalf("expected active turn & running count == 1 during BackgroundWakeupPending, got active=%v count=%d", a.hasActiveAgentTurn(), a.gwMgr().RunningSessionCount())
	}
	if got := (&shellHost{a: a}).ScreensaverSessionSummary().RunningCount; got != 1 {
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
	a.gwMgr().RecordLocalAgentIndex(snap)
	a.shell().NotifyAgentTurnStarted(sess.ID, a.msg().NotifStatusWorking())
	actID := shellui.AgentWorkingActivityID(sess.ID)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:                    "turn_completed",
		SessionID:               sess.ID,
		TurnID:                  "t-bg-race",
		Status:                  "completed",
		CompletedAtMs:           bgStartMs + 133_000,
		WillContinue:            true,
		BackgroundTaskCount:     1,
		BackgroundWakeupPending: false,
	})
	if sv := a.chatCtrl().State.Sessions[sess.ID]; sv == nil || sv.Disclosures.TurnCompletedAtMs["t-bg-race"] != bgStartMs+133_000 {
		t.Fatalf("expected turn_completed to preserve server CompletedAtMs=%d, got %v", bgStartMs+133_000, sv.Disclosures.TurnCompletedAtMs["t-bg-race"])
	}
	if cur, ok := a.chatCtrl().AgentFindSession(sess.ID); !ok || cur.Status != "running" || !cur.HasActiveWork() || cur.BackgroundTaskCount != 1 || cur.HasUnread || cur.TurnStartedAt == nil {
		t.Fatalf("expected turn_completed with BackgroundTaskCount=1 to keep running without flicker, got %+v", cur)
	}
	// Simulating another host's agent_index_changed rebuild must not wipe BackgroundTaskCount.
	a.gwMgr().RebuildMergedAgentIndex()
	if cur, ok := a.chatCtrl().AgentFindSession(sess.ID); !ok || cur.Status != "running" || cur.BackgroundTaskCount != 1 {
		t.Fatalf("expected rebuildMergedAgentIndex to preserve BackgroundTaskCount=1 & Status=running, got %+v", cur)
	}
	a.shell().Notices.Mu.Lock()
	_, actActive := a.shell().Notices.Events[actID]
	a.shell().Notices.Mu.Unlock()
	if !actActive {
		t.Fatal("expected working activity to remain active while BackgroundTaskCount=1")
	}
	a.prefs.Developer.PromptSuggestions = true
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "prompt_suggestion",
		SessionID: sess.ID,
		TurnID:    "t-bg-race",
		Text:      "Run follow-up?",
	})
	if sv := a.chatCtrl().State.Sessions[sess.ID]; sv != nil && sv.PromptSuggestion != nil {
		t.Fatalf("expected prompt_suggestion suppressed while BackgroundTaskCount=1, got %+v", sv.PromptSuggestion)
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
	a.chatCtrl().ApplyAgentIndex(snap)
	a.shell().Notices.Mu.Lock()
	_, actStillPresent := a.shell().Notices.Events[actID]
	a.shell().Notices.Mu.Unlock()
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
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	gw := a.setTestAgentService(h.svc)
	spy.attach(gw)
	proj, _, err := h.svc.AddProject("bg-stop-gating", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}

	codexSess, snap, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Codex bg session",
		Engine:    agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatal(err)
	}
	claudeSess, snap, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Claude bg session",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tx := a.msg()

	// 1. Codex session must NOT render the Claude-only Stop button on background commands.
	a.chatCtrl().BindActivePaneToSession(codexSess.ID)
	tt.Frame()
	codexSV := a.chatCtrl().State.EnsureSessionView(codexSess.ID)
	codexSV.Hydration.Hydrated = true
	codexSV.Status = "running"
	codexSV.ActiveTurnID = "t-codex"
	codexSV.Items = []*chat.AgentRenderItem{{
		ID: "cmd-bg-codex", TurnID: "t-codex", Kind: "command",
		Command: "sleep 30", Status: "running", Background: true,
	}}
	codexSV.IndexRenderItem(codexSV.Items[0])
	a.invalidateAllWindows()
	tt.Frame()

	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentStopTaskAction()); ok {
		t.Fatalf("Codex background command must not render Stop button, texts=%v", tt.Texts())
	}

	// 2. Claude session renders Stop and requires inline two-step confirmation.
	a.chatCtrl().BindActivePaneToSession(claudeSess.ID)
	tt.Frame()
	claudeSV := a.chatCtrl().State.EnsureSessionView(claudeSess.ID)
	claudeSV.Hydration.Hydrated = true
	claudeSV.Status = "running"
	claudeSV.ActiveTurnID = "t-claude"
	claudeSV.Items = []*chat.AgentRenderItem{{
		ID: "cmd-bg-claude", TurnID: "t-claude", Kind: "command",
		Command: "npm run dev", Status: "running", Background: true,
	}}
	claudeSV.IndexRenderItem(claudeSV.Items[0])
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
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	gw := a.setTestAgentService(h.svc)
	spy.attach(gw)
	proj, _, err := h.svc.AddProject("subagent-stop-confirm", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	claudeSess, snap, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Claude parent",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tx := a.msg()
	a.chatCtrl().BindActivePaneToSession(claudeSess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(claudeSess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "t-sub"
	sv.Items = []*chat.AgentRenderItem{{
		ID: "subagent:task-sub-1", TurnID: "t-sub", Kind: "subagent",
		Status: agentproto.SubagentStatusRunning,
		Subagents: []agentproto.SubagentStateMeta{{
			SubagentID: "claude:task-sub-1",
			Title:      "Explorer",
			Status:     agentproto.SubagentStatusRunning,
		}},
	}}
	sv.IndexRenderItem(sv.Items[0])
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

func TestMobileFastAttachClearsStaleActiveTurnForBackgroundTasksBanner(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	desktop := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("mobile-bg-banner", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Mobile BG Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := ui.NewTesterWith(a.view, 390, 844, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true},
		Dark:        true,
	})
	tt.SetInsets(47, 0, 34, 0)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.LastSeq = 10
	sv.Status = "running"
	sv.ActiveTurnID = "t-stale"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "t-stale", Kind: "user", Text: "run research", Status: "completed", Completed: true},
		{ID: "cmd-bg", TurnID: "t-stale", Kind: "command", Command: "research", Status: "running", Background: true},
		{ID: "ans-1", TurnID: "t-stale", Kind: "assistant", Text: "Waiting for research.", Status: "completed", Completed: true},
	}

	// Simulate fast reconnect/resume attach (hydrate: false, after_seq replay):
	// server projects Status="running" because BackgroundTaskCount=1 while ActiveTurnID="".
	bgStartMs := time.Now().Add(-2 * time.Minute).UnixMilli()
	if !a.chatCtrl().ApplyAgentAttachResult(sess.ID, agentproto.HydrateResult{
		Session: agentproto.Session{
			ID:                  sess.ID,
			ProjectID:           proj.ID,
			Status:              "running",
			BackgroundTaskCount: 1,
			TurnStartedAt:       &bgStartMs,
		},
		Replayed:     true,
		ActiveTurnID: "",
		LastSeq:      15,
		TurnDiff:     "diff --git a/a.go b/a.go\n",
		Warnings:     []string{"Watch background usage"},
		ModelReroute: "gpt-5.4 -> gpt-5.4-mini",
	}) {
		t.Fatal("expected fast attach with cleared ActiveTurnID and metadata to report change")
	}
	if sv.ActiveTurnID != "" {
		t.Fatalf("expected stale activeTurnID cleared by fast attach, got %q", sv.ActiveTurnID)
	}
	if sv.TurnDiff == "" || len(sv.Warnings) != 1 || sv.ModelReroute == "" {
		t.Fatalf("expected TurnDiff/Warnings/ModelReroute reconciled on fast attach, got diff=%q warn=%v reroute=%q",
			sv.TurnDiff, sv.Warnings, sv.ModelReroute)
	}

	a.invalidateAllWindows()
	tt.Frame()
	tt.Frame()
	if !a.viewport.DockedComposer {
		t.Fatalf("expected mobile DockedComposer=true, got %+v", a.viewport)
	}
	if !tt.HasText("1 background task running") {
		t.Fatalf("expected blue background task banner visible on mobile after fast attach, texts=%v", tt.Texts())
	}
	if !tt.HasText("Watch background usage") {
		t.Fatalf("expected warning banner visible on mobile after fast attach, texts=%v", tt.Texts())
	}
}

func TestSameRevisionNonEmptyAgentIndexDeltaAndBackingSync(t *testing.T) {
	a := newApp()
	a.server.Cfg = daemonctl.Config{StateDir: t.TempDir()}
	defer a.gwMgr().ShutdownRemoteHub()

	// 1. Local same-revision non-empty delta (older server compat) must apply.
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 5,
		Projects: []agentproto.Project{{ID: "p-loc", Name: "Local", RootPath: "/tmp/loc"}},
		Sessions: []agentproto.Session{{ID: "s-loc", ProjectID: "p-loc", Title: "Local", Status: "running"}},
	})
	localDeltaRaw, _ := json.Marshal(agentproto.IndexDelta{
		BaseRevision: 5,
		Revision:     5,
		UpsertedSessions: []agentproto.Session{{
			ID:                           "s-loc",
			ProjectID:                    "p-loc",
			Title:                        "Local",
			Status:                       "running",
			BackgroundTaskCount:          2,
			BackgroundTaskStalledSinceMs: 12345,
		}},
	})
	if !a.chatCtrl().HandleAgentServerEvent("agent_index_delta", localDeltaRaw) {
		t.Fatal("expected non-empty same-revision local agent_index_delta to apply")
	}
	if cur, ok := a.chatCtrl().AgentFindSession("s-loc"); !ok || cur.BackgroundTaskCount != 2 || cur.BackgroundTaskStalledSinceMs != 12345 {
		t.Fatalf("expected local BackgroundTaskCount=2 and stalled=12345, got %+v", cur)
	}
	// Empty same-revision delta remains a no-op.
	emptyDeltaRaw, _ := json.Marshal(agentproto.IndexDelta{BaseRevision: 5, Revision: 5})
	if a.chatCtrl().HandleAgentServerEvent("agent_index_delta", emptyDeltaRaw) {
		t.Fatal("expected empty same-revision local agent_index_delta to be ignored")
	}

	// 2. Remote mesh same-revision non-empty delta + backing host sync + goal clearing.
	const sid = "host:remote-bg"
	a.gw.Nodes[sid] = &meshNodeState{ServerConnState: serverConnState{
		Record:    kongproto.HostRecord{ID: sid, Label: "Remote"},
		Connected: true,
		Gen:       1,
		AgentIndex: gateway.QualifyAgentIndex(sid, agentproto.IndexSnapshot{
			Revision: 7,
			Projects: []agentproto.Project{{ID: "p-rem", Name: "Rem", RootPath: "/srv/rem"}},
			Sessions: []agentproto.Session{{
				ID:        "s-rem",
				ProjectID: "p-rem",
				Title:     "Before",
				Status:    "running",
				Schedulers: agentproto.SessionSchedulers{
					Goal: &agentproto.GoalState{Objective: "Ship release", Status: "active"},
				},
			}},
		}),
	}}
	a.gwMgr().RebuildMergedAgentIndex()

	qRemID := qualifyServerEntityID(sid, "s-rem")
	svRem := a.chatCtrl().State.EnsureSessionView(qRemID)
	svRem.Goal = &agentproto.GoalState{Objective: "Ship release", Status: "active"}

	remoteDeltaRaw, _ := json.Marshal(agentproto.IndexDelta{
		BaseRevision: 7,
		Revision:     7,
		UpsertedSessions: []agentproto.Session{{
			ID:                           "s-rem",
			ProjectID:                    "p-rem",
			Title:                        "Before",
			Status:                       "running",
			BackgroundTaskCount:          1,
			BackgroundTaskStalledSinceMs: 999,
		}},
	})
	a.gwMgr().HandleMeshNodeEvent(sid, kongrpc.SequencedEvent{Seq: 1, Type: "agent_index_delta", Data: remoteDeltaRaw})
	if cur, ok := a.chatCtrl().AgentFindSession(qRemID); !ok || cur.BackgroundTaskCount != 1 || cur.BackgroundTaskStalledSinceMs != 999 {
		t.Fatalf("expected remote same-revision delta to update BackgroundTaskCount=1, got %+v", cur)
	}
	if svRem.Goal != nil {
		t.Fatalf("expected applyAgentIndex to clear stale sv.Goal when remote Goal becomes nil, got %+v", svRem.Goal)
	}

	// Local mutations (PendingCount + thread_name_updated) must survive rebuildMergedAgentIndex.
	if !a.chatCtrl().SetAgentSessionPendingCounts(qRemID, 2, 1) {
		t.Fatal("expected setAgentSessionPendingCounts to report change")
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "thread_name_updated",
		SessionID: qRemID,
		Title:     "Renamed Live",
	})
	a.gwMgr().RebuildMergedAgentIndex()
	if cur, ok := a.chatCtrl().AgentFindSession(qRemID); !ok || cur.PendingCount != 2 || cur.PendingApprovalCount != 1 || cur.Title != "Renamed Live" {
		t.Fatalf("expected PendingCount/Title preserved across rebuildMergedAgentIndex, got %+v", cur)
	}
}

func TestAgentBackgroundTaskBannerStopInterruptsSettledBackgroundTask(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	gw := a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("bg-banner-stop", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Settled BG Stop", "", "")
	if err != nil {
		t.Fatal(err)
	}
	setBg := func(count int) {
		for i := range snap.Sessions {
			if snap.Sessions[i].ID == sess.ID {
				snap.Sessions[i].MessageCount = 1
				snap.Sessions[i].BackgroundTaskCount = count
				if count > 0 {
					snap.Sessions[i].Status = "running"
				} else {
					snap.Sessions[i].Status = "idle"
				}
			}
		}
		a.gwMgr().RecordLocalAgentIndex(snap)
		a.chatCtrl().ApplyAgentIndex(snap)
		a.invalidateAllWindows()
	}

	var interruptedIDs []string
	gw.Handle("agent.turn.interrupt", func(ctx context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(raw, &in)
		interruptedIDs = append(interruptedIDs, in.SessionID)
		if in.SessionID == sess.ID {
			if err := h.svc.InterruptTurn(ctx, in.SessionID); err != nil {
				return nil, err
			}
			setBg(0)
		}
		return map[string]any{"ok": true}, nil
	})

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	setBg(1)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.Items = []*chat.AgentRenderItem{{
		ID: "u-1", TurnID: "t1", Kind: "user", Text: "check", Status: "completed", Completed: true,
	}}
	tt.Frame()
	if !tt.HasText("1 background task running") {
		t.Fatalf("expected background task banner before stop, texts=%v", tt.Texts())
	}
	click(t, tt, "Stop")
	tt.Frame()
	if len(interruptedIDs) != 1 || interruptedIDs[0] != sess.ID {
		t.Fatalf("expected agent.turn.interrupt for %q, got %+v", sess.ID, interruptedIDs)
	}
	if tt.HasText("1 background task running") {
		t.Fatalf("expected background task banner cleared after Stop, texts=%v", tt.Texts())
	}

	// Remote v0.2.39 compatibility: when agent.turn.interrupt leaves BackgroundTaskCount > 0
	// on a remote Claude session, agentInterruptTurn falls back to provider.task.stop.
	const remSID = "host:win-legacy"
	a.gw.Nodes[remSID] = &meshNodeState{ServerConnState: serverConnState{
		Record:    kongproto.HostRecord{ID: remSID, Label: "Win"},
		Connected: true,
		Gen:       1,
		AgentIndex: gateway.QualifyAgentIndex(remSID, agentproto.IndexSnapshot{
			Revision: 1,
			Projects: []agentproto.Project{{ID: "p-win", Name: "Win", RootPath: `C:\repo`}},
			Sessions: []agentproto.Session{{
				ID: "s-win", ProjectID: "p-win", Status: "running", BackgroundTaskCount: 1,
				UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineClaude},
			}},
		}),
	}}
	a.gwMgr().RebuildMergedAgentIndex()
	qRem := qualifyServerEntityID(remSID, "s-win")
	remSV := a.chatCtrl().State.EnsureSessionView(qRem)
	remSV.LatestTurnID = "t-ps"
	remSV.Items = []*chat.AgentRenderItem{
		{
			ID: "toolu_done_fg", TurnID: "t-ps", Kind: "command",
			Completed: true, Status: "completed", Output: "ok",
		},
		{
			ID: "toolu_done_bg", TurnID: "t-prev", Kind: "command",
			Background: true, Completed: true, Status: "completed",
			Output: "Command running in background with ID: bg_old_1. Output written.",
		},
		{
			ID: "toolu_ps", TurnID: "t-ps", Kind: "command",
			Output: "Command running in background with ID: bg_ps_9. Output written.",
		},
	}
	var stoppedTasks []string
	gw.Handle("provider.task.stop", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			TaskID string `json:"task_id"`
		}
		_ = json.Unmarshal(raw, &in)
		stoppedTasks = append(stoppedTasks, in.TaskID)
		return map[string]any{"ok": true}, nil
	})
	a.chatCtrl().AgentInterruptTurn(qRem)
	if len(stoppedTasks) != 2 || stoppedTasks[0] != "bg_ps_9" || stoppedTasks[1] != "toolu_ps" {
		t.Fatalf("expected provider.task.stop fallback [bg_ps_9 toolu_ps], got %+v", stoppedTasks)
	}
}
