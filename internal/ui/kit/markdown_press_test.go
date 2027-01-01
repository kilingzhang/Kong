package kit

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// TestMarkdownFieldOpensAtThePress reads a long text and presses words all over
// it: the field opens with the caret in the word, which stays under the pointer.
func TestMarkdownFieldOpensAtThePress(t *testing.T) {
	var b strings.Builder
	b.WriteString("\n\n")
	for i := range 12 {
		fmt.Fprintf(&b, "## Part%d\n\nA paragraph that is long enough to need more than one row of the page it stands on, with **bold%d** near its end.\n\n- first%d\n- second%d, which is long enough as well to go on in a second row of the list, up to tail%d\n\n", i, i, i, i, i)
		fmt.Fprintf(&b, "| Name | Count |\n| - | - |\n| row%d | 1 |\n\n> quote%d\n\n```sh\necho code%d\n```\n\n", i, i, i)
	}
	text := b.String()
	for _, finger := range []bool{false, true} {
		for i, word := range []string{"Part0", "bold1", "second2", "tail2", "quote4", "Part6", "bold7", "tail9", "first11", "quote11"} {
			var (
				field   MarkdownField
				press   MarkdownPress
				scroll  ui.ScrollState
				reading = true
				value   = text
			)
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Scroll(c).Fill().TrackScroll(&scroll).Children(func() {
					ui.Column(c).FillWidth().Padding(20, 30, 400, 30).Children(func() {
						if !reading {
							ui.Column(c.Key("write")).FillWidth().Padding(9, 10).Children(func() { field.Render(c, &value, MarkdownFieldOpts{Label: "Text"}) })
							if d := field.Shift(); d != 0 {
								scroll.Y += d
							}
							return
						}
						box := ui.Column(c.Key("read")).FillWidth().Padding(0, 10)
						press.Watch(box)
						var o markdown.Options
						press.Options(&o)
						box.Children(func() {
							if press.Clicked(markdown.View(c, strings.TrimSpace(value), &o)) {
								reading = false
								field.FocusPress(value, &press)
								c.Invalidate()
							}
						})
					})
				})
			}, 560, 600)
			tt.Frame()
			find := func() (ui.Rect, bool) {
				for _, shown := range tt.Texts() {
					if strings.Contains(shown, word) {
						return tt.Find(shown)
					}
				}
				return ui.Rect{}, false
			}
			at, ok := find()
			for try := 0; !ok && try < 40; try++ {
				scroll.Y += 300
				tt.Frame()
				at, ok = find()
			}
			if !ok {
				t.Fatalf("%q does not show", word)
			}
			scroll.Y = max(0, scroll.Y+at.Y-280)
			tt.Frame()
			tt.Frame()
			at, _ = find()
			src := strings.Index(text, word)
			from := strings.LastIndex(text[:src], "\n") + 1
			line, _, _ := strings.Cut(text[from:], "\n")
			// The words named are at the end of what shows, on its last row.
			x, y, end := at.X+12, at.Y+at.H-9, i%2 == 1 && !strings.HasPrefix(word, "bold")
			if end { // past the end of the row, still in the box
				x = 520
			}
			if finger {
				tt.FingerDown(x, y)
				tt.Advance(100 * time.Millisecond)
				tt.FingerUp(x, y)
			} else {
				tt.ClickAt(x, y)
			}
			for range 10 {
				tt.Advance(16 * time.Millisecond)
				tt.Frame()
			}
			if reading || !field.Focused() {
				t.Fatalf("a press on %q (finger %v) opens nothing: reading %v, focused %v, landing %v", word, finger, reading, field.Focused(), field.landing != nil)
			}
			cur := field.st.Cursor()
			if cur < from || cur > from+len(line) {
				t.Errorf("a press on %q (finger %v) puts the caret at %q", word, finger, text[max(0, cur-20):min(len(text), cur+20)])
			}
			if end && cur != from+len(line) {
				t.Errorf("a press after %q (finger %v) puts the caret at %q", word, finger, text[from:cur])
			}
			if len(line) > 60 && cur < from+len(line)/2 {
				t.Errorf("a press on the last row of %q (finger %v) puts the caret at %q", word, finger, text[from:cur])
			}
			caret, _ := field.st.Rect(cur)
			if got := 20 + 9 + caret.Y + caret.H/2 - scroll.Y; got < y-14 || got > y+14 {
				t.Errorf("%q was pressed at %.0f and is at %.0f (finger %v), scrolled %.0f", word, y, got, finger, scroll.Y)
			}
		}
	}
}

// TestMarkdownPressLeavesWhatIsNoClick drags over the text, lets go of what was
// selected, and presses a link, a check box and code: none of it is a click on
// the words, as the one after them is.
func TestMarkdownPressLeavesWhatIsNoClick(t *testing.T) {
	const text = "Some words to read\n\n- [ ] buy milk\n\n[the board](https://example.com)\n\n```sh\ngh pr list\n```\n"
	var (
		press         MarkdownPress
		clicks, links int
		ticks         []int
		selected      []ui.SelectedText
	)
	tt := ui.NewTester(func(c *ui.Context) {
		box := ui.Column(c).FillWidth().Padding(20)
		press.Watch(box)
		o := markdown.Options{OnLink: func(string) { links++ }, OnTask: func(line int, _ bool) { ticks = append(ticks, line) }}
		press.Options(&o)
		box.Children(func() {
			view := markdown.View(c, text, &o)
			selected = view.SelectedTexts()
			if press.Clicked(view) {
				clicks++
			}
		})
	}, 500, 400)
	tt.Frame()
	click := func(x, y float32) {
		tt.Advance(time.Second) // each is a click of its own
		tt.ClickAt(x, y)
		tt.Frame()
		tt.Frame()
	}
	words, _ := tt.Find("Some words to read")
	x, y := words.X+4, words.Y+words.H/2
	tt.Press(x, y)
	tt.Move(x+80, y)
	tt.Release(x+80, y)
	tt.Frame()
	tt.Frame()
	if len(selected) == 0 || clicks != 0 {
		t.Fatalf("dragging over words selects %v and is %d clicks", selected, clicks)
	}
	click(x, y)
	if len(selected) != 0 || clicks != 0 {
		t.Fatalf("a click with words selected leaves %v and is %d clicks", selected, clicks)
	}
	box, _ := tt.AccessByRole(ui.RoleCheckBox, "")
	click(box.Bounds.X+5, box.Bounds.Y+5)
	link, _ := tt.AccessByRole(ui.RoleLink, "")
	click(link.Bounds.X+10, link.Bounds.Y+8)
	code, _ := tt.Find("gh pr list")
	click(code.X+10, code.Y+8)
	if clicks != 0 || links != 1 || len(ticks) != 1 || ticks[0] != 3 {
		t.Fatalf("%d clicks, %d links, ticks on lines %v", clicks, links, ticks)
	}
	if click(x, y); clicks != 1 {
		t.Fatalf("a click on the words counts %d", clicks)
	}
}
