package chat

import (
	"github.com/egoist/mygo/ui"
	outboxui "kong/internal/ui/chat/outbox"
	"kong/internal/ui/kit"
)

// unsentMessageOpts says how messages that wait to be sent look at the end of
// a chat: like the ones that are sent, so nothing jumps once they are.
func (a *Controller) unsentMessageOpts(rc *chatPaneRenderCtx) outboxui.RenderOpts {
	blk, sess, pv := rc.Blk, rc.Sess, rc.Pv
	root := a.agentBlockProjectRoot(blk.ID, sess.ID)
	var speaker func(c *ui.Context, message func())
	if sess.IsBotChat() {
		speaker = func(c *ui.Context, message func()) { a.renderBotSpeaker(c, rc, true, true, message) }
	}
	return outboxui.RenderOpts{
		RenderSpeaker:  speaker,
		Palette:        rc.P,
		SecondaryColor: rc.Tones.Secondary,
		Tx:             rc.Tx,
		BlockID:        blk.ID,
		SessionID:      sess.ID,
		RenderMarkdown: func(c *ui.Context, src string, tone ui.Color) ui.Element {
			return a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
				BlockID: blk.ID, ProjectRoot: root, Tx: rc.Tx,
				Source: src, Style: AgentMarkdownUserStyle, Tone: tone,
			})
		},
		RenderBody: func(c *ui.Context, body ui.Element, item outboxui.Entry) bool {
			if pv != nil && pv.ScrollAnchor.PinnedTopStageKey == "outbox-"+item.ID {
				body.Bind(&pv.ScrollAnchor.PinnedTopMsgHandle)
			}
			args := agentUserMsgBodyArgs{
				Tones: rc.Tones, P: rc.P, Tx: rc.Tx, Sv: rc.Sv, Pv: pv,
				location: a.AgentMessageLocation(blk.ID, root),
				Item: &AgentRenderItem{
					ID:          item.ID,
					UIKey:       "outbox-" + item.ID,
					Kind:        "user",
					Text:        item.Prompt,
					Attachments: item.Attachments,
					Media:       item.Media,
					Skills:      item.Skills,
					Mentions:    item.Mentions,
				},
			}
			if !sess.IsBotChat() {
				a.renderAgentUserMessageBody(c, body, args)
				return true
			}
			kit.PaintUserBubble(c, body)
			body.Children(func() {
				a.darkScope(c, func(_ *ui.Theme, p kit.Palette, tones kit.AgentTones) {
					args.P, args.Tones = p, tones
					a.renderAgentUserMessageBody(c, ui.Box(c).MinWidth(0), args)
				})
			})
			return true
		},
	}
}
