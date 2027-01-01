package kit

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui/markdown"
)

// MarkdownSurface is where Markdown is read, which sets its type scale and
// rhythm.
type MarkdownSurface int

const (
	// MarkdownAnswer is a message in the conversation.
	MarkdownAnswer MarkdownSurface = iota
	// MarkdownNotes is an agent's commentary between its steps, a step
	// quieter and tighter than an answer.
	MarkdownNotes
	// MarkdownDocument is a file read as a document.
	MarkdownDocument
)

type markdownScale struct {
	block, item, figure, indent float32
	// Heading sizes and the room above and below them, in ems of body text.
	size, top, bottom [6]float32
}

var markdownScales = [...]markdownScale{
	MarkdownAnswer: {
		block: 0.9, item: 0.4, figure: 1.15, indent: 1.5,
		size:   [6]float32{1.5, 1.34, 1.18, 1.06, 0.96, 0.92},
		top:    [6]float32{2, 1.9, 1.65, 1.4, 1.2, 1.2},
		bottom: [6]float32{0.7, 0.6, 0.5, 0.45, 0.4, 0.4},
	},
	MarkdownNotes: {
		block: 0.72, item: 0.32, figure: 0.9, indent: 1.3,
		size:   [6]float32{1.22, 1.16, 1.09, 1.03, 1, 0.96},
		top:    [6]float32{1.25, 1.2, 1, 0.85, 0.75, 0.75},
		bottom: [6]float32{0.5, 0.45, 0.4, 0.35, 0.3, 0.3},
	},
	MarkdownDocument: {
		block: 0.95, item: 0.4, figure: 1.35, indent: 1.55,
		size:   [6]float32{1.75, 1.42, 1.2, 1.06, 1, 0.94},
		top:    [6]float32{2.1, 1.9, 1.55, 1.3, 1.15, 1.15},
		bottom: [6]float32{0.8, 0.65, 0.5, 0.45, 0.4, 0.4},
	},
}

var markdownHeadingWeights = [6]style.Weight{700, 650, 600, 600, 600, 600}

// ApplyMarkdownReadingTheme sets the type scale, rhythm and block shapes of th
// for surface. The caller sets fonts and colors first: headings take th.Strong,
// the smallest th.Muted. A compact (phone) viewport gets gentler headings, less
// room above them and narrower indents, since its lines are short.
func ApplyMarkdownReadingTheme(th *markdown.Theme, surface MarkdownSurface, dark, compactViewport bool, text, border style.Color) {
	s := markdownScales[surface]
	th.BlockSpacing, th.ItemSpacing, th.FigureSpacing, th.ListIndent = s.block, s.item, s.figure, s.indent
	if compactViewport {
		th.ListIndent = s.indent - 0.15
	}
	for i := range th.Headings {
		size, top := s.size[i], s.top[i]
		if compactViewport {
			if size > 1 {
				size = 1 + (size-1)*0.75
			}
			top *= 0.85
		}
		color := th.Strong
		if i == 5 {
			color = th.Muted
		}
		th.Headings[i] = markdown.HeadingStyle{
			Size: size, Weight: markdownHeadingWeights[i], Color: color, Top: top, Bottom: s.bottom[i],
			// A document's sections are ruled off, so a long one scans.
			Rule: surface == MarkdownDocument && i < 2,
		}
	}
	HeadingLines(th)
	th.LinkWeight = 500
	th.AlertFill = 0.07
	if dark {
		th.AlertFill = 0.12
	}
	th.CodeBlockRadius = 12
	th.CodeBlockPadding = 0.86
	if compactViewport {
		th.CodeBlockPadding = 0.7
	}
	ApplyMarkdownTableTheme(th, dark, text, border, compactViewport, false)
}

// HeadingLines keeps the lines of the headings of th as close as those of its
// text, and no closer than their letters allow.
func HeadingLines(th *markdown.Theme) {
	line := th.LineHeight
	if line <= 0 {
		line = 1.5
	}
	for i := range th.Headings {
		if h := &th.Headings[i]; h.Size > 0 {
			h.LineHeight = max(line/h.Size, 1.18)
		}
	}
}

// ApplyMarkdownTableTheme sets how th draws tables; compactExcerpt is for a few
// lines shown inside a list or card.
func ApplyMarkdownTableTheme(th *markdown.Theme, dark bool, text, border style.Color, compactViewport, compactExcerpt bool) {
	if th == nil {
		return
	}
	if border != (style.Color{}) {
		th.TableBorder = border
	}
	if dark {
		th.TableBorder = text.Alpha(0.12)
		th.TableHeader = text.Alpha(0.072)
		th.TableStripe = text.Alpha(0.012)
	} else {
		th.TableBorder = text.Alpha(0.11)
		th.TableHeader = text.Alpha(0.048)
		th.TableStripe = text.Alpha(0.008)
	}
	th.TableRadius = 10
	// Below 520pt MyGo shares the whole width between the columns and ignores
	// TableMaxColumn, which still caps them when they cannot fit and scroll.
	th.TableFillWidth = !compactExcerpt
	switch {
	case compactExcerpt:
		th.TableRadius = 7
		th.TableCellPadding = [2]float32{0.46, 0.34}
		th.TableMaxColumn = 10.5
	case compactViewport:
		th.TableRadius = 8
		th.TableCellPadding = [2]float32{0.5, 0.42}
		th.TableMaxColumn = 8.8
	default:
		th.TableCellPadding = [2]float32{0.8, 0.6}
		th.TableMaxColumn = 18
	}
}

// TranslatedMarkdownLook is how a translation reads under its original.
type TranslatedMarkdownLook struct {
	Palette              Palette
	Dark                 bool
	FontSize, LineHeight float32
	Text, Muted          style.Color
}

// TranslatedMarkdownTheme is base for a translation shown under its original:
// quieter and set closer, so that the original leads.
func TranslatedMarkdownTheme(base *markdown.Theme, look TranslatedMarkdownLook) *markdown.Theme {
	th := *base
	p := look.Palette
	th.FontSize = look.FontSize
	th.LineHeight = look.LineHeight
	th.CodeLineHeight = max(float32(1.25), look.LineHeight-0.08)
	th.Text = look.Text
	th.Strong = p.Text.Mix(look.Text, 0.38)
	th.StrongWeight = 500
	th.Muted = look.Muted
	th.Link = p.Accent.Mix(look.Text, 0.28)
	th.LinkWeight = 500
	th.Code = look.Text.Mix(p.Text, 0.35)
	th.CodeBackground = p.Text.Alpha(MapBoolFloat(look.Dark, 0.065, 0.038))
	th.QuoteText = look.Muted
	th.QuoteBar = p.Accent.Alpha(0.32)
	th.BlockSpacing = max(float32(0.35), base.BlockSpacing*0.72)
	th.ItemSpacing = max(float32(0.20), base.ItemSpacing*0.75)
	th.FigureSpacing = base.FigureSpacing * 0.72
	HeadingLines(&th)
	return &th
}
