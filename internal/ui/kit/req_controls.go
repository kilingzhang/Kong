package kit

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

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
		bg = s.RGB(255, 255, 255).Alpha(0.038)
	}
	if hovered {
		if dark {
			bg = s.RGB(255, 255, 255).Alpha(0.062)
		} else {
			bg = p.Canvas.Mix(p.Text, 0.038)
		}
	}
	bracketCol := tones.Tertiary.Alpha(0.56)
	if hovered {
		bracketCol = p.Accent.Alpha(0.82)
	}
	el.Style(s.Radius(6), s.Background(bg))
	el.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		DrawPixelCornerBrackets(pt, r, 5, 1.5, bracketCol)
	})
	return el
}

// AgentTrayFieldSurface styles an input or secondary button inside a floating tray or card.
func AgentTrayFieldSurface(el ui.Element, dark bool, p Palette, tones AgentTones) {
	bg, border := s.RGB(255, 255, 255).Alpha(0.76), tones.CardBorder
	if dark {
		bg, border = s.RGB(255, 255, 255).Alpha(0.062), s.RGB(255, 255, 255).Alpha(0.12)
	}
	el.Style(s.Background(bg), s.BorderWidth(0.5), s.BorderColor(border))
}

// AgentTrayPressSurface is AgentTrayFieldSurface for what answers the pointer.
func AgentTrayPressSurface(el ui.Element, dark bool, p Palette, tones AgentTones) {
	AgentTrayFieldSurface(el, dark, p, tones)
	over := s.RGB(255, 255, 255).Alpha(0.95)
	if dark {
		over = s.RGB(255, 255, 255).Alpha(0.098)
	}
	el.Style(Hovered(s.Background(over)), s.Pressed(s.Background(p.Pressed), s.BorderColor(tones.CardBorder)))
}

// AgentRenderReturnKeycap renders an integer-aligned return keycap hint on desktop.
func AgentRenderReturnKeycap(dark bool, p Palette, tones AgentTones, enabled bool) {
	if UsesTouchControls() {
		return
	}
	ink := tones.Tertiary
	bg := p.Text.Alpha(0.055)
	if dark {
		bg = s.RGB(255, 255, 255).Alpha(0.085)
	}
	if enabled {
		ink = p.AccentOnSolid.Alpha(0.94)
		bg = p.AccentOnSolid.Alpha(0.22)
	}
	capBox := ui.Box().Style(s.Width(18), s.Height(16), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(bg))
	if !enabled {
		capBox.Style(s.BorderWidth(0.5), s.BorderColor(tones.CardBorder.Alpha(0.65)))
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

// AgentRenderKeycap renders a compact desktop shortcut keycap hint, in the colors
// of a filled button with onPrimary.
func AgentRenderKeycap(dark bool, p Palette, tones AgentTones, glyph string, onPrimary bool) {
	if UsesTouchControls() {
		return
	}
	capBox := ui.Box().Style(s.Height(16), s.Padding(0, 4.5), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
	if onPrimary {
		capBox.Style(s.Background(p.AccentOnSolid.Alpha(0.22))).Children(func() {
			ui.Text(glyph).Style(s.FontSize(FontMicro), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(p.AccentOnSolid.Alpha(0.94)), s.SingleLine(true))
		})
		return
	}
	bg := p.Text.Alpha(0.055)
	if dark {
		bg = s.RGB(255, 255, 255).Alpha(0.085)
	}
	capBox.Style(s.Background(bg), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder.Alpha(0.65))).Children(func() {
		ui.Text(glyph).Style(s.Font(SystemCodeFont), s.FontSize(FontMicro), s.FontWeight(s.Weight(WeightMedium)), s.TextColor(tones.Secondary), s.SingleLine(true))
	})
}

// AgentReqButtonOpts configures AgentReqActionButton and AgentReqGhostButton.
type AgentReqButtonOpts struct {
	Palette  Palette
	Tones    AgentTones
	Surface  AgentSurfaceSpec
	Key      string
	Label    string
	Primary  bool
	Danger   bool
	Disabled bool
	OnClick  func()
}

// AgentReqActionButton builds a primary, danger, or secondary tray action button.
func AgentReqActionButton(o AgentReqButtonOpts) ui.Element {
	p, tones, key, label, primary, danger, disabled, onClick :=
		o.Palette, o.Tones, o.Key, o.Label, o.Primary, o.Danger, o.Disabled, o.OnClick
	dark := IsDark()
	touch := UsesTouchControls()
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
	btn := ui.ButtonBase().Style(s.Height(btnH), s.Padding(0, hPad), s.Radius(rad), s.Gap(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(label).Disabled(disabled)
	if key != "" {
		btn.Key(key)
	}
	switch {
	case disabled:
		if primary {
			btn.Style(s.Background(p.Accent.Alpha(0.45)))
		} else if !danger {
			disFill := p.Text.Alpha(0.03)
			if dark {
				disFill = s.RGB(255, 255, 255).Alpha(0.038)
			}
			btn.Style(s.Background(disFill), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder.Alpha(0.58)))
		}
	case primary:
		btn.Style(s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: s.RGBA(255, 255, 255, 0.28), Inset: true}))
		btn.Style(s.Background(p.Accent))
		btn.Style(s.Hover(s.Background(p.Accent.Alpha(0.92))))
		btn.Style(s.Pressed(s.Background(p.Accent.Alpha(0.84))))
	case danger:
		btn.Style(s.Hover(s.Background(p.DangerContainer.Alpha(0.68))))
		btn.Style(s.Pressed(s.Background(p.DangerContainer)))
	default:
		AgentTrayPressSurface(btn, dark, p, tones)
	}
	ApplySmoothWidthTransition(btn)
	ApplyInteractivePressScale(btn, 0.965, 0.95, false)
	BindTouchClick(btn, func() {
		if onClick != nil {
			switch {
			case primary:
				PlayTouchHapticSuccess()
			case danger:
				PlayTouchHapticWarning()
			default:
				PlayTouchHapticSelection()
			}
			onClick()
		}
	})
	return btn
}

// AgentReqGhostButton builds a low-emphasis ghost button for tray footers and modals.
func AgentReqGhostButton(o AgentReqButtonOpts) ui.Element {
	p, surf, key, label, disabled, onClick :=
		o.Palette, o.Surface, o.Key, o.Label, o.Disabled, o.OnClick
	touch := UsesTouchControls()
	btnH := float32(26)
	hPad := float32(7)
	rad := float32(7)
	if touch {
		btnH = 40
		hPad = 12
		rad = 9
	}
	btn := ui.ButtonBase().Style(s.Height(btnH), s.Padding(0, hPad), s.Radius(rad), s.Gap(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(label).Disabled(disabled)
	if key != "" {
		btn.Key(key)
	}
	if !disabled {
		btn.Style(s.Hover(s.Background(surf.RowHover)))
		btn.Style(s.Pressed(s.Background(p.Pressed)))
		ApplyHoverColorTransition(btn)
		ApplyInteractivePressScale(btn, 0.965, 0.95, false)
	}
	BindTouchClick(btn, func() {
		if onClick != nil {
			PlayTouchHapticLight()
			onClick()
		}
	})
	return btn
}
