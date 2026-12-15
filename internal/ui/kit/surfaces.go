package kit

import "github.com/egoist/mygo/ui"

// AgentTones captures muted border/background/text colors used inside chat panes.
type AgentTones struct {
	Secondary    ui.Color
	Tertiary     ui.Color
	Rail         ui.Color
	CardBg       ui.Color
	CardBorder   ui.Color
	UserBubbleBg ui.Color
}

// AgentSidebarTones holds semantic text colors for sidebar rows and headers.
type AgentSidebarTones struct {
	TitleActive ui.Color
	TitleFailed ui.Color
	TitleRecede ui.Color
	Section     ui.Color
	Meta        ui.Color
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
func SplitDividerColor(material int, dark bool, p Palette) ui.Color {
	if material == 0 {
		if dark {
			return p.Text.Alpha(.14)
		}
		return p.Text.Alpha(.055)
	}
	return p.BorderStrong
}

// SidebarEdgeColor returns the hairline color and width between sidebar and workspace canvas.
func SidebarEdgeColor(material int, dark bool, p Palette) (ui.Color, float32) {
	if material == 0 {
		if dark {
			return p.Text.Alpha(.12), 1
		}
		return p.Text.Alpha(.085), 1
	}
	return p.Border, 1
}

// MainSurfaces selects the sidebar and pane background ladder for the active material style.
func MainSurfaces(material int, desktop bool, t *ui.Theme, p Palette) (sidebar, active, inactive, selected ui.Color) {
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
			elevated := p.Canvas.Mix(ui.Hex("#ffffff"), 0.085)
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
				HeaderHairline:    ui.Transparent,
			}
		}
		elevated := p.Canvas.Mix(ui.Hex("#ffffff"), 0.88)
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
			HeaderHairline:    ui.Transparent,
		}
	}
	if t.Dark {
		popoverBg := p.SurfaceRaised
		border := p.BorderStrong
		rowHover := p.Hover
		rowSel := ui.Hex("#2f2f2f")
		trackBg := p.SurfaceSubtle
		activeBg := p.SurfaceRaised.Mix(ui.Hex("#ffffff"), 0.08)
		focusEdge := p.BorderStrong
		sendOffBg := p.SurfaceRaised.Mix(ui.Hex("#ffffff"), 0.06)
		sendOffFg := p.Tertiary
		activeFg := ui.Hex("#e8937a")
		if p.Canvas == ui.Hex("#191919") {
			border = ui.Hex("#3c3c3c")
			rowHover = ui.Hex("#272727")
			rowSel = ui.Hex("#2f2f2f")
			trackBg = ui.Hex("#202020")
			activeBg = ui.Hex("#3a3a3a")
			focusEdge = ui.Hex("#525252")
			sendOffBg = ui.Hex("#353535")
			sendOffFg = ui.Hex("#7c7c7a")
		} else if p.Canvas == ui.Hex("#10131e") {
			popoverBg = ui.Hex("#1c2030")
			border = ui.Hex("#343b57")
			rowHover = ui.Hex("#1c2133")
			rowSel = ui.Hex("#242a40")
			trackBg = ui.Hex("#151926")
			activeBg = ui.Hex("#2a314a")
			activeFg = ui.Hex("#f29a80")
			focusEdge = p.Accent.Mix(tertiary, 0.35)
			sendOffBg = ui.Hex("#24293b")
			sendOffFg = ui.Hex("#6c738f")
		} else {
			popoverBg = p.SurfaceRaised.Mix(ui.Hex("#ffffff"), 0.03)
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
	sendOffBg := p.Canvas.Mix(ui.Hex("#000000"), 0.08)
	sendOffFg := p.Tertiary
	if p.Canvas == ui.Hex("#faf9f5") {
		border = ui.Hex("#e6e4dc")
		rowHover = ui.Hex("#edebe3")
		rowSel = ui.Hex("#e8e6dc")
		trackBg = ui.Hex("#f0eee6")
		focusEdge = ui.Hex("#c9c5b8")
		sendOffBg = ui.Hex("#e8e6de")
		sendOffFg = ui.Hex("#9b988f")
	} else if p.Canvas == ui.Hex("#f6f7fb") {
		popoverBg = ui.Hex("#ffffff")
		border = ui.Hex("#dfe2ee")
		rowHover = ui.Hex("#eceff8")
		rowSel = ui.Hex("#e3e6f3")
		trackBg = ui.Hex("#ebedf6")
		focusEdge = p.Accent.Mix(tertiary, 0.35)
		sendOffBg = ui.Hex("#e2e5f1")
		sendOffFg = ui.Hex("#82879e")
	} else {
		popoverBg = p.Canvas.Mix(ui.Hex("#ffffff"), 0.86)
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
		SegmentActiveBg:   ui.Hex("#ffffff"),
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
			if canvasWell == (ui.Color{}) {
				canvasWell = ui.Hex("#10131e")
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
			CardBg:       ui.RGBA(0, 0, 0, 0.034),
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
func AgentCardColors(material int, t *ui.Theme, p Palette, tones AgentTones, paneActive ui.Color) CardPalette {
	opaque := func(col ui.Color) ui.Color {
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
			floatBg = opaque(cardSolid.Mix(ui.Hex("#ffffff"), 0.07)).Alpha(0.92)
		} else {
			floatBg = opaque(cardSolid.Mix(ui.Hex("#ffffff"), 0.54)).Alpha(0.92)
		}
	}

	if material == 0 {
		if t.Dark {
			return CardPalette{
				HeaderBg:    ui.RGBA(255, 255, 255, 0.032),
				FooterBg:    ui.RGBA(255, 255, 255, 0.018),
				SubHeaderBg: ui.RGBA(0, 0, 0, 0.14),
				StickyBg:    opaque(cardSolid.Mix(ui.Hex("#ffffff"), 0.03)),
				FloatBg:     floatBg,
				Sep:         ui.RGBA(255, 255, 255, 0.065),
				BadgeBg:     ui.RGBA(255, 255, 255, 0.07),
				BadgeBorder: ui.RGBA(255, 255, 255, 0.11),
				AddBg:       p.Success.Alpha(0.14),
				AddBar:      p.Success.Alpha(0.75),
				DelBg:       p.Danger.Alpha(0.14),
				DelBar:      p.Danger.Alpha(0.75),
				HunkBg:      p.Info.Alpha(0.08),
			}
		}
		return CardPalette{
			HeaderBg:    ui.RGBA(255, 255, 255, 0.34),
			FooterBg:    ui.RGBA(0, 0, 0, 0.018),
			SubHeaderBg: ui.RGBA(0, 0, 0, 0.028),
			StickyBg:    opaque(cardSolid.Mix(ui.Hex("#ffffff"), 0.36)),
			FloatBg:     floatBg,
			Sep:         ui.RGBA(0, 0, 0, 0.065),
			BadgeBg:     ui.RGBA(0, 0, 0, 0.048),
			BadgeBorder: ui.RGBA(0, 0, 0, 0.085),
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
		el.Border(SelectionRimWidth(t.Dark), ui.Color{}).LinearGradient(SelectionCapsule(t.Dark)).BorderLinearGradient(SelectionRim(t.Dark))
		return
	}
	var bg, border ui.Color
	if !t.Dark {
		bg = p.SurfaceRaised
		if bg.A == 0 || p.Canvas != ui.Hex("#f6f7fb") {
			bg = p.Canvas.Mix(ui.Hex("#ffffff"), .90)
			bg.A = 255
		}
		border = p.Text.Alpha(.06)
		el.Shadow(0, 1, 3, 0, ui.RGBA(15, 18, 30, .055))
	} else {
		bg = p.Text.Alpha(.11)
		if p.Canvas == ui.Hex("#10131e") {
			bg = ui.Hex("#23293e")
		}
		border = p.Text.Alpha(.07)
	}
	el.Background(bg).Border(1, border)
}

// SidebarRowHover is the surface of a sidebar row under the pointer.
func SidebarRowHover(t *ui.Theme, p Palette, glass bool) ui.Color {
	switch {
	case !t.Dark && glass:
		return ui.RGBA(255, 255, 255, .62)
	case !t.Dark:
		return p.SurfaceRaised.Alpha(.68)
	case glass:
		return ui.RGBA(255, 255, 255, .08)
	}
	return p.Text.Alpha(.08)
}
