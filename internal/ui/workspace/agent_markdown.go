package workspace

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/live"
)

// AgentMarkdownOpts selects shared agent-content Markdown rendering for
// workspace surfaces that do not live in the chat package.
type AgentMarkdownOpts struct {
	BlockID string
	Source  func() string
	// Tone is the color of the words, nil for the usual ones.
	Tone     func() s.Color
	MaxLines int
	Preview  bool
	Title    bool
	// FontSize and FontWeight are 0 for the usual ones.
	FontSize   float32
	FontWeight s.Weight
}

// agentMarkdownRenderer is optional so test and alternate hosts keep
// compiling without implementing the full chat renderer surface.
type agentMarkdownRenderer interface {
	RenderAgentMarkdown(opts AgentMarkdownOpts) ui.Element
}

func (w *Controller) renderAgentMarkdown(opts AgentMarkdownOpts) (ui.Element, bool) {
	renderer, ok := w.host.(agentMarkdownRenderer)
	if !ok {
		return ui.Element{}, false
	}
	return renderer.RenderAgentMarkdown(opts), true
}

// renderAgentTitle draws one line that an agent or the user wrote, with its
// Markdown where the app can draw that. It is as wide as the line and gives way
// where there is no room.
func (w *Controller) renderAgentTitle(opts AgentMarkdownOpts) ui.Element {
	opts.Title, opts.MaxLines = true, 1
	el, ok := w.renderAgentMarkdown(opts)
	if !ok {
		el = ui.Text(live.Of(func() string { return cleanAgentLabel(opts.Source()) })).
			Style(s.FontSize(opts.FontSize), s.FontWeight(opts.FontWeight), s.TextColor(opts.Tone), s.SingleLine(true))
	}
	return el.Style(s.Width(s.Auto), s.Shrink(1), s.MinWidth(0))
}

func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0))
}
