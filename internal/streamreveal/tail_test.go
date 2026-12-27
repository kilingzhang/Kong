package streamreveal

import (
	"bytes"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const tailSample = "The first paragraph has **strong words**, `code()` and [a file](a/b.go) in it, and goes on for long enough to wrap onto a third line of the view, as text does.\n\n" +
	"## A heading with `code`\n\n" +
	"- One item with [a link](https://example.com/x)\n- 第二项是中文，也要逐字显示。\n- A third, the last one\n\n" +
	"```go\nfunc main() {\n\tprintln(\"hello\")\n}\n```\n\n" +
	"And one more paragraph that ends the reply."

// tailView streams src into a window, piece by piece, as a server sends it.
type tailView struct {
	*ui.Tester
	builds   int
	src      string
	writing  bool
	revealed bool
	below    float32 // moves the text down, out of view
	ctx      *ui.Context
}

func newTailView(effect, src string, writing bool) *tailView {
	v := &tailView{src: src, writing: writing}
	opts := &markdown.Options{
		Theme: &markdown.Theme{FontSize: 14, LinkWeight: 550, InlineCodeSize: 0.9},
		LinkIcon: func(string, float32) (markdown.InlineObject, bool) {
			return markdown.InlineObject{Width: 16, Height: 11, Depth: 2, Draw: func(p *ui.Painter, r ui.Rect) {
				p.Fill(r, ui.RGB(20, 20, 20), 0)
			}}, true
		},
	}
	v.Tester = ui.NewTester(func(c *ui.Context) {
		v.builds, v.ctx = v.builds+1, c
		ui.Column(c).Fill().Padding(20).Background(ui.RGB(255, 255, 255)).ClipY().Children(func() {
			if v.below > 0 {
				ui.Box(c).Height(v.below).Shrink(0)
			}
			v.revealed = Revealed(RenderMarkdownWithConfig(c, v.src, opts, v.writing, steadyConfig(effect)))
		})
	}, 420, 460)
	return v
}

// play writes src in pieces ten times a second and calls each after every
// refresh, until some time after the end.
func (v *tailView) play(src string, piece int, each func(at time.Duration)) {
	const refresh = time.Second / 60
	runes := []rune(src)
	sent, next, end := 0, time.Duration(0), time.Duration(0)
	for at := time.Duration(0); end == 0 || at < end+2*time.Second; at += refresh {
		if sent < len(runes) && at >= next {
			sent, next = min(sent+piece, len(runes)), at+100*time.Millisecond
			v.src = string(runes[:sent])
			v.ctx.Invalidate() // as an event does: the next refresh builds the window
		} else if sent == len(runes) && end == 0 {
			v.writing, end = false, at
			v.ctx.Invalidate()
		}
		v.Advance(refresh)
		if each != nil {
			each(at)
		}
	}
}

// ink is how dark a picture is.
func ink(img *image.RGBA) int {
	sum := 0
	for i := 0; i < len(img.Pix); i += 4 {
		sum += 3*255 - int(img.Pix[i]) - int(img.Pix[i+1]) - int(img.Pix[i+2])
	}
	return sum
}

func TestStreamedTextNeverGoesAwayAndEndsAsTheView(t *testing.T) {
	for _, effect := range []string{EffectSoftEdge, EffectBlurIn, EffectDecode, EffectPixelTrail, EffectRise} {
		t.Run(effect, func(t *testing.T) {
			t.Parallel()
			want := newTailView(effect, tailSample, false).Image()
			whole := ink(want)

			v := newTailView(effect, "", true)
			most := 0
			v.play(tailSample, 9, func(at time.Duration) {
				now := ink(v.Image())
				// Letters weigh a little more or less on the way, the coarse
				// cells of the pixel trail more so.
				slack := whole / 40
				if effect == EffectPixelTrail {
					slack = whole / 20
				}
				if now < most-slack {
					t.Fatalf("at %v text went away: %d after %d of %d", at, now, most, whole)
				}
				most = max(most, now)
			})
			if !v.revealed {
				t.Fatal("the reply never finished coming in")
			}
			got, diff := v.Image(), 0
			for i := range want.Pix {
				if d := int(want.Pix[i]) - int(got.Pix[i]); d > 8 || d < -8 {
					diff++
				}
			}
			if diff > 0 {
				t.Errorf("%d bytes differ from the text the view shows", diff)
			}
		})
	}
}

// Building the window is most of what a streaming reply costs in energy, so
// the letters coming in are painted without it.
func TestLettersComeInWithoutBuildingTheWindow(t *testing.T) {
	src := strings.Repeat("Words that keep coming in for a while, one after another. ", 12)
	v := newTailView(EffectSoftEdge, "", true)
	start, changes := v.builds, 0
	last, took := -1, time.Duration(0)
	v.play(src, 12, func(at time.Duration) {
		if now := ink(v.Image()); now != last {
			last = now
			changes++
		}
		if !v.revealed {
			took = at
		}
	})
	builds := float64(v.builds-start) / took.Seconds()
	t.Logf("%.1f s: %.1f builds and %.1f steps a second", took.Seconds(), builds, float64(changes)/took.Seconds())
	if builds > 14 {
		t.Errorf("the window was built %.1f times a second for text sent ten times a second", builds)
	}
	if steps := float64(changes) / took.Seconds(); steps < 24 {
		t.Errorf("the letters came in at only %.1f steps a second", steps)
	}
}

// The Tester draws at every refresh whatever rate a drawing asks for, so the
// rate itself is checked: at 30 a second a streaming reply stuttered.
func TestLettersComeInAtSixtyFramesASecond(t *testing.T) {
	if tailRate < 60 {
		t.Errorf("the letters coming in are painted %d times a second, want 60", tailRate)
	}
	if revealStep >= time.Second/60 {
		t.Errorf("a step that builds the window comes %v after a frame, too late for the next refresh of a 60 Hz display", revealStep)
	}
}

func TestReplyOutOfViewFinishes(t *testing.T) {
	v := newTailView(EffectSoftEdge, "", true)
	v.below = 2000
	v.play(tailSample, 9, nil)
	if !v.revealed {
		t.Fatal("a reply nobody sees never finished coming in")
	}
}

// What is laid out ahead of the front must not show.
func TestTextLaidOutAheadIsUnseen(t *testing.T) {
	cfg := steadyConfig(EffectSoftEdge)
	var tr Tracker
	now := time.Unix(1000, 0)
	src := "A line of words that comes in.\nThe next line of the text."
	for range 10 {
		now = now.Add(16 * time.Millisecond)
		tr.Advance(src, true, now, cfg)
	}
	tr.layAhead(true, false)
	if tr.laid <= tr.visibleGroups {
		t.Fatal("nothing is laid out ahead")
	}
	if _, revealAt, reached := tr.groupForByte(tr.groups[tr.visibleGroups].ByteStart); !revealAt.IsZero() || reached > 0 {
		t.Errorf("a letter ahead of the front has come in: %v, %v", revealAt, reached)
	}
	for range 60 {
		now = now.Add(time.Second / tailRate)
		tr.paintStep(now, cfg)
	}
	if tr.visibleGroups > tr.laid || tr.shownByteEnd() > strings.IndexByte(src, '\n')+1 {
		t.Errorf("painting went on past what is laid out: %d of %d groups", tr.visibleGroups, tr.laid)
	}
}

// The box of a code word, or an icon, must not give away a word to come.
func TestNothingShowsAheadOfTheFront(t *testing.T) {
	src := "Then `pane.go` and [a file](a/b.go) follow in this line."
	for _, effect := range []string{EffectSoftEdge, EffectBlurIn, EffectDecode} {
		blank := newTailView(effect, "", true).Image()
		st := &RevealHostState{}
		tr := &st.tracker
		tt := ui.NewTester(func(c *ui.Context) {
			now := c.Now()
			if tr.lastTick.IsZero() {
				tr.Advance("T", true, now, steadyConfig(effect))
				tr.Advance(src, true, now, steadyConfig(effect))
				tr.laid = len(tr.groups)
			}
			opts := &markdown.Options{Theme: &markdown.Theme{FontSize: 14}, LinkIcon: func(string, float32) (markdown.InlineObject, bool) {
				return markdown.InlineObject{Width: 16, Height: 11, Draw: func(p *ui.Painter, r ui.Rect) { p.Fill(r, ui.RGB(20, 20, 20), 0) }}, true
			}}
			withReveal(opts, st, steadyConfig(effect), now, 0, len(src))
			ui.Column(c).Fill().Padding(20).Background(ui.RGB(255, 255, 255)).Children(func() { markdown.View(c, src, opts) })
		}, 420, 460)
		got, from := tt.Image(), 60 // past the first letter
		for y := range 60 {
			for x := from; x < 420; x++ {
				a, b := blank.RGBAAt(x, y), got.RGBAAt(x, y)
				if int(a.R)-int(b.R) > 1 || int(a.G)-int(b.G) > 1 || int(a.B)-int(b.B) > 1 {
					t.Fatalf("%s: something shows ahead of the text at %d,%d: %v", effect, x, y, b)
				}
			}
		}
	}
}

// A table comes in row by row, and builds the window about as often as it has
// rows and pieces, not at every step of the front over a row that waits.
func TestTableRowsDoNotBuildAtEveryStep(t *testing.T) {
	src := "| File | Change |\n|---|---|\n" + strings.Repeat("| internal/ui/chat/pane.go | measures each row once and keeps it |\n", 6) + "\nDone."
	v := newTailView(EffectSoftEdge, "", true)
	took := time.Duration(0)
	v.play(src, 20, func(at time.Duration) { took = at })
	pieces := len(src) / 20
	if most := 2*pieces + 40; v.builds > most {
		t.Errorf("a table written in %d pieces over %v built the window %d times, want at most %d", pieces, took, v.builds, most)
	}
	if !v.revealed {
		t.Error("the table never came in whole")
	}
}

// Code is painted as it comes in, like prose, line after line of a block that
// is laid out ahead.
func TestCodeIsPaintedAsItComesIn(t *testing.T) {
	src := "```go\n" + strings.Repeat("\tx := measure(width, items) // each row\n", 12) + "```\n\nDone."
	v := newTailView(EffectSoftEdge, "", true)
	last, steps := 0, 0
	v.play(src, 14, func(time.Duration) {
		if now := ink(v.Image()); now != last {
			last, steps = now, steps+1
		}
	})
	if v.builds*2 > steps {
		t.Errorf("the code came in over %d pictures and built the window for %d of them", steps, v.builds)
	}
	want := newTailView(EffectSoftEdge, src, false).Image()
	if got := v.Image(); !bytes.Equal(got.Pix, want.Pix) {
		t.Error("the code that came in ends unlike the code of a finished reply")
	}
}
