package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// botWhyKey holds whether the reason under a bot's own message is open.
type botWhyKey struct{ key string }

// botWhyTakenKey holds how the user called a bot's own message here.
type botWhyTakenKey struct{ key string }

func botWhyOpen(c *ui.Context, key string) *bool {
	return ui.Local(c.Root(), botWhyKey{key}, func() bool { return false })
}

// botWhyButton sits beside a message the bot sent of its own accord and opens
// the reason it gave.
func (a *Controller) botWhyButton(c *ui.Context, rc *chatPaneRenderCtx, key string) {
	open := botWhyOpen(c, key)
	w, h := TurnFooterActionSize(c)
	label := rc.Tx.BotsWhyNow()
	b := ui.ButtonBase(c.Key("bubble-why-"+key)).Size(w, h).Radius(min(w, h) / 2).Center().Label(label).Tooltip(label).Expanded(*open)
	StyleTurnGhostAction(c, b, rc.P, false, a.Host.AgentMotionDisabled(c))
	tone := rc.Tones.Secondary
	if kit.TouchHover(c, b) || b.Pressed() || *open {
		tone = rc.P.Text
	}
	b.Children(func() { kit.InfoIcon.StandardView(c, tone) })
	b.OnClick(func() { *open = !*open })
}

// renderBotWhy draws, under a message the bot sent of its own accord, why it
// said so now, and lets the user call it useful or not needed. Kong learns
// from that what they want to hear.
func (a *Controller) renderBotWhy(c *ui.Context, rc *chatPaneRenderCtx, it *AgentRenderItem) {
	if it.Unasked == nil {
		return
	}
	key := agentchat.ItemKey(it)
	var content func()
	if *botWhyOpen(c, key) {
		content = func() { a.renderBotWhyLines(c, rc, it, key) }
	}
	kit.Reveal(c, "bot-why-"+key, a.Host.AgentMotionDisabled(c), content)
}

func (a *Controller) renderBotWhyLines(c *ui.Context, rc *chatPaneRenderCtx, it *AgentRenderItem, key string) {
	taken := ui.Local(c.Root(), botWhyTakenKey{key}, func() string { return "" })
	font := kit.FontLabel
	if kit.IsPhoneWorkspace(c) {
		font = kit.FontBody
	}
	ui.Column(c.Key("bot-why-lines")).FillWidth().MinWidth(0).MaxWidth(kit.BotChatColumn).Padding(4, 12, 2, 12).Gap(6).Children(func() {
		if why := it.Unasked.Why; why != "" {
			ui.Text(c, rc.Tx.BotsKnowWhy(why)).FontSize(font).LineHeight(1.4).TextColor(rc.Tones.Secondary).Selectable()
		}
		if *taken != "" {
			ui.Text(c, rc.Tx.BotsWhyNoted()).FontSize(font).LineHeight(1.4).TextColor(rc.Tones.Tertiary)
			return
		}
		e, ok := a.Host.Bots().FindByChat(rc.Sess.ID)
		if !ok {
			return
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			judge := func(id, label, how string) {
				kit.SettingsButton(c, id+key, rc.P, label).OnClick(func() {
					*taken = how
					a.Host.Bots().ReactToSayingAsync(e.ServerID, agentproto.BotSayingReactInput{BotID: e.ID, ID: it.Unasked.SayingID, Taken: how}, func(err error) {
						if err != nil {
							*taken = ""
						}
					})
				})
			}
			judge("bot-why-useful-", rc.Tx.BotsKnowUseful(), agentproto.BotTakenUseful)
			judge("bot-why-unneeded-", rc.Tx.BotsKnowNotNeeded(), agentproto.BotTakenUnneeded)
		})
	})
}
