//go:build !ios && !android

package main

import (
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
)

func seedDesktopFPSApp(tb testing.TB, numSessions, numTurns, material int) (*app, agentproto.Project, agentproto.Session, *UIBlock, *agentSessionView) {
	tb.Helper()
	a, proj, sess, blk, sv := seedMobileFPSApp(tb, numSessions, numTurns, material)
	d := true
	a.compactNavB.platformDesktopOverride = &d
	a.prefs.Interface.Layout = 1 // Left sidebar (default macOS layout)
	a.prefs.Interface.GlassPanes = true
	a.collapsed = false
	a.compactNavA.compactWorkspace = false
	a.compactNavA.phoneWorkspace = false
	a.compactNavA.phoneOnSessionList = false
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
	pv := a.agent.ensurePaneView(blk.ID)
	pv.creating.pinnedBottom = false
	maxY := pv.scroll.MaxY
	if maxY < 400 {
		b.Fatalf("expected scrollable desktop 40-turn chat, got maxY=%.1f", maxY)
	}
	// Pre-scroll away from bottom and let the Jump-to-Latest pill entrance settle.
	pv.scroll.Y = maxY * 0.5
	for range 8 {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pv.scroll.Y = float32((i*67)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkDesktopChatScroll40TurnsClassic(b *testing.B) {
	a, _, _, blk, _ := seedDesktopFPSApp(b, 120, 40, 1)
	tt := newDesktopFPSTester(a)
	pv := a.agent.ensurePaneView(blk.ID)
	pv.creating.pinnedBottom = false
	maxY := pv.scroll.MaxY
	if maxY < 400 {
		b.Fatalf("expected scrollable desktop 40-turn chat (classic), got maxY=%.1f", maxY)
	}
	pv.scroll.Y = maxY * 0.5
	for range 8 {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pv.scroll.Y = float32((i*67)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkDesktopSidebarScroll120Glass(b *testing.B) {
	a, _, _, _, _ := seedDesktopFPSApp(b, 120, 20, 0)
	tt := newDesktopFPSTester(a)
	maxY := a.agent.sidebarShelves.sidebarListScroll.MaxY
	if maxY < 200 {
		b.Fatalf("expected scrollable desktop sidebar, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.agent.sidebarShelves.sidebarListScroll.Y = float32((i*41)%int(maxY-40)) + 20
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
	wl := a.ensureLayout()
	win := wl.activeWindow()
	gitBlkID := wl.splitBlock(blk.ID, "horizontal", blockKindGitChanges)
	win.FocusedBlockID = gitBlkID
	gitBlk := wl.Blocks[gitBlkID]
	gitBlk.ProjectID = proj.ID
	gitBlk.GitChangesBaseRef = "HEAD"
	gp := a.ensureGitChangesPane(gitBlkID)
	gp.serverID = localServerID
	gp.rootPath = proj.RootPath
	gp.baseRef = "HEAD"
	gp.hasLoaded = true
	gp.summaryLoading = false
	gp.splitDrag.filesCollapsed = false
	var files []kongrpc.FSGitFileChange
	for i := 0; i < 60; i++ {
		files = append(files, kongrpc.FSGitFileChange{
			Path:      fmt.Sprintf("internal/desktop/pkg_%02d/render_%02d.go", i/10, i),
			Status:    "M",
			Additions: 42,
			Deletions: 18,
		})
	}
	gp.summary = kongrpc.FSGitSummaryOutput{IsRepo: true, Branch: "main", ChangedFiles: len(files), Files: files}
	gp.selectedPath = files[0].Path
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
	gp.fileDiffs[files[0].Path] = &gitChangesFileDiffCache{data: parsePatchPreview(diffLines.String())}

	tt := newDesktopFPSTester(a)
	maxY := gp.splitDrag.diffScroll.MaxY
	if maxY < 200 {
		b.Fatalf("expected scrollable desktop git diff, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		gp.splitDrag.diffScroll.Y = float32((i*47)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkDesktopFilePreviewDiffScrollGlass(b *testing.B) {
	a, proj, _, blk, _ := seedDesktopFPSApp(b, 120, 4, 0)
	samplePath := filepath.Join(proj.RootPath, "desktop_diff.go")
	if err := os.WriteFile(samplePath, []byte("package main\nfunc demo() {}\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	var diffLines strings.Builder
	for h := 0; h < 20; h++ {
		fmt.Fprintf(&diffLines, "@@ -%d,30 +%d,30 @@ func renderFilePreview_%02d()\n", h*30+1, h*30+1, h)
		for l := 0; l < 10; l++ {
			fmt.Fprintf(&diffLines, " \tctxVal := computeRowOffset(%d, %d)\n", h, l)
			fmt.Fprintf(&diffLines, "-\toldSpan := tokenizeLine(%d, %d)\n", h, l)
			fmt.Fprintf(&diffLines, "+\tnewSpan := cachedSpans[%d]\n", h*30+l)
		}
	}
	a.openFilePreviewFromBlock(blk.ID, proj.RootPath, filePreviewTarget{
		Path:       samplePath,
		Diff:       diffLines.String(),
		PreferDiff: true,
	})
	wl := a.ensureLayout()
	fp := a.ensureFilePreviewPane(wl.activeWindow().FocusedBlockID)
	fp.softWrap = false
	tt := newDesktopFPSTester(a)
	maxY := fp.diffView.diffScroll.MaxY
	if maxY < 200 {
		b.Fatalf("expected scrollable desktop file preview diff, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		fp.diffView.diffScroll.Y = float32((i*53)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkDesktopExplorerScrollGlass(b *testing.B) {
	a, proj, _, blk, _ := seedDesktopFPSApp(b, 120, 4, 0)
	for i := 0; i < 200; i++ {
		p := filepath.Join(proj.RootPath, fmt.Sprintf("desktop_comp_%03d.go", i))
		if err := os.WriteFile(p, []byte("package demo\n"), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	a.openExplorerInWorkspace(blk.ID, proj.RootPath)
	wl := a.ensureLayout()
	ep := a.ensureExplorerPane(wl.activeWindow().FocusedBlockID)
	tt := newDesktopFPSTester(a)
	if len(ep.cachedRows) < 200 {
		b.Fatalf("expected >= 200 explorer rows, got %d", len(ep.cachedRows))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ep.list.ScrollTo((i*7)%180, ui.Start)
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkDesktopSettingsThemesScroll(b *testing.B) {
	a, _, _, _, _ := seedDesktopFPSApp(b, 20, 2, 0)
	a.settings.selected = settingsCategoryIndex("appearance")
	prefs := ui.Preferences{Pointer: ui.PointerFine, NoHover: false, ReduceMotion: false}
	tt := ui.NewTesterWith(a.settingsView, 920, 680, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetScale(2)
	tt.Frame()
	tt.Frame()
	maxY := a.settings.detailScroll.MaxY
	if maxY < 100 {
		b.Fatalf("expected scrollable appearance settings, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.settings.detailScroll.Y = float32((i*37)%int(maxY-20)) + 10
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
	a.agent.index.ArchivedSessions = archived
	a.markArchivedSessionsStale(localServerID, true)
	a.settings.navigate(settingsCategoryIndex("sessions"))
	a.settings.navigateSubpage("archive")
	prefs := ui.Preferences{Pointer: ui.PointerFine, NoHover: false, ReduceMotion: false}
	tt := ui.NewTesterWith(a.settingsView, 920, 680, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetScale(2)
	tt.Frame()
	tt.Frame()
	maxY := a.settings.detailScroll.MaxY
	if maxY < 200 {
		b.Fatalf("expected scrollable archive settings, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.settings.detailScroll.Y = float32((i*47)%int(maxY-20)) + 10
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkDesktopSettingsShortcutsScroll(b *testing.B) {
	a, _, _, _, _ := seedDesktopFPSApp(b, 10, 2, 0)
	a.settings.selected = settingsCategoryIndex("shortcuts")
	prefs := ui.Preferences{Pointer: ui.PointerFine, NoHover: false, ReduceMotion: false}
	tt := ui.NewTesterWith(a.settingsView, 920, 680, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetScale(2)
	tt.Frame()
	tt.Frame()
	maxY := a.settings.detailScroll.MaxY
	if maxY < 200 {
		b.Fatalf("expected scrollable shortcuts settings, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.settings.detailScroll.Y = float32((i*43)%int(maxY-20)) + 10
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

	pv := a.agent.ensurePaneView(blk.ID)
	pv.creating.pinnedBottom = false
	pv.scroll.Y = pv.scroll.MaxY * 0.5
	for range 10 {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
	}
	views = 0
	pv.scroll.Y = pv.scroll.MaxY * 0.4
	tt.Advance(8 * time.Millisecond)
	tt.Frame()
	if views > 2 || tt.FramePending() {
		t.Fatalf("expected steady desktop chat scroll to settle in <=2 views with FramePending=false, got views=%d pending=%v", views, tt.FramePending())
	}
	if len(sv.turnCache.cachedTurnLabels) != 40 {
		t.Fatalf("expected 40 cached turn minimap labels on sv, got %d", len(sv.turnCache.cachedTurnLabels))
	}
	// Verify desktop lookup maps match linear scans accurately.
	for _, s := range a.agent.index.Sessions {
		got, ok := a.agentFindSession(s.ID)
		if !ok || got.ID != s.ID {
			t.Fatalf("agentFindSession(%q) failed: ok=%v got=%q", s.ID, ok, got.ID)
		}
	}
	for _, pr := range a.agent.index.Projects {
		got, ok := a.agentFindProject(pr.ID)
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
	a.agent.index.ArchivedSessions = archived
	a.markArchivedSessionsStale(localServerID, true)
	a.settings.navigate(settingsCategoryIndex("sessions"))
	a.settings.navigateSubpage("archive")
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
	if !a.settings.archiveCache.valid || len(a.settings.archiveCache.all) != 150 {
		t.Fatalf("expected archiveCache to hold 150 cached archived sessions")
	}
	firstPtr := &a.settings.archiveCache.all[0]
	a.settings.detailScroll.Y = a.settings.detailScroll.MaxY * 0.6
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if &a.settings.archiveCache.all[0] != firstPtr {
		t.Fatalf("expected archiveCache slice to be reused across scroll frames")
	}
}

func TestDesktopExplorerRowsCacheReuse(t *testing.T) {
	a, proj, _, blk, _ := seedDesktopFPSApp(t, 10, 2, 0)
	for i := 0; i < 60; i++ {
		p := filepath.Join(proj.RootPath, fmt.Sprintf("file_%02d.go", i))
		if err := os.WriteFile(p, []byte("package demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a.openExplorerInWorkspace(blk.ID, proj.RootPath)
	wl := a.ensureLayout()
	ep := a.ensureExplorerPane(wl.activeWindow().FocusedBlockID)
	tt := newDesktopFPSTester(a)
	if len(ep.cachedRows) != 60 {
		t.Fatalf("expected 60 cached explorer rows, got %d", len(ep.cachedRows))
	}
	firstPtr := &ep.cachedRows[0]
	ep.list.ScrollTo(30, ui.Start)
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if &ep.cachedRows[0] != firstPtr {
		t.Fatalf("expected explorer cachedRows to be reused across scroll frames")
	}
}
