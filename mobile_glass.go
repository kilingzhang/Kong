package main

import (
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

type mobileGlassContextKey struct{}

// setMobileGlassContext publishes the active frame's mobile Liquid Glass state
// on the root context so package-level adaptive overlays (such as
// phonePopoverOrSheet) can share the exact same policy without extra plumbing.
func setMobileGlassContext(c *ui.Context, active bool) {
	if c == nil {
		return
	}
	st := ui.Local(c.Root(), mobileGlassContextKey{}, func() bool { return false })
	*st = active
}

func mobileGlassContextActive(c *ui.Context) bool {
	if c == nil {
		return false
	}
	prefs := c.Preferences()
	if prefs.ReduceTransparency || prefs.HighContrast {
		return false
	}
	st := ui.Local(c.Root(), mobileGlassContextKey{}, func() bool { return false })
	return *st
}

// mobileLiquidGlassActive reports whether mobile floating chrome should render
// with MyGo's GPU Liquid Glass material (plugins/glass) instead of opaque slabs.
// Classic material, Reduce Transparency, and High Contrast always fall back to
// crisp solid surfaces with zero gray seams.
func (a *app) mobileLiquidGlassActive(c *ui.Context) bool {
	if a == nil || c == nil || a.isDesktopPlatform() {
		return false
	}
	if a.material != 0 {
		return false
	}
	prefs := c.Preferences()
	return !prefs.ReduceTransparency && !prefs.HighContrast
}

// applyMobileSheetGlass applies Liquid Glass to mobile bottom sheets when
// active, keeping strong theme-tinted readability over dimmed backdrops, and
// falls back cleanly to an opaque surface otherwise.
func applyMobileSheetGlass(c *ui.Context, panel ui.Element, bg ui.Color) bool {
	solid := bg
	solid.A = 255
	if !mobileGlassContextActive(c) {
		panel.Background(solid)
		return false
	}
	tintAlpha := float32(0.88)
	if c.Theme().Dark {
		tintAlpha = 0.84
	}
	panel.Material(glass.Glass{
		Style:   glass.Regular,
		Tint:    solid.Alpha(tintAlpha),
		Clarity: 0.10,
	})
	return true
}

// applyMobileOverlayPaneGlass applies Liquid Glass to iPad/mobile slide-over
// drawers and inspectors when enabled, falling back to opaque surfaces in
// Classic, Reduce Transparency, or High Contrast modes.
func (a *app) applyMobileOverlayPaneGlass(c *ui.Context, panel ui.Element, surface ui.Color) bool {
	solid := surface
	solid.A = 255
	if !a.mobileLiquidGlassActive(c) {
		panel.Background(solid)
		return false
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

// applyMobileFloatingPillGlass applies interactive Liquid Glass to floating
// mobile capsules (jump-to-latest, working status, pending action chips) when
// mobile Glass mode is active, otherwise delegating to applyPillSurfaceSolid.
func (a *app) applyMobileFloatingPillGlass(c *ui.Context, el ui.Element, p uiPalette, radius float32, interactive, hovered, pressed bool) bool {
	if !a.mobileLiquidGlassActive(c) {
		a.applyPillSurfaceSolid(el, c, p, radius, hovered, pressed)
		return false
	}
	t := c.Theme()
	tint := p.SurfaceRaised
	if tint.A == 0 {
		tint = p.Canvas
	}
	tint.A = 255
	tintAlpha := float32(0.86)
	shadowAlpha := float32(0.10)
	borderCol := p.Border.Alpha(0.75)
	if t.Dark {
		tintAlpha = 0.80
		shadowAlpha = 0.28
		borderCol = ui.RGBA(255, 255, 255, 0.14)
	}
	if pressed {
		tint = tint.Mix(p.Text, 0.08)
	}
	el.Radius(radius).
		Material(glass.Glass{
			Style:       glass.Regular,
			Tint:        tint.Alpha(tintAlpha),
			Interactive: interactive,
			Clarity:     0.04,
		}).
		Border(0.5, borderCol).
		Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, shadowAlpha))
	return true
}

// renderMobileTopScrollEdge draws a soft iOS 26-style scroll edge fade along
// the top boundary of a mobile scroll viewport so scrolled content melts
// cleanly under the header bar.
func (a *app) renderMobileTopScrollEdge(c *ui.Context, key string, bg ui.Color, height float32) {
	if !a.mobileLiquidGlassActive(c) || height <= 0 {
		return
	}
	solid := bg
	solid.A = 255
	ui.Box(c.Key(key)).Absolute().Top(0).Left(0).Right(0).Height(height).ZIndex(7).
		PassThrough().AccessHidden(true).
		Material(glass.ScrollEdge{Hard: false, Bottom: false, Background: solid})
}
