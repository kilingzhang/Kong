package kit

import (
	"math"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// PhonePager stands the pages of a tab of the phone beside each other inside the
// tab's list. A finger turns one page at a time, and every page keeps the place
// it was scrolled to.
type PhonePager struct {
	offset, shown ui.Signal[ui.Point] // where the pages go, and where they are
	dragging      ui.Signal[bool]
	w             float32 // the width of a page that offset is told in
	page          int     // the page that the list is scrolled for
	place         map[int]float32
}

const (
	// PhonePageTabsH is how tall the tabs over the pages are, PhonePageTabsY the
	// room above them, and PhonePagesY where the pages begin.
	PhonePageTabsH = float32(38)
	PhonePageTabsY = float32(4)
	PhonePageGap   = float32(8)
	PhonePagesY    = PhonePageTabsY + PhonePageTabsH + PhonePageGap
)

// PhonePages describe the pages.
type PhonePages struct {
	// Page is the one of Count that shows. To set it is to turn to another,
	// which slides in from its side.
	Page  *ui.Signal[int]
	Count int
	// Scroll is the list they are in, and MinH how tall a page is at least.
	Scroll *ui.ScrollState
	MinH   func() float32
}

// at is where the pages stand, counted in pages.
func (st *PhonePager) at() float32 { return -st.shown.Get().X / phonePageW() }

func phonePageW() float32 { return max(1, ui.Current().Size().Get().Width) }

// Pages draws the page that shows and, while a finger or a press moves them, the
// one beside it. draw fills a page; only the one that shows can be pressed.
func (st *PhonePager) Pages(o PhonePages, draw func(i int, page ui.Element)) {
	last, bounds := o.Count-1, &ui.Rect{}
	st.page = o.Page.Peek()
	turned := func() ui.Point { return ui.Point{X: -float32(o.Page.Get()) * phonePageW()} }
	st.shown.OwnedWrite().Set(ui.Untrack(turned)) // Before a page is drawn by it.
	ui.Watch(turned, func(at, _ ui.Point) {
		if to := o.Page.Peek(); to != st.page {
			if st.place == nil {
				st.place = map[int]float32{}
			}
			st.place[st.page], st.page = o.Scroll.Y(), to
			o.Scroll.ScrollTo(0, st.place[to])
		}
		st.w = phonePageW()
		*bounds = ui.Rect{X: -float32(last) * st.w, W: float32(last) * st.w}
		st.offset.Set(at)
	})
	// A finger lets the pages go where one of them shows.
	ui.Watch(func() int {
		at := st.offset.Get()
		if st.dragging.Get() {
			return -1
		}
		return int(math.Round(float64(-at.X / max(1, st.w))))
	}, func(to, _ int) {
		if to >= 0 && to != o.Page.Peek() {
			PlayTouchHapticSelection()
			o.Page.Set(to)
			live.Changed()
		}
	})
	anim := MotionInstantDrag
	if !MotionContextDisabled() {
		anim = MotionNavPushAnimForMode(MotionContextMode())
	}
	touch := HasTouchPointer()
	pager := ui.Box().Key("phone-pages").Style(s.NoShrink(true), s.Dynamic(func() s.Attr { return s.Of(s.Width(phonePageW()), s.MinHeight(o.MinH())) }))
	pager.Draggable(&st.offset, ui.DraggableOptions{
		Axis: s.Horizontal, Bounds: bounds, Animation: anim, Dragging: &st.dragging, Shown: &st.shown,
		Where: func(x, y float32) bool { return touch }, // a mouse presses the tabs
		Snap: func(at ui.Point) ui.Point {
			page := float32(math.Round(float64(-at.X / st.w)))
			return ui.Point{X: -st.w * max(float32(st.page-1), 0, min(page, float32(st.page+1), float32(last)))}
		},
	})
	pager.Children(func() {
		for i := range o.Count {
			stands := func() bool { return o.Page.Get() == i }
			ui.Show(func() bool { return stands() || AbsF(float32(i)-st.at()) < 0.999 }, func() {
				page := ui.Column().Key("phone-page-" + strconv.Itoa(i)).Style(s.Dynamic(func() s.Attr {
					w := phonePageW()
					size := s.Of(s.Width(w), s.MinHeight(o.MinH()))
					if stands() {
						return s.Of(size, s.X(float32(i)*w))
					}
					return s.Of(size, s.Position(s.Absolute), s.Left(float32(i)*w), s.Top(scrolledTo(o.Scroll)-st.place[i]))
				}))
				beside := func() bool { return !stands() }
				page.IgnoreInput(beside).AccessHidden(beside)
				page.Children(func() { draw(i, page) })
			})
		}
	})
}

// scrolledTo is how far down a list is, or goes in this frame.
func scrolledTo(scroll *ui.ScrollState) float32 {
	if _, y, ok := scroll.Target(); ok {
		return y
	}
	return scroll.Y()
}

// PhonePageTab is the name of a page. Count, when given, tells how much it
// holds, and Badge how much of it waits for the user.
type PhonePageTab struct {
	Label        string
	Count, Badge func() int
}

// PhonePageTabs describe the tabs over the pages.
type PhonePageTabs struct {
	Key    string
	Pal    Palette
	Page   *ui.Signal[int]
	Tabs   []PhonePageTab
	Scroll *ui.ScrollState
	// Left and Right are the room beside them.
	Left, Right func() float32
}

// Tabs draws the tabs, which stay under the title while the list scrolls. The
// mark goes with the finger from one to the next. A press on the one that shows
// leads back to the top of its page.
func (st *PhonePager) Tabs(o PhonePageTabs) {
	bg := PhonePageCanvas(IsDark(), o.Pal)
	gone := o.Scroll.Y
	stuck := func() bool { return gone() > 0.5 }
	const above = float32(10)
	ui.Column().Key(o.Key+"-stuck").Style(s.Width(s.Fill), s.NoShrink(true), s.Position(s.Sticky), s.Top(6), s.ZIndex(8), s.Margin(-above, 0, -6, 0),
		s.Dynamic(func() s.Attr { return s.Padding(above, o.Right(), 6, o.Left()) }), s.When(stuck, s.Background(bg))).Children(func() {
		st.tabTrack(o)
		ui.Show(stuck, func() {
			ui.Box().Key(o.Key+"-edge").Style(s.Position(s.Absolute), s.Top(above+PhonePageTabsH+6), s.Left(0), s.Right(0), s.Height(16), ui.GradientFill(ui.LinearGradient{From: bg, To: bg.Alpha(0), Angle: 180}),
				s.Dynamic(func() s.Attr { return s.Opacity(min(1, gone()/14)) })).
				PassThrough(true).IgnoreInput(true)
		})
	})
}

func (st *PhonePager) tabTrack(o PhonePageTabs) {
	t, p := Theme(), o.Pal
	quiet, on := AgentSidebarTextTones(t, p).Section, p.Accent
	trackBg, trackBorder := p.Text.Alpha(0.06), p.Text.Alpha(0.05)
	markBg, markBorder, markShadow := s.RGBA(255, 255, 255, 0.86), s.RGBA(255, 255, 255, 0.92), s.RGBA(0, 0, 0, 0.08)
	if t.Dark {
		on = p.Text
		trackBg, trackBorder = s.RGBA(255, 255, 255, 0.065), s.RGBA(255, 255, 255, 0.07)
		markBg, markBorder, markShadow = s.RGBA(255, 255, 255, 0.16), s.RGBA(255, 255, 255, 0.24), s.RGBA(0, 0, 0, 0.28)
	}
	const pad, gap = float32(3), float32(2)
	track := ui.Row().Key(o.Key).Style(s.Width(s.Fill), s.NoShrink(true), s.Height(PhonePageTabsH), s.Padding(pad), s.Gap(gap), s.Radius(PhonePageTabsH/2), s.Align(s.Center)).Role(ui.RoleTabList)
	rim := float32(0)
	if !ApplyMobileControlGlass(track, p, PhonePageTabsH/2, ui.Element{}) {
		rim = 0.5
		track.Style(s.Background(trackBg), s.BorderWidth(rim), s.BorderColor(trackBorder))
	}
	n := float32(len(o.Tabs))
	at := func() float32 { return max(0, min(n-1, st.at())) }
	tabW := func() float32 { // the tabs share the width
		w := track.Size().Get().Width
		if w <= 40 { // not laid out yet
			w = phonePageW() - o.Left() - o.Right()
		}
		return max(1, (w-2*(rim+pad)-gap*(n-1))/n)
	}
	track.Children(func() {
		ui.Box().Key("mark").Style(s.Position(s.Absolute), s.Top(pad), s.Bottom(pad), s.Radius(16), s.Background(markBg), s.BorderWidth(0.5), s.BorderColor(markBorder), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 5, Spread: 0, Color: markShadow}), s.ZIndex(0),
			s.Left(pad), s.Dynamic(func() s.Attr { return s.Of(s.Width(tabW()), s.X(at()*(tabW()+gap))) })).PassThrough(true).IgnoreInput(true).AccessHidden(true)
		for i, tab := range o.Tabs {
			here := func() bool { return o.Page.Get() == i }
			btn := ui.ButtonBase().Key("tab-"+strconv.Itoa(i)).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(s.Fill), s.Padding(0, 6), s.Radius(16), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(1)).Role(ui.RoleTab).AccessSelected(here).Label(tab.Label)
			btn.Children(func() {
				vis := ui.Row().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(5), s.MinWidth(0), s.FontSize(FontBody), s.Dynamic(func() s.Attr {
					near, weight := max(0, 1-AbsF(at()-float32(i))), WeightMedium
					if near > 0.5 {
						weight = WeightStrong
					}
					return s.Of(s.TextColor(quiet.Mix(on, near)), s.FontWeight(s.Weight(weight)))
				}))
				ApplyTouchPressScaleTarget(btn, vis, 0.92, false)
				vis.Children(func() {
					ui.Text(tab.Label).Style(s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
					if tab.Count != nil {
						count := live.Of(tab.Count)
						ui.Show(func() bool { return count() > 0 }, func() {
							ui.Text(func() string { return strconv.Itoa(count()) }).Style(s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
						})
					}
					if tab.Badge != nil {
						badge := live.Of(tab.Badge)
						ui.Show(func() bool { return badge() > 0 }, func() {
							ui.Box().Key("badge").Style(s.MinWidth(17), s.Height(17), s.Padding(0, 5), s.Radius(8.5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Danger.Alpha(0.14))).Children(func() {
								ApplyNumericRollTransition(ui.Text(func() string { return MobileBadgeCountText(badge()) }).Style(s.FontSize(FontCaption), s.FontWeight(s.Weight(WeightStrong)), s.FontFeatures("tnum"), s.TextColor(p.Danger), s.SingleLine(true)))
							})
						})
					}
				})
			})
			BindTouchClick(btn, func() {
				PlayTouchHapticSelection()
				if o.Page.Peek() == i {
					GlideToTop(o.Scroll)
					return
				}
				o.Page.Set(i)
			})
		}
	})
}
