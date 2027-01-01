package kit

import (
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/ui/live"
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
	text  *ui.Signal[string]
	box   *ui.TextAreaElement
	width float32
	lines int
	size  float32
	line  float32
	chips []inkRigChip
	keys  func(ui.TextKey) bool
	sent  bool // shows beside it how the text reads
	plain bool
	off   ui.Signal[bool]
	held  ui.Signal[bool] // read only
}

// inkRigChip is a chip the owner of the box shows, as wide as width.
type inkRigChip struct {
	InkChip
	width, up, down float32
}

func (g *inkRig) view() {
	c := ui.Current()
	size := g.size
	if size == 0 {
		size = 15
	}
	th := markdown.DefaultTheme(c.Theme())
	th.FontSize, th.LineHeight, th.StrongWeight = size, 1.55, 600
	ApplyMarkdownReadingTheme(th, MarkdownAnswer, c.Theme().Dark, false, th.Text, s.Palette.Border)
	ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Gap(30), s.Align(s.Start), s.Background(s.Palette.Background)).Children(func() {
		ui.Column().Style(s.Padding(11, 13), s.Radius(18), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Width(g.width)).Children(func() {
			lines := g.lines
			if lines == 0 {
				lines = 40
			}
			in := ui.TextAreaBase(g.text).Lines(1, lines).ReadOnly(&g.held)
			in.Style(s.Width(s.Fill), s.FontSize(size)).Label("Message").Disabled(&g.off)
			if g.line > 0 {
				in.Style(s.LineHeight(g.line))
			}
			if g.box = in; g.plain {
				return
			}
			g.ink.Format(in, g.text, MarkdownInkOpts{
				Theme: th, Bleed: 8, Off: func() bool { return g.off.Get() || g.held.Get() },
				Chips: func() (out []InkChip) {
					for _, chip := range g.chips {
						out = append(out, chip.InkChip)
					}
					return out
				},
			})
			var chips []ui.TextRange
			for _, chip := range g.chips {
				chips = append(chips, ui.TextRange{Start: chip.Start, End: chip.End, ObjectWidth: chip.width, ObjectHeight: chip.up, ObjectDescent: chip.down})
			}
			in.TextRanges(chips)
			in.OnTextKey(func(k ui.TextKey) bool { return g.ink.Key(k) || g.keys != nil && g.keys(k) })
		})
		if g.sent {
			ui.Column().Style(s.Padding(12, 0), s.Width(g.width-28)).Children(func() {
				markdown.View(g.text, &markdown.Options{Theme: th}).Style(s.Width(s.Fill))
			})
		}
	})
}

func newInkRig(t testing.TB, g *inkRig, w, h int) *ui.Tester {
	t.Helper()
	if g.width == 0 {
		g.width = float32(w) - 40
	}
	tt := ui.NewTester(g.view, float32(w), float32(h))
	tt.Frame()
	tt.Frame()
	return tt
}

func inkText(s string) *ui.Signal[string] { return ui.NewSignal(s) }

// now is the text of the box.
func (g *inkRig) now() string { return g.text.Peek() }

// put puts the caret before rune n.
func (g *inkRig) put(tt *ui.Tester, n int) {
	g.box.SetTextSelection(n, n)
	live.Changed()
	tt.Frame()
}

// caret puts the caret before what is typed at mark in the text.
func (g *inkRig) caret(tt *ui.Tester, mark string, off int) {
	tt.Click("Message")
	g.put(tt, utf8.RuneCountInString(g.now()[:strings.Index(g.now(), mark)])+off)
	tt.Frame()
}

// hangs checks that every row after the first of an item starts below its text,
// and those of other lines at the edge, and counts them.
func (g *inkRig) hangs(t *testing.T) (indented int) {
	t.Helper()
	left := g.box.LineRect(0).X
	for i, start := range g.ink.plan.starts {
		text := g.ink.plan.text(g.ink.plan.line(i))
		if strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Arabic, r) }) {
			continue // such a line can start on the right
		}
		indent := float32(0)
		if pre, ok := g.ink.plan.prefixOf(i); ok {
			indent = min(g.ink.shape.prefixWidth(g.ink.plan, pre), g.box.LineRect(0).W/2)
		}
		from, row := g.ink.runeAt(start), float32(0)
		for n, r := range g.box.RangeRects(from, from+utf8.RuneCountInString(text)) {
			before := row
			row = r.Y + r.H/2
			switch {
			case n == 0 || row < before+4: // the same row, a piece further on
			case math.Abs(float64(r.X-left-indent)) > 1:
				t.Errorf("row %d of %q starts at %.1f, not at %.1f", n, text, r.X, left+indent)
			case indent > 0:
				indented++
			}
		}
	}
	return indented
}

func TestInkFormatsAMessageAsItIsTyped(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, w := range []int{500, 340} {
			g := &inkRig{text: inkText(inkSample), width: float32(w), sent: true}
			tt := newInkRig(t, g, 2*w+110, 900)
			if tt.SetScale(2); dark {
				tt = ui.NewTesterWith(g.view, float32(2*w+110), 900, ui.TesterOptions{Dark: true})
				tt.SetScale(2)
			}
			tt.Frame()
			tt.Frame()
			if n := g.hangs(t); n < 4 {
				t.Errorf("%d rows are indented", n)
			}
			name := "ink-" + map[bool]string{false: "light", true: "dark"}[dark]
			if w < 400 {
				name += "-phone"
			}
			shotField(t, tt, name)
			if g.now() != inkSample {
				t.Error("the text changed")
			}
		}
	}
}

// wide is how much room a word of the text takes.
func (g *inkRig) wide(word string) (w float32) {
	from := utf8.RuneCountInString(g.now()[:strings.Index(g.now(), word)])
	for _, r := range g.box.RangeRects(from, from+utf8.RuneCountInString(word)) {
		w += r.W
	}
	return w
}

// shown is where the first row of runes from to to is in the window.
func (g *inkRig) shown(from, to int) ui.Rect {
	in, r := g.box.LayoutBounds(), g.box.RangeRects(from, to)[0]
	r.X, r.Y = r.X+in.X, r.Y+in.Y
	return r
}

// at is where the caret is, in runes.
func (g *inkRig) at() int { _, end := g.box.TextSelection(); return end }

func TestInkShowsTheMarksAtTheCaret(t *testing.T) {
	g := &inkRig{text: inkText("say **bold** and `code` here\n# Big\nplain")}
	tt := newInkRig(t, g, 500, 300)
	marks := func() [3]bool {
		return [3]bool{g.wide("**") > 4, g.wide("`") > 2, g.wide("# ") > 4}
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
	tt.SetFocused(false)
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if got := marks(); got != ([3]bool{}) {
		t.Errorf("a box without the keyboard shows marks: %v", got)
	}
}

func TestInkTakesTheDotOfAnItemAsOne(t *testing.T) {
	g := &inkRig{text: inkText("one\n  - two\n> three")}
	tt := newInkRig(t, g, 500, 300)
	g.caret(tt, "two", 0)
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if at := g.at(); at != 3 {
		t.Errorf("Left of the text the caret is at %d, not the end of the line above", at)
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if at := g.at(); at != 8 {
		t.Errorf("Right of the line above the caret is at %d, not the text of the item", at)
	}
	tt.Key(ui.Shift, ui.KeyLeft)
	if a, b := g.box.TextSelection(); a != 4 || b != 8 {
		t.Errorf("Shift and Left selects %d to %d", a, b)
	}
	tt.Key(ui.Shift, ui.KeyRight)
	if a, b := g.box.TextSelection(); a != 8 || b != 8 {
		t.Errorf("Shift and Right goes back to %d, %d", a, b)
	}
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if want := "one\ntwo\n> three"; g.now() != want {
		t.Errorf("Backspace leaves %q, want %q", g.now(), want)
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if want := "one\n  - two\n> three"; g.now() != want {
		t.Errorf("undo leaves %q, want %q", g.now(), want)
	}
	g.caret(tt, "three", 0)
	tt.Key(0, ui.KeyBackspace)
	tt.Type("!")
	tt.Frame()
	if want := "one\n  - two\n!three"; g.now() != want {
		t.Errorf("Backspace in a quote leaves %q, want %q", g.now(), want)
	}
}

func TestInkTicksABox(t *testing.T) {
	g := &inkRig{text: inkText("- [ ] ask\n- [x] done")}
	tt := newInkRig(t, g, 500, 300)
	g.caret(tt, "ask", 1)
	tt.Click("ask")
	tt.Frame()
	tt.Frame()
	if want := "- [x] ask\n- [x] done"; g.now() != want {
		t.Fatalf("a press leaves %q, want %q", g.now(), want)
	}
	if at := g.at(); at != 7 {
		t.Errorf("the press moved the caret to %d", at)
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if want := "- [ ] ask\n- [x] done"; g.now() != want {
		t.Errorf("undo leaves %q, want %q", g.now(), want)
	}
}

// A box that cannot be written in has no check box to press, and one that is
// disabled dims with all that is drawn over it.
func TestInkInABoxThatIsOff(t *testing.T) {
	g := &inkRig{text: inkText("- [ ] ask\n```\nMMMM\n```\nMMMM")}
	tt := newInkRig(t, g, 400, 260)
	first, last := strings.Index(g.now(), "MMMM"), strings.LastIndex(g.now(), "MMMM")
	code, words := g.shown(first, first+4), g.shown(last, last+4)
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
		g.held.Set(held)
		g.off.Set(!held)
		tt.Frame()
		tt.Frame()
		if tick, ok := tt.AccessByRole(ui.RoleCheckBox, "ask"); !ok || !tick.Disabled {
			t.Errorf("read only %t: the check box is %+v", held, tick)
		} else {
			tt.ClickAt(ui.Point{X: tick.Bounds.X + tick.Bounds.W/2, Y: tick.Bounds.Y + tick.Bounds.H/2})
			tt.Frame()
			tt.Frame()
		}
		if !strings.HasPrefix(g.now(), "- [ ] ask") {
			t.Fatalf("read only %t: a press leaves %q", held, g.now())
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
	g := &inkRig{text: inkText("- **see** [a*b](kong://x_y*z) and *this* one, which goes on for longer than a row has room for, so it wraps")}
	from := utf8.RuneCountInString("- **see** ")
	g.chips = []inkRigChip{{InkChip{Start: from, End: from + len("[a*b](kong://x_y*z)")}, 60, 14, 4}}
	newInkRig(t, g, 460, 300)
	for _, l := range g.ink.plan.links {
		t.Errorf("the chip was read as a link: %+v", l)
	}
	for _, r := range g.ink.ranges(string(make([]byte, len(g.ink.plan.marks)))) {
		if r.Start < g.chips[0].End && r.End > g.chips[0].Start {
			t.Errorf("a range covers the chip: %+v", r)
		}
	}
	if w := g.wide("[a*b](kong://x_y*z)"); math.Abs(float64(w-60)) > .5 {
		t.Errorf("the chip takes %.1f", w)
	}
	if n := len(g.ink.plan.marks); n != 4 {
		t.Errorf("%d marks around it", n)
	}
	g.hangs(t)
}

func TestInkWhileAnInputMethodWrites(t *testing.T) {
	long := "把上周新增的那几条记录逐条核对一遍，不要遗漏，每一条都要写清楚原因，并且在最后写一个总结"
	g := &inkRig{text: inkText("先看**重点**\n- " + long + "\n`代码`")}
	tt := newInkRig(t, g, 340, 400)
	for _, mark := range []string{"看**", "点**", "把上周", "一遍", "代码"} {
		g.caret(tt, mark, 1)
		before := g.now()
		tt.Compose("ni hao", 6)
		tt.Frame()
		tt.Frame()
		if g.now() != before {
			t.Fatalf("composing at %q wrote %q", mark, g.now())
		}
		tt.Compose("", 0)
		tt.Type("你好")
		tt.Frame()
		at := strings.Index(before, mark) + len(string([]rune(mark)[:1]))
		if want := before[:at] + "你好" + before[at:]; g.now() != want {
			t.Errorf("at %q it wrote %q, want %q", mark, g.now(), want)
		}
		g.hangs(t)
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
	g := &inkRig{text: inkText(strings.Repeat(inkSample+"\n", 3)), lines: 8, width: 420}
	tt := newInkRig(t, g, 460, 260)
	tt.SetScale(2)
	for i, mark := range []string{"Read the", "fmt.", "any day", "The end"} {
		g.caret(tt, mark, 2)
		g.hangs(t)
		shotField(t, tt, "ink-scroll-"+string(rune('a'+i)))
	}
}

// What is selected in a panel of code, or in a chip, shows over what stands
// behind the letters, and leaves the letters.
func TestInkShowsWhatIsSelected(t *testing.T) {
	g := &inkRig{text: inkText("Run `go test` now\n```\nMMMM\n```\nend")}
	tt := newInkRig(t, g, 400, 260)
	g.caret(tt, "end", 3)
	at := strings.Index(g.now(), "MMMM")
	row := g.shown(at, at+4)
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
		want := ""
		for range rng.IntN(12) {
			want += pieces[rng.IntN(len(pieces))]
		}
		g := &inkRig{text: inkText(want), width: float32(220 + rng.IntN(300)), lines: 4 + rng.IntN(30)}
		tt := newInkRig(t, g, 560, 700)
		tt.Click("Message")
		for range 14 {
			g.put(tt, rng.IntN(utf8.RuneCountInString(want)+1))
			at := g.at()
			p := pieces[rng.IntN(len(pieces))]
			tt.Type(p)
			tt.Frame()
			r := []rune(want)
			want = string(r[:at]) + p + string(r[at:])
			if g.now() != want {
				t.Fatalf("round %d: %q put at %d gives %q, want %q", round, p, at, g.now(), want)
			}
			if g.ink.plan != nil {
				g.hangs(t)
			}
			if t.Failed() {
				t.Fatalf("round %d with %q, %.0f wide", round, want, g.width)
			}
		}
	}
}

// A text too long to be a message is left as it was typed.
func TestInkLeavesALongTextAlone(t *testing.T) {
	g := &inkRig{text: inkText(strings.Repeat("**bold** words\n", inkLines+1)), lines: 8}
	tt := newInkRig(t, g, 460, 300)
	tt.Click("Message")
	tt.Type("!")
	tt.Frame()
	g.put(tt, 0)
	if g.ink.plan != nil || g.wide("**") < 4 {
		t.Error("it is formatted")
	}
	g.text.Set("**bold** words")
	tt.Frame()
	g.caret(tt, "words", 2)
	if g.ink.plan == nil || g.wide("**") > 4 {
		t.Error("a short text after it is not formatted")
	}
}

func BenchmarkInk(b *testing.B) {
	for _, n := range []int{0, 1, 8} {
		g := &inkRig{text: inkText(strings.Repeat(inkSample+"\n", max(1, n))), lines: 8, width: 500, plain: n == 0}
		tt := newInkRig(b, g, 560, 700)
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
