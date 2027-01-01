package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// DialogOpts is what a dialog of Dialog is like.
type DialogOpts struct {
	// Key names it, and Title says to assistive technology what it is.
	Key, Title string
	// Width is how wide it is on a computer, where there is room.
	Width float32
	// Radius is that of its corners on a computer, 12 when zero.
	Radius float32
	// Top, Side and Bottom are the room between its edges and its content. A
	// phone's sheet adds that for its grabber and the home indicator.
	Top, Side, Bottom float32
	// Gap is between the parts of its content.
	Gap float32
	// Ground and Edge are its colors: those of a menu when not set.
	Ground, Edge s.Color
	// Shade is how dark the page behind it gets: AdaptiveDialogScrimAlpha when
	// zero.
	Shade float32
	// Shadow is what it casts on a computer: a dialog's when not set.
	Shadow s.BoxShadow
	// High has it stand near the top of a computer's window, as a palette whose
	// list grows and shrinks, not in the middle.
	High bool
	// Head is how far down from its top a finger may take a phone's sheet.
	Head float32
	// Shut closes it, when a press beside it, Escape or a finger does, in place
	// of setting open to false. One that leaves it open keeps it.
	Shut func()
}

// DialogRoom is where the content of a dialog finds itself.
type DialogRoom struct {
	// Sheet says it is a sheet at the bottom of a phone, not a panel in the
	// middle of a computer's window.
	Sheet bool
	// Height is the most there is for what scrolls between its title and its
	// buttons.
	Height func() float32
}

// Dialog asks or shows something over the page while open is true: in the middle
// of the window on a computer, and as a sheet from below on a phone. fill makes
// its content, one part below the other.
func Dialog(open *ui.Signal[bool], o DialogOpts, fill func(panel ui.Element, room DialogRoom)) {
	c := ui.Current()
	dark := IsDark()
	shadow, edge := float32(0.24), float32(0.12)
	if dark {
		shadow, edge = 0.52, 0.16
	}
	if o.Shade == 0 {
		o.Shade = AdaptiveDialogScrimAlpha(dark)
	}
	if o.Ground == (s.Color{}) {
		_, _, _, _, _, _, _, o.Ground = SettingsSurfacesFor(Theme())
	}
	if o.Edge == (s.Color{}) {
		o.Edge = s.Palette.Text.Alpha(edge)
	}
	if o.Shadow == (s.BoxShadow{}) {
		o.Shadow = DialogShadow(shadow)
	}
	if o.Radius == 0 {
		o.Radius = 12
	}
	look := s.Of(s.Direction(s.Vertical), s.Gap(o.Gap), s.Overflow(s.Clip), s.Background(o.Ground), s.Shadow(o.Shadow))
	if IsPhoneWorkspace() {
		dialogSheet(open, o, look, fill)
		return
	}

	// The room around it, and the most height it gets.
	around := func() ui.Insets {
		in := c.SafeArea().Get()
		top := max(20, in.Top+8)
		if o.High {
			top = max(56, in.Top+16)
		}
		return ui.Insets{Top: top, Right: max(16, in.Right+8), Bottom: max(16, in.Bottom+8), Left: max(16, in.Left+8)}
	}
	tallest := func() float32 {
		in := around()
		return max(240, c.Size().Get().Height-in.Top-in.Bottom)
	}
	ui.DialogBase(asks(open, o.Shut), func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(s.RGBA(0, 0, 0, o.Shade)), s.Dynamic(func() s.Attr {
			in := around()
			return s.Padding(in.Top, in.Right, in.Bottom, in.Left)
		}))
		if o.High {
			backdrop.Style(s.Justify(s.Start))
		}
		panel.Label(o.Title).Style(look, s.Radius(o.Radius), s.BorderWidth(1), s.BorderColor(o.Edge), s.Padding(o.Top, o.Side, o.Bottom, o.Side), s.Dynamic(func() s.Attr {
			in := around()
			wide := max(280, c.Size().Get().Width-in.Left-in.Right)
			if o.Width > 0 {
				wide = min(wide, o.Width)
			}
			return s.Of(s.Width(wide), s.MaxHeight(tallest()))
		}))
		ApplyAdaptiveDialogMotion(backdrop, panel)
		if UsesTouchControls() {
			// Putting the keyboard away must not bring it back (showSheet).
			panel.TabStop(false).FocusRing(false)
			panel.Focus()
		}
		fill(panel, DialogRoom{Height: func() float32 { return max(160, tallest()-136) }})
	})
}

// dialogSheet is Dialog on a phone.
func dialogSheet(open *ui.Signal[bool], o DialogOpts, look s.Attr, fill func(panel ui.Element, room DialogRoom)) {
	c := ui.Current()
	// The keyboard, the home indicator without it, and the most height it gets.
	below := func() (keyboard, home float32) {
		if in := c.SafeArea().Get(); in.Bottom >= KeyboardIMEThreshold {
			return in.Bottom, 0
		} else {
			return 0, in.Bottom
		}
	}
	tallest := func() float32 {
		top, room := max(12, c.SafeArea().Get().Top), c.Size().Get().Height
		if keyboard, _ := below(); keyboard > 0 {
			return max(180, room-top-keyboard-8)
		}
		return max(200, room-top)
	}
	showSheet(open, sheetOpts{key: o.Key, title: o.Title, rim: o.Edge, shade: o.Shade, head: o.Head, shut: o.Shut},
		func(backdrop, panel ui.Element, pull sheetPull) {
			backdrop.Style(s.Dynamic(func() s.Attr {
				in := c.SafeArea().Get()
				keyboard, _ := below()
				return s.Padding(max(12, in.Top), in.Right, keyboard, in.Left)
			}))
			panel.Style(look, s.Dynamic(func() s.Attr {
				_, home := below()
				return s.Of(s.MaxHeight(tallest()), s.Padding(max(22, o.Top), o.Side, o.Bottom+home, o.Side))
			}))
			ui.Row().Style(s.Position(s.Absolute), s.Top(8), s.Left(0), s.Right(0), s.Height(6), s.Align(s.Center), s.Justify(s.Center)).
				IgnoreInput(true).AccessHidden(true).Children(func() { grabber(o.Edge, pull.held.Get) })
			fill(panel, DialogRoom{Sheet: true, Height: func() float32 {
				_, home := below()
				return max(140, tallest()-128-home)
			}})
		})
}

// PageOpts is what a page of PageDialog is like.
type PageOpts struct {
	// Title says to assistive technology what it is.
	Title string
	// Ground is its color, and Shade how dark it makes the page beneath.
	Ground s.Color
	Shade  float32
	// Edge, when set, is how far from the left edge the swipe that leaves it may
	// start at most (BackSwipe).
	Edge float32
	// Only, when set, tells of a place of it whether a swipe that leaves it may
	// start there as things stand (BackSwipe).
	Only func(x, y float32) bool
	// Shut closes it, as for Dialog.
	Shut func()
}

// PageDialog shows a page of its own over a phone's whole window while open is
// true. It comes in from the right over the page it was opened from, and goes
// back there, also with a finger's swipe to the right (BackSwipe).
func PageDialog(open *ui.Signal[bool], o PageOpts, fill func(panel ui.Element)) {
	comes := ComesAndGoes(Sharing(MotionNavPushAnimForMode(MotionContextMode())), sheetLeaves)
	aside, unseen := s.TranslatePercent(100, 0), s.Of(s.Background(s.Transparent), s.Opacity(1))
	open = asks(open, o.Shut)
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		swipe := BackSwipe{Edge: o.Edge, Only: o.Only, Back: func() {
			PlayTouchHapticLight()
			open.Set(false)
		}}
		panel.Label(o.Title).Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip), s.Background(o.Ground),
			s.Shadow(s.BoxShadow{X: -8, Blur: 26, Color: s.RGBA(0, 0, 0, 0.24)}), comes, s.Enter(aside), s.Exit(aside))
		at := swipe.Follow(panel)
		backdrop.Style(comes, s.Enter(unseen), s.Exit(unseen), s.Dynamic(func() s.Attr {
			return s.Background(s.RGBA(0, 0, 0, o.Shade*(1-at.Gone())))
		}))
		fill(panel)
	})
}

// DialogShadow is what a dialog casts, as dark as alpha says.
func DialogShadow(alpha float32) s.BoxShadow {
	return s.BoxShadow{Y: 18, Blur: 48, Color: s.RGBA(0, 0, 0, alpha)}
}
