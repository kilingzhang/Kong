package chat

import (
	"kong/internal/agentproto"
	"kong/internal/ui/live"
)

const botHandoverSource = "bot_handover_card"

// handover asks the user to do a step in the bot's browser, such as signing in
// or paying.
func (r botRow) handover() {
	tx, bots, about := r.Tx, r.Host.Bots(), live.Of(r.about)
	id, screen := about().Handover.ID, about().Handover.SessionID
	live.Sync(func() {
		if about().Handover.State != agentproto.BotAskOpen {
			delete(r.botHandoverGone, id)
		}
	})
	away := func() bool {
		e, ok := bots.FindByChat(r.sid())
		return !ok || e.Offline
	}
	server := func() string {
		e, _ := bots.FindByChat(r.sid())
		return e.ServerID
	}
	off := func() bool { return away() || bots.TakingScreen(server(), screen) }
	show := func() { r.Host.OpenBotScreen(r.sid(), screen) }
	take := func(user bool) {
		bots.TakeScreenAsync(server(), screen, user, func(err error) {
			if err != nil {
				if r.botHandoverGone == nil {
					r.botHandoverGone = map[string]bool{}
				}
				r.botHandoverGone[id] = true
			} else if user {
				show()
			}
		})
	}
	answer := func(key, label string, primary bool, off func() bool, run func()) cardButton {
		return cardButton{"bot-handover-" + key + "-" + id, label, primary, off, func() {
			delete(r.botHandoverGone, id)
			run()
		}}
	}
	r.botCard(botCard{
		key: r.Item.ID, fresh: r.fresh(),
		says: func() botCardSays {
			h := *about().Handover
			now := botCardSays{title: tx.BotsHandoverTitle(), text: h.Reason}
			if h.Site != "" {
				now.title = tx.BotsHandoverTitleOn(agentproto.SiteName(h.Site))
			}
			switch {
			case h.State == agentproto.BotAskDone:
				now.ended, now.good = tx.BotsHandoverDone(), true
			case h.State != agentproto.BotAskOpen:
				now.ended = tx.BotsHandoverClosed()
			case r.botHandoverGone[id]:
				now.problem = tx.BotsHandoverGone()
			}
			return now
		},
		buttons: func() []cardButton {
			if scr, _ := bots.Screen(server(), screen); scr.User {
				return []cardButton{
					answer("done", tx.BotsComputerDone(), true, off, func() { take(false) }),
					answer("open", tx.BotsComputerOpen(), false, away, show),
				}
			}
			return []cardButton{
				answer("take", tx.BotsHandoverTake(), true, off, func() { take(true) }),
				answer("not-now", tx.BotsHandoverNotNow(), false, off, func() { bots.DeclineScreenAsync(server(), screen, nil) }),
			}
		},
	})
}
