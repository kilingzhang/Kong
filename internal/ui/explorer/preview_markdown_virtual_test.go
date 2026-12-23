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
	"kong/internal/previewfmt"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
)

func buildLargeMarkdownFixture() string {
	var b strings.Builder
	b.WriteString("# Architecture Spec\n\n")
	b.WriteString("Overview paragraph referencing [ref-link][arch-ref] and `ext_view_bridge.go`.\n\n")
	b.WriteString("```mermaid\ngraph LR\n  A[Client] --> B[Gateway]\n  B --> C[Node]\n```\n\n")
	for g := 1; g <= 26; g++ {
		fmt.Fprintf(&b, "## Group %d: Section Heading %d\n\n", g, g)
		fmt.Fprintf(&b, "Summary for group %d with `/proc/net/tcp`, `/api/control`, and `127.0.0.1:<port>`.\n\n", g)
		for i := 1; i <= 10; i++ {
			fmt.Fprintf(&b, "%d. Ordered item %d.%d describing streaming behavior and `workspace.ports.list`.\n", i, g, i)
		}
		b.WriteString("\n```go\nfunc handler() error {\n\treturn nil\n}\n```\n\n")
	}
	b.WriteString("[arch-ref]: https://example.com/spec\n")
	return b.String()
}

func TestMarkdownVirtualDocChunkingAndReferences(t *testing.T) {
	var small mdVirtualDoc
	small.ensure("# Hello\n\nShort paragraph.\n")
	if small.virtualize {
		t.Fatalf("expected small document not to virtualize, got %d chunks", len(small.chunks))
	}

	var withFootnote mdVirtualDoc
	withFootnote.ensure(buildLargeMarkdownFixture() + "\nFootnote[^1].\n\n[^1]: Footnote body.\n")
	if withFootnote.virtualize {
		t.Fatalf("expected document with footnotes not to virtualize")
	}

	var large mdVirtualDoc
	large.ensure(buildLargeMarkdownFixture())
	if !large.virtualize {
		t.Fatalf("expected large document to virtualize")
	}
	if len(large.chunks) < 16 {
		t.Fatalf("expected >= 16 chunks for large fixture, got %d", len(large.chunks))
	}

	hasPlainChunk := false
	hasMermaidChunk := false
	hasPreservedRef := false
	hasSplitOrderedSix := false
	for _, ch := range large.chunks {
		if !ch.hasMedia {
			hasPlainChunk = true
		}
		if ch.isMermaid {
			hasMermaidChunk = true
		}
		if strings.Contains(ch.text, "[arch-ref]: https://example.com/spec") {
			hasPreservedRef = true
		}
		if strings.HasPrefix(ch.text, "5. Ordered item") {
			hasSplitOrderedSix = true
		}
	}
	if !hasPlainChunk {
		t.Fatalf("expected at least one plain chunk with hasMedia=false")
	}
	if !hasMermaidChunk {
		t.Fatalf("expected mermaid chunk to be detected")
	}
	if !hasPreservedRef {
		t.Fatalf("expected reference link definition to be preserved on chunks referencing brackets")
	}
	if !hasSplitOrderedSix {
		t.Fatalf("expected split ordered list chunk to start with '5. Ordered item'")
	}
	if idx := large.findAnchorChunk("group-5-section-heading-5"); idx < 0 {
		t.Fatalf("expected heading anchor 'group-5-section-heading-5' to resolve to a chunk")
	}
}

func TestMarkdownNormalizeCacheAndMermaidBitmapCache(t *testing.T) {
	src := "Link [file](/tmp/my file.md) and code `foo\\`bar`."
	n1 := workbench.NormalizeMarkdownText(src)
	n2 := workbench.NormalizeMarkdownText(src)
	if n1 != n2 {
		t.Fatalf("NormalizeMarkdownText mismatch: %q vs %q", n1, n2)
	}

	svgDoc := ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="120" height="60" viewBox="0 0 120 60"><rect width="120" height="60" fill="#2563eb"/></svg>`))
	res := &previewfmt.MermaidRendered{
		SVG:    svgDoc,
		Width:  120,
		Height: 60,
	}
	bm1 := res.RasterizedBitmap(240, 120)
	bm2 := res.RasterizedBitmap(240, 120)
	if bm1 == nil || bm1 != bm2 {
		t.Fatalf("expected RasterizedBitmap to cache and return the same *ui.Bitmap pointer")
	}
	bm3 := res.RasterizedBitmap(360, 180)
	if bm3 == nil || bm3 == bm1 {
		t.Fatalf("expected distinct pixel size to return distinct *ui.Bitmap")
	}
}

func TestFilePreviewMarkdownVirtualScrollAndCodeLinkCache(t *testing.T) {
	ex, h := newTestController()
	h.motionEnabled = true
	dir := t.TempDir()
	mdPath := filepath.Join(dir, "large_spec.md")
	if err := os.WriteFile(mdPath, []byte(buildLargeMarkdownFixture()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ext_view_bridge.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.RenderFilePreviewBlock(c, RenderPreviewOpts{
			Theme:       c.Theme(),
			Palette:     kit.Colors(false),
			BlockID:     "fp-1",
			FadeContent: true,
			PaneW:       900,
		})
	}, 1100, 820)
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: mdPath})
	fp := ex.previews["fp-1"]
	fp.applyLoadResult(ex, loadFilePreviewData(mdPath, 0))
	fp.projectRoot = dir
	for range 10 {
		tt.Advance(40 * time.Millisecond)
		tt.Frame()
	}

	if !fp.mdView.mdVirtual.virtualize {
		t.Fatalf("expected large_spec.md to use virtualized markdown rendering")
	}
	if fp.mdView.mdScroll.MaxY < 600 {
		t.Fatalf("expected scrollable virtual markdown, got MaxY=%.1f", fp.mdView.mdScroll.MaxY)
	}
	if len(fp.mdView.mdCodeLinkCache) == 0 {
		t.Fatalf("expected fp.mdCodeLinkCache to populate on first frame")
	}
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "Group 8: Section Heading 8") {
			t.Fatalf("expected offscreen Group 8 heading not to be mounted at scrollY=0")
		}
	}

	cx, cy := float32(550), float32(410)
	for range 18 {
		tt.Scroll(cx, cy, 0, 120)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if fp.mdView.mdScroll.Y < 400 {
		t.Fatalf("expected mouse wheel scroll to advance mdScroll.Y, got %.1f", fp.mdView.mdScroll.Y)
	}
	midY := fp.mdView.mdScroll.Y
	for range 12 {
		tt.Scroll(cx, cy, 0, -18)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if fp.mdView.mdScroll.Y >= midY {
		t.Fatalf("expected upward small-step scroll to decrease mdScroll.Y: before=%.1f after=%.1f", midY, fp.mdView.mdScroll.Y)
	}

	fp.mdView.mdAnchor = "group-8-section-heading-8"
	fp.mdView.mdAnchorVer++
	for range 30 {
		tt.Advance(24 * time.Millisecond)
		tt.Frame()
	}
	foundGroup8 := false
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "Group 8: Section Heading 8") {
			foundGroup8 = true
			break
		}
	}
	if !foundGroup8 {
		t.Fatalf("expected anchor jump to mount and reveal Group 8 heading (scrollY=%.1f/%.1f)", fp.mdView.mdScroll.Y, fp.mdView.mdScroll.MaxY)
	}

	for range 25 {
		tt.Scroll(cx, cy, 0, -400)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if fp.mdView.mdScroll.Y > 5 {
		t.Fatalf("expected scrolling back to top to reach Y~0, got %.1f", fp.mdView.mdScroll.Y)
	}
}

func BenchmarkDesktopFilePreviewMarkdownScrollGlass(b *testing.B) {
	ex, _ := newTestController()
	dir := b.TempDir()
	mdPath := filepath.Join(dir, "bench_spec.md")
	if err := os.WriteFile(mdPath, []byte(buildLargeMarkdownFixture()), 0o644); err != nil {
		b.Fatal(err)
	}
	tt := testpreview.NewTester(b, func(c *ui.Context) {
		ex.RenderFilePreviewBlock(c, RenderPreviewOpts{
			Theme:       c.Theme(),
			Palette:     kit.Colors(false),
			BlockID:     "fp-1",
			FadeContent: true,
			PaneW:       900,
		})
	}, 1100, 820)
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: mdPath})
	fp := ex.previews["fp-1"]
	fp.applyLoadResult(ex, loadFilePreviewData(mdPath, 0))
	fp.projectRoot = dir
	tt.Frame()
	maxY := fp.mdView.mdScroll.MaxY
	if maxY < 400 {
		b.Fatalf("expected scrollable markdown preview, got maxY=%.1f", maxY)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		fp.mdView.mdScroll.Y = float32((i*73)%int(maxY-40)) + 20
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func TestReopeningTheShownFileKeepsTheReadingPlace(t *testing.T) {
	code := strings.Repeat("// a line of source\n", 400)
	for _, tc := range []struct{ name, body string }{
		{"long.go", code},
		{"long.md", buildLargeMarkdownFixture()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ex, _ := newTestController()
			dir := t.TempDir()
			path := filepath.Join(dir, tc.name)
			if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			tt := testpreview.NewTester(t, func(c *ui.Context) {
				ex.RenderFilePreviewBlock(c, RenderPreviewOpts{
					Theme: c.Theme(), Palette: kit.Colors(false),
					BlockID: "fp-1", PaneW: 900,
				})
			}, 1100, 820)
			target := kit.FilePreviewTarget{Path: path}
			ex.OpenFilePreviewFromBlock("chat-1", dir, target)
			fp := ex.previews["fp-1"]
			frames := func() {
				for range 10 {
					tt.Advance(40 * time.Millisecond)
					tt.Frame()
				}
			}
			place := func() float64 {
				if fp.kind == fileKindMarkdown {
					return float64(fp.mdView.mdScroll.Y)
				}
				return fp.edState.ScrollY()
			}
			frames()
			for range 18 {
				tt.Scroll(550, 410, 0, 120)
				tt.Advance(16 * time.Millisecond)
				tt.Frame()
			}
			frames()
			before := place()
			if before < 400 {
				t.Fatalf("did not scroll: %.1f", before)
			}

			ex.OpenPreviewTarget("fp-1", target, dir)
			frames()
			if got := place(); got != before {
				t.Fatalf("reopening moved the view from %.1f to %.1f", before, got)
			}

			// The file changed on disk since: it is read again, in place.
			if err := os.WriteFile(path, []byte(tc.body+"\nnewly appended line\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			ex.OpenPreviewTarget("fp-1", target, dir)
			frames()
			if !strings.Contains(fp.textContent, "newly appended line") {
				t.Fatal("the changed file was not read again")
			}
			if got := place(); got < before-40 || got > before+40 {
				t.Fatalf("re-reading moved the view from %.1f to %.1f", before, got)
			}

			// Asking for a line still goes there.
			ex.OpenPreviewTarget("fp-1", kit.FilePreviewTarget{Path: path, Line: 1}, dir)
			frames()
			if fp.kind == fileKindCode && place() != 0 {
				t.Fatalf("going to line 1 left the view at %.1f", place())
			}
		})
	}
}

func TestMarkdownCommentsStayHidden(t *testing.T) {
	src := "<!-- generated -->\n\n# Title\n\n<!-- one\n\ntwo --> <!-- three -->\n\nText with a [link](a.md).\n\n```html\n<!-- code -->\n```\n\n<div>kept</div>\n"
	got := withoutMarkdownComments(src)
	for _, hidden := range []string{"generated", "two", "three"} {
		if strings.Contains(got, hidden) {
			t.Errorf("%q still shows in %q", hidden, got)
		}
	}
	for _, kept := range []string{"# Title", "[link](a.md)", "<!-- code -->", "<div>kept</div>"} {
		if !strings.Contains(got, kept) {
			t.Errorf("%q is gone from %q", kept, got)
		}
	}
}
