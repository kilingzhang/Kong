package toolcards

import (
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"kong/internal/agentproto"
	"kong/internal/citation"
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
			FontSize(11.5).TextColor(args.Tone).FillWidth().MinWidth(0)
	}
	previewCut := false
	if args.MaxLines == 1 {
		previewCut = utf8.RuneCountInString(src) > agentproto.PreviewMarkdownBudget
		src = agentproto.PreviewMarkdownSource(src)
	}
	if args.Tone.A != 0 && (args.MaxLines == 1 || args.ToneOverride) {
		// Clone the theme instead of mutating it: several surfaces share cached
		// Markdown options, and a tone override on one block must not leak into
		// the transcript or another card.
		o := cloneMarkdownOptions(opts)
		theme := *opts.Theme
		theme.Text = args.Tone
		theme.Strong = args.Tone
		for i := range theme.Headings {
			theme.Headings[i].Color = args.Tone
		}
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
	ext := opts.Extensions
	if ext == 0 {
		ext = parser.Default
	}
	doc := parser.New(ext)
	doc.SetStreaming(streaming)
	doc.Set(workbench.NormalizeMarkdownText(src))
	if doc.Len() != 2 {
		return ui.Element{}, false
	}
	blk := doc.Block(1)
	if blk.Next != 2 || (blk.Kind != parser.Paragraph && blk.Kind != parser.Heading) {
		return ui.Element{}, false
	}

	baseSize := th.FontSize
	if baseSize <= 0 {
		baseSize = 13
	}
	baseWeight := 0
	baseColor := th.Text
	if blk.Kind == parser.Heading {
		h := th.Headings[blk.Level-1]
		if h.Size > 0 {
			baseSize = th.FontSize * h.Size
		}
		if h.Weight > 0 {
			baseWeight = h.Weight
		}
		if h.Color.A != 0 {
			baseColor = h.Color
		}
	}
	strongWeight := th.StrongWeight
	if strongWeight <= 0 {
		strongWeight = max(baseWeight, 600)
	}
	codeScale := th.InlineCodeSize
	if codeScale <= 0 {
		codeScale = th.CodeSize
	}
	if codeScale <= 0 {
		codeScale = 0.875
	}
	codeSize := baseSize * codeScale

	inlines := doc.Inlines(1)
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

	el := ui.RichText(c, spans...).FontSize(baseSize).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
	if th.Font != "" {
		el.Font(th.Font)
	}
	if baseWeight > 0 {
		el.FontWeight(baseWeight)
	}
	if baseColor.A != 0 {
		el.TextColor(baseColor)
	}
	return el, true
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
		Anchor:         opts.Anchor,
		AnchorVersion:  opts.AnchorVersion,
		AnchorBlock:    opts.AnchorBlock,
		OnTask:         opts.OnTask,
		Resolve:        opts.Resolve,
		CodeLink:       opts.CodeLink,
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
