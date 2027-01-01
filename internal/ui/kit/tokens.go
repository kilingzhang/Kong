// Active design doc: DESIGN.md (verified against uiMetrics and golden* by doc_hygiene_test.go).
package kit

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	GoldenPhi      float32 = 1.618034 // φ = (1 + √5) / 2
	GoldenInv      float32 = 0.618034 // φ⁻¹ = 1 / φ (61.8%)
	GoldenMinor    float32 = 0.381966 // φ⁻² = 1 - φ⁻¹ (38.2%)
	GoldenThird    float32 = 0.236068 // φ⁻³ = 2φ⁻¹ - 1 (23.6% — third-order golden sidebar ratio)
	GoldenFourth   float32 = 0.145898 // φ⁻⁴ (14.6%)
	GoldenSplitPct float32 = 61.8034  // 61.8% primary : 38.2% secondary split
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

	// Content inset inside a pane (21pt compact, 34pt comfortable).
	ContentInset float32

	// Controls: standard buttons 24pt, segmented controls 30pt (28pt inner).
	ControlHeight, SegmentedHeight, SegmentedInner float32

	// Settings chrome: category rows 32pt, search 30pt, card horizontal inset
	// 16pt, standard settings rows 42pt (see DESIGN.md §2.1).
	SettingsRowHeight, SettingsTitleRowHeight float32
	SettingsCardPadding, SettingsHeadingTop   float32
	SettingsHeadingGap, SettingsCategoryRow   float32
	SettingsSearchHeight                      float32
}

func Metrics(comfortable bool) UIMetrics {
	m := UIMetrics{
		SidebarWidth: 288, WindowRadius: 13, PaneRadius: 0, FloatingRadius: 13, TabRadius: 8,
		PaneGap: 0, RowRadius: 15, RowHeight: 30, PaneHeaderHeight: 36,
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
func AppMainSurfaces(dark bool, p Palette) (sidebar, active, inactive, selected s.Color) {
	white, black := s.Hex("#ffffff"), s.Hex("#000000")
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
		if p.Canvas == s.Hex("#191919") {
			inactive = s.Hex("#141414")
			selected = s.Hex("#2f2f2f")
		} else if p.Canvas == s.Hex("#10131e") {
			inactive = s.Hex("#0b0d15")
			selected = s.Hex("#1f2538")
		}
		return sidebar, p.Canvas, inactive, selected
	}
	inactive = p.Canvas.Mix(black, .078)
	selected = white
	if p.Canvas == s.Hex("#faf9f5") {
		inactive = s.Hex("#f0eee6")
		selected = s.Hex("#e8e6dc")
	} else if p.Canvas == s.Hex("#f6f7fb") {
		inactive = s.Hex("#e5e8f2")
		selected = s.Hex("#e0e3ef")
	}
	return sidebar, p.Canvas, inactive, selected
}

// ShellGlassBackdrop returns the translucent window wash painted over AppKit's
// behind-window VibrancyHUD material in the Glass style.
func ShellGlassBackdrop(p Palette) s.Color {
	return p.ShellTint
}

// GlassMainSurfaces returns the translucent surface steps of the Glass style over
// the shell's frosted backdrop.
func GlassMainSurfaces(dark bool, p Palette) (sidebar, active, inactive, selected s.Color) {
	white := s.Hex("#ffffff")
	if dark {
		activeLift := p.Text.Mix(white, .55)
		return s.Transparent, activeLift.Alpha(.032), s.RGBA(0, 0, 0, .105), s.RGBA(255, 255, 255, .02)
	}
	activeLift := p.Canvas.Mix(white, .65)
	inactiveShade := p.Text.Mix(p.SurfaceSubtle, .35)
	return s.Transparent, activeLift.Alpha(.38), inactiveShade.Alpha(.035), s.RGBA(0, 0, 0, .022)
}

// appSettingsSurfaces defines a clear tonal surface ladder for Settings:
// sidebar < content < card < elevated popup, with recessed control wells (track)
// and lifted active pills (segment).
func AppSettingsSurfaces(dark bool, p Palette) (sidebar, content, card, search, selected, track, segment, popup s.Color) {
	white, black := s.Hex("#ffffff"), s.Hex("#000000")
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
func SettingsSurfacesFor(t *ui.Theme) (sidebar, content, card, search, selected, track, segment, popup s.Color) {
	p := Colors(t.Dark)
	p.Canvas = t.Background
	return AppSettingsSurfaces(t.Dark, p)
}

type AgentSurfaceSpec struct {
	PopoverBg         s.Color
	PopoverBorder     s.Color
	RowHover          s.Color
	RowSelected       s.Color
	UserBubbleBg      s.Color
	SegmentTrackBg    s.Color
	SegmentActiveBg   s.Color
	SegmentActiveFg   s.Color
	ComposerFocusEdge s.Color
	SendDisabledBg    s.Color
	SendDisabledFg    s.Color
	HeaderHairline    s.Color
}

var PixelEaseOut = ui.CubicBezier(0.23, 1, 0.32, 1)

// pixelAccents returns Kong's three-hue Pixel accent triad
// (primary accent, secondary prism, tertiary highlight) from the active palette.
func PixelAccents(dark bool, p Palette) (primary, secondary, tertiary s.Color) {
	def := Colors(dark)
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

// uiPalette mirrors the semantic tokens every the reference app theme defines. Keeping
// the same names means a reference theme maps onto Kong without guessing which
// surface a color belongs to.
type Palette struct {
	Canvas, Pane, SurfaceRaised, SurfaceSubtle s.Color
	ShellTint, PaneTint, NavigationGlassTint   s.Color

	Text, Muted, Tertiary s.Color
	Accent                s.Color
	PixelSecondary        s.Color
	PixelTertiary         s.Color
	AccentContainer       s.Color
	AccentOnContainer     s.Color
	AccentOnSolid         s.Color
	Selection             s.Color
	SelectionForeground   s.Color

	Border, BorderStrong, Rim                  s.Color
	Selected, SelectedInactive, Hover, Pressed s.Color

	Danger, DangerContainer, DangerOnContainer    s.Color
	Success, SuccessContainer, SuccessOnContainer s.Color
	Warning, WarningContainer, WarningOnContainer s.Color
	Info, InfoContainer, InfoOnContainer          s.Color
}

// Colors returns the fallback palette matching Starlight Mist and Obsidian
// Dusk default themes, while preserving the reference app's measured translucent glass
// optics. Views ask for it many times a frame, so both palettes are built once.
func Colors(dark bool) Palette {
	if dark {
		return darkColors
	}
	return lightColors
}

var darkColors, lightColors = buildColors(true), buildColors(false)

func buildColors(dark bool) Palette {
	if dark {
		return Palette{
			Canvas: s.Hex("#10131e"), Pane: s.Hex("#131724"),
			SurfaceRaised: s.Hex("#1c2030"), SurfaceSubtle: s.Hex("#161a28"),
			ShellTint: s.RGBA(12, 14, 17, .48), PaneTint: s.RGBA(12, 14, 17, .35),
			NavigationGlassTint: s.RGBA(255, 255, 255, .06),
			Text:                s.Hex("#eef0f8"), Muted: s.Hex("#9ca3bd"), Tertiary: s.Hex("#6c738f"),
			Accent: s.Hex("#e07a5f"), PixelSecondary: s.Hex("#a78bfa"), PixelTertiary: s.Hex("#67e8f9"),
			AccentContainer:   s.Hex("#2b1e26"),
			AccentOnContainer: s.Hex("#f29a80"), AccentOnSolid: s.Hex("#ffffff"),
			Selection: s.Hex("#e07a5f"), SelectionForeground: s.Hex("#ffffff"),
			Border: s.Hex("#24293d"), BorderStrong: s.Hex("#343b57"), Rim: s.RGBA(255, 255, 255, .14),
			Selected: s.RGBA(255, 255, 255, .12), SelectedInactive: s.RGBA(255, 255, 255, .06),
			Hover: s.RGBA(255, 255, 255, .055), Pressed: s.RGBA(255, 255, 255, .095),
			Danger: s.Hex("#ef6b73"), DangerContainer: s.Hex("#351f28"), DangerOnContainer: s.Hex("#ef6b73"),
			Success: s.Hex("#5ec28f"), SuccessContainer: s.Hex("#1c2f2a"), SuccessOnContainer: s.Hex("#5ec28f"),
			Warning: s.Hex("#e5ad5b"), WarningContainer: s.Hex("#32291e"), WarningOnContainer: s.Hex("#e5ad5b"),
			Info: s.Hex("#5eb8f7"), InfoContainer: s.Hex("#1d2b3e"), InfoOnContainer: s.Hex("#5eb8f7"),
		}
	}
	return Palette{
		Canvas: s.Hex("#f6f7fb"), Pane: s.Hex("#ebedf6"),
		SurfaceRaised: s.Hex("#ffffff"), SurfaceSubtle: s.Hex("#eef0f7"),
		ShellTint: s.RGBA(251, 249, 253, .755), PaneTint: s.RGBA(247, 245, 251, .30),
		NavigationGlassTint: s.RGBA(255, 255, 255, .35),
		Text:                s.Hex("#171926"), Muted: s.Hex("#555970"), Tertiary: s.Hex("#82879e"),
		Accent: s.Hex("#cc5f43"), PixelSecondary: s.Hex("#7c4dff"), PixelTertiary: s.Hex("#2589bd"),
		AccentContainer:   s.Hex("#f8e4de"),
		AccentOnContainer: s.Hex("#b84e33"), AccentOnSolid: s.Hex("#ffffff"),
		Selection: s.Hex("#cc5f43"), SelectionForeground: s.Hex("#ffffff"),
		Border: s.Hex("#dfe2ee"), BorderStrong: s.Hex("#c6cbde"), Rim: s.RGBA(255, 255, 255, .85),
		Selected: s.RGBA(255, 255, 255, .66), SelectedInactive: s.RGBA(255, 255, 255, .32),
		Hover: s.RGBA(23, 25, 38, .045), Pressed: s.RGBA(23, 25, 38, .085),
		Danger: s.Hex("#cc4b56"), DangerContainer: s.Hex("#fae4e6"), DangerOnContainer: s.Hex("#cc4b56"),
		Success: s.Hex("#2f855a"), SuccessContainer: s.Hex("#e2f1ea"), SuccessOnContainer: s.Hex("#2f855a"),
		Warning: s.Hex("#b07822"), WarningContainer: s.Hex("#f6ecd8"), WarningOnContainer: s.Hex("#b07822"),
		Info: s.Hex("#3178c6"), InfoContainer: s.Hex("#e2ecf8"), InfoOnContainer: s.Hex("#3178c6"),
	}
}

// selectionCapsule is the fill of an active sidebar row in the Glass style.
// The reference app lights the capsule above the stepped sidebar in both schemes: a soft
// white lift in light mode with a brighter lower lip, and a subtle white glow
// at the top and bottom edges in dark mode.
func SelectionCapsule(dark bool) ui.LinearGradient {
	if dark {
		return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
			{Color: s.RGBA(255, 255, 255, .11), At: 0},
			{Color: s.RGBA(255, 255, 255, .04), At: .12},
			{Color: s.RGBA(255, 255, 255, .03), At: .25},
			{Color: s.RGBA(255, 255, 255, .03), At: .75},
			{Color: s.RGBA(255, 255, 255, .04), At: .88},
			{Color: s.RGBA(255, 255, 255, .11), At: 1},
		}}
	}
	return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
		{Color: s.RGBA(255, 255, 255, .86), At: 0},
		{Color: s.RGBA(255, 255, 255, .82), At: .25},
		{Color: s.RGBA(255, 255, 255, .88), At: .80},
		{Color: s.RGBA(255, 255, 255, .96), At: 1},
	}}
}

// selectionRim is the hairline around an active sidebar row. the reference app lights the
// top and bottom edges and darkens the sides in dark mode; in light mode a
// single even hairline surrounds the capsule.
func SelectionRim(dark bool) ui.LinearGradient {
	if dark {
		return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
			{Color: s.RGBA(255, 255, 255, .24), At: 0},
			{Color: s.RGBA(0, 0, 0, .70), At: .16},
			{Color: s.RGBA(0, 0, 0, .70), At: .84},
			{Color: s.RGBA(255, 255, 255, .24), At: 1},
		}}
	}
	return ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
		{Color: s.RGBA(15, 18, 30, .10), At: 0},
		{Color: s.RGBA(15, 18, 30, .10), At: 1},
	}}
}

// selectionRimWidth is the hairline of the active capsule. the reference app draws it a
// little heavier in dark mode, where it carries the top and bottom light.
func SelectionRimWidth(dark bool) float32 {
	if dark {
		return .75
	}
	return .5
}

// The chrome ladder over the glass material, solved from the reference app's captured
// tones through the display's curve. An unselected sidebar label and the
// sidebar action icons sit at a share of the theme's content color, the pane
// header actions at 31.5%, and the selected label, the session badge glyph
// and the pane header keep the content color whole, which is what keeps the
// chrome quiet next to the content without desaturating the theme.
const ChromeFaintAlpha = .315

// chromeMuted is the share an unselected sidebar label keeps. the reference app holds the
// dark window a little higher, where the light window's share would leave
// the labels too faint against the dark sidebar.
func ChromeMuted(dark bool) float32 {
	if dark {
		return .735
	}
	return .67
}

type MotionMode int

const (
	MotionSnappy    MotionMode = iota // 0
	MotionNatural                     // 1
	MotionOff                         // 2
	MotionOverdrive                   // 3
)

func MotionToSegmentIndex(mode MotionMode) int {
	switch mode {
	case MotionNatural:
		return 1
	case MotionOverdrive:
		return 2
	case MotionOff:
		return 3
	default:
		return 0
	}
}

func SegmentIndexToMotion(idx int) MotionMode {
	switch idx {
	case 1:
		return MotionNatural
	case 2:
		return MotionOverdrive
	case 3:
		return MotionOff
	default:
		return MotionSnappy
	}
}

// These are implementation approximations, not the reference app's internal spring constants.
func SidebarAnimation(mode MotionMode) ui.Animation {
	switch mode {
	case MotionNatural:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: .15, Precision: .0001}}
	case MotionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{Duration: 190 * time.Millisecond, Bounce: .20, Precision: .0001}}
	default:
		return ui.Animation{Duration: 220 * time.Millisecond, Ease: PixelEaseOut}
	}
}

// SidebarProgress is how far the session list, or the column of sides, is out,
// from 0 to 1.
func SidebarProgress(shown func() bool, mode MotionMode) *ui.Animated {
	still := mode == MotionOff || MotionDisabled(int(mode))
	return Moving(func() float32 { return BoolToFloat(shown()) }, SidebarAnimation(mode), still)
}
