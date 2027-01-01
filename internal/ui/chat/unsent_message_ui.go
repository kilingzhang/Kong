package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	outboxui "kong/internal/ui/chat/outbox"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// unsentMessages says how messages that wait to be sent look at the end of a
// chat: like the ones that are sent, so nothing jumps once they are.
func (cp chatPane) unsentMessages() outboxui.RenderOpts {
	o := outboxui.RenderOpts{
		Palette: cp.P, SecondaryColor: cp.Tones.Secondary, Tx: cp.Tx, BlockID: cp.Blk.ID, SessionID: cp.sid(),
		RenderBody: func(body ui.Element, entry outboxui.Entry) bool {
			draw := func(l look) {
				userMessage{look: l, Pv: cp.Pv, Sv: cp.Sv, At: cp.AgentMessageLocation(cp.Blk.ID, cp.Root), Item: unsentItem(entry)}.render()
			}
			if !cp.Bot {
				body.Children(func() { draw(cp.look) })
				return true
			}
			kit.PaintUserBubble(body)
			body.Children(func() {
				cp.inUserBubble(func(l look) { ui.Box().Style(s.MinWidth(0)).Children(func() { draw(l) }) })
			})
			return true
		},
	}
	if cp.Bot {
		o.RenderSpeaker = func(message func()) { cp.botSpeaker(true, live.Just(true), message) }
	}
	return o
}

func unsentItem(entry outboxui.Entry) *AgentRenderItem {
	return &AgentRenderItem{
		ID: entry.ID, UIKey: "outbox-" + entry.ID, Kind: "user", Text: entry.Prompt,
		Attachments: entry.Attachments, Media: entry.Media, Skills: entry.Skills, Mentions: entry.Mentions,
	}
}

// inUserBubble draws on the dark of the user's bubble, which it has in both
// themes.
func (l look) inUserBubble(draw func(l look)) {
	kit.InUserBubble(l.Host.ThemePalette(true, kit.Colors(true)), func(*ui.Theme, kit.Palette) { draw(l.lookHere()) })
}
