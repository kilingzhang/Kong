package settings

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/citation"
)

// AgentMarkdownOpts is a title that an agent or the user wrote with Markdown.
type AgentMarkdownOpts struct {
	Source     string
	Tone       style.Color
	MaxLines   int
	FontSize   float32
	FontWeight int
}

// agentMarkdownRenderer is a host that draws them as the chats do.
type agentMarkdownRenderer interface {
	RenderAgentMarkdown(opts AgentMarkdownOpts) ui.Element
}

// agentTitle draws a title as it was written, or name where there is none or the
// host cannot. It takes the room it has.
func (s *Controller) agentTitle(o AgentMarkdownOpts, name string) ui.Element {
	o.Source = citation.PromptDisplayText(o.Source)
	if renderer, ok := s.host.(agentMarkdownRenderer); ok && strings.TrimSpace(o.Source) != "" {
		return renderer.RenderAgentMarkdown(o).Style(style.Shrink(1), style.MinWidth(0))
	}
	return ui.Text(name).Style(style.FontSize(o.FontSize), style.FontWeight(style.Weight(o.FontWeight)), style.TextColor(o.Tone), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
}

// cleanAgentLabel flattens agent-authored text for labels, tooltips, and
// dialog chrome that cannot host rendered Markdown.
func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0))
}
