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

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

func makeProject(t *testing.T) (root string, files map[string]string) {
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

func TestFileBesideTheTree(t *testing.T) {
	root, _ := makeProject(t)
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

	tt := h.tab(t, blk.ID, 940, 620)
	tt.set(func() { h.ToggleExplorerExpanded(blk.ID, filepath.Join(root, "src")) })

	// While no file is chosen, the folder's overview stands beside the tree.
	tx := locales.In("en")
	tt.wants("feat/files-ui", strings.ToUpper(tx.ExplorerOverviewQuickOpen()), strings.ToUpper(tx.ExplorerOverviewChanges()), "app.go")

	// A click shows a file there, and opens no tab.
	tt.click("main.go")
	if len(h.openedRightPanel) != 0 {
		t.Fatalf("a click opened the tabs %+v", h.openedRightPanel)
	}
	tt.wants(tx.FilePreviewPinToTab())
	inline := ex.ensureFilePreviewPane(inlinePreviewBlockID(blk.ID))
	if inline.edState.Buffer == nil || !strings.Contains(inline.edState.Buffer.String(), "println") {
		t.Fatalf("the file beside the tree is not there: %v", tt.Texts())
	}

	// Without room beside the tree, a click opens a tab.
	h.tab(t, blk.ID, 380, 620).click("notes.txt")
	if len(h.openedRightPanel) != 1 || filepath.Base(h.openedRightPanel[0].Path) != "notes.txt" {
		t.Fatalf("a click in a narrow tree opened %+v", h.openedRightPanel)
	}
}

func TestExplorerSearchFallbackSortAndGitFilter(t *testing.T) {
	root, _ := makeProject(t)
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
	root, _ := makeProject(t)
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
	ex.submitExplorerCreate(&blk, ep, root, false, tx)
	if ep.action.errText != "" {
		t.Fatalf("create failed: %s", ep.action.errText)
	}
	if _, err := os.Stat(filepath.Join(root, "created.go")); err != nil {
		t.Fatalf("expected created.go on disk: %v", err)
	}
	startExplorerAction(ep, explorerActionNewFile, root, "", "", false)
	ep.action.input = "created.go"
	ex.submitExplorerCreate(&blk, ep, root, false, tx)
	if ep.action.errText != tx.ExplorerNameExists() {
		t.Fatalf("expected duplicate conflict %q, got %q", tx.ExplorerNameExists(), ep.action.errText)
	}

	// Rename created.go -> renamed.go.
	startExplorerAction(ep, explorerActionRename, root, filepath.Join(root, "created.go"), "created.go", false)
	ep.action.input = "renamed.go"
	ex.submitExplorerRename(&blk, ep, root, tx)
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
	root, _ := makeProject(t)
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

	// The same file beside the tree.
	h.SetExplorerSelectedPath(blk.ID, mainPath)
	inlineFP := ex.ensureFilePreviewPane(inlinePreviewBlockID(blk.ID))
	ex.OpenPreviewTarget(inlineFP.blockID, kit.FilePreviewTarget{Path: mainPath, ServerID: kit.LocalServerID}, root)
	inlineFP.enterEditMode(ex)
	inlineFP.edState.Buffer.Set("package main\n\nfunc main() {\n\tprintln(\"saved draft\")\n}\n")
	h.tab(t, blk.ID, 940, 620).wants(locales.In("en").FilePreviewSave())

	// Discard restores saved baseline.
	inlineFP.discardEdit(ex)
	if strings.Contains(inlineFP.edState.Buffer.String(), "saved draft") || !inlineFP.edState.ReadOnly {
		t.Fatalf("expected discardEdit to revert buffer and lock ReadOnly")
	}

	// 2. Markdown Outline parsing & jump + Sibling loading.
	h.blocks["fp-md"] = BlockRef{ID: "fp-md", Kind: "file_preview", ServerID: kit.LocalServerID}
	ex.OpenPreviewTarget("fp-md", kit.FilePreviewTarget{Path: mdPath, ServerID: kit.LocalServerID}, root)
	mdFP := ex.ensureFilePreviewPane("fp-md")
	items := parseMarkdownOutline(mdFP.textContent)
	if len(items) != 3 || items[0].title != "Kong Project" || items[1].slug != "getting-started" || items[2].level != 3 {
		t.Fatalf("unexpected outline items: %+v", items)
	}
	mdFP.outline.open = true
	h.tab(t, "fp-md", 720, 560).wants("Getting Started", "Architecture Notes")
	mdFP.goToHeading(items[1])
	if mdFP.mdView.jump != "getting-started" {
		t.Fatalf("the document goes to %q", mdFP.mdView.jump)
	}

	// 3. Image preview zoom & backdrop controls.
	h.blocks["fp-img"] = BlockRef{ID: "fp-img", Kind: "file_preview", ServerID: kit.LocalServerID}
	ex.OpenPreviewTarget("fp-img", kit.FilePreviewTarget{Path: imgPath, ServerID: kit.LocalServerID}, root)
	imgFP := ex.ensureFilePreviewPane("fp-img")
	at := h.tab(t, "fp-img", 720, 540)
	at.click(locales.In("en").FilePreviewImageZoomIn())
	if imgFP.mediaView.imgZoom <= 0 {
		t.Fatal("the picture did not get larger")
	}
	at.click(locales.In("en").FilePreviewImageBackdrop())
	if imgFP.mediaView.imgBackdrop == 0 {
		t.Fatal("the picture stands on the same ground")
	}
}
