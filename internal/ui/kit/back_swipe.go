package kit

import (
	"slices"

	"github.com/egoist/mygo/ui"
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
)

// BackSwipe is a finger's swipe to the right that leaves a page for the one
// its Back button leads to. It starts anywhere on the page, the header
// included, as in the system's own Settings: a control in KeepSidewaysDrag keeps
// its drags, and what scrolls sideways does until it stands at its end. While
// the keyboard is up it starts at the left edge alone, so that dragging in the
// text being typed never leaves the page.
//
// Each page is an element of its own key: one that took over the element of
// the page a swipe just left would also take over how far that one moved.
type BackSwipe struct {
	// Offset is how far the finger has taken the page.
	Offset *ui.Point
	// Width is how far takes the page away whole: the window's when zero.
	Width float32
	// Edge, when set, is how far from the left edge the swipe may start at
	// most, on a page whose content is there to be dragged, as another
	// computer's screen or a drawing. Top is where its header ends.
	Edge float32
	Top  float32
	// Onward has a swipe to the left, from anywhere too, take the finger to the
	// page after this one (Reached).
	Onward bool
}

func (b BackSwipe) width(c *ui.Context) float32 {
	if b.Width > 0 {
		return b.Width
	}
	w, _ := c.Size()
	return max(1, w)
}

// Options are the page's, for Draggable.
func (b BackSwipe) Options(c *ui.Context) ui.DraggableOptions {
	// Set even where it is everything: without it a press on a row would not
	// wait to see whether the finger scrolls.
	start := ui.Rect{W: 100000, H: 100000}
	_, _, bottom, left := c.SafeArea()
	switch {
	case b.Edge > 0:
		start.Y, start.W = b.Top, left+b.Edge
	case bottom >= KeyboardIMEThreshold:
		start.W = left + BackSwipeEdge
	}
	w := b.width(c)
	anim := MotionInstantDrag
	if !MotionContextDisabled(c) {
		anim = MotionNavPushAnimForMode(MotionContextMode(c))
	}
	opts := ui.DraggableOptions{
		Axis: ui.Horizontal, Bounds: &ui.Rect{W: w}, StartBounds: &start, Rigid: true,
		Snap: ui.Nearest(ui.Point{}, ui.Point{X: w}), Animation: anim,
	}
	if b.Onward {
		opts.Bounds = &ui.Rect{X: -w, W: 2 * w}
		opts.Snap = ui.Nearest(ui.Point{}, ui.Point{X: w}, ui.Point{X: -w})
	}
	return opts
}

// Follow has page follow the finger. It returns how far it has gone, and
// whether it is out of the way for the caller to go back: the finger let go
// past the middle, or threw it, and the page has left.
// A mouse, whose press belongs to what is under it, moves nothing.
func (b BackSwipe) Follow(c *ui.Context, page ui.Element) (x float32, back bool) {
	if !HasTouchPointer(c) {
		*b.Offset = ui.Point{}
		return 0, false
	}
	page.Draggable(b.Offset, b.Options(c))
	return page.DragOffset().X, b.Left(c, page)
}

// FollowOver is Follow for a dialog that covers the page, whose panel follows a
// finger from anywhere, beside the panel too. While the panel is aside, backdrop
// only shades what is beneath: by shade at first, and less and less. Call it
// once both have their looks.
func (b BackSwipe) FollowOver(c *ui.Context, backdrop, panel ui.Element, shade float32) (back bool) {
	x, back := b.Follow(c, backdrop)
	if x > 0.5 {
		backdrop.Translate(-x, 0)
		panel.Translate(x, 0)
		DialogShade(backdrop).Background(ui.RGBA(0, 0, 0, shade*(1-min(1, x/b.width(c)))))
		panel.Shadow(-8, 0, 26, 0, ui.RGBA(0, 0, 0, 0.24))
	}
	if back {
		SheetGone(backdrop, panel)
	}
	return back
}

// Left reports whether page, which Options makes draggable, has left.
func (b BackSwipe) Left(c *ui.Context, page ui.Element) bool {
	w := b.width(c)
	if page.Dragging() || b.Offset.X < w*0.5 {
		return false
	}
	if !MotionContextDisabled(c) && page.Transitioning() && page.DragOffset().X < w*0.92 {
		return false
	}
	*b.Offset = ui.Point{}
	return true
}

// Reached reports whether the page after this one has come in whole, for the
// caller to open it.
func (b BackSwipe) Reached(c *ui.Context, page ui.Element) bool {
	w := b.width(c)
	if !b.Onward || page.Dragging() || b.Offset.X > -w*0.5 {
		return false
	}
	if !MotionContextDisabled(c) && page.Transitioning() && page.DragOffset().X > -w*0.985 {
		return false
	}
	*b.Offset = ui.Point{}
	return true
}

// Beneath shows what a page that has gone x to the right uncovers, on a lower
// ZIndex than the page's. under draws the page Back leads to, and is nil where
// that is already drawn beneath. Going back waits until it has drawn, for the
// last frame of the swipe to show it too.
func (b BackSwipe) Beneath(c *ui.Context, key string, x float32, under func()) {
	if x <= 0.5 {
		return
	}
	w := b.width(c)
	covered := 1 - max(0, min(1, x/w))
	if under != nil {
		ui.Box(c.Key(key+"-beneath")).Absolute().Fill().IgnoreInput(true).AccessHidden(true).Clip().
			Cache().Translate(-w*PageBelowShift*covered, 0).Children(under)
	}
	ui.Box(c.Key(key + "-beneath-shade")).Absolute().Fill().IgnoreInput(true).Background(ui.RGBA(0, 0, 0, BackSwipeShade*covered))
}

// SwipeLevel is one part of a sheet that has several, each in the place of the
// one it was opened from.
type SwipeLevel struct {
	// Key is of the place the parts share, and Name tells this part from the
	// others.
	Key, Name string
	// Inset is how far a part reaches to both sides into the sheet's margins,
	// for it to leave whole, and Foot how far below its place. Gap is between
	// what draw puts into it.
	Inset, Foot, Gap float32
	// Back goes to the part this one was opened from, as its Back button does,
	// and Under draws that part. Both are nil for the first.
	Back, Under func()
}

// swipeLevels are the parts of a sheet on the way to the one it shows.
type swipeLevels struct {
	names []string
	swept bool // a finger has taken the last one away
	last  int  // the last step but 0
}

// step notes that the sheet shows name now, and reports how it got there: 1 from
// the part before, -1 back from one after it, 0 when nothing moves.
func (l *swipeLevels) step(name string, first bool) int {
	at := slices.Index(l.names, name)
	was, swept := len(l.names)-1, l.swept
	l.swept = false
	switch {
	case first:
		l.names = append(l.names[:0], name)
		if was < 1 {
			return 0
		}
	case at < 0:
		l.names = append(l.names, name)
		if was < 0 {
			return 0
		}
		return 1
	case at == was:
		return 0
	default:
		l.names = l.names[:at+1]
	}
	if swept {
		return 0
	}
	return -1
}

type swipeLevelsKey struct{}

// Level draws a part of a sheet, which comes in from the right over the part it
// was opened from, and goes back there with its Back button and with a swipe. In
// a dialog of the Mac, where nothing is swiped, the parts take turns at once.
func (b BackSwipe) Level(c *ui.Context, l SwipeLevel, draw func()) {
	place := ui.Column(c.Key(l.Key)).AlignSelf(ui.Stretch).Grow(1).Shrink(1).MinWidth(0).MinHeight(0).Margin(0, -l.Inset, -l.Foot, -l.Inset)
	levels := ui.Local(place, swipeLevelsKey{}, func() swipeLevels { return swipeLevels{} })
	step := levels.step(l.Name, l.Back == nil)
	if !UsesTouchControls(c) {
		step = 0
	}
	if step != 0 {
		levels.last = step
	}
	leave := ui.ElementTransition{Duration: -1, ExitDuration: -1}
	if !MotionContextDisabled(c) && UsesTouchControls(c) {
		// They have no ground of their own, so that the one that goes fades too.
		leave.ExitDuration, leave.ExitEase, leave.Exit = sheetLeaves, MotionEaseOut, &ui.Motion{XPercent: 100}
		if levels.last > 0 {
			place.ChildExit(ui.Motion{XPercent: -100 * PageBelowShift})
		}
	}
	place.Children(func() {
		page := ui.Column(c.Key(l.Key+"-"+l.Name)).FillWidth().Grow(1).Shrink(1).MinWidth(0).MinHeight(0).Padding(0, l.Inset).Gap(l.Gap).
			ZIndex(len(levels.names) - 1).Transition(leave)
		if away := comesIn(c, page, step != 0, MotionNavPushAnimForMode(MotionContextMode(c))); away > 0 && levels.last > 0 {
			page.TranslatePercent(100*away, 0)
		} else if away > 0 {
			page.TranslatePercent(-100*PageBelowShift*away, 0).Opacity(1 - away)
		}
		gone := false
		if l.Back != nil {
			if b.Width == 0 {
				b.Width = place.LayoutBounds().W
			}
			var x float32
			x, gone = b.Follow(c, page)
			if x > 0.5 {
				w := b.width(c)
				shown := min(1, x/w)
				// Cut off where the page begins, which has no ground of its own:
				// the sheet may be of glass.
				ui.Box(c.Key(l.Key + "-under")).Absolute().Left(0).Top(0).Bottom(0).Width(x).Clip().IgnoreInput(true).AccessHidden(true).Children(func() {
					ui.Column(c).Absolute().Left(0).Top(0).Bottom(0).Width(w).Padding(0, l.Inset).Gap(l.Gap).
						Opacity(0.4+0.6*shown).Translate(-w*PageBelowShift*(1-shown), 0).Children(l.Under)
				})
			}
		}
		page.Children(draw)
		if gone {
			levels.swept = true
			page.Transition(ui.ElementTransition{Duration: -1, ExitDuration: -1})
			l.Back()
			c.Invalidate()
		}
	})
}

// BackSwipeStrip lets a swipe from the screen's left edge go back over content
// that keeps every finger on it to itself, as a web page does. It lies over the
// content's left margin and takes the presses there. scroll, when set, is the
// content's place, which a finger that goes up or down on the strip still
// moves. Draw it last, in the box that holds the content.
func BackSwipeStrip(c *ui.Context, key string, scroll *ui.ScrollState) {
	drawBackSwipeStrip(c, key, backSwipeStrip, scroll)
}

// BackSwipeSideways is BackSwipeStrip over content that is scrolled sideways: a
// swipe elsewhere on it scrolls it back. At its start a swipe from anywhere on
// it goes back, and needs no strip.
func BackSwipeSideways(c *ui.Context, key string, scroll *ui.ScrollState) {
	if scroll.X >= 1 {
		drawBackSwipeStrip(c, key, backSwipeNarrowStrip, scroll)
	}
}

func drawBackSwipeStrip(c *ui.Context, key string, width float32, scroll *ui.ScrollState) {
	if !HasTouchPointer(c) || !IsPhoneWorkspace(c) {
		return
	}
	_, _, _, left := c.SafeArea()
	services := c.Services()
	ui.Box(c.Key(key)).Absolute().Left(0).Top(0).Bottom(0).Width(left + width).ZIndex(5).AccessHidden(true).
		// Takes the press: one that nothing here takes would go to the
		// nearest button beside the strip, and with it the swipe.
		OnClick(func() {}).
		HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputScroll || scroll == nil {
				return false
			}
			y := max(0, min(scroll.MaxY, scroll.Y+ev.DY))
			if y == scroll.Y {
				return false
			}
			scroll.Y = y
			services.Invalidate()
			return true
		})
}
