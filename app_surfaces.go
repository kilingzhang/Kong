package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// splitDividerColor returns the 1pt boundary line between split panes,
// matching the reference app's subtle content-tinted glass hairline over the window base.
func (a *app) splitDividerColor(dark bool, p kit.Palette) ui.Color {
	if a.material == 0 && a.prefs.Interface.GlassPanes {
		if dark {
			if a.prefs.Interface.Tint {
				return p.Text.Alpha(.14)
			}
			return ui.RGBA(255, 255, 255, .14)
		}
		if a.prefs.Interface.Tint {
			return p.Text.Alpha(.055)
		}
		return ui.RGBA(0, 0, 0, .048)
	}
	return p.BorderStrong
}

// sidebarEdgeColor returns the hairline and width separating the sidebar from
// the workspace canvas.
func (a *app) sidebarEdgeColor(dark bool, p kit.Palette) (ui.Color, float32) {
	if a.material == 0 {
		if dark {
			if a.prefs.Interface.Tint {
				return p.Text.Alpha(.12), 1
			}
			return ui.RGBA(255, 255, 255, .10), 1
		}
		if a.prefs.Interface.Tint {
			return p.Text.Alpha(.085), 1
		}
		return ui.RGBA(0, 0, 0, .085), 1
	}
	return p.Border, 1
}

// mainSurfaces picks the surface ladder for the active interface style.
// When Glass is active without glass panes, the sidebar retains its frosted
// glass step while panes fall back to opaque theme fills.
func (a *app) mainSurfaces(t *ui.Theme, p kit.Palette) (sidebar, active, inactive, selected ui.Color) {
	if a.material == 0 && a.isDesktopPlatform() {
		gSide, gActive, gInactive, gSelected := kit.GlassMainSurfaces(t.Dark, p, a.prefs.Interface.Tint)
		if a.prefs.Interface.GlassPanes {
			return gSide, gActive, gInactive, gSelected
		}
		_, cActive, cInactive, _ := kit.AppMainSurfaces(t.Dark, p)
		return gSide, cActive, cInactive, gSelected
	}
	return kit.AppMainSurfaces(t.Dark, p)
}

func (a *app) agentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	_, _, tertiary := kit.PixelAccents(t.Dark, p)
	if a.material == 0 {
		if t.Dark {
			elevated := p.Canvas.Mix(ui.Hex("#ffffff"), 0.085)
			elevated.A = 255
			return kit.AgentSurfaceSpec{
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
		return kit.AgentSurfaceSpec{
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
		return kit.AgentSurfaceSpec{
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
	return kit.AgentSurfaceSpec{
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

func (a *app) isOverdriveMotion(c *ui.Context) bool {
	if a == nil || a.agentMotionDisabled(c) {
		return false
	}
	return kit.MotionMode(a.motion) == kit.MotionOverdrive
}

func (a *app) hd2dEnergyScale(c *ui.Context) float32 {
	if a == nil || a.agentMotionDisabled(c) {
		return 0
	}
	switch kit.MotionMode(a.motion) {
	case kit.MotionOverdrive:
		return kit.GoldenPhi
	case kit.MotionNatural:
		return 0.786
	default:
		return 1.0
	}
}
