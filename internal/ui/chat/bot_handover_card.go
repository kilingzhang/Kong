package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

const botHandoverSource = "bot_handover_card"

// renderBotHandover asks the user to do a step in the bot's browser, such as
// signing in or paying.
func (a *Controller) renderBotHandover(c *ui.Context, args botTimelineRowArgs) {
	tx := args.Tx
	h := *args.Item.SchedulerEvent.Bot.Handover
	bots := a.Host.Bots()
	e, ok := bots.FindByChat(args.Session.ID)
	card := botCard{key: args.Item.ID, title: tx.BotsHandoverTitle(), text: h.Reason}
	if h.Site != "" {
		card.title = tx.BotsHandoverTitleOn(agentproto.SiteName(h.Site))
	}
	if h.State != agentproto.BotAskOpen {
		delete(a.botHandoverGone, h.ID)
		card.ended, card.good = tx.BotsHandoverClosed(), h.State == agentproto.BotAskDone
		if card.good {
			card.ended = tx.BotsHandoverDone()
		}
		a.renderBotCard(c, args, card)
		return
	}
	if a.botHandoverGone[h.ID] {
		card.problem = tx.BotsHandoverGone()
	}
	away := !ok || e.Offline
	scr, _ := bots.Screen(e.ServerID, h.SessionID)
	off := away || bots.TakingScreen(e.ServerID, h.SessionID)
	show := func() { a.Host.OpenBotScreen(args.Session.ID, h.SessionID) }
	press := func(run func()) func() {
		return func() {
			a.Host.TouchHapticSelection(c)
			delete(a.botHandoverGone, h.ID)
			run()
		}
	}
	take := func(user bool) func() {
		return press(func() {
			bots.TakeScreenAsync(e.ServerID, h.SessionID, user, func(err error) {
				if err != nil {
					if a.botHandoverGone == nil {
						a.botHandoverGone = map[string]bool{}
					}
					a.botHandoverGone[h.ID] = true
				} else if user {
					show()
				}
			})
		})
	}
	card.buttons = func() {
		if scr.User {
			kit.ChatButton(c, "bot-handover-done-"+h.ID, tx.BotsComputerDone(), true).Disabled(off).OnClick(take(false))
			kit.ChatButton(c, "bot-handover-open-"+h.ID, tx.BotsComputerOpen(), false).Disabled(away).OnClick(press(show))
			return
		}
		kit.ChatButton(c, "bot-handover-take-"+h.ID, tx.BotsHandoverTake(), true).Disabled(off).OnClick(take(true))
		kit.ChatButton(c, "bot-handover-not-now-"+h.ID, tx.BotsHandoverNotNow(), false).Disabled(off).OnClick(press(func() {
			bots.DeclineScreenAsync(e.ServerID, h.SessionID, nil)
		}))
	}
	a.renderBotCard(c, args, card)
}
