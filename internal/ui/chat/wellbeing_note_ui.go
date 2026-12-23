package chat

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// AgentWellbeingNoteText returns the localized wellbeing helpline note that accompanies a
// presented answer, or "" when the answer carries none.
func AgentWellbeingNoteText(tx locales.Messages, item *AgentRenderItem) string {
	if item == nil {
		return ""
	}
	switch item.Source {
	case agentproto.TurnItemSourceWellbeingPrompt:
		return tx.SysWellbeingNotePrompt()
	case agentproto.TurnItemSourceWellbeingAnswer:
		return tx.SysWellbeingNoteAnswer()
	}
	return ""
}

// renderAgentWellbeingNote draws the helpline note under an answer the provider presents
// with a wellbeing annotation.
func (a *Controller) renderAgentWellbeingNote(
	c *ui.Context,
	p kit.Palette,
	tones kit.AgentTones,
	tx locales.Messages,
	itemKey string,
	item *AgentRenderItem,
) {
	text := AgentWellbeingNoteText(tx, item)
	if text == "" {
		return
	}
	fontSize := a.Host.ScaledDocFont(kit.FontCaption)
	ui.Box(c.Key("msg-wellbeing-"+itemKey)).FillWidth().MinWidth(0).Padding(8, 10).
		Radius(8).Background(tones.CardBg.Alpha(0.45)).Border(0.5, tones.CardBorder).
		Children(func() {
			ui.Text(c, text).FontSize(fontSize).LineHeight(1.45).TextColor(tones.Secondary).FillWidth().MinWidth(0)
		})
}
