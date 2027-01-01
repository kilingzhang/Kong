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

// asksWhy reports whether the reason of a message is behind a button beside
// it. What a bot looked into of its own accord has a line of its own for it.
func asksWhy(it *AgentRenderItem) bool { return it.Unasked != nil && it.Unasked.For == "" }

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
	if it.Unasked.For != "" {
		a.renderBotBecause(c, rc, it, key)
	}
	var content func()
	if *botWhyOpen(c, key) {
		content = func() { a.renderBotWhyLines(c, rc, it, key) }
	}
	kit.Reveal(c, "bot-why-"+key, a.Host.AgentMotionDisabled(c), content)
}

// renderBotBecause is the line under what a bot found or made of its own
// accord: what the user cares about that made it look into this. It opens the
// reason, where they call it useful or not needed.
func (a *Controller) renderBotBecause(c *ui.Context, rc *chatPaneRenderCtx, it *AgentRenderItem, key string) {
	open := botWhyOpen(c, key)
	font, height := kit.FontLabel, float32(26)
	if kit.UsesTouchControls(c) || kit.IsPhoneWorkspace(c) {
		font, height = kit.FontBody, 44
	}
	label := rc.Tx.BotsBecauseCare(it.Unasked.For)
	line := ui.ButtonBase(c.Key("bot-because-"+key)).Height(height).MinWidth(0).MaxWidth(kit.BotChatColumn).Padding(0, 12).Gap(6).AlignSelf(ui.Start).Justify(ui.Start).AlignItems(ui.Center).Label(label).Expanded(*open)
	tone := rc.Tones.Secondary
	if kit.TouchHover(c, line) || line.Pressed() || *open {
		tone = rc.P.Text
	}
	turned := a.Host.AgentProgress(line, "bot-because-turn-"+key, *open, c)
	line.Children(func() {
		kit.AgentGoalIcon.StandardView(c, rc.Tones.Tertiary).Shrink(0)
		ui.Text(c, label).FontSize(font).TextColor(tone).SingleLine().Shrink(1)
		kit.RenderDisclosureChevron(c, 10, .7, turned*90, rc.Tones.Tertiary)
	})
	kit.BindTouchClick(c, line, func() {
		a.Host.TouchHapticSelection(c)
		*open = !*open
	})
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
