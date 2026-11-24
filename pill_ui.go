package main

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	pillMinHeight         = float32(40)
	pillCollapsedRadius   = float32(20)
	pillExpandedRadius    = float32(13)
	pillPadStart          = float32(13)
	pillPadEnd            = float32(8)
	pillPadBlock          = float32(8)
	pillGap               = float32(8)
	pillIndicatorSize     = float32(18)
	pillControlHeight     = float32(24)
	pillCloseSize         = float32(24)
	pillCloseJoinMargin   = float32(-4)
	pillEnterDuration     = 180 * time.Millisecond
	pillSwapDuration      = 240 * time.Millisecond
	pillAppearDuration    = 180 * time.Millisecond
	pillMarqueePauseMs    = 1200.0
	pillMarqueeSpeedPtSec = 28.0
)

var (
	pillFluidEase = ui.CubicBezier(0.2, 0.8, 0.2, 1)
	pillPressAnim = ui.Animation{Duration: 150 * time.Millisecond, Ease: pillFluidEase}
	// Stiffness/Damping physical springs matching Lenso's PillMotion & PillNumber.
	pillResizeSpring = ui.Animation{Spring: ui.SpringOptions{Stiffness: 480, Damping: 40, Precision: 0.25}}
	pillDigitSpring  = ui.Animation{Spring: ui.SpringOptions{Stiffness: 900, Damping: 54, Precision: 0.01}}
)

type pillToneSpec struct {
	titleColor     ui.Color
	indicatorColor ui.Color
	controlColor   ui.Color
	loading        bool
	progress       bool
	accentTint     bool
	glyphKind      string
}

func (a *app) pillMotionDisabled(c *ui.Context) bool {
	return a.agentMotionDisabled(c)
}

func clamp01f(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func resolvePillTone(status string, p uiPalette) pillToneSpec {
	switch status {
	case "working", "loading":
		return pillToneSpec{
			titleColor:     p.Text,
			indicatorColor: p.Muted,
			controlColor:   p.Text,
			loading:        true,
			glyphKind:      "loading",
		}
	case "progress", "downloading":
		return pillToneSpec{
			titleColor:     p.Text,
			indicatorColor: p.Accent,
			controlColor:   p.AccentOnContainer,
			progress:       true,
			accentTint:     true,
			glyphKind:      "progress",
		}
	case "available":
		return pillToneSpec{
			titleColor:     p.Text,
			indicatorColor: p.Accent,
			controlColor:   p.Text,
			glyphKind:      "available",
		}
	case "accent":
		return pillToneSpec{
			titleColor:     p.AccentOnContainer,
			indicatorColor: p.Accent,
			controlColor:   p.AccentOnContainer,
			accentTint:     true,
			glyphKind:      "available",
		}
	case "done", "success":
		return pillToneSpec{
			titleColor:     p.SuccessOnContainer,
			indicatorColor: p.SuccessOnContainer,
			controlColor:   p.SuccessOnContainer,
			glyphKind:      "success",
		}
	case "blocked", "warning":
		return pillToneSpec{
			titleColor:     p.WarningOnContainer,
			indicatorColor: p.WarningOnContainer,
			controlColor:   p.WarningOnContainer,
			glyphKind:      "warning",
		}
	case "error", "danger":
		return pillToneSpec{
			titleColor:     p.DangerOnContainer,
			indicatorColor: p.DangerOnContainer,
			controlColor:   p.DangerOnContainer,
			glyphKind:      "danger",
		}
	default:
		return pillToneSpec{
			titleColor:     p.Text,
			indicatorColor: p.Text,
			controlColor:   p.Text,
			glyphKind:      "info",
		}
	}
}

func pillSurfaceBaseFace(t *ui.Theme, p uiPalette, glass, tinted bool) ui.Color {
	var face ui.Color
	if !t.Dark {
		face = p.SurfaceRaised.Mix(ui.Hex("#ffffff"), 0.88)
		face.A = 255
		if glass {
			face = ui.RGBA(255, 255, 255, 0.90)
		}
	} else {
		face = p.SurfaceRaised.Mix(ui.Hex("#1a1a1a"), 0.28)
		face.A = 255
		if glass {
			face = p.SurfaceRaised.Mix(ui.Hex("#181920"), 0.36).Alpha(0.92)
		}
	}
	if tinted {
		alpha := face.A
		face = face.Mix(p.Accent, 0.09)
		face.A = alpha
	}
	return face
}

func (a *app) applyPillSurfaceCore(el ui.Element, c *ui.Context, p uiPalette, radius float32, tinted, hovered, pressed bool) ui.Element {
	return a.applyPillSurfaceCoreOpaque(el, c, p, radius, tinted, hovered, pressed, false)
}

// applyPillSurfaceSolid keeps the same pill optics but paints an opaque face.
// Floating chips such as "Jump to latest" sit above scrolling content, where a
// translucent glass face would let message text show through the capsule.
func (a *app) applyPillSurfaceSolid(el ui.Element, c *ui.Context, p uiPalette, radius float32, hovered, pressed bool) ui.Element {
	return a.applyPillSurfaceCoreOpaque(el, c, p, radius, false, hovered, pressed, true)
}

func (a *app) applyPillSurfaceCoreOpaque(el ui.Element, c *ui.Context, p uiPalette, radius float32, tinted, hovered, pressed, opaque bool) ui.Element {
	t := c.Theme()
	prefs := c.Preferences()
	glass := a.material == 0 && !prefs.ReduceTransparency

	el.Radius(radius)

	face := pillSurfaceBaseFace(t, p, glass, tinted)
	if opaque {
		face.A = 255
	}

	if !t.Dark {
		borderStops := []ui.GradientStop{
			{Color: ui.RGBA(0, 0, 0, 0.085), At: 0},
			{Color: ui.RGBA(0, 0, 0, 0.125), At: 0.5},
			{Color: ui.RGBA(0, 0, 0, 0.085), At: 1},
		}
		shadowY, shadowBlur, shadowSpread, shadowAlpha := float32(6), float32(15), float32(0), float32(0.045)
		switch {
		case pressed:
			alpha := face.A
			face = face.Mix(p.Text, 0.055)
			face.A = alpha
			shadowY, shadowBlur, shadowSpread, shadowAlpha = 3, 9, 0, 0.04
		case hovered:
			hover := ui.Hex("#ffffff")
			if glass {
				hover = ui.RGBA(255, 255, 255, 0.97)
			}
			if tinted {
				alpha := hover.A
				hover = hover.Mix(p.Accent, 0.06)
				hover.A = alpha
			}
			face = hover
			borderStops = []ui.GradientStop{
				{Color: ui.RGBA(0, 0, 0, 0.11), At: 0},
				{Color: ui.RGBA(0, 0, 0, 0.16), At: 0.5},
				{Color: ui.RGBA(0, 0, 0, 0.11), At: 1},
			}
			shadowY, shadowBlur, shadowSpread, shadowAlpha = 8, 18, -1, 0.075
		}
		if opaque {
			face.A = 255
		}
		el.Background(face)
		if prefs.HighContrast {
			el.Border(1, p.BorderStrong)
		} else {
			el.Border(0.5, ui.Color{}).BorderLinearGradient(ui.LinearGradient{
				Angle: 180,
				Stops: borderStops,
			})
		}
		el.InsetShadow(0, 1.2, 0, 0, ui.Hex("#ffffff")).
			InsetShadow(0, 3, 4, 0, ui.RGBA(255, 255, 255, 0.68)).
			Shadow(0, shadowY, shadowBlur, shadowSpread, ui.RGBA(0, 0, 0, shadowAlpha))
		return el
	}

	topCrestAlpha := float32(0.20)
	bottomCrestAlpha := float32(0.09)
	shadowY, shadowBlur, shadowAlpha := float32(8), float32(24), float32(0.36)
	switch {
	case pressed:
		alpha := face.A
		face = face.Mix(ui.Hex("#000000"), 0.18)
		face.A = alpha
		shadowY, shadowBlur, shadowAlpha = 4, 12, 0.30
	case hovered:
		alpha := face.A
		face = face.Mix(ui.Hex("#ffffff"), 0.065)
		face.A = alpha
		topCrestAlpha = 0.26
		bottomCrestAlpha = 0.11
		shadowY, shadowBlur, shadowAlpha = 10, 26, 0.44
	}
	if opaque {
		face.A = 255
	}
	el.Background(face)
	if prefs.HighContrast {
		el.Border(1, p.BorderStrong)
	} else {
		el.Border(0.5, ui.Color{}).BorderLinearGradient(ui.LinearGradient{
			Angle: 180,
			Stops: []ui.GradientStop{
				{Color: ui.RGBA(255, 255, 255, 0.16), At: 0},
				{Color: ui.RGBA(255, 255, 255, 0.06), At: 0.28},
				{Color: ui.RGBA(255, 255, 255, 0.06), At: 0.72},
				{Color: ui.RGBA(255, 255, 255, 0.12), At: 1},
			},
		})
	}
	el.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, topCrestAlpha)).
		InsetShadow(0, -0.75, 0, 0, ui.RGBA(255, 255, 255, bottomCrestAlpha)).
		Shadow(0, shadowY, shadowBlur, 0, ui.RGBA(0, 0, 0, shadowAlpha))
	return el
}

// applyPillSurface applies Lenso's compact classic glass/elevated pill optics:
// a bright frosted light surface with a 1pt white upper crest (no dark inner band)
// and a quiet exterior shadow, or a dark specular-rimmed surface in dark mode.
func (a *app) applyPillSurface(el ui.Element, c *ui.Context, p uiPalette, radius float32, tinted bool) ui.Element {
	return a.applyPillSurfaceCore(el, c, p, radius, tinted, false, false)
}

// applyPillButtonSurface applies Lenso's interactive optical-rim pill surface
// with Light/Dark hover & press surface mixing and physical press-scale motion.
func (a *app) applyPillButtonSurface(btn ui.Element, c *ui.Context, p uiPalette, radius float32, tinted, disableMotion bool, pressScaleTarget float32) ui.Element {
	a.applyPillSurfaceCore(btn, c, p, radius, tinted, btn.Hovered(), btn.Pressed())

	target := float32(1)
	if btn.Pressed() && pressScaleTarget > 0 && pressScaleTarget < 1 {
		target = pressScaleTarget
	}
	scale := float32(1)
	if disableMotion {
		scale = btn.Jump("pill-press", target)
	} else {
		scale = btn.AnimateTo("pill-press", target, pillPressAnim)
	}
	if scale != 1 {
		btn.Scale(scale, scale)
	}
	return btn
}

// stylePillControl applies Lenso's pillControl surface: 12% / 18% / 24% tone
// alpha, 0.94 press scale, disabled dimming, and optional pillAppear entrance.
func stylePillControl(c *ui.Context, btn ui.Element, tone ui.Color, disabled, disableMotion, dynamicAppear bool) ui.Element {
	if disabled {
		btn.Background(tone.Alpha(0.12)).Opacity(0.4)
		btn.Jump("pill-press", 1)
		return btn
	}
	switch {
	case btn.Pressed():
		btn.Background(tone.Alpha(0.24))
	case btn.Hovered():
		btn.Background(tone.Alpha(0.18))
	default:
		btn.Background(tone.Alpha(0.12))
	}

	pressTarget := float32(1)
	if btn.Pressed() {
		pressTarget = 0.94
	}
	pressScale := float32(1)
	if disableMotion {
		pressScale = btn.Jump("pill-press", pressTarget)
	} else {
		pressScale = btn.AnimateTo("pill-press", pressTarget, pillPressAnim)
	}

	appearScale := float32(1)
	if dynamicAppear && !disableMotion {
		born := ui.Local(btn, "pill-appear-at", func() time.Time { return c.Now() })
		elapsed := c.Now().Sub(*born).Seconds() / pillAppearDuration.Seconds()
		if elapsed < 1 {
			u := pillFluidEase(clamp01f(float32(elapsed)))
			appearScale = 0.86 + 0.14*u
			btn.Opacity(u).Blur(2 * (1 - u))
			c.AnimationFrame()
		}
	}

	if totalScale := pressScale * appearScale; totalScale != 1 {
		btn.Scale(totalScale, totalScale)
	}
	return btn
}

func renderPillActionControl(c *ui.Context, key, label string, tone ui.Color, disableMotion, dynamicAppear bool, onClick func()) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).
		Height(pillControlHeight).Padding(0, 10).Radius(pillControlHeight / 2).
		Center().Shrink(0).Label(label)
	stylePillControl(c, btn, tone, false, disableMotion, dynamicAppear)
	btn.Children(func() {
		ui.Text(c, label).FontSize(13).FontWeight(500).TextColor(tone).SingleLine()
	})
	if onClick != nil {
		btn.OnClick(onClick)
	}
	return btn
}

func renderPillCloseControl(c *ui.Context, key, label string, tone ui.Color, hasPrevAction, disableMotion, dynamicAppear bool, onClick func()) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).
		Size(pillCloseSize, pillCloseSize).Radius(pillCloseSize / 2).
		Center().Shrink(0).Label(label).Tooltip(label)
	if hasPrevAction {
		btn.Margin(0, 0, 0, pillCloseJoinMargin)
	}
	stylePillControl(c, btn, tone, false, disableMotion, dynamicAppear)
	btn.Children(func() {
		closeIcon.standardView(c, tone)
	})
	if onClick != nil {
		btn.OnClick(onClick)
	}
	return btn
}

type pillSwapState struct {
	initialized bool
	identity    string
	lastRender  func(*ui.Context)
	prevRender  func(*ui.Context)
	changedAt   time.Time
}

// renderPillSwap cross-transitions content with vertical translate (+/-5pt),
// blur (0 <-> 2.5), and opacity over 240ms when identity changes.
func renderPillSwap(c *ui.Context, key, identity string, disableMotion bool, renderFn func(*ui.Context)) ui.Element {
	wrap := ui.Box(c.Key(key)).MinWidth(0)
	st := ui.Local(wrap, "pill-swap", func() pillSwapState { return pillSwapState{} })
	if !st.initialized {
		st.initialized = true
		st.identity = identity
		st.lastRender = renderFn
	} else if st.identity != identity {
		if disableMotion {
			st.identity = identity
			st.lastRender = renderFn
			st.prevRender = nil
			st.changedAt = time.Time{}
		} else {
			st.prevRender = st.lastRender
			st.identity = identity
			st.lastRender = renderFn
			st.changedAt = c.Now()
		}
	} else {
		st.lastRender = renderFn
	}

	if disableMotion || st.prevRender == nil {
		wrap.Children(func() { renderFn(c) })
		return wrap
	}

	raw := c.Now().Sub(st.changedAt).Seconds() / pillSwapDuration.Seconds()
	if raw >= 1 {
		st.prevRender = nil
		wrap.Children(func() { renderFn(c) })
		return wrap
	}

	u := pillFluidEase(clamp01f(float32(raw)))
	c.AnimationFrame()
	prevFn := st.prevRender
	wrap.Children(func() {
		ui.Box(c).Absolute().Left(0).Top(0).IgnoreInput(true).AccessHidden(true).
			Opacity(1-u).Translate(0, -5*u).Blur(2.5 * u).
			Children(func() { prevFn(c) })
		ui.Box(c).MinWidth(0).
			Opacity(u).Translate(0, 5*(1-u)).Blur(2.5 * (1 - u)).
			Children(func() { renderFn(c) })
	})
	return wrap
}

func renderPillStatusGlyph(c *ui.Context, key, kind string, color ui.Color, dark bool, p uiPalette, disableMotion bool) ui.Element {
	renderInner := func(kind string, col ui.Color, animOff bool) func(*ui.Context) {
		return func(ctx *ui.Context) {
			box := ui.Box(ctx).Size(pillIndicatorSize, pillIndicatorSize).Center().Shrink(0)
			if col.A > 0 {
				glowA := mapBoolFloat(dark, 0.24, 0.14)
				box.Draw(func(pt *ui.Painter, r ui.Rect) {
					drawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.62, col, glowA)
				})
			}
			box.Children(func() {
				renderPixelStatusGlyph(ctx, kind, 15, col, dark, p, animOff)
			})
		}
	}

	return renderPillSwap(c, key, kind, disableMotion, renderInner(kind, color, disableMotion))
}

func renderPillProgressRing(c *ui.Context, key string, pct float32, accent ui.Color, dark, disableMotion bool) ui.Element {
	box := ui.Box(c).Size(pillIndicatorSize, pillIndicatorSize).Center().Shrink(0)
	if accent.A > 0 {
		glowA := mapBoolFloat(dark, 0.24, 0.14)
		box.Draw(func(pt *ui.Painter, r ui.Rect) {
			drawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.62, accent, glowA)
		})
	}
	return box.Children(func() {
		renderPixelProgressRing(c, key, 15, pct, accent, disableMotion)
	})
}

type pillDigitColState struct {
	initialized bool
	digit       int
	prevDigit   int
	targetStep  float32
	prevStep    float32
}

type pillNumberState struct {
	initialized bool
	lastValue   int
	direction   int
	cols        [3]pillDigitColState
}

func renderPillRollingNumber(c *ui.Context, key string, value int, color ui.Color, disableMotion bool) ui.Element {
	if value < 0 {
		value = 0
	} else if value > 100 {
		value = 100
	}

	row := ui.Row(c.Key(key)).AlignItems(ui.Center).Shrink(0)
	st := ui.Local(row, "num-state", func() pillNumberState { return pillNumberState{} })
	digits := [3]int{(value / 100) % 10, (value / 10) % 10, value % 10}
	visibles := [3]bool{value >= 100, value >= 10, true}

	if !st.initialized {
		st.initialized = true
		st.lastValue = value
		st.direction = 1
		for i := 0; i < 3; i++ {
			st.cols[i] = pillDigitColState{
				initialized: true,
				digit:       digits[i],
				prevDigit:   digits[i],
				targetStep:  0,
				prevStep:    0,
			}
		}
	} else if value != st.lastValue {
		if value > st.lastValue {
			st.direction = 1
		} else {
			st.direction = -1
		}
		st.lastValue = value
		for i := 0; i < 3; i++ {
			col := &st.cols[i]
			if digits[i] != col.digit {
				if disableMotion {
					col.prevDigit = digits[i]
					col.digit = digits[i]
					col.prevStep = col.targetStep
				} else {
					col.prevDigit = col.digit
					col.prevStep = col.targetStep
					col.targetStep += float32(st.direction)
					col.digit = digits[i]
				}
			}
		}
	}

	digitW, _ := c.MeasureText(0, ui.Span{Text: "8", Size: 13, Weight: 600})
	if digitW < 7.5 {
		digitW = 8.2
	}

	row.Children(func() {
		for i := 0; i < 3; i++ {
			col := &st.cols[i]
			colEl := ui.Box(c.Key("d-" + strconv.Itoa(i))).Height(20).Clip().Shrink(0)
			presTarget := boolToFloat(visibles[i])
			var pres, pos float32
			if disableMotion {
				pres = colEl.Jump("pres", presTarget)
				pos = colEl.Jump("step", col.targetStep)
			} else {
				pres = colEl.AnimateTo("pres", presTarget, pillDigitSpring)
				pos = colEl.AnimateTo("step", col.targetStep, pillDigitSpring)
			}
			w := max(float32(0), digitW*clamp01f(pres))
			colEl.Width(w)
			if w <= 0.4 {
				continue
			}
			colEl.Opacity(clamp01f(pres))
			curDist := col.targetStep - pos
			prevDist := col.prevStep - pos
			settling := !disableMotion && math.Abs(float64(curDist)) >= 0.01 && math.Abs(float64(prevDist)) < 1.15
			colEl.Children(func() {
				if !settling {
					ui.Box(c).Fill().Center().Children(func() {
						ui.Text(c, strconv.Itoa(col.digit)).FontSize(13).FontWeight(600).
							TextColor(color).FontFeatures("tnum").SingleLine()
					})
					return
				}
				prevOp := clamp01f(1 - float32(math.Abs(float64(prevDist))))
				if prevOp > 0.01 {
					ui.Box(c).Absolute().Left(0).Right(0).Top(0).Height(20).Center().
						Translate(0, prevDist*18).Opacity(prevOp).Blur(min(float32(2), float32(math.Abs(float64(prevDist)))*1.5)).
						Children(func() {
							ui.Text(c, strconv.Itoa(col.prevDigit)).FontSize(13).FontWeight(600).
								TextColor(color).FontFeatures("tnum").SingleLine()
						})
				}
				curOp := clamp01f(1 - float32(math.Abs(float64(curDist))))
				ui.Box(c).Absolute().Left(0).Right(0).Top(0).Height(20).Center().
					Translate(0, curDist*18).Opacity(curOp).Blur(min(float32(2), float32(math.Abs(float64(curDist)))*1.5)).
					Children(func() {
						ui.Text(c, strconv.Itoa(col.digit)).FontSize(13).FontWeight(600).
							TextColor(color).FontFeatures("tnum").SingleLine()
					})
			})
		}
		ui.Text(c, "%").FontSize(13).FontWeight(600).TextColor(color).FontFeatures("tnum").SingleLine()
	})
	return row
}

type pillMarqueeState struct {
	textKey string
	started time.Time
}

func renderPillInlineTextOrMarquee(c *ui.Context, key, title, body string, titleColor, bodyColor ui.Color, maxTextW float32, disableMotion bool) {
	renderInline := func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if title != "" {
				ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(titleColor).SingleLine().Shrink(0)
			}
			if body != "" {
				ui.Text(c, body).FontSize(13).FontWeight(500).TextColor(bodyColor).SingleLine().Shrink(0)
			}
		})
	}

	if title == "" && body == "" {
		return
	}

	var totalW float32
	if title != "" {
		w, _ := c.MeasureText(0, ui.Span{Text: title, Size: 13, Weight: 600})
		totalW += w
	}
	if body != "" {
		w, _ := c.MeasureText(0, ui.Span{Text: body, Size: 13, Weight: 500})
		if title != "" {
			totalW += 6
		}
		totalW += w
	}

	overflow := totalW - maxTextW
	if overflow <= 2 || disableMotion || maxTextW <= 0 {
		ui.Row(c).FillWidth().MinWidth(0).Height(20).Clip().Gap(6).AlignItems(ui.Center).Children(func() {
			if title != "" {
				t := ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(titleColor).SingleLine().Ellipsis("…")
				if body == "" {
					t.Shrink(1)
				} else {
					t.Shrink(0)
				}
			}
			if body != "" {
				ui.Text(c, body).FontSize(13).FontWeight(500).TextColor(bodyColor).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			}
		})
		return
	}

	sig := title + "\x00" + body
	marquee := ui.Box(c.Key(key + "\x00" + sig)).Width(maxTextW).Height(20).Clip().AlignItems(ui.Center)
	st := ui.Local(marquee, "mq", func() pillMarqueeState { return pillMarqueeState{} })
	if st.textKey != sig || st.started.IsZero() {
		st.textKey = sig
		st.started = c.Now()
	}

	travelMs := max(600.0, (float64(overflow)/pillMarqueeSpeedPtSec)*1000.0)
	cycleMs := 2.0 * (pillMarqueePauseMs + travelMs)
	elapsedMs := float64(c.Now().Sub(st.started).Milliseconds())
	phase := math.Mod(max(0, elapsedMs), cycleMs)
	fwd := min(1.0, max(0.0, (phase-pillMarqueePauseMs)/travelMs))
	bwd := min(1.0, max(0.0, (phase-travelMs-2.0*pillMarqueePauseMs)/travelMs))
	offsetX := -overflow * float32(fwd-bwd)
	// Avoid spinning 60/120fps frames while the marquee rests at either end.
	switch {
	case phase < pillMarqueePauseMs:
		c.After(time.Duration(max(16.0, pillMarqueePauseMs-phase)) * time.Millisecond)
	case phase >= pillMarqueePauseMs+travelMs && phase < 2.0*pillMarqueePauseMs+travelMs:
		c.After(time.Duration(max(16.0, 2.0*pillMarqueePauseMs+travelMs-phase)) * time.Millisecond)
	default:
		c.AnimationFrame()
	}

	trackW := float32(math.Ceil(float64(totalW))) + 8
	marquee.Children(func() {
		ui.Box(c).Absolute().Left(offsetX).Top(0).Width(trackW).Height(20).Justify(ui.Center).Children(renderInline)
	})
}

type pillToastModel struct {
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
}

func (a *app) measurePillToastGeometry(c *ui.Context, tx interface {
	NotifDismiss() string
}, m pillToastModel, tone pillToneSpec, expanded bool, availW float32) (targetW, targetH, targetR float32, padEnd float32) {
	padEnd = pillPadStart
	var trailingW float32
	hasAction := m.ActionLabel != "" && !tone.progress
	hasClose := !m.HideClose
	if hasAction || hasClose {
		padEnd = pillPadEnd
	}
	if hasAction {
		aw, _ := c.MeasureText(0, ui.Span{Text: m.ActionLabel, Size: 13, Weight: 500})
		aw = float32(math.Ceil(float64(aw))) + 2
		trailingW += pillGap + max(float32(36), aw+20)
	}
	if hasClose {
		if hasAction {
			trailingW += (pillGap + pillCloseJoinMargin) + pillCloseSize
		} else {
			trailingW += pillGap + pillCloseSize
		}
	}

	var pctW float32
	if tone.progress {
		pctW = pillGap + 38
	}

	var titleW, bodyW float32
	if m.Title != "" {
		titleW, _ = c.MeasureText(0, ui.Span{Text: m.Title, Size: 13, Weight: 600})
		titleW = float32(math.Ceil(float64(titleW))) + 2
	}
	if m.Body != "" {
		bodyW, _ = c.MeasureText(0, ui.Span{Text: m.Body, Size: 13, Weight: 500})
		bodyW = float32(math.Ceil(float64(bodyW))) + 2
	}

	inlineTextW := titleW
	if m.Body != "" && !expanded && !tone.progress {
		if inlineTextW > 0 {
			inlineTextW += 6
		}
		inlineTextW += bodyW
	}

	maxW := min(availW, float32(340))
	if m.Body == "" {
		maxW = min(availW, float32(420))
	}
	if maxW < 160 {
		maxW = availW
	}

	const borderAndSafety = float32(4)
	naturalW := pillPadStart + pillIndicatorSize + pillGap + inlineTextW + pctW + trailingW + padEnd + borderAndSafety
	targetW = min(maxW, max(float32(120), naturalW))

	if expanded && m.Body != "" && !tone.progress {
		expW := max(targetW, min(availW, float32(310)))
		if expW < 180 {
			expW = targetW
		}
		targetW = expW
		_, bodyH := c.MeasureText(max(float32(80), targetW-24), ui.Span{Text: m.Body, Size: 13, Weight: 400})
		targetH = pillMinHeight + 1 + 12 + max(float32(18), bodyH) + 11
		targetR = pillExpandedRadius
		return targetW, targetH, targetR, padEnd
	}

	return targetW, pillMinHeight, pillCollapsedRadius, padEnd
}

func (a *app) renderPillToastCard(
	c *ui.Context,
	p uiPalette,
	cardKey any,
	instanceSeq uint64,
	m pillToastModel,
	expanded bool,
	onToggleExpand func(),
	closeLabel string,
	expandHint string,
	collapseHint string,
	pos int,
	shownAt time.Time,
	disableMotion bool,
	availW float32,
	onHoverOrFocus func(held bool),
) {
	t := c.Theme()
	tone := resolvePillTone(m.Status, p)
	canExpand := onToggleExpand != nil && m.Body != "" && !tone.progress
	isExpanded := canExpand && expanded

	targetW, targetH, targetR, padEnd := a.measurePillToastGeometry(c, a.tx(c), m, tone, isExpanded, availW)

	card := ui.Column(c.Key(cardKey)).Clip()

	// Track whether this card instance previously rendered so newly opened toasts
	// jump to initial dimensions while in-place status/disclosure changes spring resize.
	type cardAnimState struct {
		seq          uint64
		hadAction    bool
		hadClose     bool
		hoverOrFocus bool
		swipeOffset  ui.Point
	}
	st := ui.Local(card, "card-state", func() cardAnimState { return cardAnimState{} })
	sameInstance := st.seq == instanceSeq && st.seq != 0
	hasAction := m.ActionLabel != "" && !tone.progress
	hasClose := !m.HideClose
	actionAppear := sameInstance && !st.hadAction && hasAction
	closeAppear := sameInstance && !st.hadClose && hasClose
	if !sameInstance {
		st.seq = instanceSeq
		st.swipeOffset = ui.Point{}
	}
	st.hadAction = hasAction
	st.hadClose = hasClose

	var pillDragY float32
	if !m.HideClose && m.OnClose != nil {
		// Allow swipe-to-dismiss for both top toasts (swipe up/down) and bottom
		// toasts (swipe down/up) so default bottom-anchored mobile toasts dismiss naturally.
		dragOpts := ui.DraggableOptions{
			Axis:   ui.Vertical,
			Bounds: &ui.Rect{Y: -76, H: 152},
			Snap: func(pt ui.Point) ui.Point {
				if pt.Y <= -30 {
					return ui.Point{Y: -76}
				}
				if pt.Y >= 30 {
					return ui.Point{Y: 76}
				}
				return ui.Point{}
			},
			Animation: a.gestureSheetAnim(c),
		}
		if disableMotion || c.Preferences().ReduceMotion {
			dragOpts.Animation = ui.Animation{Duration: time.Millisecond}
		}
		card.Draggable(&st.swipeOffset, dragOpts)
		pillDragY = card.DragOffset().Y
		absDragY := max(pillDragY, -pillDragY)
		absOffY := max(st.swipeOffset.Y, -st.swipeOffset.Y)
		if !card.Dragging() && absOffY >= 42 && (!card.Transitioning() || absDragY >= 56) {
			st.swipeOffset = ui.Point{}
			a.touchHapticLight(c)
			m.OnClose()
			return
		}
	}

	var liveW, liveH, liveR float32
	if !sameInstance || disableMotion {
		liveW = card.Jump("pill-w", targetW)
		liveH = card.Jump("pill-h", targetH)
		liveR = card.Jump("pill-r", targetR)
	} else {
		liveW = card.AnimateTo("pill-w", targetW, pillResizeSpring)
		liveH = card.AnimateTo("pill-h", targetH, pillResizeSpring)
		liveR = card.AnimateTo("pill-r", targetR, pillResizeSpring)
	}

	a.applyPillSurface(card, c, p, liveR, tone.accentTint)
	if tone.accentTint && !c.Preferences().HighContrast {
		card.Draw(func(pt *ui.Painter, r ui.Rect) {
			pt.Clip(r, liveR, func() {
				drawHD2DPixelLattice(pt, r, 14, mapBoolFloat(t.Dark, 0.028, 0.020), t.Dark, p)
			})
		})
	}
	card.Size(liveW, liveH)

	if !disableMotion && !shownAt.IsZero() {
		raw := c.Now().Sub(shownAt).Seconds() / pillEnterDuration.Seconds()
		if raw < 0 {
			raw = 0
		}
		if raw < 1 {
			u := pillFluidEase(float32(raw))
			dy := 8 * (1 - u)
			if pos < 3 {
				dy = -8 * (1 - u)
			}
			sc := 0.96 + 0.04*u
			card.Opacity(0.15+0.85*u).Scale(sc, sc).Translate(0, dy)
			c.AnimationFrame()
		}
	}
	if absDragY := max(pillDragY, -pillDragY); absDragY > 0.5 {
		card.Opacity(max(0.25, 1-min(1, absDragY/64)*0.75))
	}

	held := card.Hovered() || card.FocusWithin() || isExpanded
	if onHoverOrFocus != nil {
		onHoverOrFocus(held)
	}
	st.hoverOrFocus = held

	// Calculate available center text width inside the current live pill width so
	// trailing controls stay 10pt from the live right edge without scaling.
	var trailingReserved float32
	if hasAction || hasClose {
		if hasAction {
			aw, _ := c.MeasureText(0, ui.Span{Text: m.ActionLabel, Size: 13, Weight: 500})
			aw = float32(math.Ceil(float64(aw))) + 2
			trailingReserved += pillGap + max(float32(36), aw+20)
		}
		if hasClose {
			if hasAction {
				trailingReserved += (pillGap + pillCloseJoinMargin) + pillCloseSize
			} else {
				trailingReserved += pillGap + pillCloseSize
			}
		}
	}
	var pctReserved float32
	if tone.progress {
		pctReserved = pillGap + 38
	}
	centerMaxW := max(float32(20), targetW-pillPadStart-pillIndicatorSize-pillGap-pctReserved-trailingReserved-padEnd-2)

	card.Children(func() {
		ui.Row(c).Height(pillMinHeight).FillWidth().Padding(pillPadBlock, padEnd, pillPadBlock, pillPadStart).
			Gap(pillGap).AlignItems(ui.Center).Children(func() {
			// Leading 18x18 pixel indicator / progress ring
			if tone.progress {
				pctVal := float32(0)
				if m.Progress != nil {
					pctVal = float32(*m.Progress)
				}
				renderPillProgressRing(c, "progress-ring", pctVal, tone.indicatorColor, t.Dark, disableMotion)
			} else {
				renderPillStatusGlyph(c, "indicator-swap", tone.glyphKind, tone.indicatorColor, t.Dark, p, disableMotion)
			}

			// Title + optional inline body / marquee / disclosure button
			titleSlot := ui.Row(c).Grow(1).MinWidth(0).Height(24).AlignItems(ui.Center).Clip()
			titleSlot.Children(func() {
				swapIdentity := m.Title + "\x00" + strconv.FormatBool(isExpanded)
				if canExpand {
					disclLabel := m.Title
					if m.Body != "" {
						disclLabel += ". " + m.Body
					}
					tip := expandHint
					if isExpanded {
						tip = collapseHint
					}
					trigger := ui.ButtonBase(c.Key("notif-disclosure")).FillWidth().Height(24).
						AlignItems(ui.Center).Justify(ui.Start).Label(disclLabel).Tooltip(tip).Expanded(isExpanded)
					trigger.Children(func() {
						renderPillSwap(c, "title-swap", swapIdentity, disableMotion, func(ctx *ui.Context) {
							if isExpanded {
								ui.Text(ctx, m.Title).FontSize(13).FontWeight(600).TextColor(tone.titleColor).SingleLine().Ellipsis("…")
							} else {
								renderPillInlineTextOrMarquee(ctx, "marquee", m.Title, m.Body, tone.titleColor, p.Muted, centerMaxW, disableMotion)
							}
						})
					})
					trigger.OnClick(onToggleExpand)
				} else {
					renderPillSwap(c, "title-swap", swapIdentity, disableMotion, func(ctx *ui.Context) {
						renderPillInlineTextOrMarquee(ctx, "marquee", m.Title, m.Body, tone.titleColor, p.Muted, centerMaxW, disableMotion)
					})
				}
			})

			if tone.progress {
				pctInt := 0
				if m.Progress != nil {
					pctInt = int(math.Round(*m.Progress))
				}
				renderPillRollingNumber(c, "progress-num", pctInt, p.Text, disableMotion)
			}

			if hasAction {
				renderPillActionControl(c, "notif-action", m.ActionLabel, tone.controlColor, disableMotion, actionAppear, func() {
					if m.OnAction != nil {
						m.OnAction()
					}
					if !m.KeepOpenOnAction && m.OnClose != nil {
						m.OnClose()
					}
				})
			}

			if hasClose {
				renderPillCloseControl(c, "notif-dismiss", closeLabel, p.Text, hasAction, disableMotion, closeAppear, m.OnClose)
			}
		})

		showDetails := isExpanded || (!disableMotion && canExpand && liveH > pillMinHeight+1.0)
		if showDetails {
			detailOp := float32(1)
			if !isExpanded && !disableMotion {
				detailOp = clamp01f((liveH - pillMinHeight) / 18)
			}
			// Full-width disclosure details with 1pt hairline divider.
			sep := p.Text.Alpha(0.09)
			if c.Preferences().HighContrast {
				sep = p.Border
			}
			ui.Box(c).FillWidth().Height(1).Shrink(0).Opacity(detailOp).Background(sep)
			ui.Box(c).FillWidth().Padding(12, 12, 11, 12).Opacity(detailOp).Children(func() {
				ui.Text(c, m.Body).FontSize(13).TextColor(p.Muted).Selectable()
			})
		}
	})
}

// queueToast posts a toast from a callback that has no ui.Context, such as an
// RPC completion or a tray action. The next frame of whichever window renders
// the toast viewport hands it to that window, so the result appears where the
// user is looking instead of in a hidden or occluded window.
func (a *app) queueToast(kind, title, body string) {
	if strings.TrimSpace(title) == "" && strings.TrimSpace(body) == "" {
		return
	}
	a.pendingToasts = append(a.pendingToasts, ui.Toast{Type: kind, Title: title, Description: body})
	a.invalidateAllWindows()
}

func (a *app) queueErrorToast(err error) {
	if err == nil {
		return
	}
	if msg := a.formatAppError(err); msg != "" {
		if a.diag.enabled.Load() {
			a.recordDiag("ui", "error_toast", diagnosticErrorFields(err))
		}
		a.queueToast("error", a.msg().NotifStatusError(), msg)
	}
}

// queueToastID posts a toast that a later toast with the same ID replaces, as
// for work that reports its progress and then its result.
func (a *app) queueToastID(id, kind, title, body string, timeout time.Duration) {
	if strings.TrimSpace(title) == "" && strings.TrimSpace(body) == "" {
		return
	}
	a.dropPendingToast(id)
	a.pendingToasts = append(a.pendingToasts, ui.Toast{ID: id, Type: kind, Title: title, Description: body, Timeout: timeout})
	a.invalidateAllWindows()
}

// closeToastID closes a toast posted with queueToastID, including one queued
// but not yet handed to a window.
func (a *app) closeToastID(id string) {
	if strings.TrimSpace(id) == "" {
		return
	}
	a.dropPendingToast(id)
	a.pendingToastCloses = append(a.pendingToastCloses, id)
	a.invalidateAllWindows()
}

func (a *app) dropPendingToast(id string) {
	if len(a.pendingToasts) == 0 {
		return
	}
	kept := a.pendingToasts[:0]
	for _, t := range a.pendingToasts {
		if t.ID != id {
			kept = append(kept, t)
		}
	}
	a.pendingToasts = kept
}

func (a *app) flushQueuedToasts(c *ui.Context) {
	if len(a.pendingToasts) == 0 && len(a.pendingToastCloses) == 0 {
		return
	}
	// A background window must not consume a toast the focused window should
	// show, or the result lands behind the window the user is looking at.
	if w := mygo.FocusedWindow(); w != nil && !w.IsDestroyed() && !c.WindowActive() {
		return
	}
	closes := a.pendingToastCloses
	a.pendingToastCloses = nil
	for _, id := range closes {
		c.CloseToast(id)
	}
	pending := a.pendingToasts
	a.pendingToasts = nil
	for _, t := range pending {
		c.AddToast(t)
	}
}

// renderWindowPillToasts replaces MyGo's default rectangular window toast viewport
// with the Lenso Pill Toast component for all c.Toast / c.ToastAction calls.
func (a *app) renderWindowPillToasts(c *ui.Context, p uiPalette) {
	a.flushQueuedToasts(c)
	tx := a.tx(c)
	pos := a.prefs.Notifications.Position
	disableMotion := a.pillMotionDisabled(c)
	ui.ToastViewportBase(c, func(viewport ui.Element, toasts []ui.Toast) {
		vp := a.viewport
		if vp.WindowW == 0 {
			vp = a.updateViewportProfile(c)
		}
		if vp.IsCompact() {
			// Compact phones dock the composer and Home Indicator along the bottom edge,
			// so anchor pill toasts cleanly below the top Dynamic Island safe area.
			pos = 1
		}
		topPad := max(float32(16), vp.SafeTop+8)
		rightPad := max(float32(16), vp.SafeRight+8)
		bottomPad := max(float32(16), vp.SafeBottom+8)
		leftPad := max(float32(16), vp.SafeLeft+8)
		viewport.Padding(topPad, rightPad, bottomPad, leftPad).Gap(8)
		if pos < 3 {
			viewport.Justify(ui.Start)
		} else {
			viewport.Justify(ui.End)
		}
		switch pos % 3 {
		case 0:
			viewport.AlignItems(ui.Start)
		case 1:
			viewport.AlignItems(ui.Center)
		default:
			viewport.AlignItems(ui.End)
		}
		if len(toasts) == 0 {
			return
		}
		availW := max(float32(180), vp.WindowW-leftPad-rightPad)
		if availW <= 0 {
			availW = 420
		}
		exitY := float32(10)
		if pos < 3 {
			exitY = -10
		}
		for _, ts := range toasts {
			parts := ui.ToastBase(c, ts)
			if !disableMotion {
				parts.Root.Transition(ui.ElementTransition{
					Position:     true,
					Duration:     180 * time.Millisecond,
					ExitDuration: 135 * time.Millisecond,
					Ease:         motionEaseOut,
					Exit:         &ui.Motion{Y: exitY, Scale: 0.95, Opacity: 0},
				})
			}
			seq := ui.Local(parts.Root, "win-toast-seq", func() uint64 { return uint64(c.Now().UnixNano()) | 1 })
			shown := ui.Local(parts.Root, "win-toast-at", func() time.Time { return c.Now() })
			exp := ui.Local(parts.Root, "win-toast-exp", func() bool { return false })
			parts.Root.Children(func() {
				a.renderPillToastCard(
					c,
					p,
					"win-toast-"+ts.ID,
					*seq,
					pillToastModel{
						ID:          ts.ID,
						Title:       ts.Title,
						Body:        ts.Description,
						Status:      ts.Type,
						ActionLabel: ts.Action,
						OnAction:    ts.OnAction,
						OnClose:     func() { c.CloseToast(ts.ID) },
					},
					*exp,
					func() { *exp = !*exp },
					tx.NotifDismiss(),
					tx.PillExpandDetails(),
					tx.PillCollapseDetails(),
					pos,
					*shown,
					disableMotion,
					availW,
					nil,
				)
			})
		}
	})
}

type pillWarpStar struct {
	uX, uY float32
	size   float32
	layer  float32
	hue    uint8
	phase  float32
	speed  float32
}

type pillWarpState struct {
	initialized  bool
	stars        [22]pillWarpStar
	lastTick     time.Time
	hovered      bool
	pressed      bool
	wasPressed   bool
	highContr    bool
	mx, my       float32
	smx, smy     float32
	energy       float32
	phase        float32
	warpOffset   float32
	pressFlash   float32
	holdElapsed  float32
	holdCharge   float32
	releaseBurst float32
}

func newPillWarpState() pillWarpState {
	st := pillWarpState{initialized: true}
	// Deterministic Mulberry32 seed matching Proposal D (Starship Warp Capsule).
	seed := uint32('D') * 9973
	nextRng := func() float32 {
		seed += 0x6D2B79F5
		t := seed
		t = (t ^ (t >> 15)) * (t | 1)
		t ^= t + (t^(t>>7))*(t|61)
		return float32((t^(t>>14))>>0) / 4294967296.0
	}
	for i := range st.stars {
		uX := nextRng()
		uY := nextRng()
		size := float32(2)
		if nextRng() < 0.30 {
			size = 3
		}
		layer := float32(1.0)
		if nextRng() < 0.40 {
			layer = 0.45
		}
		hue := uint8(nextRng() * 4)
		if hue > 3 {
			hue = 3
		}
		st.stars[i] = pillWarpStar{
			uX:    uX,
			uY:    uY,
			size:  size,
			layer: layer,
			hue:   hue,
			phase: nextRng() * math.Pi * 2,
			speed: 0.7 + nextRng()*1.4,
		}
	}
	return st
}

func pillMod32(v, m float32) float32 {
	if m <= 0 {
		return 0
	}
	r := float32(math.Mod(float64(v), float64(m)))
	if r < 0 {
		r += m
	}
	return r
}

func pillWarpHueColor(hue uint8, primary, secondary, tertiary, warning ui.Color) ui.Color {
	switch hue {
	case 0:
		return primary
	case 1:
		return secondary
	case 2:
		return tertiary
	default:
		return warning
	}
}

// renderPillPixelKongIcon draws the crisp 7x7 square-pixel Kong Eclipsed Ring
// emblem used inside Galactic New Session glass pill buttons.
func renderPillPixelKongIcon(c *ui.Context, boxSize, iconSize float32, dark bool, p uiPalette, st *pillWarpState, disableMotion bool) ui.Element {
	primary, secondary, tertiary := pixelAccents(dark, p)
	warning := p.Warning
	if warning.A == 0 {
		warning = uiColors(dark).Warning
	}
	return ui.Box(c).Size(boxSize, boxSize).Shrink(0).IgnoreInput(true).AccessHidden(true).Draw(func(pt *ui.Painter, box ui.Rect) {
		var rows = [7]string{
			"..CC..T",
			".A...ST",
			"C......",
			"V.....V",
			"V....VC",
			".V..CC.",
			"..VCC..",
		}
		cell := iconSize / 7
		px := float32(math.Round(float64(cell)))
		if px < 1.5 {
			px = cell
		}
		ox := box.X + float32(math.Round(float64((box.W-cell*7)/2)))
		oy := box.Y + float32(math.Round(float64((box.H-cell*7)/2)))
		pulse := !disableMotion && st != nil && st.energy > 0.15 && math.Sin(float64(st.phase*6)) > 0.2
		od := float32(0)
		spinAngle := float64(0)
		if !disableMotion && st != nil {
			od = max(st.holdCharge, st.releaseBurst*0.70)
			if od > 0.04 {
				spinAngle = float64(st.phase * (4.2 + 5.0*od))
			}
		}
		twinkleCol := tertiary
		if pulse {
			twinkleCol = tertiary.Mix(ui.Hex("#ffffff"), 0.72)
		}
		for r := 0; r < 7; r++ {
			for col := 0; col < 7; col++ {
				ch := rows[r][col]
				if ch == '.' {
					continue
				}
				var fill ui.Color
				switch ch {
				case 'A':
					fill = warning
				case 'V':
					fill = secondary
				case 'S':
					fill = tertiary
				case 'T':
					fill = twinkleCol
				default:
					fill = primary
				}
				if od > 0.04 && (ch == '#' || ch == 'V' || ch == 'S') {
					theta := math.Atan2(float64(r-3), float64(col-3))
					wave := float32(0.5 + 0.5*math.Cos(theta-spinAngle))
					hotCol := tertiary.Mix(ui.Hex("#ffffff"), 0.55*od)
					fill = fill.Mix(hotCol, od*wave*0.85)
				}
				x := ox + float32(math.Round(float64(float32(col)*cell)))
				y := oy + float32(math.Round(float64(float32(r)*cell)))
				pt.Fill(ui.Rect{X: x, Y: y, W: px, H: px}, fill, 0)
			}
		}
	})
}

// attachPillStarshipWarp seals Proposal D (Starship Warp Capsule) inside an
// interactive optical-rim pill button: idle renders a 0-FPS deterministic pixel
// constellation, while hover/press wakes rightward discrete-pixel warp streaks,
// cursor parallax, and an optical crystal specular glint painted over the cosmos.
func (a *app) attachPillStarshipWarp(btn ui.Element, c *ui.Context, p uiPalette, radius float32, hasRightBadge, disableMotion bool) *pillWarpState {
	t := c.Theme()
	dark := t.Dark
	highContrast := c.Preferences().HighContrast
	glass := a.material == 0 && !c.Preferences().ReduceTransparency
	faceBase := pillSurfaceBaseFace(t, p, glass, false)
	primary, secondary, tertiary := pixelAccents(dark, p)
	warning := p.Warning
	if warning.A == 0 {
		warning = uiColors(dark).Warning
	}
	mode := motionMode(a.motion)

	st := ui.Local(btn, "pill-warp", newPillWarpState)
	if !st.initialized {
		*st = newPillWarpState()
	}

	hovered := btn.Hovered()
	pressed := btn.Pressed()
	st.highContr = highContrast
	if disableMotion {
		st.hovered = hovered
		st.pressed = pressed
		st.wasPressed = pressed
		st.energy = 0
		st.smx = 0
		st.smy = 0
		st.pressFlash = 0
		st.holdElapsed = 0
		st.holdCharge = 0
		st.releaseBurst = 0
		st.lastTick = time.Time{}
	} else {
		px, py, over := btn.PointerPosition()
		if over {
			hovered = true
			st.mx = px
			st.my = py
		}
		if pressed && !st.wasPressed {
			st.pressFlash = 1.0
			st.warpOffset += 46
			st.holdElapsed = 0
		} else if !pressed && st.wasPressed && st.holdCharge > 0.15 {
			// Hyperjump shockwave on releasing a charged hold.
			st.releaseBurst = st.holdCharge
			st.pressFlash = max(st.pressFlash, min(float32(1.0), 0.55+0.45*st.holdCharge))
			st.warpOffset += 84 * st.holdCharge
		}
		st.hovered = hovered
		st.pressed = pressed
		st.wasPressed = pressed
	}

	btn.Draw(func(pt *ui.Painter, box ui.Rect) {
		if box.W < 24 || box.H < 16 {
			return
		}
		now := pt.Now()
		if !disableMotion {
			var dt float64
			if st.lastTick.IsZero() {
				if st.hovered || st.pressed || st.pressFlash > 0.01 {
					dt = 1.0 / 60.0
					st.lastTick = now
				}
			} else {
				dt = now.Sub(st.lastTick).Seconds()
				st.lastTick = now
				if dt <= 0 {
					dt = 1.0 / 60.0
				} else if dt > 0.05 {
					dt = 0.05
				}
			}
			if dt > 0 {
				targetEnergy := float32(0)
				eRate := float32(4.2)
				if st.hovered || st.pressed {
					targetEnergy = 1.0
					eRate = 9.0
				}
				stepE := min(float32(1), float32(dt)*eRate)
				st.energy += (targetEnergy - st.energy) * stepE
				if math.Abs(float64(targetEnergy-st.energy)) < 0.005 {
					st.energy = targetEnergy
				}

				targetMx, targetMy := float32(0), float32(0)
				if st.hovered && box.W > 0 && box.H > 0 {
					targetMx = clamp01f(st.mx/box.W)*2 - 1
					targetMy = clamp01f(st.my/box.H)*2 - 1
				}
				stepM := min(float32(1), float32(dt)*10.0)
				st.smx += (targetMx - st.smx) * stepM
				st.smy += (targetMy - st.smy) * stepM
				if !st.hovered {
					if math.Abs(float64(st.smx)) < 0.004 {
						st.smx = 0
					}
					if math.Abs(float64(st.smy)) < 0.004 {
						st.smy = 0
					}
				}

				st.pressFlash = max(float32(0), st.pressFlash-float32(dt)*2.4)
				if st.pressed {
					st.holdElapsed += float32(dt)
					// Asymmetric hold charge: wait 60ms so quick clicks stay snappy, then ramp linearly to 1.0 at 820ms.
					st.holdCharge = clamp01f((st.holdElapsed - 0.06) / 0.76)
				} else {
					st.holdElapsed = 0
					st.holdCharge = max(float32(0), st.holdCharge-float32(dt)*8.5)
				}
				st.releaseBurst = max(float32(0), st.releaseBurst-float32(dt)*2.8)
				boost := max(st.holdCharge, st.releaseBurst*0.75)
				if st.energy > 0.005 || boost > 0.005 {
					mScale := float32(1.0)
					switch mode {
					case motionNatural:
						mScale = 0.85
					case motionSnappy:
						mScale = 1.08
					case motionOverdrive:
						mScale = 1.28
					}
					accel := boost * (0.35 + 0.65*boost)
					st.phase += float32(dt) * (0.75 + 0.55*st.energy + 2.8*boost) * mScale
					st.warpOffset += float32(dt) * (14 + 82*st.energy + 420*accel) * mScale
				}
			}

			awake := st.hovered || st.pressed || st.energy > 0.005 ||
				st.holdCharge > 0.005 || st.releaseBurst > 0.005 ||
				math.Abs(float64(st.smx)) > 0.004 || math.Abs(float64(st.smy)) > 0.004 ||
				st.pressFlash > 0.01
			if awake {
				pt.AnimationFrame()
			} else {
				st.lastTick = time.Time{}
			}
		}

		inner := ui.Rect{
			X: box.X + 0.5,
			Y: box.Y + 0.5,
			W: max(0, box.W-1),
			H: max(0, box.H-1),
		}
		innerRad := max(0, radius-0.5)
		pxShift := st.smx * 5.5
		pyShift := st.smy * 2.5

		pt.Clip(inner, innerRad, func() {
			od := max(st.holdCharge, st.releaseBurst*0.72)

			// 1. Subtle pixel-matrix lattice inside the glass (scrolls during overdrive).
			if !st.highContr {
				gridShift := float32(0)
				latAlpha := float32(0.032)
				if dark {
					latAlpha = 0.038
				}
				if od > 0.02 {
					gridShift = pillMod32(st.warpOffset*0.35, 16)
					latAlpha += od * 0.042
				}
				latticeCol := p.Text.Alpha(latAlpha)
				if dark {
					latticeCol = ui.RGBA(255, 255, 255, min(float32(0.11), latAlpha))
				}
				startGx := float32(16) - gridShift
				for gx := startGx; gx < box.W; gx += 16 {
					if gx < 1 {
						continue
					}
					pt.Fill(ui.Rect{X: box.X + gx, Y: box.Y, W: 1, H: box.H}, latticeCol, 0)
				}
				midY := float32(math.Round(float64(box.H * 0.5)))
				pt.Fill(ui.Rect{X: box.X, Y: box.Y + midY, W: box.W, H: 1}, latticeCol, 0)
			}

			// 2. Soft Violet/Cyan nebula underglow & overdrive core shockwave rings in glass cavity.
			nebulaCx := float32(0.66)
			if hasRightBadge {
				nebulaCx = 0.60
			}
			nebulaCx += (pxShift * 0.6) / max(1, box.W)
			glowAlpha := float32(0.062)
			if dark {
				glowAlpha = 0.145
			}
			if st.highContr {
				glowAlpha *= 0.45
			}
			glowAlpha *= 0.45 + 0.55*st.energy + 0.90*od
			nebRadius := min(72, max(44, box.W*0.26)) * (1 + 0.32*od)
			nebInner := secondary.Mix(tertiary, 0.35*od)
			nebMid := tertiary.Mix(ui.Hex("#ffffff"), 0.28*od)
			pt.FillRadialGradient(inner, ui.RadialGradient{
				Center: ui.Point{X: nebulaCx, Y: 0.5},
				Radius: nebRadius,
				Stops: []ui.GradientStop{
					{Color: nebInner.Alpha(glowAlpha), At: 0},
					{Color: nebMid.Alpha(glowAlpha * 0.48), At: 0.55},
					{Color: nebInner.Alpha(0), At: 1},
				},
			}, innerRad)

			if od > 0.08 && !st.highContr {
				if od > 0.12 {
					coreAlpha := float32(0.12)
					if dark {
						coreAlpha = 0.26
					}
					coreAlpha *= od
					pt.FillRadialGradient(inner, ui.RadialGradient{
						Center: ui.Point{X: nebulaCx, Y: 0.5},
						Radius: min(36, box.H*0.95) * (0.65 + 0.55*od),
						Stops: []ui.GradientStop{
							{Color: ui.Hex("#ffffff").Alpha(coreAlpha * 0.85), At: 0},
							{Color: tertiary.Alpha(coreAlpha), At: 0.45},
							{Color: tertiary.Alpha(0), At: 1},
						},
					}, innerRad)
				}

				cxNeb := box.X + box.W*nebulaCx
				cyNeb := box.Y + box.H*0.5
				for w := 0; w < 2; w++ {
					wp := pillMod32(st.phase*0.85+float32(w)*0.5, 1.0)
					ringA := (1 - wp) * od * 0.44
					if dark {
						ringA = (1 - wp) * od * 0.62
					}
					if ringA <= 0.02 {
						continue
					}
					rx := max(float32(6), wp*box.W*0.48)
					ry := max(float32(4), wp*box.H*0.62)
					ringCol := tertiary.Mix(ui.Hex("#ffffff"), (1-wp)*0.65).Alpha(ringA)
					for k := 0; k < 16; k++ {
						ang := float64(k) * 2 * math.Pi / 16
						sx := float32(math.Round(float64(cxNeb+float32(math.Cos(ang))*rx))) - 1
						sy := float32(math.Round(float64(cyNeb+float32(math.Sin(ang))*ry))) - 1
						pt.Fill(ui.Rect{X: sx, Y: sy, W: 2, H: 2}, ringCol, 0)
					}
				}
				if od > 0.35 {
					sparkA := float32(0.35+0.55*od) * float32(0.75+0.25*math.Sin(float64(st.phase*18)))
					if !dark {
						sparkA *= 0.85
					}
					pt.Fill(ui.Rect{
						X: float32(math.Round(float64(cxNeb))) - 1,
						Y: float32(math.Round(float64(cyNeb))) - 1,
						W: 2,
						H: 2,
					}, tertiary.Mix(ui.Hex("#ffffff"), 0.80).Alpha(sparkA), 0)
				}
			}

			// 3. Deterministic 2pt/3pt square pixel stars & rightward warp streaks.
			xMin := float32(14)
			spanW := max(float32(28), box.W-28)
			if hasRightBadge && box.W > 76 {
				spanW = max(float32(32), box.W-48)
			}
			labelMaxX := min(box.W-12, float32(106))
			if !hasRightBadge {
				labelMaxX = box.W - 10
			}
			ySpan := max(float32(6), box.H-10.5)
			for i := range st.stars {
				s := st.stars[i]
				lx := xMin + pillMod32(s.uX*spanW+st.warpOffset*(0.40+s.layer*0.85), spanW) + pxShift*s.layer
				lyBase := 4.5 + s.uY*ySpan
				ly := lyBase + (box.H*0.5-lyBase)*(0.20*od) + pyShift*s.layer
				twinkle := float32(0.66 + 0.34*math.Sin(float64(st.phase*s.speed*2.1+s.phase)))
				baseAlpha := float32(0.56 + 0.16*st.energy + 0.22*od)
				if dark {
					baseAlpha = 0.70 + 0.16*st.energy + 0.22*od
				}
				alpha := min(float32(0.98), baseAlpha) * twinkle * (0.45 + 0.55*s.layer)
				if st.highContr {
					alpha *= 0.40
				}
				if lx > 26 && lx < labelMaxX {
					if ly > 6.5 && ly < box.H-7.5 {
						alpha *= max(float32(0.14), 0.18-0.04*od)
					} else {
						alpha *= 0.48
					}
				}
				if hasRightBadge && lx > box.W-54 {
					alpha *= 0.24
				}
				col := pillWarpHueColor(s.hue, primary, secondary, tertiary, warning)
				segs := 1
				if st.energy > 0.52 {
					segs = 3
				} else if st.energy > 0.12 {
					segs = 2
				}
				if st.pressFlash > 0.25 && segs == 3 {
					segs = 4
				}
				if od > 0.05 {
					segs = max(segs, min(8, 3+int(od*5.2)))
				}
				ry := box.Y + float32(math.Round(float64(ly)))
				baseX := box.X + float32(math.Round(float64(lx)))
				hotHead := tertiary.Mix(ui.Hex("#ffffff"), 0.72*od)
				for k := 0; k < segs; k++ {
					segCol := col
					if k == 0 && od > 0.12 {
						segCol = col.Mix(hotHead, 0.55*od)
					} else if k == 1 && od > 0.45 {
						segCol = col.Mix(tertiary, 0.35*od)
					}
					falloff := float32(0.28)
					if segs > 3 {
						falloff = 0.82 / float32(segs)
					}
					ka := alpha * max(float32(0.10), 1-float32(k)*falloff)
					pt.Fill(ui.Rect{
						X: baseX - float32(k)*(s.size+1),
						Y: ry,
						W: s.size,
						H: s.size,
					}, segCol.Alpha(ka), 0)
				}
			}

			// 4. Gentle text-zone legibility scrim during active warp & overdrive.
			if !st.highContr && ((hasRightBadge && box.W > 130) || (od > 0.08 && box.W > 96)) {
				scrimCol := faceBase
				scrimCol.A = 255
				scrimAlpha := float32(0.44 + 0.18*od)
				if dark {
					scrimAlpha = 0.30 + 0.16*od
				}
				scrimX := box.X + 28
				scrimW := min(96, inner.W-36)
				if !hasRightBadge {
					scrimX = box.X + 24
					scrimW = min(108, inner.W-30)
				}
				scrimRect := ui.Rect{
					X: scrimX,
					Y: inner.Y,
					W: scrimW,
					H: inner.H,
				}
				if scrimRect.W > 12 {
					pt.FillGradient(scrimRect, ui.LinearGradient{
						Angle: 90,
						Stops: []ui.GradientStop{
							{Color: scrimCol.Alpha(scrimAlpha), At: 0},
							{Color: scrimCol.Alpha(scrimAlpha * 0.72), At: 0.70},
							{Color: scrimCol.Alpha(0), At: 1},
						},
					}, 0)
				}
			}
		})
	})

	btn.DrawOver(func(pt *ui.Painter, box ui.Rect) {
		if box.W < 24 || box.H < 16 {
			return
		}
		inner := ui.Rect{
			X: box.X + 0.5,
			Y: box.Y + 0.5,
			W: max(0, box.W-1),
			H: max(0, box.H-1),
		}
		innerRad := max(0, radius-0.5)
		pt.Clip(inner, innerRad, func() {
			od := max(st.holdCharge, st.releaseBurst*0.75)

			// Optical crystal specular glint band tracking pointer & surging on press/overdrive.
			sheenAlpha := float32(0.10 + 0.12*st.energy + 0.16*st.pressFlash + 0.08*od)
			if dark {
				sheenAlpha = 0.032 + 0.052*st.energy + 0.14*st.pressFlash + 0.12*od
			}
			if st.highContr {
				sheenAlpha *= 0.45
			}
			sheenCx := box.X + box.W*0.50 + st.smx*(box.W*0.22) + st.pressFlash*(box.W*0.36)
			bandHalfW := max(float32(46), box.W*0.26)
			sheenRect := ui.Rect{
				X: sheenCx - bandHalfW,
				Y: inner.Y,
				W: bandHalfW * 2,
				H: inner.H,
			}
			pt.FillGradient(sheenRect, ui.LinearGradient{
				Angle: 112,
				Stops: []ui.GradientStop{
					{Color: ui.RGBA(255, 255, 255, 0), At: 0},
					{Color: ui.RGBA(255, 255, 255, sheenAlpha), At: 0.5},
					{Color: ui.RGBA(255, 255, 255, 0), At: 1},
				},
			}, 0)

			// Secondary repeating prism sweep across crystal lens during overdrive.
			if od > 0.05 && !st.highContr {
				sweepPos := pillMod32(st.phase*1.35, 1.0)
				sweepW := float32(54)
				sweepRect := ui.Rect{
					X: box.X - sweepW*0.6 + sweepPos*(box.W+sweepW*1.2) - sweepW*0.5,
					Y: inner.Y,
					W: sweepW,
					H: inner.H,
				}
				wingA := float32(0.13 * od)
				coreA := float32(0.11 * od)
				if dark {
					wingA = 0.22 * od
					coreA = 0.30 * od
				}
				pt.FillGradient(sweepRect, ui.LinearGradient{
					Angle: 115,
					Stops: []ui.GradientStop{
						{Color: secondary.Alpha(0), At: 0},
						{Color: secondary.Alpha(wingA), At: 0.28},
						{Color: ui.Hex("#ffffff").Alpha(coreA), At: 0.50},
						{Color: tertiary.Alpha(wingA), At: 0.72},
						{Color: primary.Alpha(0), At: 1},
					},
				}, 0)
			}

			// Upper 1pt specular crest & bottom 0.75pt bounce rim above the cosmos layer.
			crestInset := min(box.W*0.18, max(float32(8), radius*0.55))
			topA := float32(0.88 + 0.10*st.energy)
			botA := float32(0.45 + 0.12*st.energy)
			if dark {
				topA = 0.16 + 0.08*st.energy + 0.10*st.pressFlash
				botA = 0.07 + 0.04*st.energy
			}
			crestW := max(0, box.W-2*crestInset)
			pt.Fill(ui.Rect{
				X: box.X + crestInset,
				Y: box.Y + 0.5,
				W: crestW,
				H: 1,
			}, ui.RGBA(255, 255, 255, min(float32(1.0), topA)), 0)
			botInset := crestInset + 4
			if box.W > 2*botInset+4 {
				botW := box.W - 2*botInset
				pt.Fill(ui.Rect{
					X: box.X + botInset,
					Y: box.Y + box.H - 1.25,
					W: botW,
					H: 0.75,
				}, ui.RGBA(255, 255, 255, min(float32(1.0), botA)), 0)
				if od > 0.03 && !st.highContr {
					botChargeW := botW * od
					if botChargeW > 2 {
						pt.FillGradient(ui.Rect{
							X: box.X + botInset,
							Y: box.Y + box.H - 1.25,
							W: botChargeW,
							H: 0.75,
						}, ui.LinearGradient{
							Angle: 0,
							Stops: []ui.GradientStop{
								{Color: primary.Alpha(0), At: 0},
								{Color: secondary.Alpha(0.58 * od), At: 0.55},
								{Color: tertiary.Alpha(0.85 * od), At: 0.85},
								{Color: ui.Hex("#ffffff").Alpha(0.92 * od), At: 1},
							},
						}, 0)
					}
				}
			}
			if od > 0.03 && !st.highContr && crestW > 2 {
				topChargeW := crestW * od
				if topChargeW > 2 {
					pt.FillGradient(ui.Rect{
						X: box.X + crestInset,
						Y: box.Y + 0.5,
						W: topChargeW,
						H: 1,
					}, ui.LinearGradient{
						Angle: 0,
						Stops: []ui.GradientStop{
							{Color: primary.Alpha(0), At: 0},
							{Color: secondary.Alpha(0.75 * od), At: 0.45},
							{Color: tertiary.Alpha(0.95 * od), At: 0.85},
							{Color: ui.Hex("#ffffff").Alpha(0.98 * od), At: 1},
						},
					}, 0)
				}
			}
		})
	})

	return st
}
