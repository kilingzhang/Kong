package main

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
)

func setupArchiveSettingsTestApp(t *testing.T) (*app, *agentsvc.Service, agentsvc.Project, agentsvc.Project, agentsvc.Session, agentsvc.Session) {
	t.Helper()
	h := newAgentTestHarness(t, nil)
	projA, _, err := h.svc.AddProject("Alpha", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	projB, _, err := h.svc.AddProject("Beta", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessionA, _, err := h.svc.CreateSession(projA.ID, "Release checklist", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	sessionB, _, err := h.svc.CreateSession(projB.ID, "Voice notes", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.setTestAgentService(h.svc)
	a.agent.daemonLoaded = true
	a.applyAgentIndex(h.svc.Index())
	a.agentArchiveSession(sessionA.ID)
	a.agentArchiveSession(sessionB.ID)
	return a, h.svc, projA, projB, sessionA, sessionB
}

func clickAccessLabel(t *testing.T, tt *testpreview.Tester, role ui.Role, label string) {
	t.Helper()
	info, ok := tt.AccessByRole(role, label)
	if !ok {
		t.Fatalf("missing %d %q (texts=%v)", role, label, tt.Texts())
	}
	tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
	tt.Frame()
}

func TestArchiveSettingsMovesThreadsOutOfSidebarAndSupportsSearchAndBatch(t *testing.T) {
	a, _, projA, _, sessionA, sessionB := setupArchiveSettingsTestApp(t)
	tx := a.msg()
	archivedAt := time.Now().Add(-30 * time.Minute).UnixMilli()
	a.agent.index.ArchivedSessions = append(a.agent.index.ArchivedSessions, agentsvc.Session{
		ID:        "archived-side-chat",
		ProjectID: projA.ID,
		Title:     "Hidden side chat",
		Lineage: agentsvc.SessionLineage{
			Kind:            agentsvc.LineageKindSideChatFleeting,
			ParentSessionID: sessionA.ID,
		},
		ArchivedAt: &archivedAt,
	})

	main := newTester(t, a)
	if main.HasText("Release checklist") || main.HasText("Voice notes") {
		t.Fatal("archived threads appeared in the sidebar")
	}
	if _, ok := main.AccessByRole(ui.RoleButton, tx.AgentArchivedSection()); ok {
		t.Fatal("sidebar still exposes the archived drawer")
	}

	settings := testpreview.NewTester(t, a.settingsView, 900, 720)
	archiveIndex := settingsCategoryIndexForTest("archive")
	if archiveIndex < 0 {
		t.Fatal("missing archive settings category")
	}
	a.settings.navigate(archiveIndex)
	settings.Frame()
	if !settings.HasText("Release checklist") || !settings.HasText("Voice notes") {
		t.Fatalf("archive settings missing archived threads (texts=%v)", settings.Texts())
	}
	if settings.HasText("Hidden side chat") {
		t.Fatal("archived side chat appeared in archive settings")
	}

	a.settings.archiveQuery = "voice"
	settings.Frame()
	if settings.HasText("Release checklist") || !settings.HasText("Voice notes") {
		t.Fatalf("archive search did not filter rows (texts=%v)", settings.Texts())
	}
	a.settings.archiveQuery = filepath.Base(projA.RootPath)
	settings.Frame()
	if !settings.HasText("Release checklist") || settings.HasText("Voice notes") {
		t.Fatalf("archive search did not match the project path (texts=%v)", settings.Texts())
	}
	a.settings.archiveQuery = ""
	settings.Frame()

	clickAccessLabel(t, settings, ui.RoleCheckBox, tx.ArchiveSelectAll())
	if len(a.settings.archiveSelected) != 2 {
		t.Fatalf("select all selected %d threads, want 2", len(a.settings.archiveSelected))
	}
	clickAccessLabel(t, settings, ui.RoleButton, tx.ArchiveRestoreSelected(2))
	if _, ok := a.agentFindSession(sessionA.ID); !ok {
		t.Fatal("batch restore did not restore the first archived thread")
	}
	if _, ok := a.agentFindSession(sessionB.ID); !ok {
		t.Fatal("batch restore did not restore the second archived thread")
	}

	a.agentArchiveSession(sessionA.ID)
	a.agentArchiveSession(sessionB.ID)
	settings.Frame()
	clickAccessLabel(t, settings, ui.RoleCheckBox, tx.ArchiveSelectAll())
	clickAccessLabel(t, settings, ui.RoleButton, tx.ArchiveDeleteSelected(2))
	if !a.settings.archiveDeleteOpen {
		t.Fatal("batch delete did not ask for confirmation")
	}
	clickAccessLabel(t, settings, ui.RoleButton, tx.ArchiveDeleteConfirmAction())
	if _, ok := a.agentFindSessionAny(sessionA.ID); ok {
		t.Fatal("batch delete kept the first archived thread")
	}
	if _, ok := a.agentFindSessionAny(sessionB.ID); ok {
		t.Fatal("batch delete kept the second archived thread")
	}
	if a.settings.archiveDeleteOpen {
		t.Fatal("delete confirmation stayed open")
	}
}

func TestArchiveSettingsOpenRestoresAndBindsThread(t *testing.T) {
	a, _, _, _, sessionA, _ := setupArchiveSettingsTestApp(t)
	tx := a.msg()
	settings := testpreview.NewTester(t, a.settingsView, 900, 720)
	a.settings.navigate(settingsCategoryIndexForTest("archive"))
	settings.Frame()
	clickAccessLabel(t, settings, ui.RoleButton, tx.ArchiveOpenThread("Release checklist"))
	if _, ok := a.agentFindSession(sessionA.ID); !ok {
		t.Fatal("Open did not restore the archived thread")
	}
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		t.Fatal("missing active workspace window")
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil || blk.SessionID != sessionA.ID {
		t.Fatalf("Open did not bind the restored thread to the active pane: %+v", blk)
	}
}

func TestArchiveSettingsDeleteConfirmationNamesSingleThread(t *testing.T) {
	a, _, _, _, sessionA, _ := setupArchiveSettingsTestApp(t)
	tx := a.msg()
	settings := testpreview.NewTester(t, a.settingsView, 900, 720)
	a.settings.navigate(settingsCategoryIndexForTest("archive"))
	a.archiveRequestDelete([]string{sessionA.ID})
	settings.Frame()
	if !settings.HasText(tx.ArchiveDeleteConfirmTitleNamed("Release checklist")) {
		t.Fatalf("delete confirmation did not name the thread (texts=%v)", settings.Texts())
	}
}

func TestArchiveSettingsRenderArtifacts(t *testing.T) {
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	a, _, _, _, sessionA, _ := setupArchiveSettingsTestApp(t)
	settings := testpreview.NewTester(t, a.settingsView, 900, 580)
	a.settings.navigate(settingsCategoryIndexForTest("archive"))
	save := func(name string) {
		t.Helper()
		settings.Frame()
		f, err := os.Create(filepath.Join(dir, "archive-settings-"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, settings.Image()); err != nil {
			t.Fatal(err)
		}
	}

	save("en-light")
	a.settings.archiveSelected[sessionA.ID] = true
	save("en-selected")
	a.settings.archiveQuery = "voice"
	save("en-search")
	a.settings.archiveQuery = "no-such-archive"
	save("en-empty-search")
	a.settings.archiveQuery = ""
	a.settings.archiveSelected = map[string]bool{}
	a.settings.archiveDeleteIDs = []string{sessionA.ID}
	a.settings.archiveDeleteOpen = true
	save("en-delete-confirm")
	a.settings.archiveDeleteOpen = false
	a.settings.archiveDeleteIDs = nil

	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 2
	settings.SetDark(true)
	save("zh-dark")
	settings.SetSize(760, 520)
	save("zh-dark-narrow")
}
