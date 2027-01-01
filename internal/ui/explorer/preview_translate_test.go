package explorer

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/translate"
	"kong/internal/ui/kit"
)

// docReader is a pane showing a Markdown file, whose translations the test
// gives.
type docReader struct {
	t    *testing.T
	ex   *Controller
	h    *fakeHost
	tt   *window
	fp   *filePreviewPane
	path string
}

func openDoc(t *testing.T, doc string, height float32) *docReader {
	t.Helper()
	ex, h := newTestController()
	h.translationOn = true
	r := &docReader{t: t, ex: ex, h: h, path: filepath.Join(t.TempDir(), "guide.md")}
	h.blocks["fp-1"] = BlockRef{ID: "fp-1", Kind: kit.BlockKindFilePreview, ServerID: kit.LocalServerID}
	r.tt = h.tab(t, "fp-1", 700, height)
	r.show(r.path, doc)
	return r
}

func (r *docReader) show(path, doc string) {
	r.t.Helper()
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		r.t.Fatal(err)
	}
	r.tt.set(func() {
		if r.fp == nil || r.fp.path != path {
			r.ex.OpenFilePreviewFromBlock("chat-1", filepath.Dir(path), kit.FilePreviewTarget{Path: path})
		}
		r.fp = r.ex.previews["fp-1"]
		r.fp.refresh(r.ex)
	})
	r.frames(6)
}

func (r *docReader) frames(n int) {
	for range n {
		r.tt.Advance(20 * time.Millisecond)
		r.tt.Frame()
	}
}

func (r *docReader) click(label string) {
	r.t.Helper()
	if err := r.tt.Click(label); err != nil {
		r.t.Fatal(err)
	}
	r.frames(6)
}

// takeAsked returns the pieces asked for since the last call and answers them
// with "译" before each, or not at all when answer is false.
func (r *docReader) takeAsked(answer bool) []string {
	r.t.Helper()
	var asked []string
	for len(r.h.translations) > 0 {
		req := r.h.translations[0]
		r.h.translations = r.h.translations[1:]
		asked = append(asked, req.req.Pieces...)
		if answer {
			out := make([]string, len(req.req.Pieces))
			for i, piece := range req.req.Pieces {
				out[i] = "译 " + piece
			}
			r.tt.set(func() { req.done(out, "") })
			r.frames(3)
		}
	}
	return asked
}

func (r *docReader) shows(text string) bool {
	return slices.ContainsFunc(r.tt.Texts(), func(s string) bool { return strings.Contains(s, text) })
}

// top is where the paragraph that starts with text is on screen.
func (r *docReader) top(text string) float32 {
	r.t.Helper()
	b, ok := r.tt.Find(text)
	if !ok {
		r.t.Fatalf("%q is not on screen", text)
	}
	return b.Y
}

func TestDocTranslationReadsBothOrTheTranslationAlone(t *testing.T) {
	r := openDoc(t, "# Guide\n\nRead **this** first.\n\n- One item\n\n| Part | Time |\n|---|---|\n| Setup | 72 ms |\n\n`code only`\n\n![chart](a.png)\n\nSee [the docs][d].\n\n[d]: https://example.com\n", 900)
	r.click("Translate")
	asked := r.takeAsked(true)
	want := []string{"Guide", "Read **this** first.", "One item", "Part", "Time", "Setup", "See [the docs][d]."}
	if !slices.Equal(asked, want) {
		t.Fatalf("asked for %q, want %q", asked, want)
	}
	r.frames(3)
	for _, text := range []string{"Guide", "译 Guide", "译 One item", "译 See"} {
		if !r.shows(text) {
			t.Errorf("both languages: %q is missing from %q", text, r.tt.Texts())
		}
	}
	r.click("Translation Only")
	for _, text := range r.tt.Texts() {
		if text == "Guide" || strings.HasPrefix(text, "One item") {
			t.Errorf("the original %q still shows", text)
		}
	}
	if !r.shows("译 Guide") || !r.shows("译 Setup") {
		t.Errorf("the translation alone is missing text: %q", r.tt.Texts())
	}
	r.click("Show Original")
	if r.shows("译") || !r.shows("One item") {
		t.Errorf("the original did not come back: %q", r.tt.Texts())
	}
	// It was all translated before, and the last way of reading is kept.
	r.click("Translate")
	if got := r.takeAsked(false); len(got) != 0 || r.shows("One item ") || !r.shows("译 One item") {
		t.Errorf("reading it again asked for %q", got)
	}
}

func TestDocTranslationIsOfferedOnlyWhereItHelps(t *testing.T) {
	r := openDoc(t, "Some English text.\n", 600)
	offered := func() bool { return r.ex.translationOffered(r.fp) }
	if !offered() {
		t.Fatal("an English document offers no translation")
	}
	r.h.translationOn = false
	if offered() {
		t.Error("offered with the plugin off")
	}
	r.h.translationOn = true
	r.tt.set(func() { r.fp.setPreviewMode(false) })
	if offered() {
		t.Error("offered on the source")
	}
	r.tt.set(func() { r.fp.setPreviewMode(true) })
	r.show(r.path, "```go\nfunc main() {}\n```\n")
	if offered() {
		t.Error("offered for a file of code alone")
	}
	r.show(r.path, "这是一份中文说明。\n")
	r.click("Translate")
	if len(r.h.translations) != 1 || !r.h.translations[0].req.ToEnglish {
		t.Errorf("a Chinese document is not read in English: %+v", r.h.translations)
	}
}

func longDoc(sections int) string {
	var b strings.Builder
	b.WriteString("# Long guide\n\n")
	for i := 1; i <= sections; i++ {
		fmt.Fprintf(&b, "## Section %d\n\nParagraph %d explains one thing at some length, so that it takes more than a single line of the document when it is shown.\n\n- Point %d of the list\n\n", i, i, i)
	}
	return b.String()
}

func TestDocTranslationFollowsTheReader(t *testing.T) {
	for _, sections := range []int{15, 60} {
		t.Run(fmt.Sprintf("%d sections", sections), func(t *testing.T) {
			r := openDoc(t, longDoc(sections), 600)
			if got := len(r.fp.mdView.doc.parts) > 1; got != (sections == 60) {
				t.Fatalf("the document is in parts: %v", got)
			}
			r.click("Translate")
			if n := len(r.h.translations); n == 0 || n > docRequestsAtOnce {
				t.Fatalf("%d requests at once", n)
			}
			if first := r.h.translations[0].req; first.Pieces[0] != "Long guide" || !strings.Contains(first.Outline, "## Section 2") {
				t.Errorf("the first request is %+v", first)
			}
			asked := r.takeAsked(true)
			last := fmt.Sprintf("Point %d of the list", sections)
			if slices.Contains(asked, last) {
				t.Errorf("asked for the end of the document before the reader is near it")
			}
			for range 200 {
				r.tt.Scroll(ui.Point{X: 350, Y: 400}, 0, 400)
				r.frames(2)
				asked = append(asked, r.takeAsked(true)...)
			}
			if !slices.Contains(asked, last) {
				t.Errorf("never asked for the end of the document")
			}
			slices.Sort(asked)
			if len(slices.Compact(slices.Clone(asked))) != len(asked) {
				t.Errorf("asked twice for the same piece")
			}
		})
	}
}

// scrollTo puts the reader at a share of the document and leaves them there.
func (r *docReader) scrollTo(share float32) {
	scroll := r.fp.mdView.mdScroll
	// A long document is measured as it is drawn.
	for range 4 {
		scroll.ScrollTo(0, share*scroll.MaxY())
		r.frames(1)
	}
	r.frames(15)
}

// inView are the texts that a reader sees.
func (r *docReader) inView() map[string]bool {
	seen := map[string]bool{}
	for _, at := range r.tt.AccessAll() {
		if at.Bounds.H > 0 && at.Bounds.W > 0 {
			seen[at.Name] = true
		}
	}
	return seen
}

func TestDocTranslationAsksForLittleAtATime(t *testing.T) {
	for _, sections := range []int{15, 60} {
		t.Run(fmt.Sprintf("%d sections", sections), func(t *testing.T) {
			r := openDoc(t, longDoc(sections), 600)
			r.click("Translate")
			r.frames(50)
			if n := len(r.h.translations); n == 0 || n > docRequestsAtOnce {
				t.Fatalf("%d requests at once", n)
			}
			// All of what is in view comes before anything after it.
			first, seen := r.h.translations[0].req.Pieces, r.inView()
			if !seen["Section 1"] || seen["Section 15"] {
				t.Fatalf("the reader sees %v", seen)
			}
			for i := 1; i <= sections; i++ {
				if seen[fmt.Sprintf("Section %d", i)] && !slices.Contains(first, fmt.Sprintf("Section %d", i)) {
					t.Errorf("section %d is in view but not in the first request %q", i, first)
				}
			}
			asked := 0
			for len(r.h.translations) > 0 {
				asked += len(r.takeAsked(true))
				if len(r.h.translations) > 1 {
					t.Errorf("%d requests at once for text the reader does not see", len(r.h.translations))
				}
				r.frames(50)
			}
			if asked > 30 {
				t.Errorf("asked for %d pieces for a reader who stays at the top", asked)
			}

			scroll := r.fp.mdView.mdScroll
			for range 40 {
				scroll.ScrollTo(0, scroll.Y()+scroll.MaxY()/40)
				r.frames(1)
			}
			if got := r.takeAsked(false); len(got) != 0 {
				t.Errorf("asked for %q while the reader passed by", got)
			}
			r.scrollTo(1)
			got := r.takeAsked(true)
			if last := fmt.Sprintf("Point %d of the list", sections); !slices.Contains(got, last) {
				t.Errorf("at the end asked for %q", got)
			}
			if passed := fmt.Sprintf("Section %d", sections*2/3); slices.Contains(got, passed) {
				t.Errorf("asked for %q, which the reader passed", passed)
			}
		})
	}
}

func TestDocTranslationTakesALongTableByItsRows(t *testing.T) {
	const rows = 200
	for name, more := range map[string]func(i int) string{
		"mixed rows":     func(i int) string { return strings.Repeat(" and says somewhat more about it", i*7%13) + " | Short |" },
		"long rows last": func(i int) string { return strings.Repeat(" and says somewhat more about it", i/100*12) + " | Short |" },
		"long columns": func(i int) string {
			return strings.Repeat(" and says more", i%9) + " | A note" + strings.Repeat(" that goes on for a while", i*5%11) + " |"
		},
	} {
		for _, only := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, translation only %v", name, only), func(t *testing.T) {
				var b strings.Builder
				b.WriteString("| Name | What it does | Notes |\n|---|---|---|\n")
				for i := range rows {
					fmt.Fprintf(&b, "| Entry %d. | Explains entry %d%s\n", i, i, more(i))
				}
				r := openDoc(t, b.String(), 700)
				r.click("Translate")
				if only {
					r.click("Translation Only")
				}
				if !r.inView()["Entry 1."] {
					t.Fatal("the table is not in view")
				}
				asked := 0
				for _, share := range []float32{0, 0.03, 0.06, 0.1, 0.5, 0.9, 0.3, 1} {
					r.scrollTo(share)
					for len(r.h.translations) > 0 {
						asked += len(r.takeAsked(true))
						r.frames(15)
					}
					seen := r.inView()
					for i := range rows {
						if seen[fmt.Sprintf("Entry %d.", i)] {
							t.Errorf("at %.2f: row %d is in view without a translation", share, i)
						}
					}
				}
				if asked > rows*3/2 {
					t.Errorf("asked for %d of %d cells", asked, 2*rows)
				}
			})
		}
	}
}

func TestDocTranslationTakesTheOutlineAsItShows(t *testing.T) {
	r := openDoc(t, longDoc(150), 700)
	r.click("Translate")
	r.click("Translation Only")
	r.takeAsked(true)
	r.frames(15)
	r.takeAsked(true)
	r.click("Outline")
	headings := func() (got []string) {
		for r.frames(15); len(r.h.translations) > 0; r.frames(15) {
			got = append(got, r.takeAsked(true)...)
		}
		return got
	}
	if got := headings(); !r.shows("译 Section 11") || len(got) > 20 {
		t.Errorf("the open outline asked for %q", got)
	}
	r.fp.outline.scroll.ScrollTo(0, r.fp.outline.scroll.MaxY())
	if got := headings(); !slices.Contains(got, "Section 150") || slices.Contains(got, "Section 80") {
		t.Errorf("at the end of the outline asked for %q", got)
	}
}

func TestDocTranslationKeepsTheReadersPlace(t *testing.T) {
	for _, sections := range []int{15, 60} {
		t.Run(fmt.Sprintf("%d sections", sections), func(t *testing.T) {
			r := openDoc(t, longDoc(sections), 600)
			scroll := r.fp.mdView.mdScroll
			scroll.ScrollTo(0, scroll.MaxY()/2)
			r.frames(4)
			// The first section heading below the top edge.
			text, before := "", float32(0)
			for i := 1; i <= sections && text == ""; i++ {
				if b, ok := r.tt.Find(fmt.Sprintf("Section %d", i)); ok && b.Y > 90 {
					text, before = fmt.Sprintf("Section %d", i), b.Y
				}
			}
			if text == "" {
				t.Fatal("no heading on screen")
			}
			start := before
			// The strip under the toolbar takes some room of its own.
			moved := func(step string, most float32) {
				t.Helper()
				if got := r.top(text) - before; got > most || got < -most {
					t.Errorf("%s moved the reader by %.0f", step, got)
				}
			}
			r.click("Translate")
			moved("turning it on", 120)
			before = r.top(text)
			r.takeAsked(true)
			r.frames(10)
			moved("translations coming in", 60)
			r.click("Show Original")
			r.frames(6)
			before = start
			moved("turning it on and off", 1)
		})
	}
}

func TestDocTranslationJumpsToAHeadingInALongDocument(t *testing.T) {
	r := openDoc(t, longDoc(60), 600)
	r.click("Translate")
	r.takeAsked(true)
	r.tt.set(func() { r.fp.goToHeading(mdOutlineItem{slug: "section-40"}) })
	r.frames(6)
	r.takeAsked(true)
	r.frames(10)
	if y := r.top("Section 40"); y < 60 || y > 130 {
		t.Errorf("the heading is at %.0f, want it at the top", y)
	}
}

func TestDocTranslationStopsOnAnErrorUntilRetried(t *testing.T) {
	r := openDoc(t, longDoc(15), 600)
	r.click("Translate")
	r.tt.set(func() {
		for _, req := range r.h.translations {
			req.done(nil, "no backend")
		}
		r.h.translations = nil
	})
	r.frames(5)
	if len(r.h.translations) != 0 || !r.shows("no backend") {
		t.Fatalf("after an error: %d more requests, screen %q", len(r.h.translations), r.tt.Texts())
	}
	r.click("Settings")
	if len(r.h.translationSettings) != 1 || r.h.translationSettings[0] != kit.LocalServerID {
		t.Errorf("Settings opened for %q", r.h.translationSettings)
	}
	r.click("Retry")
	req := r.h.translations[0]
	r.h.translations = nil
	out := make([]string, len(req.req.Pieces))
	for i, piece := range req.req.Pieces[1:] {
		out[i+1] = "译 " + piece
	}
	r.tt.set(func() {
		req.done(out, "")
		for r.fp.translation.asking > 0 {
			r.fp.translation.asking--
		}
	})
	r.frames(3)
	if !r.shows("1 part not translated") {
		t.Errorf("a missing piece is not mentioned: %q", r.tt.Texts())
	}
	r.takeAsked(true)
	r.click("Retry")
	if got := r.takeAsked(false); !slices.Contains(got, "Long guide") {
		t.Errorf("retrying asked for %q, want the missing piece", got)
	}
}

func TestDocTranslationAsksAgainOnlyForWhatChanged(t *testing.T) {
	r := openDoc(t, "First paragraph.\n\nSecond paragraph.\n", 600)
	r.click("Translate")
	r.takeAsked(true)
	r.show(r.path, "First paragraph.\n\nA new paragraph.\n\nSecond paragraph.\n")
	if got := r.takeAsked(true); !slices.Equal(got, []string{"A new paragraph."}) {
		t.Errorf("after an edit asked for %q", got)
	}
	r.click("Translate Again")
	if len(r.h.translations) == 0 || !r.h.translations[0].req.Force || len(r.h.translations[0].req.Pieces) != 3 {
		t.Fatalf("translating again asked for %+v", r.h.translations)
	}
	ctx := r.h.translations[0].ctx
	r.h.translations = nil
	r.show(filepath.Join(filepath.Dir(r.path), "other.md"), "Another file.\n")
	if ctx.Err() == nil {
		t.Error("the file left behind is still being translated")
	}
	if got := r.takeAsked(false); !slices.Equal(got, []string{"Another file."}) {
		t.Errorf("the next file asked for %q", got)
	}
	r.show(filepath.Join(filepath.Dir(r.path), "zh.md"), "这是中文说明。\n")
	if got := r.takeAsked(false); len(got) != 0 {
		t.Errorf("a Chinese file after an English one asked for %q", got)
	}
	r.show(filepath.Join(filepath.Dir(r.path), "third.md"), "A third file.\n")
	if got := r.takeAsked(false); !slices.Equal(got, []string{"A third file."}) {
		t.Errorf("back at an English file asked for %q", got)
	}
	last := r.fp.translation.ctx
	r.tt.set(func() { r.ex.DestroyFilePreviewPane("fp-1") })
	if last.Err() == nil {
		t.Error("the closed tab is still being translated")
	}
}

func TestDocPiecesStayOneBlock(t *testing.T) {
	for text, want := range map[string]string{
		"规则":       "规则",
		"1. 规则":    `1\. 规则`,
		"- 规则":     `\- 规则`,
		"# 规则":     `\# 规则`,
		"2026 年开始": "2026 年开始",
	} {
		if got := docParagraph(text); got != want {
			t.Errorf("docParagraph(%q) = %q, want %q", text, got, want)
		}
	}
	if got := docCellText(`a | b \| c`); got != `a \| b \| c` {
		t.Errorf("docCellText = %q", got)
	}
	var tr docTranslation
	tr.follow(&filePreviewPane{path: "a.md"}, "Text with a note[^why] and [a link][l].\n\n[l]: https://example.com\n\n[^why]: Because it matters.\n")
	if got := tr.finish("注[^why]和[链接][l]"); got != "注<sup>1</sup>和[链接][l]\n\n[l]: https://example.com" {
		t.Errorf("finish = %q", got)
	}
	if tr.target != translate.DocumentToChinese {
		t.Errorf("target = %v", tr.target)
	}
}
