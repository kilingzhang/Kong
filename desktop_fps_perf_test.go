//go:build !ios && !android

package main

import (
	chat "kong/internal/ui/chat"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/ui/chat/gitpanel"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
)

func seedDesktopFPSApp(tb testing.TB, numSessions, numTurns, material int) (*app, agentproto.Project, agentproto.Session, *UIBlock, *chat.SessionView) {
	tb.Helper()
	a, proj, sess, blk, sv := seedMobileFPSApp(tb, numSessions, numTurns, material)
	d := true
	a.wsCtrl().NavB.PlatformDesktopOverride = &d
	a.prefs.Interface.Layout = 1 // Left sidebar (default macOS layout)
	a.prefs.Interface.GlassPanes = true
	a.collapsed = false
	a.wsCtrl().NavA.CompactWorkspace = false
	a.wsCtrl().NavA.PhoneWorkspace = false
	a.wsCtrl().NavA.PhoneOnSessionList = false
	return a, proj, sess, blk, sv
}

func newDesktopFPSTester(a *app) *ui.Tester {
	prefs := ui.Preferences{Pointer: ui.PointerFine, NoHover: false, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 1440, 900, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetScale(2)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	tt.SetVibrancy(true)
	tt.Frame()
	tt.Frame()
	tt.Frame()
	// Let one-shot entrance animations settle so steady-state scrolling measures 1 real frame/op.
	for range 8 {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
	}
	return tt
}

func BenchmarkDesktopChatScroll40TurnsGlass(b *testing.B) {
	a, _, _, blk, _ := seedDesktopFPSApp(b, 120, 40, 0)
	tt := newDesktopFPSTester(a)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Creating.PinnedBottom = false
	maxY := pv.Scroll.MaxY
	if maxY < 400 {
		b.Fatalf("expected scrollable desktop 40-turn chat, got maxY=%.1f", maxY)
	}
	// Pre-scroll away from bottom and let the Jump-to-Latest pill entrance settle.
	pv.Scroll.Y = maxY * 0.5
	for range 8 {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pv.Scroll.Y = float32((i*67)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkDesktopChatScroll40TurnsClassic(b *testing.B) {
	a, _, _, blk, _ := seedDesktopFPSApp(b, 120, 40, 1)
	tt := newDesktopFPSTester(a)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Creating.PinnedBottom = false
	maxY := pv.Scroll.MaxY
	if maxY < 400 {
		b.Fatalf("expected scrollable desktop 40-turn chat (classic), got maxY=%.1f", maxY)
	}
	pv.Scroll.Y = maxY * 0.5
	for range 8 {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pv.Scroll.Y = float32((i*67)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkDesktopSidebarScroll120Glass(b *testing.B) {
	a, _, _, _, _ := seedDesktopFPSApp(b, 120, 20, 0)
	tt := newDesktopFPSTester(a)
	maxY := a.chatCtrl().State.SidebarShelves.SidebarListScroll.MaxY
	if maxY < 200 {
		b.Fatalf("expected scrollable desktop sidebar, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.chatCtrl().State.SidebarShelves.SidebarListScroll.Y = float32((i*41)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkDesktopMouseMoveHoverGlass(b *testing.B) {
	a, _, _, _, _ := seedDesktopFPSApp(b, 120, 20, 0)
	tt := newDesktopFPSTester(a)
	// Hover across sidebar rows and chat canvas (steady 1-frame moves).
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		x := float32(60 + (i%4)*45)
		y := float32(120 + (i%12)*55)
		tt.Move(x, y)
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkDesktopMultiSplitChatAndGitGlass(b *testing.B) {
	a, proj, _, blk, _ := seedDesktopFPSApp(b, 120, 20, 0)
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	gitBlkID := wl.SplitBlock(blk.ID, "horizontal", blockKindGitChanges)
	win.FocusedBlockID = gitBlkID
	gitBlk := wl.Blocks[gitBlkID]
	gitBlk.ProjectID = proj.ID
	gitBlk.GitChangesBaseRef = "HEAD"
	gp := a.gitPanel().EnsurePane(gitBlkID)
	gp.ServerID = localServerID
	gp.RootPath = proj.RootPath
	gp.BaseRef = "HEAD"
	gp.HasLoaded = true
	gp.SummaryLoading = false
	gp.SplitDrag.FilesCollapsed = false
	var files []kongrpc.FSGitFileChange
	for i := 0; i < 60; i++ {
		files = append(files, kongrpc.FSGitFileChange{
			Path:      fmt.Sprintf("internal/desktop/pkg_%02d/render_%02d.go", i/10, i),
			Status:    "M",
			Additions: 42,
			Deletions: 18,
		})
	}
	gp.Summary = kongrpc.FSGitSummaryOutput{IsRepo: true, Branch: "main", ChangedFiles: len(files), Files: files}
	gp.SelectedPath = files[0].Path
	var diffLines strings.Builder
	diffLines.WriteString("diff --git a/render.go b/render.go\n--- a/render.go\n+++ a/render.go\n")
	for h := 0; h < 20; h++ {
		fmt.Fprintf(&diffLines, "@@ -%d,30 +%d,30 @@ func renderDesktop_%02d()\n", h*30+1, h*30+1, h)
		for l := 0; l < 10; l++ {
			fmt.Fprintf(&diffLines, " \tcontextLine := computeRowOffset(%d, %d)\n", h, l)
			fmt.Fprintf(&diffLines, "-\toldCost := renderAllRows(%d, %d)\n", h, l)
			fmt.Fprintf(&diffLines, "+\tnewCost := renderWindow(%d, %d)\n", h, l)
		}
	}
	gp.FileDiffs[files[0].Path] = &gitpanel.FileDiffCache{Data: kit.ParsePatchPreview(diffLines.String())}

	tt := newDesktopFPSTester(a)
	maxY := gp.SplitDrag.DiffScroll.MaxY
	if maxY < 200 {
		b.Fatalf("expected scrollable desktop git diff, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		gp.SplitDrag.DiffScroll.Y = float32((i*47)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkDesktopSettingsThemesScroll(b *testing.B) {
	a, _, _, _, _ := seedDesktopFPSApp(b, 20, 2, 0)
	a.settings.Nav.Selected = settingsui.CategoryIndex("appearance")
	prefs := ui.Preferences{Pointer: ui.PointerFine, NoHover: false, ReduceMotion: false}
	tt := ui.NewTesterWith(a.settingsView, 920, 680, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetScale(2)
	tt.Frame()
	tt.Frame()
	maxY := a.settings.Nav.DetailScroll.MaxY
	if maxY < 100 {
		b.Fatalf("expected scrollable appearance settings, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.settings.Nav.DetailScroll.Y = float32((i*37)%int(maxY-20)) + 10
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkDesktopSettingsArchive150Scroll(b *testing.B) {
	a, proj, _, _, _ := seedDesktopFPSApp(b, 10, 2, 0)
	now := time.Now().UnixMilli()
	archived := make([]agentproto.Session, 0, 150)
	for i := 0; i < 150; i++ {
		at := now - int64(i)*60000
		archived = append(archived, agentproto.Session{
			ID:         fmt.Sprintf("arch-%03d", i),
			ProjectID:  proj.ID,
			Title:      fmt.Sprintf("Archived Thread #%03d — Investigate PC frame rate drop across all pages", i+1),
			UpdatedAt:  at,
			ArchivedAt: &at,
		})
	}
	a.chatCtrl().State.Index.ArchivedSessions = archived
	a.gwMgr().MarkArchivedSessionsStale(localServerID, true)
	a.settings.Navigate(settingsui.CategoryIndex("sessions"))
	a.settings.NavigateSubpage("archive")
	prefs := ui.Preferences{Pointer: ui.PointerFine, NoHover: false, ReduceMotion: false}
	tt := ui.NewTesterWith(a.settingsView, 920, 680, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetScale(2)
	tt.Frame()
	tt.Frame()
	maxY := a.settings.Nav.DetailScroll.MaxY
	if maxY < 200 {
		b.Fatalf("expected scrollable archive settings, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.settings.Nav.DetailScroll.Y = float32((i*47)%int(maxY-20)) + 10
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkDesktopSettingsShortcutsScroll(b *testing.B) {
	a, _, _, _, _ := seedDesktopFPSApp(b, 10, 2, 0)
	a.settings.Nav.Selected = settingsui.CategoryIndex("shortcuts")
	prefs := ui.Preferences{Pointer: ui.PointerFine, NoHover: false, ReduceMotion: false}
	tt := ui.NewTesterWith(a.settingsView, 920, 680, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetScale(2)
	tt.Frame()
	tt.Frame()
	maxY := a.settings.Nav.DetailScroll.MaxY
	if maxY < 200 {
		b.Fatalf("expected scrollable shortcuts settings, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.settings.Nav.DetailScroll.Y = float32((i*43)%int(maxY-20)) + 10
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func TestDesktopIdleZeroPendingFramesAndSingleFrameScroll(t *testing.T) {
	a, _, _, blk, sv := seedDesktopFPSApp(t, 120, 40, 0)
	var views int
	wrap := func(c *ui.Context) {
		views++
		a.view(c)
	}
	prefs := ui.Preferences{Pointer: ui.PointerFine, NoHover: false, ReduceMotion: false}
	tt := ui.NewTesterWith(wrap, 1440, 900, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetScale(2)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	tt.SetVibrancy(true)
	for range 10 {
		tt.Advance(100 * time.Millisecond)
		tt.Frame()
	}
	views = 0
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if views != 1 || tt.FramePending() {
		t.Fatalf("expected idle desktop to settle in 1 view with FramePending=false, got views=%d pending=%v", views, tt.FramePending())
	}

	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Creating.PinnedBottom = false
	pv.Scroll.Y = pv.Scroll.MaxY * 0.5
	for range 10 {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
	}
	views = 0
	pv.Scroll.Y = pv.Scroll.MaxY * 0.4
	tt.Advance(8 * time.Millisecond)
	tt.Frame()
	if views > 2 || tt.FramePending() {
		t.Fatalf("expected steady desktop chat scroll to settle in <=2 views with FramePending=false, got views=%d pending=%v", views, tt.FramePending())
	}
	if len(sv.TurnCache.CachedTurnLabels) != 40 {
		t.Fatalf("expected 40 cached turn minimap labels on sv, got %d", len(sv.TurnCache.CachedTurnLabels))
	}
	// Verify desktop lookup maps match linear scans accurately.
	for _, s := range a.chatCtrl().State.Index.Sessions {
		got, ok := a.chatCtrl().AgentFindSession(s.ID)
		if !ok || got.ID != s.ID {
			t.Fatalf("agentFindSession(%q) failed: ok=%v got=%q", s.ID, ok, got.ID)
		}
	}
	for _, pr := range a.chatCtrl().State.Index.Projects {
		got, ok := a.chatCtrl().AgentFindProject(pr.ID)
		if !ok || got.ID != pr.ID {
			t.Fatalf("agentFindProject(%q) failed: ok=%v got=%q", pr.ID, ok, got.ID)
		}
	}
}

func TestDesktopArchiveSettingsVirtualScrollAndCache(t *testing.T) {
	a, proj, _, _, _ := seedDesktopFPSApp(t, 10, 2, 0)
	now := time.Now().UnixMilli()
	archived := make([]agentproto.Session, 0, 150)
	for i := 0; i < 150; i++ {
		at := now - int64(i)*60000
		archived = append(archived, agentproto.Session{
			ID:         fmt.Sprintf("arch-%03d", i),
			ProjectID:  proj.ID,
			Title:      fmt.Sprintf("Archived Thread #%03d", i+1),
			UpdatedAt:  at,
			ArchivedAt: &at,
		})
	}
	a.chatCtrl().State.Index.ArchivedSessions = archived
	a.gwMgr().MarkArchivedSessionsStale(localServerID, true)
	a.settings.Navigate(settingsui.CategoryIndex("sessions"))
	a.settings.NavigateSubpage("archive")
	prefs := ui.Preferences{Pointer: ui.PointerFine, NoHover: false, ReduceMotion: false}
	tt := ui.NewTesterWith(a.settingsView, 920, 680, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetScale(2)
	tt.Frame()
	tt.Frame()

	countMounted := func() int {
		n := 0
		for _, txt := range tt.Texts() {
			if strings.HasPrefix(txt, "Archived Thread #") {
				n++
			}
		}
		return n
	}
	if m := countMounted(); m == 0 || m > 50 {
		t.Fatalf("expected virtualized archive settings to mount 1..50 rows, got %d", m)
	}
	if !a.settings.ArchiveCache.Valid || len(a.settings.ArchiveCache.All) != 150 {
		t.Fatalf("expected archiveCache to hold 150 cached archived sessions")
	}
	firstPtr := &a.settings.ArchiveCache.All[0]
	a.settings.Nav.DetailScroll.Y = a.settings.Nav.DetailScroll.MaxY * 0.6
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if &a.settings.ArchiveCache.All[0] != firstPtr {
		t.Fatalf("expected archiveCache slice to be reused across scroll frames")
	}
}
