package kit

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/live"
)

const (
	// BackSwipeEdge is how far from the screen's left edge a swipe that goes
	// back from the edge alone may start.
	BackSwipeEdge = float32(28)
	// backSwipeStrip is the width of the strip BackSwipeStrip lays over
	// content that would keep the finger to itself.
	backSwipeStrip = float32(16)
	// backSwipeNarrowStrip is that beside buttons, which keep their taps.
	backSwipeNarrowStrip = float32(10)
	// PageBelowShift is how far to the left the page beneath stands while the
	// page over it covers it, of the width, as in the system's own pages.
	PageBelowShift = float32(0.30)
	// BackSwipeShade is how dark that page is then.
	BackSwipeShade = float32(0.18)
	// backSwipeLeft is how much of the page is out of sight, thrown by a finger,
	// as it has left. The page after this one is in a little later: what covers
	// the screen shows its place.
	backSwipeLeft, nextPageIn = float32(0.95), float32(0.985)
)

// BackSwipe is a finger's swipe to the right that leaves a page for the one
// its Back button leads to. It starts anywhere on the page, the header
// included, as in the system's own Settings: a control that says so (DragAxis) keeps
// its drags, and what scrolls sideways does until it stands at its end. While
// the keyboard is up it starts at the left edge alone, so that dragging in the
// text being typed never leaves the page.
type BackSwipe struct {
	// Edge, when set, is how far from the left edge the swipe may start at
	// most, on a page whose content is there to be dragged, as another
	// computer's screen or a drawing. Top is where its header ends.
	Edge float32
	Top  float32
	// Only, when set, tells of a place of the page whether a swipe may start
	// there at all as things stand.
	Only func(x, y float32) bool
	// Back goes to the page before, once this one is out of sight. If it does
	// not, the page comes back.
	Back func()
	// Next, when set, goes to the page after this one, which a swipe to the left
	// brings in from anywhere too. Leads, when set, tells whether there is one.
	Next  func()
	Leads func() bool
}

// Swiped is where a finger has a page.
type Swiped struct {
	at    ui.Signal[ui.Point]
	width func() float32
	// Held tells that the finger is on it.
	Held ui.Signal[bool]
}

// X is how far to the right it is, or to the left while it is negative.
func (sw *Swiped) X() float32 { return sw.at.Get().X }

// Gone is how much of it is out of sight to the right, from 0 to 1.
func (sw *Swiped) Gone() float32 { return max(0, min(1, sw.X()/sw.width())) }

// Follow has page follow a finger. A mouse, whose press belongs to what is under
// it, moves nothing.
func (b BackSwipe) Follow(page ui.Element) *Swiped {
	size := page.Size()
	sw := &Swiped{width: func() float32 { return max(1, size.Get().Width) }}
	if HasTouchPointer() {
		b.drag(page, sw)
	}
	return sw
}

// FollowEdge has a page as wide as the window dragged by edge, a strip at its
// left edge or its header, which stays where it is. The caller moves the page.
func (b BackSwipe) FollowEdge(edge ui.Element) *Swiped {
	c := ui.Current()
	sw := &Swiped{width: func() float32 { return max(1, c.Size().Get().Width) }}
	b.drag(edge, sw)
	edge.Style(s.Dynamic(func() s.Attr { return s.X(-sw.X()) }))
	return sw
}

// FollowOver has a page in the middle of a window it does not fill, as a dialog's
// panel on its backdrop, follow a finger that goes down anywhere on the two.
func (b BackSwipe) FollowOver(backdrop, panel ui.Element) *Swiped {
	if !HasTouchPointer() {
		return b.Follow(panel)
	}
	sw := b.FollowEdge(backdrop)
	panel.Style(s.Dynamic(func() s.Attr { return s.X(sw.X()) }))
	return sw
}

func (b BackSwipe) drag(source ui.Element, sw *Swiped) {
	c := ui.Current()
	offset, room := ui.NewSignal(ui.Point{}), &ui.Rect{}
	leads := func() bool { return b.Next != nil && (b.Leads == nil || b.Leads()) }
	ui.Watch(func() ui.Rect {
		w := sw.width()
		if live.Of(leads)() {
			return ui.Rect{X: -w, W: 2 * w}
		}
		return ui.Rect{W: w}
	}, func(r, _ ui.Rect) { *room = r })
	anim := MotionInstantDrag
	if !MotionContextDisabled() {
		anim = MotionNavPushAnimForMode(MotionContextMode())
	}
	source.Draggable(offset, ui.DraggableOptions{
		Axis: s.Horizontal, Bounds: room, Rigid: true, Animation: anim, Dragging: &sw.Held, Shown: &sw.at,
		Where: func(x, y float32) bool {
			in := c.SafeArea().Peek()
			switch {
			case b.Only != nil && !b.Only(x, y):
				return false
			case b.Edge > 0:
				return y >= b.Top && x <= in.Left+b.Edge
			case in.Bottom >= KeyboardIMEThreshold:
				return x <= in.Left+BackSwipeEdge
			}
			return true
		},
		Snap: func(at ui.Point) ui.Point {
			return ui.Nearest(ui.Point{}, ui.Point{X: room.X}, ui.Point{X: room.X + room.W})(at)
		},
	})
	ui.Watch(func() int {
		w, to, at := sw.width(), offset.Get().X, sw.X()
		switch {
		case sw.Held.Get():
		case to >= w*0.5 && at >= w*backSwipeLeft:
			return 1
		case to <= -w*0.5 && at <= -w*nextPageIn:
			return -1
		}
		return 0
	}, func(way, _ int) {
		switch {
		case way > 0 && b.Back != nil:
			b.Back()
		case way < 0:
			b.Next()
		default:
			return
		}
		live.Changed()
		c.Post(func() { offset.Set(ui.Point{}) })
	})
}

// Beneath shows what a page that a finger has aside uncovers, on a lower ZIndex
// than the page's. under draws the page Back leads to, and is nil where that is
// already drawn beneath.
func (sw *Swiped) Beneath(under func()) {
	all := s.Of(s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0))
	ui.Show(func() bool { return sw.X() > 0.5 }, func() {
		if under != nil {
			ui.Box().Style(all, s.Overflow(s.Clip), s.Dynamic(func() s.Attr { return s.TranslatePercent(-100*PageBelowShift*(1-sw.Gone()), 0) })).
				IgnoreInput(true).AccessHidden(true).Children(under)
		}
		ui.Box().Style(all, s.Dynamic(func() s.Attr { return s.Background(s.RGBA(0, 0, 0, BackSwipeShade*(1-sw.Gone()))) })).IgnoreInput(true)
	})
}

// SwipeLevels are the parts of a sheet or a page that one opens from the other,
// each in the place of the one before. A part comes in from the right over that,
// and goes back there with its Back button and with a swipe. In a dialog of a
// computer, where nothing is swiped, the parts take turns at once.
type SwipeLevels[K comparable] struct {
	// At tells the part to show, and From the one it was opened from, unless it
	// is the first.
	At   func() K
	From func(part K) (before K, ok bool)
	// Draw makes a part, and Header, when set, what stands above it. That stays
	// where it is while the parts move, but a finger may swipe on it too.
	Draw   func(part K)
	Header func(part K)
	// Back goes to the part before, as its Back button does.
	Back func()
	// Inset is how far a part reaches to both sides into the sheet's margins,
	// for it to leave whole, and Foot, when set, how far below its place. Gap
	// is between what Draw makes.
	Inset, Gap float32
	Foot       func() float32
	// Ground, when set, is the color of the parts, which then cover each other
	// as pages do. Without one they stand on the sheet's, which may be of glass.
	Ground s.Color
	// Over is how a page looks while it does not cover the one before it whole,
	// and Goes the pace at which it leaves. Both have a default.
	Over s.Attr
	Goes ui.Animation
	// Slides, when set, tells whether the change from one part to another moves.
	Slides func(from, to K) bool
	// Swipe, when set, is what a finger on a part does besides going back: where
	// it may start, and the page it brings in from the right. Moved hears how far
	// the finger has the part, to the left while x is negative: the part stays
	// where it is then, and Draw shows what comes in.
	Swipe func(part K) BackSwipe
	Moved func(part K, x float32)
	// Strip, when set, is where the strip at a part's left edge is with which a
	// mouse takes it back.
	Strip s.Attr
	// Rests, when set, tells whether one part has the place and nothing moves.
	Rests *ui.Signal[bool]
}

// swipeLevel is one part that shows, or is on its way.
type swipeLevel[K comparable] struct {
	part K
	// comes has it come in from the right, leaving go back there, and swept says
	// that a finger has taken it away.
	comes, swept bool
	leaving      ui.Signal[bool]
	// covers is how much of the part before is under it, from 0 to 1, and aside
	// how far a finger on the header has it to the right.
	covers, aside ui.Signal[float32]
}

// Show makes the parts, in a column that takes the room its parent has.
func (l SwipeLevels[K]) Show() {
	live.Else(&l.Foot, 0)
	moves := (UsesTouchControls() || IsPhoneWorkspace()) && !MotionContextDisabled()
	levels := new(ui.Signal[[]*swipeLevel[K]])
	ui.Watch(live.Of(l.At), func(part, _ K) { levels.Set(l.next(levels.Peek(), part, moves)) })
	if l.Rests != nil {
		ui.Watch(func() bool {
			all := levels.Get()
			last := all[len(all)-1]
			return !last.leaving.Get() && last.covers.Get() == 1
		}, func(rests, _ bool) { l.Rests.Set(rests) })
	}
	clip := s.Of()
	if l.Ground != (s.Color{}) {
		clip = s.Overflow(s.Clip)
	}
	if l.Header != nil {
		ui.DynamicOn(func() *swipeLevel[K] { return currentLevel(levels.Get()) }, l.header)
	}
	ui.Column().Style(clip, s.AlignSelf(s.Stretch), s.Grow(1), s.Shrink(1), s.MinWidth(0), s.MinHeight(0), s.Dynamic(func() s.Attr { return s.Margin(0, -l.Inset, -l.Foot(), -l.Inset) })).Children(func() {
		ui.For(levels, func(lv *swipeLevel[K]) *swipeLevel[K] { return lv }, func(lv *swipeLevel[K]) { l.level(lv, levels) })
	})
}

// next are the parts there are on the way from all to part.
func (l SwipeLevels[K]) next(all []*swipeLevel[K], part K, moves bool) []*swipeLevel[K] {
	way := []K{part}
	for at, ok := l.From(part); ok && !slices.Contains(way, at); at, ok = l.From(at) {
		way = append(way, at)
	}
	slices.Reverse(way)
	was := slices.DeleteFunc(slices.Clone(all), func(lv *swipeLevel[K]) bool { return lv.leaving.Peek() })
	if len(was) > 0 && l.Slides != nil {
		moves = moves && l.Slides(was[len(was)-1].part, part)
	}
	same := 0
	for same < min(len(was), len(way)) && was[same].part == way[same] {
		same++
	}
	now := slices.Clone(was[:same])
	for i, part := range way[same:] {
		if gone := slices.IndexFunc(all, func(lv *swipeLevel[K]) bool { return lv.part == part && lv.leaving.Peek() }); gone >= 0 && moves {
			all[gone].leaving.Set(false) // comes back from where it is
			now = append(now, all[gone])
			continue
		}
		now = append(now, &swipeLevel[K]{part: part, comes: moves && same > 0 && same == len(was) && i == len(way)-same-1})
	}
	if last := len(was) - 1; moves && same == len(way) && last >= same && !was[last].swept {
		was[last].leaving.Set(true)
		now = append(now, was[last])
	}
	return now
}

// currentLevel has the place: no other that stays is over it.
func currentLevel[K comparable](all []*swipeLevel[K]) *swipeLevel[K] {
	for _, lv := range slices.Backward(all) {
		if !lv.leaving.Get() {
			return lv
		}
	}
	return nil
}

func (l SwipeLevels[K]) header(lv *swipeLevel[K]) {
	if lv == nil {
		return
	}
	header := ui.Column().Style(s.AlignSelf(s.Stretch), s.NoShrink(true))
	if _, ok := l.From(lv.part); ok && HasTouchPointer() {
		held := l.swipe(lv).FollowEdge(header)
		ui.Watch(held.X, func(x, _ float32) { lv.aside.Set(x) })
	}
	header.Children(func() { l.Header(lv.part) })
}

// swipe is the finger's that takes lv away.
func (l SwipeLevels[K]) swipe(lv *swipeLevel[K]) (b BackSwipe) {
	if l.Swipe != nil {
		b = l.Swipe(lv.part)
	}
	b.Back = func() {
		lv.swept = true
		l.Back()
	}
	return b
}

func (l SwipeLevels[K]) level(lv *swipeLevel[K], levels *ui.Signal[[]*swipeLevel[K]]) {
	current := func() bool { return currentLevel(levels.Get()) == lv }
	shows := func() float32 {
		all := levels.Get()
		if at := slices.Index(all, lv) + 1; at > 0 && at < len(all) {
			return 1 - all[at].covers.Get()
		}
		return 1
	}
	paged := l.Ground != (s.Color{})
	in := ui.NewAnimated(BoolToFloat(!lv.comes), Sharing(MotionNavPushAnimForMode(MotionContextMode())))
	in.Set(1)
	goes := l.Goes
	if goes.Duration == 0 && goes.Spring == (ui.SpringOptions{}) {
		goes = ui.Animation{Duration: sheetLeaves, Ease: MotionEaseOut}
	}
	ui.Watch(lv.leaving.Get, func(leaving, was bool) {
		if leaving {
			in.Animate(0, goes)
		} else if was {
			in.Set(1)
		}
	})
	ui.Watch(func() bool { return lv.leaving.Get() && in.Get() <= 0.002 }, func(gone, _ bool) {
		if gone {
			levels.Update(func(all []*swipeLevel[K]) []*swipeLevel[K] {
				return slices.DeleteFunc(slices.Clone(all), func(o *swipeLevel[K]) bool { return o == lv })
			})
		}
	})
	at := func() float32 { return 0 }
	page := ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Shrink(1), s.MinWidth(0), s.MinHeight(0), s.Padding(0, l.Inset), s.Gap(l.Gap),
		s.When(func() bool { return !current() }, s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0)),
		s.Dynamic(func() s.Attr {
			if x := in.Get(); x < 1 {
				return s.TranslatePercent(100*(1-x), 0)
			}
			if x := lv.aside.Get(); x > 0 {
				return s.X(x)
			}
			if x := at(); x < 0 {
				return s.X(-x)
			}
			switch x := shows(); {
			case x < 1 && paged:
				return s.TranslatePercent(-100*PageBelowShift*(1-x), 0)
			case x < 1:
				// Cut off where the part over it begins, which has no ground of its own.
				return s.Of(s.TranslatePercent(-100*PageBelowShift*(1-x), 0), s.ClipInset(s.Inset{Right: 100 * (1 - PageBelowShift) * (1 - x), Percent: true}), s.Opacity(0.4+0.6*x))
			}
			return s.Attr{}
		})).IgnoreInput(func() bool { return !current() }).AccessHidden(func() bool { return !current() })
	gone, size := func() float32 { return 0 }, page.Size()
	_, over := l.From(lv.part)
	if over {
		sw := l.swipe(lv).Follow(page)
		at = sw.X
		gone = func() float32 { return max(sw.Gone(), min(1, lv.aside.Get()/max(1, size.Get().Width))) }
		if l.Moved != nil {
			ui.Watch(func() float32 { return at() + lv.aside.Get() }, func(x, _ float32) { l.Moved(lv.part, x) })
		}
	}
	ui.Watch(func() float32 { return min(1, in.Get()) * (1 - gone()) }, func(covers, _ float32) { lv.covers.Set(covers) })
	if paged {
		look := l.Over
		if look == (s.Attr{}) {
			look = s.Shadow(s.BoxShadow{X: -8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.22)})
		}
		page.Style(s.Background(l.Ground), s.When(func() bool { return over && lv.covers.Get() < 1 }, look))
	}
	page.Children(func() {
		ui.Show(func() bool { return current() || lv.leaving.Get() || shows() > 0 }, func() { l.Draw(lv.part) })
		ui.Show(func() bool { return paged && shows() < 1 }, func() {
			ui.Box().Style(s.Position(s.Absolute), s.Insets(0), s.ZIndex(5), s.Dynamic(func() s.Attr { return s.Background(s.RGBA(0, 0, 0, BackSwipeShade*(1-shows()))) })).IgnoreInput(true)
		})
		if over && l.Strip != (s.Attr{}) && !HasTouchPointer() {
			sw := l.swipe(lv).FollowEdge(ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Width(GestureMouseEdgeWidth), s.ZIndex(4), l.Strip))
			ui.Watch(sw.X, func(x, _ float32) { lv.aside.Set(x) })
		}
	})
}

// BackSwipeStrip lets a swipe from the screen's left edge go back over content
// that keeps every finger on it to itself, as a web page does. It lies over the
// content's left margin and takes the presses there. scroll, unless nil, is the
// content's place, which a finger that goes up or down on the strip still
// moves. Make it last, in the box that holds the content.
func BackSwipeStrip(scroll *ui.ScrollState) { drawBackSwipeStrip(backSwipeStrip, scroll) }

// BackSwipeSideways is BackSwipeStrip over content that is scrolled sideways: a
// swipe elsewhere on it scrolls it back. At its start a swipe from anywhere on
// it goes back, and needs no strip.
func BackSwipeSideways(scroll *ui.ScrollState) {
	ui.Show(func() bool { return scroll.X() >= 1 }, func() { drawBackSwipeStrip(backSwipeNarrowStrip, scroll) })
}

func drawBackSwipeStrip(width float32, scroll *ui.ScrollState) {
	c := ui.Current()
	if !HasTouchPointer() || !IsPhoneWorkspace() {
		return
	}
	strip := ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.ZIndex(5), s.Dynamic(func() s.Attr { return s.Width(c.SafeArea().Get().Left + width) })).
		AccessHidden(true).
		// Takes the press: one that nothing here takes would go to the
		// nearest button beside the strip, and with it the swipe.
		OnClick(func() {})
	if scroll != nil {
		strip.OnScroll(func(ev ui.ScrollEvent) bool {
			y := max(0, min(scroll.MaxY(), scroll.Y()+ev.DY))
			if y == scroll.Y() {
				return false
			}
			scroll.ScrollTo(scroll.X(), y)
			return true
		})
	}
}
