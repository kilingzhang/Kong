package kit

import (
	"slices"
	"time"

	"github.com/egoist/mygo/plugins/glass"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/live"
)

// A sheet comes up from the lower edge of a phone. It follows a finger that
// takes it by its head, and goes back down when the finger throws it, for a
// press beside it and for Escape. The page under it steps back and darkens as
// far as it is up. PhonePopoverOrSheet and Dialog show sheets on a phone and
// something else on a computer.

// sheet is a sheet over the page of a window.
type sheet struct {
	key string
	// up goes from 0, out of sight, to 1, at its place.
	up *ui.Animated
	// shown is how far a finger has it from its place, and away how far from
	// there it is out of sight.
	shown ui.Signal[ui.Point]
	away  ui.Signal[float32]
}

// down is how much of the sheet a finger has taken out of sight, from 0 to 1.
func (sh *sheet) down() float32 {
	return max(0, min(1, sh.shown.Get().Y/max(1, sh.away.Get())))
}

// SheetsUp is how far the page is behind a sheet, from 0 to 1.
func SheetsUp() float32 {
	up := float32(0)
	for _, sh := range here().sheets.Get() {
		up = max(up, min(1, sh.up.Get())*(1-sh.down()))
	}
	return up
}

// PageBehindSheet reports whether a sheet is over the page, for what moves
// there to rest.
func PageBehindSheet() bool { return len(here().sheets.Get()) > 0 }

// SheetShown reports whether the sheet named key is in sight, also as it goes.
func SheetShown(key string) bool {
	return slices.ContainsFunc(here().sheets.Get(), func(sh *sheet) bool { return sh.key == key })
}

// SheetOpen is whether the sheet named key is open, for one that is opened from
// elsewhere than where it is made.
func SheetOpen(key string) *ui.Signal[bool] {
	opens := here().opens
	if opens[key] == nil {
		opens[key] = ui.NewSignal(false)
	}
	return opens[key]
}

// StepsBack has page, which lies under the sheets, go back a little as one comes
// up, as the system's do.
func StepsBack(page ui.Element) ui.Element {
	if MotionContextDisabled() {
		return page
	}
	return page.Style(s.Dynamic(func() s.Attr {
		up := SheetsUp()
		if up <= 0.005 {
			return s.Attr{}
		}
		return s.Of(s.Scale(1-0.055*up), s.Y(-6*up), s.Radius(18), s.Overflow(s.Clip))
	}))
}

// newSheet has a sheet that is open while open is.
func newSheet(key string, open *ui.Signal[bool]) *sheet {
	come := Sharing(MobileSheetAnim())
	still, w, from := MotionContextDisabled(), here(), float32(0)
	for _, was := range append(slices.Clone(w.sheets.Peek()), w.gone) {
		if was != nil && was.key == key && open.Peek() { // its window is made anew, and it stays up
			from = was.up.Peek()
		}
	}
	sh := &sheet{key: key, up: ui.NewAnimated(from, come)}
	follow := func(on bool) {
		switch {
		case still:
			sh.up.Jump(BoolToFloat(on))
		case on:
			sh.up.Animate(1, come)
		case sh.down() > 0.9: // a finger has taken it away
			sh.up.Jump(0)
		default:
			sh.up.Animate(0, ui.Animation{Duration: sheetLeaves, Ease: MotionEaseOut})
		}
	}
	// What it makes goes as it changes, and with the sheet's owner.
	ui.Watch(func() bool { return open.Get() || sh.up.Get() > 0.005 }, func(on, _ bool) {
		if !on {
			return
		}
		w.sheets.Update(func(all []*sheet) []*sheet { return append(slices.Clone(all), sh) })
		ui.OnCleanup(func() {
			w.gone = sh
			w.sheets.Update(func(all []*sheet) []*sheet {
				return slices.DeleteFunc(slices.Clone(all), func(o *sheet) bool { return o == sh })
			})
		})
	})
	ui.Watch(open.Get, func(on, _ bool) { follow(on) })
	return sh
}

// asks is open for a dialog that a press beside it, Escape or a finger closes:
// shut, unless nil, closes it then in place of setting open, or keeps it by doing
// nothing.
func asks(open *ui.Signal[bool], shut func()) *ui.Signal[bool] {
	if shut == nil {
		return open
	}
	shown, asked := ui.NewSignal(ui.Untrack(open.Get)), ui.NewSignal(0)
	ui.Watch(open.Get, func(on, _ bool) { shown.Set(on) })
	ui.Watch(shown.Get, func(on, _ bool) {
		if !on && open.Peek() {
			shut()
			live.Changed()
			asked.Update(func(n int) int { return n + 1 })
		}
	})
	// Once open follows what shut did.
	ui.Watch(asked.Get, func(_, _ int) { shown.Set(open.Peek()) })
	return shown
}

// sheetLeaves is how long a sheet or a page takes to slide away that a button
// closes. One a finger throws goes at the finger's speed.
const sheetLeaves = 200 * time.Millisecond

// sheetHead is how far down a sheet a finger may take it, unless it says so.
const sheetHead = float32(56)

type sheetOpts struct {
	key, title string
	// rim is the color of its edge, and shade how dark the page under it gets.
	rim   s.Color
	shade float32
	// head is how far down from its top a finger may take it.
	head float32
	// heads, when set, says so where that changes.
	heads func() float32
	// grows has a finger that pulls it up, or a press on its grabber, make it
	// taller.
	grows bool
	// shut closes it (asks).
	shut func()
}

// sheetPull is what a finger does with a sheet.
type sheetPull struct{ held, tall *ui.Signal[bool] }

// showSheet has a sheet at the bottom of a phone while open is true, which dress
// styles and fills.
func showSheet(open *ui.Signal[bool], o sheetOpts, dress func(backdrop, panel ui.Element, pull sheetPull)) {
	open = asks(open, o.shut)
	sh := newSheet(o.key, open)
	if o.head == 0 {
		o.head = sheetHead
	}
	come := Sharing(MobileSheetAnim())
	comes := ui.Animate(&ui.Transition{Animation: come, Position: true, Height: true, ExitDuration: sheetLeaves, ExitEase: MotionEaseOut})
	unseen := s.Of(s.Background(s.Transparent), s.Opacity(1))
	below := s.TranslatePercent(0, 100)
	if MotionContextDisabled() {
		comes = s.Of()
	}
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		offset := ui.NewSignal(ui.Point{})
		pull := sheetPull{held: ui.NewSignal(false), tall: ui.NewSignal(false)}
		sh.shown.OwnedWrite().Set(ui.Point{}) // It may have been thrown away before.

		backdrop.Style(s.Align(s.Stretch), s.Justify(s.End), ComesAndGoes(come, sheetLeaves), s.Enter(unseen), s.Exit(unseen), s.Dynamic(func() s.Attr {
			return s.Background(s.RGBA(0, 0, 0, o.shade*(1-sh.down())))
		}))
		// The focus stays on the sheet, not in its first text field: putting the
		// keyboard away would bring it straight back.
		panel.TabStop(false).FocusRing(false).Label(o.title)
		panel.Style(s.Width(s.Fill), s.Overflow(s.Clip), s.Radius(20, 20, 0, 0), comes, s.Enter(below), s.Exit(below), s.Dynamic(func() s.Attr {
			// It resists a finger that pulls it up.
			return s.Y(max(0, -sh.shown.Get().Y) * 0.78)
		}))

		room := &ui.Rect{}
		ui.Watch(func() float32 { return max(GestureSheetDismissDist*1.5, panel.Size().Get().Height+24) }, func(away, _ float32) { sh.away.Set(away) })
		ui.Watch(func() ui.Rect {
			up := float32(20)
			if o.grows && !pull.tall.Get() {
				up = 72
			}
			return ui.Rect{Y: -up, H: sh.away.Get() + up}
		}, func(r, _ ui.Rect) { *room = r })
		panel.Draggable(offset, ui.DraggableOptions{
			Where: func(_, y float32) bool {
				if o.heads != nil {
					return y <= o.heads()
				}
				return y <= o.head
			},
			Axis: s.Vertical, Bounds: room, Animation: come, Dragging: pull.held, Shown: &sh.shown,
			Snap: func(at ui.Point) ui.Point {
				if o.grows && at.Y <= -GestureSheetExpandThreshold && !pull.tall.Peek() {
					pull.tall.Set(true)
					PlayTouchHapticSelection()
				}
				if at.Y >= GestureSheetDismissDist*0.5 {
					return ui.Point{Y: sh.away.Peek()}
				}
				return ui.Point{}
			},
			OnDragEnd: func(ui.Point) {
				if offset.Peek().Y > 0 {
					PlayTouchHapticLight()
				}
			},
		})
		ui.Watch(func() bool {
			return !pull.held.Get() && offset.Get().Y > 0 && sh.shown.Get().Y >= sh.away.Get()-24
		}, func(gone, _ bool) {
			if gone {
				open.Set(false)
			}
		})
		t := Theme()
		DrawSheetCrystalRim(panel, t.Dark, HighContrast(), o.rim)
		// Its content may take the focus from it, for a field to type in at once.
		panel.Focus()
		dress(backdrop, panel, pull)
	})
}

// grabber is the bar at the head of a sheet, which widens while it is held.
func grabber(rim s.Color, held func() bool) {
	bar := ui.Box().Style(s.Width(36), s.Height(4.5), s.Radius(2.25), s.Background(rim.Alpha(0.85)),
		s.When(held, s.Width(44), s.Background(s.Palette.Text.Alpha(0.42))))
	motion(bar, func(MotionMode) *ui.Transition {
		return &ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: PixelEaseOut}, Width: true, Colors: true}
	})
}

// PhoneSheetPadX is the margin on both sides of a sheet's content.
const PhoneSheetPadX = float32(14)

type PhonePopoverSheetOpts struct {
	Key  string
	Open *ui.Signal[bool]
	// Title names it for assistive technology.
	Title     string
	SheetBg   s.Color
	BorderCol s.Color
	// DragHeaderHeight is how far down from its top a finger may take a sheet.
	DragHeaderHeight float32
	// DragHeader, when set, says so where that changes.
	DragHeader func() float32
	// OnOpenSheet runs as it opens as a sheet.
	OnOpenSheet func()
	// Place is where it stands beside its anchor on a computer.
	Place ui.Placement
}

// PhonePopoverOrSheet shows what build makes beside anchor while opts.Open is
// true, or as a sheet on a phone.
func PhonePopoverOrSheet(anchor ui.Element, opts PhonePopoverSheetOpts, build func(panel ui.Element, sheet bool)) {
	c := ui.Current()
	if !IsPhoneWorkspace() {
		ui.PopoverBase(anchor, opts.Open, func(panel ui.Element) {
			panel.Label(opts.Title).Style(s.Dynamic(func() s.Attr {
				size, in := c.Size().Get(), c.SafeArea().Get()
				return s.Of(s.MaxWidth(max(240, size.Width-in.Left-in.Right-24)), s.MaxHeight(max(220, size.Height-in.Top-in.Bottom-28)))
			}))
			ApplyAttachedPopoverMotion(panel)
			build(panel, false)
		}, opts.Place)
		return
	}
	if opts.OnOpenSheet != nil {
		ui.Watch(opts.Open.Get, func(on, _ bool) {
			if on {
				opts.OnOpenSheet()
			}
		})
	}
	showSheet(opts.Open, sheetOpts{key: opts.Key, title: opts.Title, rim: opts.BorderCol, shade: 0.44, head: opts.DragHeaderHeight, heads: opts.DragHeader, grows: true},
		func(backdrop, panel ui.Element, pull sheetPull) {
			keyboard := func() bool { return c.SafeArea().Get().Bottom >= KeyboardIMEThreshold }
			backdrop.Style(s.Dynamic(func() s.Attr {
				in := c.SafeArea().Get()
				if !keyboard() {
					in.Bottom = 0
				}
				return s.Padding(max(20, in.Top+4), in.Right, in.Bottom, in.Left)
			}))
			ApplyMobileSheetGlass(panel, opts.SheetBg)
			panel.Style(s.Gap(8), s.Shadow(s.BoxShadow{Y: -4, Blur: 14, Color: s.RGBA(0, 0, 0, 0.22)}), s.Dynamic(func() s.Attr {
				tallest, foot := float32(82), max(14, c.SafeArea().Get().Bottom)
				if keyboard() {
					foot = 12
				}
				if keyboard() || pull.tall.Get() {
					tallest = 92
				}
				return s.Of(s.MaxHeight(s.Percent(tallest)), s.Padding(4, PhoneSheetPadX, foot, PhoneSheetPadX))
			}))
			pressed := ui.NewSignal(false)
			ui.ButtonBase().Style(s.Width(s.Fill), s.Height(22), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				TabStop(false).FocusRing(false).Label(opts.Title).
				OnPress(func(on bool) { pressed.Set(on) }).
				OnClick(func() {
					pull.tall.Update(func(on bool) bool { return !on })
					PlayTouchHapticSelection()
				}).
				Children(func() { grabber(opts.BorderCol, func() bool { return pull.held.Get() || pressed.Get() }) })
			build(panel, true)
		})
}

// ApplyMobileSheetGlass gives a sheet its ground, the color bg: of glass where
// the bars of a phone are of it.
func ApplyMobileSheetGlass(panel ui.Element, bg s.Color) {
	if bg.A == 0 {
		bg = s.Palette.Surface
	}
	bg.A = 255
	switch {
	case !MobileGlassContextActive():
		panel.Style(s.Background(bg))
	case useShaderBackdropGlass():
		tint := float32(0.56)
		if IsDark() {
			tint = 0.52
		}
		panel.Material(glass.Glass{Style: glass.Regular, Tint: bg.Alpha(tint), Clarity: 0.04})
	default:
		panel.Style(s.Background(bg.Alpha(0.92)))
	}
}

// MobileSwipeListState is what the rows of a list share that a finger swipes
// sideways.
type MobileSwipeListState struct {
	// OpenKey is the row that stands aside, for what can be done with it.
	OpenKey string
}

// MobileSwipeListStateFor is that of the window.
func MobileSwipeListStateFor() *MobileSwipeListState { return &here().swipes }
