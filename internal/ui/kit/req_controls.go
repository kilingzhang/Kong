package kit

import (
	"math"

	"github.com/egoist/mygo/ui"
)

// DefaultMonoFont is the fallback monospace font stack used by code/card controls.
const DefaultMonoFont = "SF Mono, Menlo, monospace"

// AgentReqScrollbarStyle returns the subtle slim scrollbar style used inside
// request and timeline trays.
func AgentReqScrollbarStyle(tones AgentTones) ui.ScrollbarStyle {
	return ui.ScrollbarStyle{
		TrackWidth: 8,
		ThumbWidth: 4,
		Radius:     2,
		MinLength:  20,
		Thumb:      tones.Tertiary.Alpha(0.46),
		Hover:      tones.Secondary.Alpha(0.72),
		Active:     tones.Secondary.Alpha(0.92),
	}
}

// AgentPixelBracketSurface styles el with a subtle recessed fill and pixel corner brackets.
func AgentPixelBracketSurface(el ui.Element, dark bool, p Palette, tones AgentTones, hovered bool) ui.Element {
	bg := p.Canvas.Mix(p.Text, 0.022)
	if dark {
		bg = ui.RGB(255, 255, 255).Alpha(0.038)
	}
	if hovered {
		if dark {
			bg = ui.RGB(255, 255, 255).Alpha(0.062)
		} else {
			bg = p.Canvas.Mix(p.Text, 0.038)
		}
	}
	bracketCol := tones.Tertiary.Alpha(0.56)
	if hovered {
		bracketCol = p.Accent.Alpha(0.82)
	}
	el.Radius(6).Background(bg)
	el.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		DrawPixelCornerBrackets(pt, r, 5, 1.5, bracketCol)
	})
	return el
}

// AgentTrayFieldSurface styles an input or secondary button inside a floating tray or card.
func AgentTrayFieldSurface(el ui.Element, dark bool, p Palette, tones AgentTones, hovered, pressed bool) {
	if pressed {
		el.Background(p.Pressed).Border(0.5, tones.CardBorder)
		return
	}
	if dark {
		bg := ui.RGB(255, 255, 255).Alpha(0.062)
		if hovered {
			bg = ui.RGB(255, 255, 255).Alpha(0.098)
		}
		el.Background(bg).Border(0.5, ui.RGB(255, 255, 255).Alpha(0.12))
		return
	}
	bg := ui.RGB(255, 255, 255).Alpha(0.76)
	if hovered {
		bg = ui.RGB(255, 255, 255).Alpha(0.95)
	}
	el.Background(bg).Border(0.5, tones.CardBorder)
}

// AgentRenderReturnKeycap renders an integer-aligned return keycap hint on desktop.
func AgentRenderReturnKeycap(c *ui.Context, dark bool, p Palette, tones AgentTones, enabled bool) {
	if UsesTouchControls(c) {
		return
	}
	ink := tones.Tertiary
	bg := p.Text.Alpha(0.055)
	if dark {
		bg = ui.RGB(255, 255, 255).Alpha(0.085)
	}
	if enabled {
		ink = p.AccentOnSolid.Alpha(0.94)
		bg = p.AccentOnSolid.Alpha(0.22)
	}
	capBox := ui.Box(c).Size(18, 16).Radius(4).Center().Shrink(0).Background(bg)
	if !enabled {
		capBox.Border(0.5, tones.CardBorder.Alpha(0.65))
	}
	capBox.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		ox := float32(math.Round(float64(r.X + (r.W-9)*0.5)))
		oy := float32(math.Round(float64(r.Y + (r.H-8)*0.5)))
		pt.Fill(ui.Rect{X: ox + 7, Y: oy + 1, W: 1.5, H: 4.5}, ink, 0)
		pt.Fill(ui.Rect{X: ox + 2, Y: oy + 4.5, W: 6.5, H: 1.5}, ink, 0)
		pt.Fill(ui.Rect{X: ox + 2.5, Y: oy + 3, W: 1.5, H: 1.5}, ink, 0)
		pt.Fill(ui.Rect{X: ox + 2.5, Y: oy + 6, W: 1.5, H: 1.5}, ink, 0)
		pt.Fill(ui.Rect{X: ox + 1, Y: oy + 4.5, W: 1.5, H: 1.5}, ink, 0)
	})
}

// AgentRenderKeycap renders a compact desktop shortcut keycap hint.
func AgentRenderKeycap(c *ui.Context, dark bool, p Palette, tones AgentTones, glyph string, onPrimary bool) {
	if UsesTouchControls(c) {
		return
	}
	if onPrimary {
		AgentRenderReturnKeycap(c, dark, p, tones, true)
		return
	}
	capBox := ui.Box(c).Height(16).Padding(0, 4.5).Radius(4).Center().Shrink(0)
	bg := p.Text.Alpha(0.055)
	if dark {
		bg = ui.RGB(255, 255, 255).Alpha(0.085)
	}
	capBox.Background(bg).Border(0.5, tones.CardBorder.Alpha(0.65)).Children(func() {
		ui.Text(c, glyph).Font(DefaultMonoFont).FontSize(9.5).FontWeight(500).
			TextColor(tones.Secondary).SingleLine()
	})
}

// AgentReqButtonOpts configures AgentReqActionButton and AgentReqGhostButton.
type AgentReqButtonOpts struct {
	Palette       Palette
	Tones         AgentTones
	Surface       AgentSurfaceSpec
	Key           string
	Label         string
	Primary       bool
	Danger        bool
	Disabled      bool
	DisableMotion bool
	OnClick       func()
}

// AgentReqActionButton builds a primary, danger, or secondary tray action button.
func AgentReqActionButton(c *ui.Context, o AgentReqButtonOpts) ui.Element {
	p, tones, key, label, primary, danger, disabled, disableMotion, onClick :=
		o.Palette, o.Tones, o.Key, o.Label, o.Primary, o.Danger, o.Disabled, o.DisableMotion, o.OnClick
	dark := c.Theme().Dark
	touch := UsesTouchControls(c)
	hPad := float32(10)
	if primary {
		hPad = 11
	} else if danger {
		hPad = 7
	}
	btnH := float32(26)
	rad := float32(7)
	if touch {
		btnH = 40
		rad = 9
		hPad += 4
	}
	btn := ui.ButtonBase(c.Key(key)).Height(btnH).Padding(0, hPad).Radius(rad).
		Gap(5).Center().Shrink(0).Label(label).Disabled(disabled)
	switch {
	case disabled:
		if primary {
			btn.Background(p.Accent.Alpha(0.45))
		} else if !danger {
			disFill := p.Text.Alpha(0.03)
			if dark {
				disFill = ui.RGB(255, 255, 255).Alpha(0.038)
			}
			btn.Background(disFill).Border(0.5, tones.CardBorder.Alpha(0.58))
		}
	case primary:
		btn.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28))
		if btn.Pressed() {
			btn.Background(p.Accent.Alpha(0.84))
		} else if TouchHover(c, btn) {
			btn.Background(p.Accent.Alpha(0.92))
		} else {
			btn.Background(p.Accent)
		}
	case danger:
		if btn.Pressed() {
			btn.Background(p.DangerContainer)
		} else if TouchHover(c, btn) {
			btn.Background(p.DangerContainer.Alpha(0.68))
		}
	default:
		AgentTrayFieldSurface(btn, dark, p, tones, TouchHover(c, btn), btn.Pressed())
	}
	if !disabled {
		if touch {
			ApplyTouchPressScale(c, btn, 0.95, disableMotion)
		} else if btn.Pressed() && !disableMotion {
			btn.Scale(0.96, 0.96)
		}
	}
	BindTouchClickEnabled(c, btn, !disabled, func() {
		if !disabled && onClick != nil {
			switch {
			case primary:
				PlayTouchHapticSuccess(c)
			case danger:
				PlayTouchHapticWarning(c)
			default:
				PlayTouchHapticSelection(c)
			}
			onClick()
		}
	})
	return btn
}

// AgentReqGhostButton builds a low-emphasis ghost button for tray footers and modals.
func AgentReqGhostButton(c *ui.Context, o AgentReqButtonOpts) ui.Element {
	p, surf, key, label, disabled, disableMotion, onClick :=
		o.Palette, o.Surface, o.Key, o.Label, o.Disabled, o.DisableMotion, o.OnClick
	touch := UsesTouchControls(c)
	btnH := float32(26)
	hPad := float32(7)
	rad := float32(7)
	if touch {
		btnH = 40
		hPad = 12
		rad = 9
	}
	btn := ui.ButtonBase(c.Key(key)).Height(btnH).Padding(0, hPad).Radius(rad).
		Gap(5).Center().Shrink(0).Label(label).Disabled(disabled)
	if !disabled {
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if TouchHover(c, btn) {
			btn.Background(surf.RowHover)
		}
		if touch {
			ApplyTouchPressScale(c, btn, 0.95, disableMotion)
		} else if btn.Pressed() && !disableMotion {
			btn.Scale(0.96, 0.96)
		}
	}
	BindTouchClickEnabled(c, btn, !disabled, func() {
		if !disabled && onClick != nil {
			PlayTouchHapticLight(c)
			onClick()
		}
	})
	return btn
}
