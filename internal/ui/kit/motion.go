package kit

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/labelmotion"
	"kong/internal/ui/live"
)

// Unified motion language for Kong across Snappy (default), Natural, Overdrive,
// and Off / system Reduce Motion. Every surface reads its curves, springs,
// press feedback, popover origin transitions, and dialog transitions from here
// so identical state changes feel cohesive across desktop, narrow, phone,
// light, and dark modes with zero idle frame cost at rest.

var (
	MotionEaseOut     = PixelEaseOut
	MotionEaseBackOut = ui.CubicBezier(0.34, 1.56, 0.64, 1)

	// motionInstantDrag is used for DraggableOptions.Animation when motion is
	// disabled. Never pass zero ui.Animation{}, which MyGo interprets as Smooth's
	// 500ms default spring.
	MotionInstantDrag = ui.Animation{Duration: time.Nanosecond}
)

// MotionFrameRate is how many times a second something that glides without end
// is drawn, for Painter.AnimationFrameRate. Fewer shows as stutter: the eye
// follows what glides, and a window whose only motion runs at 30 looks slow as
// a whole. Pixel sprites, which jump from cell to cell, keep steps of their own.
const MotionFrameRate = 60

// StreamRevealMotionScale returns the gentler pacing multiplier used for
// streaming text reveal so Snappy/Overdrive stay crisp without rushing prose.
func StreamRevealMotionScale(mode MotionMode) float32 {
	switch mode {
	case MotionSnappy:
		return 1.15
	case MotionOverdrive:
		return 1.28
	default:
		return 1.0
	}
}

func MotionPressDownAnim(mode MotionMode) ui.Animation {
	switch mode {
	case MotionNatural:
		return ui.Animation{Duration: 80 * time.Millisecond, Ease: MotionEaseOut}
	case MotionOverdrive:
		return ui.Animation{Duration: 55 * time.Millisecond, Ease: MotionEaseOut}
	default:
		return ui.Animation{Duration: 65 * time.Millisecond, Ease: MotionEaseOut}
	}
}

func MotionPressReleaseAnim(mode MotionMode) ui.Animation {
	switch mode {
	case MotionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: 0.08, Precision: 0.002}}
	case MotionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 185 * time.Millisecond, Bounce: 0.18, Precision: 0.002}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 180 * time.Millisecond, Bounce: 0.06, Precision: 0.002}}
	}
}

func MotionMicroAnim(mode MotionMode) ui.Animation {
	switch mode {
	case MotionNatural:
		return ui.Animation{Duration: 150 * time.Millisecond, Ease: MotionEaseOut}
	case MotionOverdrive:
		return ui.Animation{Duration: 105 * time.Millisecond, Ease: MotionEaseOut}
	default:
		return ui.Animation{Duration: 120 * time.Millisecond, Ease: MotionEaseOut}
	}
}

func MotionControlAnim(mode MotionMode) ui.Animation {
	switch mode {
	case MotionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 245 * time.Millisecond, Bounce: 0.04, Precision: 0.001}}
	case MotionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 195 * time.Millisecond, Bounce: 0.20, Precision: 0.001}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 195 * time.Millisecond, Bounce: 0.02, Precision: 0.001}}
	}
}

func MotionSelectionGlideAnim(mode MotionMode) ui.Animation {
	switch mode {
	case MotionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 250 * time.Millisecond, Bounce: 0.08, Precision: 0.001}}
	case MotionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 190 * time.Millisecond, Bounce: 0.16, Precision: 0.001}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 205 * time.Millisecond, Bounce: 0.03, Precision: 0.001}}
	}
}

func MotionPopoverAnim(mode MotionMode) ui.Animation {
	switch mode {
	case MotionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 215 * time.Millisecond, Bounce: 0.05, Precision: 0.001}}
	case MotionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 175 * time.Millisecond, Bounce: 0.14, Precision: 0.001}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 185 * time.Millisecond, Bounce: 0.02, Precision: 0.001}}
	}
}

func MotionDisclosureAnimForMode(mode MotionMode) ui.Animation {
	switch mode {
	case MotionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: 0.06, Precision: 0.001}}
	case MotionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 180 * time.Millisecond, Bounce: 0.15, Precision: 0.001}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 190 * time.Millisecond, Bounce: 0.02, Precision: 0.001}}
	}
}

func MotionScrollGlideAnimForMode(mode MotionMode) ui.Animation {
	switch mode {
	case MotionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 290 * time.Millisecond, Bounce: 0, Precision: 0.25}}
	case MotionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: 0.04, Precision: 0.25}}
	default:
		return ui.Animation{Duration: 180 * time.Millisecond, Ease: MotionEaseOut}
	}
}

func MotionDragSettleAnimForMode(mode MotionMode) ui.Animation {
	switch mode {
	case MotionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 270 * time.Millisecond, Bounce: 0.04, Precision: 0.25}}
	case MotionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 250 * time.Millisecond, Bounce: 0.14, Precision: 0.25}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 210 * time.Millisecond, Bounce: 0.02, Precision: 0.25}}
	}
}

func MotionSheetAnimForMode(mode MotionMode) ui.Animation {
	switch mode {
	case MotionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 300 * time.Millisecond, Bounce: 0.04, Precision: 0.25}}
	case MotionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 275 * time.Millisecond, Bounce: 0.12, Precision: 0.25}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 240 * time.Millisecond, Bounce: 0.02, Precision: 0.25}}
	}
}

func MotionNavPushAnimForMode(mode MotionMode) ui.Animation {
	switch mode {
	case MotionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 305 * time.Millisecond, Bounce: 0, Precision: 0.25}}
	case MotionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 270 * time.Millisecond, Bounce: 0.06, Precision: 0.25}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 235 * time.Millisecond, Bounce: 0, Precision: 0.25}}
	}
}

// adaptiveDialogScrimAlpha returns balanced modal backdrop scrim opacity for
// Light and Dark modes so dialogs read crisply without muddying Light mode or
// under-contrasting Dark mode.
func AdaptiveDialogScrimAlpha(dark bool) float32 {
	if dark {
		return 0.54
	}
	return 0.30
}

// ApplyInteractivePressScale gives pressable buttons and rows crisp Apple-style
// tactile compression on pointer-down and a damped spring recovery on release,
// on desktop and touch alike, and costs nothing at rest.
func ApplyInteractivePressScale(el ui.Element, desktopScale, touchScale float32, disableMotion bool) {
	ApplyInteractivePressScaleTarget(el, el, desktopScale, touchScale, disableMotion)
}

// ApplyInteractivePressScaleTarget has visualEl shrink while pressEl is pressed,
// so that pressEl keeps its size under the finger and a tap on its rim is no
// miss. For that reason a control that is its own visual does not shrink where
// a finger presses it.
func ApplyInteractivePressScaleTarget(pressEl, visualEl ui.Element, desktopScale, touchScale float32, disableMotion bool) {
	touch := UsesTouchControls()
	if disableMotion || MotionContextDisabled() || pressEl == visualEl && touch {
		return
	}
	pressed := desktopScale
	if touch {
		pressed = touchScale
	}
	if pressed <= 0 || pressed >= 1 {
		pressed = 0.97
	}
	mode := MotionContextMode()
	down, up := MotionPressDownAnim(mode), MotionPressReleaseAnim(mode)
	scale := ui.NewAnimated(1, up)
	pressEl.OnPress(func(on bool) {
		if on {
			scale.Animate(pressed, down)
		} else {
			scale.Animate(1, up)
		}
	})
	visualEl.Style(ui.LivePose(ui.AnimatedPose{Scale: scale}))
}

// touchReleaseSlop is how far beside a button a finger may lift and still press
// it, as on iOS.
const touchReleaseSlop = float32(18)

// BindTouchClick has a finger press btn as on iOS: one that drifts a little, or
// lifts a little beside it, still does. In what scrolls, and below an element
// with an OnScroll, such a finger scrolls instead.
func BindTouchClick(btn ui.Element, onClick func()) {
	if onClick == nil {
		return
	}
	btn.OnClick(onClick)
	if !UsesTouchControls() {
		return
	}
	btn.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind != ui.PointerRelease || ev.Button != 0 {
			return
		}
		at, box := ui.Point{X: ev.X, Y: ev.Y}, btn.Bounds()
		in := ui.Rect{W: box.W, H: box.H}
		near := ui.Rect{X: -touchReleaseSlop, Y: -touchReleaseSlop, W: box.W + 2*touchReleaseSlop, H: box.H + 2*touchReleaseSlop}
		if !in.Contains(at) && near.Contains(at) {
			onClick()
		}
	})
}

// DesktopPressScaleFromTouch derives a restrained macOS mouse-down scale from a
// touch press scale so existing touch-tuned call sites automatically feel crisp
// and never rubbery on desktop pointers.
func DesktopPressScaleFromTouch(touchScale float32) float32 {
	if touchScale <= 0 || touchScale >= 1 {
		return 0.975
	}
	// Dampen touch compression slightly for fine pointer clicks:
	// 0.92 -> 0.955, 0.95 -> 0.97, 0.96 -> 0.976, 0.98 -> 0.988.
	return 1 - (1-touchScale)*0.60
}

// motion gives el the transition of the window's animation style, unless
// nothing moves there. of is given that style.
func motion(el ui.Element, of func(mode MotionMode) *ui.Transition, more ...s.Attr) ui.Element {
	if MotionContextDisabled() {
		return el
	}
	return el.Style(ui.Animate(of(MotionContextMode()))).Style(more...)
}

// ComesAndGoes has an element play its s.Enter and s.Exit, and nothing else:
// what follows a finger is not to trail behind it. leaves is how long the Exit
// takes, or zero for as long as the Enter.
func ComesAndGoes(come ui.Animation, leaves time.Duration) s.Attr {
	if MotionContextDisabled() {
		return s.Of()
	}
	// A transition that names nothing animates all there is. The radius stays, so
	// naming it animates nothing.
	t := &ui.Transition{Animation: come, Radius: true, ExitDuration: leaves}
	if leaves != 0 {
		t.ExitEase = MotionEaseOut
	}
	return ui.Animate(t)
}

// popoverLeaves is how long a menu takes to go.
const popoverLeaves = 130 * time.Millisecond

// ApplyAttachedPopoverMotion has a popover grow out of what opened it and shrink
// back there, without touching how its panel is laid out. It goes the way it
// came, only quicker: the user is done with it.
func ApplyAttachedPopoverMotion(panel ui.Element) {
	motion(panel, func(mode MotionMode) *ui.Transition {
		return &ui.Transition{Animation: MotionPopoverAnim(mode), Pose: true, Opacity: true, ExitDuration: popoverLeaves, ExitEase: ui.EaseOut}
	}, s.Enter(s.Opacity(0.01), s.Scale(0.97)), s.Exit(s.Opacity(0), s.Scale(0.97)))
}

// ApplyAdaptiveDialogMotion lets a dialog in the middle of a window come in and
// go softly. A sheet, which comes from the window's edge and goes back there, has
// SheetLeaves instead.
func ApplyAdaptiveDialogMotion(backdrop, panel ui.Element) {
	motion(backdrop, func(MotionMode) *ui.Transition {
		return &ui.Transition{Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: MotionEaseOut},
			Opacity: true, Colors: true, ExitDuration: 110 * time.Millisecond}
	}, s.Enter(s.Opacity(0.01)), s.Exit(s.Opacity(0)))
	motion(panel, func(mode MotionMode) *ui.Transition {
		return &ui.Transition{Animation: MotionPopoverAnim(mode), Position: true, Size: true, Colors: true, Shadow: true,
			ExitDuration: 120 * time.Millisecond, ExitEase: MotionEaseOut}
	}, s.Enter(s.Scale(0.97), s.Opacity(0.01)), s.Exit(s.Scale(0.97), s.Opacity(0)))
}

// ApplyCollapseTransition smoothly reveals and collapses inline banners,
// disclosures, and secondary form rows without abrupt layout snaps.
func ApplyCollapseTransition(el ui.Element) ui.Element {
	return motion(el, func(mode MotionMode) *ui.Transition {
		return &ui.Transition{Animation: MotionDisclosureAnimForMode(mode), Position: true, Size: true, Colors: true, Shadow: true,
			ExitDuration: 135 * time.Millisecond, ExitEase: MotionEaseOut}
	}, s.Enter(s.Collapse(true), s.Opacity(0), s.Blur(1.5)), s.Exit(s.Collapse(true), s.Opacity(0), s.Blur(1.5)))
}

// ApplyFadeEnter lets el come in softly where something else stood a moment
// ago. What is there as its parent first shows stands at once.
func ApplyFadeEnter(el ui.Element) ui.Element {
	return motion(el, func(MotionMode) *ui.Transition {
		return &ui.Transition{Animation: ui.Animation{Duration: 220 * time.Millisecond, Ease: MotionEaseOut},
			Position: true, Size: true, Colors: true, Shadow: true}
	}, s.Enter(s.Opacity(0)))
}

// ApplyHoverColorTransition smoothly interpolates background, border, and
// shadow changes on interactive surfaces (buttons, rows, chips, inputs) so
// pointer hover and focus states never snap abruptly.
func ApplyHoverColorTransition(el ui.Element) ui.Element {
	return motion(el, func(mode MotionMode) *ui.Transition {
		dur := 120 * time.Millisecond
		if mode == MotionNatural {
			dur = 145 * time.Millisecond
		}
		return &ui.Transition{Animation: ui.Animation{Duration: dur, Ease: MotionEaseOut}, Colors: true, Shadow: true}
	})
}

// ApplySharedSelectionMatch glides a shared selection highlight or pill from
// the previously selected element to the newly selected one. It is always
// ordered below flow siblings.
//
// Every element between the gliding ones and their closest common parent
// takes its children with HoldSelection.
func ApplySharedSelectionMatch(el ui.Element, matchKey any) ui.Element {
	el.Style(s.ZIndex(-1))
	for h := holding.Value(); h != nil; h = h.outer {
		h.highlights.OwnedWrite().Update(func(n int) int { return n + 1 })
		ui.OnCleanup(func() { h.highlights.Update(func(n int) int { return n - 1 }) })
	}
	if matchKey == nil {
		return el
	}
	return motion(el, func(mode MotionMode) *ui.Transition {
		return &ui.Transition{Animation: MotionSelectionGlideAnim(mode), Match: matchKey, Position: true, Size: true, Colors: true, Shadow: true}
	})
}

// holder is an element that may hold a shared highlight.
type holder struct {
	outer      *holder
	highlights ui.Signal[int]
}

var holding = ui.NewShared[*holder](nil)

// HoldSelection gives el its children, as el.Children does, for an element
// that may hold the highlight of ApplySharedSelectionMatch, as a row of a
// list or a section of rows. The highlight starts its glide over the row it
// leaves, and a ZIndex orders only siblings: the element holding it paints
// under its own siblings, so that the highlight passes behind their text
// instead of wiping it out on the way.
func HoldSelection(el ui.Element, children func()) ui.Element {
	h := holds(el, holding.Value())
	return el.Children(func() { holding.With(h, children) })
}

// holds makes el a holder in outer.
func holds(el ui.Element, outer *holder) *holder {
	h := &holder{outer: outer}
	el.Style(s.When(func() bool { return h.highlights.Get() > 0 }, s.ZIndex(-1)))
	return h
}

// loadingShowsAfter is how long something loads before a sign of it shows. A
// spinner that comes and goes sooner reads as a flicker, not as progress.
const loadingShowsAfter = 200 * time.Millisecond

// LoadingLasts follows loading, and tells once it has gone on long enough to
// show.
func LoadingLasts(loading func() bool) func() bool {
	c := ui.Current()
	lasts := ui.NewSignal(false)
	stop := func() {}
	ui.OnCleanup(func() { stop() })
	ui.Watch(live.Of(loading), func(on, _ bool) {
		stop()
		stop = func() {}
		if on {
			stop = c.After(loadingShowsAfter, func() { lasts.Set(true) })
		}
		lasts.Set(false)
	})
	return lasts.Get
}

// ShowLoadingLate keeps el, a view shown only while its content loads, unseen
// at first, so that content arriving at once does not flash a spinner.
func ShowLoadingLate(el ui.Element) ui.Element {
	lasts := LoadingLasts(func() bool { return true })
	return el.Style(s.When(func() bool { return !lasts() }, s.Opacity(0)))
}

// ApplySmoothWidthTransition springs an element's width and colors smoothly
// while leaving height driven immediately by layout (ideal for toolbar pills
// and action buttons).
func ApplySmoothWidthTransition(el ui.Element) ui.Element {
	return motion(el, func(mode MotionMode) *ui.Transition {
		return &ui.Transition{Animation: MotionControlAnim(mode), Width: true, Colors: true, Shadow: true}
	})
}

// contentMotion animates what el shows as it changes, as t says at the pace of
// anim.
func contentMotion(el ui.Element, t ui.ContentTransition, anim func(MotionMode) ui.Animation) ui.Element {
	if MotionContextDisabled() {
		return el
	}
	t.Animation = anim(MotionContextMode())
	return el.ContentTransition(t)
}

// ApplyContentMorphTransition morphs a text that changes in place, character by
// character (status labels, action badges, picker summaries).
func ApplyContentMorphTransition(textEl ui.Element) ui.Element {
	return contentMotion(textEl, ui.ContentTransition{Morph: true}, MotionControlAnim)
}

// ApplySubtleFadeEnterExit gives inline banners, chips, and contextual rows a
// calm enter/exit with slight vertical travel and micro-blur.
func ApplySubtleFadeEnterExit(el ui.Element, yOffset float32) ui.Element {
	return motion(el, func(mode MotionMode) *ui.Transition {
		return &ui.Transition{Animation: MotionPopoverAnim(mode), Position: true, Size: true, Colors: true, Shadow: true,
			ExitDuration: 120 * time.Millisecond, ExitEase: MotionEaseOut}
	}, s.Enter(s.Y(yOffset), s.Opacity(0.01), s.Scale(0.97), s.Blur(1.5)), s.Exit(s.Y(yOffset), s.Opacity(0), s.Scale(0.97), s.Blur(1.5)))
}

// ApplyCardEnterExit has a card that opens over the page come from y beside its
// place and go back there. What is in it and where it stands changes at once.
func ApplyCardEnterExit(el ui.Element, y float32) ui.Element {
	return motion(el, func(mode MotionMode) *ui.Transition {
		return &ui.Transition{Animation: MotionPopoverAnim(mode), Colors: true, ExitDuration: popoverLeaves, ExitEase: ui.EaseOut}
	}, s.Enter(s.Y(y), s.Scale(0.97), s.Opacity(0)), s.Exit(s.Y(y), s.Scale(0.97), s.Opacity(0)))
}

// SwappingIcon shows one of two icons in the box every icon has: once swapped says so
// the second one grows in as the first shrinks away, as SF Symbols do.
func SwappingIcon(swapped func() bool, first, second func()) ui.Element {
	shown := live.Of(swapped)
	return ui.Box().Style(s.Width(UIIconSize), s.Height(UIIconSize), s.NoShrink(true)).Children(func() {
		swappedIcon(func() bool { return !shown() }, first)
		swappedIcon(shown, second)
	})
}

func swappedIcon(shown func() bool, draw func()) {
	at := func(gone, there float32) func() float32 {
		return func() float32 {
			if shown() {
				return there
			}
			return gone
		}
	}
	motion(ui.Box().AccessHidden(true).Style(s.Position(s.Absolute), s.Insets(0), s.Align(s.Center), s.Justify(s.Center), s.Opacity(at(0, 1)), s.Scale(at(.5, 1))),
		func(mode MotionMode) *ui.Transition {
			return &ui.Transition{Animation: Sharing(MotionMicroAnim(mode)), Opacity: true, Pose: true}
		}).Children(draw)
}

// ApplyNumericRollTransition rolls the digits of a number that changes, up as it
// grows and down as it shrinks.
func ApplyNumericRollTransition(textEl ui.Element) ui.Element {
	return contentMotion(textEl, ui.ContentTransition{Numeric: true}, MotionControlAnim)
}

// AgentShimmerStyle builds the labelmotion.Style for live shimmer status text.
func AgentShimmerStyle(dark bool, p Palette, base s.Color, shimmer, disableMotion bool) labelmotion.Style {
	if !shimmer {
		return labelmotion.Style{DisableMotion: disableMotion}
	}
	primary, _, _ := PixelAccents(dark, p)
	return labelmotion.Style{
		DisableMotion: disableMotion,
		Shimmer:       true,
		Highlight:     labelmotion.AccentShimmerHighlight(dark, base, p.Text, primary),
		Glow:          labelmotion.AccentShimmerGlow(dark, primary),
	}
}

// MotionDisabled reports whether UI motion should be suppressed for motion mode or context accessibility.
func MotionDisabled(motion int) bool {
	if motion == int(MotionOff) {
		return true
	}
	c := ui.Current()
	return ui.Untrack(func() bool { return c.Preferences().ReduceMotion })
}

// GlideToTop scrolls to the top.
func GlideToTop(scroll *ui.ScrollState) {
	if MotionContextDisabled() {
		scroll.ScrollTo(0, 0)
		return
	}
	scroll.ScrollTo(0, 0, MotionScrollGlideAnimForMode(MotionContextMode()))
}

// Sharing is anim for a value between 0 and 1. The springs that move things rest
// a quarter of a pixel from where they go, which of such a value is a quarter of
// the way.
func Sharing(anim ui.Animation) ui.Animation {
	anim.Spring.Precision = min(anim.Spring.Precision, .001)
	return anim
}

// Moving is a value that goes to what target tells as state changes, at the pace
// of anim, or is there at once where nothing moves.
func Moving(target func() float32, anim ui.Animation, still bool) *ui.Animated {
	target = live.Of(target)
	if still {
		x := ui.NewAnimated(ui.Untrack(target), anim)
		ui.Watch(target, func(v, _ float32) { x.Jump(v) })
		return x
	}
	return ui.AnimateTo(target, anim)
}

// Progress is how far something is open, from 0 to 1.
func Progress(open func() bool) *ui.Animated {
	return Moving(func() float32 { return BoolToFloat(open()) }, MotionDisclosureAnimForMode(MotionContextMode()), MotionContextDisabled())
}
