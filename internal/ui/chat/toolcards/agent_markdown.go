package toolcards

import (
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/streamreveal"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/workbench"
)

// AgentMarkdownElementOpts says how Markdown an agent wrote is shown. The caller
// has the options of its surface; preview trimming, tone and clipping are done
// here.
type AgentMarkdownElementOpts struct {
	Source func() string
	Opts   *markdown.Options
	// Full has the options for one line that is more than words, where making them
	// for every row would be a waste: Opts then needs no more than a Theme.
	Full         func() *markdown.Options
	Tone         s.Color
	ToneOverride bool
	// MaxLines is 1 for a title or preview that ends in "…", more for a text that is
	// cut off, or 0 for all of it.
	MaxLines int
	// Streaming says that the text is still being written: an end within an emphasis
	// or code shows none of its marks. That of a preview is always read so.
	Streaming func() bool
	// Look is given to the text.
	Look s.Attr
}

// RenderAgentMarkdownElement draws Markdown an agent wrote, or nothing while there
// is none.
func RenderAgentMarkdownElement(args AgentMarkdownElementOpts) {
	live.Else(&args.Streaming, false)
	written := ui.NewMemo(live.Of(args.Source))
	source := ui.NewMemo(func() string { return citation.ReadableLinks(strings.TrimSpace(written.Get())) })
	if args.MaxLines == 1 {
		live.From(source.Get, args.line)
		return
	}
	live.Show(func() bool { return source.Get() != "" }, func() { args.block(source.Get) })
}

// toned is opts with the tone asked for. The options are shared, so it changes a
// copy of them.
func (args AgentMarkdownElementOpts) toned(opts *markdown.Options) *markdown.Options {
	if args.Tone.A == 0 || !args.ToneOverride && args.MaxLines != 1 {
		return opts
	}
	theme, own := *opts.Theme, &markdown.Options{}
	ApplyMarkdownTone(&theme, args.Tone)
	streamreveal.CopyMarkdownOptions(own, opts)
	own.Theme = &theme
	return own
}

func (args AgentMarkdownElementOpts) block(source func() string) {
	if args.Opts == nil || args.Opts.Theme == nil {
		ui.Text(func() string { return plainWords(source()) }).Style(s.FontSize(kit.FontLabel), s.TextColor(args.Tone), s.Width(s.Fill), s.MinWidth(0), args.Look)
		return
	}
	el := workbench.RenderMarkdown(source, args.toned(args.Opts), args.Streaming)
	el.Style(s.Width(s.Fill), s.MinWidth(0), args.Look)
	if args.MaxLines > 0 {
		el.Style(s.MaxHeight(float32(args.MaxLines)*lineHeight(args.Opts.Theme)), s.Overflow(s.Clip))
	}
}

func lineHeight(theme *markdown.Theme) float32 { return theme.FontSize * theme.LineHeight }

// plainWords is Markdown without its marks.
func plainWords(source string) string {
	return agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0)
}

// line draws the beginning of source on one line.
func (args AgentMarkdownElementOpts) line(source string) {
	if source == "" {
		return
	}
	if args.Opts == nil || args.Opts.Theme == nil {
		ui.Text(plainWords(source)).Style(s.FontSize(kit.FontLabel), s.TextColor(args.Tone), s.Width(s.Fill), s.MinWidth(0), args.Look)
		return
	}
	// What is cut off reads like a text that is still being written.
	cutOff := utf8.RuneCountInString(source) > agentproto.PreviewMarkdownBudget
	source = agentproto.PreviewMarkdownSource(source)
	streaming := func() bool { return cutOff || args.Streaming() }
	opts := args.toned(args.Opts)
	if spans, look, ok := singleLine(source, opts, live.Read(streaming)); ok {
		ui.Spans(spans).Style(look, s.SingleLine(true), s.MinWidth(0), args.Look)
		return
	}
	if args.Full != nil {
		opts = args.toned(args.Full())
	}
	// The renderer takes the width it is given: no more than the words need.
	th := opts.Theme
	width := ui.ShapeText(plainWords(source), s.Of(s.Font(th.Font), s.FontSize(th.FontSize), s.FontWeight(s.Weight(th.StrongWeight))), 0).Width
	el := workbench.RenderMarkdown(live.Just(source), opts, streaming)
	el.Style(s.MaxHeight(lineHeight(th)), s.Overflow(s.Clip), s.MinWidth(0), args.Look)
	if width > 0 {
		el.Style(s.MaxWidth(width + 2))
	}
}

// ApplyMarkdownTone sets every text color of theme to tone, as a one-line
// preview or a tone override draws agent text.
func ApplyMarkdownTone(theme *markdown.Theme, tone s.Color) {
	theme.Text = tone
	theme.Strong = tone
	for i := range theme.Headings {
		theme.Headings[i].Color = tone
	}
}

// singleLine reads a paragraph or heading as the spans of one line, so that it ends
// in "…" where it is cut. It is not ok for what takes more than words: other
// blocks, pictures and formulas, and marks the surface finds in the text itself.
func singleLine(source string, opts *markdown.Options, streaming bool) (spans []ui.Span, look s.Attr, ok bool) {
	if opts.Find != nil && len(opts.Find(source)) > 0 || opts.FindCode != nil && strings.Contains(source, "`") {
		return nil, look, false
	}
	th, ext := opts.Theme, opts.Extensions
	if ext == 0 {
		ext = parser.Default
	}
	doc := parser.New(ext)
	doc.SetStreaming(streaming)
	doc.Set(workbench.LiveLinks(workbench.NormalizeMarkdownText(source), opts))
	if doc.Len() != 2 || doc.Block(1).Next != 2 {
		return nil, look, false
	}
	size, weight, tone := th.FontSize, 0, th.Text
	if size <= 0 {
		size = kit.FontBody
	}
	switch block := doc.Block(1); block.Kind {
	case parser.Paragraph:
	case parser.Heading:
		h := th.Headings[block.Level-1]
		if h.Size > 0 {
			size *= h.Size
		}
		if h.Color.A != 0 {
			tone = h.Color
		}
		weight = int(h.Weight)
	default:
		return nil, look, false
	}
	words := lineWords{th: th, weight: weight, codeSize: size * inlineCodeScale(th)}
	if words.strong = int(th.StrongWeight); words.strong <= 0 {
		words.strong = max(weight, kit.WeightStrong)
	}
	inlines := doc.Inlines(1)
	if !words.read(inlines, 0, len(inlines), wordLook{weight: weight}) || len(words.spans) == 0 {
		return nil, look, false
	}
	look = s.Of(s.FontSize(size), s.TextColor(tone))
	if th.Font != "" {
		look = s.Of(look, s.Font(th.Font))
	}
	if weight > 0 {
		look = s.Of(look, s.FontWeight(s.Weight(weight)))
	}
	return words.spans, look, true
}

func inlineCodeScale(th *markdown.Theme) float32 {
	switch {
	case th.InlineCodeSize > 0:
		return th.InlineCodeSize
	case th.CodeSize > 0:
		return th.CodeSize
	default:
		return .875
	}
}

// lineWords collects the words of a line with the look their marks give them.
type lineWords struct {
	th             *markdown.Theme
	weight, strong int
	codeSize       float32
	spans          []ui.Span
}

type wordLook struct {
	weight                       int
	italic, strike, code, inLink bool
	color                        s.Color
}

// read reads inlines from one to another, and tells whether they are words alone.
func (w *lineWords) read(inlines []parser.Inline, from, to int, look wordLook) bool {
	for k := from; k < to; k = inlines[k].Next {
		n, in := &inlines[k], look
		switch n.Kind {
		case parser.Text, parser.Mention, parser.Reference:
			w.add(n.Text, look)
			continue
		case parser.SoftBreak, parser.LineBreak:
			w.add(" ", look)
			continue
		case parser.Code:
			in.code = true
			w.add(n.Text, in)
			continue
		case parser.Emphasis:
			in.italic = true
		case parser.Strong:
			in.weight = w.strong
			if in.color.A == 0 && !in.inLink && w.th.Strong != w.th.Text {
				in.color = w.th.Strong
			}
		case parser.Strikethrough:
			in.strike = true
		case parser.Link:
			in.inLink = true
			if w.th.Link.A != 0 {
				in.color = w.th.Link
			}
			in.weight = max(in.weight, int(w.th.LinkWeight))
		default:
			return false
		}
		if !w.read(inlines, k+1, n.Next, in) {
			return false
		}
	}
	return true
}

func (w *lineWords) add(text string, in wordLook) {
	if text == "" {
		return
	}
	var look []s.Attr
	if in.code {
		look = append(look, s.Font(w.th.CodeFont), s.FontSize(w.codeSize), s.Background(w.th.CodeBackground), s.Radius(max(3, w.codeSize/4)))
		if !in.inLink && w.th.Code.A != 0 {
			in.color = w.th.Code
		}
	}
	if in.weight != w.weight {
		look = append(look, s.FontWeight(s.Weight(in.weight)))
	}
	if in.italic {
		look = append(look, s.Italic(true))
	}
	if in.strike {
		look = append(look, s.Strikethrough(true))
	}
	if in.color.A != 0 {
		look = append(look, s.TextColor(in.color))
	}
	w.spans = append(w.spans, ui.Span{Text: text, Style: s.Of(look...)})
}
