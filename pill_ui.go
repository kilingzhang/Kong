package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"math"
	"strconv"
	"time"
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

func resolvePillTone(status string, p kit.Palette) pillToneSpec {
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

func pillSurfaceBaseFace(t *ui.Theme, p kit.Palette, glass, tinted bool) ui.Color {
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

type pillSurfaceOpts struct {
	p       kit.Palette
	radius  float32
	tinted  bool
	hovered bool
	pressed bool
	opaque  bool
}

func (a *app) applyPillSurfaceCore(el ui.Element, c *ui.Context, p kit.Palette, radius float32, tinted, hovered, pressed bool) ui.Element {
	return a.applyPillSurfaceCoreOpaque(el, c, pillSurfaceOpts{p: p, radius: radius, tinted: tinted, hovered: hovered, pressed: pressed})
}

// applyPillSurfaceSolid keeps the same pill optics but paints an opaque face.
// Floating chips such as "Jump to latest" sit above scrolling content, where a
// translucent glass face would let message text show through the capsule.
func (a *app) applyPillSurfaceSolid(el ui.Element, c *ui.Context, p kit.Palette, radius float32, hovered, pressed bool) ui.Element {
	return a.applyPillSurfaceCoreOpaque(el, c, pillSurfaceOpts{p: p, radius: radius, hovered: hovered, pressed: pressed, opaque: true})
}

func (a *app) applyPillSurfaceCoreOpaque(el ui.Element, c *ui.Context, o pillSurfaceOpts) ui.Element {
	p, radius, tinted, hovered, pressed, opaque := o.p, o.radius, o.tinted, o.hovered, o.pressed, o.opaque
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
func (a *app) applyPillSurface(el ui.Element, c *ui.Context, p kit.Palette, radius float32, tinted bool) ui.Element {
	return a.applyPillSurfaceCore(el, c, p, radius, tinted, false, false)
}

// applyPillButtonSurface applies Lenso's interactive optical-rim pill surface
// with Light/Dark hover & press surface mixing and physical press-scale motion.
func (a *app) applyPillButtonSurface(btn ui.Element, c *ui.Context, p kit.Palette, radius float32, tinted, disableMotion bool, pressScaleTarget float32) ui.Element {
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

type pillCloseControlOpts struct {
	key           string
	label         string
	tone          ui.Color
	hasPrevAction bool
	disableMotion bool
	dynamicAppear bool
	onClick       func()
}

func renderPillCloseControl(c *ui.Context, o pillCloseControlOpts) ui.Element {
	key, label, tone, hasPrevAction, disableMotion, dynamicAppear, onClick :=
		o.key, o.label, o.tone, o.hasPrevAction, o.disableMotion, o.dynamicAppear, o.onClick
	btn := ui.ButtonBase(c.Key(key)).
		Size(pillCloseSize, pillCloseSize).Radius(pillCloseSize / 2).
		Center().Shrink(0).Label(label).Tooltip(label)
	if hasPrevAction {
		btn.Margin(0, 0, 0, pillCloseJoinMargin)
	}
	stylePillControl(c, btn, tone, false, disableMotion, dynamicAppear)
	btn.Children(func() {
		kit.CloseIcon.StandardView(c, tone)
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

func renderPillStatusGlyph(c *ui.Context, key, kind string, color ui.Color, dark bool, p kit.Palette, disableMotion bool) ui.Element {
	renderInner := func(kind string, col ui.Color, animOff bool) func(*ui.Context) {
		return func(ctx *ui.Context) {
			box := ui.Box(ctx).Size(pillIndicatorSize, pillIndicatorSize).Center().Shrink(0)
			if col.A > 0 {
				glowA := mapBoolFloat(dark, 0.24, 0.14)
				box.Draw(func(pt *ui.Painter, r ui.Rect) {
					kit.DrawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.62, col, glowA)
				})
			}
			box.Children(func() {
				kit.RenderPixelStatusGlyph(ctx, kind, 15, col, dark, p, animOff)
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
			kit.DrawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.62, accent, glowA)
		})
	}
	return box.Children(func() {
		kit.RenderPixelProgressRing(c, key, 15, pct, accent, disableMotion)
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
			presTarget := kit.BoolToFloat(visibles[i])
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

type pillMarqueeOpts struct {
	key           string
	title         string
	body          string
	titleColor    ui.Color
	bodyColor     ui.Color
	maxTextW      float32
	disableMotion bool
}

func renderPillInlineTextOrMarquee(c *ui.Context, o pillMarqueeOpts) {
	key, title, body, titleColor, bodyColor, maxTextW, disableMotion :=
		o.key, o.title, o.body, o.titleColor, o.bodyColor, o.maxTextW, o.disableMotion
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
