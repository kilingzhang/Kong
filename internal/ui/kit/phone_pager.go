package kit

import (
	"math"
	"strconv"

	"github.com/egoist/mygo/ui"
)

// PhonePager stands the pages of a tab of the phone beside each other inside the
// tab's list. A finger turns one page at a time, and every page keeps the place
// it was scrolled to.
type PhonePager struct {
	offset ui.Point
	at     float32 // where the pages stand, counted in pages
	moving bool
	next   int // the page to turn to in the next frame, plus one
	place  map[int]float32
	rects  map[int]ui.Rect
}

const (
	// PhonePageTabsH is how tall the tabs over the pages are, PhonePageTabsY the
	// room above them, and PhonePagesY where the pages begin.
	PhonePageTabsH = float32(38)
	PhonePageTabsY = float32(4)
	PhonePageGap   = float32(8)
	PhonePagesY    = PhonePageTabsY + PhonePageTabsH + PhonePageGap
)

// Show turns to a page, which slides in from its side.
func (st *PhonePager) Show(c *ui.Context, page int) {
	st.next = page + 1
	c.Invalidate()
}

// Turn gives the page to show from this frame on. It goes before the list is
// drawn, for the list moves to the place of the page.
func (st *PhonePager) Turn(page int, scroll *ui.ScrollState) int {
	if st.next == 0 {
		return page
	}
	to := st.next - 1
	st.next = 0
	if to != page {
		if st.place == nil {
			st.place = map[int]float32{}
		}
		st.place[page] = scroll.Y
		scroll.Y = st.place[to]
	}
	return to
}

// PhonePages describe the pages of one frame.
type PhonePages struct {
	Page, Count int
	// Scroll is the list they are in, and MinH how tall a page is at least.
	Scroll *ui.ScrollState
	MinH   float32
	Still  bool
}

// Pages draws the page that shows and, while a finger or a press moves them, the
// one beside it. draw fills a page whose list is scrolled to scroll; only the one
// that shows can be pressed.
func (st *PhonePager) Pages(c *ui.Context, o PhonePages, draw func(i int, page ui.Element, scroll *ui.ScrollState)) {
	w, _ := c.Size()
	w = max(1, w)
	last := o.Count - 1
	if !st.moving {
		st.offset.X = -float32(o.Page) * w
	}
	var rests []ui.Point
	for i := max(0, o.Page-1); i <= min(last, o.Page+1); i++ {
		rests = append(rests, ui.Point{X: -float32(i) * w})
	}
	start := ui.Rect{W: 100000, H: 100000}
	if !HasTouchPointer(c) {
		start = ui.Rect{} // a mouse presses the tabs
	}
	anim := MotionInstantDrag
	if !o.Still {
		anim = MotionNavPushAnimForMode(MotionContextMode(c))
	}
	pager := ui.Box(c.Key("phone-pages")).Width(w).MinHeight(o.MinH).Shrink(0)
	pager.Draggable(&st.offset, ui.DraggableOptions{
		Axis: ui.Horizontal, Bounds: &ui.Rect{X: -float32(last) * w, W: float32(last) * w}, StartBounds: &start,
		Snap: ui.Nearest(rests...), Animation: anim,
	})
	st.at = -pager.DragOffset().X / w
	st.moving = pager.Dragging()
	if !st.moving {
		if to := int(math.Round(float64(-st.offset.X / w))); to != o.Page {
			PlayTouchHapticSelection(c)
			st.Show(c, to)
			st.moving = true // until the page has turned the offset is its
		}
	}
	pager.Children(func() {
		for i := range o.Count {
			if i != o.Page && AbsF(float32(i)-st.at) >= 0.999 {
				continue
			}
			page := ui.Column(c.Key("phone-page-" + strconv.Itoa(i))).Width(w).MinHeight(o.MinH)
			scroll := o.Scroll
			if i == o.Page {
				page.Translate(float32(i)*w, 0)
			} else {
				scroll = &ui.ScrollState{Y: st.place[i]}
				page.Absolute().Top(o.Scroll.Y - scroll.Y).Left(float32(i) * w).IgnoreInput(true).AccessHidden(true)
			}
			page.Children(func() { draw(i, page, scroll) })
		}
	})
}

// PhonePageTab is the name of a page. Count is how much it holds, and Badge how
// much of it waits for the user.
type PhonePageTab struct {
	Label        string
	Count, Badge int
}

// PhonePageTabs describe the tabs over the pages.
type PhonePageTabs struct {
	Key    string
	Theme  *ui.Theme
	Pal    Palette
	Page   int
	Tabs   []PhonePageTab
	Scroll *ui.ScrollState
	// Left and Right are the room beside them.
	Left, Right float32
	Desktop     bool
	Glass       bool
	Still       bool
	// ToTop leads back to the top of the page that shows.
	ToTop func()
}

// Tabs draws the tabs, which stay under the title while the list scrolls. The
// mark goes with the finger from one to the next.
func (st *PhonePager) Tabs(c *ui.Context, o PhonePageTabs) {
	gone, bg := o.Scroll.Y, PhonePageCanvas(o.Theme.Dark, o.Pal)
	const above = float32(10)
	stuck := ui.Column(c.Key(o.Key+"-stuck")).FillWidth().Shrink(0).Sticky().Top(6).ZIndex(8).
		Margin(-above, 0, -6, 0).Padding(above, o.Right, 6, o.Left)
	if gone > 0.5 {
		stuck.Background(bg)
	}
	stuck.Children(func() {
		st.tabTrack(c, o)
		if gone > 0.5 {
			ui.Box(c.Key(o.Key + "-edge")).Absolute().Top(above + PhonePageTabsH + 6).Left(0).Right(0).Height(16).
				LinearGradient(ui.LinearGradient{From: bg, To: bg.Alpha(0), Angle: 180}).Opacity(min(1, gone/14)).
				PassThrough().IgnoreInput(true)
		}
	})
}

func (st *PhonePager) tabTrack(c *ui.Context, o PhonePageTabs) {
	p, dark := o.Pal, o.Theme.Dark
	quiet := AgentSidebarTextTones(o.Theme, p).Section
	trackBg, trackBorder := p.Text.Alpha(0.06), p.Text.Alpha(0.05)
	markBg, markBorder, markShadow := ui.RGBA(255, 255, 255, 0.86), ui.RGBA(255, 255, 255, 0.92), ui.RGBA(0, 0, 0, 0.08)
	if dark {
		trackBg, trackBorder = ui.RGBA(255, 255, 255, 0.065), ui.RGBA(255, 255, 255, 0.07)
		markBg, markBorder, markShadow = ui.RGBA(255, 255, 255, 0.16), ui.RGBA(255, 255, 255, 0.24), ui.RGBA(0, 0, 0, 0.28)
	}
	track := ui.Row(c.Key(o.Key)).FillWidth().Shrink(0).Role(ui.RoleTabList).
		Height(PhonePageTabsH).Padding(3).Gap(2).Radius(PhonePageTabsH / 2).AlignItems(ui.Center)
	if !ApplyMobileControlGlass(c, track, p, MobileControlGlassOpts{Radius: PhonePageTabsH / 2, IsDesktop: o.Desktop, GlassMaterial: o.Glass}) {
		track.Background(trackBg).Border(0.5, trackBorder)
	}
	if st.rects == nil {
		st.rects = map[int]ui.Rect{}
	}
	at := max(0, min(float32(len(o.Tabs)-1), st.at))
	trackB := track.LayoutBounds()
	track.Children(func() {
		i := min(int(at), max(0, len(o.Tabs)-2))
		k, from, to := at-float32(i), st.rects[i], st.rects[i+1]
		if from.W <= 1 || to.W <= 1 || trackB.W <= 40 {
			// Not laid out yet: the tabs share the width.
			winW, _ := c.Size()
			seg := max(1, (winW-o.Left-o.Right-6-2*float32(len(o.Tabs)-1))/float32(len(o.Tabs)))
			from = ui.Rect{X: trackB.X + 3 + float32(i)*(seg+2), W: seg}
			to = ui.Rect{X: from.X + seg + 2, W: seg}
		}
		ui.Box(c.Key("mark")).Absolute().Top(3).Bottom(3).
			Left(from.X*(1-k)+to.X*k-trackB.X).Width(from.W*(1-k)+to.W*k).
			Radius(16).Background(markBg).Border(0.5, markBorder).Shadow(0, 1, 5, 0, markShadow).
			ZIndex(0).PassThrough().IgnoreInput(true).AccessHidden(true)
		for i, tab := range o.Tabs {
			btn := ui.ButtonBase(c.Key("tab-"+strconv.Itoa(i))).Grow(1).Basis(0).MinWidth(0).FillHeight().Padding(0, 6).
				Radius(16).Center().ZIndex(1).Role(ui.RoleTab).AccessSelected(o.Page == i).Label(tab.Label)
			st.rects[i] = btn.LayoutBounds()
			near := max(0, 1-AbsF(at-float32(i)))
			on := p.Accent
			if dark {
				on = p.Text
			}
			fg, weight := quiet.Mix(on, near), WeightMedium
			if near > 0.5 {
				weight = WeightStrong
			}
			btn.Children(func() {
				vis := ui.Row(c).Center().Gap(5).MinWidth(0)
				ApplyTouchPressScaleTarget(c, btn, vis, 0.92, o.Still)
				vis.Children(func() {
					ui.Text(c, tab.Label).FontSize(FontBody).FontWeight(weight).TextColor(fg).SingleLine().Ellipsis("…").MinWidth(0)
					if tab.Count > 0 {
						ui.Text(c, strconv.Itoa(tab.Count)).FontSize(FontBody).FontWeight(weight).FontFeatures("tnum").TextColor(fg).SingleLine().Shrink(0)
					}
					if tab.Badge > 0 {
						ui.Box(c.Key("badge")).MinWidth(17).Height(17).Padding(0, 5).Radius(8.5).Center().Shrink(0).Background(p.Danger.Alpha(0.14)).Children(func() {
							ApplyNumericRollTransition(c, ui.Text(c, MobileBadgeCountText(tab.Badge)).FontSize(FontCaption).
								FontWeight(WeightStrong).FontFeatures("tnum").TextColor(p.Danger).SingleLine(), false)
						})
					}
				})
			})
			BindTouchClick(c, btn, func() {
				PlayTouchHapticSelection(c)
				if o.Page == i {
					o.ToTop()
					return
				}
				st.Show(c, i)
			})
		}
	})
}
