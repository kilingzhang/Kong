package main

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	pele "github.com/Broderick-Westrope/pele-go"
	_ "github.com/Broderick-Westrope/pele-go/all"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const (
	mermaidMaxSourceBytes = 64 << 10
	mermaidRenderTimeout  = 2 * time.Second
	mermaidBlockMaxHeight = 560
	mermaidMinFitScale    = 0.68
	mermaidScrollScale    = 0.78
	mermaidCacheLimit     = 128
	mermaidVarMaxDepth    = 32
	mermaidMinVarsLimit   = 1 << 20
)

type mermaidCardState struct {
	showSource bool
	cardHandle ui.Handle
}

type mermaidThemeKey struct {
	dark          bool
	bg            ui.Color
	fg            ui.Color
	muted         ui.Color
	line          ui.Color
	surface       ui.Color
	surfaceAlt    ui.Color
	border        ui.Color
	accent        ui.Color
	danger        ui.Color
	info          ui.Color
	success       ui.Color
	warning       ui.Color
	pixelSec      ui.Color
	pixelTertiary ui.Color
	uiFont        string
	monoFont      string
}

type mermaidCacheKey struct {
	code  string
	theme mermaidThemeKey
}

type mermaidRendered struct {
	svg         *ui.SVG
	rawSVG      string
	width       float32
	height      float32
	diagramType pele.DiagramType
	errMsg      string
}

type mermaidRenderCache struct {
	mu      sync.Mutex
	entries map[mermaidCacheKey]*mermaidRendered
	order   []mermaidCacheKey
}

var globalMermaidCache = &mermaidRenderCache{
	entries: make(map[mermaidCacheKey]*mermaidRendered),
}

func (mc *mermaidRenderCache) get(k mermaidCacheKey) (*mermaidRendered, bool) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	v, ok := mc.entries[k]
	return v, ok
}

func (mc *mermaidRenderCache) put(k mermaidCacheKey, v *mermaidRendered) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if _, exists := mc.entries[k]; exists {
		mc.entries[k] = v
		return
	}
	if len(mc.order) >= mermaidCacheLimit {
		evict := mc.order[0]
		mc.order = mc.order[1:]
		delete(mc.entries, evict)
	}
	mc.entries[k] = v
	mc.order = append(mc.order, k)
}

type mermaidContextMeasurer struct {
	mu       sync.Mutex
	measure  func(ui.Span) float32
	uiFont   string
	monoFont string
}

func (m *mermaidContextMeasurer) Width(text string, size float64, style pele.Style) float64 {
	if text == "" {
		return 0
	}
	if m == nil || m.measure == nil {
		return pele.DefaultMeasurer().Width(text, size, style)
	}
	eff := size
	if style&(pele.Sub|pele.Sup) != 0 {
		eff = size / 1.2
	}
	font := m.uiFont
	if style&pele.Mono != 0 {
		font = m.monoFont
	}
	weight := 400
	if style&pele.Bold != 0 {
		weight = 600
	}
	italic := style&pele.Italic != 0
	m.mu.Lock()
	w := m.measure(ui.Span{
		Text:   text,
		Font:   font,
		Size:   float32(eff),
		Weight: weight,
		Italic: italic,
	})
	m.mu.Unlock()
	if w <= 0 {
		return pele.DefaultMeasurer().Width(text, size, style)
	}
	return float64(w)
}

func mermaidDiagramBg(dark bool, p uiPalette) ui.Color {
	if dark {
		return mermaidMixColor(p.Canvas, p.SurfaceSubtle, 0.45)
	}
	return p.SurfaceRaised
}

func mermaidThemeKeyFor(dark bool, p uiPalette, uiFont, monoFont string) mermaidThemeKey {
	bg := mermaidDiagramBg(dark, p)
	var line, surface, surfaceAlt, border ui.Color
	if dark {
		line = mermaidMixColor(p.Muted, p.Text, 0.22)
		surface = p.SurfaceRaised
		surfaceAlt = mermaidMixColor(p.SurfaceSubtle, p.SurfaceRaised, 0.36)
		border = mermaidMixColor(p.BorderStrong, p.Muted, 0.28)
	} else {
		line = mermaidMixColor(p.Muted, p.BorderStrong, 0.22)
		surface = mermaidMixColor(p.SurfaceRaised, p.SurfaceSubtle, 0.65)
		surfaceAlt = p.SurfaceSubtle
		border = p.BorderStrong
	}
	return mermaidThemeKey{
		dark:          dark,
		bg:            bg,
		fg:            p.Text,
		muted:         p.Muted,
		line:          line,
		surface:       surface,
		surfaceAlt:    surfaceAlt,
		border:        border,
		accent:        p.Accent,
		danger:        p.Danger,
		info:          p.Info,
		success:       p.Success,
		warning:       p.Warning,
		pixelSec:      p.PixelSecondary,
		pixelTertiary: p.PixelTertiary,
		uiFont:        uiFont,
		monoFont:      monoFont,
	}
}

func (k mermaidThemeKey) peleVars() map[string]string {
	uiFont := strings.TrimSpace(k.uiFont)
	if uiFont == "" {
		uiFont = "sans-serif"
	}
	monoFont := strings.TrimSpace(k.monoFont)
	if monoFont == "" {
		monoFont = "monospace"
	}
	return map[string]string{
		"pele-bg":          mermaidColorHex(k.bg),
		"pele-fg":          mermaidColorHex(k.fg),
		"pele-muted":       mermaidColorHex(k.muted),
		"pele-line":        mermaidColorHex(k.line),
		"pele-surface":     mermaidColorHex(k.surface),
		"pele-surface-alt": mermaidColorHex(k.surfaceAlt),
		"pele-border":      mermaidColorHex(k.border),
		"pele-accent":      mermaidColorHex(k.accent),
		"pele-critical":    mermaidColorHex(k.danger),
		"pele-error":       mermaidColorHex(k.danger),
		"pele-radius":      "7px",
		"pele-font":        uiFont,
		"pele-font-mono":   monoFont,
		"pele-series-1":    mermaidColorHex(k.accent),
		"pele-series-2":    mermaidColorHex(k.info),
		"pele-series-3":    mermaidColorHex(k.success),
		"pele-series-4":    mermaidColorHex(k.pixelSec),
		"pele-series-5":    mermaidColorHex(k.warning),
		"pele-series-6":    mermaidColorHex(k.pixelTertiary),
		"pele-series-7":    mermaidColorHex(k.danger),
		"pele-series-8":    mermaidColorHex(k.muted),
	}
}

func renderMermaidSVG(c *ui.Context, code string, dark bool, p uiPalette, uiFont, monoFont string) *mermaidRendered {
	theme := mermaidThemeKeyFor(dark, p, uiFont, monoFont)
	key := mermaidCacheKey{code: code, theme: theme}
	if cached, ok := globalMermaidCache.get(key); ok {
		return cached
	}
	res := buildMermaidSVG(c, code, theme)
	globalMermaidCache.put(key, res)
	return res
}

func buildMermaidSVG(c *ui.Context, code string, theme mermaidThemeKey) *mermaidRendered {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" || len(code) > mermaidMaxSourceBytes {
		return &mermaidRendered{errMsg: "empty or oversized diagram"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), mermaidRenderTimeout)
	defer cancel()

	var measurer pele.TextMeasurer
	if c != nil {
		measurer = &mermaidContextMeasurer{
			measure: func(span ui.Span) float32 {
				w, _ := c.MeasureText(0, span)
				return w
			},
			uiFont:   theme.uiFont,
			monoFont: theme.monoFont,
		}
	} else {
		measurer = pele.DefaultMeasurer()
	}

	opts := pele.Options{
		Measurer:   measurer,
		FontSize:   pele.Ptr(13.0),
		Padding:    pele.Ptr(18.0),
		Responsive: pele.Ptr(false),
		Images:     pele.Ptr(false),
		Links:      pele.Ptr(false),
	}
	if f := strings.TrimSpace(theme.uiFont); f != "" {
		opts.FontFamily = pele.Ptr(f)
	}
	if m := strings.TrimSpace(theme.monoFont); m != "" {
		opts.FontFamilyMono = pele.Ptr(m)
	}

	out, err := pele.Render(ctx, code, opts)
	if err != nil {
		return &mermaidRendered{errMsg: err.Error()}
	}
	vars := theme.peleVars()
	processed, err := prepareMermaidSVG(out.SVG, vars)
	if err != nil {
		return &mermaidRendered{errMsg: err.Error()}
	}
	parsed, err := ui.ParseSVG([]byte(processed))
	if err != nil {
		return &mermaidRendered{errMsg: err.Error()}
	}
	w, h := parsed.Size()
	if w <= 0 {
		w = float32(out.Width)
	}
	if h <= 0 {
		h = float32(out.Height)
	}
	if w <= 0 || h <= 0 {
		return &mermaidRendered{errMsg: "invalid diagram dimensions"}
	}
	return &mermaidRendered{
		svg:         parsed,
		rawSVG:      processed,
		width:       w,
		height:      h,
		diagramType: out.Type,
	}
}

func (a *app) renderMermaidBlock(c *ui.Context, p uiPalette, b *markdown.CodeBlockView) {
	tx := a.tx(c)
	if b.Open {
		markdown.DefaultCodeBlock(c, b)
		return
	}
	dark := c.Theme().Dark
	code := b.Code()
	res := renderMermaidSVG(c, code, dark, p, a.uiFontFamily(), a.monoFontFamily())
	if res == nil || res.svg == nil {
		col := ui.Column(c.Key("fp-mermaid-unsupported-" + strconv.Itoa(b.Index))).FillWidth().Gap(4)
		col.Children(func() {
			ui.Text(c, tx.FilePreviewMermaidUnsupported()).FontSize(10.5).TextColor(p.Tertiary).SingleLine()
			markdown.DefaultCodeBlock(c, b)
		})
		return
	}

	diagramBg := mermaidDiagramBg(dark, p)
	keyPrefix := "fp-mermaid-" + strconv.Itoa(b.Index)
	card := ui.Column(c.Key(keyPrefix)).FillWidth().Radius(10).
		Background(diagramBg).Border(0.5, p.Border).Clip()
	st := ui.Local(card, "mermaid-card-state", func() mermaidCardState { return mermaidCardState{} })
	if st != nil {
		card.Bind(&st.cardHandle)
	}
	showSource := st != nil && st.showSource
	lastW := ui.Local(c.Root(), "mermaid-last-avail-w", func() float32 { return 0 })
	var availW float32
	if st != nil {
		availW = st.cardHandle.Bounds(c).W
	}
	if availW > 0 {
		*lastW = availW
	} else if *lastW > 0 {
		availW = *lastW
	} else {
		availW = a.agentChatColumnMaxWidth(a.estimatedCanvasWidth(c))
	}

	typeLabel := mermaidDiagramTypeLabel(res.diagramType)
	previewTitle := "Mermaid"
	if typeLabel != "" {
		previewTitle = "Mermaid · " + typeLabel
	}
	openLightbox := func() {
		a.openImagePreview(
			previewTitle,
			res.svg,
			max(1, int(math.Ceil(float64(res.width)))),
			max(1, int(math.Ceil(float64(res.height)))),
			0,
			nil,
		)
	}

	card.Children(func() {
		header := ui.Row(c.Key(keyPrefix+"-head")).FillWidth().
			Padding(5, 10).AlignItems(ui.Center).Gap(6).
			Background(p.SurfaceSubtle)
		header.Children(func() {
			diagramIcon.standardView(c, p.Accent)
			ui.Text(c, "Mermaid").FontSize(11).FontWeight(600).TextColor(p.Text.Alpha(0.84)).SingleLine().Unselectable()
			if typeLabel != "" {
				ui.Text(c, "· "+typeLabel).FontSize(10.5).TextColor(p.Tertiary).SingleLine().Unselectable()
			}
			ui.Spacer(c)

			toggleLabel := tx.FilePreviewModeSource()
			if showSource {
				toggleLabel = tx.FilePreviewModeRendered()
			}
			toggleBtn := mermaidHeaderActionButton(c, keyPrefix+"-toggle", toggleLabel, toggleLabel, p, func() {
				if st != nil {
					st.showSource = !st.showSource
				}
			})
			toggleBtn.Children(func() {
				ui.Text(c, toggleLabel).FontSize(10.5).FontWeight(500).SingleLine().Unselectable()
			})

			if !showSource {
				zoomTip := tx.AgentImagePreviewZoomIn()
				zoomBtn := mermaidHeaderActionButton(c, keyPrefix+"-zoom", zoomTip, zoomTip, p, openLightbox)
				zoomBtn.Children(func() {
					zoomIcon.standardView(c, p.Muted)
				})
			}

			b.CopyButton(c)
		})

		ui.Box(c).FillWidth().Height(0.5).Background(p.Border)

		if showSource {
			ui.Column(c.Key(keyPrefix + "-src")).FillWidth().Background(p.SurfaceSubtle).Children(func() {
				b.Body(c)
			})
			return
		}

		innerW := max(availW-20, 0)
		fitScale := float32(1)
		if innerW > 0 && res.width > innerW {
			fitScale = innerW / res.width
		}
		fitH := res.height * fitScale
		needsHScroll := innerW > 0 && fitScale < mermaidMinFitScale
		needsVScroll := fitH > mermaidBlockMaxHeight
		switch {
		case needsVScroll:
			scale := float32(1)
			if innerW > 0 && res.width > innerW {
				scale = max(mermaidScrollScale, min(float32(1), innerW/res.width))
			}
			dispW := res.width * scale
			dispH := res.height * scale
			scroll := ui.ScrollBoth(c.Key(keyPrefix + "-scroll")).
				FillWidth().MaxHeight(mermaidBlockMaxHeight).MinHeight(80)
			scroll.Children(func() {
				wrap := ui.Box(c.Key(keyPrefix+"-canvas-wrap")).
					Size(dispW, dispH).Shrink(0).Margin(0, ui.Auto).
					Cursor(ui.CursorZoomIn).Tooltip(tx.AgentImagePreviewZoomIn())
				wrap.Children(func() {
					ui.Image(c.Key(keyPrefix+"-svg"), res.svg).
						Size(dispW, dispH).Fit(ui.Contain).
						Role(ui.RoleImage).Label(previewTitle)
				})
				if wrap.Clicked() {
					openLightbox()
				}
			})
		case needsHScroll:
			scale := min(float32(1), max(mermaidScrollScale, fitScale))
			dispW := res.width * scale
			dispH := res.height * scale
			scroll := ui.ScrollHorizontal(c.Key(keyPrefix+"-hscroll")).
				FillWidth().Padding(6, 10)
			scroll.Children(func() {
				wrap := ui.Box(c.Key(keyPrefix+"-canvas-wrap")).
					Size(dispW, dispH).Shrink(0).
					Cursor(ui.CursorZoomIn).Tooltip(tx.AgentImagePreviewZoomIn())
				wrap.Children(func() {
					ui.Image(c.Key(keyPrefix+"-svg"), res.svg).
						Size(dispW, dispH).Fit(ui.Contain).
						Role(ui.RoleImage).Label(previewTitle)
				})
				if wrap.Clicked() {
					openLightbox()
				}
			})
		default:
			stage := ui.Column(c.Key(keyPrefix+"-stage")).FillWidth().
				Padding(6, 10).AlignItems(ui.Center)
			stage.Children(func() {
				img := ui.Image(c.Key(keyPrefix+"-svg"), res.svg).
					FillWidth().MaxWidth(res.width).MaxHeight(mermaidBlockMaxHeight).
					AspectRatio(res.width/res.height).Fit(ui.Contain).
					Cursor(ui.CursorZoomIn).Tooltip(tx.AgentImagePreviewZoomIn()).
					Role(ui.RoleImage).Label(previewTitle)
				if img.Clicked() {
					openLightbox()
				}
			})
		}
	})
}

func mermaidHeaderActionButton(c *ui.Context, key, label, tooltip string, p uiPalette, onClick func()) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).
		Padding(3, 7).Radius(5).Gap(4).AlignItems(ui.Center).
		Label(label).Tooltip(tooltip).TextColor(p.Muted)
	if btn.Pressed() {
		btn.Background(p.Pressed).TextColor(p.Text)
	} else if btn.Hovered() {
		btn.Background(p.Hover).TextColor(p.Text)
	}
	btn.OnClick(onClick)
	return btn
}

func mermaidDiagramTypeLabel(t pele.DiagramType) string {
	switch t {
	case "flowchart":
		return "Flowchart"
	case "sequence":
		return "Sequence"
	case "state":
		return "State"
	case "class":
		return "Class"
	case "er":
		return "ER"
	case "gantt":
		return "Gantt"
	case "pie":
		return "Pie"
	case "mindmap":
		return "Mindmap"
	case "timeline":
		return "Timeline"
	case "git", "gitGraph":
		return "Git Graph"
	case "quadrant", "quadrantChart":
		return "Quadrant"
	case "xychart":
		return "XY Chart"
	case "architecture":
		return "Architecture"
	case "block":
		return "Block"
	case "c4":
		return "C4"
	case "kanban":
		return "Kanban"
	case "sankey":
		return "Sankey"
	case "journey":
		return "Journey"
	case "packet":
		return "Packet"
	case "radar":
		return "Radar"
	case "railroad":
		return "Railroad"
	case "requirement":
		return "Requirement"
	case "swimlane":
		return "Swimlane"
	case "treemap":
		return "Treemap"
	case "treeview", "treeView":
		return "Tree View"
	case "usecase":
		return "Use Case"
	case "venn":
		return "Venn"
	case "wardley":
		return "Wardley"
	case "agentflow":
		return "Agent Flow"
	case "cynefin":
		return "Cynefin"
	case "eventmodeling":
		return "Event Modeling"
	case "ishikawa":
		return "Ishikawa"
	case "info":
		return "Info"
	default:
		s := string(t)
		if s == "" {
			return ""
		}
		return strings.ToUpper(s[:1]) + s[1:]
	}
}

var (
	mermaidRootStyleRe = regexp.MustCompile(`^<svg(?:\s+[^\s=>]+="[^"]*")*?\s+style="([^"]*)"`)
	mermaidColorMixRe  = regexp.MustCompile(`color-mix\(\s*in\s+srgb\s*,\s*(#[0-9a-fA-F]{3,6})\s+([\d.]+)%\s*,\s*(#[0-9a-fA-F]{3,6})\s*\)`)
	mermaidRectTagRe   = regexp.MustCompile(`<rect\b[^>]*>`)
	mermaidStyleAttrRe = regexp.MustCompile(`\bstyle="([^"]*)"`)
)

// prepareMermaidSVG resolves Pele's CSS custom properties and color-mix()
// expressions against Kong's active palette, promotes CSS rx/ry on <rect> to
// XML attributes for MyGo's SVG compiler, and inserts an opaque themed
// background rect so diagrams render cleanly both inline and in the lightbox.
func prepareMermaidSVG(raw string, theme map[string]string) (string, error) {
	resolved, err := resolveMermaidVars(raw, theme, resolveMermaidColorMix)
	if err != nil {
		return "", err
	}
	resolved = promoteMermaidRectRadii(resolved)
	if bg := theme["pele-bg"]; bg != "" {
		resolved = injectMermaidBackgroundRect(resolved, bg)
	}
	return resolved, nil
}

func injectMermaidBackgroundRect(svg, bg string) string {
	if !strings.HasPrefix(svg, "<svg") {
		return svg
	}
	end := strings.IndexByte(svg, '>')
	if end < 0 {
		return svg
	}
	return svg[:end+1] + `<rect width="100%" height="100%" fill="` + bg + `"/>` + svg[end+1:]
}

func promoteMermaidRectRadii(svg string) string {
	return mermaidRectTagRe.ReplaceAllStringFunc(svg, func(tag string) string {
		m := mermaidStyleAttrRe.FindStringSubmatchIndex(tag)
		if m == nil {
			return tag
		}
		hasRxAttr := strings.Contains(tag, ` rx="`)
		hasRyAttr := strings.Contains(tag, ` ry="`)
		if hasRxAttr && hasRyAttr {
			return tag
		}
		styleVal := tag[m[2]:m[3]]
		var rx, ry string
		for _, decl := range splitMermaidTopLevel(styleVal, ';') {
			name, val, ok := strings.Cut(decl, ":")
			if !ok {
				continue
			}
			name = strings.TrimSpace(name)
			val = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(val), "px"))
			switch name {
			case "rx":
				if !hasRxAttr && val != "" {
					rx = val
				}
			case "ry":
				if !hasRyAttr && val != "" {
					ry = val
				}
			}
		}
		if rx == "" && ry == "" {
			return tag
		}
		var extra strings.Builder
		if rx != "" {
			extra.WriteString(` rx="`)
			extra.WriteString(rx)
			extra.WriteByte('"')
		}
		if ry != "" {
			extra.WriteString(` ry="`)
			extra.WriteString(ry)
			extra.WriteByte('"')
		}
		if strings.HasSuffix(tag, "/>") {
			return tag[:len(tag)-2] + extra.String() + "/>"
		}
		return tag[:len(tag)-1] + extra.String() + ">"
	})
}

func resolveMermaidColorMix(value string) string {
	if !strings.Contains(value, "color-mix(") {
		return value
	}
	return mermaidColorMixRe.ReplaceAllStringFunc(value, func(expr string) string {
		m := mermaidColorMixRe.FindStringSubmatch(expr)
		if len(m) < 4 {
			return expr
		}
		a, okA := parseMermaidHex(m[1])
		b, okB := parseMermaidHex(m[3])
		pct, err := strconv.ParseFloat(m[2], 64)
		if !okA || !okB || err != nil {
			return expr
		}
		w := pct / 100
		r := uint8(math.Round(float64(a[0])*w + float64(b[0])*(1-w)))
		g := uint8(math.Round(float64(a[1])*w + float64(b[1])*(1-w)))
		bl := uint8(math.Round(float64(a[2])*w + float64(b[2])*(1-w)))
		return fmt.Sprintf("#%02x%02x%02x", r, g, bl)
	})
}

func parseMermaidHex(s string) ([3]uint8, bool) {
	s = strings.TrimPrefix(s, "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return [3]uint8{}, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return [3]uint8{}, false
	}
	return [3]uint8{uint8(v >> 16), uint8(v >> 8), uint8(v)}, true
}

func mermaidColorHex(c ui.Color) string {
	s := c.SRGB()
	return fmt.Sprintf("#%02x%02x%02x", s.R, s.G, s.B)
}

func mermaidMixColor(a, b ui.Color, t float64) ui.Color {
	sa, sb := a.SRGB(), b.SRGB()
	mix := func(x, y uint8) uint8 {
		v := math.Round(float64(x)*(1-t) + float64(y)*t)
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(v)
	}
	return ui.RGB(mix(sa.R, sb.R), mix(sa.G, sb.G), mix(sa.B, sb.B))
}

func resolveMermaidVars(svg string, theme map[string]string, post ...func(string) string) (string, error) {
	r := &mermaidVarResolver{
		defs:      make(map[string]string),
		resolved:  make(map[string]string),
		resolving: make(map[string]bool),
		limit:     max(4*len(svg), mermaidMinVarsLimit),
	}
	if m := mermaidRootStyleRe.FindStringSubmatch(svg); m != nil {
		for _, decl := range splitMermaidTopLevel(m[1], ';') {
			name, value, ok := strings.Cut(decl, ":")
			name = strings.TrimSpace(name)
			if ok && strings.HasPrefix(name, "--") {
				r.defs[name[2:]] = strings.TrimSpace(value)
			}
		}
	}
	for name, value := range theme {
		r.defs[name] = value
	}

	var out strings.Builder
	out.Grow(len(svg))
	inTag := false
	for svg != "" {
		if !inTag {
			i := strings.IndexByte(svg, '<')
			if i < 0 {
				out.WriteString(svg)
				return out.String(), nil
			}
			out.WriteString(svg[:i+1])
			svg, inTag = svg[i+1:], true
			continue
		}
		i := strings.IndexAny(svg, `>"'`)
		if i < 0 {
			out.WriteString(svg)
			return out.String(), nil
		}
		out.WriteString(svg[:i+1])
		quote := svg[i]
		svg = svg[i+1:]
		if quote == '>' {
			inTag = false
			continue
		}
		end := strings.IndexByte(svg, quote)
		if end < 0 {
			out.WriteString(svg)
			return out.String(), nil
		}
		value, err := r.substitute(svg[:end])
		if err != nil {
			return "", err
		}
		for _, f := range post {
			value = f(value)
		}
		out.WriteString(value)
		out.WriteByte(quote)
		if out.Len() > r.limit {
			return "", fmt.Errorf("mermaid css variables expand too large")
		}
		svg = svg[end+1:]
	}
	return out.String(), nil
}

func splitMermaidTopLevel(s string, sep rune) []string {
	var parts []string
	depth, start := 0, 0
	for i, r := range s {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case sep:
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	return append(parts, s[start:])
}

type mermaidVarResolver struct {
	defs      map[string]string
	resolved  map[string]string
	resolving map[string]bool
	limit     int
}

func (r *mermaidVarResolver) substitute(s string) (string, error) {
	var out strings.Builder
	for {
		idx := strings.Index(s, "var(")
		if idx < 0 {
			out.WriteString(s)
			return out.String(), nil
		}
		body, rest, ok := matchMermaidParen(s[idx+len("var("):])
		if !ok {
			out.WriteString(s)
			return out.String(), nil
		}
		out.WriteString(s[:idx])
		name, fallback, _ := strings.Cut(body, ",")
		value, err := r.lookup(strings.TrimPrefix(strings.TrimSpace(name), "--"), strings.TrimSpace(fallback))
		if err != nil {
			return "", err
		}
		out.WriteString(value)
		if out.Len() > r.limit {
			return "", fmt.Errorf("mermaid css variables expand too large")
		}
		s = rest
	}
}

func (r *mermaidVarResolver) lookup(name, fallback string) (string, error) {
	if value, ok := r.resolved[name]; ok {
		return value, nil
	}
	raw, ok := r.defs[name]
	if !ok || r.resolving[name] {
		return r.substitute(fallback)
	}
	if len(r.resolving) >= mermaidVarMaxDepth {
		return "", fmt.Errorf("mermaid css variables nest too deep")
	}
	r.resolving[name] = true
	value, err := r.substitute(raw)
	delete(r.resolving, name)
	if err != nil {
		return "", err
	}
	r.resolved[name] = value
	return value, nil
}

func matchMermaidParen(s string) (body, rest string, ok bool) {
	depth := 1
	for i, r := range s {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[:i], s[i+1:], true
			}
		}
	}
	return "", "", false
}
