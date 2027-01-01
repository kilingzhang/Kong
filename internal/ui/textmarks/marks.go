// Package textmarks finds what a text mentions that shows better than as
// words: a color with a swatch before it, a time or a schedule with dots
// under it, the status of a request in its color.
package textmarks

import (
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// Kind is what a Mark is.
type Kind string

const (
	Color    Kind = "color"
	Gradient Kind = "gradient"
	Time     Kind = "time"
	Schedule Kind = "cron"
)

// Mark is something a text mentions.
type Mark struct {
	Kind Kind
	// Raw is what the text says.
	Raw string
	// Color is the color, or a gradient's first, and Stops a gradient's.
	Color style.Color
	Stops []style.Color
	// At is the time.
	At time.Time
}

const scheme = "mark:"

// address is where a press on m goes, for Of to know it again.
func (m Mark) address() string { return scheme + string(m.Kind) + ":" + url.PathEscape(m.Raw) }

// Of returns the mark a link of a text goes to, or false for a link that is
// none.
func Of(address string) (Mark, bool) {
	rest, ok := strings.CutPrefix(address, scheme)
	if !ok {
		return Mark{}, false
	}
	kind, raw, _ := strings.Cut(rest, ":")
	raw, err := url.PathUnescape(raw)
	if err != nil {
		return Mark{}, false
	}
	m := Mark{Kind: Kind(kind), Raw: raw}
	switch m.Kind {
	case Color:
		m.Color, ok = ParseColor(raw, true)
	case Gradient:
		if m.Stops, ok = ParseGradient(raw); ok {
			m.Color = m.Stops[0]
		}
	case Time:
		m.At, ok = parseTime(raw, true)
	case Schedule:
		_, ok = ParseCron(raw)
	default:
		ok = false
	}
	return m, ok
}

// Look is what the marks of a text are drawn with.
type Look struct {
	// Theme is the text's, and Surface what it stands on.
	Theme   *markdown.Theme
	Surface style.Color
	Dark    bool
	// Pressable makes a link of each mark, whose address Of reads.
	Pressable bool
}

// Set has o show the marks in its text and its code, beside what it finds
// already, and keys to press as caps, in its Theme, which is l's.
func (l Look) Set(o *markdown.Options) {
	l.Theme.Key = l.key()
	before := o.Find
	o.Find = func(text string) []markdown.Found {
		found := l.find(text)
		if before != nil {
			found = append(before(text), found...)
		}
		return found
	}
	o.FindCode, o.FindCodeLine = l.findCode, l.findLine
}

// find finds the marks in the words of a paragraph.
func (l Look) find(text string) []markdown.Found {
	colors := strings.ContainsAny(text, "#rRhHoOlLcC")
	times := len(text) >= 20 && strings.ContainsRune(text, '-') && strings.ContainsAny(text, "Tt")
	var found []markdown.Found
	for pos := 0; pos < len(text) && (colors || times); {
		start, end := len(text)+1, 0
		var m Mark
		if colors {
			a, z, col, stops, ok := findNextColorLiteral(text, pos)
			if ok {
				start, end, m = a, z, Mark{Kind: Color, Color: col}
				if len(stops) >= 2 {
					m.Kind, m.Stops = Gradient, stops
				}
			}
			colors = ok
		}
		if times {
			a, z, at, ok := findNextTime(text, pos)
			if ok && a < start {
				start, end, m = a, z, Mark{Kind: Time, At: at}
			}
			times = ok
		}
		if end == 0 {
			break
		}
		m.Raw = text[start:end]
		found = append(found, l.found(m, start, end, false))
		pos = end
	}
	return found
}

// findCode finds the mark that code within text is.
func (l Look) findCode(code string) []markdown.Found {
	raw := strings.TrimSpace(code)
	m := Mark{Raw: raw}
	if stops, ok := ParseGradient(raw); ok {
		m.Kind, m.Color, m.Stops = Gradient, stops[0], stops
	} else if col, ok := ParseColor(raw, true); ok {
		m.Kind, m.Color = Color, col
	} else if accent, n, ok := parseHTTPBadge(code); ok {
		fg, bg := l.tint(accent, true)
		look := style.Of(style.TextColor(fg), style.FontWeight(l.Theme.StrongWeight))
		if bg.IsSet() {
			look = style.Of(look, style.Background(bg))
		}
		return []markdown.Found{{End: min(n, len(code)), Look: look}}
	} else if at, ok := parseTime(raw, true); ok {
		m.Kind, m.At = Time, at
	} else if _, ok := ParseCron(raw); ok {
		m.Kind = Schedule
	} else {
		return nil
	}
	return []markdown.Found{l.found(m, 0, len(code), true)}
}

// findLine finds the colors in a line of a code block, which only show.
func (l Look) findLine(line string) []markdown.Found {
	var found []markdown.Found
	for pos := 0; pos < len(line); {
		start, end, col, stops, ok := findNextColorLiteral(line, pos)
		if !ok {
			break
		}
		m := Mark{Kind: Color, Color: col, Stops: stops}
		if len(stops) >= 2 {
			m.Kind = Gradient
		}
		found = append(found, markdown.Found{Start: start, End: end, Lead: func(size float32) markdown.InlineObject {
			return l.swatch(m, max(7, size*0.64), 2, 0.5, max(2.5, size*0.22), size)
		}})
		pos = end
	}
	return found
}

// found is how m shows, in code or in words.
func (l Look) found(m Mark, start, end int, code bool) markdown.Found {
	f := markdown.Found{Start: start, End: end}
	if l.Pressable {
		f.Dest = m.address()
	}
	switch m.Kind {
	case Color, Gradient:
		fg, bg := l.tint(m.Color, code)
		f.Look = style.Of(style.TextColor(fg), still)
		if bg.IsSet() {
			f.Look = style.Of(f.Look, style.Background(bg))
		}
		f.Lead = func(size float32) markdown.InlineObject {
			gap := max(3, size*0.24)
			if code {
				gap = max(1, size*0.08) // the code keeps room of its own
			}
			h := max(7.5, size*0.66)
			return l.swatch(m, h, 2.2, max(1, h*0.14), gap, size)
		}
	default:
		f.Look = style.Of(style.DottedUnderline(true), style.DecorationColor(l.Theme.Muted.Alpha(0.55)))
	}
	return f
}

// tint returns the color words about raw are written in, readable on the
// text's surface, and the ground of code about it.
func (l Look) tint(raw style.Color, code bool) (fg, bg style.Color) {
	return colorLiteralPalette(raw, l.Surface, l.Theme.CodeBackground, l.Dark, code)
}

// still keeps a color without the line that a link gets under the pointer.
var still = style.Hover(style.Underline(false))

// key is the look of a key to press: a cap with an edge.
func (l Look) key() style.Attr {
	size := l.Theme.FontSize * 0.84
	ground, edge := float32(0.055), float32(0.22)
	if l.Dark {
		ground, edge = 0.11, 0.24
	}
	ink := l.Theme.Text
	return style.Of(style.FontSize(size), style.FontWeight(style.Medium), style.TextColor(ink.Alpha(0.92)),
		style.Background(ink.Alpha(ground)), style.BorderWidth(0.9), style.BorderColor(ink.Alpha(edge)),
		style.Padding(0.5, max(4, size*0.34)), style.Radius(max(4, size*0.32)))
}

// swatch is the color of m, or its gradient, wide times as wide as it is h
// high, with room before it and after it, beside text of a size.
func (l Look) swatch(m Mark, h, wide, before, after, size float32) markdown.InlineObject {
	w, draw := h, drawColor(m.Color, h, before, l.Dark, l.Theme.Text)
	if m.Kind == Gradient {
		w = h * wide
		draw = drawGradient(m.Stops, w, h, before, l.Dark, l.Theme.Text)
	}
	return markdown.InlineObject{Width: before + w + after, Height: size * 0.76, Depth: size * 0.14, Draw: draw}
}

func drawCheckerboard(pt *ui.Painter, sq ui.Rect, rad float32, dark bool) {
	cLight := style.RGB(240, 242, 246)
	cDark := style.RGB(178, 184, 196)
	if dark {
		cLight = style.RGB(148, 156, 170)
		cDark = style.RGB(68, 74, 88)
	}
	cell := max(float32(3.5), sq.H*0.5)
	pt.Clip(sq, rad, func() {
		pt.Fill(sq, cLight, 0)
		for row := 0; float32(row)*cell < sq.H; row++ {
			for col := 0; float32(col)*cell < sq.W; col++ {
				if (row+col)%2 == 1 {
					x := sq.X + float32(col)*cell
					y := sq.Y + float32(row)*cell
					pt.Fill(ui.Rect{X: x, Y: y, W: min(cell, sq.X+sq.W-x), H: min(cell, sq.Y+sq.H-y)}, cDark, 0)
				}
			}
		}
	})
}

func drawColor(raw style.Color, d, lead float32, dark bool, borderBase style.Color) func(*ui.Painter, ui.Rect) {
	return func(pt *ui.Painter, r ui.Rect) {
		sq := ui.Rect{
			X: r.X + lead,
			Y: r.Y + (r.H-d)*0.5 - 0.5,
			W: d,
			H: d,
		}
		rad := max(float32(2.0), d*0.28)
		if raw.A < 255 {
			drawCheckerboard(pt, sq, rad, dark)
		}
		pt.Fill(sq, raw, rad)
		borderAlpha := float32(0.22)
		if dark {
			borderAlpha = 0.28
		}
		pt.Border(sq, borderBase.Alpha(borderAlpha), 0.75, rad)
	}
}

func drawGradient(stops []style.Color, w, h, lead float32, dark bool, borderBase style.Color) func(*ui.Painter, ui.Rect) {
	hasAlpha := false
	gStops := make([]ui.GradientStop, len(stops))
	for i, c := range stops {
		if c.A < 255 {
			hasAlpha = true
		}
		pos := float32(0)
		if len(stops) > 1 {
			pos = float32(i) / float32(len(stops)-1)
		}
		gStops[i] = ui.GradientStop{At: pos, Color: c}
	}
	grad := ui.LinearGradient{Angle: 90, Stops: gStops}
	return func(pt *ui.Painter, r ui.Rect) {
		sq := ui.Rect{
			X: r.X + lead,
			Y: r.Y + (r.H-h)*0.5 - 0.5,
			W: w,
			H: h,
		}
		rad := max(float32(2.0), h*0.28)
		if hasAlpha {
			drawCheckerboard(pt, sq, rad, dark)
		}
		pt.FillGradient(sq, grad, rad)
		borderAlpha := float32(0.22)
		if dark {
			borderAlpha = 0.28
		}
		pt.Border(sq, borderBase.Alpha(borderAlpha), 0.75, rad)
	}
}
