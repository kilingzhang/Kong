package kit

import "github.com/egoist/mygo/ui"

// FillScrollViewWidth keeps content inside a horizontally scrolling view at
// least as wide as the view itself. MinWidthPercent cannot do this: the
// scrolled axis has no known parent width, so MyGo ignores the percentage and
// short rows (diff lines, table rows, composer chips) stop where their text
// ends instead of spanning the view. The view's width comes from the previous
// layout; MyGo rebuilds when it changes, so the first settled frame is right.
func FillScrollViewWidth(content, scroll ui.Element) ui.Element {
	if w := scroll.LayoutBounds().W; w > 0 {
		content.MinWidth(w)
	}
	return content
}

// SettleAfterResize builds the window once more after its size or its safe area
// changed. What fits its content to the size a part had in the last frame
// (LayoutBounds) would keep the fit of the old size until something else moves:
// a phone turned on its side stood with buttons cut off or on one another.
func SettleAfterResize(c *ui.Context) {
	type settled struct{}
	w, h := c.Size()
	top, right, bottom, left := c.SafeArea()
	now := [...]float32{w, h, top, right, bottom, left}
	last := ui.Local(c.Root(), settled{}, func() [6]float32 { return now })
	if *last != now {
		*last = now
		c.AnimationFrame()
	}
}
