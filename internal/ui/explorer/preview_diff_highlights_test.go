package explorer

import (
	"fmt"
	"strings"
	"testing"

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
		if len(spans) < 2 || spans[1].Color != v.highlights.theme.TokenColor(tc.kind) {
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
	palette.Success = ui.RGB(1, 2, 3)
	h.prepare(path, rows, theme, palette, kit.PreviewTones{})
	if got := h.spans(rows, last-1)[0].Color; got != palette.Success {
		t.Fatalf("cached add prefix used the old palette: %v", got)
	}
}

func TestFilePreviewWrappedDiffMarkdownLayoutKeepsEmphasis(t *testing.T) {
	const path = "README.md"
	fp := newFilePreviewPane()
	fp.applyTargetDiff(kit.FilePreviewTarget{Path: path, Diff: "+**strong** and *emphasis*", PreferDiff: true}, true)
	h, rows := &fp.diffView.highlights, fp.diffView.diffRows
	h.prepare(path, rows, &ui.Theme{Dark: true}, kit.Colors(true), kit.PreviewTones{})
	layout := h.wrappedSpans(rows, 0, false)
	if len(h.entries) != 0 {
		t.Fatal("offscreen Markdown populated the highlight cache")
	}
	colored := h.wrappedSpans(rows, 0, true)
	if len(layout) != len(colored) || len(layout) <= 2 {
		t.Fatal("layout omitted Markdown typography")
	}
	for i, span := range colored {
		if styled := layout[i]; styled.Text != span.Text || styled.Weight != span.Weight || styled.Italic != span.Italic || styled.Color != (ui.Color{}) {
			t.Fatalf("coloring span %d changed the layout", i)
		}
	}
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
	v.highlights.wrappedSpans(v.diffRows, 2, false)
	v.diffScroll.Y = 12
	target.DiffAdditions = 20
	fp.applyTargetDiff(target, false)
	if v.diffAdditions != 20 || &v.diffRows[1] != firstRow || &v.highlights.spans(v.diffRows, 1)[0] != firstSpan {
		t.Fatal("updating diff metadata replaced the current rows")
	}
	target.DiffAdditions = 0
	fp.applyTargetDiff(target, false)
	if v.diffAdditions != 2 || v.diffScroll.Y != 12 {
		t.Fatal("reapplying the same diff did not restore parsed counts and keep scroll")
	}
	fp.applyTargetDiff(kit.FilePreviewTarget{Path: path, Diff: "+replacement := 3", PreferDiff: true}, false)
	if v.highlights.entries != nil || v.highlights.hunks != nil || v.highlights.wrapSpans != nil || v.diffRaw != "+replacement := 3" || v.diffScroll.Y != 12 {
		t.Fatal("replacing a live diff should release its syntax and preserve scroll")
	}
	v.highlights.prepare(path, v.diffRows, &ui.Theme{Dark: true}, kit.Colors(true), kit.PreviewTones{})
	v.highlights.spans(v.diffRows, 0)
	fp.applyTargetDiff(kit.FilePreviewTarget{Path: "after.go"}, true)
	if v.diffRaw != "" || v.diffCopyText != "" || v.diffRows != nil || v.gutter != nil ||
		v.highlights.entries != nil || v.highlights.hunks != nil || v.highlights.wrapSpans != nil || v.highlights.wrapStyles != nil {
		t.Fatal("the reused pane still owns data from the preceding diff")
	}
}

func TestFilePreviewWrappedDiffSelectionAcrossOffscreenRows(t *testing.T) {
	ex, host := newTestController()
	tx := host.Msg()
	fp := newFilePreviewPane()
	fp.path = "selection.go"
	diff := "@@ -0,0 +1,700 @@\n+var first_value = 3\n" +
		strings.Repeat("+var n = \"some long text with spaces to wrap, punctuation, emoji 🙂 and 中文\"\n", 695) +
		"+var last_value = 5"
	fp.applyTargetDiff(kit.FilePreviewTarget{Path: fp.path, Diff: diff, PreferDiff: true}, true)
	tt := ui.NewTester(func(c *ui.Context) {
		w, _ := c.Size()
		ui.Column(c).Fill().Children(func() {
			ex.renderFilePreviewDiffView(c, filePreviewViewArgs{
				t: c.Theme(), p: kit.Colors(c.Theme().Dark), tx: tx, blockID: "sample", fp: fp, paneW: w,
			}, c.Services())
		})
	}, 420, 500)
	tt.Frame()
	lastRow := len(fp.diffView.diffRows) - 1
	lastRowHighlighted := func() bool {
		entries := fp.diffView.highlights.entries
		return len(entries) > 0 && entries[lastRow%len(entries)].row == lastRow
	}
	if lastRowHighlighted() {
		t.Fatal("an offscreen wrapped row was highlighted on open")
	}
	if first, last := fp.diffView.gutter[1].new, fp.diffView.gutter[lastRow].new; first != "1" || last != "" {
		t.Fatalf("gutter labels on open: first = %q, offscreen last = %q", first, last)
	}
	first, ok := tt.Find("+var first_value = 3")
	if !ok {
		t.Fatal("first row is not visible")
	}
	tt.ClickAt(first.X+first.W/3, first.Y+first.H/2)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(ui.Cmd, ui.KeyC)
	clipboard := tt.Clipboard()
	if !strings.Contains(clipboard, "+var last_value = 5") || !strings.Contains(clipboard, "+var first_value = 3") {
		t.Fatalf("select all omitted diff rows, copied %d bytes", len(clipboard))
	}
	initialMaxY := fp.diffView.diffScroll.MaxY
	fp.diffView.diffScroll.Y = initialMaxY
	tt.Frame()
	if fp.diffView.diffScroll.MaxY != initialMaxY {
		t.Fatal("switching a row from its offscreen layout to highlighted spans changed scroll extent")
	}
	if _, ok := tt.Find("+var last_value = 5"); !ok || !lastRowHighlighted() {
		t.Fatal("scrolling to the end did not show the highlighted final row")
	}
	if got := fp.diffView.gutter[lastRow].new; got != fmt.Sprint(fp.diffView.diffRows[lastRow].NewLine) {
		t.Fatalf("scrolling did not render the final gutter label: %q", got)
	}
	tt.Key(ui.Cmd, ui.KeyC)
	if tt.Clipboard() != clipboard {
		t.Fatal("scrolling the wrapped diff changed the selection")
	}
	tt.SetSize(750, 500)
	tt.Frame()
	if fp.diffView.diffScroll.MaxY >= initialMaxY || fp.diffView.diffScroll.MaxX > 1 {
		t.Fatal("the wider pane did not reflow wrapped rows")
	}
	if got := fp.diffView.gutter[lastRow/2].new; got != "" {
		t.Fatalf("resizing materialized an offscreen gutter: %q", got)
	}
	tt.Key(ui.Cmd, ui.KeyC)
	if tt.Clipboard() != clipboard {
		t.Fatal("resizing the wrapped diff changed the selection")
	}
}
