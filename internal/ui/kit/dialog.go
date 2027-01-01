package kit

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// dialogOver is the key of a dialog over its shade.
type dialogOver struct{ shade uint64 }

type dialogShadeKey struct{}

// DialogBase is ui.DialogBase for a dialog that is a sheet on a phone. What
// darkens the page is an element of its own under the dialog, so that the sheet
// slides away as it came while the page lights up again: of a dialog that
// closes the engine moves one picture, its backdrop and all that is on it.
func DialogBase(c *ui.Context, open *bool, fn func(backdrop, panel ui.Element)) ui.Element {
	if !*open {
		return ui.DialogBase(c, open, fn)
	}
	var shade ui.Element
	ui.Overlay(c, func() {
		shade = ui.Box(c).Absolute().Top(0).Right(0).Bottom(0).Left(0).IgnoreInput(true).AccessHidden(true)
	})
	return ui.DialogBase(c.Key(dialogOver{shade.ID()}), open, func(backdrop, panel ui.Element) {
		*ui.Local(backdrop, dialogShadeKey{}, func() ui.Element { return shade }) = shade
		fn(backdrop, panel)
	})
}

// DialogShade is what darkens the page under the dialog of backdrop: an element
// of its own for one of DialogBase, else backdrop itself.
func DialogShade(backdrop ui.Element) ui.Element {
	if shade := *ui.Local(backdrop, dialogShadeKey{}, func() ui.Element { return backdrop }); shade.Valid() {
		return shade
	}
	return backdrop
}

// SheetComesUp brings a sheet up from under the window's edge by its own height,
// however tall it is, from the frame it is new in. It returns how much of the
// sheet is still out of sight, from 1 to 0.
func SheetComesUp(c *ui.Context, panel ui.Element, isNew bool, anim ui.Animation) float32 {
	away := comesIn(c, panel, isNew, anim)
	if away > 0 {
		panel.TranslatePercent(0, 100*away)
	}
	if grows := (ui.ElementTransition{Animation: &anim, Position: true, Height: true, ExitDuration: -1}); !MotionContextDisabled(c) {
		panel.Transition(grows) // to what it shows next
	}
	return away
}

func comesIn(c *ui.Context, panel ui.Element, isNew bool, anim ui.Animation) float32 {
	const comes = "comes-in"
	if MotionContextDisabled(c) {
		return panel.Jump(comes, 0)
	}
	if isNew {
		panel.Jump(comes, 1)
	}
	anim.Spring.Precision = 0.001
	return min(1, max(0, panel.AnimateTo(comes, 0, anim)))
}

type pageOverKey struct{}

// PageOver is for a dialog of DialogBase whose panel is a page of its own over a
// phone's whole window: it comes in from the right, over a page that shade
// darkens, and goes back there, as the swipe to the right does with it
// (BackSwipe).
func PageOver(c *ui.Context, backdrop, panel ui.Element, shade float32) {
	was := ui.Local(panel, pageOverKey{}, func() bool { return false })
	away := comesIn(c, panel, !*was, MotionNavPushAnimForMode(MotionContextMode(c)))
	*was = true
	if away > 0 {
		panel.TranslatePercent(100*away, 0).Shadow(-8, 0, 26, 0, ui.RGBA(0, 0, 0, 0.24))
	}
	w, _ := c.Size()
	leaves(c, backdrop, ui.Motion{X: w, Opacity: 1})
	DialogShade(backdrop).Background(ui.RGBA(0, 0, 0, shade*(1-away)))
}

// sheetLeaves is how long a sheet takes to slide away that a button closes. One
// a finger throws goes at the finger's speed.
const sheetLeaves = 200 * time.Millisecond

// SheetLeaves has the sheet on backdrop, which reaches down pixels from its top
// to the bottom of the window, slide down when it closes, and the page under it
// light up in the same time.
func SheetLeaves(c *ui.Context, backdrop ui.Element, down float32) {
	leaves(c, backdrop, ui.Motion{Y: down, Opacity: 1})
}

func leaves(c *ui.Context, backdrop ui.Element, to ui.Motion) {
	at := ui.ElementTransition{Duration: -1, ExitDuration: -1}
	shade, sheet := at, at
	if !MotionContextDisabled(c) {
		shade.ExitDuration, shade.ExitEase, shade.Exit = sheetLeaves, MotionEaseOut, &ui.Motion{Opacity: 0}
		sheet.ExitDuration, sheet.ExitEase, sheet.Exit = sheetLeaves, MotionEaseOut, &to
	}
	if dark := DialogShade(backdrop); dark.ID() != backdrop.ID() {
		dark.Transition(shade)
	} else {
		sheet.Exit = shade.Exit
	}
	backdrop.Transition(sheet)
}

// SheetGone has the sheet on backdrop, which a finger has already taken out of
// sight, go without sliding away once more: a page too.
func SheetGone(backdrop, panel ui.Element) {
	for _, e := range []ui.Element{DialogShade(backdrop), backdrop, panel} {
		e.Background(ui.Color{}).Transition(ui.ElementTransition{Duration: -1, ExitDuration: -1})
	}
	panel.Opacity(0)
}
