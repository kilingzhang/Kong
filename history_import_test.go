package main

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/locales"
)

func TestHistoryImportSettingsImportsSelectedProject(t *testing.T) {
	h := newAgentTestHarness(t, func(tr *testMockTransport, req protocol.Request) (protocol.Response, error) {
		if req.Method == "thread/list" {
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{"data":[]}`)}, nil
		}
		return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Import Target", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	click(t, tt, "Integrations")
	for range 8 {
		if info, ok := tt.AccessByRole(ui.RoleButton, locales.In("en").HistoryImportAction()); ok && info.Bounds.Y >= 40 && info.Bounds.Y+info.Bounds.H <= 565 {
			break
		}
		tt.Scroll(500, 300, 0, 600)
		tt.Frame()
	}
	if !tt.HasText(locales.In("en").HistoryImportHeading()) {
		t.Fatal("missing Import History section in Integrations settings")
	}
	if a.historyImport.projectID != proj.ID {
		t.Fatalf("expected the only project preselected, got %q", a.historyImport.projectID)
	}
	if a.historyImport.agent != "codex" {
		t.Fatalf("expected Codex preselected, got %q", a.historyImport.agent)
	}

	click(t, tt, locales.In("en").HistoryImportAction())
	deadline := time.Now().Add(3 * time.Second)
	for {
		tt.Frame()
		if !a.historyImport.pending && (a.historyImport.completed || a.historyImport.errText != "") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the history import to finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if a.historyImport.errText != "" {
		t.Fatalf("history import failed: %s", a.historyImport.errText)
	}
	if !a.historyImport.completed || a.historyImport.imported != 0 {
		t.Fatalf("unexpected import result: completed=%v imported=%d",
			a.historyImport.completed, a.historyImport.imported)
	}
	tt.Frame()
	if !tt.HasText(locales.In("en").HistoryImportDone(0)) {
		t.Fatal("missing import result note")
	}
}

func TestHistoryImportProjectOptionsSkipSystemProjects(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	creation := agentsvc.Project{
		ID:   "proj-self",
		Name: agentsvc.CreationProjectName,
		Meta: map[string]string{agentsvc.ProjectMetaSystemKey: agentsvc.SessionRoleCreation},
	}
	archivedAt := int64(1)
	a.agent.index.Projects = []agentsvc.Project{
		{ID: "proj-a", Name: "Alpha"},
		creation,
		{ID: "proj-old", Name: "Old", ArchivedAt: &archivedAt},
	}
	opts := a.historyImportProjectOptions(locales.In("en"))
	if len(opts) != 1 || opts[0].Value != "proj-a" {
		t.Fatalf("expected only the normal project in the import list, got %+v", opts)
	}
}

func TestRenderHistoryImportSettings(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	_, snap, err := h.svc.AddProject("Import Target", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	click(t, tt, "Integrations")
	for range 8 {
		if info, ok := tt.AccessByRole(ui.RoleButton, locales.In("en").HistoryImportAction()); ok && info.Bounds.Y >= 40 && info.Bounds.Y+info.Bounds.H <= 565 {
			break
		}
		tt.Scroll(500, 300, 0, 600)
		tt.Frame()
	}
	writeRender(t, dir, "history-import-settings-light.png", tt)

	a.historyImport.pending = true
	tt.Frame()
	writeRender(t, dir, "history-import-settings-importing.png", tt)

	a.historyImport.pending = false
	a.historyImport.imported = 3
	a.historyImport.completed = true
	a.historyImport.doneUntil = time.Now().Add(time.Minute)
	tt.Frame()
	writeRender(t, dir, "history-import-settings-done.png", tt)

	a.historyImport.completed = false
	a.historyImport.errText = "connection refused"
	tt.Frame()
	writeRender(t, dir, "history-import-settings-error.png", tt)

	a.historyImport.errText = ""
	tt.SetDark(true)
	tt.Frame()
	writeRender(t, dir, "history-import-settings-dark.png", tt)
}

func TestProjectFilterPopoverHasNoHistorySyncRow(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	m := locales.In("en")
	click(t, env.tt, m.SidebarProjectFilter())
	env.tt.Frame()
	if !env.a.agent.projectFilterOpen {
		t.Fatal("expected the project filter popover to open")
	}
	if _, ok := findInPopup(env.tt, ui.RoleButton, "Sync Codex history"); ok {
		t.Fatal("history sync must live in Settings now, not in the project filter popover")
	}
	if _, ok := findInPopup(env.tt, ui.RoleButton, m.AgentAddProject()); !ok {
		t.Fatal("project filter popover lost its Add Project row")
	}
}
