package kit

import (
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// MobileFloatingPillOpts configures GPU Liquid Glass vs solid opaque pill chrome on mobile.
type MobileFloatingPillOpts struct {
	Palette       Palette
	Radius        float32
	Interactive   bool
	Hovered       bool
	Pressed       bool
	Desktop       bool
	GlassMaterial bool
}

// MobileLiquidGlassActive reports whether mobile floating chrome should render
// with MyGo's GPU Liquid Glass material (plugins/glass) instead of opaque slabs.
func MobileLiquidGlassActive(c *ui.Context, isDesktop, glassMaterial bool) bool {
	if c == nil || !glassMaterial || (isDesktop && !phoneControls(c)) {
		return false
	}
	prefs := c.Preferences()
	return !prefs.ReduceTransparency && !prefs.HighContrast
}

// useShaderBackdropGlass reports whether mobile chrome should render through
// MyGo's multi-pass backdrop shader (glass.Glass) rather than a zero-pass
// frosted translucent surface. Native NSGlassEffectView is macOS-only; running
// software/shader backdrop blurs on mobile/touch breaks Metal TBDR passes and
// disables partial redraw across the entire screen.
func useShaderBackdropGlass(c *ui.Context, isDesktop bool) bool {
	return isDesktop && c != nil && c.Vibrancy() && !UsesTouchControls(c)
}

// ApplyMobileOverlayPaneGlass applies Liquid Glass (or a zero-pass frosted surface
// on mobile) to iPad/mobile slide-over drawers and inspectors when enabled, falling
// back to opaque surfaces otherwise.
func ApplyMobileOverlayPaneGlass(c *ui.Context, panel ui.Element, surface ui.Color, isDesktop, glassMaterial bool) bool {
	solid := surface
	solid.A = 255
	if !MobileLiquidGlassActive(c, isDesktop, glassMaterial) {
		panel.Background(solid)
		return false
	}
	if !useShaderBackdropGlass(c, isDesktop) {
		tintAlpha := float32(0.94)
		if c.Theme().Dark {
			tintAlpha = 0.92
		}
		panel.Background(solid.Alpha(tintAlpha))
		return true
	}
	tintAlpha := float32(0.90)
	if c.Theme().Dark {
		tintAlpha = 0.86
	}
	panel.Material(glass.Glass{
		Style:   glass.Regular,
		Tint:    solid.Alpha(tintAlpha),
		Clarity: 0.14,
	})
	return true
}

// ApplyMobileFloatingPillGlass applies interactive Liquid Glass (or a zero-pass
// frosted specular capsule on mobile) when mobile Glass mode is active, otherwise
// using ApplyPillSurfaceSolid.
func ApplyMobileFloatingPillGlass(c *ui.Context, el ui.Element, o MobileFloatingPillOpts) bool {
	if !MobileLiquidGlassActive(c, o.Desktop, o.GlassMaterial) {
		ApplyPillSurfaceSolid(el, c, o.Palette, o.Radius, o.Hovered, o.Pressed, o.GlassMaterial)
		return false
	}
	t := c.Theme()
	tint := o.Palette.SurfaceRaised
	if tint.A == 0 {
		tint = o.Palette.Canvas
	}
	tint.A = 255
	if !useShaderBackdropGlass(c, o.Desktop) {
		alpha := float32(0.94)
		shadowAlpha := float32(0.08)
		borderCol := o.Palette.Border.Alpha(0.75)
		topTint := tint.Mix(ui.Hex("#ffffff"), 0.06)
		botTint := tint
		if t.Dark {
			alpha = 0.90
			shadowAlpha = 0.24
			borderCol = ui.RGBA(255, 255, 255, 0.14)
			topTint = tint.Mix(ui.Hex("#ffffff"), 0.04)
		}
		if o.Pressed {
			topTint = topTint.Mix(o.Palette.Text, 0.08)
			botTint = botTint.Mix(o.Palette.Text, 0.08)
		}
		el.Radius(o.Radius).
			LinearGradient(ui.LinearGradient{
				Angle: 180,
				Stops: []ui.GradientStop{
					{Color: topTint.Alpha(alpha), At: 0},
					{Color: botTint.Alpha(alpha), At: 1},
				},
			}).
			Border(0.5, borderCol).
			Shadow(0, 3, 10, 0, ui.RGBA(0, 0, 0, shadowAlpha))
		return true
	}
	tintAlpha := float32(0.86)
	shadowAlpha := float32(0.10)
	borderCol := o.Palette.Border.Alpha(0.75)
	if t.Dark {
		tintAlpha = 0.80
		shadowAlpha = 0.28
		borderCol = ui.RGBA(255, 255, 255, 0.14)
	}
	if o.Pressed {
		tint = tint.Mix(o.Palette.Text, 0.08)
	}
	el.Radius(o.Radius).
		Material(glass.Glass{
			Style:       glass.Regular,
			Tint:        tint.Alpha(tintAlpha),
			Interactive: o.Interactive,
			Clarity:     0.04,
		}).
		Border(0.5, borderCol).
		Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, shadowAlpha))
	return true
}

// RenderMobileTopScrollEdge draws an iOS-style scroll edge fade along the top of a scroll viewport.
func RenderMobileTopScrollEdge(c *ui.Context, key string, bg ui.Color, height float32, isDesktop, glassMaterial bool) {
	if !MobileLiquidGlassActive(c, isDesktop, glassMaterial) || height <= 0 {
		return
	}
	solid := bg
	solid.A = 255
	ui.Box(c.Key(key)).Absolute().Top(0).Left(0).Right(0).Height(height).ZIndex(7).
		PassThrough().AccessHidden(true).
		Material(glass.ScrollEdge{Hard: false, Bottom: false, Background: solid})
}
