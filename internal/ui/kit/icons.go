package kit

import (
	uiresources "kong/resources/ui"
	"sync"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
)

// Kong draws its interface with SF Symbols, supplemented by bundled SVG glyphs
// in resources/ui/icons/ where a platform symbol is unavailable.

var uiIconCache sync.Map

func SVG(name string) *ui.SVG {
	if cached, ok := uiIconCache.Load(name); ok {
		return cached.(*ui.SVG)
	}
	data, err := uiresources.Icons.ReadFile("icons/" + name)
	if err != nil {
		panic("ui icon: " + err.Error())
	}
	svg := ui.MustParseSVG(data)
	uiIconCache.Store(name, svg)
	return svg
}

// IconRef references one glyph: an SF Symbol where available, with an SVG fallback.
type IconRef struct {
	Symbol       string
	SVG          *ui.SVG
	Weight       sfsymbols.Weight
	ActionSize   float32
	ActionWeight sfsymbols.Weight
}

// drawView renders an iconRef with an optional stroke weight and Natural optical sizing.
func (i IconRef) DrawView(c *ui.Context, size float32, color ui.Color, w sfsymbols.Weight, natural bool) ui.Element {
	if i.Symbol == "" {
		s := size
		if natural {
			s *= symbolInkRatio
		}
		return ui.Image(c, i.SVG).Size(s, s).TextColor(color)
	}
	s := sfsymbols.Symbol(c, i.Symbol).Size(size).Color(color)
	if natural {
		s = s.Natural()
	}
	if w != 0 {
		s = s.Weight(w)
	}
	if i.SVG != nil {
		s = s.Fallback(i.SVG)
	}
	return s.Element
}

// uiIconSize is the one size every functional UI icon draws at across the
// app: the same 16 DIP box the sidebar footer's appearance, creation, and
// settings glyphs use.
const UIIconSize float32 = 16

// standardView draws a functional icon at the app-wide standard size with
// natural optical sizing, so buttons, rows, headers, menus, chips, and the
// empty/loading marks all share the sidebar footer's glyph size, stroke
// weight, and cap height. Only composition glyphs etched into a fixed
// plate, such as the terminal tab badge face, draw at their own size.
func (i IconRef) StandardView(c *ui.Context, color ui.Color) ui.Element {
	return i.DrawView(c, UIIconSize, color, i.Weight, true)
}

// view draws a composition glyph at size DIPs in color, for artwork etched
// into a fixed plate such as the terminal tab badge face. Functional icons
// draw through standardView instead.
func (i IconRef) View(c *ui.Context, size float32, color ui.Color) ui.Element {
	return i.DrawView(c, size, color, i.Weight, false)
}

// actionIconBox is the box of a pane header action's glyph, in DIPs. It is
// the same standard box every other functional icon draws at.
const actionIconBox float32 = UIIconSize

// symbolInkRatio is the share of its box an SF Symbol's widest span takes:
// the sfsymbols plugin fits a glyph inside 85% of its box, while the
// recovered custom symbols fill theirs edge to edge. Custom symbols draw at
// 85% of actionIconBox, while action SF Symbols draw at their Natural Regular
// balance (with optional per-icon overrides for tall vertical glyphs) so
// every glyph in a row of actions shares one optical height and stroke weight.
const symbolInkRatio float32 = 0.85

// actionView draws the glyph as a header action, at that shared optical
// size.
func (i IconRef) ActionView(c *ui.Context, color ui.Color) ui.Element {
	size := actionIconBox
	if i.ActionSize > 0 {
		size = i.ActionSize
	}
	return i.DrawView(c, size, color, i.ActionWeight, true)
}

var (
	WorkspaceIcon = IconRef{
		Symbol: "rectangle.grid.2x2",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.25" y="2.25" width="4.75" height="4.75" rx="1"/>` +
				`<rect x="9" y="2.25" width="4.75" height="4.75" rx="1"/>` +
				`<rect x="2.25" y="9" width="4.75" height="4.75" rx="1"/>` +
				`<rect x="9" y="9" width="4.75" height="4.75" rx="1"/>` +
				`</svg>`,
		)),
	}
	NewTabIcon = IconRef{
		Symbol: "plus",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round">` +
				`<path d="M8 3v10M3 8h10"/>` +
				`</svg>`,
		)),
	}
	SidebarIcon = IconRef{
		Symbol: "sidebar.leading",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="2.5" width="12.5" height="11" rx="2"/>` +
				`<path d="M6 2.5v11"/>` +
				`</svg>`,
		)),
	}
	SearchIcon = IconRef{
		Symbol: "magnifyingglass",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round">` +
				`<circle cx="7" cy="7" r="4.5"/><path d="m10.4 10.4 3.35 3.35"/>` +
				`</svg>`,
		)),
	}
	BackIcon = IconRef{
		Symbol: "chevron.backward",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M10 3.25 5.25 8 10 12.75"/>` +
				`</svg>`,
		)),
	}
	ForwardIcon = IconRef{
		Symbol: "chevron.forward",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6 3.25 10.75 8 6 12.75"/>` +
				`</svg>`,
		)),
	}
	SettingsIcon = IconRef{
		Symbol: "gearshape",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.2" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.32 3.93Q6.61 3.85 6.89 3.69L7.13 2.20Q8.00 2.00 8.87 2.20L9.11 3.69Q9.39 3.85 9.68 3.93Q9.95 4.08 10.26 4.17L11.49 3.29Q12.24 3.76 12.71 4.51L11.83 5.74Q11.92 6.05 12.07 6.32Q12.15 6.61 12.31 6.89L13.80 7.13Q14.00 8.00 13.80 8.87L12.31 9.11Q12.15 9.39 12.07 9.68Q11.92 9.95 11.83 10.26L12.71 11.49Q12.24 12.24 11.49 12.71L10.26 11.83Q9.95 11.92 9.68 12.07Q9.39 12.15 9.11 12.31L8.87 13.80Q8.00 14.00 7.13 13.80L6.89 12.31Q6.61 12.15 6.32 12.07Q6.05 11.92 5.74 11.83L4.51 12.71Q3.76 12.24 3.29 11.49L4.17 10.26Q4.08 9.95 3.93 9.68Q3.85 9.39 3.69 9.11L2.20 8.87Q2.00 8.00 2.20 7.13L3.69 6.89Q3.85 6.61 3.93 6.32Q4.08 6.05 4.17 5.74L3.29 4.51Q3.76 3.76 4.51 3.29L5.74 4.17Q6.05 4.08 6.32 3.93Z"/>` +
				`<circle cx="8" cy="8" r="1.75"/>` +
				`</svg>`,
		)),
	}
	FeedbackIcon = IconRef{
		Symbol: "exclamationmark.bubble",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 3.75A1.75 1.75 0 0 1 4.25 2h7.5A1.75 1.75 0 0 1 13.5 3.75v6A1.75 1.75 0 0 1 11.75 11.5H6.4L3.4 14v-2.5h-.15A1.75 1.75 0 0 1 2.5 9.75v-6Z"/>` +
				`<path d="M8 4.8v2.7"/>` +
				`<circle cx="8" cy="9.45" r="0.6" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}

	TerminalIcon         = IconRef{SVG: SVG("shell.svg"), ActionSize: 12.6}
	CodexBrandIcon       = brandIcon("codex.svg")
	ClaudeCodeBrandIcon  = brandIcon("claudecode.svg")
	AntigravityBrandIcon = brandIcon("antigravity.svg")
	GrokBrandIcon        = brandIcon("grok.svg")
	CursorBrandIcon      = brandIcon("cursor.svg")
	OpenCodeBrandIcon    = brandIcon("opencode.svg")
	PiBrandIcon          = brandIcon("pi.svg")
	KimiBrandIcon        = brandIcon("kimi.svg")
	MuseBrandIcon        = brandIcon("muse.svg")
	UsageIcon            = IconRef{
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round">` +
				`<path d="M2.15 14.3V9.2M8 14.3V1.7M13.85 14.3V5.6"/>` +
				`</svg>`,
		)),
	}
	GlobeIcon = IconRef{
		Symbol: "globe",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="5.75"/>` +
				`<ellipse cx="8" cy="8" rx="2.55" ry="5.75"/>` +
				`<path d="M2.45 8h11.1"/>` +
				`</svg>`,
		)),
	}
	SplitHorizontal = IconRef{SVG: SVG("split-horizontal.svg")}
	SplitVertical   = IconRef{SVG: SVG("split-vertical.svg")}
	LayerFloating   = IconRef{SVG: SVG("layer-floating.svg")}
	LayerTiled      = IconRef{SVG: SVG("layer-tiled.svg")}

	MinimizeIcon = IconRef{
		Symbol: "minus",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round">` +
				`<path d="M3.25 8h9.5"/>` +
				`</svg>`,
		)),
	}
	SwapIcon = IconRef{
		Symbol:       "arrow.left.arrow.right",
		Weight:       sfsymbols.Medium,
		ActionSize:   14,
		ActionWeight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 5.25h10.5M10.5 2.75l2.5 2.5-2.5 2.5M13.5 10.75H3M5.5 8.25 3 10.75l2.5 2.5"/>` +
				`</svg>`,
		)),
	}
	ZoomIcon = IconRef{
		Symbol: "arrow.up.left.and.arrow.down.right",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M9.5 2.5h4v4M13.5 2.5 9.25 6.75M6.5 13.5h-4v-4M2.5 13.5l4.25-4.25"/>` +
				`</svg>`,
		)),
	}
	UnzoomIcon = IconRef{
		Symbol: "arrow.down.right.and.arrow.up.left",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 6.5h4v-4M6.5 6.5 2.25 2.25M13.5 9.5h-4v4M9.5 9.5l4.25 4.25"/>` +
				`</svg>`,
		)),
	}
	CloseIcon = IconRef{
		Symbol: "xmark",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round">` +
				`<path d="M4 4l8 8M12 4l-8 8"/>` +
				`</svg>`,
		)),
	}
	InfoIcon = IconRef{
		Symbol: "info.circle",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<circle cx="8" cy="8" r="5.75"/><path d="M8 7.4v3.2"/><circle cx="8" cy="5.2" r="0.65" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	ChevronUpDown = IconRef{
		Symbol: "chevron.up.chevron.down",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.25 6.25 8 3.5l2.75 2.75M5.25 9.75 8 12.5l2.75-2.75"/>` +
				`</svg>`,
		)),
	}

	AddIcon = IconRef{
		Symbol: "plus.circle",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<circle cx="8" cy="8" r="5.75"/><path d="M8 5.25v5.5M5.25 8h5.5"/>` +
				`</svg>`,
		)),
	}
	CheckIcon = IconRef{
		Symbol: "checkmark",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.4 8.3l3 3.1 6.2-6.6"/>` +
				`</svg>`,
		)),
	}
	QuoteIcon = IconRef{
		Symbol: "quote.opening",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.4 4.5C4.1 5.2 3.1 7 3.1 9.1v2.4h4V7.7H3.3m9.1-3.2C10.1 5.2 9.1 7 9.1 9.1v2.4h4V7.7H9.3"/>` +
				`</svg>`,
		)),
	}
	PlayIcon = IconRef{
		Symbol: "play.fill",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<path d="M4.2 3.1a.8.8 0 0 1 1.2-.68l7.6 4.9a.8.8 0 0 1 0 1.36l-7.6 4.9A.8.8 0 0 1 4.2 12.9V3.1z"/>` +
				`</svg>`,
		)),
	}
	PauseIcon = IconRef{
		Symbol: "pause.fill",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<rect x="3.5" y="2.5" width="3" height="11" rx="1"/>` +
				`<rect x="9.5" y="2.5" width="3" height="11" rx="1"/>` +
				`</svg>`,
		)),
	}
	MicIcon = IconRef{
		Symbol: "mic",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="5.75" y="1.75" width="4.5" height="7.5" rx="2.25"/>` +
				`<path d="M3.25 7.5a4.75 4.75 0 0 0 9.5 0M8 12.25v2.25M5.5 14.5h5"/>` +
				`</svg>`,
		)),
	}
	SpeakerQuietIcon = IconRef{
		Symbol: "speaker.fill",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<path d="M3.5 6.25h2.4l3.35-2.75v9L5.9 9.75H3.5a.75.75 0 0 1-.75-.75V7a.75.75 0 0 1 .75-.75z"/>` +
				`</svg>`,
		)),
	}
	SpeakerLoudIcon = IconRef{
		Symbol: "speaker.wave.3.fill",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.25 6.25h2.25l3-2.5v8.5l-3-2.5H2.25v-3.5z" fill="currentColor" stroke="none"/>` +
				`<path d="M9.75 5.8a3.2 3.2 0 0 1 0 4.4M11.75 4.1a5.6 5.6 0 0 1 0 7.8M13.6 2.75a7.5 7.5 0 0 1 0 10.5"/>` +
				`</svg>`,
		)),
	}
	SpeakerMutedIcon = IconRef{
		Symbol: "speaker.slash.fill",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.25 6.25h2.25l3-2.5v8.5l-3-2.5H2.25v-3.5z" fill="currentColor" stroke="none"/>` +
				`<path d="M10.25 5.75l3.75 4.5M14 5.75l-3.75 4.5"/>` +
				`</svg>`,
		)),
	}
	StatusWorkingIcon = IconRef{
		Symbol: "progress.indicator",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round">` +
				`<path d="M8 2.25v2.1M8 11.65v2.1M2.25 8h2.1M11.65 8h2.1M3.9 3.9l1.5 1.5M10.6 10.6l1.5 1.5M12.1 3.9l-1.5 1.5M5.4 10.6l-1.5 1.5"/>` +
				`</svg>`,
		)),
	}
	StatusBlockedIcon = IconRef{
		Symbol: "hand.raised.fill",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.75 8.5V4.25a.9.9 0 0 1 1.8 0V7.5M6.55 7.5V3.1a.9.9 0 0 1 1.8 0V7.5M8.35 7.5V3.6a.9.9 0 0 1 1.8 0v4.1M10.15 7.7V5.1a.9.9 0 0 1 1.8 0v4.4a4.25 4.25 0 0 1-4.25 4.25h-.6a3.8 3.8 0 0 1-3.35-2L2.4 9.5a.95.95 0 0 1 1.55-1.05l.8.85"/>` +
				`</svg>`,
		)),
	}
	StatusErrorIcon = IconRef{
		Symbol: "exclamationmark.triangle.fill",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 2.4 14 13H2L8 2.4z"/><path d="M8 6.4v2.9"/><circle cx="8" cy="11.2" r="0.6" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	StatusDoneIcon = IconRef{
		Symbol: "checkmark.circle.fill",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="5.75"/><path d="M5.4 8.2l1.8 1.9 3.6-3.9"/>` +
				`</svg>`,
		)),
	}
	CopyIcon = IconRef{
		Symbol:     "square.on.square",
		Weight:     sfsymbols.Medium,
		ActionSize: 14,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="5.25" y="5.25" width="7.5" height="7.5" rx="1.6"/>` +
				`<path d="M10.75 3.6A1.35 1.35 0 0 0 9.4 2.25H3.85a1.6 1.6 0 0 0-1.6 1.6V9.4a1.35 1.35 0 0 0 1.35 1.35"/>` +
				`</svg>`,
		)),
	}
	CopiedIcon = IconRef{
		Symbol: "checkmark",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.4 8.3l3 3.1 6.2-6.6"/>` +
				`</svg>`,
		)),
	}
	TailnetIcon = IconRef{
		Symbol: "point.3.connected.trianglepath.dotted",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35">` +
				`<circle cx="8" cy="3.25" r="1.4"/><circle cx="3.25" cy="12" r="1.4"/><circle cx="12.75" cy="12" r="1.4"/>` +
				`<path d="M7.1 4.4 4.1 10.7M8.9 4.4l3 6.3M4.65 12h6.7"/>` +
				`</svg>`,
		)),
	}

	FileDocIcon = IconRef{
		Symbol: "doc.text",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.25 2.25h4.9l2.6 2.6v8.9a1 1 0 0 1-1 1h-6.5a1 1 0 0 1-1-1v-10.5a1 1 0 0 1 1-1z"/>` +
				`<path d="M9.15 2.25v2.6h2.6M5.5 7.5h5M5.5 10h3.6"/>` +
				`</svg>`,
		)),
	}
	FileCodeIcon = IconRef{
		Symbol: "chevron.left.forwardslash.chevron.right",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.2 4.5 2.1 8l3.1 3.5M10.8 4.5 13.9 8l-3.1 3.5M9.1 3.2 6.9 12.8"/>` +
				`</svg>`,
		)),
	}
	CreationIcon = IconRef{
		Symbol: "wand.and.stars",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 13.5 11.2 4.8l1 1-8.7 8.7zM9.8 3.2V1.9M12.8 6.2h1.3M6.8 3.2l-.8-.8M12.6 3.4l.8-.8"/>` +
				`</svg>`,
		)),
	}
	FileImageIcon = IconRef{
		Symbol: "photo",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2.75" width="12" height="10.5" rx="1.8"/><circle cx="5.5" cy="6" r="1"/><path d="m2.5 11.5 3.3-3.1 2.4 2.3 1.7-1.5 3.6 2.8"/>` +
				`</svg>`,
		)),
	}
	FileVideoIcon = IconRef{
		Symbol: "film",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2.5" width="12" height="11" rx="1.75"/><path d="M5 2.5v11M11 2.5v11M2 8h12M2 5.25h3M11 5.25h3M2 10.75h3M11 10.75h3"/>` +
				`</svg>`,
		)),
	}
	FileTableIcon = IconRef{
		Symbol: "tablecells",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35">` +
				`<rect x="2" y="2.75" width="12" height="10.5" rx="1.6"/><path d="M2 6.25h12M2 9.75h12M6 6.25v7M10 6.25v7"/>` +
				`</svg>`,
		)),
	}
	FileModelIcon = IconRef{
		Symbol: "cube",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round">` +
				`<path d="M8 1.9l5.4 3v6.2L8 14.1l-5.4-3V4.9z"/><path d="M2.6 4.9L8 8l5.4-3.1M8 8v6.1"/>` +
				`</svg>`,
		)),
	}
	FileHTMLIcon = IconRef{
		Symbol: "globe",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35">` +
				`<circle cx="8" cy="8" r="5.75"/><ellipse cx="8" cy="8" rx="2.55" ry="5.75"/><path d="M2.45 8h11.1"/>` +
				`</svg>`,
		)),
	}
	FilePDFIcon = IconRef{
		Symbol: "doc.richtext",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.25 2.25h4.9l2.6 2.6v8.9a1 1 0 0 1-1 1h-6.5a1 1 0 0 1-1-1v-10.5a1 1 0 0 1 1-1z"/><path d="M9.15 2.25v2.6h2.6M5.5 8h5M5.5 10.5h3.5"/>` +
				`</svg>`,
		)),
	}
	SkillIcon = IconRef{
		Symbol: "sparkles",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 2l1.4 3.6L13 7l-3.6 1.4L8 12l-1.4-3.6L3 7l3.6-1.4L8 2z"/><path d="M12.75 11.25l.5 1.25 1.25.5-1.25.5-.5 1.25-.5-1.25-1.25-.5 1.25-.5.5-1.25z"/>` +
				`</svg>`,
		)),
	}
	ContextIcon = IconRef{
		Symbol: "brain.head.profile",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.25 2.75a2.5 2.5 0 0 0-2.5 2.5v.4a2 2 0 0 0-1.5 1.95 2 2 0 0 0 1.25 1.85v1.3a2.25 2.25 0 0 0 2.25 2.25H8V2.75z"/>` +
				`<path d="M9.75 2.75a2.5 2.5 0 0 1 2.5 2.5v.4a2 2 0 0 1 1.5 1.95 2 2 0 0 1-1.25 1.85v1.3A2.25 2.25 0 0 1 10.25 13H8V2.75z"/>` +
				`</svg>`,
		)),
	}
	DiagramIcon = IconRef{
		Symbol: "chart.xyaxis.line",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 2.75v10.5h11"/><path d="m4.75 10.25 2.6-3.1 2.3 1.75 3.1-4.15"/>` +
				`</svg>`,
		)),
	}
	GitIcon = IconRef{
		Symbol: "arrow.triangle.branch",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="4.75" cy="3.5" r="1.45"/><circle cx="4.75" cy="12.5" r="1.45"/><circle cx="11.25" cy="6" r="1.45"/>` +
				`<path d="M4.75 5v6M11.25 7.5A3.25 3.25 0 0 1 8 10.75H4.75"/>` +
				`</svg>`,
		)),
	}
	CopyContextIcon = IconRef{
		Symbol: "doc.on.clipboard",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="3" y="3" width="10" height="11.25" rx="1.75"/>` +
				`<path d="M6 3V2.25A.75.75 0 0 1 6.75 1.5h2.5a.75.75 0 0 1 .75.75V3M5.75 7.5h4.5M5.75 10.5h3"/>` +
				`</svg>`,
		)),
	}
	JsonlIcon = IconRef{
		Symbol: "list.bullet.rectangle",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<rect x="2" y="2.75" width="12" height="10.5" rx="1.75"/><path d="M4.75 6h.01M7 6h4.25M4.75 8.5h.01M7 8.5h4.25M4.75 11h.01M7 11h3"/>` +
				`</svg>`,
		)),
	}
	WireInspectorIcon = IconRef{
		Symbol: "waveform.path.ecg",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M1.75 8.5h2.7l1.55-4.3 2.15 7.4 1.75-4.4 1.15 1.3h3.2"/>` +
				`</svg>`,
		)),
	}
	NotebookIcon = IconRef{
		Symbol: "book.closed",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.5 2.5h8.25a1.5 1.5 0 0 1 1.5 1.5v8.5a1.5 1.5 0 0 1-1.5 1.5H3.5a1 1 0 0 1-1-1V3.5a1 1 0 0 1 1-1z"/>` +
				`<path d="M5.5 2.5v11.5"/>` +
				`</svg>`,
		)),
	}
	PatchIcon = IconRef{
		Symbol: "plus.forwardslash.minus",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<path d="M4.5 2.75v3.5M2.75 4.5h3.5M12.5 3.25 3.5 12.75M9.5 11.5h3.75"/>` +
				`</svg>`,
		)),
	}
	SqliteIcon = IconRef{
		Symbol: "cylinder",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35">` +
				`<ellipse cx="8" cy="4" rx="4.75" ry="1.85"/><path d="M3.25 4v8c0 1.02 2.13 1.85 4.75 1.85s4.75-.83 4.75-1.85V4"/>` +
				`<path d="M3.25 8c0 1.02 2.13 1.85 4.75 1.85s4.75-.83 4.75-1.85"/>` +
				`</svg>`,
		)),
	}
	ConfigIcon = IconRef{
		Symbol: "curlybraces",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.5 2.75a1.5 1.5 0 0 0-1.5 1.5v2.3A1.45 1.45 0 0 1 2.75 8 1.45 1.45 0 0 1 4 9.45v2.3a1.5 1.5 0 0 0 1.5 1.5"/>` +
				`<path d="M10.5 2.75a1.5 1.5 0 0 1 1.5 1.5v2.3A1.45 1.45 0 0 0 13.25 8 1.45 1.45 0 0 0 12 9.45v2.3a1.5 1.5 0 0 1-1.5 1.5"/>` +
				`</svg>`,
		)),
	}
	EnvIcon = IconRef{
		Symbol: "key.fill",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="5.25" cy="9.5" r="2.75"/><path d="m7.3 7.5 5.7-5.7M11 3.8l1.6 1.6M9.4 5.4l1.4 1.4"/>` +
				`</svg>`,
		)),
	}
	ExplorerIcon = IconRef{
		Symbol: "list.bullet.indent",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<path d="M2.5 4.2h11M2.5 8h.01M5 8h8.5M2.5 11.8h.01M5 11.8h6.5"/>` +
				`</svg>`,
		)),
	}
	EyeIcon = IconRef{
		Symbol: "eye",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M1.75 8s2.5-4.25 6.25-4.25S14.25 8 14.25 8s-2.5 4.25-6.25 4.25S1.75 8 1.75 8z"/><circle cx="8" cy="8" r="1.85"/>` +
				`</svg>`,
		)),
	}
	EyeSlashIcon = IconRef{
		Symbol: "eye.slash",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.2 2.2 13.8 13.8M6.5 6.6a1.9 1.9 0 0 0 2.9 2.9M1.75 8c1.1-1.9 2.75-3.25 4.65-3.9M14.25 8c-.9 1.55-2.1 2.75-3.55 3.5"/>` +
				`</svg>`,
		)),
	}
	RefreshIcon = IconRef{
		Symbol: "arrow.clockwise",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.9 6.5A5.2 5.2 0 1 0 12.3 11"/><path d="M13.4 3.5v3.2h-3.2"/>` +
				`</svg>`,
		)),
	}
	LoopIcon = IconRef{
		Symbol: "repeat",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="m11.5 2.5 2 2-2 2M2.5 7.5V6a1.5 1.5 0 0 1 1.5-1.5h9.5M4.5 13.5l-2-2 2-2M13.5 8.5V10a1.5 1.5 0 0 1-1.5 1.5H2.5"/>` +
				`</svg>`,
		)),
	}
	FolderIcon = IconRef{
		Symbol: "folder",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2 4.25A1.5 1.5 0 0 1 3.5 2.75h2.9l1.35 1.5h4.75a1.5 1.5 0 0 1 1.5 1.5v6a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 2 11.75z"/>` +
				`</svg>`,
		)),
	}
	ExternalOpenIcon = IconRef{
		Symbol: "arrow.up.forward.square",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M7.2 2.75H4a1.5 1.5 0 0 0-1.5 1.5V12A1.5 1.5 0 0 0 4 13.5h7.75a1.5 1.5 0 0 0 1.5-1.5V8.8"/>` +
				`<path d="M9.5 2.75h3.75v3.75M13 3L7.25 8.75"/>` +
				`</svg>`,
		)),
	}
	WrapLinesIcon = IconRef{
		Symbol: "arrow.turn.down.left",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M13 3.5v4.25a2 2 0 0 1-2 2H3.5M6 7.25 3.25 9.75 6 12.25"/>` +
				`</svg>`,
		)),
	}
	TargetLineIcon = IconRef{
		Symbol: "arrow.right.to.line",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 8h7.75M7.75 5.25 10.5 8l-2.75 2.75M13.25 3.5v9"/>` +
				`</svg>`,
		)),
	}

	// Top-right T3 Code workspace header actions (shared 12.5x12.5 rounded-frame optical size).
	WSMenuHeaderIcon = IconRef{
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="1.75" width="12.5" height="12.5" rx="3"/>` +
				`<path d="M5 5.6h6M5 8h6M5 10.4h6"/>` +
				`</svg>`,
		)),
	}
	WSTerminalDrawerIcon = IconRef{
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="1.75" width="12.5" height="12.5" rx="3"/>` +
				`<path d="M2 10.2h12"/>` +
				`</svg>`,
		)),
	}
	WSChangesPanelIcon = IconRef{
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="1.75" width="12.5" height="12.5" rx="3"/>` +
				`<path d="M10.2 2v12"/>` +
				`</svg>`,
		)),
	}
	WSDeviceIcon = IconRef{
		Symbol: "laptopcomputer",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.5" y="3" width="11" height="7.5" rx="1.4"/><path d="M1.25 12.75h13.5"/>` +
				`</svg>`,
		)),
	}
	WSRemoteDesktopIcon = IconRef{
		Symbol: "display",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="2.25" width="12.5" height="8.75" rx="2"/>` +
				`<path d="M5.75 13.75h4.5M8 11v2.75"/>` +
				`</svg>`,
		)),
	}
	RDKeyboardIcon = IconRef{
		Symbol: "keyboard",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.5" y="3.25" width="13" height="9.5" rx="2"/>` +
				`<path d="M4 6.25h.01M6.65 6.25h.01M9.35 6.25h.01M12 6.25h.01M4.5 9.75h7"/>` +
				`</svg>`,
		)),
	}
	RDKeyboardHideIcon = IconRef{
		Symbol: "keyboard.chevron.compact.down",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="2.25" width="12.5" height="7.75" rx="1.75"/>` +
				`<path d="M4.5 5h.01M8 5h.01M11.5 5h.01M5 7.75h6M5.5 12.25L8 14l2.5-1.75"/>` +
				`</svg>`,
		)),
	}
	RDCursorIcon = IconRef{
		Symbol: "cursorarrow",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.5 2.25l9.25 5.25-4.35 1.35L7 13.25 3.5 2.25z"/>` +
				`</svg>`,
		)),
	}
	ChevronRightIcon = IconRef{
		Symbol: "chevron.right",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6 3.8L10.2 8 6 12.2"/>` +
				`</svg>`,
		)),
	}
	SquarePenIcon = IconRef{
		Symbol: "square.and.pencil",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M9.4 2.75H4a1.5 1.5 0 0 0-1.5 1.5v7.75a1.5 1.5 0 0 0 1.5 1.5h7.75a1.5 1.5 0 0 0 1.5-1.5V6.6"/>` +
				`<path d="M12.8 2.2a1.2 1.2 0 0 1 1.7 1.7L8.1 10.3l-2.3.6.6-2.3 6.4-6.4z"/>` +
				`</svg>`,
		)),
	}
	DiffIcon      = SquarePenIcon
	AudioWaveIcon = IconRef{
		Symbol: "waveform",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round">` +
				`<path d="M2.25 6.5v3M5 4.25v7.5M8 2.25v11.5M11 4.25v7.5M13.75 6.5v3"/>` +
				`</svg>`,
		)),
	}
	AgentArchiveIcon = IconRef{
		Symbol: "archivebox",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.25" y="3" width="11.5" height="2.75" rx="0.8"/>` +
				`<path d="M3.25 5.75v6.25a1.25 1.25 0 0 0 1.25 1.25h7a1.25 1.25 0 0 0 1.25-1.25V5.75"/>` +
				`<path d="M6.5 8.75h3"/>` +
				`</svg>`,
		)),
	}
	AgentUnarchiveIcon = IconRef{
		Symbol: "tray.and.arrow.up",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 9.25v3a1.5 1.5 0 0 0 1.5 1.5h8a1.5 1.5 0 0 0 1.5-1.5v-3"/>` +
				`<path d="M8 9.25V2.75M5.5 5.25 8 2.75l2.5 2.5"/>` +
				`</svg>`,
		)),
	}
	AgentBranchIcon = IconRef{
		Symbol: "arrow.triangle.branch",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="5" cy="3.8" r="1.6"/>` +
				`<circle cx="5" cy="12.2" r="1.6"/>` +
				`<circle cx="11.2" cy="5.5" r="1.6"/>` +
				`<path d="M5 5.4v5.2M11.2 7.1c0 2.4-6.2 1.6-6.2 3.5"/>` +
				`</svg>`,
		)),
	}
	NavBackIcon = IconRef{
		Symbol: "arrow.left",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.75 8H3.4M7.2 4.1L3.3 8l3.9 3.9"/>` +
				`</svg>`,
		)),
	}
	AgentBoltIcon = IconRef{
		Symbol: "bolt.fill",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<path d="M9.1 1.6L3.4 9.1h4.1l-.7 5.3 5.8-7.5H8.5l.6-5.3z"/>` +
				`</svg>`,
		)),
	}
	AgentResetIcon = IconRef{
		Symbol: "arrow.counterclockwise",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.1 6.5A5.2 5.2 0 1 1 3.7 11"/>` +
				`<path d="M2.6 3.5v3.2h3.2"/>` +
				`</svg>`,
		)),
	}
	AgentTrashIcon = IconRef{
		Symbol: "trash",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.75 4.25h10.5M6 4.25V2.75a.75.75 0 0 1 .75-.75h2.5a.75.75 0 0 1 .75.75v1.5"/>` +
				`<path d="M4 4.25l.65 8.1a1.25 1.25 0 0 0 1.25 1.15h4.2a1.25 1.25 0 0 0 1.25-1.15l.65-8.1"/>` +
				`</svg>`,
		)),
	}
	ExtensionIcon = IconRef{
		Symbol: "puzzlepiece.extension",
		Weight: sfsymbols.Regular,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.2 3.2h2.2a1.4 1.4 0 1 1 2.8 0h2.2a1.1 1.1 0 0 1 1.1 1.1v2.2a1.4 1.4 0 1 1 0 2.8v2.2a1.1 1.1 0 0 1-1.1 1.1H9.2a1.4 1.4 0 1 1-2.8 0H4.2a1.1 1.1 0 0 1-1.1-1.1V4.3a1.1 1.1 0 0 1 1.1-1.1z"/>` +
				`</svg>`,
		)),
	}
	FolderOpenIcon = IconRef{
		Symbol: "folder.fill",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2 4.25A1.5 1.5 0 0 1 3.5 2.75h2.6l1.2 1.35h4.7a1.5 1.5 0 0 1 1.5 1.5v.9"/>` +
				`<path d="M1.75 7.1a1 1 0 0 1 .98-.8h10.54a1 1 0 0 1 .98 1.2l-.9 4.5a1.5 1.5 0 0 1-1.47 1.2H3.48a1.5 1.5 0 0 1-1.47-1.2l-.26-4.9Z"/>` +
				`</svg>`,
		)),
	}
	NewFileIcon = IconRef{
		Symbol: "doc.badge.plus",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8.75 2.25H4.25a1.25 1.25 0 0 0-1.25 1.25v9a1.25 1.25 0 0 0 1.25 1.25h4.5"/>` +
				`<path d="M8.75 2.25v2.75h2.75"/>` +
				`<path d="M11.75 9.25v4M9.75 11.25h4"/>` +
				`</svg>`,
		)),
	}
	NewFolderIcon = IconRef{
		Symbol: "folder.badge.plus",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8.5 13H3.5A1.5 1.5 0 0 1 2 11.5V4.25a1.5 1.5 0 0 1 1.5-1.5h2.75l1.3 1.4h4.95a1.5 1.5 0 0 1 1.5 1.5V8"/>` +
				`<path d="M11.75 9.5v4M9.75 11.5h4"/>` +
				`</svg>`,
		)),
	}
	SortIcon = IconRef{
		Symbol: "arrow.up.arrow.down",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5 13V3.25M2.75 5.5 5 3.25 7.25 5.5"/>` +
				`<path d="M11 3v9.75M8.75 10.5 11 12.75l2.25-2.25"/>` +
				`</svg>`,
		)),
	}
	CollapseAllIcon = IconRef{
		Symbol: "rectangle.compress.vertical",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3 8h10"/>` +
				`<path d="M8 2.25v3.5M6 4.1 8 6l2-1.9"/>` +
				`<path d="M8 13.75v-3.5M6 11.9 8 10l2 1.9"/>` +
				`</svg>`,
		)),
	}
	OutlineIcon = IconRef{
		Symbol: "list.dash.header.rectangle",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.25" y="2.5" width="11.5" height="3" rx="0.8"/>` +
				`<path d="M3 8.75h1.5M6.5 8.75h6.5M4.5 12h1.5M8 12h5"/>` +
				`</svg>`,
		)),
	}
	RevealInTreeIcon = IconRef{
		Symbol: "sidebar.left",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="2.5" width="12.5" height="11" rx="2"/>` +
				`<path d="M6 2.5v11M3.5 5.5h1M3.5 8h1M3.5 10.5h1"/>` +
				`</svg>`,
		)),
	}
	SaveIcon = IconRef{
		Symbol: "square.and.arrow.down",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 2.25v7.5M5.5 7.25 8 9.75l2.5-2.5"/>` +
				`<path d="M3 10.25v2.25a1.25 1.25 0 0 0 1.25 1.25h7.5A1.25 1.25 0 0 0 13 12.5v-2.25"/>` +
				`</svg>`,
		)),
	}
	ShareIcon = IconRef{
		Symbol: "square.and.arrow.up",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 9.75v-7.5M5.5 4.75 8 2.25l2.5 2.5"/>` +
				`<path d="M5 6.75H4.25A1.25 1.25 0 0 0 3 8v4.5a1.25 1.25 0 0 0 1.25 1.25h7.5A1.25 1.25 0 0 0 13 12.5V8a1.25 1.25 0 0 0-1.25-1.25H11"/>` +
				`</svg>`,
		)),
	}
	ZoomInIcon  = RDZoomInIcon
	ZoomOutIcon = RDZoomOutIcon
)

// NotificationStatusGlyph draws a compact circular status badge for notification rows.
// Full-color Kubai artwork is reserved for settings categories and application identity.
func NotificationStatusGlyph(c *ui.Context, p Palette, name string) {
	icon, color := StatusWorkingIcon, p.Info
	switch name {
	case "blocked":
		icon, color = StatusBlockedIcon, p.Warning
	case "error":
		icon, color = StatusErrorIcon, p.Danger
	case "done":
		icon, color = StatusDoneIcon, p.Success
	}
	ui.Box(c).Size(22, 22).Radius(11).Background(color).Shrink(0).Center().Children(func() {
		icon.StandardView(c, p.Canvas)
	})
}
