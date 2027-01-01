package kit

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// Reveal is a place in a column for content that comes and goes, there while
// shown tells. It opens up to the content's height, follows it as it changes,
// and closes behind it, through no more of it than the view around can show, and
// what stands around it moves along: with
// ApplyCollapseTransition the layout has its final size at once. It returns
// whether it is on its way.
func Reveal(key any, still bool, shown func() bool, content func()) func() bool {
	return RevealWhile(key, func() bool { return !still }, shown, content)
}

// RevealWhile is Reveal that moves only while moves holds: around text that is
// still being written, which grows by itself, it follows at once.
func RevealWhile(key any, moves, shown func() bool, content func()) func() bool {
	slot := ui.Column().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true))
	fill := func(el ui.Element, children func()) { el.Children(children) }
	if holding.Value() != nil {
		fill = func(el ui.Element, children func()) { HoldSelection(el, children) }
	}
	inside := func() {
		fill(ui.Column().Key("in").Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true)), func() { live.Show(shown, content) })
	}
	way := slot.Transitioning()
	slot.Style(
		s.When(live.Of(moves), ui.Animate(&ui.Transition{Animation: MotionDisclosureAnimForMode(MotionContextMode()), Height: true, AtWidth: true, InView: true})),
		s.When(way.Get, s.Overflow(s.ClipY)),
	)
	fill(slot, inside)
	return way.Get
}

// FadesOut lets el go softly in a Reveal that closes behind it.
func FadesOut(el ui.Element, still bool) {
	if still {
		return
	}
	el.Style(ui.Animate(&ui.Transition{Animation: MotionInstantDrag, ExitDuration: 120 * time.Millisecond, ExitEase: ui.EaseOut}), s.Exit(s.Opacity(0)))
}
