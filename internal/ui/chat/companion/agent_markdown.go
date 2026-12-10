package companion

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

func (ctrl *Controller) renderAgentMarkdown(c *ui.Context, opts AgentMarkdownOpts) (ui.Element, bool) {
	if ctrl == nil || ctrl.host == nil || strings.TrimSpace(opts.Source) == "" {
		return ui.Element{}, false
	}
	return ctrl.host.RenderAgentMarkdown(c, opts), true
}

func (ctrl *Controller) renderAgentLine(c *ui.Context, blockID, source string, tone ui.Color) (ui.Element, bool) {
	return ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
		BlockID: blockID, Source: source, Tone: tone, Preview: true, MaxLines: 1,
	})
}

func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(strings.TrimSpace(source), 0))
}
