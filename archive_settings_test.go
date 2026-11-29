package main

import (
	"image/png"
	"kong/internal/agentproto"
	settingsui "kong/internal/ui/settings"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func setupArchiveSettingsTestApp(t *testing.T) (*app, *agentsvc.Service, agentproto.Project, agentproto.Project, agentproto.Session, agentproto.Session) {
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
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().ApplyAgentIndex(h.svc.Index())
	a.chatCtrl().AgentArchiveSession(sessionA.ID)
	a.chatCtrl().AgentArchiveSession(sessionB.ID)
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
	a.chatCtrl().State.Index.ArchivedSessions = append(a.chatCtrl().State.Index.ArchivedSessions, agentproto.Session{
		ID:        "archived-side-chat",
		ProjectID: projA.ID,
		Title:     "Hidden side chat",
		Lineage: agentproto.SessionLineage{
			Kind:            agentproto.LineageKindSideChatFleeting,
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
	sessionsIndex := settingsui.CategoryIndex("sessions")
	if sessionsIndex < 0 {
		t.Fatal("missing sessions settings category")
	}
	a.settings.Navigate(sessionsIndex)
	a.settings.NavigateSubpage("archive")
	settings.Frame()
	if !settings.HasText("Release checklist") || !settings.HasText("Voice notes") {
		t.Fatalf("archive settings missing archived threads (texts=%v)", settings.Texts())
	}
	if settings.HasText("Hidden side chat") {
		t.Fatal("archived side chat appeared in archive settings")
	}

	a.settings.ArchiveFilter.Query = "voice"
	settings.Frame()
	if settings.HasText("Release checklist") || !settings.HasText("Voice notes") {
		t.Fatalf("archive search did not filter rows (texts=%v)", settings.Texts())
	}
	a.settings.ArchiveFilter.Query = filepath.Base(projA.RootPath)
	settings.Frame()
	if !settings.HasText("Release checklist") || settings.HasText("Voice notes") {
		t.Fatalf("archive search did not match the project path (texts=%v)", settings.Texts())
	}
	a.settings.ArchiveFilter.Query = ""
	settings.Frame()

	clickAccessLabel(t, settings, ui.RoleCheckBox, tx.ArchiveSelectAll())
	if len(a.settings.ArchiveFilter.Selected) != 2 {
		t.Fatalf("select all selected %d threads, want 2", len(a.settings.ArchiveFilter.Selected))
	}
	clickAccessLabel(t, settings, ui.RoleButton, tx.ArchiveRestoreSelected(2))
	if _, ok := a.chatCtrl().AgentFindSession(sessionA.ID); !ok {
		t.Fatal("batch restore did not restore the first archived thread")
	}
	if _, ok := a.chatCtrl().AgentFindSession(sessionB.ID); !ok {
		t.Fatal("batch restore did not restore the second archived thread")
	}

	a.chatCtrl().AgentArchiveSession(sessionA.ID)
	a.chatCtrl().AgentArchiveSession(sessionB.ID)
	settings.Frame()
	clickAccessLabel(t, settings, ui.RoleCheckBox, tx.ArchiveSelectAll())
	clickAccessLabel(t, settings, ui.RoleButton, tx.ArchiveDeleteSelected(2))
	if !a.settings.ArchiveFilter.DeleteOpen {
		t.Fatal("batch delete did not ask for confirmation")
	}
	clickAccessLabel(t, settings, ui.RoleButton, tx.ArchiveDeleteConfirmAction())
	if _, ok := a.chatCtrl().AgentFindSessionAny(sessionA.ID); ok {
		t.Fatal("batch delete kept the first archived thread")
	}
	if _, ok := a.chatCtrl().AgentFindSessionAny(sessionB.ID); ok {
		t.Fatal("batch delete kept the second archived thread")
	}
	if a.settings.ArchiveFilter.DeleteOpen {
		t.Fatal("delete confirmation stayed open")
	}
}

func TestArchiveSettingsOpenRestoresAndBindsThread(t *testing.T) {
	a, _, _, _, sessionA, _ := setupArchiveSettingsTestApp(t)
	tx := a.msg()
	settings := testpreview.NewTester(t, a.settingsView, 900, 720)
	a.settings.Navigate(settingsui.CategoryIndex("sessions"))
	a.settings.NavigateSubpage("archive")
	settings.Frame()
	clickAccessLabel(t, settings, ui.RoleButton, tx.ArchiveOpenThread("Release checklist"))
	if _, ok := a.chatCtrl().AgentFindSession(sessionA.ID); !ok {
		t.Fatal("Open did not restore the archived thread")
	}
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		t.Fatal("missing active workspace window")
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil || blk.SessionID != sessionA.ID {
		t.Fatalf("Open did not bind the restored thread to the active pane: %+v", blk)
	}
}

func TestArchiveSettingsDeleteConfirmationNamesSingleThread(t *testing.T) {
	a, _, _, _, _, _ := setupArchiveSettingsTestApp(t)
	tx := a.msg()
	settings := testpreview.NewTester(t, a.settingsView, 900, 720)
	a.settings.Navigate(settingsui.CategoryIndex("sessions"))
	a.settings.NavigateSubpage("archive")
	settings.Frame()
	delBtn := requireButtonByAccessOrText(t, settings, tx.ArchiveDeleteThread("Release checklist"))
	settings.ClickAt(delBtn.X+delBtn.W/2, delBtn.Y+delBtn.H/2)
	settings.Frame()
	if !settings.HasText(tx.ArchiveDeleteConfirmTitleNamed("Release checklist")) {
		t.Fatalf("delete confirmation did not name the thread (texts=%v)", settings.Texts())
	}
}

func TestArchiveSettingsAutoArchiveSettledSelectorAndSweep(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: t.TempDir(),
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	// Start with 30d so we can settle a thread 5 days ago without archiving it yet.
	svc.ConfigureArchivePolicy(t.Context(), agentproto.ArchivePolicyConfig{SettledAfter: agentproto.AutoArchiveSettled30d})
	proj, _, err := svc.AddProject("Alpha", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Five days settled", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(-5 * 24 * time.Hour)
	if _, _, err := svc.SetSessionSettled(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * 24 * time.Hour)

	prefPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefPath)

	a := newApp()
	a.persistSettings = true
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true

	if a.prefs.Archive.AutoArchiveSettledAfter != agentproto.AutoArchiveSettled30d {
		t.Fatalf("expected client to pull service policy 30d, got %q", a.prefs.Archive.AutoArchiveSettledAfter)
	}

	tx := a.msg()
	settings := testpreview.NewTester(t, a.settingsView, 900, 720)
	a.settings.Navigate(settingsui.CategoryIndex("sessions"))
	settings.Frame()

	if !settings.HasText(tx.ArchiveAutoSettledLabel()) {
		t.Fatalf("missing auto-archive settled label (texts=%v)", settings.Texts())
	}

	// Open the select popup and pick "3 days" -> should persist and immediately archive the 5d-old settled thread.
	clickAccessLabel(t, settings, ui.RolePopUpButton, tx.ArchiveAutoSettledLabel())
	click(t, settings, tx.ArchiveAutoSettled3d())
	settings.Frame()

	if a.prefs.Archive.AutoArchiveSettledAfter != agentproto.AutoArchiveSettled3d {
		t.Fatalf("pref after selecting 3d = %q, want 3d", a.prefs.Archive.AutoArchiveSettledAfter)
	}
	if svc.ArchivePolicy().SettledAfter != agentproto.AutoArchiveSettled3d {
		t.Fatalf("service policy after selecting 3d = %q, want 3d", svc.ArchivePolicy().SettledAfter)
	}
	if _, ok := a.chatCtrl().AgentFindSession(sess.ID); ok {
		t.Fatal("expected 5d-old settled session to move out of active sessions after switching to 3d")
	}
	a.settings.NavigateSubpage("archive")
	settings.Frame()
	if !settings.HasText("Five days settled") {
		t.Fatalf("expected auto-archived thread to appear in Archive subpage list (texts=%v)", settings.Texts())
	}

	// Verify MeshProfile carries the updated archive setting (zero client preferences.json disk files).
	if a.profileSync().Current().Archive.AutoArchiveSettledAfter != agentproto.AutoArchiveSettled3d {
		t.Fatalf("persisted MeshProfile archive policy = %q, want 3d", a.profileSync().Current().Archive.AutoArchiveSettledAfter)
	}
	if _, err := os.Stat(prefPath); !os.IsNotExist(err) {
		t.Fatalf("stateless client must not write legacy preferences.json, got err=%v", err)
	}

	click(t, settings, tx.NavBack())
	settings.Frame()
	clickAccessLabel(t, settings, ui.RolePopUpButton, tx.ArchiveAutoSettledLabel())
	click(t, settings, tx.ArchiveAutoSettledOff())
	settings.Frame()
	if a.profileSync().Current().Archive.AutoArchiveSettledAfter != agentproto.AutoArchiveSettledOff {
		t.Fatalf("persisted MeshProfile off policy = %q, want off", a.profileSync().Current().Archive.AutoArchiveSettledAfter)
	}

	// Verify bilingual Settings search finds Sessions & Workspaces for auto-archive keywords.
	sessionsCat := settingsui.Categories[settingsui.CategoryIndex("sessions")]
	for _, query := range []string{"auto-archive", "自动归档", "已完结"} {
		a.settings.Nav.Query = query
		if !a.settings.Matches(sessionsCat, tx) {
			t.Fatalf("expected settings search %q to match Sessions category", query)
		}
	}
	a.settings.Nav.Query = ""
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
	a.settings.Navigate(settingsui.CategoryIndex("sessions"))
	a.settings.NavigateSubpage("archive")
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
	a.settings.ArchiveFilter.Selected[sessionA.ID] = true
	save("en-selected")
	a.settings.ArchiveFilter.Query = "voice"
	save("en-search")
	a.settings.ArchiveFilter.Query = "no-such-archive"
	save("en-empty-search")
	a.settings.ArchiveFilter.Query = ""
	a.settings.ArchiveFilter.Selected = map[string]bool{}
	a.settings.ArchiveFilter.DeleteIDs = []string{sessionA.ID}
	a.settings.ArchiveFilter.DeleteOpen = true
	save("en-delete-confirm")
	a.settings.ArchiveFilter.DeleteOpen = false
	a.settings.ArchiveFilter.DeleteIDs = nil

	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 2
	settings.SetDark(true)
	save("zh-dark")
	settings.SetSize(760, 520)
	save("zh-dark-narrow")
}
