package kit

import (
	"math"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	PillMinHeight         = float32(40)
	PillCollapsedRadius   = float32(20)
	PillExpandedRadius    = float32(13)
	PillPadStart          = float32(13)
	PillPadEnd            = float32(8)
	PillPadBlock          = float32(8)
	PillGap               = float32(8)
	PillIndicatorSize     = float32(18)
	PillControlHeight     = float32(24)
	PillCloseSize         = float32(24)
	PillCloseJoinMargin   = float32(-4)
	PillEnterDuration     = 180 * time.Millisecond
	PillSwapDuration      = 240 * time.Millisecond
	PillAppearDuration    = 180 * time.Millisecond
	pillMarqueePauseMs    = 1200.0
	pillMarqueeSpeedPtSec = 28.0
)

var (
	// PillResizeSpring and PillDigitSpring match Lenso's PillMotion & PillNumber physical springs.
	PillResizeSpring = ui.Animation{Spring: ui.SpringOptions{Stiffness: 480, Damping: 40, Precision: 0.25}}
	PillDigitSpring  = ui.Animation{Spring: ui.SpringOptions{Stiffness: 900, Damping: 54, Precision: 0.01}}
)

// PillToneSpec describes semantic colors and glyph kind for a floating pill status.
type PillToneSpec struct {
	TitleColor     ui.Color
	IndicatorColor ui.Color
	ControlColor   ui.Color
	Loading        bool
	Progress       bool
	AccentTint     bool
	GlyphKind      string
}

// PillSurfaceOpts configures optical-rim pill surface styling.
type PillSurfaceOpts struct {
	Palette       Palette
	Radius        float32
	GlassMaterial bool
	Tinted        bool
	Hovered       bool
	Pressed       bool
	Opaque        bool
}

// PillButtonOpts configures interactive pill button optics and press-scale spring motion.
type PillButtonOpts struct {
	Palette          Palette
	Radius           float32
	Tinted           bool
	GlassMaterial    bool
	DisableMotion    bool
	PressScaleTarget float32
}

// PillCloseControlOpts configures the circular close button inside a floating pill.
type PillCloseControlOpts struct {
	Key           string
	Label         string
	Tone          ui.Color
	HasPrevAction bool
	DisableMotion bool
	DynamicAppear bool
	OnClick       func()
}

// PillMarqueeOpts configures inline title/body rendering with optional marquee scroll.
type PillMarqueeOpts struct {
	Key           string
	Title         string
	Body          string
	TitleColor    ui.Color
	BodyColor     ui.Color
	MaxTextW      float32
	DisableMotion bool
}

// MapBoolFloat returns yes when cond is true, otherwise no.
func MapBoolFloat(cond bool, yes, no float32) float32 {
	if cond {
		return yes
	}
	return no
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

// ResolvePillTone maps a notification/status key to its pill color and indicator tokens.
func ResolvePillTone(status string, p Palette) PillToneSpec {
	switch status {
	case "working", "loading":
		return PillToneSpec{
			TitleColor:     p.Text,
			IndicatorColor: p.Muted,
			ControlColor:   p.Text,
			Loading:        true,
			GlyphKind:      "loading",
		}
	case "progress", "downloading":
		return PillToneSpec{
			TitleColor:     p.Text,
			IndicatorColor: p.Accent,
			ControlColor:   p.AccentOnContainer,
			Progress:       true,
			AccentTint:     true,
			GlyphKind:      "progress",
		}
	case "available":
		return PillToneSpec{
			TitleColor:     p.Text,
			IndicatorColor: p.Accent,
			ControlColor:   p.Text,
			GlyphKind:      "available",
		}
	case "accent":
		return PillToneSpec{
			TitleColor:     p.AccentOnContainer,
			IndicatorColor: p.Accent,
			ControlColor:   p.AccentOnContainer,
			AccentTint:     true,
			GlyphKind:      "available",
		}
	case "done", "success":
		return PillToneSpec{
			TitleColor:     p.SuccessOnContainer,
			IndicatorColor: p.SuccessOnContainer,
			ControlColor:   p.SuccessOnContainer,
			GlyphKind:      "success",
		}
	case "blocked", "warning":
		return PillToneSpec{
			TitleColor:     p.WarningOnContainer,
			IndicatorColor: p.WarningOnContainer,
			ControlColor:   p.WarningOnContainer,
			GlyphKind:      "warning",
		}
	case "error", "danger":
		return PillToneSpec{
			TitleColor:     p.DangerOnContainer,
			IndicatorColor: p.DangerOnContainer,
			ControlColor:   p.DangerOnContainer,
			GlyphKind:      "danger",
		}
	default:
		return PillToneSpec{
			TitleColor:     p.Text,
			IndicatorColor: p.Text,
			ControlColor:   p.Text,
			GlyphKind:      "info",
		}
	}
}

func pillSurfaceBaseFace(t *ui.Theme, p Palette, glass, tinted bool) ui.Color {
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

// ApplyPillSurface applies Kong's compact classic glass/elevated pill optics.
func ApplyPillSurface(el ui.Element, c *ui.Context, p Palette, radius float32, tinted, glassMaterial bool) ui.Element {
	return ApplyPillSurfaceCore(el, c, PillSurfaceOpts{
		Palette: p, Radius: radius, Tinted: tinted, GlassMaterial: glassMaterial,
	})
}

// ApplyPillSurfaceSolid paints an opaque optical-rim pill face for chips above scrolling content.
func ApplyPillSurfaceSolid(el ui.Element, c *ui.Context, p Palette, radius float32, hovered, pressed, glassMaterial bool) ui.Element {
	return ApplyPillSurfaceCore(el, c, PillSurfaceOpts{
		Palette: p, Radius: radius, Hovered: hovered, Pressed: pressed, GlassMaterial: glassMaterial, Opaque: true,
	})
}

// ApplyPillSurfaceCore applies full pill optical surface options (translucent/opaque, hover, press, tint).
func ApplyPillSurfaceCore(el ui.Element, c *ui.Context, o PillSurfaceOpts) ui.Element {
	p, radius, tinted, hovered, pressed, opaque := o.Palette, o.Radius, o.Tinted, o.Hovered, o.Pressed, o.Opaque
	t := c.Theme()
	prefs := c.Preferences()
	useGlass := o.GlassMaterial && !prefs.ReduceTransparency

	el.Radius(radius)

	if useGlass && !opaque && MobileGlassContextActive(c) && useShaderBackdropGlass(c, PlatformDesktop) {
		ApplyMobileFloatingPillGlass(c, el, MobileFloatingPillOpts{
			Palette:       p,
			Radius:        radius,
			Interactive:   false,
			Hovered:       hovered,
			Pressed:       pressed,
			Desktop:       PlatformDesktop,
			GlassMaterial: o.GlassMaterial,
		})
		return el
	}

	face := pillSurfaceBaseFace(t, p, useGlass, tinted)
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
			if useGlass {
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

// ApplyPillButtonSurface applies interactive optical-rim pill optics with hover/press and press-scale motion.
func ApplyPillButtonSurface(btn ui.Element, c *ui.Context, o PillButtonOpts) ui.Element {
	ApplyPillSurfaceCore(btn, c, PillSurfaceOpts{
		Palette:       o.Palette,
		Radius:        o.Radius,
		GlassMaterial: o.GlassMaterial,
		Tinted:        o.Tinted,
		Hovered:       btn.Hovered(),
		Pressed:       btn.Pressed(),
	})

	target := float32(1)
	if btn.Pressed() && o.PressScaleTarget > 0 && o.PressScaleTarget < 1 {
		target = o.PressScaleTarget
	}
	scale := float32(1)
	if o.DisableMotion {
		scale = btn.Jump("pill-press", target)
	} else {
		scale = btn.AnimateTo("pill-press", target, PillPressAnim)
	}
	if scale != 1 && !UsesTouchControls(c) {
		btn.Scale(scale, scale)
	}
	return btn
}

// RenderPillActionControl renders a capsule action button inside a pill surface.
func RenderPillActionControl(c *ui.Context, key, label string, tone ui.Color, disableMotion, dynamicAppear bool, onClick func()) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).
		Height(PillControlHeight).Padding(0, 10).Radius(PillControlHeight / 2).
		Center().Shrink(0).Label(label)
	StylePillControl(c, btn, tone, false, disableMotion, dynamicAppear)
	btn.Children(func() {
		ui.Text(c, label).FontSize(FontBody).FontWeight(WeightMedium).TextColor(tone).SingleLine()
	})
	if onClick != nil {
		btn.OnClick(onClick)
	}
	return btn
}

// RenderPillCloseControl renders the circular close icon button inside a floating pill.
func RenderPillCloseControl(c *ui.Context, o PillCloseControlOpts) ui.Element {
	btn := ui.ButtonBase(c.Key(o.Key)).
		Size(PillCloseSize, PillCloseSize).Radius(PillCloseSize / 2).
		Center().Shrink(0).Label(o.Label).Tooltip(o.Label)
	if o.HasPrevAction {
		btn.Margin(0, 0, 0, PillCloseJoinMargin)
	}
	StylePillControl(c, btn, o.Tone, false, o.DisableMotion, o.DynamicAppear)
	btn.Children(func() {
		CloseIcon.StandardView(c, o.Tone)
	})
	if o.OnClick != nil {
		btn.OnClick(o.OnClick)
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

// RenderPillSwap cross-transitions content with vertical translate (+/-5pt),
// blur (0 <-> 2.5), and opacity over 240ms when identity changes.
func RenderPillSwap(c *ui.Context, key, identity string, disableMotion bool, renderFn func(*ui.Context)) ui.Element {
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

	raw := c.Now().Sub(st.changedAt).Seconds() / PillSwapDuration.Seconds()
	if raw >= 1 {
		st.prevRender = nil
		wrap.Children(func() { renderFn(c) })
		return wrap
	}

	u := PillFluidEase(clamp01f(float32(raw)))
	c.AnimationFrame()
	prevFn := st.prevRender
	noBlur := UsesTouchControls(c)
	wrap.Children(func() {
		oldEl := ui.Box(c).Absolute().Left(0).Top(0).IgnoreInput(true).AccessHidden(true).
			Opacity(1-u).Translate(0, -5*u)
		if !noBlur {
			oldEl.Blur(2.5 * u)
		}
		oldEl.Children(func() { prevFn(c) })
		newEl := ui.Box(c).MinWidth(0).
			Opacity(u).Translate(0, 5*(1-u))
		if !noBlur {
			newEl.Blur(2.5 * (1 - u))
		}
		newEl.Children(func() { renderFn(c) })
	})
	return wrap
}

// RenderPillStatusGlyph draws the pill indicator icon/spinner with HD-2D glow and cross-swap transitions.
func RenderPillStatusGlyph(c *ui.Context, key, kind string, color ui.Color, dark bool, p Palette, disableMotion bool) ui.Element {
	renderInner := func(k string, col ui.Color, animOff bool) func(*ui.Context) {
		return func(ctx *ui.Context) {
			box := ui.Box(ctx).Size(PillIndicatorSize, PillIndicatorSize).Center().Shrink(0)
			if col.A > 0 {
				glowA := MapBoolFloat(dark, 0.24, 0.14)
				box.Draw(func(pt *ui.Painter, r ui.Rect) {
					DrawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.62, col, glowA)
				})
			}
			box.Children(func() {
				RenderPixelStatusGlyph(ctx, k, 15, col, dark, p, animOff)
			})
		}
	}
	return RenderPillSwap(c, key, kind, disableMotion, renderInner(kind, color, disableMotion))
}

// RenderPillProgressRing draws a circular progress indicator inside a pill header.
func RenderPillProgressRing(c *ui.Context, key string, pct float32, accent ui.Color, dark, disableMotion bool) ui.Element {
	box := ui.Box(c).Size(PillIndicatorSize, PillIndicatorSize).Center().Shrink(0)
	if accent.A > 0 {
		glowA := MapBoolFloat(dark, 0.24, 0.14)
		box.Draw(func(pt *ui.Painter, r ui.Rect) {
			DrawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.62, accent, glowA)
		})
	}
	return box.Children(func() {
		RenderPixelProgressRing(c, key, 15, pct, accent, disableMotion)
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

// RenderPillRollingNumber draws an animated rolling percentage readout inside a progress pill.
func RenderPillRollingNumber(c *ui.Context, key string, value int, color ui.Color, disableMotion bool) ui.Element {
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

	digitW, _ := c.MeasureText(0, ui.Span{Text: "8", Size: FontBody, Weight: WeightStrong})
	if digitW < 7.5 {
		digitW = 8.2
	}

	row.Children(func() {
		for i := 0; i < 3; i++ {
			col := &st.cols[i]
			colEl := ui.Box(c.Key("d-" + strconv.Itoa(i))).Height(20).Clip().Shrink(0)
			presTarget := BoolToFloat(visibles[i])
			var pres, pos float32
			if disableMotion {
				pres = colEl.Jump("pres", presTarget)
				pos = colEl.Jump("step", col.targetStep)
			} else {
				pres = colEl.AnimateTo("pres", presTarget, PillDigitSpring)
				pos = colEl.AnimateTo("step", col.targetStep, PillDigitSpring)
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
			noBlur := UsesTouchControls(c)
			colEl.Children(func() {
				if !settling {
					ui.Box(c).Fill().Center().Children(func() {
						ui.Text(c, strconv.Itoa(col.digit)).FontSize(FontBody).FontWeight(WeightStrong).
							TextColor(color).FontFeatures("tnum").SingleLine()
					})
					return
				}
				prevOp := clamp01f(1 - float32(math.Abs(float64(prevDist))))
				if prevOp > 0.01 {
					oldBox := ui.Box(c).Absolute().Left(0).Right(0).Top(0).Height(20).Center().
						Translate(0, prevDist*18).Opacity(prevOp)
					if !noBlur {
						oldBox.Blur(min(float32(2), float32(math.Abs(float64(prevDist)))*1.5))
					}
					oldBox.Children(func() {
						ui.Text(c, strconv.Itoa(col.prevDigit)).FontSize(FontBody).FontWeight(WeightStrong).
							TextColor(color).FontFeatures("tnum").SingleLine()
					})
				}
				curOp := clamp01f(1 - float32(math.Abs(float64(curDist))))
				curBox := ui.Box(c).Absolute().Left(0).Right(0).Top(0).Height(20).Center().
					Translate(0, curDist*18).Opacity(curOp)
				if !noBlur {
					curBox.Blur(min(float32(2), float32(math.Abs(float64(curDist)))*1.5))
				}
				curBox.Children(func() {
					ui.Text(c, strconv.Itoa(col.digit)).FontSize(FontBody).FontWeight(WeightStrong).
						TextColor(color).FontFeatures("tnum").SingleLine()
				})
			})
		}
		ui.Text(c, "%").FontSize(FontBody).FontWeight(WeightStrong).TextColor(color).FontFeatures("tnum").SingleLine()
	})
	return row
}

type pillMarqueeState struct {
	textKey string
	started time.Time
}

// RenderPillInlineTextOrMarquee renders pill title and body inline, oscillating smoothly when overflowing.
func RenderPillInlineTextOrMarquee(c *ui.Context, o PillMarqueeOpts) {
	renderInline := func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if o.Title != "" {
				ui.Text(c, o.Title).FontSize(FontBody).FontWeight(WeightStrong).TextColor(o.TitleColor).SingleLine().Shrink(0)
			}
			if o.Body != "" {
				ui.Text(c, o.Body).FontSize(FontBody).FontWeight(WeightMedium).TextColor(o.BodyColor).SingleLine().Shrink(0)
			}
		})
	}

	if o.Title == "" && o.Body == "" {
		return
	}

	var totalW, titleW float32
	if o.Title != "" {
		titleW, _ = c.MeasureText(0, ui.Span{Text: o.Title, Size: FontBody, Weight: WeightStrong})
		totalW += titleW
	}
	if o.Body != "" {
		w, _ := c.MeasureText(0, ui.Span{Text: o.Body, Size: FontBody, Weight: WeightMedium})
		if o.Title != "" {
			totalW += 6
		}
		totalW += w
	}

	overflow := totalW - o.MaxTextW
	if overflow <= 2 || o.DisableMotion || o.MaxTextW <= 0 {
		// Without the marquee a title wider than the pill ellipsizes and the
		// body (still reachable by expanding the toast) gives up its room;
		// otherwise the title stays whole and the body takes the ellipsis.
		titleOverflows := o.MaxTextW > 0 && titleW > o.MaxTextW
		ui.Row(c).FillWidth().MinWidth(0).Height(20).Clip().Gap(6).AlignItems(ui.Center).Children(func() {
			if o.Title != "" {
				t := ui.Text(c, o.Title).FontSize(FontBody).FontWeight(WeightStrong).TextColor(o.TitleColor).SingleLine().Ellipsis("…")
				if o.Body == "" || titleOverflows {
					t.Shrink(1).MinWidth(0)
				} else {
					t.Shrink(0)
				}
			}
			if o.Body != "" && !titleOverflows {
				ui.Text(c, o.Body).FontSize(FontBody).FontWeight(WeightMedium).TextColor(o.BodyColor).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			}
		})
		return
	}

	sig := o.Title + "\x00" + o.Body
	marquee := ui.Box(c.Key(o.Key + "\x00" + sig)).Width(o.MaxTextW).Height(20).Clip().AlignItems(ui.Center)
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
	switch {
	case phase < pillMarqueePauseMs:
		c.After(time.Duration(max(16.0, pillMarqueePauseMs-phase)) * time.Millisecond)
	case phase >= pillMarqueePauseMs+travelMs && phase < 2.0*pillMarqueePauseMs+travelMs:
		c.After(time.Duration(max(16.0, 2.0*pillMarqueePauseMs+travelMs-phase)) * time.Millisecond)
	default:
		if UsesTouchControls(c) {
			c.After(33 * time.Millisecond)
		} else {
			c.AnimationFrame()
		}
	}

	trackW := float32(math.Ceil(float64(totalW))) + 8
	marquee.Children(func() {
		ui.Box(c).Absolute().Left(offsetX).Top(0).Width(trackW).Height(20).Justify(ui.Center).Children(renderInline)
	})
}
