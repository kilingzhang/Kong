package explorer

import (
	"fmt"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/ui/kit"
)

func TestFilePreviewDiffHighlightsFollowBothSidesOfHunk(t *testing.T) {
	const path = "sample.go"
	var diff strings.Builder
	fmt.Fprintln(&diff, "@@ -1,90 +1,90 @@")
	fmt.Fprintln(&diff, " /* shared comment starts")
	for range 70 {
		fmt.Fprintln(&diff, " unchanged comment")
	}
	fmt.Fprintln(&diff, "-deleted comment */")
	fmt.Fprintln(&diff, "+inserted comment")
	fmt.Fprintln(&diff, "-var oldValue = `raw")
	fmt.Fprintln(&diff, "+new comment */")
	fmt.Fprintln(&diff, "-old string continues`")
	fmt.Fprintln(&diff, "+var newValue = 1")
	fmt.Fprintln(&diff, "+/* unclosed")
	fmt.Fprintln(&diff, "@@ -200 +200 @@")
	fmt.Fprintln(&diff, "+var nextHunk = 2")

	fp := newFilePreviewPane()
	fp.applyTargetDiff(kit.FilePreviewTarget{Path: path, Diff: diff.String(), PreferDiff: true}, true)
	v := &fp.diffView
	p := kit.Colors(true)
	v.highlights.prepare(path, v.diffRows, &ui.Theme{Dark: true}, p, kit.PreviewTones{})
	for _, tc := range []struct {
		text string
		kind editor.TokenKind
	}{
		{"+var nextHunk", editor.TokenKeyword},
		{"-old string", editor.TokenString},
		{"+var newValue", editor.TokenKeyword},
		{"+inserted comment", editor.TokenComment},
		{"-deleted comment", editor.TokenComment},
		{" unchanged comment", editor.TokenComment},
	} {
		row := 0
		for row < len(v.diffRows) && !strings.HasPrefix(v.diffRows[row].Raw, tc.text) {
			row++
		}
		if row == len(v.diffRows) {
			t.Fatalf("the diff is missing row %q", tc.text)
		}
		spans := v.highlights.spans(v.diffRows, row)
		if len(spans) < 2 || spanColor(spans[1]) != v.highlights.theme.TokenColor(tc.kind) {
			t.Errorf("row %q lost the lexer's state, got %v", tc.text, spans)
		}
	}
}

func TestFilePreviewDiffHighlightCacheLimits(t *testing.T) {
	const path = "limits.go"
	largeLine := "+" + strings.Repeat("x + 1 + ", diffHighlightMaxSpans)
	fp := newFilePreviewPane()
	fp.applyTargetDiff(kit.FilePreviewTarget{
		Path: path, Diff: strings.Repeat("+var x = 1\n", diffHighlightCacheRows*2) + largeLine, PreferDiff: true,
	}, true)
	rows := fp.diffView.diffRows
	h := &fp.diffView.highlights
	theme := &ui.Theme{Dark: true}
	palette := kit.Colors(true)
	h.prepare(path, rows, theme, palette, kit.PreviewTones{})
	last := len(rows) - 1
	for row := range last {
		h.spans(rows, row)
	}
	if got := len(h.entries); got != diffHighlightCacheRows {
		t.Fatalf("cache retained %d rows", got)
	}
	if got := h.spans(rows, last); len(got) <= diffHighlightMaxSpans {
		t.Fatal("long visible row lost highlighting")
	}
	if h.entries[last%len(h.entries)].row == last {
		t.Fatal("cache retained an oversized syntax row")
	}
	palette.Success = s.RGB(1, 2, 3)
	h.prepare(path, rows, theme, palette, kit.PreviewTones{})
	if got := spanColor(h.spans(rows, last-1)[0]); got != palette.Success {
		t.Fatalf("cached add prefix used the old palette: %v", got)
	}
}

// spanColor is the color of a piece of text.
func spanColor(span ui.Span) s.Color {
	return s.Resolve(span.Style).TextColor()
}

func TestFilePreviewDiffReplacementReleasesHighlightStorage(t *testing.T) {
	const path = "before.go"
	fp := newFilePreviewPane()
	fp.path = path
	target := kit.FilePreviewTarget{Path: path, Diff: "@@ -0,0 +1,2 @@\n+old := 1\n+another := 2", PreferDiff: true}
	fp.applyTargetDiff(target, true)
	v := &fp.diffView
	v.highlights.prepare(path, v.diffRows, &ui.Theme{Dark: true}, kit.Colors(true), kit.PreviewTones{})
	firstRow := &v.diffRows[1]
	firstSpan := &v.highlights.spans(v.diffRows, 1)[0]
	scroll := v.diffScroll
	target.DiffAdditions = 20
	fp.applyTargetDiff(target, false)
	if v.diffAdditions != 20 || &v.diffRows[1] != firstRow || &v.highlights.spans(v.diffRows, 1)[0] != firstSpan {
		t.Fatal("updating diff metadata replaced the current rows")
	}
	target.DiffAdditions = 0
	fp.applyTargetDiff(target, false)
	if v.diffAdditions != 2 || v.diffScroll != scroll {
		t.Fatal("reapplying the same diff did not restore parsed counts and keep scroll")
	}
	fp.applyTargetDiff(kit.FilePreviewTarget{Path: path, Diff: "+replacement := 3", PreferDiff: true}, false)
	if v.highlights.entries != nil || v.highlights.hunks != nil || v.diffRaw != "+replacement := 3" || v.diffScroll != scroll {
		t.Fatal("replacing a live diff should release its syntax and preserve scroll")
	}
	v.highlights.prepare(path, v.diffRows, &ui.Theme{Dark: true}, kit.Colors(true), kit.PreviewTones{})
	v.highlights.spans(v.diffRows, 0)
	fp.applyTargetDiff(kit.FilePreviewTarget{Path: "after.go"}, true)
	if v.diffRaw != "" || v.diffCopyText != "" || v.diffRows != nil ||
		v.highlights.entries != nil || v.highlights.hunks != nil {
		t.Fatal("the reused pane still owns data from the preceding diff")
	}
}

func TestChangeIsSelectedBeyondWhatShows(t *testing.T) {
	_, h := newTestController()
	fp := newFilePreviewPane()
	fp.path = "selection.go"
	diff := "@@ -0,0 +1,700 @@\n+var first_value = 3\n" +
		strings.Repeat("+var n = \"some long text with spaces to wrap, punctuation, emoji 🙂 and 中文\"\n", 695) +
		"+var last_value = 5"
	fp.applyTargetDiff(kit.FilePreviewTarget{Path: fp.path, Diff: diff, PreferDiff: true}, true)
	tt := h.part(t, fp, 420, 500, (*preview).diff)
	lastRow, scroll := len(fp.diffView.diffRows)-1, fp.diffView.diffScroll
	lastRowColored := func() bool {
		entries := fp.diffView.highlights.entries
		return len(entries) > 0 && entries[lastRow%len(entries)].row == lastRow
	}
	if lastRowColored() {
		t.Fatal("a row out of view was colored as the change opened")
	}
	first, ok := tt.Find("+var first_value = 3")
	if !ok {
		t.Fatal("the first row is not in view")
	}
	tt.ClickAt(ui.Point{X: first.X + first.W/3, Y: first.Y + first.H/2})
	tt.Key(ui.Cmd, ui.KeyA)
	copied := func() string {
		tt.SetClipboard("")
		tt.Key(ui.Cmd, ui.KeyC)
		return tt.Clipboard()
	}
	all := copied()
	if !strings.Contains(all, "+var last_value = 5") || !strings.Contains(all, "+var first_value = 3") {
		t.Fatalf("selecting all leaves rows out: %d bytes", len(all))
	}
	tt.c.Do(func() { scroll.ScrollTo(0, scroll.MaxY()) })
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("+var last_value = 5"); !ok || !lastRowColored() {
		t.Fatal("the last row is not there at the end")
	}
	if copied() != all {
		t.Fatal("scrolling changed what is selected")
	}
}
