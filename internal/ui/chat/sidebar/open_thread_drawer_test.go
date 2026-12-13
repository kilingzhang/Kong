package sidebar

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func familyIDs(families []SessionFamily) []string {
	ids := make([]string, len(families))
	for i := range families {
		ids[i] = families[i].Parent.ID
	}
	return ids
}

// The open thread never hides inside a folded drawer: a task that starts
// running moves the Working drawer's way, and an old thread opened from search
// belongs to the Older drawer, yet both stay in the main list while open.
func TestSidebarOpenThreadStaysOutOfFoldedDrawers(t *testing.T) {
	now := time.Now()
	nowMs := now.UnixMilli()
	proj := agentproto.Project{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}
	host := &testHost{
		projects: []agentproto.Project{proj},
		motion:   int(kit.MotionOff),
		sessions: []agentproto.Session{
			{ID: "recent-a", ProjectID: proj.ID, Title: "Recent A", Status: "idle", CreatedAt: nowMs - 120_000, UpdatedAt: nowMs - 60_000},
			{ID: "recent-b", ProjectID: proj.ID, Title: "Recent B", Status: "idle", CreatedAt: nowMs - 180_000, UpdatedAt: nowMs - 120_000},
			{ID: "other-run", ProjectID: proj.ID, Title: "Other Run", Status: "running", TurnStartedAt: &nowMs, CreatedAt: nowMs - 300_000, UpdatedAt: nowMs - 30_000},
			{ID: "new-task", ProjectID: proj.ID, Title: "New Task", Status: "running", TurnStartedAt: &nowMs, CreatedAt: nowMs - 1_000, UpdatedAt: nowMs - 1_000},
			{ID: "old-thread", ProjectID: proj.ID, Title: "Old Thread", Status: "idle", CreatedAt: nowMs - 72*3600_000, UpdatedAt: nowMs - 48*3600_000},
		},
		activeID: "new-task",
	}
	shelves := ShelfState{}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, &ui.Theme{}, p, kit.Metrics(false), 10)
		})
	}, 288, 680)
	shown := func() (working, recents, older []string) {
		w, _, r, _, o, _, _ := ctrl.FamilyBuckets(now)
		w, r, o = ctrl.KeepActiveFamilyOutOfFoldedDrawers(host.activeID, w, r, o)
		r = ctrl.KeepActiveSidebarRecentFamilies(host.activeID, r)
		return familyIDs(w), familyIDs(r), familyIDs(o)
	}

	// A new task that is already running shows at the top of the list, not
	// in the folded Working drawer; the drawer keeps the other running task.
	tt.Frame()
	if !tt.HasText("New Task") {
		t.Fatalf("open running task hidden in the folded Working drawer; texts=%v", tt.Texts())
	}
	if tt.HasText("Other Run") {
		t.Fatalf("folded Working drawer shows its rows; texts=%v", tt.Texts())
	}
	working, recents, _ := shown()
	if !slices.Equal(working, []string{"other-run"}) || len(recents) == 0 || recents[0] != "new-task" {
		t.Fatalf("working=%v recents=%v, want new-task first in Recents and only other-run in Working", working, recents)
	}

	// Unfolding the drawer keeps the open task where it is.
	shelves.WorkingExpanded = true
	tt.Frame()
	if working, recents, _ = shown(); slices.Contains(working, "new-task") || recents[0] != "new-task" {
		t.Fatalf("open task moved when the drawer unfolded: working=%v recents=%v", working, recents)
	}

	// A thread opened from inside the unfolded drawer stays there; the task
	// opened before goes back to its drawer.
	host.activeID = "other-run"
	tt.Frame()
	if working, recents, _ = shown(); !slices.Contains(working, "other-run") || !slices.Contains(working, "new-task") || slices.Contains(recents, "other-run") {
		t.Fatalf("thread opened in the unfolded drawer moved: working=%v recents=%v", working, recents)
	}

	// Folding the drawer while it is open brings it into the list.
	shelves.WorkingExpanded = false
	tt.Frame()
	if !tt.HasText("Other Run") {
		t.Fatalf("open thread hidden after folding its drawer; texts=%v", tt.Texts())
	}

	// A Recents thread that starts running while open keeps its place.
	_ = tt.Click("Recent B")
	tt.Frame()
	if host.activeID != "recent-b" {
		t.Fatalf("clicking Recent B opened %q", host.activeID)
	}
	_, before, _ := shown()
	host.sessions[1].Status = "running"
	host.sessions[1].TurnStartedAt = &nowMs
	host.sessions[1].UpdatedAt = nowMs
	tt.Frame()
	_, after, _ := shown()
	if slices.Index(after, "recent-b") != slices.Index(before, "recent-b") {
		t.Fatalf("Recent B jumped when it started running: before=%v after=%v", before, after)
	}

	// An old thread opened from search shows in the list, not in the folded
	// Older drawer.
	host.activeID = "old-thread"
	tt.Frame()
	if !tt.HasText("Old Thread") {
		t.Fatalf("open old thread hidden in the folded Older drawer; texts=%v", tt.Texts())
	}
	if _, recents, older := shown(); recents[0] != "old-thread" || slices.Contains(older, "old-thread") {
		t.Fatalf("recents=%v older=%v, want old-thread first in Recents", recents, older)
	}
}
