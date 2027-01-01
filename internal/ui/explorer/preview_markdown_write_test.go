package explorer

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// rest lets a view that was changed come to rest.
func (w *window) rest() {
	w.again()
	for range 12 {
		w.Advance(30 * time.Millisecond)
		w.Frame()
	}
}

// TestAMarkdownFileIsWrittenWhereItIsRead changes a file in its rendered view,
// saves it with the keyboard, and undoes the change in the source.
func TestAMarkdownFileIsWrittenWhereItIsRead(t *testing.T) {
	const text = "---\ntitle: Notes\n---\n\n# Notes\n\nRead the **docs** first.\n\n- one\n- two\n\n| Name | Count |\n| - | - |\n| Berlin | 2 |\n"
	p := newPreviewTest(t)
	p.h.put("/repo/a.md", text)
	p.open("/repo/a.md")
	tt := p.window(760, 620)
	tt.rest()
	tt.click(p.h.Tx().FilePreviewEdit())
	tt.rest()
	if !p.fp.edit.editing || !p.fp.previewModeActive() || !tt.HasText("Berlin") {
		t.Fatalf("Edit leaves the rendered view: %q", tt.Texts())
	}
	field, ok := tt.AccessByRole(ui.RoleTextField, "a.md")
	if !ok || field.Focused {
		t.Fatalf("the field: found %v, focused %v", ok, field.Focused)
	}
	// A press below the text goes on at its end.
	tt.ClickAt(ui.Point{X: field.Bounds.X + field.Bounds.W/2, Y: field.Bounds.Y + field.Bounds.H - 6})
	tt.rest()
	tt.Type("\nThe **end**")
	tt.rest()
	const typed = text + "\nThe **end**"
	if got := p.fp.edState.Buffer.String(); got != typed || !p.fp.isDirty() {
		t.Fatalf("typed %q, dirty %v", got, p.fp.isDirty())
	}
	tt.Key(ui.Cmd, ui.KeyS)
	tt.rest()
	if got := p.h.file("/repo/a.md"); got != typed || p.fp.isDirty() || !p.fp.edit.editing {
		t.Fatalf("saved %q, dirty %v, editing %v", got, p.fp.isDirty(), p.fp.edit.editing)
	}

	tt.click(p.h.Tx().FilePreviewModeSource())
	tt.rest()
	if !p.fp.showingSourceText() || !p.fp.edit.editing || p.fp.mdView.writing.Colors(p.fp.edState.Buffer) {
		t.Fatal("the source is not as it is elsewhere")
	}
	p.fp.edState.Buffer.Undo()
	tt.rest()
	if got := p.fp.edState.Buffer.String(); got == typed || !strings.HasPrefix(got, "---\ntitle") {
		t.Fatalf("undo in the source leaves %q", got)
	}
	tt.click(p.h.Tx().FilePreviewModeRendered())
	tt.rest()
	if !p.fp.writesFormatted() {
		t.Fatal("the rendered view does not go on with the edit")
	}
	p.fp.discardEdit(p.ex)
	tt.rest()
	if p.fp.edit.editing || !p.fp.previewModeActive() || !tt.HasText("The end") {
		t.Fatalf("after it reads %q", tt.Texts())
	}
}

// TestALongMarkdownFileGoesOnWhereItWasRead opens Edit in the middle of a file,
// and one that is too long to be written formatted.
func TestALongMarkdownFileGoesOnWhereItWasRead(t *testing.T) {
	text := func(parts int) string {
		var b strings.Builder
		for i := range parts {
			fmt.Fprintf(&b, "## Part %d\n\nSome words about part %d that take more than one row of the page once it is as narrow as this one is here.\n\n- a\n- b\n\n", i, i)
		}
		return b.String()
	}
	p := newPreviewTest(t)
	p.h.put("/repo/a.md", text(60))
	p.h.put("/repo/long.md", text(1200))
	p.open("/repo/a.md")
	tt := p.window(500, 500)
	tt.rest()
	at := p.fp.mdView.mdScroll
	tt.set(func() { at.ScrollTo(0, at.MaxY()/2) })
	tt.rest()
	tt.click(p.h.Tx().FilePreviewEdit())
	tt.rest()
	field, _ := tt.AccessByRole(ui.RoleTextField, "a.md")
	tt.ClickAt(ui.Point{X: field.Bounds.X + 40, Y: 250})
	tt.rest()
	tt.Type("HERE")
	got := p.fp.edState.Buffer.String()
	if part := strings.Count(got[:max(0, strings.Index(got, "HERE"))], "## Part"); part < 26 || part > 35 {
		t.Errorf("from the middle of 60 parts it writes in part %d", part)
	}
	item := parseMarkdownOutline(p.fp.markdownPreviewText())[5]
	p.fp.goToHeading(item)
	tt.rest()
	tt.Type("X")
	if got := p.fp.edState.Buffer.Line(item.line - 1); got != "X## Part 5" && got != "## XPart 5" {
		t.Errorf("a heading picked in the outline leads to %q", got)
	}

	p.open("/repo/long.md")
	tt.rest()
	tt.click(p.h.Tx().FilePreviewEdit())
	tt.rest()
	if !p.fp.edit.editing || !p.fp.showingSourceText() {
		t.Error("a file that is too long for it is written formatted")
	}
}
