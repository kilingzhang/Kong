package toolcards

import (
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
)

// AgentMarkdownElementOpts configures one agent-authored Markdown block.
// Callers resolve Opts through the shared Markdown configuration for their
// surface; this helper owns preview trimming, tone treatment, and clipping.
type AgentMarkdownElementOpts struct {
	Source       string
	Opts         *markdown.Options
	Tone         ui.Color
	ToneOverride bool
	MaxLines     int
	// Streaming parses the source as text still being written. Preview cuts
	// always use it so a boundary inside emphasis or a code span does not show
	// literal syntax.
	Streaming bool
}

// RenderAgentMarkdownElement renders agent-authored Markdown through the
// transcript renderer. A one-line bound uses the compact preview source so
// large results stay inexpensive to parse.
func RenderAgentMarkdownElement(c *ui.Context, args AgentMarkdownElementOpts) ui.Element {
	src := strings.TrimSpace(args.Source)
	if src == "" {
		return ui.Element{}
	}
	src = citation.ReadableLinks(src)
	opts := args.Opts
	if opts == nil || opts.Theme == nil {
		return ui.Text(c, agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(src), 0)).
			FontSize(kit.FontLabel).TextColor(args.Tone).FillWidth().MinWidth(0)
	}
	previewCut := false
	if args.MaxLines == 1 {
		src, previewCut = singleLinePreviewSource(src)
	}
	if args.Tone.A != 0 && (args.MaxLines == 1 || args.ToneOverride) {
		// Clone the theme instead of mutating it: several surfaces share cached
		// Markdown options, and a tone override on one block must not leak into
		// the transcript or another card.
		o := cloneMarkdownOptions(opts)
		theme := *opts.Theme
		ApplyMarkdownTone(&theme, args.Tone)
		o.Theme = &theme
		opts = o
	}
	streaming := args.Streaming || previewCut
	if args.MaxLines == 1 {
		if single, ok := renderSingleLineMarkdownRichText(c, src, opts, streaming); ok {
			return single
		}
	}
	el := workbench.RenderMarkdown(c, src, opts, streaming)
	if args.MaxLines > 0 {
		lineH := opts.Theme.FontSize * opts.Theme.LineHeight
		el = el.MaxHeight(float32(args.MaxLines) * lineH).Clip()
	}
	if args.MaxLines == 1 {
		width := float32(0)
		if c != nil {
			width, _ = c.MeasureText(0, ui.Span{
				Text:   agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(src), 0),
				Font:   opts.Theme.Font,
				Size:   opts.Theme.FontSize,
				Weight: opts.Theme.StrongWeight,
			})
		}
		if width > 0 {
			return el.MaxWidth(width + 2).Shrink(1).MinWidth(0)
		}
		return el.Shrink(1).MinWidth(0)
	}
	return el.FillWidth().MinWidth(0)
}

// ApplyMarkdownTone sets every text color of theme to tone, as a one-line
// preview or a tone override draws agent text.
func ApplyMarkdownTone(theme *markdown.Theme, tone ui.Color) {
	theme.Text = tone
	theme.Strong = tone
	for i := range theme.Headings {
		theme.Headings[i].Color = tone
	}
}

// singleLinePreviewSource bounds src for a one-line preview and reports
// whether it was cut, which makes the cut end parse as text being written.
func singleLinePreviewSource(src string) (string, bool) {
	cut := utf8.RuneCountInString(src) > agentproto.PreviewMarkdownBudget
	return agentproto.PreviewMarkdownSource(src), cut
}

// RenderSingleLineMarkdown renders source as one line of rich text, exactly
// as RenderAgentMarkdownElement renders it with MaxLines 1, from a theme
// alone: no links, tokens, or tone override apply, so theme must already
// carry the line's colors. ok is false when the source does not fit one line
// of rich text and needs the full renderer and its options.
func RenderSingleLineMarkdown(c *ui.Context, source string, theme *markdown.Theme, streaming bool) (ui.Element, bool) {
	src := strings.TrimSpace(source)
	if src == "" || theme == nil {
		return ui.Element{}, false
	}
	src, previewCut := singleLinePreviewSource(citation.ReadableLinks(src))
	return renderSingleLineMarkdownRichText(c, src, &markdown.Options{Theme: theme}, streaming || previewCut)
}

type singleLineInlineStyle struct {
	weight int
	italic bool
	strike bool
	code   bool
	inLink bool
	color  ui.Color
}

// renderSingleLineMarkdownRichText turns single-block inline Markdown into one
// ui.RichText so single-line titles and previews truncate with an ellipsis and
// never overflow Column containers.
func renderSingleLineMarkdownRichText(c *ui.Context, src string, opts *markdown.Options, streaming bool) (ui.Element, bool) {
	if opts == nil || opts.Theme == nil || opts.ColorLiterals || opts.RichTokens || opts.InlineChip != nil {
		return ui.Element{}, false
	}
	th := opts.Theme
	src = workbench.LiveLinks(workbench.NormalizeMarkdownText(src), opts)
	if text, level, ok := plainMarkdownLine(src); ok {
		// Plain text parses to a single text node; skip the parser, which
		// costs more than the rest of a list row.
		baseSize, baseWeight, baseColor := singleLineBase(th, level)
		return singleLineRichText(c, []ui.Span{{Text: text, Weight: baseWeight, Size: baseSize}}, th.Font, baseSize, baseWeight, baseColor), true
	}
	return renderParsedSingleLine(c, src, opts, streaming)
}

func renderParsedSingleLine(c *ui.Context, src string, opts *markdown.Options, streaming bool) (ui.Element, bool) {
	th := opts.Theme
	ext := opts.Extensions
	if ext == 0 {
		ext = parser.Default
	}
	line := parseSingleLine(src, ext, streaming)
	if !line.ok {
		return ui.Element{}, false
	}
	level := line.level
	baseSize, baseWeight, baseColor := singleLineBase(th, level)
	strongWeight := th.StrongWeight
	if strongWeight <= 0 {
		strongWeight = max(baseWeight, kit.WeightStrong)
	}
	codeScale := th.InlineCodeSize
	if codeScale <= 0 {
		codeScale = th.CodeSize
	}
	if codeScale <= 0 {
		codeScale = 0.875
	}
	codeSize := baseSize * codeScale

	inlines := line.inlines
	var spans []ui.Span
	var walk func(from, to int, st singleLineInlineStyle) bool
	walk = func(from, to int, st singleLineInlineStyle) bool {
		for k := from; k < to; k = inlines[k].Next {
			n := &inlines[k]
			switch n.Kind {
			case parser.Text, parser.Mention, parser.Reference:
				if n.Text == "" {
					continue
				}
				spans = append(spans, singleLineSpan(n.Text, th, baseSize, codeSize, st))
			case parser.SoftBreak, parser.LineBreak:
				spans = append(spans, singleLineSpan(" ", th, baseSize, codeSize, st))
			case parser.Code:
				if n.Text == "" {
					continue
				}
				cs := st
				cs.code = true
				spans = append(spans, singleLineSpan(n.Text, th, baseSize, codeSize, cs))
			case parser.Emphasis:
				cs := st
				cs.italic = true
				if !walk(k+1, n.Next, cs) {
					return false
				}
			case parser.Strong:
				cs := st
				cs.weight = strongWeight
				if cs.color.A == 0 && !cs.inLink && th.Strong != th.Text && th.Strong.A != 0 {
					cs.color = th.Strong
				}
				if !walk(k+1, n.Next, cs) {
					return false
				}
			case parser.Strikethrough:
				cs := st
				cs.strike = true
				if !walk(k+1, n.Next, cs) {
					return false
				}
			case parser.Link:
				cs := st
				cs.inLink = true
				if th.Link.A != 0 {
					cs.color = th.Link
				}
				if th.LinkWeight > cs.weight {
					cs.weight = th.LinkWeight
				}
				if !walk(k+1, n.Next, cs) {
					return false
				}
			default:
				return false
			}
		}
		return true
	}
	if !walk(0, len(inlines), singleLineInlineStyle{weight: baseWeight}) || len(spans) == 0 {
		return ui.Element{}, false
	}
	return singleLineRichText(c, spans, th.Font, baseSize, baseWeight, baseColor), true
}

// singleLineBase returns the size, weight, and color of a one-line block: a
// paragraph at level 0, otherwise a heading of that level.
func singleLineBase(th *markdown.Theme, level int) (size float32, weight int, color ui.Color) {
	size = th.FontSize
	if size <= 0 {
		size = 13
	}
	color = th.Text
	if level > 0 {
		h := th.Headings[level-1]
		if h.Size > 0 {
			size = th.FontSize * h.Size
		}
		if h.Weight > 0 {
			weight = h.Weight
		}
		if h.Color.A != 0 {
			color = h.Color
		}
	}
	return size, weight, color
}

func singleLineRichText(c *ui.Context, spans []ui.Span, font string, size float32, weight int, color ui.Color) ui.Element {
	el := ui.RichText(c, spans...).FontSize(size).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
	if font != "" {
		el.Font(font)
	}
	if weight > 0 {
		el.FontWeight(weight)
	}
	if color.A != 0 {
		el.TextColor(color)
	}
	return el
}

// plainMarkdownBytes are the bytes that may start inline syntax or change how
// a line parses: emphasis, code, links, images, HTML, entities, escapes,
// strikethrough, math, mentions, references, tables, and quotes.
var plainMarkdownBytes = func() (t [256]bool) {
	for _, c := range "\\`*_[]!<>&~$#@|" {
		t[c] = true
	}
	for c := range 0x20 {
		t[c] = true
	}
	t[0x7f] = true
	return
}()

// plainMarkdownLine reports whether src is one paragraph line, or one ATX
// heading line, whose text holds no Markdown syntax, so that the parser would
// return it as a single text node. level is 0 for a paragraph. The test is
// conservative: any byte that could start syntax sends src to the parser.
func plainMarkdownLine(src string) (text string, level int, ok bool) {
	text = src
	for level < len(text) && level < 7 && text[level] == '#' {
		level++
	}
	switch {
	case level == 0:
		// A paragraph must not open as a list item, a thematic break, a
		// setext underline, or indented code.
		if text == "" || strings.IndexByte("-+=0123456789 ", text[0]) >= 0 {
			return "", 0, false
		}
		// While streaming, the parser holds back a short line of markers
		// that may still become a block's syntax.
		if len(text) <= 3 && strings.Trim(text, "-=*+#>|_~`:.)0123456789") == "" {
			return "", 0, false
		}
	case level <= 6 && level < len(text) && text[level] == ' ':
		text = text[level+1:]
	default:
		return "", 0, false
	}
	// Streaming also holds back a rune cut short at the end.
	if text == "" || text[0] == ' ' || text[len(text)-1] == ' ' || !utf8.ValidString(text) {
		return "", 0, false
	}
	for i := 0; i < len(text); i++ {
		c := text[i]
		if plainMarkdownBytes[c] {
			return "", 0, false
		}
		switch c {
		case ':': // a URL autolink
			if strings.HasPrefix(text[i:], "://") {
				return "", 0, false
			}
		case 'w': // a www autolink
			if strings.HasPrefix(text[i:], "www.") {
				return "", 0, false
			}
		case '-': // a GH-123 reference
			if i >= 2 && text[i-2]|0x20 == 'g' && text[i-1]|0x20 == 'h' {
				return "", 0, false
			}
		}
	}
	return text, level, true
}

func singleLineSpan(text string, th *markdown.Theme, baseSize, codeSize float32, st singleLineInlineStyle) ui.Span {
	sp := ui.Span{
		Text:          text,
		Weight:        st.weight,
		Italic:        st.italic,
		Strikethrough: st.strike,
		Color:         st.color,
	}
	if st.code {
		sp.Font = th.CodeFont
		sp.Size = codeSize
		sp.Background = th.CodeBackground
		sp.Radius = max(3, codeSize/4)
		if !st.inLink && th.Code.A != 0 {
			sp.Color = th.Code
		}
	} else if baseSize > 0 {
		sp.Size = baseSize
	}
	return sp
}

// cloneMarkdownOptions copies the exported surface of opts. A plain struct
// assignment would copy Options' unexported image cache lock, so the copy is
// built field by field and starts without cached images.
func cloneMarkdownOptions(opts *markdown.Options) *markdown.Options {
	return &markdown.Options{
		Theme:          opts.Theme,
		Extensions:     opts.Extensions,
		LinkMenu:       opts.LinkMenu,
		OnLink:         opts.OnLink,
		LinkIcon:       opts.LinkIcon,
		LinkColor:      opts.LinkColor,
		Anchor:         opts.Anchor,
		AnchorVersion:  opts.AnchorVersion,
		AnchorBlock:    opts.AnchorBlock,
		OnTask:         opts.OnTask,
		Resolve:        opts.Resolve,
		CodeLink:       opts.CodeLink,
		FindLinks:      opts.FindLinks,
		TextLink:       opts.TextLink,
		Preview:        opts.Preview,
		LoadImage:      opts.LoadImage,
		CodeBlock:      opts.CodeBlock,
		Code:           opts.Code,
		WrapCode:       opts.WrapCode,
		Math:           opts.Math,
		InlineMath:     opts.InlineMath,
		HTML:           opts.HTML,
		Block:          opts.Block,
		Reveal:         opts.Reveal,
		ShareSelection: opts.ShareSelection,
	}
}

// CloneMarkdownOptions copies a shared Markdown options value so a caller can
// adjust its theme without mutating the cached transcript configuration.
func CloneMarkdownOptions(opts *markdown.Options) *markdown.Options {
	if opts == nil {
		return nil
	}
	return cloneMarkdownOptions(opts)
}

// singleLineParse is the parse of a one-line source: a paragraph (level 0) or
// heading whose inlines fit one line of rich text, or not ok.
type singleLineParse struct {
	ok      bool
	level   int
	inlines []parser.Inline
}

type singleLineParseKey struct {
	src       string
	ext       parser.Extensions
	streaming bool
}

// singleLineParses keeps recent one-line parses. Lists draw the same titles
// and previews every frame, and parsing costs more than drawing them. The
// parses are never changed once stored, so callers share them read-only.
var singleLineParses struct {
	sync.Mutex
	m map[singleLineParseKey]singleLineParse
}

// maxSingleLineParses bounds the cache well above the rows a list shows; it
// starts over when full.
const maxSingleLineParses = 1024

func parseSingleLine(src string, ext parser.Extensions, streaming bool) singleLineParse {
	key := singleLineParseKey{src: src, ext: ext, streaming: streaming}
	singleLineParses.Lock()
	line, hit := singleLineParses.m[key]
	singleLineParses.Unlock()
	if hit {
		return line
	}
	doc := parser.New(ext)
	doc.SetStreaming(streaming)
	doc.Set(src)
	if doc.Len() == 2 {
		blk := doc.Block(1)
		if blk.Next == 2 && (blk.Kind == parser.Paragraph || blk.Kind == parser.Heading) {
			line.ok = true
			if blk.Kind == parser.Heading {
				line.level = blk.Level
			}
			line.inlines = doc.Inlines(1)
		}
	}
	singleLineParses.Lock()
	if singleLineParses.m == nil || len(singleLineParses.m) >= maxSingleLineParses {
		singleLineParses.m = make(map[singleLineParseKey]singleLineParse, 64)
	}
	singleLineParses.m[key] = line
	singleLineParses.Unlock()
	return line
}
