package explorer

import (
	"crypto/sha256"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestPatchRenderHeadless(t *testing.T) {
	t.Setenv("CI", "true")
	ex, _ := newTestController()
	state := &patchUIState{}
	data := kit.ParsePatchPreview(`diff --git a/old.txt b/new.txt
--- a/old.txt
+++ b/new.txt
@@ -1,2 +1,2 @@
-old
+new
 context
diff --git a/added.txt b/added.txt
new file mode 100644
--- /dev/null
+++ b/added.txt
@@ -0,0 +1 @@
+added
`)
	tx := locales.In("en")
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.renderPatchPreviewView(c, c.Theme(), kit.Colors(c.Theme().Dark), tx, "patch-test", data, state)
	}, 900, 600)
	tt.Frame()
	if !tt.HasText(tx.FilePreviewPatchLabel()) || !tt.HasText("old") && !tt.HasText("-old") {
		t.Fatalf("missing patch content: %v", tt.Texts())
	}
	testClick(t, tt, "added.txt")
	tt.Frame()
	if state.Selected != 1 || !tt.HasText("+added") {
		t.Fatalf("selection = %d, texts = %v", state.Selected, tt.Texts())
	}
	testClick(t, tt, tx.FilePreviewToggleWrap())
	tt.Frame()
	if !state.SoftWrap {
		t.Fatal("wrap not toggled")
	}
	data = kit.ParsePatchPreview("")
	tt.Frame()
	if !tt.HasText(tx.FilePreviewPatchEmpty()) {
		t.Fatalf("missing empty state: %v", tt.Texts())
	}
}

func TestExplorerHeaderChromeVisibleInDotfilesOnlyDirectory(t *testing.T) {
	ex, h := newTestController()
	h.blocks["exp-1"] = BlockRef{ID: "exp-1", Kind: "explorer", ExplorerShowHidden: false}
	ep := ex.ensureExplorerPane("exp-1")
	ep.dirs["/tmp/dotfiles"] = &explorerDirData{
		Entries: []explorerEntry{
			{Name: ".env", Path: "/tmp/dotfiles/.env"},
			{Name: ".gitignore", Path: "/tmp/dotfiles/.gitignore"},
		},
	}
	blk := h.blocks["exp-1"]
	if !ex.explorerHeaderChromeVisible(&blk, "/tmp/dotfiles") {
		t.Fatalf("expected explorer header chrome to remain visible in dotfiles-only folder")
	}
	ep.dirs["/tmp/empty"] = &explorerDirData{Entries: nil}
	if ex.explorerHeaderChromeVisible(&blk, "/tmp/empty") {
		t.Fatalf("expected explorer header chrome to remain hidden in truly empty folder")
	}
}

func TestControllerExplorerAndPreviewLifecycle(t *testing.T) {
	ex, h := newTestController()
	dir := t.TempDir()
	sample := filepath.Join(dir, "main.go")
	if err := os.WriteFile(sample, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ex.OpenExplorerInWorkspace("chat-1", dir)
	if got := ex.ExplorerRoot("exp-1"); got != dir {
		t.Fatalf("ExplorerRoot = %q, want %q", got, dir)
	}
	if h.navRecords == 0 {
		t.Fatal("expected OpenExplorerInWorkspace to record workspace nav")
	}

	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: sample, Line: 2})
	snap, ok := ex.PreviewSnapshot("fp-1")
	if !ok || snap.Path != sample || snap.TargetLine != 2 || snap.KindName != "code" {
		t.Fatalf("unexpected PreviewSnapshot: ok=%v snap=%+v", ok, snap)
	}

	ex.DetachPreviewMedia("fp-1")
	ex.DestroyFilePreviewPane("fp-1")
	if _, ok := ex.PreviewSnapshot("fp-1"); ok {
		t.Fatal("expected DestroyFilePreviewPane to remove preview state")
	}
	ex.DestroyExplorerPane("exp-1")
	if ex.explorers["exp-1"] != nil {
		t.Fatal("expected DestroyExplorerPane to remove explorer state")
	}
}

func TestFilePreviewImageHashReload(t *testing.T) {
	ex, _ := newTestController()
	dir := t.TempDir()
	svgRed := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="8" height="8"><rect width="8" height="8" fill="#ff0000"/></svg>`)
	svgBlue := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="8" height="8"><rect width="8" height="8" fill="#0000ff"/></svg>`)
	imgPath := filepath.Join(dir, "icon.svg")
	if err := os.WriteFile(imgPath, svgRed, 0o644); err != nil {
		t.Fatal(err)
	}
	origInfo, err := os.Stat(imgPath)
	if err != nil {
		t.Fatal(err)
	}
	fp := &filePreviewPane{}
	fp.openTarget(ex, kit.FilePreviewTarget{Path: imgPath}, dir)
	if fp.kind != fileKindImage || !fp.mediaView.hasImgHash || fp.mediaView.imgHash != sha256.Sum256(svgRed) {
		t.Fatalf("expected filePreviewPane image loaded with red hash, got kind=%v hasHash=%v", fp.kind, fp.mediaView.hasImgHash)
	}
	fpFirstSrc := fp.mediaView.imgSrc
	if err := os.WriteFile(imgPath, svgBlue, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(imgPath, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	fp.openTarget(ex, kit.FilePreviewTarget{Path: imgPath}, dir)
	if fp.mediaView.imgHash != sha256.Sum256(svgBlue) || fp.mediaView.imgSrc == fpFirstSrc {
		t.Fatalf("expected filePreviewPane.openTarget to reload image when content hash changes despite identical size/mtime")
	}
}

func TestFilePreviewTypographyAndMarkdownOptions(t *testing.T) {
	ex, h := newTestController()
	dir := t.TempDir()
	sampleFile := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(sampleFile, []byte("package demo\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.RenderFilePreviewBlock(c, RenderPreviewOpts{
			Theme:   c.Theme(),
			Palette: kit.Colors(c.Theme().Dark),
			Metrics: kit.Metrics(false),
			BlockID: "fp-1",
			PaneW:   600,
		})
	}, 700, 500)
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: sampleFile})
	tt.Frame()
	fp := ex.previews["fp-1"]
	if fp == nil || fp.edState.Font != (ui.Font{}) || fp.edState.LineHeight != 0 {
		t.Fatalf("expected default FilePreview editor Font/LineHeight zero overrides, got font=%+v lh=%v", fp.edState.Font, fp.edState.LineHeight)
	}

	h.uiFont = "Hiragino Sans GB"
	h.monoFont = "Menlo, ui-monospace"
	h.contentSize = 17
	h.contentDelta = 4
	h.proseLH = 1.85
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: sampleFile})
	tt.Frame()
	if !strings.HasPrefix(fp.edState.Font.Family, "Menlo, ") || fp.edState.Font.Size != 17 || math.Abs(float64(fp.edState.LineHeight-1.83)) > 0.02 {
		t.Fatalf("expected FilePreview editor to reflect custom mono font/size/lineHeight, got font=%+v lh=%v", fp.edState.Font, fp.edState.LineHeight)
	}

	var checkedOpts bool
	checkTT := testpreview.NewTester(t, func(c *ui.Context) {
		fpPane := &filePreviewPane{path: sampleFile, projectRoot: dir}
		fpOpts := fpPane.markdownViewOptionsFor(c, c.Theme(), ex, "fp-1", true, false)
		if fpOpts.Theme.Font != "Hiragino Sans GB" || !strings.HasPrefix(fpOpts.Theme.CodeFont, "Menlo, ") || fpOpts.Theme.FontSize <= 11.5 {
			t.Fatalf("unexpected file_md markdown theme: %+v", fpOpts.Theme)
		}
		checkedOpts = true
	}, 400, 300)
	checkTT.Frame()
	if !checkedOpts {
		t.Fatal("markdown options check did not run")
	}
}

func TestFilePreviewLineJumpHighlight(t *testing.T) {
	ex, _ := newTestController()
	dir := t.TempDir()
	var sb strings.Builder
	for i := 1; i <= 1200; i++ {
		fmt.Fprintf(&sb, "// line %04d\n", i)
	}
	svcGo := filepath.Join(dir, "service.go")
	if err := os.WriteFile(svcGo, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.RenderFilePreviewBlock(c, RenderPreviewOpts{
			Theme:   c.Theme(),
			Palette: kit.Colors(c.Theme().Dark),
			Metrics: kit.Metrics(false),
			BlockID: "fp-1",
			PaneW:   600,
		})
	}, 700, 500)
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: svcGo, Line: 1090})
	tt.Frame()
	fp := ex.previews["fp-1"]
	for i := 0; i < 3 && (fp.appliedJumpSeq != fp.pendingJumpSeq || tt.FramePending()); i++ {
		tt.Frame()
	}
	wantLine0 := 1089
	if cur := fp.edState.CursorPos(); cur.Line != wantLine0 {
		t.Fatalf("editor CursorPos().Line = %d, want %d", cur.Line, wantLine0)
	}
	if fp.edState.ViewportHeight() <= 0 || fp.edState.ScrollY() <= 0 {
		t.Fatalf("expected viewport > 0 and scroll > 0, vp=%.1f scroll=%.1f", fp.edState.ViewportHeight(), fp.edState.ScrollY())
	}
	if len(fp.edState.LineBackgrounds) != 1 || fp.edState.LineBackgrounds[0].First != wantLine0 {
		t.Fatalf("LineBackgrounds = %+v, want line %d", fp.edState.LineBackgrounds, wantLine0)
	}
	if len(fp.edState.GutterMarks) != 1 || fp.edState.GutterMarks[0].Line != wantLine0 {
		t.Fatalf("GutterMarks = %+v, want line %d", fp.edState.GutterMarks, wantLine0)
	}
}

func TestFilePreviewEntranceAnimationStates(t *testing.T) {
	ex, h := newTestController()
	dir := t.TempDir()
	sample := filepath.Join(dir, "main.go")
	if err := os.WriteFile(sample, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.RenderFilePreviewBlock(c, RenderPreviewOpts{
			Theme:   c.Theme(),
			Palette: kit.Colors(c.Theme().Dark),
			Metrics: kit.Metrics(false),
			BlockID: "fp-1",
			PaneW:   600,
		})
	}, 700, 500)
	h.motionEnabled = true
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: sample, Line: 1})
	tt.Frame()
	fp := ex.previews["fp-1"]
	if fp.mediaView.entranceAt.IsZero() {
		t.Fatal("expected entranceAt to be active under enabled motion right after opening")
	}
	tt.Advance(180 * time.Millisecond)
	tt.Frame()
	if !fp.mediaView.entranceAt.IsZero() {
		t.Fatal("expected entranceAt to clear after 140ms transition")
	}

	h.motionEnabled = false
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: sample, Line: 1})
	tt.Frame()
	if !fp.mediaView.entranceAt.IsZero() {
		t.Fatal("expected disabled motion to skip entrance animation")
	}
}
