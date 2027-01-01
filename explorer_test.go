package main

import (
	"bytes"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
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

// A file card in a message opens as a Right Panel tab, never as a split pane of
// its own, and reuses the tab that already shows the file.
func TestMessageFileCardOpensRightPanelTab(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	explorerTestTree(t, proj.RootPath)
	readme := filepath.Join(proj.RootPath, "README.md")
	if err := os.WriteFile(readme, []byte("# Readme\n\n[Read the guide](docs/guide.md)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatID := win.FocusedBlockID
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: readme})
	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: s1,
		LastSeq: 1,
		Turns: []agentproto.HydrateTurn{{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{{
			ID: "u1", Kind: "user", Status: "completed", Text: "Discuss these",
			Mentions: []agentproto.MentionInput{
				{Name: "docs/guide.md", Path: "docs/guide.md"},
				{Name: "README.md", Path: "README.md"},
			},
		}}}},
	})
	tt.Frame()
	rpBlk := findTiledBlockByKind(wl, win, blockKindRightPanel)
	if rpBlk == nil {
		t.Fatal("missing Right Panel")
	}
	rp := a.wsCtrl().EnsureRightPanelPane(rpBlk.ID)
	titles := func() string {
		var out []string
		for _, s := range rp.Surfaces {
			title := s.Title
			if s.ID == rp.ActiveSurfaceID {
				title = "*" + title
			}
			out = append(out, title)
		}
		return strings.Join(out, " ")
	}

	// Following a link inside the preview renames the tab it happened in.
	pressLink(t, tt, "Read the guide")
	tt.Frame()
	if got := titles(); got != "*guide.md" {
		t.Fatalf("after following the link, tabs = %q", got)
	}
	// So the card for that file lands on the same tab.
	click(t, tt, "@docs/guide.md")
	tt.Frame()
	if got := titles(); got != "*guide.md" {
		t.Fatalf("card for the file already shown, tabs = %q", got)
	}
	// A file that is not open gets its own tab, and switching back reuses it.
	click(t, tt, "@README.md")
	tt.Frame()
	click(t, tt, "@docs/guide.md")
	tt.Frame()
	if got := titles(); got != "*guide.md README.md" {
		t.Fatalf("after opening both cards, tabs = %q", got)
	}
	// A link to a file open elsewhere switches tabs instead of duplicating it.
	click(t, tt, "@README.md")
	tt.Frame()
	pressLink(t, tt, "Read the guide")
	tt.Frame()
	if got := titles(); got != "*guide.md README.md" {
		t.Fatalf("link to an already open file, tabs = %q", got)
	}

	var ids []string
	for _, layer := range win.Layers {
		kit.CollectLeafBlockIDs(layer.Layout, &ids)
	}
	if len(ids) != 2 {
		t.Fatalf("expected the chat and one Right Panel, got %v", ids)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "file-card-right-panel.png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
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
	blk := rightPanelTab(a, rpKindFiles)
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
	previewBlk := rightPanelTab(a, workspace.RPKindFile)
	if previewBlk == nil {
		t.Fatal("clicking a file did not open a preview tab")
	}
	if snap, ok := a.explorer().PreviewSnapshot(previewBlk.ID); !ok || filepath.Base(snap.Path) != "main.go" {
		t.Fatalf("preview snapshot = %+v ok=%v", snap, ok)
	}
	// Return to the Files tab beside the preview.
	a.explorer().OpenExplorerInWorkspace(chatID, "")
	tt.Frame()
	if again := rightPanelTab(a, rpKindFiles); again == nil || again.ID != blk.ID || !again.ExplorerExpanded[srcDir] {
		t.Fatalf("reopening Files should keep the tab and its expanded folders, got %+v", again)
	}

	click(t, tt, a.tx().ExplorerShowHidden())
	tt.Frame()
	if !tt.HasText(".hidden.md") {
		t.Fatalf("hidden file not shown: %v", tt.Texts())
	}
	click(t, tt, a.tx().ExplorerHideHidden())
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

// The Files tab carries the Explorer's own actions.
func TestExplorerTabCarriesItsActions(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	explorerTestTree(t, proj.RootPath)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	a.explorer().OpenExplorerInWorkspace(chatID, "")
	tt.Frame()

	for _, action := range []string{
		a.tx().ExplorerShowHidden(),
		a.tx().ExplorerRefresh(),
		a.tx().ExplorerRevealRoot(),
	} {
		if _, ok := tt.Find(action); !ok {
			t.Fatalf("Files tab missing %q: %v", action, tt.Texts())
		}
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "explorer-files-tab.png"))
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
	tt := testpreview.NewTester(t, a.inWindow(), 1280, 820)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	a.explorer().OpenExplorerInWorkspace(chatID, root)
	tt.Frame()
	blk := rightPanelTab(a, rpKindFiles)
	if blk == nil || a.explorer().ExplorerRoot(blk.ID) != root {
		t.Fatalf("gallery explorer = %+v", blk)
	}
	if !tt.HasText("docs") || !tt.HasText("skill") || !tt.HasText("AGENTS.md") {
		t.Fatalf("gallery rows missing: %v", tt.Texts())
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
