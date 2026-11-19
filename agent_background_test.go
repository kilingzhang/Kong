package main

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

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
	sv.hydrated = true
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
	sv.hydrated = true
	sv.status = "idle"
	sv.activeTurnID = ""
	sv.turnDurationMs = map[string]int64{"t1": 4000}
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
