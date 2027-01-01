package kit

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// PillToastModel is what a notice says and what its buttons do.
type PillToastModel struct {
	ID               string
	Title            string
	Body             string
	Status           string
	Progress         *float64
	ActionLabel      string
	OnAction         func()
	KeepOpenOnAction bool
	HideClose        bool
	OnClose          func()
	// Lead is drawn in place of the glyph of the status.
	Lead func()
	// Open says that the card shows its whole text from the start. Such a card
	// goes away by itself, while one the user opened stays.
	Open bool
}

// PillToastCardArgs is a notice. Another notice is another card.
type PillToastCardArgs struct {
	Palette Palette
	// Model is the notice, which may change while it shows.
	Model                                func() PillToastModel
	CloseLabel, ExpandHint, CollapseHint string
	// AvailW is the room it has at most.
	AvailW func() float32
	// Expanded says whether it shows all its text, which a press on the title
	// changes with OnToggleExpand.
	Expanded       func() bool
	OnToggleExpand func()
	// OnHeld hears when the user begins to look at it, with the mouse or the
	// focus on it or by opening it, and when that ends.
	OnHeld func(held bool)
}

// PillNoticeMotion has el, which holds one notice, come from the edge of the
// window it stands at and go back there, and glide as others beside it go.
func PillNoticeMotion(el ui.Element, top bool) ui.Element {
	from := MapBoolFloat(top, -1, 1)
	return motion(el, func(MotionMode) *ui.Transition {
		return &ui.Transition{Position: true, Animation: ui.Animation{Duration: pillEnterDuration, Ease: PillFluidEase},
			ExitDuration: 135 * time.Millisecond, ExitEase: MotionEaseOut}
	}, s.Enter(s.Y(8*from), s.Scale(0.96), s.Opacity(0.15)), s.Exit(s.Y(10*from), s.Scale(0.95), s.Opacity(0)))
}

// pillBox is how large a notice is, and the room for its line of text.
type pillBox struct{ w, h, r, padEnd, line float32 }

// lettersW is how wide text gets in a notice.
func lettersW(text string, weight int) float32 {
	if text == "" {
		return 0
	}
	return float32(math.Ceil(float64(pillText(text, weight).Width))) + 2
}

func measurePill(m PillToastModel, progress, open bool, room float32) pillBox {
	padEnd, trailing := PillPadStart, float32(0)
	action := m.ActionLabel != "" && !progress
	if action || !m.HideClose {
		padEnd = PillPadEnd
	}
	if action {
		trailing += PillGap + max(36, lettersW(m.ActionLabel, WeightMedium)+20)
	}
	if !m.HideClose {
		trailing += PillGap + PillCloseSize
		if action {
			trailing += PillCloseJoinMargin
		}
	}
	if progress {
		trailing += PillGap + 38
	}

	line := lettersW(m.Title, WeightStrong)
	if m.Body != "" && !open && !progress {
		if line > 0 {
			line += 6
		}
		line += lettersW(m.Body, WeightMedium)
	}
	most := min(room, 340)
	if m.Body == "" {
		most = min(room, 420)
	}
	if most < 160 {
		most = room
	}
	const rim = float32(4)
	around := PillPadStart + PillIndicatorSize + PillGap + trailing + padEnd
	b := pillBox{w: min(most, max(120, around+line+rim)), h: PillMinHeight, r: PillCollapsedRadius, padEnd: padEnd}
	if open {
		if w := max(b.w, min(room, 310)); w >= 180 {
			b.w = w
		}
		body := ui.ShapeText(m.Body, s.FontSize(FontBody), max(80, b.w-24)).Height
		b.h, b.r = PillMinHeight+1+12+max(18, body)+11, PillExpandedRadius
	}
	b.line = max(20, b.w-around-2)
	return b
}

// RenderPillToastCard draws a notice as a pill, which grows into a card that
// shows all its text. A finger or the mouse throws it up or down to put it away.
func RenderPillToastCard(a PillToastCardArgs) ui.Element {
	n := pillNotice{PillToastCardArgs: a, model: live.Of(a.Model)}
	n.open = live.Of(func() bool { return n.opens() && a.Expanded() })
	box := ui.NewMemo(func() pillBox { return measurePill(n.model(), n.tone().Progress, n.open(), live.Of(a.AvailW)()) })
	n.box = box.Get

	card := ui.Column()
	ApplyPillSurface(card, a.Palette, PillCollapsedRadius, func() bool { return n.tone().AccentTint })
	card.Style(s.Overflow(s.Clip), s.Dynamic(func() s.Attr {
		b := n.box()
		return s.Of(s.Width(b.w), s.Height(b.h), s.Radius(b.r))
	}))
	motion(card, func(MotionMode) *ui.Transition {
		return &ui.Transition{Animation: PillResizeSpring, Size: true, Radius: true}
	})
	n.lattice(card)
	ThrowsAway(card, false, func() bool { return n.closes() && n.model().OnClose != nil }, func() { n.model().OnClose() })
	if a.OnHeld != nil {
		over := ui.NewSignal(false)
		card.OnHover(over.Set)
		ui.Watch(func() bool {
			return over.Get() || card.FocusWithin() || n.open() && !n.model().Open
		}, func(held, was bool) {
			if held != was {
				a.OnHeld(held)
			}
		})
	}
	return card.Children(func() {
		n.head()
		ui.Show(n.open, n.details)
	})
}

type pillNotice struct {
	PillToastCardArgs
	model func() PillToastModel
	open  func() bool
	box   func() pillBox
}

func (n pillNotice) tone() PillToneSpec { return ResolvePillTone(n.model().Status, n.Palette) }

// opens reports whether there is more text to show.
func (n pillNotice) opens() bool {
	return n.OnToggleExpand != nil && n.model().Body != "" && !n.tone().Progress
}

func (n pillNotice) acts() bool   { return n.model().ActionLabel != "" && !n.tone().Progress }
func (n pillNotice) closes() bool { return !n.model().HideClose }

// lattice draws the grid of pixels in a notice of the accent color.
func (n pillNotice) lattice(card ui.Element) {
	if HighContrast() {
		return
	}
	dark, p := IsDark(), n.Palette
	tinted := func() bool { return n.tone().AccentTint }
	repaintOn(card, tinted)
	card.Draw(func(pt *ui.Painter, r ui.Rect) {
		if tinted() {
			pt.Clip(r, min(n.box().r, r.H/2), func() { DrawHD2DPixelLattice(pt, r, 14, MapBoolFloat(dark, 0.028, 0.020), dark, p) })
		}
	})
}

// ThrowsAway has el follow a drag up, and down unless it is for up only, fade on
// the way, and calls gone once it is thrown far enough. can says whether it is to
// be thrown now.
func ThrowsAway(el ui.Element, up bool, can func() bool, gone func()) {
	const away, far, out = float32(76), float32(30), float32(56)
	down := away
	if up {
		down = 8
	}
	offset, shown, held := ui.NewSignal(ui.Point{}), ui.NewSignal(ui.Point{}), ui.NewSignal(false)
	el.Draggable(offset, ui.DraggableOptions{
		Axis: s.Vertical, Bounds: &ui.Rect{Y: -away, H: away + down}, Animation: MobileSheetAnim(), Dragging: held, Shown: shown,
		Where: func(_, _ float32) bool { return can() },
		Snap: func(at ui.Point) ui.Point {
			switch {
			case at.Y <= -far:
				return ui.Point{Y: -away}
			case at.Y >= far:
				return ui.Point{Y: away}
			}
			return ui.Point{}
		},
	})
	moved := func() float32 { return AbsF(shown.Get().Y) }
	el.Style(ui.LiveOpacity(func() float32 { return 1 - min(1, moved()/64)*0.75 }))
	ui.Watch(func() bool { return !held.Get() && offset.Get().Y != 0 && moved() >= out }, func(thrown, _ bool) {
		if thrown {
			PlayTouchHapticLight()
			gone()
		}
	})
}

// head is the line that always shows: a sign, the title, and the buttons.
func (n pillNotice) head() {
	const (
		glyph = iota
		ring
		lead
	)
	p := n.Palette
	ui.Row().Style(s.Height(PillMinHeight), s.Width(s.Fill), s.Gap(PillGap), s.Align(s.Center), s.Dynamic(func() s.Attr {
		return s.Padding(PillPadBlock, n.box().padEnd, PillPadBlock, PillPadStart)
	})).Children(func() {
		ui.DynamicOn(func() int {
			switch {
			case n.model().Lead != nil:
				return lead
			case n.tone().Progress:
				return ring
			}
			return glyph
		}, func(sign int) {
			switch sign {
			case lead:
				n.model().Lead()
			case ring:
				pillProgressRing(func() float32 { return float32(n.percent()) }, n.tone().IndicatorColor)
			default:
				RenderPillStatusGlyph(n.tone, p)
			}
		})
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(24), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
			ui.Show(n.opens, n.disclosure, n.title)
		})
		ui.Show(func() bool { return n.tone().Progress }, func() {
			pillPercent(func() int { return int(math.Round(n.percent())) }, p.Text)
		})
		type action struct {
			label string
			tone  s.Color
		}
		ui.DynamicOn(func() action {
			if !n.acts() {
				return action{}
			}
			return action{n.model().ActionLabel, n.tone().ControlColor}
		}, func(a action) {
			if a.label != "" {
				pillAction(a.label, a.tone, n.act)
			}
		})
		ui.Show(n.closes, func() {
			pillClose(n.CloseLabel, p.Text, func() { n.model().OnClose() }).
				Style(s.When(n.acts, s.Margin(0, 0, 0, PillCloseJoinMargin)))
		})
	})
}

func (n pillNotice) percent() float64 {
	if p := n.model().Progress; p != nil {
		return *p
	}
	return 0
}

func (n pillNotice) act() {
	m := n.model()
	if m.OnAction != nil {
		m.OnAction()
	}
	if !m.KeepOpenOnAction && m.OnClose != nil {
		m.OnClose()
	}
}

// disclosure is the title as the button that shows all the text.
func (n pillNotice) disclosure() {
	ui.ButtonBase().Key("notif-disclosure").Style(s.Width(s.Fill), s.Height(24), s.Align(s.Center), s.Justify(s.Start)).
		Label(func() string { return n.model().Title + ". " + n.model().Body }).
		Tooltip(func() string {
			if n.open() {
				return n.CollapseHint
			}
			return n.ExpandHint
		}).
		Expanded(n.open).OnClick(n.OnToggleExpand).Children(n.title)
}

// title is what the line says, which turns into another line softly.
func (n pillNotice) title() {
	type said struct {
		title string
		open  bool
	}
	RenderPillSwap(func() said { return said{n.model().Title, n.open()} }, func(v said) {
		color := n.tone().TitleColor
		if v.open {
			ui.Text(v.title).Style(s.FontSize(FontBody), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(color), s.SingleLine(true), s.Ellipsis("…"))
			return
		}
		ui.DynamicOn(func() pillLine { return pillLine{v.title, n.model().Body, n.box().line} }, func(l pillLine) { l.render(color, n.Palette.Muted) })
	}).Style(s.Width(s.Fill))
}

// details is all the text, under the line.
func (n pillNotice) details() {
	rule := n.Palette.Text.Alpha(0.09)
	if HighContrast() {
		rule = n.Palette.Border
	}
	goes := s.Of(ComesAndGoes(ui.Animation{Duration: pillEnterDuration, Ease: PillFluidEase}, 0), s.Exit(s.Opacity(0)))
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(rule), goes)
	ui.Box().Style(s.Width(s.Fill), s.Padding(12, 12, 11, 12), goes).Children(func() {
		ui.Text(func() string { return n.model().Body }).Style(s.FontSize(FontBody), s.TextColor(n.Palette.Muted)).Selectable()
	})
}
