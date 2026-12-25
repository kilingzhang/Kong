package explorer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestOpenSystemPathFolderAndFile(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	fileA := filepath.Join(dir, "notes.xxxx")
	fileB := filepath.Join(sub, "deep.xxxx")
	if err := os.WriteFile(fileA, []byte("hello from xxxx"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("deep xxxx content"), 0o644); err != nil {
		t.Fatal(err)
	}

	ex, h := newTestController()
	h.hasBackend = true

	// 1. Open a file directly: opens its parent folder in the split viewer and previews the file.
	ex.OpenSystemPath(fileA, false)
	if len(h.splitWidenedRP) == 0 {
		t.Fatalf("expected EnsureRightPanelSplitViewerWidth to be called")
	}
	if len(h.recentDocs) == 0 || h.recentDocs[0] != fileA {
		t.Fatalf("expected AddRecentDocument(%q), got %v", fileA, h.recentDocs)
	}
	blk, ok := h.Block("exp-1")
	if !ok || blk.ExplorerRoot != dir {
		t.Fatalf("expected explorer root %q, got %+v (ok=%v)", dir, blk, ok)
	}
	if blk.ExplorerSelectedPath != fileA {
		t.Fatalf("expected selected path %q, got %q", fileA, blk.ExplorerSelectedPath)
	}
	snap, hasPreview := ex.PreviewSnapshot(inlinePreviewBlockID("exp-1"))
	if !hasPreview || snap.Path != fileA {
		t.Fatalf("expected inline split preview for %q, got %+v (ok=%v)", fileA, snap, hasPreview)
	}

	// 2. Open a file inside the already-open root: reuses the root and expands into nested/.
	ex.OpenSystemPath(fileB, false)
	blk, _ = h.Block("exp-1")
	if blk.ExplorerRoot != dir {
		t.Fatalf("expected existing root %q preserved, got %q", dir, blk.ExplorerRoot)
	}
	if !blk.ExplorerExpanded[sub] {
		t.Fatalf("expected nested dir %q expanded, got %+v", sub, blk.ExplorerExpanded)
	}
	snap, _ = ex.PreviewSnapshot(inlinePreviewBlockID("exp-1"))
	if snap.Path != fileB {
		t.Fatalf("expected inline preview switched to %q, got %q", fileB, snap.Path)
	}

	// 3. Open a different folder: clears selection & inline preview and switches root.
	otherDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(otherDir, "readme.md"), []byte("# Hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex.OpenSystemPath(otherDir, true)
	blk, _ = h.Block("exp-1")
	if blk.ExplorerRoot != otherDir {
		t.Fatalf("expected folder root %q, got %q", otherDir, blk.ExplorerRoot)
	}
	if blk.ExplorerSelectedPath != "" {
		t.Fatalf("expected cleared selection on folder open, got %q", blk.ExplorerSelectedPath)
	}
	if _, stillHas := ex.PreviewSnapshot(inlinePreviewBlockID("exp-1")); stillHas {
		t.Fatalf("expected inline preview cleared when opening a new folder")
	}

	tt := testpreview.NewTester(t, func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Box(c).Fill().Background(p.Pane).Children(func() {
			ex.RenderExplorerBlock(c, RenderExplorerOpts{
				Theme:   c.Theme(),
				Palette: p,
				BlockID: "exp-1",
				PaneW:   760,
			})
		})
	}, 760, 520)
	tt.Frame()
	if !tt.HasText("readme.md") {
		t.Fatalf("expected folder contents rendered in split viewer, texts=%v", tt.Texts())
	}
}

func TestRetryDisconnectedExplorers(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex, h := newTestController()
	h.hasBackend = false
	blk := BlockRef{
		ID:               "exp-1",
		Kind:             "explorer",
		ServerID:         kit.LocalServerID,
		ExplorerRoot:     dir,
		ExplorerExpanded: make(map[string]bool),
	}
	h.blocks["exp-1"] = blk
	ep := ex.ensureExplorerPane("exp-1")
	ep.reset(dir)
	ep.ensureDir(ex, dir)
	if d := ep.dir(dir); d == nil || d.Err != "gateway disconnected" {
		t.Fatalf("expected gateway disconnected error before connect, got %+v", d)
	}

	// The next frame that shows the tree asks again.
	h.hasBackend = true
	ex.RetryDisconnectedExplorers(kit.LocalServerID)
	ex.loadShown(&blk, ep, dir)
	if d := ep.dir(dir); d == nil || d.Err != "" || len(d.Entries) != 1 || d.Entries[0].Name != "main.go" {
		t.Fatalf("expected explorer entries loaded after RetryDisconnectedExplorers, got %+v", d)
	}
}
