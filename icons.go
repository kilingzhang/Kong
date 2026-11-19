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
	workspaceIcon  = iconRef{symbol: "rectangle.grid.2x2", weight: sfsymbols.Medium}
	appearanceIcon = iconRef{symbol: "circle.lefthalf.filled"}
	newTabIcon     = iconRef{symbol: "plus", weight: sfsymbols.Medium}
	sidebarIcon    = iconRef{symbol: "sidebar.leading", weight: sfsymbols.Medium}
	searchIcon     = iconRef{symbol: "magnifyingglass", weight: sfsymbols.Medium}
	backIcon       = iconRef{symbol: "chevron.backward"}
	forwardIcon    = iconRef{symbol: "chevron.forward"}
	settingsIcon   = iconRef{symbol: "gearshape", weight: sfsymbols.Medium}

	terminalIcon        = iconRef{svg: uiSVG("shell.svg"), actionSize: 12.6}
	codexBrandIcon       = brandIcon("codex.svg")
	claudeCodeBrandIcon  = brandIcon("claudecode.svg")
	antigravityBrandIcon = brandIcon("antigravity.svg")
	grokBrandIcon        = brandIcon("grok.svg")
	cursorBrandIcon      = brandIcon("cursor.svg")
	openCodeBrandIcon    = brandIcon("opencode.svg")
	piBrandIcon          = brandIcon("pi.svg")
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

	minimizeIcon  = iconRef{symbol: "minus", weight: sfsymbols.Medium}
	swapIcon      = iconRef{symbol: "arrow.left.arrow.right", weight: sfsymbols.Medium, actionSize: 14, actionWeight: sfsymbols.Medium}
	zoomIcon      = iconRef{symbol: "arrow.up.left.and.arrow.down.right", weight: sfsymbols.Medium}
	unzoomIcon    = iconRef{symbol: "arrow.down.right.and.arrow.up.left", weight: sfsymbols.Medium}
	closeIcon     = iconRef{symbol: "xmark", weight: sfsymbols.Medium}
	tabCloseIcon  = iconRef{symbol: "xmark", weight: sfsymbols.Medium}
	infoIcon      = iconRef{symbol: "info.circle", weight: sfsymbols.Medium}
	chevronUpDown = iconRef{symbol: "chevron.up.chevron.down", weight: sfsymbols.Medium}

	addIcon           = iconRef{symbol: "plus.circle", weight: sfsymbols.Medium}
	checkIcon         = iconRef{symbol: "checkmark", weight: sfsymbols.Medium}
	quoteIcon         = iconRef{symbol: "quote.opening", weight: sfsymbols.Medium}
	playIcon          = iconRef{symbol: "play.fill"}
	speakerQuietIcon  = iconRef{symbol: "speaker.fill"}
	speakerLoudIcon   = iconRef{symbol: "speaker.wave.3.fill"}
	speakerMutedIcon  = iconRef{symbol: "speaker.slash.fill"}
	statusWorkingIcon = iconRef{symbol: "progress.indicator"}
	statusBlockedIcon = iconRef{symbol: "hand.raised.fill"}
	statusErrorIcon   = iconRef{symbol: "exclamationmark.triangle.fill"}
	statusDoneIcon    = iconRef{symbol: "checkmark.circle.fill"}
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
	tailnetIcon = iconRef{symbol: "point.3.connected.trianglepath.dotted", weight: sfsymbols.Medium}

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
	fileCodeIcon     = iconRef{symbol: "chevron.left.forwardslash.chevron.right", weight: sfsymbols.Medium}
	creationIcon     = iconRef{symbol: "wand.and.stars", weight: sfsymbols.Medium}
	fileImageIcon    = iconRef{symbol: "photo", weight: sfsymbols.Medium}
	fileVideoIcon    = iconRef{symbol: "film", weight: sfsymbols.Medium}
	fileTableIcon    = iconRef{symbol: "tablecells", weight: sfsymbols.Medium}
	fileHTMLIcon     = iconRef{symbol: "globe", weight: sfsymbols.Medium}
	filePDFIcon      = iconRef{symbol: "doc.richtext", weight: sfsymbols.Medium}
	skillIcon        = iconRef{symbol: "sparkles", weight: sfsymbols.Medium}
	contextIcon      = iconRef{symbol: "brain.head.profile", weight: sfsymbols.Medium}
	diagramIcon      = iconRef{symbol: "chart.xyaxis.line", weight: sfsymbols.Medium}
	gitIcon          = iconRef{symbol: "arrow.triangle.branch", weight: sfsymbols.Medium}
	copyContextIcon  = iconRef{symbol: "doc.on.clipboard", weight: sfsymbols.Medium}
	jsonlIcon        = iconRef{symbol: "list.bullet.rectangle", weight: sfsymbols.Medium}
	notebookIcon     = iconRef{symbol: "book.closed", weight: sfsymbols.Medium}
	patchIcon        = iconRef{symbol: "plus.forwardslash.minus", weight: sfsymbols.Medium}
	sqliteIcon       = iconRef{symbol: "cylinder", weight: sfsymbols.Medium}
	configIcon       = iconRef{symbol: "curlybraces", weight: sfsymbols.Medium}
	envIcon          = iconRef{symbol: "key.fill", weight: sfsymbols.Medium}
	explorerIcon     = iconRef{symbol: "list.bullet.indent", weight: sfsymbols.Medium}
	eyeIcon          = iconRef{symbol: "eye", weight: sfsymbols.Medium}
	eyeSlashIcon     = iconRef{symbol: "eye.slash", weight: sfsymbols.Medium}
	refreshIcon      = iconRef{symbol: "arrow.clockwise", weight: sfsymbols.Medium}
	loopIcon         = iconRef{symbol: "repeat", weight: sfsymbols.Medium}
	folderIcon       = iconRef{symbol: "folder", weight: sfsymbols.Medium}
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
	wrapLinesIcon  = iconRef{symbol: "arrow.turn.down.left", weight: sfsymbols.Medium}
	targetLineIcon = iconRef{symbol: "arrow.right.to.line", weight: sfsymbols.Medium}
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
