package main

import (
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	goldenPhi      float32 = 1.618034 // φ = (1 + √5) / 2
	goldenInv      float32 = 0.618034 // φ⁻¹ = 1 / φ (61.8%)
	goldenMinor    float32 = 0.381966 // φ⁻² = 1 - φ⁻¹ (38.2%)
	goldenThird    float32 = 0.236068 // φ⁻³ = 2φ⁻¹ - 1 (23.6% — third-order golden sidebar ratio)
	goldenFourth   float32 = 0.145898 // φ⁻⁴ (14.6%)
	goldenSplitPct float32 = 61.8034  // 61.8% primary : 38.2% secondary split
)

// UIMetrics holds the geometry measured from the reference app. Values come from
// MaterialStyles and the live accessibility tree; the source table and
// adaptation notes are kept in the local research archive outside the
// repository.
type UIMetrics struct {
	// Window and pane geometry. Tiled panes meet edge to edge on a one
	// point divider, so the pane radius is zero; only floating layers
	// keep rounded corners. A sidebar row is a pill, so its radius is half
	// its height.
	SidebarWidth, WindowRadius, PaneRadius, FloatingRadius, TabRadius float32
	PaneGap, RowRadius, RowHeight, PaneHeaderHeight                   float32

	// Type scale. the reference app measures text by accessibility height: 21 for the
	// page title, 16 for labels and headings, 14 to 15 for secondary
	// lines, 13 for footnotes.
	FontSize, SmallFont, CaptionFont, PageTitleFont float32

	// Content inset inside a pane.
	ContentInset float32

	// Controls. the reference app keeps ordinary buttons at 24, a segmented control at
	// 30 with 28-high segments, and switches at 36 by 16.
	ControlHeight, SegmentedHeight, SegmentedInner float32

	// Settings chrome. The sidebar is 215 wide, category rows are 32
	// high, cards pad 10 horizontally, rows are 39 high, and a heading
	// sits 10 above its card and 30 below the last.
	SettingsRowHeight, SettingsTitleRowHeight float32
	SettingsCardPadding, SettingsHeadingTop   float32
	SettingsHeadingGap, SettingsCategoryRow   float32
	SettingsSearchHeight                      float32
}

func uiMetrics(comfortable bool) UIMetrics {
	m := UIMetrics{
		SidebarWidth: 288, WindowRadius: 13, PaneRadius: 0, FloatingRadius: 13, TabRadius: 8,
		PaneGap: 0, RowRadius: 15, RowHeight: 30, PaneHeaderHeight: 36,
		FontSize: 13, SmallFont: 12, CaptionFont: 11, PageTitleFont: 17,
		ContentInset:  21,
		ControlHeight: 24, SegmentedHeight: 30, SegmentedInner: 28,
		SettingsRowHeight: 42, SettingsTitleRowHeight: 52,
		SettingsCardPadding: 16, SettingsHeadingTop: 21,
		SettingsHeadingGap: 8, SettingsCategoryRow: 32,
		SettingsSearchHeight: 30,
	}
	if comfortable {
		m.ContentInset = 34
	}
	return m
}

// appMainSurfaces are the flat, edge-to-edge surfaces of the main window in
// the Classic style. Across both schemes the reference app establishes three distinct
// zones: the active pane is the brightest focal surface, the sidebar sits a
// clear step below it, and an inactive split pane steps further down.
func appMainSurfaces(dark bool, p uiPalette) (sidebar, active, inactive, selected ui.Color) {
	white, black := ui.Hex("#ffffff"), ui.Hex("#000000")
	sidebar = p.SurfaceSubtle
	if sidebar.A == 0 {
		if dark {
			sidebar = p.Canvas.Mix(black, .28)
		} else {
			sidebar = p.Canvas.Mix(black, .038)
		}
	}
	if dark {
		inactive = p.Canvas.Mix(black, .22)
		selected = p.Canvas.Mix(white, .10)
		if p.Canvas == ui.Hex("#191919") {
			inactive = ui.Hex("#141414")
			selected = ui.Hex("#2f2f2f")
		} else if p.Canvas == ui.Hex("#10131e") {
			inactive = ui.Hex("#0b0d15")
			selected = ui.Hex("#1f2538")
		}
		return sidebar, p.Canvas, inactive, selected
	}
	inactive = p.Canvas.Mix(black, .078)
	selected = white
	if p.Canvas == ui.Hex("#faf9f5") {
		inactive = ui.Hex("#f0eee6")
		selected = ui.Hex("#e8e6dc")
	} else if p.Canvas == ui.Hex("#f6f7fb") {
		inactive = ui.Hex("#e5e8f2")
		selected = ui.Hex("#e0e3ef")
	}
	return sidebar, p.Canvas, inactive, selected
}

// shellGlassBackdrop is the translucent window wash painted over AppKit's
// behind-window VibrancyHUD material in the Glass style (~75.5% light wash /
// ~48% dark wash), establishing the window base that the sidebar shows
// directly. When theme tinting is disabled, a neutral frost wash preserves
// the same luminance floor without muddying highlights.
func shellGlassBackdrop(dark bool, p uiPalette, tinted bool) ui.Color {
	if tinted {
		return p.ShellTint
	}
	if dark {
		return ui.RGBA(14, 15, 18, .48)
	}
	return ui.RGBA(252, 252, 254, .755)
}

// glassMainSurfaces are the translucent surface steps of the Glass style over
// the shell's frosted backdrop. Across both light and dark modes the reference app anchors
// the sidebar on the window base itself (zero extra fill), lifts the active
// pane one gentle step above it, and steps an inactive split pane softly
// below it, keeping transmission tightly coupled across regions so desktop
// wallpapers and fullscreen Split View retain the same calm contrast and
// theme hue.
func glassMainSurfaces(dark bool, p uiPalette, tinted bool) (sidebar, active, inactive, selected ui.Color) {
	white := ui.Hex("#ffffff")
	if dark {
		activeLift := white
		if tinted {
			activeLift = p.Text.Mix(white, .55)
		}
		return ui.Transparent, activeLift.Alpha(.032), ui.RGBA(0, 0, 0, .105), ui.RGBA(255, 255, 255, .02)
	}
	activeLift := ui.RGB(254, 254, 255)
	inactiveShade := ui.Hex("#787a84")
	if tinted {
		activeLift = p.Canvas.Mix(white, .65)
		inactiveShade = p.Text.Mix(p.SurfaceSubtle, .35)
	}
	return ui.Transparent, activeLift.Alpha(.38), inactiveShade.Alpha(.035), ui.RGBA(0, 0, 0, .022)
}

// splitDividerColor returns the 1pt boundary line between split panes,
// matching the reference app's subtle content-tinted glass hairline over the window base.
func (a *app) splitDividerColor(dark bool, p uiPalette) ui.Color {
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
func (a *app) sidebarEdgeColor(dark bool, p uiPalette) (ui.Color, float32) {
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
func (a *app) mainSurfaces(t *ui.Theme, p uiPalette) (sidebar, active, inactive, selected ui.Color) {
	if a.material == 0 {
		gSide, gActive, gInactive, gSelected := glassMainSurfaces(t.Dark, p, a.prefs.Interface.Tint)
		if a.prefs.Interface.GlassPanes {
			return gSide, gActive, gInactive, gSelected
		}
		_, cActive, cInactive, _ := appMainSurfaces(t.Dark, p)
		return gSide, cActive, cInactive, gSelected
	}
	return appMainSurfaces(t.Dark, p)
}

// appSettingsSurfaces defines a clear tonal surface ladder for Settings:
// sidebar < content < card < elevated popup, with recessed control wells (track)
// and lifted active pills (segment).
func appSettingsSurfaces(dark bool, p uiPalette) (sidebar, content, card, search, selected, track, segment, popup ui.Color) {
	white, black := ui.Hex("#ffffff"), ui.Hex("#000000")
	if dark {
		return p.Canvas.Mix(black, .18), p.Canvas, p.Canvas.Mix(white, .042),
			p.Canvas.Mix(white, .052), p.Canvas.Mix(white, .095), p.Canvas.Mix(black, .24),
			p.Canvas.Mix(white, .135), p.Canvas.Mix(white, .085)
	}
	track = p.Canvas.Mix(black, .068)
	return p.Canvas.Mix(black, .038), p.Canvas.Mix(black, .012), p.Canvas.Mix(white, .84),
		p.Canvas.Mix(white, .78), p.Canvas.Mix(black, .075), track,
		p.Canvas.Mix(white, .96), p.Canvas.Mix(white, .96)
}

// settingsSurfacesFor derives the settings ladder from the resolved theme so
// controls outside settingsView (segmented, switch, select) use the same
// measured surfaces even when a custom theme changes the canvas.
func settingsSurfacesFor(t *ui.Theme) (sidebar, content, card, search, selected, track, segment, popup ui.Color) {
	p := uiColors(t.Dark)
	p.Canvas = t.Background
	return appSettingsSurfaces(t.Dark, p)
}

type agentSurfaceSpec struct {
	PopoverBg         ui.Color
	PopoverBorder     ui.Color
	RowHover          ui.Color
	RowSelected       ui.Color
	UserBubbleBg      ui.Color
	SegmentTrackBg    ui.Color
	SegmentActiveBg   ui.Color
	SegmentActiveFg   ui.Color
	ComposerFocusEdge ui.Color
	SendDisabledBg    ui.Color
	SendDisabledFg    ui.Color
	HeaderHairline    ui.Color
}

var pixelEaseOut = ui.CubicBezier(0.23, 1, 0.32, 1)

// pixelAccents returns Kong's three-hue Pixel accent triad
// (primary accent, secondary prism, tertiary highlight) from the active palette.
func pixelAccents(dark bool, p uiPalette) (primary, secondary, tertiary ui.Color) {
	def := uiColors(dark)
	primary = p.Accent
	if primary.A == 0 {
		primary = def.Accent
	}
	secondary = p.PixelSecondary
	if secondary.A == 0 {
		secondary = def.PixelSecondary
	}
	tertiary = p.PixelTertiary
	if tertiary.A == 0 {
		tertiary = def.PixelTertiary
	}
	return primary, secondary, tertiary
}

func (a *app) agentSurfaces(t *ui.Theme, p uiPalette) agentSurfaceSpec {
	_, _, tertiary := pixelAccents(t.Dark, p)
	if a.material == 0 {
		if t.Dark {
			elevated := p.Canvas.Mix(ui.Hex("#ffffff"), 0.085)
			elevated.A = 255
			return agentSurfaceSpec{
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
		return agentSurfaceSpec{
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
		return agentSurfaceSpec{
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
	return agentSurfaceSpec{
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

// uiPalette mirrors the semantic tokens every the reference app theme defines. Keeping
// the same names means a reference theme maps onto Kong without guessing which
// surface a color belongs to.
type uiPalette struct {
	Canvas, Pane, SurfaceRaised, SurfaceSubtle ui.Color
	ShellTint, PaneTint, NavigationGlassTint   ui.Color

	Text, Muted, Tertiary ui.Color
	Accent                ui.Color
	PixelSecondary        ui.Color
	PixelTertiary         ui.Color
	AccentContainer       ui.Color
	AccentOnContainer     ui.Color
	AccentOnSolid         ui.Color
	Selection             ui.Color
	SelectionForeground   ui.Color

	Border, BorderStrong, Rim                  ui.Color
	Selected, SelectedInactive, Hover, Pressed ui.Color

	Danger, DangerContainer, DangerOnContainer    ui.Color
	Success, SuccessContainer, SuccessOnContainer ui.Color
	Warning, WarningContainer, WarningOnContainer ui.Color
	Info, InfoContainer, InfoOnContainer          ui.Color
}

// uiColors is the fallback palette matching Starlight Mist and Obsidian Dusk
// default themes, while preserving the reference app's measured translucent glass optics.
func uiColors(dark bool) uiPalette {
	if dark {
		return uiPalette{
			Canvas: ui.Hex("#10131e"), Pane: ui.Hex("#131724"),
			SurfaceRaised: ui.Hex("#1c2030"), SurfaceSubtle: ui.Hex("#161a28"),
			ShellTint: ui.RGBA(12, 14, 17, .48), PaneTint: ui.RGBA(12, 14, 17, .35),
			NavigationGlassTint: ui.RGBA(255, 255, 255, .06),
			Text:                ui.Hex("#eef0f8"), Muted: ui.Hex("#9ca3bd"), Tertiary: ui.Hex("#6c738f"),
			Accent: ui.Hex("#e07a5f"), PixelSecondary: ui.Hex("#a78bfa"), PixelTertiary: ui.Hex("#67e8f9"),
			AccentContainer:   ui.Hex("#2b1e26"),
			AccentOnContainer: ui.Hex("#f29a80"), AccentOnSolid: ui.Hex("#ffffff"),
			Selection: ui.Hex("#e07a5f"), SelectionForeground: ui.Hex("#ffffff"),
			Border: ui.Hex("#24293d"), BorderStrong: ui.Hex("#343b57"), Rim: ui.RGBA(255, 255, 255, .14),
			Selected: ui.RGBA(255, 255, 255, .12), SelectedInactive: ui.RGBA(255, 255, 255, .06),
			Hover: ui.RGBA(255, 255, 255, .055), Pressed: ui.RGBA(255, 255, 255, .095),
			Danger: ui.Hex("#ef6b73"), DangerContainer: ui.Hex("#351f28"), DangerOnContainer: ui.Hex("#ef6b73"),
			Success: ui.Hex("#5ec28f"), SuccessContainer: ui.Hex("#1c2f2a"), SuccessOnContainer: ui.Hex("#5ec28f"),
			Warning: ui.Hex("#e5ad5b"), WarningContainer: ui.Hex("#32291e"), WarningOnContainer: ui.Hex("#e5ad5b"),
			Info: ui.Hex("#5eb8f7"), InfoContainer: ui.Hex("#1d2b3e"), InfoOnContainer: ui.Hex("#5eb8f7"),
		}
	}
	return uiPalette{
		Canvas: ui.Hex("#f6f7fb"), Pane: ui.Hex("#ebedf6"),
		SurfaceRaised: ui.Hex("#ffffff"), SurfaceSubtle: ui.Hex("#eef0f7"),
		ShellTint: ui.RGBA(251, 249, 253, .755), PaneTint: ui.RGBA(247, 245, 251, .30),
		NavigationGlassTint: ui.RGBA(255, 255, 255, .35),
		Text:                ui.Hex("#171926"), Muted: ui.Hex("#555970"), Tertiary: ui.Hex("#82879e"),
		Accent: ui.Hex("#cc5f43"), PixelSecondary: ui.Hex("#7c4dff"), PixelTertiary: ui.Hex("#2589bd"),
		AccentContainer:   ui.Hex("#f8e4de"),
		AccentOnContainer: ui.Hex("#b84e33"), AccentOnSolid: ui.Hex("#ffffff"),
		Selection: ui.Hex("#cc5f43"), SelectionForeground: ui.Hex("#ffffff"),
		Border: ui.Hex("#dfe2ee"), BorderStrong: ui.Hex("#c6cbde"), Rim: ui.RGBA(255, 255, 255, .85),
		Selected: ui.RGBA(255, 255, 255, .66), SelectedInactive: ui.RGBA(255, 255, 255, .32),
		Hover: ui.RGBA(23, 25, 38, .045), Pressed: ui.RGBA(23, 25, 38, .085),
		Danger: ui.Hex("#cc4b56"), DangerContainer: ui.Hex("#fae4e6"), DangerOnContainer: ui.Hex("#cc4b56"),
		Success: ui.Hex("#2f855a"), SuccessContainer: ui.Hex("#e2f1ea"), SuccessOnContainer: ui.Hex("#2f855a"),
		Warning: ui.Hex("#b07822"), WarningContainer: ui.Hex("#f6ecd8"), WarningOnContainer: ui.Hex("#b07822"),
		Info: ui.Hex("#3178c6"), InfoContainer: ui.Hex("#e2ecf8"), InfoOnContainer: ui.Hex("#3178c6"),
	}
}

// selectionCapsule is the fill of an active sidebar row in the Glass style.
// The reference app lights the capsule above the stepped sidebar in both schemes: a soft
// white lift in light mode with a brighter lower lip, and a subtle white glow
// at the top and bottom edges in dark mode.
func selectionCapsule(dark bool) ui.LinearGradient {
	if dark {
		return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
			{Color: ui.RGBA(255, 255, 255, .11), At: 0},
			{Color: ui.RGBA(255, 255, 255, .04), At: .12},
			{Color: ui.RGBA(255, 255, 255, .03), At: .25},
			{Color: ui.RGBA(255, 255, 255, .03), At: .75},
			{Color: ui.RGBA(255, 255, 255, .04), At: .88},
			{Color: ui.RGBA(255, 255, 255, .11), At: 1},
		}}
	}
	return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
		{Color: ui.RGBA(255, 255, 255, .86), At: 0},
		{Color: ui.RGBA(255, 255, 255, .82), At: .25},
		{Color: ui.RGBA(255, 255, 255, .88), At: .80},
		{Color: ui.RGBA(255, 255, 255, .96), At: 1},
	}}
}

// selectionRim is the hairline around an active sidebar row. the reference app lights the
// top and bottom edges and darkens the sides in dark mode; in light mode a
// single even hairline surrounds the capsule.
func selectionRim(dark bool) ui.LinearGradient {
	if dark {
		return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
			{Color: ui.RGBA(255, 255, 255, .24), At: 0},
			{Color: ui.RGBA(0, 0, 0, .70), At: .16},
			{Color: ui.RGBA(0, 0, 0, .70), At: .84},
			{Color: ui.RGBA(255, 255, 255, .24), At: 1},
		}}
	}
	return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
		{Color: ui.RGBA(15, 18, 30, .10), At: 0},
		{Color: ui.RGBA(15, 18, 30, .10), At: 1},
	}}
}

// selectionRimWidth is the hairline of the active capsule. the reference app draws it a
// little heavier in dark mode, where it carries the top and bottom light.
func selectionRimWidth(dark bool) float32 {
	if dark {
		return .75
	}
	return .5
}

// tabBadgeFrameFace is the outer plate of the terminal badge in front of a
// session row. the reference app builds the badge from two nested plates: this frame holds
// a lit band at its top edge, then falls into a dark bezel. In light mode the
// frame is a near-white sheet.
func tabBadgeFrameFace(dark bool) ui.LinearGradient {
	if dark {
		return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
			{Color: ui.Hex("#4a4b50"), At: 0},
			{Color: ui.Hex("#4a4b50"), At: .06},
			{Color: ui.Hex("#26272c"), At: .1},
			{Color: ui.Hex("#202125"), At: .32},
			{Color: ui.Hex("#202125"), At: .86},
			{Color: ui.Hex("#26272b"), At: 1},
		}}
	}
	return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
		{Color: ui.Hex("#faf8fd"), At: 0},
		{Color: ui.Hex("#faf8fd"), At: 1},
	}}
}

// tabBadgeFrameRim outlines the outer plate. The dark frame is cut by a dark
// line along the top, which is what separates the lit band from the row, and
// takes a faint light line along the bottom. The light frame takes an even
// hairline.
func tabBadgeFrameRim(dark bool) ui.LinearGradient {
	if dark {
		return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
			{Color: ui.RGBA(0, 0, 0, .38), At: 0},
			{Color: ui.RGBA(0, 0, 0, .12), At: .18},
			{Color: ui.RGBA(0, 0, 0, .12), At: .82},
			{Color: ui.RGBA(255, 255, 255, .07), At: 1},
		}}
	}
	return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
		{Color: ui.RGBA(0, 0, 0, .21), At: 0},
		{Color: ui.RGBA(0, 0, 0, .21), At: 1},
	}}
}

// tabBadgeFace is the inset plate of the badge. the reference app gives it a near-black
// glossy face in dark mode that catches light along the top edge; in light
// mode the face is a faintly lavender sheet, a touch deeper than the frame.
func tabBadgeFace(dark bool) ui.LinearGradient {
	if dark {
		return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
			{Color: ui.Hex("#3d3e43"), At: 0},
			{Color: ui.Hex("#24252b"), At: .28},
			{Color: ui.Hex("#15161b"), At: .58},
			{Color: ui.Hex("#15161b"), At: .88},
			{Color: ui.Hex("#1a1b20"), At: 1},
		}}
	}
	return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
		{Color: ui.Hex("#f6f3fa"), At: 0},
		{Color: ui.Hex("#f6f3fa"), At: 1},
	}}
}

// tabBadgeInnerRim is the bevel between the frame and the inset face. It is
// the brightest line of the badge in dark mode.
func tabBadgeInnerRim(dark bool) ui.LinearGradient {
	if dark {
		return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
			{Color: ui.RGBA(255, 255, 255, .18), At: 0},
			{Color: ui.RGBA(255, 255, 255, .09), At: .22},
			{Color: ui.RGBA(255, 255, 255, .05), At: .8},
			{Color: ui.RGBA(255, 255, 255, .10), At: 1},
		}}
	}
	return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
		{Color: ui.RGBA(0, 0, 0, .145), At: 0},
		{Color: ui.RGBA(0, 0, 0, .145), At: 1},
	}}
}

// tabLabelColor is the label tone of an unselected tab. the reference app keeps these
// labels bright in dark mode, where the muted tone reads too faint, and
// muted in light mode.
func tabLabelColor(dark bool, p uiPalette) ui.Color {
	if dark {
		return p.Text.Mix(p.Muted, .42)
	}
	return p.Muted
}

// The chrome ladder over the glass material, solved from the reference app's captured
// tones through the display's curve. An unselected sidebar label and the
// sidebar action icons sit at a share of the theme's content color, the pane
// header actions at 31.5%, and the selected label, the session badge glyph
// and the pane header keep the content color whole, which is what keeps the
// chrome quiet next to the content without desaturating the theme.
const chromeFaintAlpha = .315

// chromeMuted is the share an unselected sidebar label keeps. the reference app holds the
// dark window a little higher, where the light window's share would leave
// the labels too faint against the dark sidebar.
func chromeMuted(dark bool) float32 {
	if dark {
		return .735
	}
	return .67
}

type motionMode int

const (
	motionSnappy    motionMode = iota // 0
	motionNatural                     // 1
	motionOff                         // 2
	motionOverdrive                   // 3
)

func motionToSegmentIndex(mode motionMode) int {
	switch mode {
	case motionNatural:
		return 1
	case motionOverdrive:
		return 2
	case motionOff:
		return 3
	default:
		return 0
	}
}

func segmentIndexToMotion(idx int) motionMode {
	switch idx {
	case 1:
		return motionNatural
	case 2:
		return motionOverdrive
	case 3:
		return motionOff
	default:
		return motionSnappy
	}
}

func (a *app) isOverdriveMotion(c *ui.Context) bool {
	if a == nil || a.agentMotionDisabled(c) {
		return false
	}
	return motionMode(a.motion) == motionOverdrive
}

func (a *app) hd2dEnergyScale(c *ui.Context) float32 {
	if a == nil || a.agentMotionDisabled(c) {
		return 0
	}
	switch motionMode(a.motion) {
	case motionOverdrive:
		return goldenPhi
	case motionNatural:
		return 0.786
	default:
		return 1.0
	}
}

// These are implementation approximations, not the reference app's internal spring constants.
func sidebarAnimation(mode motionMode) ui.Animation {
	switch mode {
	case motionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: .15, Precision: .0001}}
	case motionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 190 * time.Millisecond, Bounce: .20, Precision: .0001}}
	default:
		return ui.Animation{Duration: 220 * time.Millisecond, Ease: pixelEaseOut}
	}
}

func sidebarProgress(e ui.Element, target float32, mode motionMode, reduced bool) float32 {
	if mode == motionOff || reduced {
		return e.Jump("sidebar", target)
	}
	return e.AnimateTo("sidebar", target, sidebarAnimation(mode))
}
