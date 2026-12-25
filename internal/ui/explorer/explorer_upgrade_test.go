package explorer

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/locales"
)

func saveUpgradeSnapshot(t *testing.T, name string, tt *testpreview.Tester) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, tt.Image()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func makeUpgradeFixtureDir(t *testing.T) (root string, files map[string]string) {
	t.Helper()
	root = t.TempDir()
	files = map[string]string{
		"README.md":        "# Kong Project\n\nWelcome to Kong.\n\n## Getting Started\n\nRun tests.\n\n### Architecture Notes\n\nDetails.\n",
		"main.go":          "package main\n\nfunc main() {\n\tprintln(\"hello\")\n}\n",
		"notes.txt":        "alpha line\nbeta line\n",
		"src/app.go":       "package src\n\nfunc Run() {}\n",
		"src/sub/deep.go":  "package sub\n\nconst Version = 1\n",
		".hidden":          "secret\n",
		"nested/guide.txt": "nested file\n",
	}
	for rel, body := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	img := image.NewRGBA(image.Rect(0, 0, 120, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 120; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8((x * 2) % 255), G: 110, B: uint8((y * 3) % 255), A: 255})
		}
	}
	var imgBuf bytes.Buffer
	if err := png.Encode(&imgBuf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "preview.png"), imgBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, files
}

func newExplorerTestHarness(root string) (*fakeHost, *Controller, BlockRef) {
	ex, h := newTestController()
	h.hasBackend = true
	h.projects["p1"] = agentproto.Project{ID: "p1", RootPath: root}
	h.selectedProjectID = "p1"
	blk := BlockRef{
		ID:               "exp-1",
		Kind:             "explorer",
		ProjectID:        "p1",
		ExplorerRoot:     root,
		ExplorerExpanded: map[string]bool{},
		ServerID:         kit.LocalServerID,
	}
	h.blocks[blk.ID] = blk
	return h, ex, blk
}

func TestExplorerSplitOverviewAndPinToTab(t *testing.T) {
	root, _ := makeUpgradeFixtureDir(t)
	h, ex, blk := newExplorerTestHarness(root)
	h.gitInfo = kongrpc.FSGitInfoOutput{
		IsRepo: true,
		Root:   root,
		Branch: "feat/files-ui",
		Files: map[string]string{
			"main.go":    "M",
			"src/app.go": "A",
		},
	}

	var paneW float32 = 940
	renderBlk := func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Box(c).Fill().Background(p.Pane).Children(func() {
			ex.RenderExplorerBlock(c, RenderExplorerOpts{
				Theme: c.Theme(), Palette: p, BlockID: blk.ID, PaneW: paneW,
			})
		})
	}

	tt := testpreview.NewTester(t, renderBlk, 940, 620)
	tt.Frame()

	// Expand src so snapshots show nested tree indentation + guide lines + dirty child status.
	srcDir := filepath.Join(root, "src")
	blkCur := h.blocks[blk.ID]
	blkCur.ExplorerExpanded[srcDir] = true
	h.blocks[blk.ID] = blkCur
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	// Folder Overview should render when no file is selected in split mode.
	tx := locales.In("en")
	if !tt.HasText("feat/files-ui") || !tt.HasText(strings.ToUpper(tx.ExplorerOverviewQuickOpen())) || !tt.HasText(strings.ToUpper(tx.ExplorerOverviewChanges())) {
		t.Fatalf("expected split Folder Overview + Git branch/changes, got %v", tt.Texts())
	}
	saveUpgradeSnapshot(t, "explorer-split-overview-light", tt)
	tt.SetDark(true)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	saveUpgradeSnapshot(t, "explorer-split-overview-dark", tt)
	tt.SetDark(false)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	// Single-click main.go in wide split mode opens inline preview WITHOUT pinning a standalone tab.
	if err := tt.Click("main.go"); err != nil {
		t.Fatalf("click main.go: %v", err)
	}
	tt.Frame()
	if len(h.openedRightPanel) != 0 {
		t.Fatalf("expected inline split preview on single click, got tab opens %+v", h.openedRightPanel)
	}
	inlineFP := ex.ensureFilePreviewPane(inlinePreviewBlockID(blk.ID))
	if !tt.HasText(tx.FilePreviewPinToTab()) || inlineFP.edState.Buffer == nil || !strings.Contains(inlineFP.edState.Buffer.String(), "println") {
		t.Fatalf("expected inline preview code + Pin to Tab action, got buf=%v texts=%v", inlineFP.edState.Buffer, tt.Texts())
	}

	// Narrow pane < 600pt switches to single-pane mode and single-clicking opens a Right Panel tab.
	paneW = 380
	narrowTT := testpreview.NewTester(t, renderBlk, 380, 620)
	narrowTT.Frame()
	narrowTT.Advance(250 * time.Millisecond)
	narrowTT.Frame()
	saveUpgradeSnapshot(t, "explorer-narrow-light", narrowTT)
	if err := narrowTT.Click("notes.txt"); err != nil {
		t.Fatalf("click notes.txt narrow: %v", err)
	}
	narrowTT.Frame()
	if len(h.openedRightPanel) != 1 || filepath.Base(h.openedRightPanel[0].Path) != "notes.txt" {
		t.Fatalf("expected narrow single click to open Right Panel tab for notes.txt, got %+v", h.openedRightPanel)
	}
}

func TestExplorerSearchFallbackSortAndGitFilter(t *testing.T) {
	root, _ := makeUpgradeFixtureDir(t)
	h, ex, blk := newExplorerTestHarness(root)
	h.gitInfo = kongrpc.FSGitInfoOutput{
		IsRepo: true,
		Root:   root,
		Branch: "main",
		Files: map[string]string{
			"src/app.go": "M",
		},
	}

	ep := ex.ensureExplorerPane(blk.ID)
	ep.reset(root)
	// Test sort modes on cached tree rows.
	ep.ensureDir(ex, root)
	ep.sortMode = sortNameDesc
	rows := ex.explorerRows(&blk, ep)
	var firstFile string
	for _, r := range rows {
		if r.Kind == rowEntry && !r.IsDir {
			firstFile = r.Name
			break
		}
	}
	if firstFile != "README.md" && firstFile != "preview.png" {
		t.Fatalf("expected descending file sort first file README.md/preview.png, got %q", firstFile)
	}

	// Test Git Changed-only filter keeps dirty dir/files and drops clean files.
	ep.ensureGitInfo(ex, root)
	ep.git.onlyChanged = true
	changedRows := ex.explorerRows(&blk, ep)
	foundSrc := false
	for _, r := range changedRows {
		if r.Name == "notes.txt" {
			t.Fatalf("clean file notes.txt should be hidden when onlyChanged=true")
		}
		if r.Name == "src" && r.DirDirty {
			foundSrc = true
		}
	}
	if !foundSrc {
		t.Fatalf("expected dirty directory src with DirDirty=true in changedRows=%+v", changedRows)
	}

	// Test fs.search + fallback to loaded dirs when remote returns method_not_found.
	ep.git.onlyChanged = false
	ep.triggerSearch(ex, &blk, root, kit.LocalServerID, "app")
	if len(ep.search.entries) == 0 || ep.search.entries[0].Name != "app.go" {
		t.Fatalf("expected fs.search to find app.go, got %+v", ep.search.entries)
	}
	ep.ensureDir(ex, filepath.Join(root, "nested"))
	h.failSearch = true
	ep.search.lastQuery = ""
	ep.triggerSearch(ex, &blk, root, kit.LocalServerID, "guide")
	if !ep.search.usedFallback || len(ep.search.entries) == 0 || ep.search.entries[0].Name != "guide.txt" {
		t.Fatalf("expected fallback search to find guide.txt, usedFallback=%v entries=%+v", ep.search.usedFallback, ep.search.entries)
	}
}

func TestExplorerInlineCRUDLifecycle(t *testing.T) {
	root, _ := makeUpgradeFixtureDir(t)
	_, ex, blk := newExplorerTestHarness(root)
	ep := ex.ensureExplorerPane(blk.ID)
	tx := locales.In("en")

	// Validation rejects slashes.
	if validateExplorerName("a/b.go", tx) == "" {
		t.Fatalf("expected invalid name error for slash")
	}

	// Create new file + conflict detection.
	startExplorerAction(ep, explorerActionNewFile, root, "", "", false)
	ep.action.input = "created.go"
	ex.submitExplorerCreate(nil, &blk, ep, root, false, tx)
	if ep.action.errText != "" {
		t.Fatalf("create failed: %s", ep.action.errText)
	}
	if _, err := os.Stat(filepath.Join(root, "created.go")); err != nil {
		t.Fatalf("expected created.go on disk: %v", err)
	}
	startExplorerAction(ep, explorerActionNewFile, root, "", "", false)
	ep.action.input = "created.go"
	ex.submitExplorerCreate(nil, &blk, ep, root, false, tx)
	if ep.action.errText != tx.ExplorerNameExists() {
		t.Fatalf("expected duplicate conflict %q, got %q", tx.ExplorerNameExists(), ep.action.errText)
	}

	// Rename created.go -> renamed.go.
	startExplorerAction(ep, explorerActionRename, root, filepath.Join(root, "created.go"), "created.go", false)
	ep.action.input = "renamed.go"
	ex.submitExplorerRename(nil, &blk, ep, root, tx)
	if _, err := os.Stat(filepath.Join(root, "renamed.go")); err != nil {
		t.Fatalf("expected renamed.go on disk: %v", err)
	}

	// Delete renamed.go.
	startExplorerAction(ep, explorerActionDeleteConfirm, root, filepath.Join(root, "renamed.go"), "renamed.go", false)
	ex.submitExplorerDelete(&blk, ep, root)
	if _, err := os.Stat(filepath.Join(root, "renamed.go")); !os.IsNotExist(err) {
		t.Fatalf("expected renamed.go removed, stat err=%v", err)
	}
}

func TestFilePreviewEditSaveConflictAndOutlineAndImageZoom(t *testing.T) {
	root, _ := makeUpgradeFixtureDir(t)
	h, ex, blk := newExplorerTestHarness(root)
	mainPath := filepath.Join(root, "main.go")
	mdPath := filepath.Join(root, "README.md")
	imgPath := filepath.Join(root, "preview.png")

	// 1. Inline Edit, Save, Discard & External-Change Conflict Guard.
	ex.OpenPreviewTarget("fp-1", kit.FilePreviewTarget{Path: mainPath, ServerID: kit.LocalServerID}, root)
	fp := ex.ensureFilePreviewPane("fp-1")
	if !fp.canEdit() {
		t.Fatalf("expected main.go editable")
	}
	fp.enterEditMode(ex)
	if !fp.edit.editing || fp.edState.ReadOnly {
		t.Fatalf("expected edit mode unlocked ReadOnly=false")
	}
	fp.edState.Buffer.Set("package main\n// edited\n")
	if !fp.isDirty() {
		t.Fatalf("expected isDirty=true after buffer edit")
	}

	// External file change while dirty must mark externalModified instead of overwriting user's buffer!
	ex.SyncFilePreviewAfterFileChange("s1", []agentproto.FileChangeMeta{{Path: mainPath, Kind: "edit"}}, true)
	if fp.edit.externalModified {
		t.Fatal("a file that holds the same as before counts as changed")
	}
	if err := os.WriteFile(mainPath, []byte("package main\n// by an agent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex.SyncFilePreviewAfterFileChange("s1", []agentproto.FileChangeMeta{{Path: mainPath, Kind: "edit"}}, true)
	if !fp.edit.externalModified || !strings.Contains(fp.edState.Buffer.String(), "// edited") {
		t.Fatalf("expected externalModified guard preserving unsaved edits, got extMod=%v buf=%q", fp.edit.externalModified, fp.edState.Buffer.String())
	}

	// Save writes disk & updates modified metadata.
	fp.saveEdit(ex)
	data, err := os.ReadFile(mainPath)
	if err != nil || !strings.Contains(string(data), "// edited") {
		t.Fatalf("expected saved file on disk, err=%v data=%q", err, string(data))
	}
	if fp.isDirty() || fp.edit.externalModified {
		t.Fatalf("expected clean state after save")
	}

	// Snapshot split Explorer editing main.go in Light & Dark.
	blk.ExplorerSelectedPath = mainPath
	ep := ex.ensureExplorerPane(blk.ID)
	ep.pendingRevealPath = mainPath
	inlineFP := ex.ensureFilePreviewPane(inlinePreviewBlockID(blk.ID))
	ex.OpenPreviewTarget(inlineFP.blockID, kit.FilePreviewTarget{Path: mainPath, ServerID: kit.LocalServerID}, root)
	inlineFP.enterEditMode(ex)
	inlineFP.edState.Buffer.Set("package main\n\nfunc main() {\n\tprintln(\"saved draft\")\n}\n")

	renderSplitEdit := func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Box(c).Fill().Background(p.Pane).Children(func() {
			ex.RenderExplorerBlock(c, RenderExplorerOpts{
				Theme: c.Theme(), Palette: p, BlockID: blk.ID, PaneW: 940,
			})
		})
	}
	tt := testpreview.NewTester(t, renderSplitEdit, 940, 620)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	saveUpgradeSnapshot(t, "explorer-split-edit-light", tt)
	tt.SetDark(true)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	saveUpgradeSnapshot(t, "explorer-split-edit-dark", tt)

	// Discard restores saved baseline.
	inlineFP.discardEdit(ex)
	if strings.Contains(inlineFP.edState.Buffer.String(), "saved draft") || !inlineFP.edState.ReadOnly {
		t.Fatalf("expected discardEdit to revert buffer and lock ReadOnly")
	}

	// 2. Markdown Outline parsing & jump + Sibling loading.
	h.blocks["fp-md"] = BlockRef{ID: "fp-md", Kind: "file_preview", ServerID: kit.LocalServerID}
	ex.OpenPreviewTarget("fp-md", kit.FilePreviewTarget{Path: mdPath, ServerID: kit.LocalServerID}, root)
	mdFP := ex.ensureFilePreviewPane("fp-md")
	items := mdFP.ensureMarkdownOutline()
	if len(items) != 3 || items[0].title != "Kong Project" || items[1].slug != "getting-started" || items[2].level != 3 {
		t.Fatalf("unexpected outline items: %+v", items)
	}
	ex.jumpToOutlineItem(mdFP, items[1])
	if mdFP.mdView.mdAnchor != "getting-started" || mdFP.mdView.mdAnchorVer == 0 {
		t.Fatalf("expected anchor jump to getting-started, got anchor=%q ver=%d", mdFP.mdView.mdAnchor, mdFP.mdView.mdAnchorVer)
	}
	mdFP.outline.open = true
	mdTT := testpreview.NewTester(t, func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Box(c).Fill().Background(p.Pane).Children(func() {
			ex.RenderFilePreviewBlock(c, RenderPreviewOpts{
				Theme: c.Theme(), Palette: p, BlockID: "fp-md", PaneW: 720,
			})
		})
	}, 720, 560)
	mdTT.Frame()
	mdTT.Advance(250 * time.Millisecond)
	mdTT.Frame()
	saveUpgradeSnapshot(t, "explorer-preview-outline-light", mdTT)

	// 3. Image preview zoom & backdrop controls.
	h.blocks["fp-img"] = BlockRef{ID: "fp-img", Kind: "file_preview", ServerID: kit.LocalServerID}
	ex.OpenPreviewTarget("fp-img", kit.FilePreviewTarget{Path: imgPath, ServerID: kit.LocalServerID}, root)
	imgFP := ex.ensureFilePreviewPane("fp-img")
	imgTT := testpreview.NewTester(t, func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Box(c).Fill().Background(p.Pane).Children(func() {
			ex.RenderFilePreviewBlock(c, RenderPreviewOpts{
				Theme: c.Theme(), Palette: p, BlockID: "fp-img", PaneW: 720,
			})
		})
	}, 720, 540)
	imgTT.Frame()
	if err := imgTT.Click(locales.In("en").FilePreviewImageZoomIn()); err != nil {
		t.Fatalf("click zoom in: %v", err)
	}
	imgTT.Frame()
	if imgFP.mediaView.imgZoom <= 0 {
		t.Fatalf("expected non-zero custom zoom after zoom in")
	}
	if err := imgTT.Click(locales.In("en").FilePreviewImageBackdrop()); err != nil {
		t.Fatalf("click backdrop: %v", err)
	}
	imgTT.Frame()
	imgTT.Advance(250 * time.Millisecond)
	imgTT.Frame()
	if imgFP.mediaView.imgBackdrop == 0 {
		t.Fatalf("expected backdrop mode to advance")
	}
	saveUpgradeSnapshot(t, "explorer-preview-image-light", imgTT)
	imgTT.SetDark(true)
	imgTT.Advance(250 * time.Millisecond)
	imgTT.Frame()
	saveUpgradeSnapshot(t, "explorer-preview-image-dark", imgTT)
	_ = time.Now()
}
