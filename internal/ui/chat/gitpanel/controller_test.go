package gitpanel

import (
	"fmt"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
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

// changesPane is a pane of eight changed files over the diff of the first, on a
// width of 500 beside a web view.
func changesPane(t *testing.T) (*ui.Tester, *Pane, *ui.TestWebView) {
	t.Helper()
	fh := newFakeHost()
	fh.targets["b1"] = &fakeTarget{serverID: localServerID, rootPath: "/repo", baseRef: "HEAD"}
	files := make([]kongrpc.FSGitFileChange, 8)
	for i := range files {
		files[i] = kongrpc.FSGitFileChange{Path: fmt.Sprintf("file%d.go", i), Status: "M"}
	}
	fh.summaryFn = func(_, root, _ string, _ bool) (kongrpc.FSGitSummaryOutput, bool, string) {
		return kongrpc.FSGitSummaryOutput{IsRepo: true, Root: root, Files: files}, false, ""
	}
	ctrl := New(fh)
	ctrl.RefreshPane("b1", false)
	gp := ctrl.Pane("b1")
	gp.FileDiffs["file0.go"] = &FileDiffCache{Data: &kit.PatchPreviewData{Files: []kit.PatchFilePreview{{
		HasHunks: true,
		Rows:     []kit.DiffRow{{Kind: "hunk", Raw: "@@ -1,2 +1,2 @@"}, {Kind: "add", Raw: "a changed line", NewLine: 1}},
	}}}}
	web := &ui.TestWebView{}
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		p := kit.Colors(c.Theme().Dark)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Style(s.Width(500), s.Height(s.Fill)).Children(func() {
				ctrl.RenderBlock(c.Theme(), p, "b1", live.Just[float32](500))
			})
			ui.Box().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
				kit.RenderResizeSmoothWebView("git-bg-wv", web, kit.ResizeSmoothWebViewOpts{Background: p.Canvas})
			})
		})
		kit.RenderWorkspaceResizeOverlay()
	}, 960, 640, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	return tt, gp, web
}

// The divider between the files and the diff follows the pointer, which keeps it
// also over a web view, and a double click brings back how it was at first.
func TestTheDividerFollowsThePointer(t *testing.T) {
	tt, gp, web := changesPane(t)
	beside := ui.Point{X: 750, Y: 300}
	divider := func() ui.Rect {
		t.Helper()
		info, ok := tt.AccessByRole(ui.RoleSplitter, locales.In("en").GitChangesResizeFileList())
		if !ok {
			t.Fatal("there is no divider")
		}
		return info.Bounds
	}
	if tt.WebViewAt(beside) != web {
		t.Fatal("the web view beside the pane takes no press")
	}
	at := divider().Center()
	tt.Press(at, 0)
	if tt.WebViewAt(beside) != nil {
		t.Fatal("the web view would take the pointer off the divider")
	}
	tt.MoveTo(ui.Point{X: at.X, Y: at.Y + 40})
	if got := divider().Center().Y - at.Y; got != 40 {
		t.Fatalf("the divider went %v, want 40", got)
	}
	if gp.SplitDrag.FileListHeight != defaultFileListH+40 {
		t.Fatalf("the files are %v high, want %v", gp.SplitDrag.FileListHeight, defaultFileListH+40)
	}
	tt.MoveTo(ui.Point{X: at.X, Y: 10})
	if gp.SplitDrag.FileListHeight != minFileListH {
		t.Fatalf("the files are %v high above the least, want %v", gp.SplitDrag.FileListHeight, minFileListH)
	}
	tt.Release(ui.Point{X: at.X, Y: 10})
	if tt.WebViewAt(beside) != web {
		t.Fatal("the web view is still covered")
	}
	tt.Advance(kit.ResizePauseSettleDelay + 20*time.Millisecond)
	if tt.FrameRequested() {
		t.Error("frames are drawn after the drag")
	}

	tt.ClickCount(divider().Center(), 2)
	if gp.SplitDrag.FileListHeight != defaultFileListH || divider().Center() != at {
		t.Fatalf("a double click left the files %v high and the divider at %v", gp.SplitDrag.FileListHeight, divider())
	}
	tt.Key(0, ui.KeyUp)
	if gp.SplitDrag.FileListHeight != defaultFileListH-20 {
		t.Errorf("the arrow up left the files %v high, want %v", gp.SplitDrag.FileListHeight, defaultFileListH-20)
	}
}

// Picking a file shows its diff; the bar over the diff folds the files away.
func TestPickAFileAndFoldTheFiles(t *testing.T) {
	tt, gp, _ := changesPane(t)
	if err := tt.Click("file3.go"); err != nil {
		t.Fatal(err)
	}
	if gp.SelectedPath != "file3.go" || !tt.HasText(locales.In("en").FilePreviewPatchEmpty()) {
		t.Fatalf("picked %q (%v)", gp.SelectedPath, tt.Texts())
	}
	var bar ui.AccessInfo
	for _, b := range tt.AccessAll() {
		if b.Role == ui.RoleButton && b.Name == "file3.go" {
			bar = b // the last one, below the row in the list
		}
	}
	tt.ClickAt(bar.Bounds.Center())
	tt.Advance(time.Second)
	if !gp.SplitDrag.FilesCollapsed || tt.HasText("file5.go") {
		t.Fatalf("the files are still there: %v", tt.Texts())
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
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		ctrl.RenderBlock(c.Theme(), kit.Colors(c.Theme().Dark), "b1", live.Just[float32](900))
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
