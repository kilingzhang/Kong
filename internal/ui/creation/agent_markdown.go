package creation

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/live"
)

// AgentMarkdownOpts selects shared agent-content Markdown rendering for
// Creation surfaces that preview agent-authored text.
type AgentMarkdownOpts struct {
	BlockID      string
	Source       func() string
	Tone         s.Color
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
	RenderAgentMarkdown(opts AgentMarkdownOpts) ui.Element
}

func (u *Controller) renderAgentMarkdown(opts AgentMarkdownOpts) (ui.Element, bool) {
	if live.Read(func() bool { return u == nil || u.host == nil || strings.TrimSpace(opts.Source()) == "" }) {
		return ui.Element{}, false
	}
	renderer, ok := u.host.(agentMarkdownRenderer)
	if !ok {
		return ui.Element{}, false
	}
	return renderer.RenderAgentMarkdown(opts), true
}

// cleanAgentLabel flattens agent-authored text for labels, tooltips, and
// other chrome that cannot host rendered Markdown.
func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0))
}
