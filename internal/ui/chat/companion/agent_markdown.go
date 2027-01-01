package companion

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// agentLine draws one line of text an agent wrote, in tone, with the room its
// row leaves it.
func (ctrl *Controller) agentLine(blockID string, source func() string, tone func() s.Color) {
	ctrl.agentText(AgentMarkdownOpts{BlockID: blockID, Source: source, Preview: true}, tone)
}

// agentName is agentLine for a name, in the size of the words beside it.
func (ctrl *Controller) agentName(blockID string, source func() string, tone func() s.Color, size func() float32) {
	ctrl.agentText(AgentMarkdownOpts{BlockID: blockID, Source: source, FontSize: size, FontWeight: kit.WeightRegular}, tone)
}

func (ctrl *Controller) agentText(o AgentMarkdownOpts, tone func() s.Color) {
	room := s.Of(s.Grow(1), s.Shrink(1), s.MinWidth(0))
	live.Show(func() bool { return strings.TrimSpace(o.Source()) != "" }, func() {
		o.Tone, o.MaxLines = live.Read(tone), live.Just(1)
		// The row or button around the line owns the pointer.
		ctrl.host.RenderAgentMarkdown(o).IgnoreInput(true).Style(room)
	}, func() {
		ui.Box().Style(room)
	})
}

func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0))
}
