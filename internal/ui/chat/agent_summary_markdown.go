package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	toolcards "kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
	"kong/locales"
)

// AgentMarkdownRenderOpts describes one agent-generated Markdown surface.
// Callers choose a prose style and, for collapsed rows, a line bound. All
// paths resolve through AgentMarkdownOptions so links, code, tables, and
// citations behave the same way as in the main transcript.
type AgentMarkdownRenderOpts struct {
	T            *ui.Theme
	Pv           *PaneView
	BlockID      string
	ProjectRoot  string
	Tx           locales.Messages
	Source       string
	Style        AgentMarkdownStyle
	MarkdownOpts *markdown.Options
	Tone         ui.Color
	ToneOverride bool
	MaxLines     int
	Streaming    bool
}

// RenderAgentMarkdown renders agent-generated content through the shared
// transcript Markdown pipeline. A one-line bound switches to excerpt
// typography and trims the source before parsing so large results stay
// inexpensive to preview.
func (a *Controller) RenderAgentMarkdown(c *ui.Context, args AgentMarkdownRenderOpts) ui.Element {
	src := strings.TrimSpace(args.Source)
	if src == "" {
		return ui.Element{}
	}
	t := args.T
	if t == nil && c != nil {
		t = c.Theme()
	}
	if t == nil {
		return ui.Text(c, src).FontSize(11.5).TextColor(args.Tone).FillWidth().MinWidth(0)
	}
	projectRoot := args.ProjectRoot
	if projectRoot == "" && args.BlockID != "" {
		projectRoot = a.agentBlockProjectRoot(args.BlockID, "")
	}
	style := args.Style
	if args.MaxLines == 1 {
		style = agentMarkdownExcerptStyle
	}
	pv := args.Pv
	if style == agentMarkdownExcerptStyle {
		pv = nil
	}
	opts := args.MarkdownOpts
	if opts == nil {
		if style == agentMarkdownCardStyle {
			p := a.Host.ThemePalette(t.Dark, kit.Colors(t.Dark))
			tones := a.Host.AgentChatTones(t, p)
			opts = a.AgentCardMarkdownOptions(c, AgentMarkdownOptsArgs{
				T: t, P: p, Tones: tones, Ct: a.Host.AgentCardColors(t, p, tones),
				Pv: pv, BlockID: args.BlockID, ProjectRoot: projectRoot, Tx: args.Tx,
			})
		} else {
			opts = a.AgentMarkdownOptions(c, t, pv, args.BlockID, projectRoot, args.Tx, style)
		}
	}
	el := toolcards.RenderAgentMarkdownElement(c, toolcards.AgentMarkdownElementOpts{
		Source:       src,
		Opts:         opts,
		Tone:         args.Tone,
		ToneOverride: args.ToneOverride,
		MaxLines:     args.MaxLines,
		Streaming:    args.Streaming,
	})
	if args.MaxLines == 1 {
		// A one-line preview labels a row, pill, or button that owns the
		// interaction; the text must not take the pointer from it.
		el = el.IgnoreInput(true)
	}
	return el
}

// renderAgentSummaryMarkdown renders agent-generated summary text with the
// same Markdown renderer and prose options as assistant replies in the main
// transcript.
func (a *Controller) renderAgentSummaryMarkdown(
	c *ui.Context,
	t *ui.Theme,
	pv *PaneView,
	blockID, projectRoot string,
	tx locales.Messages,
	src string,
) ui.Element {
	return a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
		T: t, Pv: pv, BlockID: blockID, ProjectRoot: projectRoot, Tx: tx,
		Source: src, Style: AgentMarkdownChatStyle,
	})
}

// renderAgentSummaryPreviewMarkdown renders a bounded one-line Markdown
// preview for a collapsed summary, so inline emphasis and code spans read as
// they do in the transcript instead of exposing their source markers.
func (a *Controller) renderAgentSummaryPreviewMarkdown(
	c *ui.Context,
	t *ui.Theme,
	blockID, projectRoot string,
	tx locales.Messages,
	src string,
	tone ui.Color,
) ui.Element {
	return a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
		T: t, BlockID: blockID, ProjectRoot: projectRoot, Tx: tx,
		Source: src, Style: agentMarkdownExcerptStyle, Tone: tone, MaxLines: 1,
	})
}
