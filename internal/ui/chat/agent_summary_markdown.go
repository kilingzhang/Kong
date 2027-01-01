package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	"kong/internal/citation"
	toolcards "kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// AgentMarkdownRenderOpts describes one agent-generated Markdown surface.
// Callers choose a prose style and, for collapsed rows, a line bound.
type AgentMarkdownRenderOpts struct {
	Pv      *PaneView
	BlockID string
	// ProjectRoot is the folder of the files it names, that of the block's
	// project if empty.
	ProjectRoot string
	Source      func() string
	Style       AgentMarkdownStyle
	// MarkdownOpts are used in place of those of the style.
	MarkdownOpts *markdown.Options
	Tone         s.Color
	ToneOverride bool
	MaxLines     int
	Streaming    func() bool
	// Title renders a single-line agent title with the caller's type scale.
	// The title still goes through the transcript Markdown pipeline, but as a
	// heading so plain text keeps its weight and inline syntax renders.
	Title      bool
	FontSize   float32
	FontWeight s.Weight
	// Look is given to the text.
	Look s.Attr
}

// RenderAgentMarkdown renders agent-generated content through the shared
// transcript Markdown pipeline, and nothing while there is none. A one-line
// bound switches to excerpt typography and trims the source before parsing so
// large results stay inexpensive to preview. Such a line labels a row, pill or
// button that owns the interaction, so it does not take the pointer from it.
func (a *Controller) RenderAgentMarkdown(args AgentMarkdownRenderOpts) {
	l, at := a.lookHere(), textPlace{Pv: args.Pv, Block: args.BlockID, Root: args.ProjectRoot}
	if args.Title {
		l.titleMarkdown(at, args)
		return
	}
	style := args.Style
	if args.MaxLines == 1 {
		style = agentMarkdownExcerptStyle
	}
	opts := args.MarkdownOpts
	switch {
	case opts != nil:
	case style == agentMarkdownUserStyle:
		opts = l.userMarkdown(at, func() sentWords { return sentWords{Text: args.Source(), Inner: true} })
	default:
		opts = l.markdown(at, style)
	}
	toolcards.RenderAgentMarkdownElement(toolcards.AgentMarkdownElementOpts{
		Source: args.Source, Opts: opts, Tone: args.Tone, ToneOverride: args.ToneOverride, MaxLines: args.MaxLines,
		Streaming: args.Streaming, Look: args.Look,
	})
}

// titleMarkdown draws a title. Nearly every one is only words, which take no more
// than the theme: the links of the others are resolved once one needs them.
func (l look) titleMarkdown(at textPlace, args AgentMarkdownRenderOpts) {
	if args.FontSize <= 0 {
		args.FontSize = kit.FontBody
	}
	if args.FontWeight <= 0 {
		args.FontWeight = kit.WeightStrong
	}
	theme := args.titleTheme(l.excerptTheme())
	full := func() *markdown.Options {
		opts := l.excerptMarkdown(at)
		args.titleTheme(opts.Theme)
		return opts
	}
	opts := args.MarkdownOpts
	switch {
	case opts != nil:
	case args.MaxLines <= 1:
		opts = &markdown.Options{Theme: theme}
	default:
		opts = full()
	}
	toolcards.RenderAgentMarkdownElement(toolcards.AgentMarkdownElementOpts{
		Source: func() string {
			if title := normalizeAgentTitleMarkdownSource(citation.ReadableLinks(strings.TrimSpace(args.Source()))); title != "" {
				return "# " + title
			}
			return ""
		},
		Opts: opts, Full: full, Tone: args.Tone, ToneOverride: true, MaxLines: max(args.MaxLines, 1), Streaming: live.Just(true), Look: args.Look,
	})
}

// titleTheme has theme draw a title as its first heading: at the title's size
// and weight, in its tone, with no gaps or rule around it.
func (args AgentMarkdownRenderOpts) titleTheme(theme *markdown.Theme) *markdown.Theme {
	theme.FontSize = args.FontSize
	theme.LineHeight = max(1.22, theme.LineHeight)
	theme.BlockSpacing, theme.ItemSpacing = previewBlockGapEm, previewBlockGapEm
	theme.Headings[0] = markdown.HeadingStyle{
		Size: 1, Weight: args.FontWeight, Color: args.Tone, Top: previewBlockGapEm, Bottom: previewBlockGapEm, LineHeight: theme.LineHeight,
	}
	return theme
}

// normalizeAgentTitleMarkdownSource keeps a title on one line and removes
// leading block markers that would otherwise appear literally inside the
// heading used to preserve the title's weight. Inline emphasis, code, and
// links stay intact for the Markdown renderer.
func normalizeAgentTitleMarkdownSource(raw string) string {
	title := AgentSessionTitleText(raw)
	if agentTitleIsNormalized(title) {
		return title
	}
	return joinAgentTitleLines(title)
}

func joinAgentTitleLines(title string) string {
	lines := strings.Split(strings.ReplaceAll(title, "\r\n", "\n"), "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		line = stripAgentTitleBlockPrefix(strings.TrimSpace(line))
		if line != "" {
			parts = append(parts, strings.Join(strings.Fields(line), " "))
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

// agentTitleIsNormalized reports whether joinAgentTitleLines would return
// title unchanged: one line of single spaces, no surrounding
// space, and no leading block marker. Titles are drawn every frame, and most
// are already in that form.
func agentTitleIsNormalized(title string) bool {
	return agentproto.SingleSpaced(title) && stripAgentTitleBlockPrefix(title) == title
}

func stripAgentTitleBlockPrefix(src string) string {
	for {
		before := src
		if strings.HasPrefix(src, "> ") {
			src = strings.TrimSpace(src[2:])
		}
		if strings.HasPrefix(src, "#") {
			i := 0
			for i < len(src) && src[i] == '#' {
				i++
			}
			if i < len(src) && src[i] == ' ' {
				src = strings.TrimSpace(src[i:])
			}
		}
		if strings.HasPrefix(src, "- ") || strings.HasPrefix(src, "* ") || strings.HasPrefix(src, "+ ") {
			src = strings.TrimSpace(src[2:])
		}
		i := 0
		for i < len(src) && src[i] >= '0' && src[i] <= '9' {
			i++
		}
		if i > 0 && i+1 < len(src) && (src[i] == '.' || src[i] == ')') && src[i+1] == ' ' {
			src = strings.TrimSpace(src[i+2:])
		}
		if src == before {
			break
		}
	}
	return strings.TrimSpace(src)
}

// label draws words an agent wrote on one line, for pills, chips and the headers
// of cards. It is as wide as its words: callers cap a long one with a look.
func (l look) label(at textPlace, src func() string, tone s.Color, look ...s.Attr) {
	l.RenderAgentMarkdown(AgentMarkdownRenderOpts{
		BlockID: at.Block, ProjectRoot: at.Root, Source: src, Style: AgentMarkdownPreviewStyle, Tone: tone,
		ToneOverride: true, MaxLines: 1, Look: s.Of(look...),
	})
}

func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0))
}
