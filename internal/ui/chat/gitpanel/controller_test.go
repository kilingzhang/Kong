package gitpanel

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

func TestFileListGeometryHelpers(t *testing.T) {
	if got := fileListNaturalH(2, false); got != 70 {
		t.Fatalf("fileListNaturalH(2, false) = %.1f, want 70", got)
	}
	if got := fileListNaturalH(2, true); got != 102 {
		t.Fatalf("fileListNaturalH(2, true) = %.1f, want 102", got)
	}
	minH, maxH := fileListBounds(500, false)
	if minH != minFileListH || maxH != 500-minDiffPaneH {
		t.Fatalf("fileListBounds(500, false) = (%.1f, %.1f), want (%.1f, %.1f)", minH, maxH, minFileListH, 500-minDiffPaneH)
	}
}

func TestFileListHeightPersistsAcrossBlocks(t *testing.T) {
	fh := newFakeHost()
	fh.targets["b1"] = &fakeTarget{serverID: localServerID, rootPath: "/repo"}
	fh.targets["b2"] = &fakeTarget{serverID: localServerID, rootPath: "/repo"}
	ctrl := New(fh)

	gp1 := ctrl.EnsurePane("b1")
	if got := ctrl.desiredFileListH("b1", gp1); got != defaultFileListH {
		t.Fatalf("initial desired height = %.1f, want %.1f", got, defaultFileListH)
	}

	ctrl.setFileListH("b1", gp1, 310)
	if fh.targets["b1"].fileListHeight != 310 || gp1.SplitDrag.FileListHeight != 310 {
		t.Fatalf("expected height 310 stored on pane and target, got gp=%.1f target=%.1f", gp1.SplitDrag.FileListHeight, fh.targets["b1"].fileListHeight)
	}
	gp2 := ctrl.EnsurePane("b2")
	if got := ctrl.desiredFileListH("b2", gp2); got != 310 {
		t.Fatalf("expected controller-saved height 310 for new block, got %.1f", got)
	}
}

func TestRefreshAndInvalidateRepoAndDestroyPane(t *testing.T) {
	fh := newFakeHost()
	fh.targets["b1"] = &fakeTarget{serverID: localServerID, rootPath: "/repo-a", baseRef: "HEAD"}
	fh.summaryFn = func(_, root, _ string, _ bool) (kongrpc.FSGitSummaryOutput, bool, string) {
		return kongrpc.FSGitSummaryOutput{
			IsRepo: true,
			Root:   root,
			Files:  []kongrpc.FSGitFileChange{{Path: "main.go", Status: "M"}},
		}, false, ""
	}
	ctrl := New(fh)
	ctrl.RefreshPane("b1", false)

	gp := ctrl.Pane("b1")
	if gp == nil || !gp.HasLoaded || gp.SelectedPath != "main.go" {
		t.Fatalf("expected initial refresh to populate summary and select main.go, got %+v", gp)
	}
	if fh.summaryCalls != 1 || fh.diffCalls != 1 || fh.branchCalls != 1 {
		t.Fatalf("unexpected RPC counts after initial refresh: sum=%d diff=%d br=%d", fh.summaryCalls, fh.diffCalls, fh.branchCalls)
	}

	// Matching InvalidateRepo clears diff cache and triggers forced refresh.
	ctrl.InvalidateRepo(localServerID, "/repo-a")
	if fh.summaryCalls != 2 || fh.diffCalls != 2 {
		t.Fatalf("expected InvalidateRepo to clear diff cache and force refresh: sum=%d diff=%d", fh.summaryCalls, fh.diffCalls)
	}

	// Switching repo root bumps generation and resets branches/diffs.
	fh.targets["b1"].rootPath = "/repo-b"
	ctrl.RefreshPane("b1", false)
	if gp.RootPath != "/repo-b" || fh.branchCalls != 2 {
		t.Fatalf("expected root switch to refresh branches, root=%q branchCalls=%d", gp.RootPath, fh.branchCalls)
	}

	ctrl.DestroyPane("b1")
	if ctrl.Pane("b1") != nil {
		t.Fatal("expected DestroyPane to delete block state")
	}
}

func TestStackedSplitDragSinglePassShieldsAndFreezesSoftWrapDiff(t *testing.T) {
	fh := newFakeHost()
	fh.targets["b1"] = &fakeTarget{serverID: localServerID, rootPath: "/repo", baseRef: "HEAD"}
	files := make([]kongrpc.FSGitFileChange, 8)
	for i := range files {
		files[i] = kongrpc.FSGitFileChange{Path: "file" + string(rune('0'+i)) + ".go", Status: "M"}
	}
	fh.summaryFn = func(_, root, _ string, _ bool) (kongrpc.FSGitSummaryOutput, bool, string) {
		return kongrpc.FSGitSummaryOutput{
			IsRepo: true,
			Root:   root,
			Files:  files,
		}, false, ""
	}
	ctrl := New(fh)
	ctrl.RefreshPane("b1", false)
	gp := ctrl.Pane("b1")
	gp.SoftWrap = true
	gp.SelectedPath = "file0.go"
	const lineText = "this is a long wrapped line for resize freeze verification"
	gp.FileDiffs["file0.go"] = &FileDiffCache{
		Data: &kit.PatchPreviewData{
			Files: []kit.PatchFilePreview{{
				HasHunks: true,
				Rows: []kit.DiffRow{
					{Kind: "hunk", Raw: "@@ -1,2 +1,2 @@"},
					{Kind: "add", Raw: lineText, NewLine: 1},
				},
			}},
		},
	}

	bgWebView := &mygo.WebView{}
	var panelW float32 = 500
	var horizResizeActive bool
	var movingInFrame bool
	var gripRect, filePaneRect, diffColRect ui.Rect
	tt := ui.NewTesterWith(func(c *ui.Context) {
		kit.BeginWorkspaceResizeFrame(c)
		if horizResizeActive {
			kit.SetWorkspaceResizePhase(c, kit.ResizeAxisHorizontal, true, c.Now())
		}
		rootRow := ui.Row(c).Fill()
		rootRow.Draw(func(_ *ui.Painter, _ ui.Rect) {
			gripRect = gp.SplitDrag.resizerHandle.Bounds(c)
			filePaneRect = gp.SplitDrag.FilePaneHandle.Bounds(c)
			diffColRect = gp.SplitDrag.diffColHandle.Bounds(c)
		})
		rootRow.Children(func() {
			ui.Box(c).Width(panelW).FillHeight().Children(func() {
				ctrl.RenderBlock(c, c.Theme(), kit.Colors(c.Theme().Dark), kit.Metrics(false), "b1", false, panelW)
			})
			ui.Box(c).Grow(1).FillHeight().Children(func() {
				kit.RenderResizeSmoothWebView(c, "git-bg-wv", bgWebView, kit.ResizeSmoothWebViewOpts{
					Background: kit.Colors(c.Theme().Dark).Canvas,
				}).Fill()
			})
		})
		movingInFrame = kit.WorkspaceResizeMoving(c)
		kit.RenderWorkspaceResizeOverlay(c)
	}, 960, 640, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})

	tt.Frame()
	if tt.WebViewAt(750, 300) != bgWebView {
		t.Fatalf("expected adjacent WebView hit before vertical split drag, got %v", tt.WebViewAt(750, 300))
	}
	if gripRect.H <= 0 || filePaneRect.H <= 0 {
		t.Fatalf("expected valid resizer and file-pane bounds, got grip=%+v filePane=%+v", gripRect, filePaneRect)
	}

	// Drag vertical resizer downward by +40 DIPs in a single pass and check WebView shielding.
	startY := gripRect.Y + gripRect.H/2
	startListH := filePaneRect.H
	tt.Press(gripRect.X+gripRect.W/2, startY)
	if tt.WebViewAt(750, 300) != nil {
		t.Fatal("expected vertical split drag shield to block adjacent WebView")
	}
	tt.Move(gripRect.X+gripRect.W/2, startY+40)
	if !gp.SplitDrag.fileListDragging || !gp.SplitDrag.fileListMoving {
		t.Fatalf("expected active moving split drag, got dragging=%v moving=%v", gp.SplitDrag.fileListDragging, gp.SplitDrag.fileListMoving)
	}
	if math.Abs(float64(filePaneRect.H-(startListH+40))) > 2 {
		t.Fatalf("expected single-pass file list height ~%v, got %v", startListH+40, filePaneRect.H)
	}

	// Pausing past ResizePauseSettleDelay settles Moving while still held.
	tt.Advance(kit.ResizePauseSettleDelay + 20*time.Millisecond)
	tt.Frame()
	if movingInFrame || gp.SplitDrag.fileListMoving {
		t.Fatal("expected pause settle to clear Moving")
	}
	tt.Release(gripRect.X+gripRect.W/2, startY+40)
	if tt.WebViewAt(750, 300) != bgWebView || tt.FramePending() {
		t.Fatalf("expected adjacent WebView hit restored and zero pending frames after release")
	}

	// Horizontal workspace drag moving phase freezes SoftWrap diff column width.
	colWBefore := diffColRect.W
	if math.Abs(float64(colWBefore-500)) > 20 {
		t.Fatalf("expected initial diff column width ~500, got %.1f", colWBefore)
	}
	horizResizeActive = true
	panelW = 340
	tt.Frame()
	if math.Abs(float64(diffColRect.W-colWBefore)) > 2 {
		t.Fatalf("expected SoftWrap diff column width frozen near %.1f while Moving, got %.1f", colWBefore, diffColRect.W)
	}
	horizResizeActive = false
	tt.Frame()
	if diffColRect.W >= colWBefore-80 {
		t.Fatalf("expected SoftWrap diff column width to reflow narrower after settle (before=%.1f settled=%.1f)", colWBefore, diffColRect.W)
	}
}

func TestRefreshPaneRestartsBranchFetchAfterRootChange(t *testing.T) {
	fh := newFakeHost()
	fh.targets["b1"] = &fakeTarget{serverID: localServerID, rootPath: "/repo-a", baseRef: "HEAD"}
	fh.summaryFn = func(_, root, _ string, _ bool) (kongrpc.FSGitSummaryOutput, bool, string) {
		return kongrpc.FSGitSummaryOutput{IsRepo: true, Root: root}, false, ""
	}
	fh.holdBranches = true
	ctrl := New(fh)
	ctrl.RefreshPane("b1", false)
	gp := ctrl.Pane("b1")
	if gp == nil || !gp.branchesLoading || fh.branchCalls != 1 {
		t.Fatalf("expected first branch fetch in flight, got gp=%+v calls=%d", gp, fh.branchCalls)
	}

	fh.targets["b1"].rootPath = "/repo-b"
	ctrl.RefreshPane("b1", false)
	if fh.branchCalls != 2 || !gp.branchesLoading {
		t.Fatalf("root change must start a new branch fetch, got loading=%v calls=%d", gp.branchesLoading, fh.branchCalls)
	}

	// The stale response for the old root is ignored and must not leave the
	// new fetch wedged.
	fh.flushBranch(kongrpc.FSGitBranchesOutput{IsRepo: true, Root: "/repo-a"}, nil)
	if gp.branchesRoot == "/repo-a" {
		t.Fatal("stale branch response was applied to the new root")
	}
	fh.flushBranch(kongrpc.FSGitBranchesOutput{IsRepo: true, Root: "/repo-b"}, nil)
	if gp.branchesLoading || gp.branchesRoot != "/repo-b" {
		t.Fatalf("expected new root branches applied, got loading=%v root=%q", gp.branchesLoading, gp.branchesRoot)
	}
}

func TestInvalidateRepoDropsInFlightDiff(t *testing.T) {
	fh := newFakeHost()
	fh.targets["b1"] = &fakeTarget{serverID: localServerID, rootPath: "/repo", baseRef: "HEAD"}
	fh.summaryFn = func(_, root, _ string, _ bool) (kongrpc.FSGitSummaryOutput, bool, string) {
		return kongrpc.FSGitSummaryOutput{
			IsRepo: true,
			Root:   root,
			Files:  []kongrpc.FSGitFileChange{{Path: "main.go", Status: "M"}},
		}, false, ""
	}
	fh.holdDiffs = true
	ctrl := New(fh)
	ctrl.RefreshPane("b1", false)
	gp := ctrl.Pane("b1")
	stale := gp.FileDiffs["main.go"]
	if stale == nil || !stale.loading {
		t.Fatalf("expected first diff fetch in flight, got %+v", stale)
	}

	ctrl.InvalidateRepo(localServerID, "/repo")
	fresh := gp.FileDiffs["main.go"]
	if fresh == nil || fresh == stale || !fresh.loading {
		t.Fatalf("expected a new in-flight diff entry after invalidation, got %+v", fresh)
	}

	const diff = "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-old\n+new\n"
	fh.flushDiff(kongrpc.FSGitDiffOutput{IsRepo: true, Diff: diff}, nil)
	if gp.FileDiffs["main.go"] != fresh || fresh.Data != nil {
		t.Fatal("stale diff response resurrected a pre-invalidation entry")
	}
	fh.flushDiff(kongrpc.FSGitDiffOutput{IsRepo: true, Diff: diff}, nil)
	if fresh.Data == nil {
		t.Fatal("fresh diff response was not applied")
	}
}

// A diff stays on screen while it is loaded again, and the ones beside it are
// there before the user steps to them.
func TestDiffStaysUntilTheNextIsLoaded(t *testing.T) {
	fh := newFakeHost()
	fh.targets["b1"] = &fakeTarget{serverID: localServerID, rootPath: "/repo", baseRef: "HEAD"}
	files := []kongrpc.FSGitFileChange{{Path: "a.go", Status: "M"}, {Path: "b.go", Status: "M"}, {Path: "c.bin", Status: "M", Binary: true}, {Path: "d.go", Status: "M"}, {Path: "e.go", Status: "M"}}
	fh.summaryFn = func(_, root, _ string, _ bool) (kongrpc.FSGitSummaryOutput, bool, string) {
		return kongrpc.FSGitSummaryOutput{IsRepo: true, Root: root, Files: files}, false, ""
	}
	fh.holdDiffs = true
	ctrl := New(fh)
	answer := func(line string) {
		t.Helper()
		fh.flushDiff(kongrpc.FSGitDiffOutput{IsRepo: true, Diff: "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -0,0 +1 @@\n+" + line + "\n"}, nil)
	}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		ctrl.RenderBlock(c, c.Theme(), kit.Colors(c.Theme().Dark), kit.Metrics(false), "b1", false, 900)
	}, 900, 600, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	gp := ctrl.Pane("b1")
	if len(gp.FileDiffs) != 1 {
		t.Fatalf("%d diffs are asked for before the selected one is there", len(gp.FileDiffs))
	}
	answer("first version")
	tt.Frame()
	if !tt.HasText("first version") {
		t.Fatal("the diff is not on screen")
	}
	if gp.FileDiffs["b.go"] == nil || gp.FileDiffs["c.bin"] != nil || gp.FileDiffs["d.go"] != nil {
		t.Fatalf("loaded ahead: %v", gp.FileDiffs)
	}
	answer("b")

	ctrl.InvalidateRepo(localServerID, "/repo")
	tt.Frame()
	if !tt.HasText("first version") {
		t.Fatal("the diff left the screen while it is loaded again")
	}
	answer("second version")
	tt.Frame()
	if !tt.HasText("second version") || tt.HasText("first version") {
		t.Fatal("the new diff did not take the place of the old one")
	}
}
