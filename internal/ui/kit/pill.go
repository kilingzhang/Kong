package kit

import (
	"math"
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	PillMinHeight       = float32(40)
	PillCollapsedRadius = float32(20)
	PillExpandedRadius  = float32(13)
	PillPadStart        = float32(13)
	PillPadEnd          = float32(8)
	PillPadBlock        = float32(8)
	PillGap             = float32(8)
	PillIndicatorSize   = float32(18)
	PillControlHeight   = float32(24)
	PillCloseSize       = float32(24)
	PillCloseJoinMargin = float32(-4)

	pillEnterDuration  = 180 * time.Millisecond
	pillSwapDuration   = 240 * time.Millisecond
	pillAppearDuration = 180 * time.Millisecond

	// A line too long for its pill waits, passes by at so many points a second,
	// waits again and goes back.
	pillMarqueePause = 1200 * time.Millisecond
	pillMarqueeSpeed = float32(28)
)

var (
	PillFluidEase = ui.CubicBezier(0.2, 0.8, 0.2, 1)
	PillPressAnim = ui.Animation{Duration: 150 * time.Millisecond, Ease: PillFluidEase}

	// PillResizeSpring and PillDigitSpring match Lenso's PillMotion & PillNumber physical springs.
	PillResizeSpring = ui.Animation{Spring: ui.SpringOptions{Stiffness: 480, Damping: 40, Precision: 0.25}}
	PillDigitSpring  = ui.Animation{Spring: ui.SpringOptions{Stiffness: 900, Damping: 54, Precision: 0.01}}
)

// PillToneSpec describes semantic colors and glyph kind for a floating pill status.
type PillToneSpec struct {
	TitleColor     s.Color
	IndicatorColor s.Color
	ControlColor   s.Color
	Loading        bool
	Progress       bool
	AccentTint     bool
	GlyphKind      string
}

// MapBoolFloat returns yes when cond is true, otherwise no.
func MapBoolFloat(cond bool, yes, no float32) float32 {
	if cond {
		return yes
	}
	return no
}

func clamp01f(v float32) float32 { return max(0, min(1, v)) }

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

// pillFace is the color of a pill at rest, which glass lets through.
func pillFace(p Palette, glass, tinted bool) s.Color {
	face := p.SurfaceRaised.Mix(s.Hex("#ffffff"), 0.88)
	face.A = 255
	if glass {
		face = s.RGBA(255, 255, 255, 0.90)
	}
	if IsDark() {
		face = p.SurfaceRaised.Mix(s.Hex("#1a1a1a"), 0.28)
		face.A = 255
		if glass {
			face = p.SurfaceRaised.Mix(s.Hex("#181920"), 0.36).Alpha(0.92)
		}
	}
	if tinted {
		face = mixed(face, p.Accent, 0.09)
	}
	return face
}

// mixed is color with some of another in it, as transparent as it was.
func mixed(color, with s.Color, amount float32) s.Color {
	m := color.Mix(with, amount)
	m.A = color.A
	return m
}

// pillGlass reports whether a pill lets through what is under it.
func pillGlass() bool {
	return here().material && !ui.Current().Preferences().ReduceTransparency
}

// ApplyPillSurface gives el the look of a pill: raised, with a rim of light, and
// of glass where the user chose glass. tinted, when given, has it take some of
// the accent color while it holds.
func ApplyPillSurface(el ui.Element, p Palette, radius float32, tinted func() bool) ui.Element {
	return pillSurface(el, p, radius, tinted, ui.Element{}, false)
}

// ApplyPillSurfaceSolid is ApplyPillSurface for what stands over content that
// scrolls: nothing shows through it. btn, when given, is the button that el is
// the look of.
func ApplyPillSurfaceSolid(el ui.Element, p Palette, radius float32, btn ui.Element) ui.Element {
	return pillSurface(el, p, radius, nil, btn, true)
}

// ApplyPillButtonSurface gives btn the look of a pill, and has it shrink to
// pressed while it is pressed.
func ApplyPillButtonSurface(btn ui.Element, p Palette, radius, pressed float32) ui.Element {
	pillSurface(btn, p, radius, nil, btn, false)
	return PillPress(btn, pressed)
}

func pillSurface(el ui.Element, p Palette, radius float32, tinted func() bool, btn ui.Element, solid bool) ui.Element {
	glass := pillGlass()
	if glass && !solid && MobileGlassContextActive() && useShaderBackdropGlass() {
		ApplyMobileFloatingPillGlass(el, p, radius, btn)
		return el
	}
	el.Style(s.Radius(radius), s.BorderWidth(0.5), s.BorderColor(s.Transparent))
	if HighContrast() {
		el.Style(s.BorderWidth(1), s.BorderColor(p.BorderStrong))
	}
	hover, press := pointed(el, btn)
	look := func(tinted bool) s.Attr {
		rest, hovered, pressed := pillLooks(p, glass, tinted, solid)
		return s.Of(rest, hover(hovered), press(pressed))
	}
	el.Style(look(false))
	if tinted != nil {
		el.Style(s.When(tinted, look(true)))
	}
	return el
}

// pillShadow is the shadow of a pill at rest.
func pillShadow(dark bool) s.BoxShadow {
	if dark {
		return s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.36)}
	}
	return s.BoxShadow{Y: 6, Blur: 15, Color: s.RGBA(0, 0, 0, 0.045)}
}

// pillLooks are the looks of a pill at rest, under a mouse and while pressed.
func pillLooks(p Palette, glass, tinted, solid bool) (rest, hovered, pressed s.Attr) {
	white, black := s.Hex("#ffffff"), s.Hex("#000000")
	face := pillFace(p, glass, tinted)
	look := func(face s.Color, rim []ui.GradientStop, crest, foot, under s.BoxShadow) s.Attr {
		if solid {
			face.A = 255
		}
		attrs := s.Of(s.Background(face), s.Shadow(crest, foot, under))
		if !HighContrast() {
			attrs = s.Of(attrs, ui.BorderGradient(ui.LinearGradient{Angle: 180, Stops: rim}))
		}
		return attrs
	}
	drop := func(y, blur, spread, alpha float32) s.BoxShadow {
		return s.BoxShadow{Y: y, Blur: blur, Spread: spread, Color: s.RGBA(0, 0, 0, alpha)}
	}

	if IsDark() {
		rim := []ui.GradientStop{
			{Color: s.RGBA(255, 255, 255, 0.16), At: 0},
			{Color: s.RGBA(255, 255, 255, 0.06), At: 0.28},
			{Color: s.RGBA(255, 255, 255, 0.06), At: 0.72},
			{Color: s.RGBA(255, 255, 255, 0.12), At: 1},
		}
		lit := func(face s.Color, crest, foot float32, under s.BoxShadow) s.Attr {
			return look(face, rim,
				s.BoxShadow{Y: 1, Color: s.RGBA(255, 255, 255, crest), Inset: true},
				s.BoxShadow{Y: -0.75, Color: s.RGBA(255, 255, 255, foot), Inset: true}, under)
		}
		return lit(face, 0.20, 0.09, pillShadow(true)),
			lit(mixed(face, white, 0.065), 0.26, 0.11, drop(10, 26, 0, 0.44)),
			lit(mixed(face, black, 0.18), 0.20, 0.09, drop(4, 12, 0, 0.30))
	}

	lit := func(face s.Color, ends, middle float32, under s.BoxShadow) s.Attr {
		return look(face, []ui.GradientStop{
			{Color: s.RGBA(0, 0, 0, ends), At: 0},
			{Color: s.RGBA(0, 0, 0, middle), At: 0.5},
			{Color: s.RGBA(0, 0, 0, ends), At: 1},
		}, s.BoxShadow{Y: 1.2, Color: white, Inset: true},
			s.BoxShadow{Y: 3, Blur: 4, Color: s.RGBA(255, 255, 255, 0.68), Inset: true}, under)
	}
	bright := white
	if glass {
		bright = s.RGBA(255, 255, 255, 0.97)
	}
	if tinted {
		bright = mixed(bright, p.Accent, 0.06)
	}
	return lit(face, 0.085, 0.125, pillShadow(false)),
		lit(bright, 0.11, 0.16, drop(8, 18, -1, 0.075)),
		lit(mixed(face, p.Text, 0.055), 0.085, 0.125, drop(3, 9, 0, 0.04))
}

// PillPress has btn shrink to pressed while a mouse presses it. Under a finger
// it keeps its size (ApplyInteractivePressScaleTarget).
func PillPress(btn ui.Element, pressed float32) ui.Element {
	if MotionContextDisabled() || UsesTouchControls() {
		return btn
	}
	scale := ui.NewAnimated(1, PillPressAnim)
	btn.OnPress(func(on bool) {
		if on {
			scale.Animate(pressed, PillPressAnim)
		} else {
			scale.Animate(1, PillPressAnim)
		}
	})
	return btn.Style(ui.LivePose(ui.AnimatedPose{Scale: scale}))
}

// StylePillControl gives btn, a button inside a pill, a fill of tone.
func StylePillControl(btn ui.Element, tone s.Color) ui.Element {
	btn.Style(s.Background(tone.Alpha(0.12)), Hovered(s.Background(tone.Alpha(0.18))), s.Pressed(s.Background(tone.Alpha(0.24))),
		s.Disabled(s.Background(tone.Alpha(0.12)), s.Opacity(0.2)))
	return PillPress(btn, 0.94)
}

// pillAppears has btn grow softly into a pill that stands already.
func pillAppears(btn ui.Element) {
	if MotionContextDisabled() {
		return
	}
	from := s.Of(s.Opacity(0), s.Scale(0.86))
	if !UsesTouchControls() {
		from = s.Of(from, s.Blur(2))
	}
	btn.Style(ComesAndGoes(ui.Animation{Duration: pillAppearDuration, Ease: PillFluidEase}, 0), s.Enter(from))
}

// pillAction is the button of a notice.
func pillAction(label string, tone s.Color, onClick func()) ui.Element {
	btn := ui.ButtonBase().Key("notif-action").Label(label).
		Style(s.Height(PillControlHeight), s.Padding(0, 10), s.Radius(PillControlHeight/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
	StylePillControl(btn, tone)
	pillAppears(btn)
	return btn.OnClick(onClick).Children(func() {
		ui.Text(label).Style(s.FontSize(FontBody), s.FontWeight(s.Weight(WeightMedium)), s.TextColor(tone), s.SingleLine(true))
	})
}

// pillClose is the round button that puts a notice away.
func pillClose(label string, tone s.Color, onClick func()) ui.Element {
	btn := ui.ButtonBase().Key("notif-dismiss").Label(label).Tooltip(label).
		Style(s.Width(PillCloseSize), s.Height(PillCloseSize), s.Radius(PillCloseSize/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
	StylePillControl(btn, tone)
	pillAppears(btn)
	return btn.OnClick(onClick).Children(func() { CloseIcon.StandardView(tone) })
}

// RenderPillSwap shows what render makes of what shows tells. As that changes,
// the old goes up and out of focus while the new comes from below.
func RenderPillSwap[T comparable](shows func() T, render func(T)) ui.Element {
	wrap := ui.Box().Style(s.MinWidth(0))
	aside := func(y float32) s.Attr {
		if UsesTouchControls() {
			return s.Of(s.Opacity(0), s.Y(y))
		}
		return s.Of(s.Opacity(0), s.Y(y), s.Blur(2.5))
	}
	moves := s.Of()
	if !MotionContextDisabled() {
		moves = s.Of(ComesAndGoes(ui.Animation{Duration: pillSwapDuration, Ease: PillFluidEase}, 0), s.Enter(aside(5)), s.Exit(aside(-5)))
	}
	return wrap.Children(func() {
		ui.DynamicOn(shows, func(v T) {
			ui.Box().Style(s.MinWidth(0), moves).Children(func() { render(v) })
		})
	})
}

// glowBehind has box, which holds a sign of a pill, glow softly in color.
func glowBehind(box ui.Element, color s.Color) ui.Element {
	if color.A == 0 {
		return box
	}
	strength := MapBoolFloat(IsDark(), 0.24, 0.14)
	return box.Draw(func(pt *ui.Painter, r ui.Rect) {
		DrawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.62, color, strength)
	})
}

func pillSign() ui.Element {
	return ui.Box().Style(s.Width(PillIndicatorSize), s.Height(PillIndicatorSize), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
}

// RenderPillStatusGlyph draws the sign of a status, which turns into another as
// tone does.
func RenderPillStatusGlyph(tone func() PillToneSpec, p Palette) ui.Element {
	type sign struct {
		kind  string
		color s.Color
	}
	dark, still := IsDark(), MotionContextDisabled()
	return RenderPillSwap(func() sign {
		t := tone()
		return sign{t.GlyphKind, t.IndicatorColor}
	}, func(g sign) {
		glowBehind(pillSign(), g.color).Children(func() { RenderPixelStatusGlyph(g.kind, 15, g.color, dark, p, still) })
	})
}

// pillProgressRing is how much of a notice's work is done, in percent.
func pillProgressRing(percent func() float32, accent s.Color) {
	glowBehind(pillSign(), accent).Children(func() { RenderPixelProgressRing("progress-ring", 15, percent, accent, MotionContextDisabled()) })
}

// pillPercent is a percentage whose digits roll as it changes.
func pillPercent(value func() int, color s.Color) {
	digits := s.Of(s.FontSize(FontBody), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(color), s.FontFeatures("tnum"), s.SingleLine(true))
	ui.Row().Key("progress-num").Style(s.Align(s.Center), s.NoShrink(true)).Children(func() {
		contentMotion(ui.Text(func() string { return strconv.Itoa(max(0, min(100, value()))) }).Style(digits),
			ui.ContentTransition{Numeric: true}, func(MotionMode) ui.Animation { return PillDigitSpring })
		ui.Text("%").Style(digits)
	})
}

// pillLine is the one line a notice says: its title, and its body as far as it
// fits. A line that is too long passes by.
type pillLine struct {
	title, body string
	room        float32
}

func pillText(text string, weight int) *ui.TextLayout {
	return ui.ShapeText(text, s.Of(s.FontSize(FontBody), s.FontWeight(s.Weight(weight))), 0)
}

func (l pillLine) render(titleColor, bodyColor s.Color) {
	var titleW, w float32
	if l.title != "" {
		titleW = pillText(l.title, WeightStrong).Width
		w = titleW
	}
	if l.body != "" {
		if l.title != "" {
			w += 6
		}
		w += pillText(l.body, WeightMedium).Width
	}
	title := func() ui.Element {
		return ui.Text(l.title).Style(s.FontSize(FontBody), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(titleColor), s.SingleLine(true))
	}
	body := func() ui.Element {
		return ui.Text(l.body).Style(s.FontSize(FontBody), s.FontWeight(s.Weight(WeightMedium)), s.TextColor(bodyColor), s.SingleLine(true))
	}
	over := w - l.room
	if over <= 2 || MotionContextDisabled() || l.room <= 0 {
		// A title wider than the pill ends in an ellipsis, and the body, which
		// opening the notice shows, gives up its room.
		cut := s.Of(s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
		titleOver := l.room > 0 && titleW > l.room
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(20), s.Overflow(s.Clip), s.Gap(6), s.Align(s.Center)).Children(func() {
			switch {
			case l.title == "":
			case l.body == "" || titleOver:
				title().Style(cut)
			default:
				title().Style(s.NoShrink(true))
			}
			if l.body != "" && !titleOver {
				body().Style(cut)
			}
		})
		return
	}

	travel := max(600*time.Millisecond, time.Duration(float64(over/pillMarqueeSpeed)*float64(time.Second)))
	at := ui.NewAnimated(0, ui.Animation{})
	at.Play([]ui.Keyframe{
		{},
		{At: pillMarqueePause},
		{At: pillMarqueePause + travel, Value: -over},
		{At: 2*pillMarqueePause + travel, Value: -over},
		{At: 2*pillMarqueePause + 2*travel},
	}, ui.KeyframeOptions{Repeat: ui.RepeatForever})
	ui.Box().Key("marquee").Style(s.Width(l.room), s.Height(20), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(float32(math.Ceil(float64(w)))+8), s.Height(20), s.Gap(6), s.Align(s.Center),
			ui.LivePose(ui.AnimatedPose{X: at})).Children(func() {
			if l.title != "" {
				title().Style(s.NoShrink(true))
			}
			if l.body != "" {
				body().Style(s.NoShrink(true))
			}
		})
	})
}
