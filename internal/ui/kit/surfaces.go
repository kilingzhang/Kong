package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// AgentTones captures muted border/background/text colors used inside chat panes.
type AgentTones struct {
	Secondary    s.Color
	Tertiary     s.Color
	Rail         s.Color
	CardBg       s.Color
	CardBorder   s.Color
	UserBubbleBg s.Color
}

// AgentSidebarTones holds semantic text colors for sidebar rows and headers.
type AgentSidebarTones struct {
	TitleActive s.Color
	TitleFailed s.Color
	TitleRecede s.Color
	Section     s.Color
	Meta        s.Color
}

// AgentSidebarTextTones derives sidebar typography colors from t and p.
func AgentSidebarTextTones(t *ui.Theme, p Palette) AgentSidebarTones {
	sectionAlpha := float32(0.50)
	recedeAlpha := float32(0.66)
	metaAlpha := float32(0.48)
	if t.Dark {
		sectionAlpha = 0.54
		recedeAlpha = 0.73
		metaAlpha = 0.50
	}
	return AgentSidebarTones{
		TitleActive: p.Text,
		TitleFailed: p.Text.Alpha(0.95),
		TitleRecede: p.Text.Alpha(recedeAlpha),
		Section:     p.Text.Alpha(sectionAlpha),
		Meta:        p.Text.Alpha(metaAlpha),
	}
}

// SplitDividerColor returns the 1pt boundary line between split panes.
func SplitDividerColor(material int, dark bool, p Palette) s.Color {
	if material == 0 {
		if dark {
			return p.Text.Alpha(.14)
		}
		return p.Text.Alpha(.055)
	}
	return p.BorderStrong
}

// SidebarEdgeColor returns the hairline color and width between sidebar and workspace canvas.
func SidebarEdgeColor(material int, dark bool, p Palette) (s.Color, float32) {
	if material == 0 {
		if dark {
			return p.Text.Alpha(.12), 1
		}
		return p.Text.Alpha(.085), 1
	}
	return p.Border, 1
}

// MainSurfaces selects the sidebar and pane background ladder for the active material style.
func MainSurfaces(material int, desktop bool, t *ui.Theme, p Palette) (sidebar, active, inactive, selected s.Color) {
	if material == 0 && desktop {
		return GlassMainSurfaces(t.Dark, p)
	}
	return AppMainSurfaces(t.Dark, p)
}

// AgentSurfaces resolves popover, hover, composer edge, and send-button surface colors.
func AgentSurfaces(material int, t *ui.Theme, p Palette) AgentSurfaceSpec {
	_, _, tertiary := PixelAccents(t.Dark, p)
	if material == 0 {
		if t.Dark {
			elevated := p.Canvas.Mix(s.Hex("#ffffff"), 0.085)
			elevated.A = 255
			return AgentSurfaceSpec{
				PopoverBg:         elevated,
				PopoverBorder:     p.Text.Alpha(0.14),
				RowHover:          p.Text.Alpha(0.055),
				RowSelected:       p.Text.Alpha(0.095),
				UserBubbleBg:      t.Text.Alpha(0.08),
				SegmentTrackBg:    p.SurfaceSubtle,
				SegmentActiveBg:   p.SurfaceRaised,
				SegmentActiveFg:   p.Accent,
				ComposerFocusEdge: p.Accent.Mix(tertiary, 0.35).Alpha(0.75),
				SendDisabledBg:    p.Text.Alpha(0.08),
				SendDisabledFg:    p.Tertiary,
				HeaderHairline:    s.Transparent,
			}
		}
		elevated := p.Canvas.Mix(s.Hex("#ffffff"), 0.88)
		elevated.A = 255
		return AgentSurfaceSpec{
			PopoverBg:         elevated,
			PopoverBorder:     p.Text.Alpha(0.10),
			RowHover:          p.Text.Alpha(0.045),
			RowSelected:       p.Text.Alpha(0.075),
			UserBubbleBg:      t.Text.Alpha(0.08),
			SegmentTrackBg:    p.SurfaceSubtle,
			SegmentActiveBg:   p.SurfaceRaised,
			SegmentActiveFg:   p.Accent,
			ComposerFocusEdge: p.Accent.Mix(tertiary, 0.35).Alpha(0.72),
			SendDisabledBg:    p.Text.Alpha(0.08),
			SendDisabledFg:    p.Tertiary,
			HeaderHairline:    s.Transparent,
		}
	}
	if t.Dark {
		popoverBg := p.SurfaceRaised
		border := p.BorderStrong
		rowHover := p.Hover
		rowSel := s.Hex("#2f2f2f")
		trackBg := p.SurfaceSubtle
		activeBg := p.SurfaceRaised.Mix(s.Hex("#ffffff"), 0.08)
		focusEdge := p.BorderStrong
		sendOffBg := p.SurfaceRaised.Mix(s.Hex("#ffffff"), 0.06)
		sendOffFg := p.Tertiary
		activeFg := s.Hex("#e8937a")
		if p.Canvas == s.Hex("#191919") {
			border = s.Hex("#3c3c3c")
			rowHover = s.Hex("#272727")
			rowSel = s.Hex("#2f2f2f")
			trackBg = s.Hex("#202020")
			activeBg = s.Hex("#3a3a3a")
			focusEdge = s.Hex("#525252")
			sendOffBg = s.Hex("#353535")
			sendOffFg = s.Hex("#7c7c7a")
		} else if p.Canvas == s.Hex("#10131e") {
			popoverBg = s.Hex("#1c2030")
			border = s.Hex("#343b57")
			rowHover = s.Hex("#1c2133")
			rowSel = s.Hex("#242a40")
			trackBg = s.Hex("#151926")
			activeBg = s.Hex("#2a314a")
			activeFg = s.Hex("#f29a80")
			focusEdge = p.Accent.Mix(tertiary, 0.35)
			sendOffBg = s.Hex("#24293b")
			sendOffFg = s.Hex("#6c738f")
		} else {
			popoverBg = p.SurfaceRaised.Mix(s.Hex("#ffffff"), 0.03)
			popoverBg.A = 255
			rowSel = p.Text.Alpha(0.095)
		}
		return AgentSurfaceSpec{
			PopoverBg:         popoverBg,
			PopoverBorder:     border,
			RowHover:          rowHover,
			RowSelected:       rowSel,
			UserBubbleBg:      p.Pane,
			SegmentTrackBg:    trackBg,
			SegmentActiveBg:   activeBg,
			SegmentActiveFg:   activeFg,
			ComposerFocusEdge: focusEdge,
			SendDisabledBg:    sendOffBg,
			SendDisabledFg:    sendOffFg,
			HeaderHairline:    p.Text.Alpha(0.07),
		}
	}
	popoverBg := p.SurfaceRaised
	border := p.Border
	rowHover := p.Hover
	rowSel := p.Selected
	trackBg := p.SurfaceSubtle
	focusEdge := p.BorderStrong
	sendOffBg := p.Canvas.Mix(s.Hex("#000000"), 0.08)
	sendOffFg := p.Tertiary
	if p.Canvas == s.Hex("#faf9f5") {
		border = s.Hex("#e6e4dc")
		rowHover = s.Hex("#edebe3")
		rowSel = s.Hex("#e8e6dc")
		trackBg = s.Hex("#f0eee6")
		focusEdge = s.Hex("#c9c5b8")
		sendOffBg = s.Hex("#e8e6de")
		sendOffFg = s.Hex("#9b988f")
	} else if p.Canvas == s.Hex("#f6f7fb") {
		popoverBg = s.Hex("#ffffff")
		border = s.Hex("#dfe2ee")
		rowHover = s.Hex("#eceff8")
		rowSel = s.Hex("#e3e6f3")
		trackBg = s.Hex("#ebedf6")
		focusEdge = p.Accent.Mix(tertiary, 0.35)
		sendOffBg = s.Hex("#e2e5f1")
		sendOffFg = s.Hex("#82879e")
	} else {
		popoverBg = p.Canvas.Mix(s.Hex("#ffffff"), 0.86)
		popoverBg.A = 255
		border = p.Text.Alpha(0.10)
		rowHover = p.Text.Alpha(0.045)
		rowSel = p.Text.Alpha(0.075)
	}
	return AgentSurfaceSpec{
		PopoverBg:         popoverBg,
		PopoverBorder:     border,
		RowHover:          rowHover,
		RowSelected:       rowSel,
		UserBubbleBg:      p.Pane,
		SegmentTrackBg:    trackBg,
		SegmentActiveBg:   s.Hex("#ffffff"),
		SegmentActiveFg:   p.Accent,
		ComposerFocusEdge: focusEdge,
		SendDisabledBg:    sendOffBg,
		SendDisabledFg:    sendOffFg,
		HeaderHairline:    p.Border,
	}
}

// AgentChatTones resolves chat pane surface tones for Glass and Classic materials.
func AgentChatTones(material int, t *ui.Theme, p Palette) AgentTones {
	if material == 0 {
		if t.Dark {
			canvasWell := p.Canvas
			if canvasWell == (s.Color{}) {
				canvasWell = s.Hex("#10131e")
			}
			return AgentTones{
				Secondary:    p.Text.Alpha(0.72),
				Tertiary:     p.Text.Alpha(0.46),
				Rail:         p.Text.Alpha(0.14),
				CardBg:       canvasWell.Alpha(0.28),
				CardBorder:   t.Text.Alpha(0.085),
				UserBubbleBg: t.Text.Alpha(0.08),
			}
		}
		return AgentTones{
			Secondary:    p.Text.Alpha(0.66),
			Tertiary:     p.Text.Alpha(0.44),
			Rail:         p.Text.Alpha(0.13),
			CardBg:       s.RGBA(0, 0, 0, 0.034),
			CardBorder:   p.Text.Alpha(0.08),
			UserBubbleBg: p.Text.Alpha(0.048),
		}
	}
	surf := AgentSurfaces(material, t, p)
	if t.Dark {
		return AgentTones{
			Secondary:    p.Text.Mix(p.Muted, 0.55),
			Tertiary:     p.Muted.Alpha(0.78),
			Rail:         p.BorderStrong,
			CardBg:       p.SurfaceSubtle,
			CardBorder:   p.Border,
			UserBubbleBg: surf.UserBubbleBg,
		}
	}
	return AgentTones{
		Secondary:    p.Muted,
		Tertiary:     p.Tertiary,
		Rail:         p.BorderStrong,
		CardBg:       p.SurfaceSubtle,
		CardBorder:   p.Border,
		UserBubbleBg: surf.UserBubbleBg,
	}
}

// HD2DEnergyScale returns the motion intensity multiplier for the active MotionMode.
func HD2DEnergyScale(mode MotionMode, disabled bool) float32 {
	if disabled {
		return 0
	}
	switch mode {
	case MotionOverdrive:
		return GoldenPhi
	case MotionNatural:
		return 0.786
	default:
		return 1.0
	}
}

// CardPalette holds resolved surface, separator, badge, and diff colors for tool cards.
type CardPalette = PreviewCardColors

// AgentCardColors derives tool-card surfaces and diff colors for Glass and Classic materials.
func AgentCardColors(material int, t *ui.Theme, p Palette, tones AgentTones, paneActive s.Color) CardPalette {
	opaque := func(col s.Color) s.Color {
		col.A = 255
		return col
	}
	base := opaque(p.Pane)
	if p.Pane.A == 0 {
		base = opaque(p.Canvas)
	}
	if paneActive.A > 0 {
		base = base.Mix(opaque(paneActive), float32(paneActive.A)/255)
	}
	cardSolid := base.Mix(opaque(tones.CardBg), float32(tones.CardBg.A)/255)
	floatBg := p.SurfaceRaised.Alpha(0.94)
	if material == 0 {
		if t.Dark {
			floatBg = opaque(cardSolid.Mix(s.Hex("#ffffff"), 0.07)).Alpha(0.92)
		} else {
			floatBg = opaque(cardSolid.Mix(s.Hex("#ffffff"), 0.54)).Alpha(0.92)
		}
	}

	if material == 0 {
		if t.Dark {
			return CardPalette{
				HeaderBg:    s.RGBA(255, 255, 255, 0.032),
				FooterBg:    s.RGBA(255, 255, 255, 0.018),
				SubHeaderBg: s.RGBA(0, 0, 0, 0.14),
				StickyBg:    opaque(cardSolid.Mix(s.Hex("#ffffff"), 0.03)),
				FloatBg:     floatBg,
				Sep:         s.RGBA(255, 255, 255, 0.065),
				BadgeBg:     s.RGBA(255, 255, 255, 0.07),
				BadgeBorder: s.RGBA(255, 255, 255, 0.11),
				AddBg:       p.Success.Alpha(0.14),
				AddBar:      p.Success.Alpha(0.75),
				DelBg:       p.Danger.Alpha(0.14),
				DelBar:      p.Danger.Alpha(0.75),
				HunkBg:      p.Info.Alpha(0.08),
			}
		}
		return CardPalette{
			HeaderBg:    s.RGBA(255, 255, 255, 0.34),
			FooterBg:    s.RGBA(0, 0, 0, 0.018),
			SubHeaderBg: s.RGBA(0, 0, 0, 0.028),
			StickyBg:    opaque(cardSolid.Mix(s.Hex("#ffffff"), 0.36)),
			FloatBg:     floatBg,
			Sep:         s.RGBA(0, 0, 0, 0.065),
			BadgeBg:     s.RGBA(0, 0, 0, 0.048),
			BadgeBorder: s.RGBA(0, 0, 0, 0.085),
			AddBg:       p.Success.Alpha(0.09),
			AddBar:      p.Success.Alpha(0.72),
			DelBg:       p.Danger.Alpha(0.09),
			DelBar:      p.Danger.Alpha(0.72),
			HunkBg:      p.Info.Alpha(0.055),
		}
	}
	if t.Dark {
		return CardPalette{
			HeaderBg:    p.SurfaceRaised.Alpha(0.56),
			FooterBg:    p.Canvas.Alpha(0.32),
			SubHeaderBg: p.Canvas.Alpha(0.28),
			StickyBg:    opaque(cardSolid.Mix(opaque(p.SurfaceRaised), 0.72)),
			FloatBg:     floatBg,
			Sep:         tones.CardBorder,
			BadgeBg:     p.SurfaceRaised,
			BadgeBorder: p.Border,
			AddBg:       p.Success.Alpha(0.13),
			AddBar:      p.Success.Alpha(0.75),
			DelBg:       p.Danger.Alpha(0.13),
			DelBar:      p.Danger.Alpha(0.75),
			HunkBg:      p.Info.Alpha(0.08),
		}
	}
	return CardPalette{
		HeaderBg:    p.SurfaceRaised,
		FooterBg:    p.Canvas.Alpha(0.42),
		SubHeaderBg: p.Text.Alpha(0.03),
		StickyBg:    opaque(p.SurfaceRaised),
		FloatBg:     floatBg,
		Sep:         tones.CardBorder,
		BadgeBg:     p.Text.Alpha(0.05),
		BadgeBorder: p.Border,
		AddBg:       p.Success.Alpha(0.085),
		AddBar:      p.Success.Alpha(0.72),
		DelBg:       p.Danger.Alpha(0.085),
		DelBar:      p.Danger.Alpha(0.72),
		HunkBg:      p.Info.Alpha(0.055),
	}
}

// PaintSidebarSelection gives the sidebar's chosen row its raised surface.
func PaintSidebarSelection(t *ui.Theme, p Palette, glass bool, el ui.Element) {
	if glass {
		el.Style(s.BorderWidth(SelectionRimWidth(t.Dark)), s.BorderColor(s.Transparent), ui.GradientFill(SelectionCapsule(t.Dark)), ui.BorderGradient(SelectionRim(t.Dark)))
		return
	}
	var bg, border s.Color
	if !t.Dark {
		bg = p.SurfaceRaised
		if bg.A == 0 || p.Canvas != s.Hex("#f6f7fb") {
			bg = p.Canvas.Mix(s.Hex("#ffffff"), .90)
			bg.A = 255
		}
		border = p.Text.Alpha(.06)
		el.Style(s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: s.RGBA(15, 18, 30, .055)}))
	} else {
		bg = p.Text.Alpha(.11)
		if p.Canvas == s.Hex("#10131e") {
			bg = s.Hex("#23293e")
		}
		border = p.Text.Alpha(.07)
	}
	el.Style(s.Background(bg), s.BorderWidth(1), s.BorderColor(border))
}

// SidebarRowHover is the surface of a sidebar row under the pointer.
func SidebarRowHover(t *ui.Theme, p Palette, glass bool) s.Color {
	switch {
	case !t.Dark && glass:
		return s.RGBA(255, 255, 255, .62)
	case !t.Dark:
		return p.SurfaceRaised.Alpha(.68)
	case glass:
		return s.RGBA(255, 255, 255, .08)
	}
	return p.Text.Alpha(.08)
}
