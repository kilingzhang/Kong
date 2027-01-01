package kit

import (
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const inkSample = `Please look at **every open task** and write a *short* report. Use ` + "`gh pr list`" + `, never ~~guesses~~, see [the board](https://example.com/board).
- Read the notes from last week, including everything that people wrote below them, so that nothing is asked twice, by anyone, on any day.
- Check the numbers
  - 退款的原因需要逐条核对，尤其是上周新增的那几条记录，请不要遗漏任何一条，**每一条都要写清楚**原因
1. First
2. Second
- [ ] Ask Sam
- [x] Done
> Keep it short. Nobody reads a long report, and a quote can run over more than one row.
` + "```go\nfunc main() {\n\tfmt.Println(\"hello\") // 你好\n}\n```" + `
## A heading
The end`

// inkRig is a message box with ink, in a card as that of the chats.
type inkRig struct {
	ink   MarkdownInk
	text  string
	width float32
	lines int
	size  float32
	line  float32
	input ui.Handle
	// next runs once in the next frame, on the box as it was laid out.
	next func(box ui.Element)
	// look runs in each frame as it is painted.
	look  func(box ui.Element)
	chips []InkChip
	keys  func(ui.TextKey) bool
	sent  bool // shows beside it how the text reads
	plain bool
	asks  bool // the box measures its text itself
	off   bool
	held  bool // read only
}

func (g *inkRig) view(c *ui.Context) {
	size := g.size
	if size == 0 {
		size = 15
	}
	th := markdown.DefaultTheme(c.Theme())
	th.FontSize, th.LineHeight, th.StrongWeight = size, 1.55, 600
	ApplyMarkdownReadingTheme(th, MarkdownAnswer, c.Theme().Dark, false, th.Text, c.Theme().Border)
	ui.Row(c).Fill().Padding(20).Gap(30).AlignItems(ui.Start).Background(c.Theme().Background).Children(func() {
		card := ui.Column(c).Width(g.width).Padding(11, 13).Radius(18).Border(1, c.Theme().Border)
		card.Children(func() {
			lines := g.lines
			if lines == 0 {
				lines = 40
			}
			in := ui.TextAreaBase(c.Key("in"), &g.text).Bind(&g.input).FillWidth().Lines(1, lines).FontSize(size).Label("Message").Disabled(g.off).ReadOnly(g.held)
			if g.line > 0 {
				in.LineHeight(g.line)
			}
			if g.next != nil {
				g.next(in)
				g.next = nil
			}
			card.DrawOver(func(*ui.Painter, ui.Rect) {
				if g.look != nil {
					g.look(in)
				}
			})
			if g.plain {
				return
			}
			told := [2]int{1, lines}
			if g.asks {
				told = [2]int{}
			}
			for _, chip := range g.chips {
				in.TextRanges(ui.TextRange{Start: chip.Start, End: chip.Start + 1, ObjectWidth: chip.Width, ObjectHeight: chip.Ascent, ObjectDescent: chip.Descent},
					ui.TextRange{Start: chip.Start + 1, End: chip.End, Size: inkGone, Hidden: true})
			}
			g.ink.Apply(c, card, in, &g.text, MarkdownInkOpts{Theme: th, Lines: told, LineHeight: g.line, Bleed: 8, Chips: g.chips, Off: g.off, Locked: g.held})
			g.ink.Layer(c, in)
			in.OnTextKey(func(k ui.TextKey) bool { return g.ink.Key(k) || g.keys != nil && g.keys(k) })
		})
		if g.sent {
			ui.Column(c).Width(g.width-28).Padding(12, 0).Children(func() { markdown.View(c, g.text, &markdown.Options{Theme: th}).FillWidth() })
		}
	})
}

func newInkRig(t *testing.T, g *inkRig, w, h int) *ui.Tester {
	t.Helper()
	if g.width == 0 {
		g.width = float32(w) - 40
	}
	tt := ui.NewTester(g.view, w, h)
	for range 4 {
		tt.Frame()
	}
	return tt
}

// caret puts the caret before what is typed at mark in the text.
func (g *inkRig) caret(tt *ui.Tester, mark string, off int) {
	tt.Click("Message")
	at := strings.Index(g.text, mark)
	n := utf8.RuneCountInString(g.text[:at]) + off
	g.next = func(box ui.Element) { box.SetTextSelection(n, n) }
	for range 3 {
		tt.Frame()
	}
}

// rowsAgree checks that the ink and the box break the lines in the same places,
// and that every row after the first of an item starts below its text.
func (g *inkRig) rowsAgree(t *testing.T, tt *ui.Tester) (indented int) {
	t.Helper()
	g.look = func(box ui.Element) { indented = g.rowsOf(t, box) }
	tt.Frame()
	g.look = nil
	return indented
}

func (g *inkRig) rowsOf(t *testing.T, box ui.Element) (indented int) {
	if len(g.ink.loose) > 0 {
		t.Errorf("the box breaks these lines elsewhere: %v", g.ink.loose)
	}
	left := box.LayoutBounds().X
	for i, ln := range g.ink.lines {
		start := g.ink.plan.starts[i]
		for n, row := range ln.rows {
			at := g.ink.runeAt(start + row.from)
			r := box.TextRangeRects(at, at+1)
			if len(r) == 0 || n == 0 || strings.ContainsFunc(ln.text, func(r rune) bool { return unicode.Is(unicode.Arabic, r) }) {
				continue // such a line can start on the right
			}
			if math.Abs(float64(r[0].X-left)) > 1 && math.Abs(float64(r[0].X-left-ln.indent)) > 1 {
				t.Errorf("row %d of %q starts at %.1f, not at the edge (%.1f, in by %.1f)", n, ln.text, r[0].X, left, ln.indent)
			}
			if ln.indent > 0 {
				indented++
			}
		}
	}
	return indented
}

func TestInkFormatsAMessageAsItIsTyped(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, w := range []int{500, 340} {
			g := &inkRig{text: inkSample, width: float32(w), sent: true}
			tt := newInkRig(t, g, 2*w+110, 900)
			tt.SetDark(dark)
			tt.SetScale(2)
			tt.Frame()
			tt.Frame()
			if n := g.rowsAgree(t, tt); n < 4 {
				t.Errorf("%d rows are indented", n)
			}
			name := "ink-" + map[bool]string{false: "light", true: "dark"}[dark]
			if w < 400 {
				name += "-phone"
			}
			shotField(t, tt, name)
			if g.text != inkSample {
				t.Error("the text changed")
			}
		}
	}
}

// rects are where the runes of a word of the text show.
func (g *inkRig) rects(tt *ui.Tester, word string) (out []ui.Rect) {
	from := utf8.RuneCountInString(g.text[:strings.Index(g.text, word)])
	g.look = func(box ui.Element) { out = box.TextRangeRects(from, from+utf8.RuneCountInString(word)) }
	tt.Frame()
	g.look = nil
	return out
}

// at is where the caret is, in runes.
func (g *inkRig) at(tt *ui.Tester) (anchor, caret int) {
	g.next = func(box ui.Element) { anchor, caret = box.TextAnchorCaret() }
	tt.Frame()
	return anchor, caret
}

func width(rects []ui.Rect) (w float32) {
	for _, r := range rects {
		w += r.W
	}
	return w
}

func TestInkShowsTheMarksAtTheCaret(t *testing.T) {
	g := &inkRig{text: "say **bold** and `code` here\n# Big\nplain"}
	tt := newInkRig(t, g, 500, 300)
	marks := func() [3]bool {
		return [3]bool{width(g.rects(tt, "**")) > 4, width(g.rects(tt, "`")) > 2, width(g.rects(tt, "# ")) > 4}
	}
	for _, step := range []struct {
		at   string
		off  int
		want [3]bool
	}{{"plain", 2, [3]bool{}}, {"old", 0, [3]bool{true, false, false}}, {"** and", 2, [3]bool{true, false, false}}, {" and", 1, [3]bool{}}, {"ode", 0, [3]bool{false, true, false}}, {"ig", 1, [3]bool{false, false, true}}} {
		g.caret(tt, step.at, step.off)
		if got := marks(); got != step.want {
			t.Errorf("with the caret at %q the marks show %v, want %v", step.at, got, step.want)
		}
	}
	// None does in a box that is not written in.
	tt.Key(0, ui.KeyTab)
	g.plain = true
	tt.Frame()
	if width(g.rects(tt, "**")) < 4 {
		t.Error("a box without ink hides marks")
	}
}

func TestInkTakesTheDotOfAnItemAsOne(t *testing.T) {
	g := &inkRig{text: "one\n  - two\n> three"}
	tt := newInkRig(t, g, 500, 300)
	g.caret(tt, "two", 0)
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if _, at := g.at(tt); at != 3 {
		t.Errorf("Left of the text the caret is at %d, not the end of the line above", at)
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if _, at := g.at(tt); at != 8 {
		t.Errorf("Right of the line above the caret is at %d, not the text of the item", at)
	}
	tt.Key(ui.Shift, ui.KeyLeft)
	if a, at := g.at(tt); a != 8 || at != 4 {
		t.Errorf("Shift and Left selects %d to %d", a, at)
	}
	tt.Key(ui.Shift, ui.KeyRight)
	if a, at := g.at(tt); a != 8 || at != 8 {
		t.Errorf("Shift and Right goes back to %d, %d", a, at)
	}
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if want := "one\ntwo\n> three"; g.text != want {
		t.Errorf("Backspace leaves %q, want %q", g.text, want)
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if want := "one\n  - two\n> three"; g.text != want {
		t.Errorf("undo leaves %q, want %q", g.text, want)
	}
	g.caret(tt, "three", 0)
	tt.Key(0, ui.KeyBackspace)
	tt.Type("!")
	tt.Frame()
	if want := "one\n  - two\n!three"; g.text != want {
		t.Errorf("Backspace in a quote leaves %q, want %q", g.text, want)
	}
}

func TestInkTicksABox(t *testing.T) {
	g := &inkRig{text: "- [ ] ask\n- [x] done"}
	tt := newInkRig(t, g, 500, 300)
	g.caret(tt, "ask", 1)
	tt.Click("ask")
	tt.Frame()
	tt.Frame()
	if want := "- [x] ask\n- [x] done"; g.text != want {
		t.Fatalf("a press leaves %q, want %q", g.text, want)
	}
	if _, at := g.at(tt); at != 7 {
		t.Errorf("the press moved the caret to %d", at)
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if want := "- [ ] ask\n- [x] done"; g.text != want {
		t.Errorf("undo leaves %q, want %q", g.text, want)
	}
}

// A box that cannot be written in has no check box to press, and one that is
// disabled dims with all that is drawn over it.
func TestInkInABoxThatIsOff(t *testing.T) {
	g := &inkRig{text: "- [ ] ask\n```\nMMMM\n```\nMMMM"}
	tt := newInkRig(t, g, 400, 260)
	var code, words ui.Rect
	first, last := strings.Index(g.text, "MMMM"), strings.LastIndex(g.text, "MMMM")
	g.look = func(box ui.Element) {
		code, words = box.TextRangeRects(first, first+4)[0], box.TextRangeRects(last, last+4)[0]
	}
	tt.Frame()
	g.look = nil
	darkest := func(at ui.Rect) uint32 {
		img, dark := tt.Image(), uint32(0xffff*3)
		for y := int(at.Y); y < int(at.Y+at.H); y++ {
			for x := int(at.X); x < int(at.X+at.W); x++ {
				r, g, b, _ := img.At(x, y).RGBA()
				dark = min(dark, r+g+b)
			}
		}
		return dark
	}
	before := darkest(code)
	for _, held := range []bool{true, false} {
		g.held, g.off = held, !held
		tt.Frame()
		tt.Frame()
		if tick, ok := tt.AccessByRole(ui.RoleCheckBox, "ask"); !ok || !tick.Disabled {
			t.Errorf("read only %t: the check box is %+v", held, tick)
		} else {
			tt.ClickAt(tick.Bounds.X+tick.Bounds.W/2, tick.Bounds.Y+tick.Bounds.H/2)
			tt.Frame()
			tt.Frame()
		}
		if !strings.HasPrefix(g.text, "- [ ] ask") {
			t.Fatalf("read only %t: a press leaves %q", held, g.text)
		}
		if got := darkest(code); held && got != before {
			t.Errorf("code in a box that is read only is %x, and %x before", got, before)
		} else if !held && (got < before+0x8000 || got > darkest(words)+0x8000) {
			t.Errorf("code in a box that is off is %x, %x before, and the words are %x", got, before, darkest(words))
		}
	}
}

// What the owner of the box shows in it stays as it is, whatever is written
// there, and the words around it are formatted.
func TestInkLeavesChipsAlone(t *testing.T) {
	g := &inkRig{text: "- **see** [a*b](kong://x_y*z) and *this* one, which goes on for longer than a row has room for, so it wraps"}
	from := utf8.RuneCountInString("- **see** ")
	g.chips = []InkChip{{Start: from, End: from + len("[a*b](kong://x_y*z)"), Width: 60, Ascent: 14, Descent: 4}}
	tt := newInkRig(t, g, 460, 300)
	for _, l := range g.ink.plan.links {
		t.Errorf("the chip was read as a link: %+v", l)
	}
	for _, r := range g.ink.ranges {
		if r.PaddingX == 0 && r.Start < g.chips[0].End && r.End > g.chips[0].Start {
			t.Errorf("a range covers the chip: %+v", r)
		}
	}
	if n := len(g.ink.plan.marks); n != 4 {
		t.Errorf("%d marks around it", n)
	}
	g.rowsAgree(t, tt)
}

func TestInkWhileAnInputMethodWrites(t *testing.T) {
	long := "把上周新增的那几条记录逐条核对一遍，不要遗漏，每一条都要写清楚原因，并且在最后写一个总结"
	g := &inkRig{text: "先看**重点**\n- " + long + "\n`代码`"}
	tt := newInkRig(t, g, 340, 400)
	for _, mark := range []string{"看**", "点**", "把上周", "一遍", "代码"} {
		g.caret(tt, mark, 1)
		before := g.text
		tt.Compose("ni hao", 6)
		tt.Frame()
		tt.Frame()
		if g.text != before {
			t.Fatalf("composing at %q wrote %q", mark, g.text)
		}
		tt.Compose("", 0)
		tt.Type("你好")
		tt.Frame()
		at := strings.Index(before, mark) + len(string([]rune(mark)[:1]))
		if want := before[:at] + "你好" + before[at:]; g.text != want {
			t.Errorf("at %q it wrote %q, want %q", mark, g.text, want)
		}
		g.rowsAgree(t, tt)
	}
	g.caret(tt, "个总", 2)
	tt.Compose("wo men zai zhe li xie", 21)
	tt.Frame()
	tt.SetScale(2)
	tt.Frame()
	shotField(t, tt, "ink-composing")
}

// A box that is full scrolls, and what is drawn over it goes along.
func TestInkInABoxThatScrolls(t *testing.T) {
	g := &inkRig{text: strings.Repeat(inkSample+"\n", 3), lines: 8, width: 420}
	tt := newInkRig(t, g, 460, 260)
	tt.SetScale(2)
	for i, mark := range []string{"Read the", "fmt.", "any day", "The end"} {
		g.caret(tt, mark, 2)
		g.rowsAgree(t, tt)
		shotField(t, tt, "ink-scroll-"+string(rune('a'+i)))
	}
	if g.lines != 8 || len(g.ink.lines) < 30 {
		t.Errorf("%d lines", len(g.ink.lines))
	}
}

// What is selected in a panel of code, or in a chip, shows over what stands
// behind the letters, and leaves the letters.
func TestInkShowsWhatIsSelected(t *testing.T) {
	g := &inkRig{text: "Run `go test` now\n```\nMMMM\n```\nend"}
	tt := newInkRig(t, g, 400, 260)
	g.caret(tt, "end", 3)
	var row ui.Rect
	at := strings.Index(g.text, "MMMM")
	g.look = func(box ui.Element) { row = box.TextRangeRects(at, at+4)[0] }
	tt.Frame()
	g.look = nil
	// The lightest and the darkest of the row, which has a gray letter on gray.
	tones := func() (light, dark uint32) {
		dark = 0xffff * 3
		img := tt.Image()
		for y := int(row.Y) + 1; y < int(row.Y+row.H)-1; y++ {
			for x := int(row.X) + 1; x < int(row.X+row.W)-1; x++ {
				r, g, b, _ := img.At(x, y).RGBA()
				light, dark = max(light, r+g+b), min(dark, r+g+b)
			}
		}
		return light, dark
	}
	light, dark := tones()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Frame()
	tt.SetScale(2)
	tt.Frame()
	shotField(t, tt, "ink-selected")
	tt.SetScale(1)
	tt.Frame()
	picked, letters := tones()
	if picked+0x1000 > light {
		t.Errorf("code that is selected looks as code that is not: %x and %x", picked, light)
	}
	if letters > dark+0x6000 {
		t.Errorf("the selection covers the letters: %x, and %x before", letters, dark)
	}
}

// Whatever is typed, the ink and the box agree on the rows, and the text is what
// a box without ink would have.
func TestInkKeepsUpWithAnyText(t *testing.T) {
	pieces := []string{"- ", "1. ", "> ", "**", "*", "`", "```\n", "~~", "# ", "\n", " ", "word ", "a longer sentence with some words ", "中文内容，", "[x](https://e.com) ", "- [ ] ", "\t", "👩‍👩‍👧 ", "é", "_x_ ", "<b>", "| a | b |\n| - | - |\n", "---\n", "\\*", "العربية "}
	rng := rand.New(rand.NewPCG(7, 11))
	for round := range 40 {
		g := &inkRig{width: float32(220 + rng.IntN(300)), lines: 4 + rng.IntN(30)}
		for range rng.IntN(12) {
			g.text += pieces[rng.IntN(len(pieces))]
		}
		want := g.text
		tt := newInkRig(t, g, 560, 700)
		tt.Click("Message")
		for range 14 {
			n := utf8.RuneCountInString(want)
			at := rng.IntN(n + 1)
			g.next = func(box ui.Element) { box.SetTextSelection(at, at) }
			tt.Frame()
			_, at = g.at(tt)
			p := pieces[rng.IntN(len(pieces))]
			tt.Type(p)
			tt.Frame()
			r := []rune(want)
			want = string(r[:at]) + p + string(r[at:])
			if g.text != want {
				t.Fatalf("round %d: %q put at %d gives %q, want %q", round, p, at, g.text, want)
			}
			g.rowsAgree(t, tt)
			if t.Failed() {
				t.Fatalf("round %d with %q, %.0f wide", round, g.text, g.width)
			}
		}
	}
}

// The height the ink works out is the one the box comes to by itself.
func TestInkKnowsHowHighTheTextIs(t *testing.T) {
	code := "```go\n" + strings.Repeat("\tfmt.Println(\"你好\", 1, 2, 3) // a comment that wraps\n", 5) + "\n```\n"
	for _, text := range []string{inkSample, code, "- one\n" + code + "# Big\n\n中文内容，写在代码下面", strings.Repeat("a `gh pr list --all` b\n", 6), strings.Repeat(inkSample+"\n", 2) + code} {
		for _, lines := range []int{8, 90} {
			for _, line := range []float32{0, 1.45} {
				var high [2]float32
				for i := range high {
					g := &inkRig{text: text, width: 380, lines: lines, line: line, asks: i == 1}
					tt := newInkRig(t, g, 420, 2400)
					g.look = func(box ui.Element) { high[i] = box.LayoutBounds().H }
					tt.Frame()
					if g.ink.height == 0 {
						t.Errorf("it does not say how high %q is", text)
					}
				}
				if math.Abs(float64(high[0]-high[1])) > .1 {
					t.Errorf("%q in %d lines is %.2f high, and %.2f for the box", text, lines, high[0], high[1])
				}
			}
		}
	}
}

// A text too long to be a message is left as it was typed.
func TestInkLeavesALongTextAlone(t *testing.T) {
	g := &inkRig{text: strings.Repeat("**bold** words\n", inkLines+1), lines: 8}
	tt := newInkRig(t, g, 460, 300)
	tt.Click("Message")
	tt.Type("!")
	tt.Frame()
	if len(g.ink.ranges) > 0 {
		t.Errorf("it is formatted by %d ranges", len(g.ink.ranges))
	}
	g.text = "**bold** words"
	tt.Frame()
	if len(g.ink.ranges) == 0 {
		t.Error("a short text after it is not formatted")
	}
}

func BenchmarkInk(b *testing.B) {
	for _, n := range []int{0, 1, 8} {
		g := &inkRig{text: strings.Repeat(inkSample+"\n", max(1, n)), lines: 8, width: 500, plain: n == 0}
		tt := ui.NewTester(g.view, 560, 700)
		tt.Frame()
		b.Run(strconv.Itoa(n*len(inkSample))+"/still", func(b *testing.B) {
			for b.Loop() {
				tt.Frame()
			}
		})
		tt.Click("Message")
		b.Run(strconv.Itoa(n*len(inkSample))+"/typing", func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				tt.Type("ab c"[i%4 : i%4+1])
				tt.Frame()
			}
		})
	}
}
