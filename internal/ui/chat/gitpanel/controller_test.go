package gitpanel

import (
	"testing"

	"kong/internal/kongrpc"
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
