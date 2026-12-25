package streamreveal

import (
	"image"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// What a reader has seen stays as it was: these cover the ways text coming in
// used to go away, fade or move once more.

func steadyConfig(effect string) Config {
	return Config{Effect: effect, Unit: UnitLetter, MotionScale: 1}
}

func TestPauseDoesNotFadeShownText(t *testing.T) {
	cfg := steadyConfig(EffectSoftEdge)
	var tr Tracker
	now := time.Unix(1000, 0)
	src := "Words that came in before the agent paused for a while."
	run := func(d time.Duration) {
		for ; d > 0; d -= 16 * time.Millisecond {
			now = now.Add(16 * time.Millisecond)
			tr.Advance(src, true, now, cfg)
		}
	}
	run(3 * time.Second)
	before := append([]float64(nil), tr.reached...)
	shown := tr.visibleGroups
	src += " And then it went on."
	run(16 * time.Millisecond)
	if tr.visibleGroups < shown {
		t.Fatalf("%d groups on screen, had %d", tr.visibleGroups, shown)
	}
	for i, r := range before {
		if tr.reached[i] < r {
			t.Fatalf("group %d %q went back from %v to %v", i, tr.groups[i].Text, r, tr.reached[i])
		}
	}
}

func TestChangedTextIsNotTypedAgain(t *testing.T) {
	cfg := steadyConfig(EffectSoftEdge)
	var tr Tracker
	now := time.Unix(1000, 0)
	src := "The first words, then a mistake in the middle and more words."
	for range 200 {
		now = now.Add(16 * time.Millisecond)
		tr.Advance(src, true, now, cfg)
	}
	src = strings.Replace(src, "a mistake", "a correction", 1)
	now = now.Add(16 * time.Millisecond)
	tr.Advance(src, true, now, cfg)
	if got := tr.shownByteEnd(); got < len(src)-len("correction") {
		t.Fatalf("only %d of %d bytes are on screen after the change", got, len(src))
	}
}

func TestHoldTail(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"Plain words", "Plain words"},
		{"Steps:\n-", "Steps:\n"},
		{"Steps:\n- ", "Steps:\n"},
		{"Steps:\n- first", "Steps:\n- first"},
		{"Steps:\n1", "Steps:\n"},
		{"Steps:\n1.", "Steps:\n"},
		{"Steps:\n1. one", "Steps:\n1. one"},
		{"Tasks:\n- [", "Tasks:\n"},
		{"Tasks:\n- [x]", "Tasks:\n"},
		{"Tasks:\n- [x] done", "Tasks:\n- [x] done"},
		{"A block:\n\n```kong-u", "A block:\n\n"},
		{"A block:\n\n```kong-ui\n", "A block:\n\n```kong-ui\n"},
		{"```go\nx := 1\n``", "```go\nx := 1\n"},
		{"A table:\n\n| Name | Val", "A table:\n\n"},
		{"A table:\n\n| Name |\n", "A table:\n\n"},
		{"A table:\n\n| Name |\n|---|\n", "A table:\n\n| Name |\n|---|\n"},
		{"A table:\n\n| Name |\n|---|\n| al", "A table:\n\n| Name |\n|---|\n"},
	} {
		if got := holdTail(tc.src); got != tc.want {
			t.Errorf("holdTail(%q) = %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestHoldOpen(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"See [the file", "See "},
		{"See [the file](a/b", "See "},
		{"See [the file](a/b.go)", "See [the file](a/b.go)"},
		{"See ![a picture](a/b", "See "},
		{"An array [1, 2] of", "An array [1, 2] of"},
		{"Run `go te", "Run "},
		{"Run `go test` now", "Run `go test` now"},
		{"```go\nx := 1", "```go\nx := 1"},
		{"An open [bracket\nand a new line", "An open [bracket\nand a new line"},
	} {
		if got := holdOpen(tc.src); got != tc.want {
			t.Errorf("holdOpen(%q) = %q, want %q", tc.src, got, tc.want)
		}
	}
	long := "[" + strings.Repeat("word ", 200)
	if got := holdOpen(long); got != long {
		t.Error("a bracket never closed holds the text back for good")
	}
}

// A paragraph drawn here is the paragraph the Markdown view draws, so that
// nothing moves as one takes over from the other.
func TestRevealedParagraphMatchesTheView(t *testing.T) {
	icon := func(string, float32) (markdown.InlineObject, bool) {
		return markdown.InlineObject{Width: 16, Height: 11, Depth: 2, Draw: func(p *ui.Painter, r ui.Rect) {
			p.Fill(r, ui.RGB(200, 30, 30), 0)
		}}, true
	}
	file := func(s string) (string, bool) { return "file:" + s, strings.HasSuffix(s, ".go") }
	base := &markdown.Options{
		Theme:    &markdown.Theme{FontSize: 14, LinkWeight: 550, InlineCodeSize: 0.9},
		LinkIcon: icon, CodeLink: file, TextLink: file,
		LinkColor: func(dest string) (ui.Color, bool) { return ui.RGB(20, 120, 40), strings.HasPrefix(dest, "a/") },
		FindLinks: func(text string) [][]markdown.TextSpan {
			if i := strings.Index(text, "main.go"); i >= 0 {
				return [][]markdown.TextSpan{{{Start: i, End: i + len("main.go")}}}
			}
			return nil
		},
		InlineMath: func(tex string, size float32) (markdown.InlineObject, bool) {
			return markdown.InlineObject{Width: 40, Height: 12, Depth: 3, Draw: func(p *ui.Painter, r ui.Rect) {
				p.Fill(r, ui.RGB(30, 30, 200), 0)
			}}, true
		},
		ColorLiterals: true, RichTokens: true,
	}
	for _, src := range []string{
		"Plain words that go on for long enough to wrap onto a second line of the view, as text does.",
		"Some **strong words** and *others* and ~~struck~~ ones, with **strong *and* slanted** text after them.",
		"Look at `code()` and `main.go`, then at [a file](a/b.go) and [a **page**](https://example.com/x) here.",
		"The path main.go in words, and a formula $a^2 + b^2$ in the middle of the line.",
		"## A heading with `code` and [a link](a/b.go)",
		"###### A small **heading** with `main.go`",
		"> A quote with **strong** words and `code` in it, long enough to go on to a second line.",
		"- An item with [a file](a/b.go) and `code`",
		"The colour `#ff8800` and `GET /path` and <kbd>Esc</kbd> look their own way.",
	} {
		shot := func(custom bool) *image.RGBA {
			var opts markdown.Options
			CopyMarkdownOptions(&opts, base)
			opts.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Padding(20).Background(ui.RGB(255, 255, 255)).Children(func() {
					if custom {
						st := &RevealHostState{}
						st.tracker.setInstant(src, UnitLetter, EffectSoftEdge, true, c.Now())
						opts.Block = nil
						withReveal(&opts, st, steadyConfig(EffectSoftEdge), c.Now(), math.MinInt, 0)
					}
					ui.Column(c).FillWidth().Children(func() { markdown.View(c, src, &opts) })
				})
			}, 420, 160)
			tt.Frame()
			return tt.Image()
		}
		want, got := shot(false), shot(true)
		diff := 0
		for i := range want.Pix {
			if d := int(want.Pix[i]) - int(got.Pix[i]); d > 8 || d < -8 {
				diff++
			}
		}
		if diff > 0 {
			t.Errorf("%q: %d bytes differ from the view", src, diff)
		}
	}
}
