package explorer

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"kong/internal/ui/kit"
)

// writes puts a file with text into a folder of the test's own.
func writes(t testing.TB, name, text string) (path string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPanesComeAndGo(t *testing.T) {
	ex, h := newTestController()
	sample := writes(t, "main.go", "package main\nfunc main() {}\n")
	dir := filepath.Dir(sample)

	ex.OpenExplorerInWorkspace("chat-1", dir)
	if got := ex.ExplorerRoot("exp-1"); got != dir {
		t.Fatalf("ExplorerRoot = %q, want %q", got, dir)
	}
	if h.navRecords == 0 {
		t.Fatal("opening the Files tab is not a step to go back over")
	}

	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: sample, Line: 2})
	snap, ok := ex.PreviewSnapshot("fp-1")
	if !ok || snap.Path != sample || snap.TargetLine != 2 || snap.KindName != "code" {
		t.Fatalf("the file's tab shows %+v, %v", snap, ok)
	}

	ex.DetachPreviewMedia("fp-1")
	ex.DestroyFilePreviewPane("fp-1")
	if _, ok := ex.PreviewSnapshot("fp-1"); ok {
		t.Fatal("a closed file is still kept")
	}
	ex.DestroyExplorerPane("exp-1")
	if ex.explorers["exp-1"] != nil {
		t.Fatal("a closed Files tab is still kept")
	}
}

// A picture written anew shows, also when its size and time are as before.
func TestAPictureWrittenAnewShows(t *testing.T) {
	ex, _ := newTestController()
	red := `<svg xmlns="http://www.w3.org/2000/svg" width="8" height="8"><rect width="8" height="8" fill="#ff0000"/></svg>`
	path := writes(t, "icon.svg", red)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	fp, target, dir := newFilePreviewPane(), kit.FilePreviewTarget{Path: path}, filepath.Dir(path)
	fp.openTarget(ex, target, dir)
	first := fp.mediaView.imgSrc
	if fp.kind != fileKindImage || first == nil {
		t.Fatalf("no picture came: kind %v", fp.kind)
	}
	fp.openTarget(ex, target, dir)
	if fp.mediaView.imgSrc != first {
		t.Fatal("an unchanged picture was shown anew")
	}
	if err := os.WriteFile(path, []byte(strings.Replace(red, "#ff0000", "#0000ff", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	fp.openTarget(ex, target, dir)
	if fp.mediaView.imgSrc == first {
		t.Fatal("the picture before still shows")
	}
}

func TestPreviewTakesTheFontsOfTheSettings(t *testing.T) {
	ex, h := newTestController()
	path := writes(t, "sample.go", "package demo\nfunc main() {}\n")
	open := func() *filePreviewPane {
		ex.OpenFilePreviewFromBlock("chat-1", filepath.Dir(path), kit.FilePreviewTarget{Path: path})
		h.tab(t, "fp-1", 600, 500)
		return ex.previews["fp-1"]
	}
	if st := &open().edState; st.Font != (editor.Font{}) || st.LineHeight != 0 {
		t.Fatalf("without a choice the editor's own font should show: %+v, line height %v", st.Font, st.LineHeight)
	}

	h.uiFont, h.monoFont = "Hiragino Sans GB", "Menlo, ui-monospace"
	h.contentSize, h.contentDelta, h.proseLH = 17, 4, 1.85
	fp := open()
	if st := &fp.edState; st.Font.Family != h.monoFont || st.Font.Size != 17 || math.Abs(float64(st.LineHeight-1.83)) > 0.02 {
		t.Fatalf("the source shows in %+v, line height %v", st.Font, st.LineHeight)
	}
	h.part(t, fp, 400, 300, func(d *preview) {
		th := d.markdownOptions(mdSetting{}).Theme
		if th.Font != h.uiFont || th.CodeFont != h.monoFont || th.FontSize != 17 || th.LineHeight != h.proseLH {
			t.Errorf("a document shows in %q and %q, size %v, line height %v", th.Font, th.CodeFont, th.FontSize, th.LineHeight)
		}
	})
}

func TestAFileOpensAtItsLine(t *testing.T) {
	ex, h := newTestController()
	var text strings.Builder
	for i := 1; i <= 1200; i++ {
		fmt.Fprintf(&text, "// line %04d\n", i)
	}
	path := writes(t, "service.go", text.String())
	ex.OpenFilePreviewFromBlock("chat-1", filepath.Dir(path), kit.FilePreviewTarget{Path: path, Line: 1090})
	h.tab(t, "fp-1", 600, 500).settle()
	st, line := &ex.previews["fp-1"].edState, 1089
	if at := st.CursorPos(); at.Line != line {
		t.Fatalf("the caret is on line %d, want %d", at.Line, line)
	}
	if top, high := st.ScrollY(), st.ViewportHeight(); high <= 0 || st.LineTop(line) < top || st.LineTop(line) > top+high {
		t.Fatalf("line %d at %.0f is not in view: %.0f to %.0f", line, st.LineTop(line), top, top+high)
	}
	if marks := st.LineBackgrounds; len(marks) != 1 || marks[0].First != line {
		t.Fatalf("the line is not marked: %+v", marks)
	}
	if marks := st.GutterMarks; len(marks) != 1 || marks[0].Line != line {
		t.Fatalf("the line's number is not marked: %+v", marks)
	}
}

// Another file comes in softly, unless nothing is to move.
func TestAnotherFileComesInSoftly(t *testing.T) {
	path, other := writes(t, "main.go", "package main\n"), writes(t, "other.go", "package other\n")
	for name, moves := range map[string]bool{"moving": true, "still": false} {
		t.Run(name, func(t *testing.T) {
			ex, h := newTestController()
			ex.OpenFilePreviewFromBlock("chat-1", filepath.Dir(path), kit.FilePreviewTarget{Path: path})
			at := h.tabIn(t, "fp-1", 600, 500, moves)
			at.Advance(time.Second)
			at.Frame()
			rest := at.Image()
			at.set(func() { ex.OpenPreviewTarget("fp-1", kit.FilePreviewTarget{Path: other}, filepath.Dir(other)) })
			coming := at.Image()
			at.Advance(180 * time.Millisecond)
			at.Frame()
			there := at.Image()
			if same(coming, rest) {
				t.Fatal("the other file does not show")
			}
			if softly := !same(coming, there); softly != moves {
				t.Fatalf("it came in softly: %v, want %v", softly, moves)
			}
		})
	}
}
