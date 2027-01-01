package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// NearRows draws rows inside a page that scrolls as a whole, gap apart, each a
// part with a key of its own (live.Each). Those near what shows of the page are
// made; most of them are high high. The highlight of ApplySharedSelectionMatch may
// be in one of them.
func NearRows[T any, K comparable](items func() []T, key func(T) K, high, gap float32, row func(key K, item func() T)) *ui.ListElement[K, K] {
	var list *holder
	el := live.Rows(items, key, func(k K, item func() T, r ui.ListRow) {
		holding.With(holds(r.Element(), list), func() { row(k, item) })
	})
	list = holds(el.Element, holding.Value())
	el.MadeWhileShown(func(K) bool { return true }).EstimatedRowHeight(high+gap).RowStyle(s.PaddingBottom(gap)).
		Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Overflow(s.Visible), s.MarginBottom(-gap))
	el.Passive()
	return el
}
