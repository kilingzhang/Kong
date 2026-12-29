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

// The open thread never hides inside a folded drawer while Working keeps every
// running session: on desktop a newly running task stays visible in Recents
// while Working is folded and remains in Working when unfolded; on phone roots
// the session list has no active side-by-side thread so running sessions stay
// solely in Working.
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

	// A new task that is already running shows at the top of Recents while Working
	// is folded, and Working keeps every running task (including the open one).
	tt.Frame()
	if !tt.HasText("New Task") {
		t.Fatalf("open running task hidden in the folded Working drawer; texts=%v", tt.Texts())
	}
	if tt.HasText("Other Run") {
		t.Fatalf("folded Working drawer shows its rows; texts=%v", tt.Texts())
	}
	working, recents, _ := shown()
	if !slices.Contains(working, "new-task") || !slices.Contains(working, "other-run") || len(recents) == 0 || recents[0] != "new-task" {
		t.Fatalf("working=%v recents=%v, want both running tasks in Working and new-task first in Recents", working, recents)
	}

	// Unfolding the Working drawer displays every running session inside Working
	// without duplicating the open task in Recents.
	shelves.WorkingExpanded = true
	tt.Frame()
	if working, recents, _ = shown(); !slices.Contains(working, "new-task") || !slices.Contains(working, "other-run") || slices.Contains(recents, "new-task") {
		t.Fatalf("unexpected buckets when Working unfolded: working=%v recents=%v", working, recents)
	}
	if !tt.HasText("New Task") || !tt.HasText("Other Run") {
		t.Fatalf("expected both running tasks visible inside unfolded Working drawer; texts=%v", tt.Texts())
	}

	// A thread opened from inside the unfolded drawer stays in Working.
	host.activeID = "other-run"
	tt.Frame()
	if working, recents, _ = shown(); !slices.Contains(working, "other-run") || !slices.Contains(working, "new-task") || slices.Contains(recents, "other-run") {
		t.Fatalf("thread opened in the unfolded drawer moved: working=%v recents=%v", working, recents)
	}

	// Folding the drawer while it is open surfaces it in Recents while keeping Working intact.
	shelves.WorkingExpanded = false
	tt.Frame()
	if !tt.HasText("Other Run") {
		t.Fatalf("open thread hidden after folding its drawer; texts=%v", tt.Texts())
	}
	if working, recents, _ = shown(); !slices.Contains(working, "other-run") || !slices.Contains(working, "new-task") || recents[0] != "other-run" {
		t.Fatalf("folded Working lost running task or failed to surface active task: working=%v recents=%v", working, recents)
	}

	// A Recents thread that starts running while open keeps its place in Recents
	// when Working is folded, and is also included in Working.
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
	working, after, _ := shown()
	if slices.Index(after, "recent-b") != slices.Index(before, "recent-b") || !slices.Contains(working, "recent-b") {
		t.Fatalf("Recent B jumped or vanished from Working when it started running: before=%v after=%v working=%v", before, after, working)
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

func TestPhoneSessionListKeepsRunningSessionsInWorkingDrawer(t *testing.T) {
	now := time.Now()
	nowMs := now.UnixMilli()
	proj := agentproto.Project{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}
	host := &mobileFeelHost{
		testHost: testHost{
			projects: []agentproto.Project{proj},
			motion:   int(kit.MotionOff),
			sessions: []agentproto.Session{
				{ID: "recent-a", ProjectID: proj.ID, Title: "Recent Idle", Status: "idle", CreatedAt: nowMs - 120_000, UpdatedAt: nowMs - 60_000},
				{ID: "run-1", ProjectID: proj.ID, Title: "Kong Bots vs Grok", Status: "running", TurnStartedAt: &nowMs, CreatedAt: nowMs - 30_000, UpdatedAt: nowMs - 30_000},
				{ID: "run-2", ProjectID: proj.ID, Title: "Pull Latest Repo", Status: "running", TurnStartedAt: &nowMs, CreatedAt: nowMs - 60_000, UpdatedAt: nowMs - 40_000},
			},
			// Simulate background chat block still bound to run-1 after returning to phone list.
			activeID: "run-1",
		},
		phoneRoot: true,
		touchUI:   true,
		vp:        kit.ViewportProfile{WindowW: 393, WindowH: 852, UsableW: 393, UsableH: 759, PhoneLayout: true},
	}
	shelves := ShelfState{}
	ctrl := New(host, &SearchState{PhonePage: kit.PhonePageAll, ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, &ui.Theme{}, p, kit.Metrics(false), 10)
		})
	}, 393, 852)

	tt.Frame()
	if tt.HasText("Kong Bots vs Grok") {
		t.Fatalf("running session must stay inside folded Working drawer on phone list, not Recents; texts=%v", tt.Texts())
	}
	shelves.WorkingExpanded = true
	tt.Frame()
	if !tt.HasText("Kong Bots vs Grok") || !tt.HasText("Pull Latest Repo") {
		t.Fatalf("expected all running sessions inside expanded Working drawer on phone list; texts=%v", tt.Texts())
	}
	workHdr, okWork := tt.Find(host.Tx(nil).SidebarWorkingShelf())
	run1Rect, okRun1 := tt.Find("Kong Bots vs Grok")
	if !okWork || !okRun1 || run1Rect.Y <= workHdr.Y {
		t.Fatalf("expected Kong Bots vs Grok under Working header (work=%.1f row=%.1f ok=%v,%v)", workHdr.Y, run1Rect.Y, okWork, okRun1)
	}
}
