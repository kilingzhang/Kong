package bots

import "github.com/egoist/mygo/ui"

// caretFollow scrolls a page along with the caret of a text area that shows
// all its lines and so has nothing to scroll itself.
type caretFollow struct {
	caret, length int
	viewH         float32
	// top and bottom are the caret's line in the area, as it was last drawn.
	top, bottom float32
	// frames counts how often the page still looks for the caret: the place of
	// a line that was just typed is known once it is drawn.
	frames int
}

// follow keeps the caret in view after it moved, or after the page got another
// height, as it does when the keyboard of a phone opens. The user can scroll
// away from it.
func (f *caretFollow) follow(c *ui.Context, area ui.Element, text string, scroll *ui.ScrollState, view ui.Rect) {
	runes := []rune(text)
	_, caret := area.TextAnchorCaret()
	if caret != f.caret || len(runes) != f.length || view.H != f.viewH {
		f.caret, f.length, f.viewH, f.frames = caret, len(runes), view.H, 3
	}
	box := area.LayoutBounds()
	if !area.Focused() || view.H <= 0 || box.H <= 0 {
		f.frames = 0
	}
	if f.frames == 0 {
		return
	}
	area.Draw(func(_ *ui.Painter, box ui.Rect) { f.top, f.bottom = caretLine(area, box, runes, caret) })
	f.frames--
	c.Invalidate()
	if f.frames == 2 {
		return // not drawn yet
	}
	// Some room, so that the caret does not stick to the edge.
	const room = 24
	top, bottom := box.Y+f.top-room-view.Y, box.Y+f.bottom+room-view.Y-view.H
	switch {
	case bottom > 0:
		scroll.Y += bottom
	case top < 0:
		scroll.Y = max(scroll.Y+top, 0)
	}
}

// caretLine is the top and the bottom of the line the caret is on, from the
// top of the area. An empty line has no place of its own: it is counted from
// the text above it.
func caretLine(area ui.Element, box ui.Rect, text []rune, caret int) (top, bottom float32) {
	lines := float32(0)
	for i := min(caret, len(text)); i > 0; i-- {
		if rects := area.TextRangeRects(i-1, i); len(rects) > 0 {
			r := rects[len(rects)-1]
			top = r.Y - box.Y + lines*r.H
			return top, top + r.H
		}
		if text[i-1] == '\n' {
			lines++
		}
	}
	return 0, 0
}
