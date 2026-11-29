package main

import (
	"bytes"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
)

func explorerTestTree(t *testing.T, root string) string {
	t.Helper()
	must := func(rel, body string) string {
		t.Helper()
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	must("src/main.go", "package main\n")
	must("src/util.go", "package main\n")
	must("docs/guide.md", "# Guide\n")
	must(".hidden.md", "# Hidden\n")
	must("README.md", "# Readme\n")
	return filepath.Join(root, "src")
}

func TestFloatPaneShortcutKeepsExplorerRootWhenOnlyTiledPane(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	explorerTestTree(t, proj.RootPath)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	a.explorer().OpenExplorerInWorkspace(chatID, "")
	tt.Frame()
	explorerBlk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindExplorer)
	if explorerBlk == nil {
		t.Fatal("missing Explorer block")
	}
	if !a.wsCtrl().EnsureLayout().CloseBlock(chatID) {
		t.Fatal("failed to close the chat pane")
	}
	tt.Frame()
	if a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID != explorerBlk.ID {
		t.Fatal("expected the Explorer to be the focused remaining pane")
	}

	before := make(map[string]bool)
	for id := range a.wsCtrl().EnsureLayout().Blocks {
		before[id] = true
	}
	if !a.executeShortcut("pane.float") {
		t.Fatal("pane.float shortcut returned false")
	}
	tt.Frame()
	newID := ""
	for id := range a.wsCtrl().EnsureLayout().Blocks {
		if !before[id] {
			newID = id
			break
		}
	}
	if newID == "" {
		t.Fatal("pane.float shortcut produced no floating copy")
	}
	nb := a.wsCtrl().EnsureLayout().Blocks[newID]
	if nb == nil || nb.Kind != blockKindExplorer {
		t.Fatalf("floated block = %+v, want an Explorer", nb)
	}
	if nb.ProjectID != proj.ID || a.explorer().ExplorerRoot(nb.ID) != proj.RootPath {
		t.Fatalf("floated Explorer root = project %q root %q, want %q", nb.ProjectID, a.explorer().ExplorerRoot(nb.ID), proj.RootPath)
	}
	if !tt.HasText("src") || !tt.HasText("README.md") {
		t.Fatalf("floated Explorer rows missing, texts=%v", tt.Texts())
	}
}

func TestExplorerBrowseExpandOpenAndHidden(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	srcDir := explorerTestTree(t, proj.RootPath)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	a.explorer().OpenExplorerInWorkspace(chatID, "")
	tt.Frame()
	blk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindExplorer)
	if blk == nil {
		t.Fatal("missing Explorer block")
	}
	if blk.ProjectID != proj.ID || a.explorer().ExplorerRoot(blk.ID) != proj.RootPath {
		t.Fatalf("explorer root = project %q root %q", blk.ProjectID, a.explorer().ExplorerRoot(blk.ID))
	}
	if !tt.HasText("src") || !tt.HasText("docs") || !tt.HasText("README.md") {
		t.Fatalf("explorer rows missing: %v", tt.Texts())
	}
	if tt.HasText(".hidden.md") {
		t.Fatal("hidden file shown before toggling")
	}

	blk.ExplorerExpanded[srcDir] = true
	tt.Frame()
	if !tt.HasText("main.go") || !tt.HasText("util.go") {
		t.Fatalf("expanded folder not shown: %v", tt.Texts())
	}

	click(t, tt, "main.go")
	tt.Frame()
	previewBlk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	if previewBlk == nil {
		t.Fatal("clicking a file did not open a preview")
	}
	if snap, ok := a.explorer().PreviewSnapshot(previewBlk.ID); !ok || filepath.Base(snap.Path) != "main.go" {
		t.Fatalf("preview snapshot = %+v ok=%v", snap, ok)
	}
	if previewBlk.LastBounds.W > 0 && previewBlk.LastBounds.W < 150 {
		t.Fatalf("preview pane too narrow: %.1f", previewBlk.LastBounds.W)
	}
	if findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindExplorer) == nil {
		t.Fatal("Explorer disappeared when the preview opened")
	}

	click(t, tt, a.msg().ExplorerShowHidden())
	tt.Frame()
	if !tt.HasText(".hidden.md") {
		t.Fatalf("hidden file not shown: %v", tt.Texts())
	}
	click(t, tt, a.msg().ExplorerHideHidden())
	tt.Frame()
	if tt.HasText(".hidden.md") {
		t.Fatal("hidden file still shown")
	}

	newPath := filepath.Join(proj.RootPath, "new.md")
	if err := os.WriteFile(newPath, []byte("# New\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().RefreshExplorerPane(blk.ID)
	tt.Frame()
	if !tt.HasText("new.md") {
		t.Fatalf("refreshed explorer missing new file: %v", tt.Texts())
	}

	eventPath := filepath.Join(proj.RootPath, "event.md")
	if err := os.WriteFile(eventPath, []byte("# Event\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().SyncExplorersAfterFileChange(s1.ID, []agentproto.FileChangeMeta{{Path: eventPath, Kind: "add"}}, true)
	tt.Frame()
	if !tt.HasText("event.md") {
		t.Fatalf("file change did not refresh Explorer: %v", tt.Texts())
	}
}

// The Explorer used to draw its own header row under the pane header, so the
// root name appeared twice with two different styles. It now keeps exactly one
// title row and carries its own chrome in that row.
func TestExplorerHeaderIsSingleTitleRow(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	explorerTestTree(t, proj.RootPath)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	a.explorer().OpenExplorerInWorkspace(chatID, "")
	tt.Frame()

	label := filepath.Base(proj.RootPath)
	count := 0
	for _, text := range tt.Texts() {
		if text == label {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("explorer root title rendered %d times, want 1: %v", count, tt.Texts())
	}
	if titleBox, ok := tt.Find(label); !ok || titleBox.W < 24 {
		t.Fatalf("explorer root title has no room in the header: %+v ok=%v", titleBox, ok)
	}
	for _, action := range []string{
		a.msg().ExplorerShowHidden(),
		a.msg().ExplorerRefresh(),
		a.msg().ExplorerRevealRoot(),
	} {
		if _, ok := tt.Find(action); !ok {
			t.Fatalf("explorer header missing %q: %v", action, tt.Texts())
		}
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "explorer-single-header.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
	}
}

func TestExplorerPreviewGalleryAndSnapshots(t *testing.T) {
	root := kit.PreviewDemoRoot()
	if root == "" {
		t.Skip("preview demos not present")
	}
	_, a, _, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "zh-Hans")
	tt := testpreview.NewTester(t, a.view, 1280, 820)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	a.explorer().OpenExplorerInWorkspace(chatID, root)
	tt.Frame()
	blk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindExplorer)
	if blk == nil || a.explorer().ExplorerRoot(blk.ID) != root {
		t.Fatalf("gallery explorer = %+v", blk)
	}
	if !tt.HasText("docs") || !tt.HasText("skill") || !tt.HasText("AGENTS.md") {
		t.Fatalf("gallery rows missing: %v", tt.Texts())
	}
	if title := a.wsCtrl().BlockTitle(a.msg(), blk); title != a.msg().ExplorerGalleryTitle() {
		t.Fatalf("gallery title = %q", title)
	}
	if err := os.MkdirAll(filepath.Join(root, "skill"), 0o755); err == nil {
		blk.ExplorerExpanded[filepath.Join(root, "skill")] = true
		tt.Frame()
		if !tt.HasText("SKILL.md") {
			t.Fatalf("skill folder not expanded: %v", tt.Texts())
		}
	}

	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		save := func(name string, tt *testpreview.Tester) {
			t.Helper()
			var buf bytes.Buffer
			if err := png.Encode(&buf, tt.Image()); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		a.prefs.Interface.Scheme = 1
		tt.SetDark(false)
		tt.Frame()
		save("explorer-light", tt)
		a.prefs.Interface.Scheme = 2
		tt.SetDark(true)
		tt.Frame()
		save("explorer-dark", tt)
	}
}
