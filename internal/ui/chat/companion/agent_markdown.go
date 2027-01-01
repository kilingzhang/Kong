package companion

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
)

func (ctrl *Controller) renderAgentMarkdown(c *ui.Context, opts AgentMarkdownOpts) (ui.Element, bool) {
	if ctrl == nil || ctrl.host == nil || strings.TrimSpace(opts.Source) == "" {
		return ui.Element{}, false
	}
	return ctrl.host.RenderAgentMarkdown(c, opts), true
}

func (ctrl *Controller) renderAgentLine(c *ui.Context, blockID, source string, tone ui.Color) (ui.Element, bool) {
	el, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
		BlockID: blockID, Source: source, Tone: tone, Preview: true, MaxLines: 1,
	})
	if !ok {
		return el, false
	}
	// A one-line label sits inside a row or button that owns the interaction;
	// the Markdown view must not take the pointer from it.
	return el.IgnoreInput(true), true
}

// renderAgentName draws a name in the size of the words beside it.
func (ctrl *Controller) renderAgentName(c *ui.Context, blockID, source string, tone ui.Color, size float32) (ui.Element, bool) {
	el, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
		BlockID: blockID, Source: source, Tone: tone, ToneOverride: true, MaxLines: 1, Title: true, FontSize: size, FontWeight: kit.WeightRegular,
	})
	if !ok {
		return el, false
	}
	return el.IgnoreInput(true), true
}

func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0))
}
