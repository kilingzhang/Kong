package streamreveal

import (
	"bytes"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/ui/live"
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

// A letter that came in looks as the view shows it, so nothing changes as the
// last one does.
func TestSettledTextIsTheViewsOwn(t *testing.T) {
	base := &markdown.Options{
		Theme: &markdown.Theme{FontSize: 14, LinkWeight: 550, InlineCodeSize: 0.9},
		LinkIcon: func(string, float32) (markdown.InlineObject, bool) {
			return markdown.InlineObject{Width: 16, Height: 11, Depth: 2, Draw: func(p *ui.Painter, r ui.Rect) {
				p.Fill(r, style.RGB(200, 30, 30), 0)
			}}, true
		},
	}
	src := "Some **strong words** and ~~struck~~ ones, `code()` and [a file](a/b.go), then more to wrap the line.\n\n## A heading\n\n> - A quote"
	shot := func(ownPaint bool) *image.RGBA {
		tt := ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(20), style.Background(style.RGB(255, 255, 255))).Children(func() {
				if !ownPaint {
					View(src, base)
					return
				}
				r := RenderWith(live.Just(src), live.Just(true), Options{Markdown: base, Written: true, Config: live.Just(steadyConfig(EffectSoftEdge))})
				// As the last letter comes in, for all of them.
				r.r.tr.settled = false
			})
		}, 420, 200)
		tt.Frame()
		return tt.Image()
	}
	if want, got := shot(false), shot(true); !bytes.Equal(want.Pix, got.Pix) {
		t.Error("the text the app paints differs from the view's")
	}
}
