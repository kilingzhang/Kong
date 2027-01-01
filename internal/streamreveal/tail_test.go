package streamreveal

import (
	"bytes"
	"image"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/ui/live"
)

const tailSample = "The first paragraph has **strong words**, `code()` and [a file](a/b.go) in it, and goes on for long enough to wrap onto a third line of the view, as text does.\n\n" +
	"## A heading with `code`\n\n" +
	"- One item with [a link](https://example.com/x)\n- 第二项是中文，也要逐字显示。\n- A third, the last one\n\n" +
	"```go\nfunc main() {\n\tprintln(\"hello\")\n}\n```\n\n" +
	"And one more paragraph that ends the reply."

// tailView streams src into a window, piece by piece, as a server sends it.
type tailView struct {
	*ui.Tester
	src     string
	writing bool
	Reply
}

// steps is how often the text was laid out.
func (v *tailView) steps() int { return v.r.built }

func newTailView(effect, src string, writing bool, below float32) *tailView {
	v := &tailView{src: src, writing: writing}
	v.Tester = ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Background(s.RGB(255, 255, 255)), s.Overflow(s.ClipY)).Children(func() {
			if below > 0 { // out of view
				ui.Box().Style(s.Height(below), s.NoShrink(true))
			}
			v.Reply = RenderWith(live.Of(func() string { return v.src }), live.Of(func() bool { return v.writing }),
				Options{Markdown: tailOptions(), Config: live.Just(steadyConfig(effect))})
		})
	}, 420, 460)
	return v
}

func tailOptions() *markdown.Options {
	return &markdown.Options{
		Theme: &markdown.Theme{FontSize: 14, LinkWeight: 550, InlineCodeSize: 0.9},
		LinkIcon: func(string, float32) (markdown.InlineObject, bool) {
			return markdown.InlineObject{Width: 16, Height: 11, Depth: 2, Draw: func(p *ui.Painter, r ui.Rect) {
				p.Fill(r, s.RGB(20, 20, 20), 0)
			}}, true
		},
	}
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
			live.Changed() // as an event does
		} else if sent == len(runes) && end == 0 {
			v.writing, end = false, at
			live.Changed()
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
			want := newTailView(effect, tailSample, false, 0).Image()
			whole := ink(want)

			v := newTailView(effect, "", true, 0)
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
			if !v.Revealed() {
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

// Laying the text out is most of what a streaming reply costs in energy, so the
// letters coming in are painted without it.
func TestLettersComeInWithoutLayingTheTextOut(t *testing.T) {
	src := strings.Repeat("Words that keep coming in for a while, one after another. ", 12)
	v := newTailView(EffectSoftEdge, "", true, 0)
	start, changes := v.steps(), 0
	last, took := -1, time.Duration(0)
	v.play(src, 12, func(at time.Duration) {
		if now := ink(v.Image()); now != last {
			last = now
			changes++
		}
		if !v.Revealed() {
			took = at
		}
	})
	laid := float64(v.steps()-start) / took.Seconds()
	t.Logf("%.1f s: laid out %.1f times and painted %.1f times a second", took.Seconds(), laid, float64(changes)/took.Seconds())
	if laid > 16 {
		t.Errorf("the text was laid out %.1f times a second for text sent ten times a second", laid)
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
}

func TestReplyOutOfViewFinishes(t *testing.T) {
	v := newTailView(EffectSoftEdge, "", true, 2000)
	v.play(tailSample, 9, nil)
	if !v.Revealed() {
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
	for _, effect := range []string{EffectSoftEdge, EffectBlurIn, EffectDecode, EffectPixelTrail, EffectRise} {
		blank := newTailView(effect, "", true, 0).Image()
		v := newTailView(effect, "", true, 0)
		v.r.tr.Advance("T", true, v.Now(), steadyConfig(effect))
		v.r.tr.Advance(src, true, v.Now(), steadyConfig(effect))
		v.r.tr.laid = len(v.r.tr.groups)
		v.r.src = src
		v.r.held.Set(src)
		v.r.tr.settled, v.r.stepping = false, false
		v.Frame()
		got, from := v.Image(), 60 // past the first letter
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

// A table comes in row by row, and is laid out about as often as it has rows and
// pieces, not at every step of the front over a row that waits.
func TestTableRowsAreNotLaidOutAtEveryStep(t *testing.T) {
	src := "| File | Change |\n|---|---|\n" + strings.Repeat("| internal/ui/chat/pane.go | measures each row once and keeps it |\n", 6) + "\nDone."
	v := newTailView(EffectSoftEdge, "", true, 0)
	took := time.Duration(0)
	v.play(src, 20, func(at time.Duration) { took = at })
	pieces := len(src) / 20
	if most := 2*pieces + 40; v.steps() > most {
		t.Errorf("a table written in %d pieces over %v was laid out %d times, want at most %d", pieces, took, v.steps(), most)
	}
	if !v.Revealed() {
		t.Error("the table never came in whole")
	}
}

// Code is painted as it comes in, like prose, line after line of a block that
// is laid out ahead.
func TestCodeIsPaintedAsItComesIn(t *testing.T) {
	src := "```go\n" + strings.Repeat("\tx := measure(width, items) // each row\n", 12) + "```\n\nDone."
	v := newTailView(EffectSoftEdge, "", true, 0)
	last, steps := 0, 0
	v.play(src, 14, func(time.Duration) {
		if now := ink(v.Image()); now != last {
			last, steps = now, steps+1
		}
	})
	if v.steps()*2 > steps {
		t.Errorf("the code came in over %d pictures and was laid out for %d of them", steps, v.steps())
	}
	want := newTailView(EffectSoftEdge, src, false, 0).Image()
	if got := v.Image(); !bytes.Equal(got.Pix, want.Pix) {
		t.Error("the code that came in ends unlike the code of a finished reply")
	}
}
