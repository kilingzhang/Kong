package settings

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestArchiveRestoreFamilyConfirmation(t *testing.T) {
	t.Parallel()
	host := newFakeHost()
	host.prefs.Interface.Language = "en"
	host.projects = []agentproto.Project{{ID: "proj-1", Name: "Kong"}}
	host.archived = []agentproto.Session{
		{ID: "p1", ProjectID: "proj-1", Title: "Parent Task", Status: "idle"},
		{ID: "c1", ProjectID: "proj-1", Title: "Lineage Child", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "p1"}},
		{ID: "c2", ProjectID: "proj-1", Title: "Manual Child", Status: "idle"},
		{ID: "det", ProjectID: "proj-1", Title: "Detached Child", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "p1"}},
	}
	host.groups = map[string]string{
		"c2":  "p1",
		"det": kongproto.SidebarSessionGroupDetached,
	}

	s := New(host)
	s.Navigate(CategoryIndex("sessions"))
	s.NavigateSubpage("archive")

	tt := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		s.RenderBody(c, p, card)
		s.renderOverlays(c, p)
	}, 920, 640, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()

	tx := locales.In("en")
	s.archiveRestoreIDs([]string{"p1"})
	tt.Frame()
	if !s.ArchiveFilter.Restore.Open {
		t.Fatal("expected archived parent with archived grouped children to open restore confirmation dialog")
	}
	if want := tx.ArchiveRestoreFamilyTitleNamed("Parent Task", 2); !tt.HasText(want) {
		t.Fatalf("missing family restore title %q in texts=%v", want, tt.Texts())
	}
	if want := tx.ArchiveRestoreFamilyDetail(2); !tt.HasText(want) {
		t.Fatalf("missing family restore detail %q in texts=%v", want, tt.Texts())
	}

	if err := tt.Click(tx.ArchiveRestoreOnlyThisAction()); err != nil {
		t.Fatalf("click Only This Session: %v", err)
	}
	tt.Frame()
	if s.ArchiveFilter.Restore.Open {
		t.Fatal("expected dialog to close after Only This Session")
	}
	if !slices.Equal(host.unarchivedIDs, []string{"p1"}) {
		t.Fatalf("Only This Session unarchived=%v, want [p1]", host.unarchivedIDs)
	}

	host.unarchivedIDs = nil
	s.archiveRestoreIDs([]string{"p1"})
	tt.Frame()
	if err := tt.Click(tx.ArchiveRestoreFamilyAction()); err != nil {
		t.Fatalf("click Unarchive All: %v", err)
	}
	tt.Frame()
	if s.ArchiveFilter.Restore.Open {
		t.Fatal("expected dialog to close after Unarchive All")
	}
	if !slices.Equal(host.unarchivedIDs, []string{"p1", "c1", "c2"}) {
		t.Fatalf("Unarchive All unarchived=%v, want [p1 c1 c2]", host.unarchivedIDs)
	}

	// Explicit multi-selection bypasses the confirmation modal and unarchives only selected IDs.
	host.unarchivedIDs = nil
	s.archiveRestoreIDs([]string{"p1", "c1"})
	tt.Frame()
	if s.ArchiveFilter.Restore.Open {
		t.Fatal("multi-ID restore must not open family confirmation modal")
	}
	if !slices.Equal(host.unarchivedIDs, []string{"p1", "c1"}) {
		t.Fatalf("multi-ID restore unarchived=%v, want [p1 c1]", host.unarchivedIDs)
	}
}
