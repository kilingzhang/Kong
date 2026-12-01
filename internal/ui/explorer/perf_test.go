//go:build !ios && !android

package explorer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func buildLargePerfDiff(hunks int) string {
	var diffLines strings.Builder
	for h := 0; h < hunks; h++ {
		fmt.Fprintf(&diffLines, "@@ -%d,30 +%d,30 @@ func renderFilePreview_%02d()\n", h*30+1, h*30+1, h)
		for l := 0; l < 10; l++ {
			fmt.Fprintf(&diffLines, " \tctxVal := computeRowOffset(%d, %d)\n", h, l)
			fmt.Fprintf(&diffLines, "-\toldSpan := tokenizeLine(%d, %d)\n", h, l)
			fmt.Fprintf(&diffLines, "+\tnewSpan := cachedSpans[%d]\n", h*30+l)
		}
	}
	return diffLines.String()
}

func BenchmarkDesktopFilePreviewDiffScrollGlass(b *testing.B) {
	ex, _ := newTestController()
	dir := b.TempDir()
	samplePath := filepath.Join(dir, "desktop_diff.go")
	if err := os.WriteFile(samplePath, []byte("package main\nfunc demo() {}\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	tt := testpreview.NewTester(b, func(c *ui.Context) {
		ex.RenderFilePreviewBlock(c, RenderPreviewOpts{
			Theme:   c.Theme(),
			Palette: kit.Colors(true),
			Metrics: kit.Metrics(false),
			BlockID: "fp-1",
			PaneW:   900,
		})
	}, 900, 700)
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{
		Path:       samplePath,
		Diff:       buildLargePerfDiff(20),
		PreferDiff: true,
	})
	fp := ex.previews["fp-1"]
	fp.softWrap = false
	tt.Frame()
	maxY := fp.diffView.diffScroll.MaxY
	if maxY < 200 {
		b.Fatalf("expected scrollable desktop file preview diff, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		fp.diffView.diffScroll.Y = float32((i*53)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkDesktopExplorerScrollGlass(b *testing.B) {
	ex, h := newTestController()
	h.hasBackend = true
	dir := b.TempDir()
	for i := 0; i < 200; i++ {
		p := filepath.Join(dir, fmt.Sprintf("desktop_comp_%03d.go", i))
		if err := os.WriteFile(p, []byte("package demo\n"), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	tt := testpreview.NewTester(b, func(c *ui.Context) {
		ex.RenderExplorerBlock(c, RenderExplorerOpts{
			Theme:   c.Theme(),
			Palette: kit.Colors(true),
			Metrics: kit.Metrics(false),
			BlockID: "exp-1",
		})
	}, 360, 700)
	ex.OpenExplorerInWorkspace("chat-1", dir)
	ep := ex.ensureExplorerPane("exp-1")
	tt.Frame()
	if len(ep.cachedRows) < 200 {
		b.Fatalf("expected >= 200 explorer rows, got %d", len(ep.cachedRows))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ep.list.ScrollTo((i*7)%180, ui.Start)
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func TestDesktopExplorerCachedRowsReused(t *testing.T) {
	ex, h := newTestController()
	h.hasBackend = true
	dir := t.TempDir()
	for i := 0; i < 60; i++ {
		p := filepath.Join(dir, fmt.Sprintf("file_%02d.go", i))
		if err := os.WriteFile(p, []byte("package demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.RenderExplorerBlock(c, RenderExplorerOpts{
			Theme:   c.Theme(),
			Palette: kit.Colors(true),
			Metrics: kit.Metrics(false),
			BlockID: "exp-1",
		})
	}, 360, 700)
	ex.OpenExplorerInWorkspace("chat-1", dir)
	ep := ex.ensureExplorerPane("exp-1")
	tt.Frame()
	if len(ep.cachedRows) != 60 {
		t.Fatalf("expected 60 cached explorer rows, got %d", len(ep.cachedRows))
	}
	firstPtr := &ep.cachedRows[0]
	ep.list.ScrollTo(30, ui.Start)
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if &ep.cachedRows[0] != firstPtr {
		t.Fatalf("expected explorer cachedRows to be reused across scroll frames")
	}
}

func BenchmarkMobileFilePreviewDiffScroll(b *testing.B) {
	ex, _ := newTestController()
	dir := b.TempDir()
	samplePath := filepath.Join(dir, "diff_perf.go")
	if err := os.WriteFile(samplePath, []byte("package main\nfunc demo() {}\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	tt := testpreview.NewTester(b, func(c *ui.Context) {
		ex.RenderFilePreviewBlock(c, RenderPreviewOpts{
			Theme:   c.Theme(),
			Palette: kit.Colors(true),
			Metrics: kit.Metrics(true),
			BlockID: "fp-1",
			PaneW:   390,
		})
	}, 390, 844)
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{
		Path:       samplePath,
		Diff:       buildLargePerfDiff(20),
		PreferDiff: true,
	})
	fp := ex.previews["fp-1"]
	fp.softWrap = false
	tt.Frame()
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

func TestMobileFilePreviewDiffTokenCacheReuse(t *testing.T) {
	ex, _ := newTestController()
	dir := t.TempDir()
	samplePath := filepath.Join(dir, "cache_check.go")
	if err := os.WriteFile(samplePath, []byte("package main\nfunc demo() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.RenderFilePreviewBlock(c, RenderPreviewOpts{
			Theme:   c.Theme(),
			Palette: kit.Colors(true),
			Metrics: kit.Metrics(true),
			BlockID: "fp-1",
			PaneW:   390,
		})
	}, 390, 844)
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{
		Path:       samplePath,
		Diff:       buildLargePerfDiff(20),
		PreferDiff: true,
	})
	fp := ex.previews["fp-1"]
	fp.softWrap = false
	tt.Frame()
	cache := fp.diffView.highlights.entries
	if len(cache) == 0 || len(cache[1].spans) == 0 {
		t.Fatal("the first code row should be highlighted")
	}
	if cache[100].spans != nil {
		t.Fatal("an offscreen row was highlighted")
	}
	firstSpan := &cache[1].spans[0]
	fp.diffView.diffScroll.Y = 100
	tt.Frame()
	if got := fp.diffView.highlights.entries[1].spans; len(got) == 0 || &got[0] != firstSpan {
		t.Fatal("the same row was highlighted again during a small scroll")
	}
	fp.diffView.diffScroll.Y = fp.diffView.diffScroll.MaxY * 0.5
	tt.Frame()
	for _, entry := range cache {
		if entry.row > 200 && len(entry.spans) > 0 {
			return
		}
	}
	t.Fatal("jumping to another part of the diff did not highlight new rows")
}

func TestFilePreviewDiffTrackScrollInternals(t *testing.T) {
	ex, h := newTestController()
	dir := t.TempDir()
	var bodyLines []string
	for i := 1; i <= 80; i++ {
		bodyLines = append(bodyLines, fmt.Sprintf("+func generatedHelper%02d(input string) string { return input + \"-extra-wide-line-to-verify-horizontal-unwrapped-overflow-%02d\" }", i, i))
	}
	diffText := "@@ -0,0 +1,80 @@\n" + strings.Join(bodyLines, "\n")
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.RenderFilePreviewBlock(c, RenderPreviewOpts{
			Theme:   c.Theme(),
			Palette: kit.Colors(true),
			Metrics: kit.Metrics(false),
			BlockID: "fp-1",
			PaneW:   700,
		})
	}, 700, 600)
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{
		Path:          filepath.Join(dir, "big_generated.go"),
		Diff:          diffText,
		DiffKind:      "add",
		DiffAdditions: 80,
		PreferDiff:    true,
	})
	tt.Frame()
	fp := ex.previews["fp-1"]
	if fp == nil || !fp.isShowingDiff() || fp.diffView.diffScroll.MaxY <= 100 {
		t.Fatalf("expected scrollable diff pane with MaxY>100, fp=%v MaxY=%.1f", fp != nil, fp.diffView.diffScroll.MaxY)
	}
	if !fp.softWrap || fp.diffView.diffScroll.MaxX > 1 {
		t.Fatalf("expected Diff view to default to Word Wrap, softWrap=%v MaxX=%.1f", fp.softWrap, fp.diffView.diffScroll.MaxX)
	}
	testClick(t, tt, h.Msg().FilePreviewToggleWrap())
	tt.Frame()
	if fp.softWrap || fp.diffView.diffScroll.MaxX <= 10 {
		t.Fatalf("expected unwrapped long lines to produce MaxX>10, softWrap=%v MaxX=%.1f", fp.softWrap, fp.diffView.diffScroll.MaxX)
	}
	midX, midY := float32(350), float32(300)
	tt.Wheel(midX, midY, 0, 220)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if fp.diffView.diffScroll.Y <= 20 {
		t.Fatalf("expected wheel down to scroll diff view, Y=%.1f MaxY=%.1f", fp.diffView.diffScroll.Y, fp.diffView.diffScroll.MaxY)
	}
	tt.Wheel(midX, midY, 0, -400)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if fp.diffView.diffScroll.Y > 1 {
		t.Fatalf("expected wheel up to return to top, Y=%.1f", fp.diffView.diffScroll.Y)
	}
	tt.Wheel(midX, midY, 140, 0)
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	if fp.diffView.diffScroll.X <= 5 {
		t.Fatalf("expected horizontal wheel on unwrapped diff to increase ScrollX, X=%.1f MaxX=%.1f", fp.diffView.diffScroll.X, fp.diffView.diffScroll.MaxX)
	}
	testClick(t, tt, h.Msg().AgentCopyDiff())
	if copied := tt.Clipboard(); copied != diffText {
		t.Fatalf("Copy Diff copied %d of %d bytes", len(copied), len(diffText))
	}
	testClick(t, tt, h.Msg().FilePreviewToggleWrap())
	tt.Frame()
	if !fp.softWrap || fp.diffView.diffScroll.MaxX > 1 {
		t.Fatalf("expected Word Wrap to eliminate horizontal overflow, softWrap=%v MaxX=%.1f", fp.softWrap, fp.diffView.diffScroll.MaxX)
	}
}
