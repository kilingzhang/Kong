package previewfmt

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
)

const (
	mermaidMaxSourceBytes = 64 << 10
	mermaidRenderTimeout  = 2 * time.Second
	mermaidCacheLimit     = 128
	mermaidVarMaxDepth    = 32
	mermaidMinVarsLimit   = 1 << 20
)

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

type mermaidRenderCache struct {
	mu      sync.Mutex
	entries map[mermaidCacheKey]*MermaidRendered
	order   []mermaidCacheKey
}

var globalMermaidCache = &mermaidRenderCache{
	entries: make(map[mermaidCacheKey]*MermaidRendered),
}

func (mc *mermaidRenderCache) get(k mermaidCacheKey) (*MermaidRendered, bool) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	v, ok := mc.entries[k]
	return v, ok
}

func (mc *mermaidRenderCache) put(k mermaidCacheKey, v *MermaidRendered) {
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

// MermaidPalette carries the resolved UI palette colors needed for Mermaid theming.
type MermaidPalette struct {
	Canvas         ui.Color
	SurfaceSubtle  ui.Color
	SurfaceRaised  ui.Color
	Text           ui.Color
	Muted          ui.Color
	BorderStrong   ui.Color
	Accent         ui.Color
	Danger         ui.Color
	Info           ui.Color
	Success        ui.Color
	Warning        ui.Color
	PixelSecondary ui.Color
	PixelTertiary  ui.Color
}

type MermaidThemeKey = mermaidThemeKey

type mermaidBitmapKey struct {
	w, h int
}

type MermaidRendered struct {
	SVG         *ui.SVG
	RawSVG      string
	Width       float32
	Height      float32
	DiagramType pele.DiagramType
	ErrMsg      string

	bitmapMu    sync.Mutex
	bitmaps     map[mermaidBitmapKey]*ui.Bitmap
	bitmapOrder []mermaidBitmapKey
}

const mermaidBitmapCachePerDiagram = 4

// RasterizedBitmap returns a cached rasterized *ui.Bitmap of the Mermaid SVG at
// exact pixel dimensions pw x ph. Caching a stable Bitmap avoids subpixel
// scroll-snap ±1px cache misses and MyGo's 30-frame SVG picture eviction that
// would otherwise re-rasterize the full SVG synchronously on the UI thread.
func (r *MermaidRendered) RasterizedBitmap(pw, ph int) *ui.Bitmap {
	if r == nil || r.SVG == nil || pw <= 0 || ph <= 0 {
		return nil
	}
	if pw > 4096 {
		pw = 4096
	}
	if ph > 4096 {
		ph = 4096
	}
	key := mermaidBitmapKey{w: pw, h: ph}
	r.bitmapMu.Lock()
	if bm, ok := r.bitmaps[key]; ok {
		r.bitmapMu.Unlock()
		return bm
	}
	r.bitmapMu.Unlock()

	rgba := r.SVG.Image(pw, ph, nil)
	if rgba == nil {
		return nil
	}
	bm := ui.NewBitmap(rgba)

	r.bitmapMu.Lock()
	if r.bitmaps == nil {
		r.bitmaps = make(map[mermaidBitmapKey]*ui.Bitmap, mermaidBitmapCachePerDiagram)
	}
	if existing, ok := r.bitmaps[key]; ok {
		r.bitmapMu.Unlock()
		return existing
	}
	if len(r.bitmapOrder) >= mermaidBitmapCachePerDiagram {
		evict := r.bitmapOrder[0]
		r.bitmapOrder = r.bitmapOrder[1:]
		delete(r.bitmaps, evict)
	}
	r.bitmaps[key] = bm
	r.bitmapOrder = append(r.bitmapOrder, key)
	r.bitmapMu.Unlock()
	return bm
}

func MermaidDiagramBg(dark bool, p MermaidPalette) ui.Color {
	if dark {
		return mermaidMixColor(p.Canvas, p.SurfaceSubtle, 0.45)
	}
	return p.SurfaceRaised
}

func MermaidThemeFor(dark bool, p MermaidPalette, uiFont, monoFont string) MermaidThemeKey {
	bg := MermaidDiagramBg(dark, p)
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

func RenderMermaidSVG(c *ui.Context, code string, theme MermaidThemeKey) *MermaidRendered {
	return renderMermaidSVGWithTheme(c, code, theme)
}

func MermaidDiagramTypeLabel(t pele.DiagramType) string { return mermaidDiagramTypeLabel(t) }
func PrepareMermaidSVG(raw string, theme map[string]string) (string, error) {
	return prepareMermaidSVG(raw, theme)
}
func ResolveMermaidVars(svg string, theme map[string]string, post ...func(string) string) (string, error) {
	return resolveMermaidVars(svg, theme, post...)
}
func ResolveMermaidColorMix(value string) string { return resolveMermaidColorMix(value) }
func PromoteMermaidRectRadii(svg string) string  { return promoteMermaidRectRadii(svg) }

func (k mermaidThemeKey) PeleVars() map[string]string {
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

func renderMermaidSVGWithTheme(c *ui.Context, code string, theme mermaidThemeKey) *MermaidRendered {
	key := mermaidCacheKey{code: code, theme: theme}
	if cached, ok := globalMermaidCache.get(key); ok {
		return cached
	}
	res := buildMermaidSVG(c, code, theme)
	globalMermaidCache.put(key, res)
	return res
}

func buildMermaidSVG(c *ui.Context, code string, theme mermaidThemeKey) *MermaidRendered {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" || len(code) > mermaidMaxSourceBytes {
		return &MermaidRendered{ErrMsg: "empty or oversized diagram"}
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
		return &MermaidRendered{ErrMsg: err.Error()}
	}
	vars := theme.PeleVars()
	processed, err := prepareMermaidSVG(out.SVG, vars)
	if err != nil {
		return &MermaidRendered{ErrMsg: err.Error()}
	}
	parsed, err := ui.ParseSVG([]byte(processed))
	if err != nil {
		return &MermaidRendered{ErrMsg: err.Error()}
	}
	w, h := parsed.Size()
	if w <= 0 {
		w = float32(out.Width)
	}
	if h <= 0 {
		h = float32(out.Height)
	}
	if w <= 0 || h <= 0 {
		return &MermaidRendered{ErrMsg: "invalid diagram dimensions"}
	}
	return &MermaidRendered{
		SVG:         parsed,
		RawSVG:      processed,
		Width:       w,
		Height:      h,
		DiagramType: out.Type,
	}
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
