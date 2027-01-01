package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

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

// wellbeingNote draws the helpline note under an answer the provider presents
// with a wellbeing annotation.
func (l look) wellbeingNote(item *AgentRenderItem) {
	live.From(func() string { return AgentWellbeingNoteText(l.Tx, item) }, func(text string) {
		if text == "" {
			return
		}
		ui.Box().Style(s.MinWidth(0), s.Padding(8, 10), s.Radius(8), s.Background(l.Tones.CardBg.Alpha(0.45)), s.BorderWidth(0.5), s.BorderColor(l.Tones.CardBorder)).Children(func() {
			ui.Text(text).Style(s.FontSize(l.Host.ScaledDocFont(kit.FontCaption)), s.LineHeight(1.45), s.TextColor(l.Tones.Secondary), s.MinWidth(0))
		})
	})
}
