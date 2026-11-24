package main

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// Unified motion language for Kong across Snappy (default), Natural, Overdrive,
// and Off / system Reduce Motion. Every surface reads its curves, springs,
// press feedback, popover origin transitions, and dialog transitions from here
// so identical state changes feel cohesive across desktop, narrow, phone,
// light, and dark modes with zero idle frame cost at rest.

var (
	motionEaseOut     = pixelEaseOut
	motionEaseSharp   = ui.CubicBezier(0.19, 1, 0.22, 1)
	motionEaseBackOut = ui.CubicBezier(0.34, 1.56, 0.64, 1)

	// motionInstantDrag is used for DraggableOptions.Animation when motion is
	// disabled. Never pass zero ui.Animation{}, which MyGo interprets as Smooth's
	// 500ms default spring.
	motionInstantDrag = ui.Animation{Duration: time.Nanosecond}
)

type motionContextKey struct{}

type motionContextState struct {
	set  bool
	mode motionMode
}

// setMotionContext publishes the active Kong motionMode onto the window root
// once per frame (from applyTheme) so stateless widget helpers can honor
// Animation Style: Off / Snappy / Natural / Overdrive alongside ReduceMotion.
func setMotionContext(c *ui.Context, mode motionMode) {
	if c == nil {
		return
	}
	st := ui.Local(c.Root(), motionContextKey{}, func() motionContextState { return motionContextState{} })
	st.set = true
	st.mode = mode
}

func motionContextMode(c *ui.Context) motionMode {
	if c == nil {
		return motionSnappy
	}
	st := ui.Local(c.Root(), motionContextKey{}, func() motionContextState { return motionContextState{} })
	if !st.set {
		return motionSnappy
	}
	return st.mode
}

func motionContextDisabled(c *ui.Context) bool {
	if c == nil {
		return true
	}
	if c.Instant() || c.Preferences().ReduceMotion {
		return true
	}
	return motionContextMode(c) == motionOff
}

func motionPressDownAnim(mode motionMode) ui.Animation {
	switch mode {
	case motionNatural:
		return ui.Animation{Duration: 80 * time.Millisecond, Ease: motionEaseOut}
	case motionOverdrive:
		return ui.Animation{Duration: 55 * time.Millisecond, Ease: motionEaseOut}
	default:
		return ui.Animation{Duration: 65 * time.Millisecond, Ease: motionEaseOut}
	}
}

func motionPressReleaseAnim(mode motionMode) ui.Animation {
	switch mode {
	case motionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: 0.08, Precision: 0.002}}
	case motionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 185 * time.Millisecond, Bounce: 0.18, Precision: 0.002}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 180 * time.Millisecond, Bounce: 0.06, Precision: 0.002}}
	}
}

func motionMicroAnim(mode motionMode) ui.Animation {
	switch mode {
	case motionNatural:
		return ui.Animation{Duration: 150 * time.Millisecond, Ease: motionEaseOut}
	case motionOverdrive:
		return ui.Animation{Duration: 105 * time.Millisecond, Ease: motionEaseOut}
	default:
		return ui.Animation{Duration: 120 * time.Millisecond, Ease: motionEaseOut}
	}
}

func motionControlAnim(mode motionMode) ui.Animation {
	switch mode {
	case motionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 245 * time.Millisecond, Bounce: 0.04, Precision: 0.001}}
	case motionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 195 * time.Millisecond, Bounce: 0.20, Precision: 0.001}}
	default:
		return ui.Animation{Duration: 175 * time.Millisecond, Ease: motionEaseOut}
	}
}

func motionPopoverAnim(mode motionMode) ui.Animation {
	switch mode {
	case motionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 210 * time.Millisecond, Bounce: 0.05, Precision: 0.001}}
	case motionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 175 * time.Millisecond, Bounce: 0.14, Precision: 0.001}}
	default:
		return ui.Animation{Duration: 160 * time.Millisecond, Ease: motionEaseOut}
	}
}

func motionDisclosureAnimForMode(mode motionMode) ui.Animation {
	switch mode {
	case motionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 210 * time.Millisecond, Bounce: 0.08, Precision: 0.001}}
	case motionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 175 * time.Millisecond, Bounce: 0.16, Precision: 0.001}}
	default:
		return ui.Animation{Duration: 170 * time.Millisecond, Ease: motionEaseOut}
	}
}

func motionScrollGlideAnimForMode(mode motionMode) ui.Animation {
	switch mode {
	case motionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 290 * time.Millisecond, Bounce: 0, Precision: 0.25}}
	case motionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: 0.04, Precision: 0.25}}
	default:
		return ui.Animation{Duration: 180 * time.Millisecond, Ease: motionEaseOut}
	}
}

func motionDragSettleAnimForMode(mode motionMode) ui.Animation {
	switch mode {
	case motionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 270 * time.Millisecond, Bounce: 0.04, Precision: 0.25}}
	case motionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 250 * time.Millisecond, Bounce: 0.14, Precision: 0.25}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 210 * time.Millisecond, Bounce: 0.02, Precision: 0.25}}
	}
}

func motionSheetAnimForMode(mode motionMode) ui.Animation {
	switch mode {
	case motionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 300 * time.Millisecond, Bounce: 0.04, Precision: 0.25}}
	case motionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 275 * time.Millisecond, Bounce: 0.12, Precision: 0.25}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 240 * time.Millisecond, Bounce: 0.02, Precision: 0.25}}
	}
}

func motionNavPushAnimForMode(mode motionMode) ui.Animation {
	switch mode {
	case motionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 305 * time.Millisecond, Bounce: 0, Precision: 0.25}}
	case motionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 270 * time.Millisecond, Bounce: 0.06, Precision: 0.25}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 235 * time.Millisecond, Bounce: 0, Precision: 0.25}}
	}
}

// adaptiveDialogScrimAlpha returns balanced modal backdrop scrim opacity for
// Light and Dark modes so dialogs read crisply without muddying Light mode or
// under-contrasting Dark mode.
func adaptiveDialogScrimAlpha(dark bool) float32 {
	if dark {
		return 0.54
	}
	return 0.30
}

// applyInteractivePressScale gives pressable buttons and rows crisp Apple-style
// tactile compression on pointer-down and a damped spring recovery on release
// across BOTH macOS desktop and touch viewports, while keeping zero map lookups,
// zero transform overhead, and zero animation frames at rest.
func applyInteractivePressScale(c *ui.Context, el ui.Element, desktopScale, touchScale float32, disableMotion bool) {
	if c == nil || disableMotion || motionContextDisabled(c) {
		return
	}
	pressed := el.Pressed()
	active := ui.Local(c.Root(), touchPressActiveKey{}, func() map[uint64]struct{} {
		return nil
	})
	id := el.ID()
	if !pressed {
		if len(*active) == 0 {
			return
		}
		if _, ok := (*active)[id]; !ok {
			return
		}
	}
	pressedScale := desktopScale
	if usesTouchControls(c) {
		pressedScale = touchScale
	}
	if pressedScale <= 0 || pressedScale >= 1 {
		pressedScale = 0.97
	}
	mode := motionContextMode(c)
	target := float32(1)
	anim := motionPressReleaseAnim(mode)
	if pressed {
		_, wasActive := (*active)[id]
		if *active == nil {
			*active = make(map[uint64]struct{}, 4)
		}
		(*active)[id] = struct{}{}
		if !wasActive {
			// Seed at rest (1.0) so pointer-down eases smoothly instead of
			// snapping on the first AnimateTo call.
			el.Jump("touch-press-scale", 1)
		}
		target = pressedScale
		anim = motionPressDownAnim(mode)
	}
	sc := el.AnimateTo("touch-press-scale", target, anim)
	if sc < 0.9995 || sc > 1.0005 {
		el.Scale(sc, sc)
	} else if !pressed {
		delete(*active, id)
	}
}

// desktopPressScaleFromTouch derives a restrained macOS mouse-down scale from a
// touch press scale so existing touch-tuned call sites automatically feel crisp
// and never rubbery on desktop pointers.
func desktopPressScaleFromTouch(touchScale float32) float32 {
	if touchScale <= 0 || touchScale >= 1 {
		return 0.975
	}
	// Dampen touch compression slightly for fine pointer clicks:
	// 0.92 -> 0.955, 0.95 -> 0.97, 0.96 -> 0.976, 0.98 -> 0.988.
	return 1 - (1-touchScale)*0.60
}

// applyAttachedPopoverMotion gives anchored popovers origin-aware scale+fade
// enter animations using the unified motion language without intercepting
// multi-stage dynamic popover sizing or layout bounds.
func applyAttachedPopoverMotion(c *ui.Context, panel ui.Element) {
	if c == nil {
		return
	}
	panel.AttachedOrigin()
	if motionContextDisabled(c) {
		return
	}
	mode := motionContextMode(c)
	anim := motionPopoverAnim(mode)
	inited := ui.Local(panel, "attached-pop-init", func() bool { return false })
	if !*inited {
		*inited = true
		panel.Jump("attached-pop-enter", 0)
	}
	p := panel.AnimateTo("attached-pop-enter", 1, anim)
	if p < 0.999 {
		sc := 0.97 + 0.03*p
		panel.Opacity(0.01 + 0.99*p).Scale(sc, sc)
	}
}

// applyAdaptiveDialogMotion adds smooth enter/exit transitions to DialogBase
// backdrops and panels: centered fade+scale on desktop and slide-down exit on
// phone sheets (skipped when drag-dismissed so drag velocity handoff never
// double-animates).
func applyAdaptiveDialogMotion(c *ui.Context, backdrop, panel ui.Element, sheet bool, dismissedByDrag bool) {
	if c == nil {
		return
	}
	if motionContextDisabled(c) {
		backdrop.Transition(ui.ElementTransition{Duration: -1})
		panel.Transition(ui.ElementTransition{Duration: -1})
		return
	}
	if sheet {
		if dismissedByDrag {
			return
		}
		backdrop.Transition(ui.ElementTransition{
			Duration:     160 * time.Millisecond,
			ExitDuration: 150 * time.Millisecond,
			Ease:         motionEaseOut,
			Exit:         &ui.Motion{Opacity: 0},
		})
		panel.Transition(ui.ElementTransition{
			ExitDuration: 185 * time.Millisecond,
			ExitEase:     motionEaseOut,
			Exit:         &ui.Motion{YPercent: 100},
		})
		return
	}
	mode := motionContextMode(c)
	enterAnim := motionPopoverAnim(mode)
	backdrop.Transition(ui.ElementTransition{
		Duration:     150 * time.Millisecond,
		ExitDuration: 110 * time.Millisecond,
		Ease:         motionEaseOut,
		Enter:        &ui.Motion{Opacity: 0.01},
		Exit:         &ui.Motion{Opacity: 0},
	})
	panel.Transition(ui.ElementTransition{
		Animation:    &enterAnim,
		ExitDuration: 120 * time.Millisecond,
		ExitEase:     motionEaseOut,
		Enter:        &ui.Motion{Scale: 0.97, Opacity: 0.01},
		Exit:         &ui.Motion{Scale: 0.97, Opacity: 0},
	})
}

// applyCollapseTransition smoothly reveals and collapses inline banners,
// disclosures, and secondary form rows without abrupt layout snaps.
func applyCollapseTransition(c *ui.Context, el ui.Element) ui.Element {
	if c == nil || motionContextDisabled(c) {
		return el
	}
	anim := motionDisclosureAnimForMode(motionContextMode(c))
	return el.Transition(ui.ElementTransition{
		Animation:    &anim,
		ExitDuration: 125 * time.Millisecond,
		ExitEase:     motionEaseOut,
		Enter:        &ui.Motion{Collapse: true, Opacity: 0},
		Exit:         &ui.Motion{Collapse: true, Opacity: 0},
	})
}

// applyIconSwapTransition applies MyGo's paint-only SF-Symbol-style replace
// transition when motion is enabled.
func applyIconSwapTransition(c *ui.Context, iconEl ui.Element) ui.Element {
	if c == nil || motionContextDisabled(c) {
		return iconEl
	}
	anim := motionMicroAnim(motionContextMode(c))
	return iconEl.ContentTransition(ui.ContentTransition{Animation: &anim})
}

// applyNumericRollTransition applies MyGo's paint-only odometer numeric roll
// when motion is enabled (zero layout/rebuild cost, degrades gracefully).
func applyNumericRollTransition(c *ui.Context, textEl ui.Element, down bool) ui.Element {
	if c == nil || motionContextDisabled(c) {
		return textEl
	}
	anim := motionControlAnim(motionContextMode(c))
	return textEl.ContentTransition(ui.ContentTransition{
		Numeric:   true,
		Down:      down,
		Animation: &anim,
	})
}
