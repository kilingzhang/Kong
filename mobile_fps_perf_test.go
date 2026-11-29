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

	"kong/internal/agentsvc"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

func seedMobileFPSApp(tb testing.TB, numSessions int, numTurns int, material int) (*app, agentproto.Project, agentproto.Session, *UIBlock, *agentSessionView) {
	tb.Helper()
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	a.material = material
	a.motion = int(kit.MotionSnappy)
	a.prefs.Interface.Motion = int(kit.MotionSnappy)
	d := false
	a.compactNavB.platformDesktopOverride = &d

	svc, err := agentsvc.New(agentsvc.Options{StateDir: tb.TempDir()})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = svc.Close() })
	a.setTestAgentService(svc)

	var firstProj agentproto.Project
	var firstSess agentproto.Session
	var lastSnap agentproto.IndexSnapshot
	projCount := 5
	for p := 0; p < projCount; p++ {
		projDir := tb.TempDir()
		proj, snap, err := svc.AddProject(fmt.Sprintf("KongProject%02d", p+1), projDir)
		if err != nil {
			tb.Fatal(err)
		}
		lastSnap = snap
		if p == 0 {
			firstProj = proj
		}
		perProj := numSessions / projCount
		if p == 0 {
			perProj += numSessions % projCount
		}
		for i := 0; i < perProj; i++ {
			title := fmt.Sprintf("Session #%03d — Optimize mobile FPS & list rendering pipeline", p*perProj+i+1)
			sess, sSnap, err := svc.CreateSession(proj.ID, title, "", "")
			if err != nil {
				tb.Fatal(err)
			}
			lastSnap = sSnap
			if firstSess.ID == "" {
				firstSess = sess
			}
		}
	}
	a.applyAgentIndex(lastSnap)

	wl := a.ensureLayout()
	blk := wl.Blocks[wl.activeWindow().FocusedBlockID]
	blk.ProjectID = firstProj.ID
	a.switchBlockSession(blk, firstSess.ID)

	sv := a.agent.ensureSessionView(firstSess.ID)
	sv.hydration.hydrated = true
	now := time.Now()
	var items []*agentRenderItem
	for i := 0; i < numTurns; i++ {
		tid := fmt.Sprintf("fps-t%d", i)
		uText := fmt.Sprintf("Turn %02d: Analyze mobile scrolling FPS, list virtualization, clip mask overhead, and frame pacing on iPhone 16 Pro.", i+1)
		aText := fmt.Sprintf("Completed pass %02d for mobile FPS analysis (`393x852`, `@3x`).\n\n", i+1)
		switch i % 3 {
		case 0:
			aText += "```go\nfunc optimizeMobileListFrame(scrollY, viewH, rowH float32, total int) (int, int) {\n    first := max(0, int(scrollY/rowH)-2)\n    last := min(total, int((scrollY+viewH)/rowH)+3)\n    return first, last\n}\n```\n"
		case 1:
			aText += "| Surface | Items | Frame (ms) | Status |\n| --- | --- | --- | --- |\n| Session List | 120 | 24.5 | Virtualizing |\n| Chat Timeline | 40 | 18.2 | Optimizing |\n| Git Diff | 600 | 31.0 | Virtualizing |\n"
		default:
			aText += "- Measured per-frame build, layout, and paint latency.\n- Eliminated CPU clip-mask software rasterization on scroll containers.\n- Deferred offscreen row builds and context menus."
		}
		items = append(items,
			&agentRenderItem{
				ID: fmt.Sprintf("fps-u%d", i), TurnID: tid, Kind: "user",
				Completed: true, Status: "completed",
				SentAtMs: now.Add(-time.Duration(numTurns-i) * time.Minute).UnixMilli(),
				Text:     uText,
			},
			&agentRenderItem{
				ID: fmt.Sprintf("fps-c%d", i), TurnID: tid, Kind: "command",
				Completed: true, Status: "completed",
				Command: "go test -bench=BenchmarkMobile -benchmem .",
				Output:  "BenchmarkMobileSessionListScroll-10   100   12500000 ns/op\nPASS\nok  kong  1.42s",
			},
			&agentRenderItem{
				ID: fmt.Sprintf("fps-a%d", i), TurnID: tid, Kind: "assistant",
				Phase: "final_answer", Completed: true, Status: "completed",
				Text: aText,
			},
		)
	}
	sv.items = items
	sv.latestTurnID = fmt.Sprintf("fps-t%d", numTurns-1)
	sv.contentSeq++
	pv := a.agent.ensurePaneView(blk.ID)
	pv.creating.pinnedBottom = true
	return a, firstProj, firstSess, blk, sv
}

func newMobileFPSTester(a *app) *ui.Tester {
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetScale(3)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()
	tt.Frame()
	return tt
}

func BenchmarkMobileSessionListScroll(b *testing.B) {
	a, _, _, _, _ := seedMobileFPSApp(b, 120, 4, 0)
	a.compactNavA.phoneOnSessionList = true
	tt := newMobileFPSTester(a)
	maxY := a.agent.sidebarShelves.sidebarListScroll.MaxY
	if maxY < 200 {
		b.Fatalf("expected scrollable session list, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.agent.sidebarShelves.sidebarListScroll.Y = float32((i*37)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkMobileChatTimelineScroll20Turns(b *testing.B) {
	a, _, _, blk, _ := seedMobileFPSApp(b, 10, 20, 0)
	a.compactNavA.phoneOnSessionList = false
	tt := newMobileFPSTester(a)
	pv := a.agent.ensurePaneView(blk.ID)
	pv.creating.pinnedBottom = false
	maxY := pv.scroll.MaxY
	if maxY < 400 {
		b.Fatalf("expected scrollable 20-turn chat, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pv.scroll.Y = float32((i*53)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkMobileChatTimelineScroll40Turns(b *testing.B) {
	a, _, _, blk, _ := seedMobileFPSApp(b, 10, 40, 0)
	a.compactNavA.phoneOnSessionList = false
	tt := newMobileFPSTester(a)
	pv := a.agent.ensurePaneView(blk.ID)
	pv.creating.pinnedBottom = false
	maxY := pv.scroll.MaxY
	if maxY < 400 {
		b.Fatalf("expected scrollable 40-turn chat, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pv.scroll.Y = float32((i*67)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkMobileChatTimelineScroll40TurnsClassic(b *testing.B) {
	a, _, _, blk, _ := seedMobileFPSApp(b, 10, 40, 1)
	a.compactNavA.phoneOnSessionList = false
	tt := newMobileFPSTester(a)
	// Advance 2 extra frames so offscreen user-message measurements settle.
	tt.Frame()
	tt.Frame()
	pv := a.agent.ensurePaneView(blk.ID)
	pv.creating.pinnedBottom = false
	maxY := pv.scroll.MaxY
	if maxY < 400 {
		b.Fatalf("expected scrollable 40-turn chat, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pv.scroll.Y = float32((i*67)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkMobileQuickPaletteScroll(b *testing.B) {
	a, _, _, _, _ := seedMobileFPSApp(b, 120, 4, 0)
	a.compactNavA.phoneOnSessionList = false
	tt := newMobileFPSTester(a)
	a.openQuickPalette(false)
	for range 25 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	maxY := a.agent.paletteNav.paletteScroll.MaxY
	if maxY < 200 {
		b.Fatalf("expected scrollable quick palette, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.agent.paletteNav.paletteScroll.Y = float32((i*41)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkMobileGitChangesDiffScroll(b *testing.B) {
	a, proj, _, blk, _ := seedMobileFPSApp(b, 10, 4, 0)
	a.compactNavA.phoneOnSessionList = false
	// Create a synthetic git changes pane with 60 files and 600 diff lines.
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
			Path:      fmt.Sprintf("internal/mobile/pkg_%02d/render_list_%02d.go", i/10, i),
			Status:    "M",
			Additions: 42,
			Deletions: 18,
		})
	}
	gp.summary = kongrpc.FSGitSummaryOutput{IsRepo: true, Branch: "main", ChangedFiles: len(files), Files: files}
	gp.selectedPath = files[0].Path
	var diffLines strings.Builder
	diffLines.WriteString("diff --git a/render.go b/render.go\n--- a/render.go\n+++ b/render.go\n")
	for h := 0; h < 20; h++ {
		fmt.Fprintf(&diffLines, "@@ -%d,30 +%d,30 @@ func renderList_%02d()\n", h*30+1, h*30+1, h)
		for l := 0; l < 10; l++ {
			fmt.Fprintf(&diffLines, " \tcontextLine := computeRowOffset(%d, %d)\n", h, l)
			fmt.Fprintf(&diffLines, "-\toldCost := renderAllRowsUnvirtualized(%d, %d)\n", h, l)
			fmt.Fprintf(&diffLines, "+\tnewCost := renderVisibleRowsWindow(%d, %d)\n", h, l)
		}
	}
	parsed := parsePatchPreview(diffLines.String())
	gp.fileDiffs[files[0].Path] = &gitChangesFileDiffCache{
		data: parsed,
	}

	tt := newMobileFPSTester(a)
	maxY := gp.splitDrag.diffScroll.MaxY
	if maxY < 200 {
		b.Fatalf("expected scrollable git diff, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		gp.splitDrag.diffScroll.Y = float32((i*47)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkMobileFilePreviewDiffScroll(b *testing.B) {
	a, proj, _, blk, _ := seedMobileFPSApp(b, 6, 2, 0)
	a.compactNavA.phoneOnSessionList = false
	samplePath := filepath.Join(proj.RootPath, "diff_perf.go")
	if err := os.WriteFile(samplePath, []byte("package main\nfunc demo() {}\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	var diffLines strings.Builder
	for h := 0; h < 20; h++ {
		fmt.Fprintf(&diffLines, "@@ -%d,30 +%d,30 @@ func renderFilePreview_%02d()\n", h*30+1, h*30+1, h)
		for l := 0; l < 10; l++ {
			fmt.Fprintf(&diffLines, " \tctxVal := computeRowOffset(%d, %d)\n", h, l)
			fmt.Fprintf(&diffLines, "-\toldSpan := agentTokenizeLinePerFrame(%d, %d)\n", h, l)
			fmt.Fprintf(&diffLines, "+\tnewSpan := cachedDiffTokenSpans[%d]\n", h*30+l)
		}
	}
	a.openFilePreviewFromBlock(blk.ID, proj.RootPath, filePreviewTarget{
		Path:       samplePath,
		Diff:       diffLines.String(),
		PreferDiff: true,
	})
	wl := a.ensureLayout()
	win := wl.activeWindow()
	fp := a.ensureFilePreviewPane(win.FocusedBlockID)
	fp.softWrap = false
	tt := newMobileFPSTester(a)
	maxY := fp.diffView.diffScroll.MaxY
	if maxY < 200 {
		b.Fatalf("expected scrollable file preview diff, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		fp.diffView.diffScroll.Y = float32((i*53)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkMobileExplorerScroll(b *testing.B) {
	a, proj, _, blk, _ := seedMobileFPSApp(b, 6, 2, 0)
	a.compactNavA.phoneOnSessionList = false
	for i := 0; i < 150; i++ {
		p := filepath.Join(proj.RootPath, fmt.Sprintf("component_%03d.go", i))
		if err := os.WriteFile(p, []byte("package demo\n"), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	a.openExplorerInWorkspace(blk.ID, proj.RootPath)
	tt := newMobileFPSTester(a)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Wheel(196, 420, 0, -60)
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func TestMobileThemeCachePointerStability(t *testing.T) {
	a, _, _, _, _ := seedMobileFPSApp(t, 4, 2, 0)
	a.compactNavA.phoneOnSessionList = false
	var observed []*ui.Theme
	wrap := func(c *ui.Context) {
		a.view(c)
		observed = append(observed, c.Theme())
	}
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(wrap, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetScale(3)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()
	tt.Frame()
	if len(observed) < 3 {
		t.Fatalf("expected 3 frames, got %d", len(observed))
	}
	if observed[1] != observed[2] {
		t.Fatalf("expected applyTheme to reuse identical *ui.Theme pointer across steady frames (prevents markdown.View cache invalidation)")
	}
	// Changing preferences must invalidate the cache and produce a new *ui.Theme.
	a.prefs.Interface.FontSize = 16
	a.preferencesChanged()
	tt.Frame()
	if observed[len(observed)-1] == observed[2] {
		t.Fatalf("expected preferencesChanged to invalidate cached *ui.Theme pointer")
	}
}

func TestMobileSessionListVirtualScrollAndTap(t *testing.T) {
	a, _, _, _, _ := seedMobileFPSApp(t, 120, 2, 0)
	a.compactNavA.phoneOnSessionList = true
	tt := newMobileFPSTester(a)

	countMountedSessions := func() (int, string) {
		n := 0
		first := ""
		for _, txt := range tt.Texts() {
			if strings.HasPrefix(txt, "Session #") {
				n++
				if first == "" {
					first = txt
				}
			}
		}
		return n, first
	}

	maxY := a.agent.sidebarShelves.sidebarListScroll.MaxY
	if maxY < 2000 {
		t.Fatalf("expected 120-session list MaxY >= 2000, got %.1f", maxY)
	}
	// Virtualization should keep mounted session rows bounded far below 120.
	mountedTop, firstTop := countMountedSessions()
	if mountedTop == 0 || mountedTop > 40 {
		t.Fatalf("expected virtualized sidebar to mount 1..40 session rows, got %d", mountedTop)
	}
	// Scroll near bottom and verify bottom sessions mount cleanly without crashing.
	a.agent.sidebarShelves.sidebarListScroll.Y = maxY - 20
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	tt.Frame()
	mountedBot, firstBot := countMountedSessions()
	if mountedBot == 0 || mountedBot > 40 {
		t.Fatalf("expected 1..40 mounted session rows near bottom, got %d", mountedBot)
	}
	if firstBot == firstTop {
		t.Fatalf("expected scrolling to bottom to render different session rows than top (both %q)", firstTop)
	}
	// Scroll back to top and tap a session row to verify interaction still works.
	a.agent.sidebarShelves.sidebarListScroll.Y = 0
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	tt.Frame()
	_, clickLabel := countMountedSessions()
	if clickLabel == "" {
		t.Fatalf("expected mounted session rows at top")
	}
	r, ok := tt.Find(clickLabel)
	if !ok {
		t.Fatalf("expected to find rendered session row %q", clickLabel)
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if a.compactNavA.phoneOnSessionList {
		t.Fatalf("expected tapping a virtualized session row to open the thread view")
	}
}

func TestMobileChatTimelineVirtualizationAndTrackScroll(t *testing.T) {
	a, _, _, blk, sv := seedMobileFPSApp(t, 6, 20, 0)
	a.compactNavA.phoneOnSessionList = false
	tt := newMobileFPSTester(a)
	tt.Frame()
	tt.Frame()

	pv := a.agent.ensurePaneView(blk.ID)
	if pv.scroll.MaxY < 600 {
		t.Fatalf("expected scrollable 20-turn chat timeline, got maxY=%.1f", pv.scroll.MaxY)
	}
	if !pv.creating.pinnedBottom {
		t.Fatalf("expected initial chat timeline to be pinned to bottom")
	}
	// Verify offscreen user messages were measured during build so virtualization settles.
	if len(sv.disclosures.userMsgMeasured) < 10 {
		t.Fatalf("expected offscreen user messages to be measured, got %d", len(sv.disclosures.userMsgMeasured))
	}
	// Verify TrackScroll unpins on upward wheel/trackpad scroll and does not snap back.
	startY := pv.scroll.Y
	for range 8 {
		tt.Wheel(196, 360, 0, -120)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if pv.creating.pinnedBottom {
		t.Fatalf("expected upward wheel scroll to unpin pinnedBottom")
	}
	if pv.scroll.Y >= startY-40 {
		t.Fatalf("expected upward wheel scroll to move Y up from %.1f, got %.1f", startY, pv.scroll.Y)
	}
	unpinnedY := pv.scroll.Y
	// Idle frames must not force Y back to bottom.
	for range 4 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if pv.creating.pinnedBottom {
		t.Fatalf("expected chat timeline to stay unpinned during idle frames")
	}
	if pv.scroll.Y > unpinnedY+200 {
		t.Fatalf("expected chat timeline not to snap back to bottom (was %.1f, now %.1f)", unpinnedY, pv.scroll.Y)
	}
	// Scrolling back to the bottom should re-pin pinnedBottom.
	for range 30 {
		tt.Wheel(196, 360, 0, 240)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		if pv.creating.pinnedBottom {
			break
		}
	}
	if !pv.creating.pinnedBottom {
		t.Fatalf("expected scrolling back to bottom to re-pin pinnedBottom (Y=%.1f, MaxY=%.1f)", pv.scroll.Y, pv.scroll.MaxY)
	}
}

func TestMobileQuickPaletteVirtualScroll(t *testing.T) {
	a, _, _, _, _ := seedMobileFPSApp(t, 120, 2, 0)
	a.compactNavA.phoneOnSessionList = false
	tt := newMobileFPSTester(a)
	a.openQuickPalette(false)
	for range 25 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	maxY := a.agent.paletteNav.paletteScroll.MaxY
	if maxY < 1000 {
		t.Fatalf("expected 120-session quick palette MaxY >= 1000, got %.1f", maxY)
	}
	a.agent.paletteNav.paletteScroll.Y = maxY * 0.5
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if a.agent.paletteNav.paletteCache.sections == nil || len(a.agent.paletteNav.paletteCache.sections) == 0 {
		t.Fatalf("expected quick palette sections cache to be populated")
	}
}

func TestMobileFilePreviewDiffTokenCacheReuse(t *testing.T) {
	a, proj, _, blk, _ := seedMobileFPSApp(t, 4, 2, 0)
	a.compactNavA.phoneOnSessionList = false
	samplePath := filepath.Join(proj.RootPath, "cache_check.go")
	if err := os.WriteFile(samplePath, []byte("package main\nfunc demo() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var diffLines strings.Builder
	for h := 0; h < 20; h++ {
		fmt.Fprintf(&diffLines, "@@ -%d,30 +%d,30 @@ func demo_%02d()\n", h*30+1, h*30+1, h)
		for l := 0; l < 10; l++ {
			fmt.Fprintf(&diffLines, " \tx := %d\n-\ty := %d\n+\tz := %d\n", l, l, l+1)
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
	tt := newMobileFPSTester(a)
	if len(fp.diffView.diffSpansCache) == 0 {
		t.Fatalf("expected file preview diffSpansCache to be populated")
	}
	firstSlicePtr := &fp.diffView.diffSpansCache[0]
	fp.diffView.diffScroll.Y = fp.diffView.diffScroll.MaxY * 0.5
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if &fp.diffView.diffSpansCache[0] != firstSlicePtr {
		t.Fatalf("expected file preview diffSpansCache to be reused across scroll frames")
	}
}
