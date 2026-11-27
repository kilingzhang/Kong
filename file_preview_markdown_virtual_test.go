//go:build !ios && !android

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/previewfmt"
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
	// Small document stays non-virtualized.
	var small mdVirtualDoc
	small.ensure("# Hello\n\nShort paragraph.\n")
	if small.virtualize {
		t.Fatalf("expected small document not to virtualize, got %d chunks", len(small.chunks))
	}

	// Document with footnotes stays non-virtualized so footnotes stay intact.
	var withFootnote mdVirtualDoc
	withFootnote.ensure(buildLargeMarkdownFixture() + "\nFootnote[^1].\n\n[^1]: Footnote body.\n")
	if withFootnote.virtualize {
		t.Fatalf("expected document with footnotes not to virtualize")
	}

	// Large spec document virtualizes into bounded chunks, splits large ordered
	// lists preserving numbering, preserves link reference definitions, and
	// marks plain chunks as hasMedia=false.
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
	a, proj, _, chatBlk, _ := seedDesktopFPSApp(t, 20, 4, 0)
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.FadeInactive = "Surface & Content"

	mdPath := filepath.Join(proj.RootPath, "large_spec.md")
	if err := os.WriteFile(mdPath, []byte(buildLargeMarkdownFixture()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj.RootPath, "ext_view_bridge.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatBlk.ID, proj.RootPath, filePreviewTarget{Path: mdPath})
	wl := a.ensureLayout()
	win := wl.activeWindow()
	fpID := win.FocusedBlockID
	fp := a.ensureFilePreviewPane(fpID)
	fp.applyLoadResult(a, loadFilePreviewData(mdPath, 0))
	fp.projectRoot = proj.RootPath
	// Focus chat pane so file preview renders with fadeContent=true scrim.
	win.FocusedBlockID = chatBlk.ID

	prefs := ui.Preferences{Pointer: ui.PointerFine, NoHover: false, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 1440, 900, ui.TesterOptions{Preferences: prefs, Dark: false})
	tt.SetScale(2)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	tt.SetVibrancy(true)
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
	// Verify bottom-most heading is NOT mounted while scrolled at top.
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "Group 8: Section Heading 8") {
			t.Fatalf("expected offscreen Group 8 heading not to be mounted at scrollY=0")
		}
	}

	bounds := wl.Blocks[fpID].lastBounds
	cx, cy := bounds.X+bounds.W*0.5, bounds.Y+bounds.H*0.5

	// 1. Mouse wheel scroll down & verify scrolling advances smoothly.
	// In MyGo ui.Tester.Scroll, positive dy scrolls content down (increases Y).
	for range 18 {
		tt.Scroll(cx, cy, 0, 120)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if fp.mdView.mdScroll.Y < 400 {
		t.Fatalf("expected mouse wheel scroll to advance mdScroll.Y, got %.1f", fp.mdView.mdScroll.Y)
	}
	midY := fp.mdView.mdScroll.Y

	// 2. Small-step trackpad-like scroll up and down.
	for range 12 {
		tt.Scroll(cx, cy, 0, -18)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if fp.mdView.mdScroll.Y >= midY {
		t.Fatalf("expected upward small-step scroll to decrease mdScroll.Y: before=%.1f after=%.1f", midY, fp.mdView.mdScroll.Y)
	}

	// 2b. Vertical scrollbar thumb drag down and back up.
	vpH := fp.mdView.mdVirtual.lastViewportH
	if vpH <= 0 {
		vpH = bounds.H - 110
	}
	vpTop := bounds.Y + bounds.H - vpH - 28
	if vpTop < bounds.Y+72 {
		vpTop = bounds.Y + 72
	}
	trackX := bounds.X + bounds.W - 5
	dragStartY := vpTop + 20 + (fp.mdView.mdScroll.Y/max(float32(1), fp.mdView.mdScroll.MaxY))*(vpH-60)
	beforeDragY := fp.mdView.mdScroll.Y
	dragEndY := min(vpTop+vpH-16, dragStartY+220)
	tt.Move(trackX, dragStartY)
	tt.Frame()
	tt.Press(trackX, dragStartY)
	tt.Frame()
	tt.Move(trackX, dragEndY)
	tt.Frame()
	tt.Release(trackX, dragEndY)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if fp.mdView.mdScroll.Y <= beforeDragY+40 {
		t.Fatalf("expected scrollbar thumb drag down to advance mdScroll.Y: before=%.1f after=%.1f (trackX=%.1f startY=%.1f endY=%.1f)", beforeDragY, fp.mdView.mdScroll.Y, trackX, dragStartY, dragEndY)
	}
	afterDownY := fp.mdView.mdScroll.Y
	tt.Move(trackX, dragEndY)
	tt.Frame()
	tt.Press(trackX, dragEndY)
	tt.Frame()
	tt.Move(trackX, vpTop+8)
	tt.Frame()
	tt.Release(trackX, vpTop+8)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if fp.mdView.mdScroll.Y >= afterDownY-40 {
		t.Fatalf("expected scrollbar thumb drag up to reduce mdScroll.Y: before=%.1f after=%.1f", afterDownY, fp.mdView.mdScroll.Y)
	}

	// 3. Programmatic / anchor jump to Group 8.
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

	// 4. Scroll back to top via wheel events (canceling any active ScrollTo glide)
	// and confirm Architecture Spec heading returns.
	for range 25 {
		tt.Scroll(cx, cy, 0, -400)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if fp.mdView.mdScroll.Y > 5 {
		t.Fatalf("expected scrolling back to top to reach Y~0, got %.1f", fp.mdView.mdScroll.Y)
	}
	foundArch := false
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "Architecture Spec") {
			foundArch = true
			break
		}
	}
	if !foundArch {
		t.Fatalf("expected scrolling back to top to mount Architecture Spec heading (scrollY=%.1f)", fp.mdView.mdScroll.Y)
	}
}

func BenchmarkDesktopFilePreviewMarkdownScrollGlass(b *testing.B) {
	a, proj, _, chatBlk, _ := seedDesktopFPSApp(b, 120, 20, 0)
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.FadeInactive = "Surface & Content"
	mdPath := filepath.Join(proj.RootPath, "bench_spec.md")
	if err := os.WriteFile(mdPath, []byte(buildLargeMarkdownFixture()), 0o644); err != nil {
		b.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatBlk.ID, proj.RootPath, filePreviewTarget{Path: mdPath})
	wl := a.ensureLayout()
	win := wl.activeWindow()
	fpID := win.FocusedBlockID
	fp := a.ensureFilePreviewPane(fpID)
	fp.applyLoadResult(a, loadFilePreviewData(mdPath, 0))
	fp.projectRoot = proj.RootPath
	win.FocusedBlockID = chatBlk.ID // unfocused fade scrim active

	tt := newDesktopFPSTester(a)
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
