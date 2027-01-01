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

	"kong/internal/ui/kit"
)

// longSpec is a document that shows in parts, with a bit of everything.
func longSpec() string {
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

func TestALongDocumentIsMadeOfParts(t *testing.T) {
	for name, src := range map[string]string{
		"a short one":        "# Hello\n\nShort paragraph.\n",
		"one with footnotes": longSpec() + "\nFootnote[^1].\n\n[^1]: Footnote body.\n",
	} {
		if parts := newMarkdownDoc(src).parts; len(parts) != 1 || !parts[0].whole {
			t.Errorf("%s has %d parts, want it whole", name, len(parts))
		}
	}

	long := newMarkdownDoc(longSpec())
	if len(long.parts) < 16 {
		t.Fatalf("a long document has %d parts", len(long.parts))
	}
	has := func(what string, ok func(part *mdPart) bool) {
		if !slices.ContainsFunc(long.parts, ok) {
			t.Errorf("no part has %s", what)
		}
	}
	has("the diagram for its own", func(part *mdPart) bool { return strings.HasPrefix(part.text, "```mermaid") })
	has("the address of the link in it", func(part *mdPart) bool {
		return strings.Contains(part.text, "[ref-link]") && strings.Contains(part.text, "[arch-ref]: https://example.com/spec")
	})
	has("the later items of a list, which go on counting", func(part *mdPart) bool { return strings.HasPrefix(part.text, "5. Ordered item") })
	if at := long.part("group-5-section-heading-5"); at < 0 || !strings.HasPrefix(long.parts[at].text, "## Group 5") {
		t.Errorf("a link to a heading leads to part %d", at)
	}
	if at := long.part("nowhere"); at >= 0 {
		t.Errorf("a link to no heading leads to part %d", at)
	}
}

func TestALongDocumentScrollsAndLeadsToHeadings(t *testing.T) {
	ex, h := newTestController()
	path := writes(t, "large_spec.md", longSpec())
	dir := filepath.Dir(path)
	if err := os.WriteFile(filepath.Join(dir, "ext_view_bridge.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: path})
	at := h.tab(t, "fp-1", 900, 820)
	fp := ex.previews["fp-1"]
	at.settle()
	scroll := fp.mdView.mdScroll
	if scroll.MaxY() < 600 {
		t.Fatalf("it scrolls by %.1f only", scroll.MaxY())
	}
	if len(fp.mdView.codeLinks) == 0 {
		t.Error("the names in code were not looked up")
	}
	at.lacks("Group 8: Section Heading 8")

	wheel := func(times int, by float32) {
		for range times {
			at.Scroll(ui.Point{X: 550, Y: 410}, 0, by)
			at.Advance(16 * time.Millisecond)
			at.Frame()
		}
	}
	wheel(18, 120)
	mid := scroll.Y()
	if mid < 400 {
		t.Fatalf("the wheel went to %.1f", mid)
	}
	wheel(12, -18)
	if scroll.Y() >= mid {
		t.Fatalf("small steps back went from %.1f to %.1f", mid, scroll.Y())
	}

	at.set(func() { fp.mdView.jumpTo("group-8-section-heading-8") })
	for range 30 {
		at.Advance(24 * time.Millisecond)
		at.Frame()
	}
	if place, ok := at.Find("Group 8: Section Heading 8"); !ok || place.Y < 0 || place.Y > 160 {
		t.Fatalf("the link did not lead to its heading: %v at %.1f of %.1f", place, scroll.Y(), scroll.MaxY())
	}
	wheel(30, -400)
	if scroll.Y() > 0 {
		t.Fatalf("back at the top it is at %.1f", scroll.Y())
	}
}

func TestReopeningTheShownFileKeepsTheReadingPlace(t *testing.T) {
	for name, body := range map[string]string{
		"long.go": strings.Repeat("// a line of source\n", 400),
		"long.md": longSpec(),
	} {
		t.Run(name, func(t *testing.T) {
			ex, h := newTestController()
			path := writes(t, name, body)
			dir, target := filepath.Dir(path), kit.FilePreviewTarget{Path: path}
			ex.OpenFilePreviewFromBlock("chat-1", dir, target)
			at := h.tab(t, "fp-1", 900, 820)
			fp := ex.previews["fp-1"]
			place := func() float64 {
				at.settle()
				if fp.kind == fileKindMarkdown {
					return float64(fp.mdView.mdScroll.Y())
				}
				return fp.edState.ScrollY()
			}
			place()
			for range 18 {
				at.Scroll(ui.Point{X: 550, Y: 410}, 0, 120)
				at.Advance(16 * time.Millisecond)
				at.Frame()
			}
			before := place()
			if before < 400 {
				t.Fatalf("it did not scroll: %.1f", before)
			}

			at.set(func() { ex.OpenPreviewTarget("fp-1", target, dir) })
			if got := place(); got != before {
				t.Fatalf("opening it again moved the view from %.1f to %.1f", before, got)
			}

			// The file changed on disk since: it is read again, in place.
			if err := os.WriteFile(path, []byte(body+"\nnewly appended line\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			at.set(func() { ex.OpenPreviewTarget("fp-1", target, dir) })
			got := place()
			if !strings.Contains(fp.textContent, "newly appended line") {
				t.Fatal("the changed file was not read again")
			}
			if got < before-40 || got > before+40 {
				t.Fatalf("reading it again moved the view from %.1f to %.1f", before, got)
			}

			// Asking for a line still goes there.
			at.set(func() { ex.OpenPreviewTarget("fp-1", kit.FilePreviewTarget{Path: path, Line: 1}, dir) })
			if got := place(); fp.kind == fileKindCode && got != 0 {
				t.Fatalf("going to line 1 left the view at %.1f", got)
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

func TestPlainMarkdown(t *testing.T) {
	src := "# Title\n\nSome **bold** words and [a link](x.md).\n\n- one\n- two\n  - nested\n\n1. first\n\n2. second\n\n> quoted\n\n| A | B |\n|---|---|\n| 1 | 2 |\n\n```go\nfunc f() {\n}\n```\n\nEnd.\n"
	want := "Title\n\nSome bold words and a link.\n\none\ntwo\nnested\n\nfirst\n\nsecond\n\nquoted\n\nA\tB\n1\t2\n\nfunc f() {\n}\n\nEnd."
	if got := plainMarkdown(src); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// Selecting all of a long document takes the parts that are not on screen too.
func TestAllOfALongDocumentIsCopied(t *testing.T) {
	_, h := newTestController()
	h.reads("spec.md", longSpec())
	at := h.tab(t, "fp-1", 900, 820)
	at.settle()
	title, ok := at.Find("Architecture Spec")
	if !ok {
		t.Fatalf("no title: %v", at.Texts())
	}
	at.ClickAt(ui.Point{X: title.X + 20, Y: title.Y + title.H/2})
	at.Key(ui.Cmd, ui.KeyA)
	at.Key(ui.Cmd, ui.KeyC)
	copied := at.Clipboard()
	if !strings.HasPrefix(copied, "Architecture Spec\n\nOverview paragraph") || !strings.Contains(copied, "Ordered item 26.10") || strings.Contains(copied, "## ") {
		t.Fatalf("copied %d bytes: %.200q", len(copied), copied)
	}
	at.Scroll(ui.Point{X: 550, Y: 410}, 0, 2000)
	at.settle()
	at.Key(ui.Cmd, ui.KeyC)
	if at.Clipboard() != copied {
		t.Error("scrolling changed what is selected")
	}
}

func BenchmarkScrollingALongDocument(b *testing.B) {
	_, h := newTestController()
	fp := h.reads("spec.md", longSpec())
	at := h.tab(b, "fp-1", 900, 820)
	scroll := fp.mdView.mdScroll
	most := int(scroll.MaxY())
	if most < 400 {
		b.Fatalf("it scrolls by %d only", most)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		at.c.Do(func() { scroll.ScrollTo(0, float32((i*73)%(most-40)+20)) })
		at.Advance(8 * time.Millisecond)
		at.Frame()
	}
}
