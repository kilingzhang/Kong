package main

import (
	"embed"
	"sync"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
)

// The reference app draws its interface with SF Symbols, plus twelve custom symbols that
// Apple does not ship. The custom symbols were recovered from the reference app's asset
// catalog and flattened to currentColor fills by script/build-ui-icons.py.
//
//go:embed resources/ui/icons/*.svg
var uiIconFiles embed.FS

var uiIconCache sync.Map

func uiSVG(name string) *ui.SVG {
	if cached, ok := uiIconCache.Load(name); ok {
		return cached.(*ui.SVG)
	}
	data, err := uiIconFiles.ReadFile("resources/ui/icons/" + name)
	if err != nil {
		panic("ui icon: " + err.Error())
	}
	svg := ui.MustParseSVG(data)
	uiIconCache.Store(name, svg)
	return svg
}

// iconRef is one glyph in the reference app's icon language: a system symbol where the
// system has one, and a recovered custom symbol where it does not.
type iconRef struct {
	symbol       string
	svg          *ui.SVG
	weight       sfsymbols.Weight
	actionSize   float32
	actionWeight sfsymbols.Weight
}

// drawView renders an iconRef with an optional stroke weight and Natural optical sizing.
func (i iconRef) drawView(c *ui.Context, size float32, color ui.Color, w sfsymbols.Weight, natural bool) ui.Element {
	if i.symbol == "" {
		s := size
		if natural {
			s *= symbolInkRatio
		}
		return ui.Image(c, i.svg).Size(s, s).TextColor(color)
	}
	s := sfsymbols.Symbol(c, i.symbol).Size(size).Color(color)
	if natural {
		s = s.Natural()
	}
	if w != 0 {
		s = s.Weight(w)
	}
	if i.svg != nil {
		s = s.Fallback(i.svg)
	}
	return s.Element
}

// uiIconSize is the one size every functional UI icon draws at across the
// app: the same 16 DIP box the sidebar footer's appearance, creation, and
// settings glyphs use.
const uiIconSize float32 = 16

// standardView draws a functional icon at the app-wide standard size with
// natural optical sizing, so buttons, rows, headers, menus, chips, and the
// empty/loading marks all share the sidebar footer's glyph size, stroke
// weight, and cap height. Only composition glyphs etched into a fixed
// plate, such as the terminal tab badge face, draw at their own size.
func (i iconRef) standardView(c *ui.Context, color ui.Color) ui.Element {
	return i.drawView(c, uiIconSize, color, i.weight, true)
}

// view draws a composition glyph at size DIPs in color, for artwork etched
// into a fixed plate such as the terminal tab badge face. Functional icons
// draw through standardView instead.
func (i iconRef) view(c *ui.Context, size float32, color ui.Color) ui.Element {
	return i.drawView(c, size, color, i.weight, false)
}

// actionIconBox is the box of a pane header action's glyph, in DIPs. It is
// the same standard box every other functional icon draws at.
const actionIconBox float32 = uiIconSize

// symbolInkRatio is the share of its box an SF Symbol's widest span takes:
// the sfsymbols plugin fits a glyph inside 85% of its box, while the
// recovered custom symbols fill theirs edge to edge. Custom symbols draw at
// 85% of actionIconBox, while action SF Symbols draw at their Natural Regular
// balance (with optional per-icon overrides for tall vertical glyphs) so
// every glyph in a row of actions shares one optical height and stroke weight.
const symbolInkRatio float32 = 0.85

// actionView draws the glyph as a header action, at that shared optical
// size.
func (i iconRef) actionView(c *ui.Context, color ui.Color) ui.Element {
	size := actionIconBox
	if i.actionSize > 0 {
		size = i.actionSize
	}
	return i.drawView(c, size, color, i.actionWeight, true)
}

// tabBadge draws the small terminal badge the reference app places in front of a session
// row. the reference app builds it as two nested plates: an outer frame with a lit band at
// its top edge, and an inset face with its own bevel and a glossy top
// gradient, with the shell glyph centered inside.
func tabBadge(c *ui.Context, dark bool, glyph iconRef, color ui.Color) ui.Element {
	// The frame shows as a two point band around the inset plate, which is
	// where the reference app's bevel bands and its inner hairline sit.
	b := ui.Box(c).Size(21, 19).Shrink(0).Radius(5.5).Padding(1.5, 1, 1.5, 1).
		LinearGradient(tabBadgeFrameFace(dark)).
		BorderLinearGradient(tabBadgeFrameRim(dark)).Border(.5, ui.Color{})
	b.Children(func() {
		face := ui.Box(c).Size(18, 15).Radius(4).Center().
			LinearGradient(tabBadgeFace(dark)).
			BorderLinearGradient(tabBadgeInnerRim(dark)).Border(.5, ui.Color{})
		face.Children(func() { glyph.view(c, 10.5, color) })
	})
	return b
}

var (
	workspaceIcon = iconRef{
		symbol: "rectangle.grid.2x2",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.25" y="2.25" width="4.75" height="4.75" rx="1"/>` +
				`<rect x="9" y="2.25" width="4.75" height="4.75" rx="1"/>` +
				`<rect x="2.25" y="9" width="4.75" height="4.75" rx="1"/>` +
				`<rect x="9" y="9" width="4.75" height="4.75" rx="1"/>` +
				`</svg>`,
		)),
	}
	appearanceIcon = iconRef{
		symbol: "circle.lefthalf.filled",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35">` +
				`<circle cx="8" cy="8" r="5.75"/>` +
				`<path d="M8 2.25A5.75 5.75 0 0 0 8 13.75Z" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	newTabIcon = iconRef{
		symbol: "plus",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round">` +
				`<path d="M8 3v10M3 8h10"/>` +
				`</svg>`,
		)),
	}
	sidebarIcon = iconRef{
		symbol: "sidebar.leading",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="2.5" width="12.5" height="11" rx="2"/>` +
				`<path d="M6 2.5v11"/>` +
				`</svg>`,
		)),
	}
	searchIcon = iconRef{
		symbol: "magnifyingglass",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round">` +
				`<circle cx="7" cy="7" r="4.5"/><path d="m10.4 10.4 3.35 3.35"/>` +
				`</svg>`,
		)),
	}
	backIcon = iconRef{
		symbol: "chevron.backward",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M10 3.25 5.25 8 10 12.75"/>` +
				`</svg>`,
		)),
	}
	forwardIcon = iconRef{
		symbol: "chevron.forward",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6 3.25 10.75 8 6 12.75"/>` +
				`</svg>`,
		)),
	}
	settingsIcon = iconRef{
		symbol: "gearshape",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.2" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.32 3.93Q6.61 3.85 6.89 3.69L7.13 2.20Q8.00 2.00 8.87 2.20L9.11 3.69Q9.39 3.85 9.68 3.93Q9.95 4.08 10.26 4.17L11.49 3.29Q12.24 3.76 12.71 4.51L11.83 5.74Q11.92 6.05 12.07 6.32Q12.15 6.61 12.31 6.89L13.80 7.13Q14.00 8.00 13.80 8.87L12.31 9.11Q12.15 9.39 12.07 9.68Q11.92 9.95 11.83 10.26L12.71 11.49Q12.24 12.24 11.49 12.71L10.26 11.83Q9.95 11.92 9.68 12.07Q9.39 12.15 9.11 12.31L8.87 13.80Q8.00 14.00 7.13 13.80L6.89 12.31Q6.61 12.15 6.32 12.07Q6.05 11.92 5.74 11.83L4.51 12.71Q3.76 12.24 3.29 11.49L4.17 10.26Q4.08 9.95 3.93 9.68Q3.85 9.39 3.69 9.11L2.20 8.87Q2.00 8.00 2.20 7.13L3.69 6.89Q3.85 6.61 3.93 6.32Q4.08 6.05 4.17 5.74L3.29 4.51Q3.76 3.76 4.51 3.29L5.74 4.17Q6.05 4.08 6.32 3.93Z"/>` +
				`<circle cx="8" cy="8" r="1.75"/>` +
				`</svg>`,
		)),
	}
	feedbackIcon   = iconRef{
		symbol: "exclamationmark.bubble",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 3.75A1.75 1.75 0 0 1 4.25 2h7.5A1.75 1.75 0 0 1 13.5 3.75v6A1.75 1.75 0 0 1 11.75 11.5H6.4L3.4 14v-2.5h-.15A1.75 1.75 0 0 1 2.5 9.75v-6Z"/>` +
				`<path d="M8 4.8v2.7"/>` +
				`<circle cx="8" cy="9.45" r="0.6" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}

	terminalIcon        = iconRef{svg: uiSVG("shell.svg"), actionSize: 12.6}
	codexBrandIcon       = brandIcon("codex.svg")
	claudeCodeBrandIcon  = brandIcon("claudecode.svg")
	antigravityBrandIcon = brandIcon("antigravity.svg")
	grokBrandIcon        = brandIcon("grok.svg")
	cursorBrandIcon      = brandIcon("cursor.svg")
	openCodeBrandIcon    = brandIcon("opencode.svg")
	piBrandIcon          = brandIcon("pi.svg")
	kimiBrandIcon        = brandIcon("kimi.svg")
	museBrandIcon        = brandIcon("muse.svg")
	usageIcon           = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round">` +
				`<path d="M2.15 14.3V9.2M8 14.3V1.7M13.85 14.3V5.6"/>` +
				`</svg>`,
		)),
	}
	shortcutIcon        = iconRef{svg: uiSVG("keys-shortcuts.svg")}
	globeIcon           = iconRef{
		symbol: "globe",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="5.75"/>` +
				`<ellipse cx="8" cy="8" rx="2.55" ry="5.75"/>` +
				`<path d="M2.45 8h11.1"/>` +
				`</svg>`,
		)),
	}
	themeIcon       = iconRef{svg: uiSVG("paintpalette-gearshape.svg")}
	newThemeIcon    = iconRef{svg: uiSVG("paintpalette-plus.svg")}
	systemIcon      = iconRef{svg: uiSVG("systemsettings.svg")}
	splitHorizontal = iconRef{svg: uiSVG("split-horizontal.svg")}
	splitVertical   = iconRef{svg: uiSVG("split-vertical.svg")}
	layerFloating   = iconRef{svg: uiSVG("layer-floating.svg")}
	layerTiled      = iconRef{svg: uiSVG("layer-tiled.svg")}
	closeCapsule    = iconRef{svg: uiSVG("close-capsule.svg")}

	minimizeIcon = iconRef{
		symbol: "minus",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round">` +
				`<path d="M3.25 8h9.5"/>` +
				`</svg>`,
		)),
	}
	swapIcon = iconRef{
		symbol:       "arrow.left.arrow.right",
		weight:       sfsymbols.Medium,
		actionSize:   14,
		actionWeight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 5.25h10.5M10.5 2.75l2.5 2.5-2.5 2.5M13.5 10.75H3M5.5 8.25 3 10.75l2.5 2.5"/>` +
				`</svg>`,
		)),
	}
	zoomIcon = iconRef{
		symbol: "arrow.up.left.and.arrow.down.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M9.5 2.5h4v4M13.5 2.5 9.25 6.75M6.5 13.5h-4v-4M2.5 13.5l4.25-4.25"/>` +
				`</svg>`,
		)),
	}
	unzoomIcon = iconRef{
		symbol: "arrow.down.right.and.arrow.up.left",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 6.5h4v-4M6.5 6.5 2.25 2.25M13.5 9.5h-4v4M9.5 9.5l4.25 4.25"/>` +
				`</svg>`,
		)),
	}
	closeIcon = iconRef{
		symbol: "xmark",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round">` +
				`<path d="M4 4l8 8M12 4l-8 8"/>` +
				`</svg>`,
		)),
	}
	tabCloseIcon = iconRef{
		symbol: "xmark",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round">` +
				`<path d="M4 4l8 8M12 4l-8 8"/>` +
				`</svg>`,
		)),
	}
	infoIcon = iconRef{
		symbol: "info.circle",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<circle cx="8" cy="8" r="5.75"/><path d="M8 7.4v3.2"/><circle cx="8" cy="5.2" r="0.65" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	chevronUpDown = iconRef{
		symbol: "chevron.up.chevron.down",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.25 6.25 8 3.5l2.75 2.75M5.25 9.75 8 12.5l2.75-2.75"/>` +
				`</svg>`,
		)),
	}

	addIcon = iconRef{
		symbol: "plus.circle",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<circle cx="8" cy="8" r="5.75"/><path d="M8 5.25v5.5M5.25 8h5.5"/>` +
				`</svg>`,
		)),
	}
	checkIcon = iconRef{
		symbol: "checkmark",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.4 8.3l3 3.1 6.2-6.6"/>` +
				`</svg>`,
		)),
	}
	quoteIcon = iconRef{
		symbol: "quote.opening",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.4 4.5C4.1 5.2 3.1 7 3.1 9.1v2.4h4V7.7H3.3m9.1-3.2C10.1 5.2 9.1 7 9.1 9.1v2.4h4V7.7H9.3"/>` +
				`</svg>`,
		)),
	}
	playIcon = iconRef{
		symbol: "play.fill",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<path d="M4.2 3.1a.8.8 0 0 1 1.2-.68l7.6 4.9a.8.8 0 0 1 0 1.36l-7.6 4.9A.8.8 0 0 1 4.2 12.9V3.1z"/>` +
				`</svg>`,
		)),
	}
	speakerQuietIcon = iconRef{
		symbol: "speaker.fill",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<path d="M3.5 6.25h2.4l3.35-2.75v9L5.9 9.75H3.5a.75.75 0 0 1-.75-.75V7a.75.75 0 0 1 .75-.75z"/>` +
				`</svg>`,
		)),
	}
	speakerLoudIcon = iconRef{
		symbol: "speaker.wave.3.fill",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.25 6.25h2.25l3-2.5v8.5l-3-2.5H2.25v-3.5z" fill="currentColor" stroke="none"/>` +
				`<path d="M9.75 5.8a3.2 3.2 0 0 1 0 4.4M11.75 4.1a5.6 5.6 0 0 1 0 7.8M13.6 2.75a7.5 7.5 0 0 1 0 10.5"/>` +
				`</svg>`,
		)),
	}
	speakerMutedIcon = iconRef{
		symbol: "speaker.slash.fill",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.25 6.25h2.25l3-2.5v8.5l-3-2.5H2.25v-3.5z" fill="currentColor" stroke="none"/>` +
				`<path d="M10.25 5.75l3.75 4.5M14 5.75l-3.75 4.5"/>` +
				`</svg>`,
		)),
	}
	statusWorkingIcon = iconRef{
		symbol: "progress.indicator",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round">` +
				`<path d="M8 2.25v2.1M8 11.65v2.1M2.25 8h2.1M11.65 8h2.1M3.9 3.9l1.5 1.5M10.6 10.6l1.5 1.5M12.1 3.9l-1.5 1.5M5.4 10.6l-1.5 1.5"/>` +
				`</svg>`,
		)),
	}
	statusBlockedIcon = iconRef{
		symbol: "hand.raised.fill",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.75 8.5V4.25a.9.9 0 0 1 1.8 0V7.5M6.55 7.5V3.1a.9.9 0 0 1 1.8 0V7.5M8.35 7.5V3.6a.9.9 0 0 1 1.8 0v4.1M10.15 7.7V5.1a.9.9 0 0 1 1.8 0v4.4a4.25 4.25 0 0 1-4.25 4.25h-.6a3.8 3.8 0 0 1-3.35-2L2.4 9.5a.95.95 0 0 1 1.55-1.05l.8.85"/>` +
				`</svg>`,
		)),
	}
	statusErrorIcon = iconRef{
		symbol: "exclamationmark.triangle.fill",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 2.4 14 13H2L8 2.4z"/><path d="M8 6.4v2.9"/><circle cx="8" cy="11.2" r="0.6" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	statusDoneIcon = iconRef{
		symbol: "checkmark.circle.fill",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="5.75"/><path d="M5.4 8.2l1.8 1.9 3.6-3.9"/>` +
				`</svg>`,
		)),
	}
	copyIcon          = iconRef{
		symbol:     "square.on.square",
		weight:     sfsymbols.Medium,
		actionSize: 14,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="5.25" y="5.25" width="7.5" height="7.5" rx="1.6"/>` +
				`<path d="M10.75 3.6A1.35 1.35 0 0 0 9.4 2.25H3.85a1.6 1.6 0 0 0-1.6 1.6V9.4a1.35 1.35 0 0 0 1.35 1.35"/>` +
				`</svg>`,
		)),
	}
	copiedIcon = iconRef{
		symbol: "checkmark",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.4 8.3l3 3.1 6.2-6.6"/>` +
				`</svg>`,
		)),
	}
	tailnetIcon = iconRef{
		symbol: "point.3.connected.trianglepath.dotted",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35">` +
				`<circle cx="8" cy="3.25" r="1.4"/><circle cx="3.25" cy="12" r="1.4"/><circle cx="12.75" cy="12" r="1.4"/>` +
				`<path d="M7.1 4.4 4.1 10.7M8.9 4.4l3 6.3M4.65 12h6.7"/>` +
				`</svg>`,
		)),
	}

	fileDocIcon = iconRef{
		symbol: "doc.text",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.25 2.25h4.9l2.6 2.6v8.9a1 1 0 0 1-1 1h-6.5a1 1 0 0 1-1-1v-10.5a1 1 0 0 1 1-1z"/>` +
				`<path d="M9.15 2.25v2.6h2.6M5.5 7.5h5M5.5 10h3.6"/>` +
				`</svg>`,
		)),
	}
	fileCodeIcon = iconRef{
		symbol: "chevron.left.forwardslash.chevron.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.2 4.5 2.1 8l3.1 3.5M10.8 4.5 13.9 8l-3.1 3.5M9.1 3.2 6.9 12.8"/>` +
				`</svg>`,
		)),
	}
	creationIcon = iconRef{
		symbol: "wand.and.stars",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 13.5 11.2 4.8l1 1-8.7 8.7zM9.8 3.2V1.9M12.8 6.2h1.3M6.8 3.2l-.8-.8M12.6 3.4l.8-.8"/>` +
				`</svg>`,
		)),
	}
	fileImageIcon = iconRef{
		symbol: "photo",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2.75" width="12" height="10.5" rx="1.8"/><circle cx="5.5" cy="6" r="1"/><path d="m2.5 11.5 3.3-3.1 2.4 2.3 1.7-1.5 3.6 2.8"/>` +
				`</svg>`,
		)),
	}
	fileVideoIcon = iconRef{
		symbol: "film",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2.5" width="12" height="11" rx="1.75"/><path d="M5 2.5v11M11 2.5v11M2 8h12M2 5.25h3M11 5.25h3M2 10.75h3M11 10.75h3"/>` +
				`</svg>`,
		)),
	}
	fileTableIcon = iconRef{
		symbol: "tablecells",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35">` +
				`<rect x="2" y="2.75" width="12" height="10.5" rx="1.6"/><path d="M2 6.25h12M2 9.75h12M6 6.25v7M10 6.25v7"/>` +
				`</svg>`,
		)),
	}
	fileHTMLIcon = iconRef{
		symbol: "globe",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35">` +
				`<circle cx="8" cy="8" r="5.75"/><ellipse cx="8" cy="8" rx="2.55" ry="5.75"/><path d="M2.45 8h11.1"/>` +
				`</svg>`,
		)),
	}
	filePDFIcon = iconRef{
		symbol: "doc.richtext",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.25 2.25h4.9l2.6 2.6v8.9a1 1 0 0 1-1 1h-6.5a1 1 0 0 1-1-1v-10.5a1 1 0 0 1 1-1z"/><path d="M9.15 2.25v2.6h2.6M5.5 8h5M5.5 10.5h3.5"/>` +
				`</svg>`,
		)),
	}
	skillIcon = iconRef{
		symbol: "sparkles",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 2l1.4 3.6L13 7l-3.6 1.4L8 12l-1.4-3.6L3 7l3.6-1.4L8 2z"/><path d="M12.75 11.25l.5 1.25 1.25.5-1.25.5-.5 1.25-.5-1.25-1.25-.5 1.25-.5.5-1.25z"/>` +
				`</svg>`,
		)),
	}
	contextIcon = iconRef{
		symbol: "brain.head.profile",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.25 2.75a2.5 2.5 0 0 0-2.5 2.5v.4a2 2 0 0 0-1.5 1.95 2 2 0 0 0 1.25 1.85v1.3a2.25 2.25 0 0 0 2.25 2.25H8V2.75z"/>` +
				`<path d="M9.75 2.75a2.5 2.5 0 0 1 2.5 2.5v.4a2 2 0 0 1 1.5 1.95 2 2 0 0 1-1.25 1.85v1.3A2.25 2.25 0 0 1 10.25 13H8V2.75z"/>` +
				`</svg>`,
		)),
	}
	diagramIcon = iconRef{
		symbol: "chart.xyaxis.line",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 2.75v10.5h11"/><path d="m4.75 10.25 2.6-3.1 2.3 1.75 3.1-4.15"/>` +
				`</svg>`,
		)),
	}
	gitIcon = iconRef{
		symbol: "arrow.triangle.branch",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="4.75" cy="3.5" r="1.45"/><circle cx="4.75" cy="12.5" r="1.45"/><circle cx="11.25" cy="6" r="1.45"/>` +
				`<path d="M4.75 5v6M11.25 7.5A3.25 3.25 0 0 1 8 10.75H4.75"/>` +
				`</svg>`,
		)),
	}
	copyContextIcon = iconRef{
		symbol: "doc.on.clipboard",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="3" y="3" width="10" height="11.25" rx="1.75"/>` +
				`<path d="M6 3V2.25A.75.75 0 0 1 6.75 1.5h2.5a.75.75 0 0 1 .75.75V3M5.75 7.5h4.5M5.75 10.5h3"/>` +
				`</svg>`,
		)),
	}
	jsonlIcon = iconRef{
		symbol: "list.bullet.rectangle",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<rect x="2" y="2.75" width="12" height="10.5" rx="1.75"/><path d="M4.75 6h.01M7 6h4.25M4.75 8.5h.01M7 8.5h4.25M4.75 11h.01M7 11h3"/>` +
				`</svg>`,
		)),
	}
	wireInspectorIcon = iconRef{
		symbol: "waveform.path.ecg",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M1.75 8.5h2.7l1.55-4.3 2.15 7.4 1.75-4.4 1.15 1.3h3.2"/>` +
				`</svg>`,
		)),
	}
	notebookIcon = iconRef{
		symbol: "book.closed",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.5 2.5h8.25a1.5 1.5 0 0 1 1.5 1.5v8.5a1.5 1.5 0 0 1-1.5 1.5H3.5a1 1 0 0 1-1-1V3.5a1 1 0 0 1 1-1z"/>` +
				`<path d="M5.5 2.5v11.5"/>` +
				`</svg>`,
		)),
	}
	patchIcon = iconRef{
		symbol: "plus.forwardslash.minus",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<path d="M4.5 2.75v3.5M2.75 4.5h3.5M12.5 3.25 3.5 12.75M9.5 11.5h3.75"/>` +
				`</svg>`,
		)),
	}
	sqliteIcon = iconRef{
		symbol: "cylinder",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35">` +
				`<ellipse cx="8" cy="4" rx="4.75" ry="1.85"/><path d="M3.25 4v8c0 1.02 2.13 1.85 4.75 1.85s4.75-.83 4.75-1.85V4"/>` +
				`<path d="M3.25 8c0 1.02 2.13 1.85 4.75 1.85s4.75-.83 4.75-1.85"/>` +
				`</svg>`,
		)),
	}
	configIcon = iconRef{
		symbol: "curlybraces",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.5 2.75a1.5 1.5 0 0 0-1.5 1.5v2.3A1.45 1.45 0 0 1 2.75 8 1.45 1.45 0 0 1 4 9.45v2.3a1.5 1.5 0 0 0 1.5 1.5"/>` +
				`<path d="M10.5 2.75a1.5 1.5 0 0 1 1.5 1.5v2.3A1.45 1.45 0 0 0 13.25 8 1.45 1.45 0 0 0 12 9.45v2.3a1.5 1.5 0 0 1-1.5 1.5"/>` +
				`</svg>`,
		)),
	}
	envIcon = iconRef{
		symbol: "key.fill",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="5.25" cy="9.5" r="2.75"/><path d="m7.3 7.5 5.7-5.7M11 3.8l1.6 1.6M9.4 5.4l1.4 1.4"/>` +
				`</svg>`,
		)),
	}
	explorerIcon = iconRef{
		symbol: "list.bullet.indent",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<path d="M2.5 4.2h11M2.5 8h.01M5 8h8.5M2.5 11.8h.01M5 11.8h6.5"/>` +
				`</svg>`,
		)),
	}
	eyeIcon = iconRef{
		symbol: "eye",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M1.75 8s2.5-4.25 6.25-4.25S14.25 8 14.25 8s-2.5 4.25-6.25 4.25S1.75 8 1.75 8z"/><circle cx="8" cy="8" r="1.85"/>` +
				`</svg>`,
		)),
	}
	eyeSlashIcon = iconRef{
		symbol: "eye.slash",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.2 2.2 13.8 13.8M6.5 6.6a1.9 1.9 0 0 0 2.9 2.9M1.75 8c1.1-1.9 2.75-3.25 4.65-3.9M14.25 8c-.9 1.55-2.1 2.75-3.55 3.5"/>` +
				`</svg>`,
		)),
	}
	refreshIcon = iconRef{
		symbol: "arrow.clockwise",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.9 6.5A5.2 5.2 0 1 0 12.3 11"/><path d="M13.4 3.5v3.2h-3.2"/>` +
				`</svg>`,
		)),
	}
	loopIcon = iconRef{
		symbol: "repeat",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="m11.5 2.5 2 2-2 2M2.5 7.5V6a1.5 1.5 0 0 1 1.5-1.5h9.5M4.5 13.5l-2-2 2-2M13.5 8.5V10a1.5 1.5 0 0 1-1.5 1.5H2.5"/>` +
				`</svg>`,
		)),
	}
	folderIcon = iconRef{
		symbol: "folder",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2 4.25A1.5 1.5 0 0 1 3.5 2.75h2.9l1.35 1.5h4.75a1.5 1.5 0 0 1 1.5 1.5v6a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 2 11.75z"/>` +
				`</svg>`,
		)),
	}
	externalOpenIcon = iconRef{
		symbol: "arrow.up.forward.square",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M7.2 2.75H4a1.5 1.5 0 0 0-1.5 1.5V12A1.5 1.5 0 0 0 4 13.5h7.75a1.5 1.5 0 0 0 1.5-1.5V8.8"/>` +
				`<path d="M9.5 2.75h3.75v3.75M13 3L7.25 8.75"/>` +
				`</svg>`,
		)),
	}
	wrapLinesIcon = iconRef{
		symbol: "arrow.turn.down.left",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M13 3.5v4.25a2 2 0 0 1-2 2H3.5M6 7.25 3.25 9.75 6 12.25"/>` +
				`</svg>`,
		)),
	}
	targetLineIcon = iconRef{
		symbol: "arrow.right.to.line",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 8h7.75M7.75 5.25 10.5 8l-2.75 2.75M13.25 3.5v9"/>` +
				`</svg>`,
		)),
	}

	// Top-right T3 Code workspace header actions (shared 12.5x12.5 rounded-frame optical size).
	wsMenuHeaderIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="1.75" width="12.5" height="12.5" rx="3"/>` +
				`<path d="M5 5.6h6M5 8h6M5 10.4h6"/>` +
				`</svg>`,
		)),
	}
	wsTerminalDrawerIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="1.75" width="12.5" height="12.5" rx="3"/>` +
				`<path d="M2 10.2h12"/>` +
				`</svg>`,
		)),
	}
	wsChangesPanelIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="1.75" width="12.5" height="12.5" rx="3"/>` +
				`<path d="M10.2 2v12"/>` +
				`</svg>`,
		)),
	}
	wsDeviceIcon = iconRef{
		symbol: "laptopcomputer",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.5" y="3" width="11" height="7.5" rx="1.4"/><path d="M1.25 12.75h13.5"/>` +
				`</svg>`,
		)),
	}
	wsRemoteDesktopIcon = iconRef{
		symbol: "display",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="2.25" width="12.5" height="8.75" rx="2"/>` +
				`<path d="M5.75 13.75h4.5M8 11v2.75"/>` +
				`</svg>`,
		)),
	}
	rdKeyboardIcon = iconRef{
		symbol: "keyboard",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.5" y="3.25" width="13" height="9.5" rx="2"/>` +
				`<path d="M4 6.25h.01M6.65 6.25h.01M9.35 6.25h.01M12 6.25h.01M4.5 9.75h7"/>` +
				`</svg>`,
		)),
	}
	rdKeyboardHideIcon = iconRef{
		symbol: "keyboard.chevron.compact.down",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="2.25" width="12.5" height="7.75" rx="1.75"/>` +
				`<path d="M4.5 5h.01M8 5h.01M11.5 5h.01M5 7.75h6M5.5 12.25L8 14l2.5-1.75"/>` +
				`</svg>`,
		)),
	}
	rdCursorIcon = iconRef{
		symbol: "cursorarrow",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.5 2.25l9.25 5.25-4.35 1.35L7 13.25 3.5 2.25z"/>` +
				`</svg>`,
		)),
	}
	rdTouchIcon = iconRef{
		symbol: "hand.point.up.left",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.25 8.5V3.75a1.25 1.25 0 0 1 2.5 0V7.5M8.75 7.5a1.15 1.15 0 0 1 2.3 0v1M11.05 8.2a1.1 1.1 0 0 1 2.2 0v2.3a4 4 0 0 1-4 4H8a3.8 3.8 0 0 1-3.1-1.6l-1.6-2.3a1.15 1.15 0 0 1 1.75-1.45l1.2 1.1"/>` +
				`</svg>`,
		)),
	}
	rdRightClickIcon = iconRef{
		symbol: "cursorarrow.click.2",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="4" y="2" width="8" height="12" rx="4"/>` +
				`<path d="M8 2v4.75M4 6.75h8M10 3.75v1.5"/>` +
				`</svg>`,
		)),
	}
	rdZoomInIcon = iconRef{
		symbol: "plus.magnifyingglass",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="7" cy="7" r="4.5"/><path d="M10.4 10.4L13.75 13.75M7 5v4M5 7h4"/>` +
				`</svg>`,
		)),
	}
	rdZoomOutIcon = iconRef{
		symbol: "minus.magnifyingglass",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="7" cy="7" r="4.5"/><path d="M10.4 10.4L13.75 13.75M5 7h4"/>` +
				`</svg>`,
		)),
	}
	rdTargetIcon = iconRef{
		symbol: "display.2",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="2.75" width="9.5" height="7" rx="1.4"/><path d="M4.5 12.25h4M6.5 9.75v2.5M11.25 5.25h1.5A1.5 1.5 0 0 1 14.25 6.75v4.5a1.5 1.5 0 0 1-1.5 1.5H9.5"/>` +
				`</svg>`,
		)),
	}
	rdClipboardIcon = iconRef{
		symbol: "doc.on.clipboard",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="3" y="3" width="10" height="11.25" rx="1.75"/>` +
				`<path d="M6 3V2.25A.75.75 0 0 1 6.75 1.5h2.5a.75.75 0 0 1 .75.75V3M5.75 7.5h4.5M5.75 10.5h3"/>` +
				`</svg>`,
		)),
	}
	rdCommandIcon = iconRef{
		symbol: "command",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6 6h4v4H6zM6 6V4.25a1.75 1.75 0 1 0-1.75 1.75H6zm4 0V4.25a1.75 1.75 0 1 1 1.75 1.75H10zm-4 4v1.75a1.75 1.75 0 1 1-1.75-1.75H6zm4 0v1.75a1.75 1.75 0 1 0 1.75-1.75H10z"/>` +
				`</svg>`,
		)),
	}
	rdFullScreenIcon = iconRef{
		symbol: "arrow.up.left.and.arrow.down.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M9.5 2.5h4v4M13.5 2.5L9.25 6.75M6.5 13.5h-4v-4M2.5 13.5l4.25-4.25"/>` +
				`</svg>`,
		)),
	}
	rdExitFullIcon = iconRef{
		symbol: "arrow.down.right.and.arrow.up.left",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 6.5h4v-4M6.5 6.5L2.25 2.25M13.5 9.5h-4v4M9.5 9.5l4.25 4.25"/>` +
				`</svg>`,
		)),
	}
	rdScaleActualIcon = iconRef{
		symbol: "arrow.up.backward.and.arrow.down.forward.square",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2" width="12" height="12" rx="2.25"/>` +
				`<path d="M5.25 5.25h2.5M5.25 5.25v2.5M10.75 10.75h-2.5M10.75 10.75v-2.5"/>` +
				`</svg>`,
		)),
	}
	rdScaleFitIcon = iconRef{
		symbol: "arrow.down.forward.and.arrow.up.backward.square",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2" width="12" height="12" rx="2.25"/>` +
				`<path d="M4.75 7.25h2.5v-2.5M11.25 8.75h-2.5v2.5"/>` +
				`</svg>`,
		)),
	}
	rdGaugeIcon = iconRef{
		symbol: "gauge.with.dots.needle.67percent",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.75 11.25a6 6 0 1 1 10.5 0"/><path d="M8 9.25l3-3"/><circle cx="8" cy="9.75" r="1"/>` +
				`</svg>`,
		)),
	}
	rdChevronUpIcon = iconRef{
		symbol: "chevron.compact.up",
		weight: sfsymbols.Semibold,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 10" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3 7.5L12 2.5L21 7.5"/>` +
				`</svg>`,
		)),
	}
	rdChevronDownIcon = iconRef{
		symbol: "chevron.compact.down",
		weight: sfsymbols.Semibold,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 10" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3 2.5L12 7.5L21 2.5"/>` +
				`</svg>`,
		)),
	}
	rdSlidersIcon = iconRef{
		symbol: "slider.horizontal.3",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<path d="M2.5 4.25h11M2.5 8h11M2.5 11.75h11"/><circle cx="5.5" cy="4.25" r="1.4" fill="currentColor"/><circle cx="10.5" cy="8" r="1.4" fill="currentColor"/><circle cx="7" cy="11.75" r="1.4" fill="currentColor"/>` +
				`</svg>`,
		)),
	}
	rdLockIcon = iconRef{
		symbol: "lock",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="3" y="7" width="10" height="7" rx="1.75"/><path d="M5.25 7V5a2.75 2.75 0 1 1 5.5 0v2"/>` +
				`</svg>`,
		)),
	}
	rdEyeIcon = iconRef{
		symbol: "eye",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M1.75 8s2.5-4.25 6.25-4.25S14.25 8 14.25 8s-2.5 4.25-6.25 4.25S1.75 8 1.75 8z"/><circle cx="8" cy="8" r="1.85"/>` +
				`</svg>`,
		)),
	}
	rdMoreIcon = iconRef{
		symbol: "ellipsis",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<circle cx="3.5" cy="8" r="1.35"/><circle cx="8" cy="8" r="1.35"/><circle cx="12.5" cy="8" r="1.35"/>` +
				`</svg>`,
		)),
	}
	rdPointerLockIcon = iconRef{
		symbol: "computermouse",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="4" y="1.75" width="8" height="12.5" rx="4"/>` +
				`<path d="M8 4.25v2.5"/>` +
				`</svg>`,
		)),
	}
	rdAudioOnIcon = iconRef{
		symbol: "speaker.wave.2",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 6.25h2.5l3.25-2.75v9L5 9.75H2.5a.75.75 0 0 1-.75-.75V7a.75.75 0 0 1 .75-.75z"/>` +
				`<path d="M10.75 5.75a3.2 3.2 0 0 1 0 4.5M12.75 4a5.6 5.6 0 0 1 0 8"/>` +
				`</svg>`,
		)),
	}
	rdAudioOffIcon = iconRef{
		symbol: "speaker.slash",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 6.25h2.5l3.25-2.75v9L5 9.75H2.5a.75.75 0 0 1-.75-.75V7a.75.75 0 0 1 .75-.75z"/>` +
				`<path d="M10.75 6l3.5 4M14.25 6l-3.5 4"/>` +
				`</svg>`,
		)),
	}
	rdHDRIcon = iconRef{
		symbol: "sun.max",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<circle cx="8" cy="8" r="3"/>` +
				`<path d="M8 1.75v1.5M8 12.75v1.5M1.75 8h1.5M12.75 8h1.5M3.6 3.6l1.05 1.05M11.35 11.35l1.05 1.05M12.4 3.6l-1.05 1.05M4.65 11.35L3.6 12.4"/>` +
				`</svg>`,
		)),
	}
	rdResolutionIcon = iconRef{
		symbol: "aspectratio",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="3" width="12.5" height="10" rx="1.75"/>` +
				`<path d="M4.25 7.5V5.25H6.5M11.75 8.5v2.25H9.5"/>` +
				`</svg>`,
		)),
	}
	rdDropFileIcon = iconRef{
		symbol: "arrow.up.doc",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.25 2h5l3 3v8.25A1.25 1.25 0 0 1 11 14.5H5a1.25 1.25 0 0 1-1.25-1.25V3.25A1.25 1.25 0 0 1 4.25 2z"/>` +
				`<path d="M8 11.5v-4M6.25 9.25L8 7.5l1.75 1.75"/>` +
				`</svg>`,
		)),
	}
	rdQuickInputIcon = iconRef{
		symbol: "text.insert",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 4h11M2.5 8h7M2.5 12h5M11.5 9.5v4M9.5 11.5h4"/>` +
				`</svg>`,
		)),
	}
	rdIMEIcon = iconRef{
		symbol: "globe",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="5.75"/><ellipse cx="8" cy="8" rx="2.55" ry="5.75"/><path d="M2.45 8h11.1"/>` +
				`</svg>`,
		)),
	}
	rdChroma444Icon = iconRef{
		symbol: "sparkles",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 2l1.4 3.6L13 7l-3.6 1.4L8 12l-1.4-3.6L3 7l3.6-1.4L8 2z"/>` +
				`<path d="M12.75 11.25l.5 1.25 1.25.5-1.25.5-.5 1.25-.5-1.25-1.25-.5 1.25-.5.5-1.25z"/>` +
				`</svg>`,
		)),
	}
	rdVirtualDisplayIcon = iconRef{
		symbol: "rectangle.badge.plus",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="2.75" width="12.5" height="8.5" rx="1.75"/>` +
				`<path d="M5.5 13.75h5M8 11.25v2.5M6 7h4M8 5v4"/>` +
				`</svg>`,
		)),
	}
	rdPiPIcon = iconRef{
		symbol: "pip.enter",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="2.75" width="12.5" height="10.5" rx="1.75"/>` +
				`<rect x="7.75" y="7.5" width="4.75" height="3.75" rx="0.9" fill="currentColor" fill-opacity="0.22"/>` +
				`</svg>`,
		)),
	}
	rdCameraIcon = iconRef{
		symbol: "camera",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.25 5.25h2l1.1-1.75h5.3l1.1 1.75h2a1 1 0 0 1 1 1v6a1 1 0 0 1-1 1h-11.5a1 1 0 0 1-1-1v-6a1 1 0 0 1 1-1z"/>` +
				`<circle cx="8" cy="9" r="2.3"/>` +
				`</svg>`,
		)),
	}
	wsCloudUploadIcon = iconRef{
		symbol: "icloud.and.arrow.up",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.6 12.2H4a2.75 2.75 0 0 1-.35-5.48A3.8 3.8 0 0 1 11.1 6a2.6 2.6 0 0 1 .9 5.05"/>` +
				`<path d="M8 13.5V8.2M6 10.1l2-2 2 2"/>` +
				`</svg>`,
		)),
	}
	wsCommitIcon = iconRef{
		symbol: "circle.circle",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="2.75"/>` +
				`<path d="M1.75 8h3.5M10.75 8h3.5"/>` +
				`</svg>`,
		)),
	}
	wsPullRequestIcon = iconRef{
		symbol: "arrow.triangle.pull",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="4.5" cy="3.75" r="1.5"/><circle cx="4.5" cy="12.25" r="1.5"/><circle cx="11.5" cy="12.25" r="1.5"/>` +
				`<path d="M4.5 5.25v5.5M8.5 3.75h1.5a1.5 1.5 0 0 1 1.5 1.5v5.5M9.75 2.5L8.25 3.75l1.5 1.25"/>` +
				`</svg>`,
		)),
	}
	wsChevronDownIcon = iconRef{
		symbol: "chevron.down",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.5 5.75 8 10.25l4.5-4.5"/>` +
				`</svg>`,
		)),
	}
	wsChevronRightIcon = iconRef{
		symbol: "chevron.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.75 3.5 10.25 8l-4.5 4.5"/>` +
				`</svg>`,
		)),
	}
	wsEditIcon = iconRef{
		symbol: "pencil",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="m3 13 3.4-.8L13 5.6a1.4 1.4 0 0 0 0-2l-.6-.6a1.4 1.4 0 0 0-2 0L3.8 9.6 3 13zm6.2-8.8 2.6 2.6"/>` +
				`</svg>`,
		)),
	}
	wsTrashIcon = iconRef{
		symbol: "trash",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.75 4.25h10.5M6 4.25V2.75a.75.75 0 0 1 .75-.75h2.5a.75.75 0 0 1 .75.75v1.5"/>` +
				`<path d="M4 4.25l.65 8.1a1.25 1.25 0 0 0 1.25 1.15h4.2a1.25 1.25 0 0 0 1.25-1.15l.65-8.1"/>` +
				`</svg>`,
		)),
	}
	wsPlayOutlineIcon = iconRef{
		symbol: "play",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round">` +
				`<path d="M4.5 3.1 12.75 8 4.5 12.9V3.1z"/>` +
				`</svg>`,
		)),
	}

	// Right Panel & Surface Launcher icons (T3 Code 16x16 optical balance).
	rpMaximizeIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M9.75 2.25h4v4M13.5 2.5L9.1 6.9M6.25 13.75h-4v-4M2.5 13.5l4.4-4.4"/>` +
				`</svg>`,
		)),
	}
	rpMinimizeIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M13.5 6.25h-3.75V2.5M9.9 6.1L14 2M2.5 9.75h3.75v3.75M6.1 9.9L2 14"/>` +
				`</svg>`,
		)),
	}
	rpBrowserIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="6"/>` +
				`<path d="M2.2 8h11.6M8 2a9.8 9.8 0 0 1 2.4 6A9.8 9.8 0 0 1 8 14a9.8 9.8 0 0 1-2.4-6A9.8 9.8 0 0 1 8 2z"/>` +
				`</svg>`,
		)),
	}
	rpTerminalIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2.5" width="12" height="11" rx="2"/>` +
				`<path d="m5 6.2 2 1.8-2 1.8M8.5 10h2.5"/>` +
				`</svg>`,
		)),
	}
	rpFilesIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.5 2.25h5l3 3V12a1.5 1.5 0 0 1-1.5 1.5h-6.5A1.5 1.5 0 0 1 4 12V3.75a1.5 1.5 0 0 1 1.5-1.5z"/>` +
				`<path d="M10.25 2.25v3.25h3.25M2.25 5.5V13A1.75 1.75 0 0 0 4 14.75h6.5"/>` +
				`</svg>`,
		)),
	}
	rpDiffIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.25 2h5.25l3 3v8.25A1.25 1.25 0 0 1 11.25 14.5h-7A1.25 1.25 0 0 1 3 13.25V3.25A1.25 1.25 0 0 1 4.25 2z"/>` +
				`<path d="M7.75 6v3M6.25 7.5h3M6.25 11.25h3"/>` +
				`</svg>`,
		)),
	}
	rpLinkedPRIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.8 9.2a2.5 2.5 0 0 0 3.5 0l2-2a2.5 2.5 0 0 0-3.5-3.5L7.7 4.8"/>` +
				`<path d="M9.2 6.8a2.5 2.5 0 0 0-3.5 0l-2 2a2.5 2.5 0 0 0 3.5 3.5l1.1-1.1"/>` +
				`</svg>`,
		)),
	}
	rpDeviceIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="4.25" y="1.75" width="7.5" height="12.5" rx="1.75"/>` +
				`<path d="M7.25 11.75h1.5"/>` +
				`</svg>`,
		)),
	}
	devHomeIcon = iconRef{
		symbol: "house",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.25 7.5 8 2.5l5.75 5"/><path d="M3.75 6.5v6.25a1 1 0 0 0 1 1h6.5a1 1 0 0 0 1-1V6.5"/>` +
				`</svg>`,
		)),
	}
	devRotateIcon = iconRef{
		symbol: "rotate.left",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.1 6.2A5.25 5.25 0 1 1 4 11.7"/><path d="M2.75 3.25v3.25H6"/>` +
				`</svg>`,
		)),
	}
	devPowerIcon = iconRef{
		symbol: "power",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<path d="M8 2.25v5.25"/><path d="M4.6 4.5a5 5 0 1 0 6.8 0"/>` +
				`</svg>`,
		)),
	}
	devMoonIcon = iconRef{
		symbol: "moon",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.75 9.8A5.25 5.25 0 0 1 6.2 3.25a5.5 5.5 0 1 0 6.55 6.55z"/>` +
				`</svg>`,
		)),
	}
	devCube3DIcon = iconRef{
		symbol: "cube",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 1.8 13.4 4.9v6.2L8 14.2 2.6 11.1V4.9L8 1.8z"/><path d="M8 8.1 13.4 4.9M8 8.1 2.6 4.9M8 8.1v6.1"/>` +
				`</svg>`,
		)),
	}
	devTextSizeIcon = iconRef{
		symbol: "textformat.size",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3 4h10M8 4v9M5.75 13h4.5"/>` +
				`</svg>`,
		)),
	}
	devRecentsIcon = iconRef{
		symbol: "square",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round">` +
				`<rect x="3.25" y="3.25" width="9.5" height="9.5" rx="2"/>` +
				`</svg>`,
		)),
	}
	rpSideChatIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 3.75A1.5 1.5 0 0 1 4 2.25h6A1.5 1.5 0 0 1 11.5 3.75v4A1.5 1.5 0 0 1 10 9.25H6l-2.5 2v-2H4A1.5 1.5 0 0 1 2.5 7.75z"/>` +
				`<path d="M11.5 6.25h.75A1.5 1.5 0 0 1 13.75 7.75v3.5a1.5 1.5 0 0 1-1.5 1.5h-.5v1.75L9.5 12.75H7.25A1.5 1.5 0 0 1 5.75 11.25"/>` +
				`</svg>`,
		)),
	}

	// Project script 6-icon palette (play, test, lint, configure, build, debug).
	scriptPlayIcon = iconRef{
		symbol: "play",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round">` +
				`<path d="M4.5 3.1 12.75 8 4.5 12.9V3.1z"/>` +
				`</svg>`,
		)),
	}
	scriptTestIcon = iconRef{
		symbol: "flask",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6 2.5h4M6.75 2.5v3.6L3.25 12a1 1 0 0 0 .85 1.5h7.8a1 1 0 0 0 .85-1.5L9.25 6.1V2.5"/>` +
				`</svg>`,
		)),
	}
	scriptLintIcon = iconRef{
		symbol: "checklist",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="m2.5 5 1.5 1.5 2.5-2.75M8 5h5.5M2.5 11l1.5 1.5 2.5-2.75M8 11h5.5"/>` +
				`</svg>`,
		)),
	}
	scriptConfigIcon = iconRef{
		symbol: "wrench.and.screwdriver",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M10.7 2.4a2.7 2.7 0 0 0-3.3 3.3L3.1 10a1.3 1.3 0 1 0 1.85 1.85l4.3-4.3a2.7 2.7 0 0 0 3.3-3.3l-1.35 1.35-1.6-.2-.2-1.6 1.3-1.4z"/>` +
				`</svg>`,
		)),
	}
	scriptBuildIcon = iconRef{
		symbol: "hammer",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="m9.5 3.5 3 3-1.6 1.6-3-3 1.6-1.6zM8.7 5.9 2.75 11.85a1 1 0 1 0 1.4 1.4L10.1 7.3"/>` +
				`</svg>`,
		)),
	}
	scriptDebugIcon = iconRef{
		symbol: "ladybug",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<rect x="4.5" y="4.5" width="7" height="8" rx="3.5"/><path d="M6.25 4.75a1.75 1.75 0 0 1 3.5 0M8 6.5v6M2.25 8h2.25M11.5 8h2.25M2.75 5.25l1.9 1M13.25 5.25l-1.9 1M2.75 11.5l1.9-1M13.25 11.5l-1.9-1"/>` +
				`</svg>`,
		)),
	}

	tdSlidersIcon = iconRef{
		symbol: "slider.horizontal.3",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<path d="M2.5 4.25h11M2.5 8h11M2.5 11.75h11"/><circle cx="5.5" cy="4.25" r="1.4" fill="currentColor"/><circle cx="10.5" cy="8" r="1.4" fill="currentColor"/><circle cx="7" cy="11.75" r="1.4" fill="currentColor"/>` +
				`</svg>`,
		)),
	}
	tdAutomateIcon = iconRef{
		symbol: "clock.arrow.2.circlepath",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.9 6.5A5.2 5.2 0 1 0 12.3 11"/><path d="M13.4 3.5v3.2h-3.2M8 5.25v3l2 1.15"/>` +
				`</svg>`,
		)),
	}
	tdSparklesIcon = iconRef{
		symbol: "sparkles",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 2l1.4 3.6L13 7l-3.6 1.4L8 12l-1.4-3.6L3 7l3.6-1.4L8 2z"/><path d="M12.75 11.25l.5 1.25 1.25.5-1.25.5-.5 1.25-.5-1.25-1.25-.5 1.25-.5.5-1.25z"/>` +
				`</svg>`,
		)),
	}
	tdStopIcon = iconRef{
		symbol: "stop.fill",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<rect x="3.25" y="3.25" width="9.5" height="9.5" rx="2"/>` +
				`</svg>`,
		)),
	}
	profileDisclosureClosedIcon = iconRef{
		symbol: "chevron.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.75 3.5 10.25 8l-4.5 4.5"/>` +
				`</svg>`,
		)),
	}
	profileDisclosureOpenIcon = iconRef{
		symbol: "chevron.down",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.5 5.75 8 10.25l4.5-4.5"/>` +
				`</svg>`,
		)),
	}

	// Pre-send image editor toolbar icons.
	imgEditBrushIcon = iconRef{
		symbol: "pencil.tip",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M11.6 2.4a1.5 1.5 0 0 1 2.1 2.1l-7.5 7.5-3.2.9.9-3.2 7.7-7.3z"/>` +
				`<path d="M9.8 4.2l2 2"/>` +
				`</svg>`,
		)),
	}
	imgEditRectIcon = iconRef{
		symbol: "rectangle",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.25" y="3.25" width="11.5" height="9.5" rx="1.5"/>` +
				`</svg>`,
		)),
	}
	imgEditArrowIcon = iconRef{
		symbol: "arrow.up.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.25 12.75L12.5 3.5"/>` +
				`<path d="M6.75 3.5H12.5V9.25"/>` +
				`</svg>`,
		)),
	}
	imgEditTextIcon = iconRef{
		symbol: "textformat",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3 3.5h10M8 3.5v9.25M5.75 12.75h4.5"/>` +
				`</svg>`,
		)),
	}
	imgEditMosaicIcon = iconRef{
		symbol: "checkerboard.rectangle",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<rect x="2.25" y="2.25" width="3.5" height="3.5" rx="0.5"/>` +
				`<rect x="9.25" y="2.25" width="3.5" height="3.5" rx="0.5"/>` +
				`<rect x="5.75" y="5.75" width="3.5" height="3.5" rx="0.5"/>` +
				`<rect x="2.25" y="9.25" width="3.5" height="3.5" rx="0.5"/>` +
				`<rect x="9.25" y="9.25" width="3.5" height="3.5" rx="0.5"/>` +
				`</svg>`,
		)),
	}
	imgEditCropIcon = iconRef{
		symbol: "crop",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.75 2v9.25H14"/>` +
				`<path d="M2 4.75h9.25V14"/>` +
				`</svg>`,
		)),
	}
	imgEditRotateIcon = iconRef{
		symbol: "rotate.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.5 5.25A5 5 0 1 0 13 8.5"/>` +
				`<path d="M12.75 2.5v3h-3"/>` +
				`</svg>`,
		)),
	}
	imgEditUndoIcon = iconRef{
		symbol: "arrow.uturn.backward",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.75 4.25L2.5 7.25l3.25 3"/>` +
				`<path d="M3 7.25h6.5a3.5 3.5 0 0 1 0 7H7.25"/>` +
				`</svg>`,
		)),
	}
	imgEditRedoIcon = iconRef{
		symbol: "arrow.uturn.forward",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M10.25 4.25l3.25 3-3.25 3"/>` +
				`<path d="M13 7.25H6.5a3.5 3.5 0 0 0 0 7h2.25"/>` +
				`</svg>`,
		)),
	}
	imgEditResetIcon = iconRef{
		symbol: "arrow.counterclockwise",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.5 5.25A5 5 0 1 1 3 8.5"/>` +
				`<path d="M3.25 2.5v3h3"/>` +
				`</svg>`,
		)),
	}
	imgEditTextBgIcon = iconRef{
		symbol: "character.textbox",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="3" width="12" height="10" rx="2"/>` +
				`<path d="M5.25 6h5.5M8 6v4.5"/>` +
				`</svg>`,
		)),
	}
	imgEditStepIcon = iconRef{
		symbol: "1.circle",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="5.75"/>` +
				`<path d="M7.1 6.1L8.4 5v6M7.1 11h2.5"/>` +
				`</svg>`,
		)),
	}
	imgEditCalloutIcon = iconRef{
		symbol: "text.bubble",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 3.75A1.75 1.75 0 0 1 4.25 2h7.5A1.75 1.75 0 0 1 13.5 3.75v5.5A1.75 1.75 0 0 1 11.75 11H7.2l-2.7 2.5V11h-.25A1.75 1.75 0 0 1 2.5 9.25z"/>` +
				`<path d="M5.25 5.5h5.5M5.25 8h3.75"/>` +
				`</svg>`,
		)),
	}
)

var (
	citationQuoteSVG = ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
			`<path d="M6.4 4.5C4.1 5.2 3.1 7 3.1 9.1v2.4h4V7.7H3.3m9.1-3.2C10.1 5.2 9.1 7 9.1 9.1v2.4h4V7.7H9.3"/>` +
			`</svg>`,
	))
	citationEditSVG = ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
			`<path d="m3 13 3.4-.8L13 5.6a1.4 1.4 0 0 0 0-2l-.6-.6a1.4 1.4 0 0 0-2 0L3.8 9.6 3 13zm6.2-8.8 2.6 2.6"/>` +
			`</svg>`,
	))
)
