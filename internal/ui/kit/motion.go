package kit

import (
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/labelmotion"
)

// Unified motion language for Kong across Snappy (default), Natural, Overdrive,
// and Off / system Reduce Motion. Every surface reads its curves, springs,
// press feedback, popover origin transitions, and dialog transitions from here
// so identical state changes feel cohesive across desktop, narrow, phone,
// light, and dark modes with zero idle frame cost at rest.

var (
	MotionEaseOut     = PixelEaseOut
	motionEaseSharp   = ui.CubicBezier(0.19, 1, 0.22, 1)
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

type motionContextKey struct{}

type motionContextState struct {
	set  bool
	mode MotionMode
}

// setMotionContext publishes the active Kong motionMode onto the window root
// once per frame (from applyTheme) so stateless widget helpers can honor
// Animation Style: Off / Snappy / Natural / Overdrive alongside ReduceMotion.
func SetMotionContext(c *ui.Context, mode MotionMode) {
	if c == nil {
		return
	}
	st := ui.Local(c.Root(), motionContextKey{}, func() motionContextState { return motionContextState{} })
	st.set = true
	st.mode = mode
}

func MotionContextMode(c *ui.Context) MotionMode {
	if c == nil {
		return MotionSnappy
	}
	st := ui.Local(c.Root(), motionContextKey{}, func() motionContextState { return motionContextState{} })
	if !st.set {
		return MotionSnappy
	}
	return st.mode
}

func MotionContextDisabled(c *ui.Context) bool {
	if c == nil {
		return true
	}
	if c.Instant() || c.Preferences().ReduceMotion {
		return true
	}
	return MotionContextMode(c) == MotionOff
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
// tactile compression on pointer-down and a damped spring recovery on release
// across BOTH macOS desktop and touch viewports, while keeping zero map lookups,
// zero transform overhead, and zero animation frames at rest.
func ApplyInteractivePressScale(c *ui.Context, el ui.Element, desktopScale, touchScale float32, disableMotion bool) {
	ApplyInteractivePressScaleTarget(c, el, el, desktopScale, touchScale, disableMotion)
}

// ApplyInteractivePressScaleTarget drives press-scale animation from pressEl's
// pressed state while applying the Scale transform to visualEl, keeping pressEl's
// hit-test bounds unscaled so edge taps never miss on pointer-up.
// When pressEl and visualEl are the same element on touch viewports, scaling is
// skipped because shrinking the clickable node itself invalidates MyGo's
// pointer-up hit test on rim taps and aimTouch near-miss landings.
func ApplyInteractivePressScaleTarget(c *ui.Context, pressEl, visualEl ui.Element, desktopScale, touchScale float32, disableMotion bool) {
	if c == nil || disableMotion || MotionContextDisabled(c) {
		return
	}
	id := pressEl.ID()
	if id == visualEl.ID() && UsesTouchControls(c) {
		return
	}
	pressed := pressEl.Pressed()
	active := ui.Local(c.Root(), touchPressActiveKey{}, func() map[uint64]struct{} {
		return nil
	})
	if !pressed {
		if len(*active) == 0 {
			return
		}
		if _, ok := (*active)[id]; !ok {
			return
		}
	}
	pressedScale := desktopScale
	if UsesTouchControls(c) {
		pressedScale = touchScale
	}
	if pressedScale <= 0 || pressedScale >= 1 {
		pressedScale = 0.97
	}
	mode := MotionContextMode(c)
	target := float32(1)
	anim := MotionPressReleaseAnim(mode)
	if pressed {
		_, wasActive := (*active)[id]
		if *active == nil {
			*active = make(map[uint64]struct{}, 4)
		}
		(*active)[id] = struct{}{}
		if !wasActive {
			// Seed at rest (1.0) so pointer-down eases smoothly instead of
			// snapping on the first AnimateTo call.
			pressEl.Jump("touch-press-scale", 1)
		}
		target = pressedScale
		anim = MotionPressDownAnim(mode)
	}
	sc := pressEl.AnimateTo("touch-press-scale", target, anim)
	if sc < 0.9995 || sc > 1.0005 {
		visualEl.Scale(sc, sc)
	} else if !pressed {
		delete(*active, id)
	}
}

type touchClickSlopState struct {
	pressed          bool
	pendingSlopClick bool
}

// BindTouchClick attaches onClick to a non-scrollable button with touch tap
// stabilization: on touch viewports it keeps presses alive past MyGo's 8pt
// touchSlop (which otherwise cancels presses into a no-op pan over fixed bars)
// and accepts releases within an 18pt UIKit-style margin around the button,
// while still letting ancestor Draggables cancel the press cleanly.
// Do not use on buttons inside vertical/horizontal scroll containers or buttons
// that rely on LongPressed/Menu.
func BindTouchClick(c *ui.Context, btn ui.Element, onClick func()) {
	BindTouchClickEnabled(c, btn, true, onClick)
}

// BindTouchClickEnabled is BindTouchClick gated by enabled.
func BindTouchClickEnabled(c *ui.Context, btn ui.Element, enabled bool, onClick func()) {
	if onClick == nil {
		return
	}
	if !enabled || !UsesTouchControls(c) {
		btn.OnClick(onClick)
		return
	}
	const releaseSlop = float32(18)
	slop := ui.Local(btn, "touch-click-slop", func() touchClickSlopState { return touchClickSlopState{} })
	_, _, pressedNow := btn.PressedPointer()
	b := btn.LayoutBounds()
	bw, bh := b.W, b.H
	btn.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			if ev.Button != 0 {
				return false
			}
			slop.pressed = true
			slop.pendingSlopClick = false
			return true
		case ui.InputPointerMove:
			return slop.pressed
		case ui.InputPointerUp:
			if ev.Button != 0 {
				return false
			}
			wasPressed := slop.pressed
			slop.pressed = false
			// Real PointerUp always clears rt.buttons (ev.Pressure == 0),
			// whereas touch.cancelPress() from an ancestor Draggable or
			// long-press fires while the finger is still down (ev.Pressure > 0).
			if wasPressed && !ev.Canceled && ev.Pressure == 0 && bw > 0 && bh > 0 {
				inside := ev.X >= 0 && ev.X <= bw && ev.Y >= 0 && ev.Y <= bh
				withinSlop := ev.X >= -releaseSlop && ev.X <= bw+releaseSlop && ev.Y >= -releaseSlop && ev.Y <= bh+releaseSlop
				if !inside && withinSlop {
					slop.pendingSlopClick = true
				}
			}
			return wasPressed
		default:
			return false
		}
	})
	btn.OnClick(func() {
		slop.pendingSlopClick = false
		onClick()
	})
	if !pressedNow && slop.pendingSlopClick {
		slop.pendingSlopClick = false
		if !btn.Clicked() {
			onClick()
		}
	}
}

// desktopPressScaleFromTouch derives a restrained macOS mouse-down scale from a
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

// popoverLeaves is how long a menu takes to go.
const popoverLeaves = 130 * time.Millisecond

// ApplyAttachedPopoverMotion has a popover grow out of what opened it and shrink
// back there, without touching how its panel is laid out.
func ApplyAttachedPopoverMotion(c *ui.Context, panel ui.Element) {
	if c == nil {
		return
	}
	panel.AttachedOrigin()
	if MotionContextDisabled(c) {
		return
	}
	// It goes the way it came, only quicker: the user is done with it.
	panel.Transition(ui.ElementTransition{
		Duration: -1, ExitDuration: popoverLeaves, ExitEase: ui.EaseOut,
		Exit: &ui.Motion{Opacity: 0, Scale: 0.97},
	})
	mode := MotionContextMode(c)
	anim := MotionPopoverAnim(mode)
	inited := ui.Local(panel, "attached-pop-init", func() bool { return false })
	if !*inited {
		*inited = true
		panel.Jump("attached-pop-enter", 0)
	}
	p := panel.AnimateTo("attached-pop-enter", 1, anim)
	if p < 0.999 {
		sc := 0.97 + 0.03*p
		panel.Opacity(0.01+0.99*p).Scale(sc, sc)
	}
}

// ApplyAdaptiveDialogMotion lets a dialog in the middle of a window come in and
// go softly. A sheet, which comes from the window's edge and goes back there, has
// SheetLeaves instead.
func ApplyAdaptiveDialogMotion(c *ui.Context, backdrop, panel ui.Element) {
	if c == nil {
		return
	}
	if MotionContextDisabled(c) {
		backdrop.Transition(ui.ElementTransition{Duration: -1})
		panel.Transition(ui.ElementTransition{Duration: -1})
		return
	}
	mode := MotionContextMode(c)
	enterAnim := MotionPopoverAnim(mode)
	backdrop.Transition(ui.ElementTransition{
		Duration:     150 * time.Millisecond,
		ExitDuration: 110 * time.Millisecond,
		Ease:         MotionEaseOut,
		Enter:        &ui.Motion{Opacity: 0.01},
		Exit:         &ui.Motion{Opacity: 0},
	})
	panel.Transition(ui.ElementTransition{
		Animation:    &enterAnim,
		ExitDuration: 120 * time.Millisecond,
		ExitEase:     MotionEaseOut,
		Enter:        &ui.Motion{Scale: 0.97, Opacity: 0.01},
		Exit:         &ui.Motion{Scale: 0.97, Opacity: 0},
	})
}

// applyCollapseTransition smoothly reveals and collapses inline banners,
// disclosures, and secondary form rows without abrupt layout snaps.
func ApplyCollapseTransition(c *ui.Context, el ui.Element) ui.Element {
	if c == nil || MotionContextDisabled(c) {
		return el
	}
	anim := MotionDisclosureAnimForMode(MotionContextMode(c))
	return el.Transition(ui.ElementTransition{
		Animation:    &anim,
		ExitDuration: 135 * time.Millisecond,
		ExitEase:     MotionEaseOut,
		Enter:        &ui.Motion{Collapse: true, Opacity: 0, Blur: 1.5},
		Exit:         &ui.Motion{Collapse: true, Opacity: 0, Blur: 1.5},
	})
}

// ApplyFadeEnter lets el come in softly where something else stood a moment
// ago. What is there as its parent first shows stands at once.
func ApplyFadeEnter(c *ui.Context, el ui.Element) ui.Element {
	if c == nil || MotionContextDisabled(c) {
		return el
	}
	return el.Transition(ui.ElementTransition{
		Duration: 220 * time.Millisecond,
		Ease:     MotionEaseOut,
		Enter:    &ui.Motion{Opacity: 0},
	})
}

// ApplyHoverColorTransition smoothly interpolates background, border, and
// shadow changes on interactive surfaces (buttons, rows, chips, inputs) so
// pointer hover and focus states never snap abruptly, while keeping zero cost
// at rest and honoring MotionOff / ReduceMotion.
func ApplyHoverColorTransition(c *ui.Context, el ui.Element) ui.Element {
	if c == nil || MotionContextDisabled(c) {
		return el
	}
	dur := 120 * time.Millisecond
	if MotionContextMode(c) == MotionNatural {
		dur = 145 * time.Millisecond
	}
	return el.Transition(ui.ElementTransition{
		Colors:   true,
		Shadows:  true,
		Duration: dur,
		Ease:     MotionEaseOut,
	})
}

// ApplySharedSelectionMatch glides a shared selection highlight or pill from
// the previously selected element to the newly selected one using MyGo's
// matched geometry transition, with spring interruptibility and zero idle cost.
// The backdrop is always ordered below flow siblings via ZIndex(-1).
//
// Every element between the gliding ones and their closest common parent
// takes its children with HoldSelection.
func ApplySharedSelectionMatch(c *ui.Context, el ui.Element, matchKey any) ui.Element {
	el.ZIndex(-1)
	if c != nil {
		*selectionsBuilt(c)++
	}
	if c == nil || matchKey == nil || MotionContextDisabled(c) {
		return el
	}
	anim := MotionSelectionGlideAnim(MotionContextMode(c))
	return el.Transition(ui.ElementTransition{
		Match:     matchKey,
		Position:  true,
		Size:      true,
		Colors:    true,
		Shadows:   true,
		Animation: &anim,
	})
}

// loadingShowsAfter is how long something loads before a sign of it shows. A
// spinner that comes and goes sooner reads as a flicker, not as progress.
const loadingShowsAfter = 200 * time.Millisecond

type loadingSinceKey struct{}

// LoadingLasts reports whether loading, told in every frame, has gone on long
// enough to show. el is an element that stays while the loading comes and goes.
func LoadingLasts(c *ui.Context, el ui.Element, loading bool) bool {
	since := ui.Local(el, loadingSinceKey{}, func() time.Time { return time.Time{} })
	if !loading {
		*since = time.Time{}
		return false
	}
	now := c.Now()
	if since.IsZero() {
		*since = now
	}
	if left := loadingShowsAfter - now.Sub(*since); left > 0 {
		c.After(left)
		return false
	}
	return true
}

// ShowLoadingLate keeps el, a view shown only while its content loads, unseen
// at first, so that content arriving at once does not flash a spinner.
func ShowLoadingLate(c *ui.Context, el ui.Element) ui.Element {
	if !LoadingLasts(c, el, true) {
		el.Opacity(0)
	}
	return el
}

type selectionsBuiltKey struct{}

// selectionsBuilt counts the shared highlights built in the window.
func selectionsBuilt(c *ui.Context) *int {
	return ui.Local(c.Root(), selectionsBuiltKey{}, func() int { return 0 })
}

// HoldSelection gives el its children, as el.Children does, for an element
// that may hold the highlight of ApplySharedSelectionMatch, as a row of a
// list or a section of rows. The highlight starts its glide over the row it
// leaves, and a ZIndex orders only siblings: the element holding it paints
// under its own siblings, so that the highlight passes behind their text
// instead of wiping it out on the way.
func HoldSelection(c *ui.Context, el ui.Element, children func()) ui.Element {
	built := selectionsBuilt(c)
	before := *built
	el.Children(children)
	if *built != before {
		el.ZIndex(-1)
	}
	return el
}

// ApplySmoothSizeTransition springs an element's width, height, colors, and
// shadows when its state or label changes (e.g., morphing action buttons or
// expanding inline panels).
func ApplySmoothSizeTransition(c *ui.Context, el ui.Element) ui.Element {
	if c == nil || MotionContextDisabled(c) {
		return el
	}
	anim := MotionControlAnim(MotionContextMode(c))
	return el.Transition(ui.ElementTransition{
		Size:      true,
		Colors:    true,
		Shadows:   true,
		Animation: &anim,
	})
}

// ApplySmoothWidthTransition springs an element's width and colors smoothly
// while leaving height driven immediately by layout (ideal for toolbar pills
// and action buttons).
func ApplySmoothWidthTransition(c *ui.Context, el ui.Element) ui.Element {
	if c == nil || MotionContextDisabled(c) {
		return el
	}
	anim := MotionControlAnim(MotionContextMode(c))
	return el.Transition(ui.ElementTransition{
		Width:     true,
		Colors:    true,
		Shadows:   true,
		Animation: &anim,
	})
}

// ApplyContentMorphTransition applies MyGo's paint-only character morph
// transition when text changes in place (status labels, action badges, picker
// summaries), with zero layout rebuild cost.
func ApplyContentMorphTransition(c *ui.Context, textEl ui.Element) ui.Element {
	if c == nil || MotionContextDisabled(c) {
		return textEl
	}
	anim := MotionControlAnim(MotionContextMode(c))
	return textEl.ContentTransition(ui.ContentTransition{
		Morph:     true,
		Animation: &anim,
	})
}

// ApplySubtleFadeEnterExit gives inline banners, chips, and contextual rows a
// calm enter/exit with slight vertical travel and micro-blur.
func ApplySubtleFadeEnterExit(c *ui.Context, el ui.Element, yOffset float32) ui.Element {
	if c == nil || MotionContextDisabled(c) {
		return el
	}
	anim := MotionPopoverAnim(MotionContextMode(c))
	return el.Transition(ui.ElementTransition{
		Animation:    &anim,
		ExitDuration: 120 * time.Millisecond,
		ExitEase:     MotionEaseOut,
		Enter:        &ui.Motion{Y: yOffset, Opacity: 0.01, Scale: 0.97, Blur: 1.5},
		Exit:         &ui.Motion{Y: yOffset, Opacity: 0, Scale: 0.97, Blur: 1.5},
	})
}

// ApplyCardEnterExit has a card that opens over the page come from y beside its
// place and go back there. What is in it and where it stands changes at once.
func ApplyCardEnterExit(c *ui.Context, el ui.Element, y float32) ui.Element {
	if c == nil || MotionContextDisabled(c) {
		return el
	}
	anim := MotionPopoverAnim(MotionContextMode(c))
	return el.Transition(ui.ElementTransition{
		Animation: &anim, Colors: true, ExitDuration: popoverLeaves, ExitEase: ui.EaseOut,
		Enter: &ui.Motion{Y: y, Scale: 0.97}, Exit: &ui.Motion{Y: y, Scale: 0.97},
	})
}

// applyIconSwapTransition applies MyGo's paint-only SF-Symbol-style replace
// transition when motion is enabled.
func ApplyIconSwapTransition(c *ui.Context, iconEl ui.Element) ui.Element {
	if c == nil || MotionContextDisabled(c) {
		return iconEl
	}
	anim := MotionMicroAnim(MotionContextMode(c))
	return iconEl.ContentTransition(ui.ContentTransition{Animation: &anim})
}

// applyNumericRollTransition applies MyGo's paint-only odometer numeric roll
// when motion is enabled (zero layout/rebuild cost, degrades gracefully).
func ApplyNumericRollTransition(c *ui.Context, textEl ui.Element, down bool) ui.Element {
	if c == nil || MotionContextDisabled(c) {
		return textEl
	}
	anim := MotionControlAnim(MotionContextMode(c))
	return textEl.ContentTransition(ui.ContentTransition{
		Numeric:   true,
		Down:      down,
		Animation: &anim,
	})
}

// AgentShimmerStyle builds the labelmotion.Style for live shimmer status text.
func AgentShimmerStyle(dark bool, p Palette, base ui.Color, shimmer, disableMotion bool) labelmotion.Style {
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
func MotionDisabled(motion int, c *ui.Context) bool {
	if motion == int(MotionOff) {
		return true
	}
	return c != nil && (c.Preferences().ReduceMotion || c.Instant())
}

// DisclosureAnim returns the disclosure animation for the configured motion mode.
func DisclosureAnim(motion int) ui.Animation {
	return MotionDisclosureAnimForMode(MotionMode(motion))
}

// ScrollGlideAnim returns the scroll-glide animation for the configured motion mode.
func ScrollGlideAnim(motion int) ui.Animation {
	return MotionScrollGlideAnimForMode(MotionMode(motion))
}

// Progress animates or jumps an element disclosure progress value depending on motion settings.
func Progress(el ui.Element, key string, open bool, motion int, c *ui.Context) float32 {
	if MotionDisabled(motion, c) {
		return el.Jump(key, BoolToFloat(open))
	}
	return el.AnimateTo(key, BoolToFloat(open), DisclosureAnim(motion))
}
