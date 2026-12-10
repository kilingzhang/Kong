package toolcards

import (
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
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
	opts := args.Opts
	if opts == nil || opts.Theme == nil {
		return ui.Text(c, agentproto.CleanSubagentResultPreview(src, 0)).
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
	el := workbench.RenderMarkdown(c, src, opts, args.Streaming || previewCut)
	if args.MaxLines > 0 {
		lineH := opts.Theme.FontSize * opts.Theme.LineHeight
		el = el.MaxHeight(float32(args.MaxLines) * lineH).Clip()
	}
	if args.MaxLines == 1 {
		width := float32(0)
		if c != nil {
			width, _ = c.MeasureText(0, ui.Span{
				Text:   agentproto.CleanSubagentResultPreview(src, 0),
				Font:   opts.Theme.Font,
				Size:   opts.Theme.FontSize,
				Weight: opts.Theme.StrongWeight,
			})
		}
		if width > 0 {
			return el.Width(width + 2).Shrink(1).MinWidth(0)
		}
		return el.Shrink(1).MinWidth(0)
	}
	return el.FillWidth().MinWidth(0)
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
