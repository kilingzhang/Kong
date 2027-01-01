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

	"kong/internal/ui/kit"
	"kong/locales"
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

func writeFiles(t testing.TB, n int, name string) string {
	t.Helper()
	dir := t.TempDir()
	for i := range n {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf(name, i)), []byte("package demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// openChange opens the tab of a file with a long change.
func openChange(t testing.TB, w, h float32) (*window, *filePreviewPane) {
	t.Helper()
	ex, host := newTestController()
	dir := writeFiles(t, 1, "change%d.go")
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: filepath.Join(dir, "change0.go"), Diff: buildLargePerfDiff(20), PreferDiff: true})
	fp := ex.previews["fp-1"]
	fp.softWrap = false
	tt := host.tab(t, "fp-1", w, h)
	if high := fp.diffView.diffScroll.MaxY(); high < 200 {
		t.Fatalf("the change scrolls by %.0f only", high)
	}
	return tt, fp
}

func scrollChange(b *testing.B, w, h float32) {
	tt, fp := openChange(b, w, h)
	scroll := fp.diffView.diffScroll
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		tt.c.Do(func() { scroll.ScrollTo(0, float32((i*53)%int(scroll.MaxY()-40))+20) })
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func BenchmarkChangeScrolls(b *testing.B)        { scrollChange(b, 900, 700) }
func BenchmarkChangeScrollsOnPhone(b *testing.B) { scrollChange(b, 390, 844) }

func openLongTree(t testing.TB, files int) (*window, *explorerPane) {
	t.Helper()
	ex, h := newTestController()
	h.hasBackend = true
	ex.OpenExplorerInWorkspace("chat-1", writeFiles(t, files, "file_%03d.go"))
	tt := h.tab(t, "exp-1", 360, 700)
	ep := ex.explorers["exp-1"]
	if len(ep.cachedRows) != files {
		t.Fatalf("the tree has %d rows of %d", len(ep.cachedRows), files)
	}
	return tt, ep
}

func BenchmarkTreeScrolls(b *testing.B) {
	tt, ep := openLongTree(b, 200)
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		tt.c.Do(func() { ep.scroll.ScrollTo(0, float32((i*7)%180)*explorerRowHeight) })
		tt.Advance(8 * time.Millisecond)
		tt.Frame()
	}
}

func TestTreeKeepsItsRowsWhileItScrolls(t *testing.T) {
	tt, ep := openLongTree(t, 60)
	first := &ep.cachedRows[0]
	tt.c.Do(func() { ep.scroll.ScrollTo(0, 30*explorerRowHeight) })
	tt.Frame()
	tt.wants("file_040.go")
	tt.lacks("file_000.go")
	if &ep.cachedRows[0] != first {
		t.Fatal("the rows were made anew")
	}
}

func TestChangeIsColoredWhereItShows(t *testing.T) {
	tt, fp := openChange(t, 390, 844)
	entries := fp.diffView.highlights.entries
	if len(entries) == 0 || len(entries[1].spans) == 0 {
		t.Fatal("the first line of code has no colors")
	}
	if entries[100].spans != nil {
		t.Fatal("a line out of view has colors")
	}
	first := &entries[1].spans[0]
	scroll := fp.diffView.diffScroll
	tt.c.Do(func() { scroll.ScrollTo(0, 100) })
	tt.Frame()
	if got := fp.diffView.highlights.entries[1].spans; len(got) == 0 || &got[0] != first {
		t.Fatal("a line was colored again as it scrolled a little")
	}
	tt.c.Do(func() { scroll.ScrollTo(0, scroll.MaxY()/2) })
	tt.Frame()
	tt.Frame()
	for _, entry := range fp.diffView.highlights.entries {
		if entry.row > 200 && len(entry.spans) > 0 {
			return
		}
	}
	t.Fatal("the lines further down got no colors")
}

func TestChangeScrolls(t *testing.T) {
	ex, h := newTestController()
	dir := t.TempDir()
	var lines []string
	for i := 1; i <= 80; i++ {
		lines = append(lines, fmt.Sprintf("+func generatedHelper%02d(input string) string { return input + \"-extra-wide-line-to-verify-horizontal-unwrapped-overflow-%02d\" }", i, i))
	}
	diff := "@@ -0,0 +1,80 @@\n" + strings.Join(lines, "\n")
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{
		Path: filepath.Join(dir, "big_generated.go"), Diff: diff, DiffKind: "add", DiffAdditions: 80, PreferDiff: true,
	})
	tt := h.tab(t, "fp-1", 700, 600)
	fp, tx := ex.previews["fp-1"], locales.In("en")
	scroll := fp.diffView.diffScroll
	if !fp.isShowingDiff() || scroll.MaxY() <= 100 {
		t.Fatalf("the change does not scroll: %.1f", scroll.MaxY())
	}
	if !fp.softWrap || scroll.MaxX() > 1 {
		t.Fatalf("lines do not wrap at first: %v, %.1f", fp.softWrap, scroll.MaxX())
	}
	tt.click(tx.FilePreviewToggleWrap())
	if fp.softWrap || scroll.MaxX() <= 10 {
		t.Fatalf("long lines do not go on beside the pane: %v, %.1f", fp.softWrap, scroll.MaxX())
	}
	wheel := func(dx, dy float32) {
		tt.Wheel(ui.Point{X: 350, Y: 300}, dx, dy, false, 0)
		tt.settle()
	}
	if wheel(0, 220); scroll.Y() <= 20 {
		t.Fatalf("the wheel scrolled to %.1f", scroll.Y())
	}
	if wheel(0, -400); scroll.Y() > 1 {
		t.Fatalf("the wheel did not go back to the top, but to %.1f", scroll.Y())
	}
	if wheel(140, 0); scroll.X() <= 5 {
		t.Fatalf("the wheel did not go sideways, but to %.1f of %.1f", scroll.X(), scroll.MaxX())
	}
	tt.click(tx.AgentCopyDiff())
	if copied := tt.Clipboard(); copied != diff {
		t.Fatalf("%d of %d bytes were copied", len(copied), len(diff))
	}
	tt.click(tx.FilePreviewToggleWrap())
	if !fp.softWrap || scroll.MaxX() > 1 {
		t.Fatalf("wrapped lines still go on beside the pane: %v, %.1f", fp.softWrap, scroll.MaxX())
	}
}

// A long change draws the rows in view, with and without wrapped lines.
func TestALongChangeDrawsOnlyWhatIsInView(t *testing.T) {
	for _, wrap := range []bool{false, true} {
		ex, h := newTestController()
		dir := writeFiles(t, 1, "long%d.go")
		ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: filepath.Join(dir, "long0.go"), Diff: buildLargePerfDiff(100), PreferDiff: true})
		ex.previews["fp-1"].softWrap = wrap
		tt := h.tab(t, "fp-1", 900, 700)
		for frame := range 3 {
			if n := len(tt.Texts()); n < 20 || n > 800 {
				t.Errorf("wrap %v, frame %d: %d texts drawn for 3,000 rows", wrap, frame, n)
			}
			tt.Frame()
		}
	}
}
