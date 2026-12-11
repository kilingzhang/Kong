package settings

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
)

// AgentMarkdownOpts selects shared agent-content Markdown rendering for
// settings surfaces that preview agent-authored text.
type AgentMarkdownOpts struct {
	BlockID      string
	Source       string
	Tone         ui.Color
	ToneOverride bool
	MaxLines     int
	Preview      bool
	Title        bool
	FontSize     float32
	FontWeight   int
}

// agentMarkdownRenderer is optional so test and alternate hosts keep
// compiling without implementing the full chat renderer surface.
type agentMarkdownRenderer interface {
	RenderAgentMarkdown(c *ui.Context, opts AgentMarkdownOpts) ui.Element
}

func (s *Controller) renderAgentMarkdown(c *ui.Context, opts AgentMarkdownOpts) (ui.Element, bool) {
	if s == nil || s.host == nil || strings.TrimSpace(opts.Source) == "" {
		return ui.Element{}, false
	}
	renderer, ok := s.host.(agentMarkdownRenderer)
	if !ok {
		return ui.Element{}, false
	}
	return renderer.RenderAgentMarkdown(c, opts), true
}

// cleanAgentLabel flattens agent-authored text for labels, tooltips, and
// dialog chrome that cannot host rendered Markdown.
func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0))
}
