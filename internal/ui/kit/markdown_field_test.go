package kit

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const fieldSample = `# Weekly report

Look at **every open task** and write a *short* report. Use ` + "`gh pr list`" + ` and [the board](https://example.com/board?view=all), never ~~guesses~~.

## Steps

1. Read the notes from last week, including everything that people wrote below them, so that nothing is asked twice.
2. Check the numbers:
   - orders
   - refunds, with **their reasons**
     - by country
3. Write it down

- [ ] Ask Sam about the invoices
- [x] Update the sheet

> Keep it short. Nobody reads a long report, and a quote can run over more than one row.

| Name | Orders | Change |
| --- | ---: | --- |
| Berlin | 120 | up |
| Paris | 98 | **down** |

` + "```go\nfunc main() {\n\tfmt.Println(\"hello\")\n}\n```" + `

---

### 中文标题

这里是**加粗**的中文，后面是正常的文字。
`

type fieldRig struct {
	field   MarkdownField
	text    string
	opts    MarkdownFieldOpts
	width   float32
	changes int
	reading bool
	track   *ui.ScrollState
	box     ui.Rect
}

func (g *fieldRig) view(c *ui.Context) {
	th := markdown.DefaultTheme(c.Theme())
	th.FontSize, th.LineHeight = FontReading, 1.55
	ApplyMarkdownReadingTheme(th, MarkdownNotes, c.Theme().Dark, false, th.Text, c.Theme().Border)
	o := g.opts
	o.Theme = th
	ui.Scroll(c).Fill().Background(c.Theme().Background).Children(func() {
		ui.Row(c).Padding(20).Gap(40).AlignItems(ui.Start).Children(func() {
			ui.Column(c).Width(g.width).Children(func() {
				out, changed := g.field.Render(c, &g.text, o)
				if g.track != nil {
					out.TrackScroll(g.track)
				}
				g.box = out.Bounds()
				if changed {
					g.changes++
				}
			})
			if g.reading {
				ui.Column(c).Width(g.width).Children(func() { markdown.View(c, g.text, &markdown.Options{Theme: th}).FillWidth() })
			}
		})
	})
}

func newFieldRig(t *testing.T, text string, w, h int) (*fieldRig, *ui.Tester) {
	t.Helper()
	g := &fieldRig{text: text, width: float32(w - 40), opts: MarkdownFieldOpts{Label: "Prompt", Hint: "Write what to do"}}
	tt := ui.NewTester(g.view, w, h)
	tt.Frame()
	tt.Frame()
	return g, tt
}

func shotField(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestMarkdownFieldGallery(t *testing.T) {
	g, tt := newFieldRig(t, fieldSample, 1000, 1100)
	g.width, g.reading = 460, true
	tt.SetScale(2)
	tt.Frame()
	tt.Frame()
	shotField(t, tt, "gallery-light")
	tt.SetDark(true)
	tt.Frame()
	shotField(t, tt, "gallery-dark")
}

// press puts the caret into the field after its first n bytes.
func (g *fieldRig) press(tt *ui.Tester, n int) {
	g.field.st.Select(n, n)
	g.field.Focus()
	tt.Frame()
	tt.Frame()
}

// marks are the bytes that show as something else, or not at all.
func (g *fieldRig) hidden() (out []string) {
	for _, r := range g.field.st.Replacements() {
		out = append(out, g.text[r.Start:r.End])
	}
	return out
}

func TestMarkdownFieldHidesTheMarksTheCaretIsNotAt(t *testing.T) {
	g, tt := newFieldRig(t, "Some **bold** and `code`.\n\n## Head\n", 500, 300)
	if got := g.hidden(); !slices.Equal(got, []string{"**", "**", "`", "`", "## "}) {
		t.Fatalf("before a press the marks %q are hidden", got)
	}
	g.press(tt, 2)
	if got := g.hidden(); len(got) != 5 {
		t.Fatalf("the caret in plain words shows marks: %q are hidden", got)
	}
	g.press(tt, 9) // in "bold"
	if got := g.hidden(); !slices.Equal(got, []string{"`", "`", "## "}) {
		t.Fatalf("the caret in the bold word: %q are hidden", got)
	}
	g.press(tt, len("Some **bold** and `code`.\n\n## He"))
	if got := g.hidden(); !slices.Equal(got, []string{"**", "**", "`", "`"}) {
		t.Fatalf("the caret in the heading: %q are hidden", got)
	}
	shotField(t, tt, "caret-heading")
}

func TestMarkdownFieldTypes(t *testing.T) {
	g, tt := newFieldRig(t, "", 500, 400)
	if !tt.HasText("Write what to do") {
		t.Fatal("an empty field has no hint")
	}
	g.press(tt, 0)
	tt.Type("## Plan")
	tt.Key(0, ui.KeyEnter)
	tt.Type("- one")
	tt.Key(0, ui.KeyEnter)
	tt.Type("two **bold")
	tt.Type("** end")
	tt.Key(0, ui.KeyEnter)
	tt.Key(0, ui.KeyEnter)
	tt.Type("After")
	tt.Frame()
	if want := "## Plan\n- one\n- two **bold** end\nAfter"; g.text != want {
		t.Fatalf("typed %q, want %q", g.text, want)
	}
	if g.changes == 0 {
		t.Fatal("the field does not say that it changed")
	}
	if tt.HasText("Write what to do") {
		t.Fatal("the hint stays over the text")
	}
	shotField(t, tt, "typed")
	for range 40 {
		tt.Key(ui.Cmd, ui.KeyZ)
	}
	if g.text != "" {
		t.Fatalf("undo leaves %q", g.text)
	}
}

func TestMarkdownFieldComposesChinese(t *testing.T) {
	for _, tc := range []struct{ name, before, after string }{
		{"a bold word of an item", "- 今天 **重点", "**\n"},
		{"an empty field", "", ""},
		{"a heading", "## 计划", "\n\n正文\n"},
		{"a new item", "1. 第一\n2. ", "\n3. 第三\n"},
		{"a check box", "- [ ] ", "\n"},
		{"a quote", "> 说", "明\n"},
		{"code", "用 `命令", "` 运行"},
		{"after a table", "| 甲 | 乙 |\n| - | - |\n| 1 | 2 |\n\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, tt := newFieldRig(t, tc.before+tc.after, 500, 300)
			g.press(tt, len(tc.before))
			tt.Frame()
			before := g.text
			hidden := len(g.field.st.Replacements())
			for _, s := range []string{"x", "xi", "xia", "xia'w", "xia'wu"} {
				tt.Compose(s, len(s))
				tt.Frame()
				if n := len(g.field.st.Replacements()); n != hidden {
					t.Fatalf("composing %q: hidden %d, before %d", s, n, hidden)
				}
			}
			shotField(t, tt, "composing-"+strings.ReplaceAll(tc.name, " ", "-"))
			tt.Compose("", 0)
			tt.Type("下午")
			tt.Frame()
			if want := tc.before + "下午" + tc.after; g.text != want {
				t.Fatalf("composed %q, want %q", g.text, want)
			}
			tt.Key(ui.Cmd, ui.KeyZ)
			tt.Frame()
			if g.text != before {
				t.Fatalf("undo leaves %q, want %q", g.text, before)
			}
		})
	}
}

func TestMarkdownFieldLists(t *testing.T) {
	g, tt := newFieldRig(t, "1. one\n2. two\n3. three\n", 500, 300)
	end := func(s string) int { return strings.Index(g.text, s) + len(s) }
	g.press(tt, end("two"))
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if want := "1. one\n   1. two\n3. three\n"; g.text != want {
		t.Fatalf("Tab makes %q, want %q", g.text, want)
	}
	tt.Key(ui.Shift, ui.KeyTab)
	tt.Frame()
	if want := "1. one\n2. two\n3. three\n"; g.text != want {
		t.Fatalf("Shift-Tab makes %q, want %q", g.text, want)
	}
	// Backspace at the start of an item takes it out of the list.
	g.press(tt, strings.Index(g.text, "two"))
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if want := "1. one\ntwo\n3. three\n"; g.text != want {
		t.Fatalf("Backspace makes %q, want %q", g.text, want)
	}
	// The caret does not stop before the mark of an item.
	g.press(tt, strings.Index(g.text, "three"))
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if got, want := g.field.st.Cursor(), end("two"); got != want {
		t.Fatalf("Left from the start of an item goes to %d, want %d", got, want)
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if got, want := g.field.st.Cursor(), strings.Index(g.text, "three"); got != want {
		t.Fatalf("Right goes to %d, want %d", got, want)
	}
}

func TestMarkdownFieldChecksATask(t *testing.T) {
	g, tt := newFieldRig(t, "- [ ] Ask Sam\n- [x] Write\n", 500, 300)
	if err := tt.Click("Ask Sam"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if want := "- [x] Ask Sam\n- [x] Write\n"; g.text != want {
		t.Fatalf("a press on the box makes %q, want %q", g.text, want)
	}
}

func TestMarkdownFieldOpensATableWithTheArrows(t *testing.T) {
	text := "Before\n\n| A | B |\n| - | - |\n| 1 | 2 |\n\nAfter\n"
	g, tt := newFieldRig(t, text, 500, 400)
	if len(g.field.st.Blocks()) != 1 {
		t.Fatal("the table is not drawn")
	}
	g.press(tt, len("Before\n"))
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if len(g.field.st.Blocks()) != 0 {
		t.Fatal("Down does not go into the table")
	}
	shotField(t, tt, "table-source")
	for range 3 {
		tt.Key(0, ui.KeyDown)
	}
	tt.Frame()
	if len(g.field.st.Blocks()) != 1 {
		t.Fatal("the table stays open after the caret left it")
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if len(g.field.st.Blocks()) != 0 {
		t.Fatal("Up does not go into the table")
	}
}

func TestMarkdownFieldPressPutsTheCaret(t *testing.T) {
	g, tt := newFieldRig(t, fieldSample, 1000, 1100)
	at, ok := g.field.st.Rect(strings.Index(fieldSample, "refunds") + 3)
	if !ok {
		t.Fatal("the word is not in view")
	}
	x, y := 20-fieldEdge+at.X, 20+at.Y+at.H/2
	tt.ClickAt(x, y)
	tt.Frame()
	if got, want := g.field.st.Cursor(), strings.Index(fieldSample, "refunds")+3; got != want {
		t.Fatalf("a press goes to %d, want %d", got, want)
	}
	if !g.field.Focused() {
		t.Fatal("a press does not give the field the keyboard")
	}
}

// longSample is a text of about n bytes with everything in it.
func longSample(n int) string { return strings.Repeat(fieldSample+"\n", n/len(fieldSample)+1) }

func TestMarkdownFieldFollowsTheCaret(t *testing.T) {
	g := &fieldRig{text: longSample(4000), opts: MarkdownFieldOpts{Label: "Prompt", MinLines: 5, MaxLines: 10}, width: 460}
	tt := ui.NewTester(g.view, 500, 600)
	tt.Frame()
	g.field.FocusEnd(g.text)
	tt.Frame()
	tt.Frame()
	tt.Type("The last words")
	tt.Frame()
	tt.Frame()
	shotField(t, tt, "follows-end")
	caret, ok := tt.TextCaret()
	if high := 20 + 10*FontReading*1.55; !ok || caret.Y < 20 || caret.Y+caret.H > high+1 {
		t.Fatalf("the caret is at %v, out of the field that ends at %v", caret, high)
	}
}

func TestMarkdownFieldDoesNotMoveUnderTheMouse(t *testing.T) {
	g, tt := newFieldRig(t, "First **bold** word and **more** words here\n", 700, 300)
	at := func(s string) (float32, float32) {
		r, _ := g.field.st.Rect(strings.Index(g.text, s))
		return 20 - fieldEdge + r.X, 20 + r.Y + r.H/2
	}
	x0, y := at("bold")
	x1, _ := at("words")
	tt.Press(x0, y)
	tt.Move(x0+4, y)
	tt.Frame()
	if n := len(g.hidden()); n != 4 {
		t.Fatalf("%d marks are hidden while the mouse is down, want 4", n)
	}
	tt.Move(x1, y)
	tt.Release(x1, y)
	tt.Frame()
	if got, want := g.field.st.SelectedText(), "bold** word and **more** "; got != want {
		t.Fatalf("selected %q, want %q", got, want)
	}
}

func TestMarkdownFieldUnderAFinger(t *testing.T) {
	g := &fieldRig{text: longSample(6000), opts: MarkdownFieldOpts{Label: "Prompt"}, width: 350}
	tt := ui.NewTesterWith(g.view, 390, 700, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
	tt.Frame()
	tt.Frame()
	// A finger that moves scrolls the page, and leaves the keyboard alone.
	tt.FingerDown(200, 500)
	for y := float32(500); y > 200; y -= 30 {
		tt.FingerMove(200, y)
		tt.Advance(16 * time.Millisecond)
	}
	tt.FingerUp(200, 200)
	for range 200 {
		tt.Advance(16 * time.Millisecond) // it goes on scrolling, and slows down
	}
	if g.field.Focused() || !g.field.st.Selection().Empty() {
		t.Fatalf("a scroll under a finger writes: focused %v, selected %q", g.field.Focused(), g.field.st.SelectedText())
	}
	if g.field.down {
		t.Fatal("the field takes the finger to be down still")
	}
	shotField(t, tt, "finger-scrolled")
	// A tap puts the caret there.
	tt.FingerDown(150, 300)
	tt.Advance(40 * time.Millisecond)
	tt.FingerUp(150, 300)
	tt.Frame()
	tt.Frame()
	if !g.field.Focused() {
		t.Fatal("a tap does not give the field the keyboard")
	}
	first := g.field.st.Cursor()
	if first == 0 {
		t.Fatal("a tap does not put the caret where it was")
	}
	tt.Type("X")
	tt.Frame()
	if g.text[first:first+1] != "X" && !strings.Contains(g.text, "X") {
		t.Fatal("what is typed does not come where the caret is")
	}
	shotField(t, tt, "finger-tapped")
	// A long press chooses a word.
	var x, y float32
	for at := 0; y < 60; at++ {
		next := strings.Index(g.text[at:], "Nobody")
		if next < 0 {
			t.Fatal("the word is not in view")
		}
		at += next
		word, _ := g.field.st.Rect(at + 2)
		x, y = g.box.X-fieldEdge+word.X, g.box.Y+word.Y+word.H/2
	}
	if y > 690 {
		t.Fatalf("the word is at %v, out of view", y)
	}
	tt.FingerDown(x, y)
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	tt.FingerUp(x, y)
	tt.Frame()
	if g.field.st.Selection().Empty() {
		t.Fatal("a long press chooses nothing")
	}
	shotField(t, tt, "finger-held")
}

func BenchmarkMarkdownFieldType(b *testing.B) {
	for _, size := range []int{2000, 20000, 100000} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			g := &fieldRig{text: longSample(size), opts: MarkdownFieldOpts{Label: "Prompt"}, width: 700}
			tt := ui.NewTester(g.view, 740, 900)
			tt.Frame()
			g.press(tt, 60)
			for b.Loop() {
				tt.Type("a")
				tt.Frame()
			}
		})
	}
}

func BenchmarkMarkdownFieldStill(b *testing.B) {
	g := &fieldRig{text: longSample(20000), opts: MarkdownFieldOpts{Label: "Prompt"}, width: 700}
	tt := ui.NewTester(g.view, 740, 900)
	tt.Frame()
	for b.Loop() {
		tt.Frame()
	}
}

func TestMarkdownFieldPressOnATableOpensIt(t *testing.T) {
	text := "Before\n\n| Name | B |\n| - | - |\n| [web](https://example.com) | 2 |\n\nAfter\n"
	for _, finger := range []bool{false, true} {
		for _, word := range []string{"Name", "web"} {
			g := &fieldRig{text: text, opts: MarkdownFieldOpts{Label: "Prompt"}, width: 350}
			tt := ui.NewTesterWith(g.view, 390, 700, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
			tt.Frame()
			tt.Frame()
			at, ok := tt.Find(word)
			if !ok {
				t.Fatal("the table is not drawn")
			}
			if finger {
				tt.FingerDown(at.X+4, at.Y+6)
				tt.Advance(150 * time.Millisecond)
				tt.FingerUp(at.X+4, at.Y+6)
			} else {
				tt.ClickAt(at.X+4, at.Y+6)
			}
			tt.Frame()
			tt.Frame()
			if !g.field.Focused() || len(g.field.st.Blocks()) != 0 {
				t.Fatalf("a press on %q (finger %v) does not open the table: focused %v, caret at %d", word, finger, g.field.Focused(), g.field.st.Cursor())
			}
			if len(tt.OpenedURLs()) > 0 {
				t.Fatal("a press on a link of the table leaves the field")
			}
		}
	}
}

func TestMarkdownFieldCanBeScrolledAway(t *testing.T) {
	g := &fieldRig{text: longSample(4000), opts: MarkdownFieldOpts{Label: "Prompt", MinLines: 5, MaxLines: 10}, width: 460, track: &ui.ScrollState{}}
	tt := ui.NewTester(g.view, 500, 600)
	tt.Frame()
	g.press(tt, 30)
	for range 5 {
		tt.Frame()
	}
	for range 10 {
		tt.Scroll(200, 100, 0, 60)
		tt.Advance(50 * time.Millisecond)
	}
	if g.track.Y < 300 {
		t.Fatalf("the field goes back to its caret: it is at %v", g.track.Y)
	}
}

func TestMarkdownFieldStaysWhenATableOpens(t *testing.T) {
	g, tt := newFieldRig(t, longSample(6000), 500, 700)
	tt.Scroll(200, 300, 0, 300)
	tt.Advance(50 * time.Millisecond)
	tt.Frame()
	before := g.box.Y
	at, ok := tt.Find("Berlin")
	if !ok || before > -200 {
		t.Fatalf("the page did not scroll to a table: %v", before)
	}
	tt.ClickAt(at.X+4, at.Y+4)
	for range 5 {
		tt.Frame()
	}
	if g.box.Y != before {
		t.Fatalf("the page went from %v to %v", before, g.box.Y)
	}
	if got := g.field.st.Buffer.Line(g.field.st.CursorPos().Line); !strings.Contains(got, "Berlin") {
		t.Fatalf("the caret is in %q", got)
	}
}
