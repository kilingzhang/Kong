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
// MyGo's Metal GPU Liquid Glass material (plugins/glass). MyGo's Metal
// renderer supports partial redraw with backdrop damage tracking (AddBackdrops)
// and downsampled GPU blur on both macOS and iOS.
func useShaderBackdropGlass(c *ui.Context, isDesktop bool) bool {
	if c == nil {
		return false
	}
	if !isDesktop {
		return true
	}
	return c.Vibrancy() || phoneControls(c)
}

// ApplyMobileOverlayPaneGlass applies Liquid Frosted Glass to mobile/iPad
// slide-over drawers, scrolled top bars, and overlays when Glass mode is active.
func ApplyMobileOverlayPaneGlass(c *ui.Context, panel ui.Element, surface ui.Color, isDesktop, glassMaterial bool) bool {
	solid := surface
	solid.A = 255
	if !MobileLiquidGlassActive(c, isDesktop, glassMaterial) {
		panel.Background(solid)
		return false
	}
	t := c.Theme()
	tintAlpha := float32(0.32)
	if t.Dark {
		tintAlpha = 0.28
	}
	if !useShaderBackdropGlass(c, isDesktop) {
		panel.Background(solid.Alpha(0.84))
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
func ApplyMobileTopBarFrostedGlass(c *ui.Context, bar ui.Element, surface ui.Color, isDesktop, glassMaterial bool) bool {
	solid := surface
	solid.A = 255
	if !MobileLiquidGlassActive(c, isDesktop, glassMaterial) {
		bar.Background(solid)
		return false
	}
	if !useShaderBackdropGlass(c, isDesktop) {
		bar.Background(solid.Alpha(0.86))
		return true
	}
	t := c.Theme()
	mask := ui.LinearGradient{
		From:  ui.RGB(0, 0, 0),
		To:    ui.RGBA(0, 0, 0, 0.35),
		Angle: 180,
	}
	washTop := solid.Alpha(0.56)
	washBot := solid.Alpha(0.18)
	if t.Dark {
		washTop = solid.Alpha(0.62)
		washBot = solid.Alpha(0.22)
	}
	bar.Material(glass.Blur{Radius: 16, Mask: &mask}).
		LinearGradient(ui.LinearGradient{
			Angle: 180,
			Stops: []ui.GradientStop{
				{Color: washTop, At: 0},
				{Color: washBot, At: 1},
			},
		})
	return true
}

// MobileControlGlassOpts describes how a compact control should render its glass.
type MobileControlGlassOpts struct {
	Radius        float32
	Interactive   bool
	Pressed       bool
	IsDesktop     bool
	GlassMaterial bool
}

// ApplyMobileControlGlass applies pure Apple iOS 26 Liquid Frosted Glass to
// compact floating controls (search pills, segmented tracks, circular nav buttons)
// with real Snell's-law bezel refraction, Gaussian frost blur, and specular rim.
func ApplyMobileControlGlass(c *ui.Context, el ui.Element, p Palette, opts MobileControlGlassOpts) bool {
	radius, interactive, pressed := opts.Radius, opts.Interactive, opts.Pressed
	isDesktop, glassMaterial := opts.IsDesktop, opts.GlassMaterial
	if !MobileLiquidGlassActive(c, isDesktop, glassMaterial) {
		return false
	}
	t := c.Theme()
	tint := ui.Hex("#ffffff")
	tintAlpha := float32(0.16)
	borderCol := ui.RGBA(255, 255, 255, 0.52)
	shadowAlpha := float32(0.055)
	if t.Dark {
		tint = p.SurfaceRaised
		if tint.A == 0 {
			tint = ui.Hex("#1a1e2e")
		}
		tintAlpha = 0.12
		borderCol = ui.RGBA(255, 255, 255, 0.10)
		shadowAlpha = 0.22
	}
	if pressed {
		if t.Dark {
			tint = tint.Mix(ui.Hex("#ffffff"), 0.14)
			tintAlpha = 0.22
		} else {
			tint = tint.Mix(p.Text, 0.08)
			tintAlpha = 0.24
		}
	}
	el.Radius(radius)
	if useShaderBackdropGlass(c, isDesktop) {
		el.Material(glass.Glass{
			Style:       glass.Regular,
			Tint:        tint.Alpha(tintAlpha),
			Interactive: interactive,
			Clarity:     0.02,
		})
	} else if t.Dark {
		el.Background(tint.Alpha(0.62))
	} else {
		el.Background(tint.Alpha(0.76))
	}
	el.Border(0.5, borderCol).
		Shadow(0, 3, 12, 0, ui.RGBA(0, 0, 0, shadowAlpha))
	return true
}

// ApplyMobileTintedOrbGlass applies translucent tinted Liquid Glass to a
// floating primary action orb (e.g. the bottom dock '+' orb) so it refracts
// underlying content around its curved rim and expands organically on press.
func ApplyMobileTintedOrbGlass(c *ui.Context, el ui.Element, accent ui.Color, radius float32, pressed, isDesktop, glassMaterial bool) bool {
	if !MobileLiquidGlassActive(c, isDesktop, glassMaterial) {
		return false
	}
	tint := accent
	tintAlpha := float32(0.84)
	if c.Theme().Dark {
		tintAlpha = 0.72
	}
	if pressed {
		tint = accent.Mix(ui.Hex("#000000"), 0.12)
		tintAlpha = min(float32(0.92), tintAlpha+0.08)
	}
	el.Radius(radius)
	if useShaderBackdropGlass(c, isDesktop) {
		el.Material(glass.Glass{
			Style:       glass.Regular,
			Tint:        tint.Alpha(tintAlpha),
			Interactive: true,
			Clarity:     0.0,
		})
	} else {
		el.Background(tint.Alpha(0.92))
	}
	el.Border(0.75, accent.Mix(ui.Hex("#ffffff"), 0.45).Alpha(0.72)).
		Shadow(0, 8, 22, 0, accent.Alpha(0.36))
	return true
}

// ApplyMobileFloatingPillGlass applies pure GPU Liquid Frosted Glass (light
// optical glaze so Snell's-law refraction, blur, and rim highlights stay vivid)
// when mobile Glass mode is active, otherwise using ApplyPillSurfaceSolid.
func ApplyMobileFloatingPillGlass(c *ui.Context, el ui.Element, o MobileFloatingPillOpts) bool {
	if !MobileLiquidGlassActive(c, o.Desktop, o.GlassMaterial) {
		ApplyPillSurfaceSolid(el, c, o.Palette, o.Radius, o.Hovered, o.Pressed, o.GlassMaterial)
		return false
	}
	t := c.Theme()
	tint := ui.Hex("#ffffff")
	if t.Dark {
		tint = o.Palette.SurfaceRaised
		if tint.A == 0 {
			tint = o.Palette.Canvas
		}
	}
	tint.A = 255
	if !useShaderBackdropGlass(c, o.Desktop) {
		alpha := float32(0.78)
		shadowAlpha := float32(0.11)
		borderCol := ui.RGBA(255, 255, 255, 0.78)
		topTint := tint.Mix(ui.Hex("#ffffff"), 0.16)
		botTint := tint
		if t.Dark {
			alpha = 0.68
			shadowAlpha = 0.34
			borderCol = ui.RGBA(255, 255, 255, 0.12)
			topTint = tint.Mix(ui.Hex("#ffffff"), 0.06)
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
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, shadowAlpha))
		return true
	}
	// Pure iOS 26 Liquid Glass: keep Tint light (10-14%) so glass.metal's
	// frosted tone curve, lens bezel refraction, and top/bottom crystal rim
	// stay crisp and luminous over scrolling content.
	tintAlpha := float32(0.14)
	shadowAlpha := float32(0.11)
	borderCol := ui.RGBA(255, 255, 255, 0.76)
	if t.Dark {
		tintAlpha = 0.10
		shadowAlpha = 0.38
		borderCol = ui.RGBA(255, 255, 255, 0.13)
	}
	if o.Pressed {
		tint = tint.Mix(o.Palette.Text, 0.10)
		tintAlpha += 0.08
	}
	el.Radius(o.Radius).
		Material(glass.Glass{
			Style:       glass.Regular,
			Tint:        tint.Alpha(tintAlpha),
			Interactive: o.Interactive,
			Clarity:     0.0,
		}).
		Border(0.5, borderCol).
		Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, shadowAlpha))
	return true
}

// RenderPhoneLiquidBackdrop paints a restrained, luminous atmospheric canvas
// behind phone pages in Glass mode so Liquid Frosted Glass pills, bars, and
// translucent cards catch subtle optical depth and refraction across the screen.
func RenderPhoneLiquidBackdrop(c *ui.Context, key string, dark bool, p Palette, glassMaterial bool) {
	if c == nil || !glassMaterial {
		return
	}
	prefs := c.Preferences()
	if prefs.ReduceTransparency || prefs.HighContrast {
		return
	}
	base := PhonePageCanvas(dark, p)
	primary, secondary, tertiary := PixelAccents(dark, p)
	topWash := base.Mix(secondary, 0.065)
	midWash := base.Mix(tertiary, 0.045)
	botWash := base.Mix(primary, 0.06)
	if dark {
		topWash = base.Mix(secondary, 0.12)
		midWash = base.Mix(tertiary, 0.07)
		botWash = base.Mix(primary, 0.10)
	}
	topWash.A, midWash.A, botWash.A = 255, 255, 255
	ui.Box(c.Key(key)).Absolute().Fill().ZIndex(0).PassThrough().AccessHidden(true).
		LinearGradient(ui.LinearGradient{
			Angle: 155,
			Stops: []ui.GradientStop{
				{Color: topWash, At: 0},
				{Color: midWash, At: 0.52},
				{Color: botWash, At: 1},
			},
		})
}

// RenderMobileTopScrollEdge draws an iOS-style scroll edge fade along the top of a scroll viewport.
func RenderMobileTopScrollEdge(c *ui.Context, key string, bg ui.Color, height float32, isDesktop, glassMaterial bool) {
	RenderMobileTopScrollEdgeOpacity(c, key, bg, height, 1, isDesktop, glassMaterial)
}

// RenderMobileTopScrollEdgeOpacity draws an iOS-style progressive frosted blur
// + soft scroll edge fade along the top of a scroll viewport so cards dissolve
// smoothly into the floating top bar as they scroll beneath it.
func RenderMobileTopScrollEdgeOpacity(c *ui.Context, key string, bg ui.Color, height, opacity float32, isDesktop, glassMaterial bool) {
	if !MobileLiquidGlassActive(c, isDesktop, glassMaterial) || height <= 0 || opacity <= 0.01 {
		return
	}
	solid := bg
	solid.A = 255
	op := min(float32(1), opacity)
	if useShaderBackdropGlass(c, isDesktop) {
		mask := ui.LinearGradient{
			From:  ui.RGB(0, 0, 0),
			To:    ui.Transparent,
			Angle: 180,
		}
		blurBox := ui.Box(c.Key(key + "-blur")).Absolute().Top(0).Left(0).Right(0).Height(height).ZIndex(7).
			PassThrough().AccessHidden(true).
			Material(glass.Blur{Radius: 12 * op, Mask: &mask})
		if op < 0.995 {
			blurBox.Opacity(op)
		}
	}
	box := ui.Box(c.Key(key)).Absolute().Top(0).Left(0).Right(0).Height(height).ZIndex(7).
		PassThrough().AccessHidden(true).
		Material(glass.ScrollEdge{Hard: false, Bottom: false, Background: solid})
	if op < 0.995 {
		box.Opacity(op)
	}
}

// RenderMobileBottomScrollEdge draws a soft iOS-style scroll edge fade along the
// bottom edge behind floating chrome so scrolled cards recede smoothly under the dock.
func RenderMobileBottomScrollEdge(c *ui.Context, key string, bg ui.Color, height float32, isDesktop, glassMaterial bool) {
	if !MobileLiquidGlassActive(c, isDesktop, glassMaterial) || height <= 0 {
		return
	}
	solid := bg
	solid.A = 255
	ui.Box(c.Key(key)).Absolute().Bottom(0).Left(0).Right(0).Height(height).ZIndex(7).
		PassThrough().AccessHidden(true).
		Material(glass.ScrollEdge{Hard: false, Bottom: true, Background: solid})
}
