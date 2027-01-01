package kit

import (
	"github.com/egoist/mygo/plugins/glass"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// pointed are the states of el, which is the look of btn or btn itself: what it
// shows while a mouse is over btn, and while btn is pressed. Without a btn it
// shows neither.
func pointed(el, btn ui.Element) (hover, press func(...s.Attr) s.Attr) {
	none := func(...s.Attr) s.Attr { return s.Of() }
	switch {
	case !btn.Valid():
		return none, none
	case el == btn:
		return Hovered, s.Pressed
	}
	btn.Group()
	if HasTouchPointer() {
		return none, s.GroupPressed
	}
	return s.GroupHover, s.GroupPressed
}

// pressed follows whether btn is pressed, for what is no style.
func pressed(btn ui.Element) func() bool {
	if !btn.Valid() {
		return func() bool { return false }
	}
	on := ui.NewSignal(false)
	btn.OnPress(on.Set)
	return on.Get
}

// useShaderBackdropGlass reports whether glass is the renderer's own, which
// bends and blurs what is under it, and no translucent color.
func useShaderBackdropGlass() bool {
	return !PlatformDesktop || here().phoneControls || ui.Untrack(ui.Current().Vibrancy().Get)
}

// ApplyMobileOverlayPaneGlass applies Liquid Frosted Glass to mobile/iPad
// slide-over drawers, scrolled top bars, and overlays when Glass mode is active.
func ApplyMobileOverlayPaneGlass(panel ui.Element, surface s.Color) bool {
	solid := surface
	solid.A = 255
	if !MobileGlassContextActive() {
		panel.Style(s.Background(solid))
		return false
	}
	t := Theme()
	tintAlpha := float32(0.32)
	if t.Dark {
		tintAlpha = 0.28
	}
	if !useShaderBackdropGlass() {
		panel.Style(s.Background(solid.Alpha(0.84)))
		return true
	}
	panel.Material(glass.Glass{
		Style:   glass.Regular,
		Tint:    solid.Alpha(tintAlpha),
		Clarity: 0.16,
	})
	return true
}

// ApplyMobileTopBarFrostedGlass renders an iOS 26 progressive frosted glass veil
// behind a floating top navigation bar so scrolled cards blur smoothly beneath it.
func ApplyMobileTopBarFrostedGlass(bar ui.Element, surface s.Color) bool {
	solid := surface
	solid.A = 255
	if !MobileGlassContextActive() {
		bar.Style(s.Background(solid))
		return false
	}
	if !useShaderBackdropGlass() {
		bar.Style(s.Background(solid.Alpha(0.86)))
		return true
	}
	t := Theme()
	mask := ui.LinearGradient{
		From:  s.RGB(0, 0, 0),
		To:    s.RGBA(0, 0, 0, 0.35),
		Angle: 180,
	}
	washTop := solid.Alpha(0.56)
	washBot := solid.Alpha(0.18)
	if t.Dark {
		washTop = solid.Alpha(0.62)
		washBot = solid.Alpha(0.22)
	}
	bar.Material(glass.Blur{Radius: 16, Mask: &mask}).
		Style(ui.GradientFill(ui.LinearGradient{
			Angle: 180,
			Stops: []ui.GradientStop{
				{Color: washTop, At: 0},
				{Color: washBot, At: 1},
			},
		}))
	return true
}

// ControlGlassShadow is the shadow of ApplyMobileControlGlass.
func ControlGlassShadow() s.BoxShadow {
	return s.BoxShadow{Y: 3, Blur: 12, Color: s.RGBA(0, 0, 0, MapBoolFloat(IsDark(), 0.22, 0.055))}
}

// ApplyMobileControlGlass gives el, the look of a small control over what
// scrolls, as a round button or a search field, clear glass with an edge of
// light. btn, when given, is the button that it is the look of: the glass
// gives under its press. It reports whether bars and sheets are of glass; el
// gets nothing where they are not.
func ApplyMobileControlGlass(el ui.Element, p Palette, radius float32, btn ui.Element) bool {
	if !MobileGlassContextActive() {
		return false
	}
	tint, deep := s.Hex("#ffffff"), s.Hex("#ffffff").Mix(p.Text, 0.08)
	alpha, deepAlpha, solid := float32(0.16), float32(0.24), float32(0.76)
	border := s.RGBA(255, 255, 255, 0.52)
	if IsDark() {
		if tint = p.SurfaceRaised; tint.A == 0 {
			tint = s.Hex("#1a1e2e")
		}
		deep = tint.Mix(s.Hex("#ffffff"), 0.14)
		alpha, deepAlpha, solid = 0.12, 0.22, 0.62
		border = s.RGBA(255, 255, 255, 0.10)
	}
	el.Style(s.Radius(radius), s.BorderWidth(0.5), s.BorderColor(border), s.Shadow(ControlGlassShadow()))
	if !useShaderBackdropGlass() {
		_, press := pointed(el, btn)
		el.Style(s.Background(tint.Alpha(solid)), press(s.Background(deep.Alpha(solid))))
		return true
	}
	held := pressed(btn)
	el.MaterialFunc(func() ui.Material {
		g := glass.Glass{Style: glass.Regular, Tint: tint.Alpha(alpha), Interactive: btn.Valid(), Clarity: 0.02}
		if held() {
			g.Tint = deep.Alpha(deepAlpha)
		}
		return g
	})
	return true
}

// ApplyMobileTintedOrbGlass gives el, the look of the button btn, glass in the
// accent color, as the round button that starts a chat has. It reports whether
// bars and sheets are of glass; el gets nothing where they are not.
func ApplyMobileTintedOrbGlass(el, btn ui.Element, accent s.Color, radius float32) bool {
	if !MobileGlassContextActive() {
		return false
	}
	alpha := float32(0.84)
	if IsDark() {
		alpha = 0.72
	}
	deep := accent.Mix(s.Hex("#000000"), 0.12)
	el.Style(s.Radius(radius), s.BorderWidth(0.75), s.BorderColor(accent.Mix(s.Hex("#ffffff"), 0.45).Alpha(0.72)), s.Shadow(s.BoxShadow{Y: 8, Blur: 22, Color: accent.Alpha(0.36)}))
	if !useShaderBackdropGlass() {
		_, press := pointed(el, btn)
		el.Style(s.Background(accent.Alpha(0.92)), press(s.Background(deep.Alpha(0.92))))
		return true
	}
	held := pressed(btn)
	el.MaterialFunc(func() ui.Material {
		g := glass.Glass{Style: glass.Regular, Tint: accent.Alpha(alpha), Interactive: true}
		if held() {
			g.Tint = deep.Alpha(min(0.92, alpha+0.08))
		}
		return g
	})
	return true
}

// FloatingPillShadow is the shadow of ApplyMobileFloatingPillGlass.
func FloatingPillShadow() s.BoxShadow {
	dark := IsDark()
	switch {
	case !MobileGlassContextActive():
		return pillShadow(dark)
	case useShaderBackdropGlass():
		return s.BoxShadow{Y: 10, Blur: 28, Color: s.RGBA(0, 0, 0, MapBoolFloat(dark, 0.38, 0.11))}
	}
	return s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, MapBoolFloat(dark, 0.34, 0.11))}
}

// ApplyMobileFloatingPillGlass gives el, a pill that floats over a phone's page,
// glass clear enough to see what passes under it, or the solid look of
// ApplyPillSurfaceSolid where bars and sheets are not of glass. btn, when given,
// is the button that it is the look of. It reports whether it is of glass.
func ApplyMobileFloatingPillGlass(el ui.Element, p Palette, radius float32, btn ui.Element) bool {
	if !MobileGlassContextActive() {
		ApplyPillSurfaceSolid(el, p, radius, btn)
		return false
	}
	dark := IsDark()
	tint := s.Hex("#ffffff")
	if dark {
		if tint = p.SurfaceRaised; tint.A == 0 {
			tint = p.Canvas
		}
	}
	tint.A = 255
	if !useShaderBackdropGlass() {
		alpha, border := float32(0.78), s.RGBA(255, 255, 255, 0.78)
		top := tint.Mix(s.Hex("#ffffff"), 0.16)
		if dark {
			alpha, border = 0.68, s.RGBA(255, 255, 255, 0.12)
			top = tint.Mix(s.Hex("#ffffff"), 0.06)
		}
		fill := func(top, foot s.Color) s.Attr {
			return ui.GradientFill(ui.LinearGradient{Angle: 180, From: top.Alpha(alpha), To: foot.Alpha(alpha)})
		}
		_, press := pointed(el, btn)
		el.Style(s.Radius(radius), s.BorderWidth(0.5), s.BorderColor(border), s.Shadow(FloatingPillShadow()),
			fill(top, tint), press(fill(top.Mix(p.Text, 0.08), tint.Mix(p.Text, 0.08))))
		return true
	}
	// The tint stays light, so that the bend at the rim and the light on it stay
	// crisp over what scrolls.
	alpha, border := float32(0.14), s.RGBA(255, 255, 255, 0.76)
	if dark {
		alpha, border = 0.10, s.RGBA(255, 255, 255, 0.13)
	}
	held := pressed(btn)
	el.Style(s.Radius(radius), s.BorderWidth(0.5), s.BorderColor(border), s.Shadow(FloatingPillShadow())).
		MaterialFunc(func() ui.Material {
			g := glass.Glass{Style: glass.Regular, Tint: tint.Alpha(alpha), Interactive: btn.Valid()}
			if held() {
				g.Tint = tint.Mix(p.Text, 0.10).Alpha(alpha + 0.08)
			}
			return g
		})
	return true
}

// RenderPhoneLiquidBackdrop paints a quiet wash of color behind a phone's page
// where its bars are of glass, for them to have something to bend.
func RenderPhoneLiquidBackdrop(dark bool, p Palette) {
	if !MobileGlassContextActive() {
		return
	}
	base := PhonePageCanvas(dark, p)
	primary, secondary, tertiary := PixelAccents(dark, p)
	top, mid, foot := base.Mix(secondary, 0.065), base.Mix(tertiary, 0.045), base.Mix(primary, 0.06)
	if dark {
		top, mid, foot = base.Mix(secondary, 0.12), base.Mix(tertiary, 0.07), base.Mix(primary, 0.10)
	}
	top.A, mid.A, foot.A = 255, 255, 255
	ui.Box().Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(0), ui.GradientFill(ui.LinearGradient{
		Angle: 155,
		Stops: []ui.GradientStop{{Color: top, At: 0}, {Color: mid, At: 0.52}, {Color: foot, At: 1}},
	})).PassThrough(true).AccessHidden(true)
}

// RenderMobileTopScrollEdge lets what scrolls dissolve under the top edge of its
// place, where bars are of glass. It is height tall.
func RenderMobileTopScrollEdge(bg s.Color, height float32) {
	if !MobileGlassContextActive() || height <= 0 {
		return
	}
	bg.A = 255
	edge := s.Of(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Height(height), s.ZIndex(7))
	if useShaderBackdropGlass() {
		mask := ui.LinearGradient{From: s.RGB(0, 0, 0), To: s.Transparent, Angle: 180}
		ui.Box().Style(edge).PassThrough(true).AccessHidden(true).Material(glass.Blur{Radius: 12, Mask: &mask})
	}
	ui.Box().Style(edge).PassThrough(true).AccessHidden(true).Material(glass.ScrollEdge{Background: bg})
}

// RenderMobileBottomScrollEdge does so at the lower edge, under a floating bar.
func RenderMobileBottomScrollEdge(bg s.Color, height float32) {
	if !MobileGlassContextActive() || height <= 0 {
		return
	}
	bg.A = 255
	ui.Box().Style(s.Position(s.Absolute), s.Bottom(0), s.Left(0), s.Right(0), s.Height(height), s.ZIndex(7)).
		PassThrough(true).AccessHidden(true).Material(glass.ScrollEdge{Bottom: true, Background: bg})
}
