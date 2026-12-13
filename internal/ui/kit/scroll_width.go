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
