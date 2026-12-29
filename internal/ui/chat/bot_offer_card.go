package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// renderBotOffer shows what the bot proposes: work it can do, a routine it can
// add, or a change to one it has, with the user's answer once there is one.
func (a *Controller) renderBotOffer(c *ui.Context, args botTimelineRowArgs) {
	tx := args.Tx
	o := *args.Item.SchedulerEvent.Bot.Offer
	bots := a.Host.Bots()
	e, ok := bots.FindByChat(args.Session.ID)
	card := botCard{key: "bot-offer-" + o.ID, title: o.Title, text: o.Detail}
	yes, no, saidYes, saidNo := tx.BotsOfferYes(), tx.BotsOfferNo(), tx.BotsOfferSaidYes(), tx.BotsOfferSaidNo()
	if o.Kind == agentproto.BotOfferRoutine && o.Routine != nil {
		yes, no, saidYes, saidNo = tx.BotsOfferAdd(), tx.BotsOfferDismiss(), tx.BotsOfferAdded(), tx.BotsOfferDismissed()
		_, zone := bots.TimeZone()
		card.over = tx.BotsOfferRoutine()
		if was := o.Was; was != nil {
			yes, saidYes = tx.BotsOfferChange(), tx.BotsOfferChanged()
			card.over = tx.BotsOfferRoutineChange() + " · " + was.Name
			if o.Routine.Name != "" {
				card.over += " → " + o.Routine.Name
			}
		}
		// Yes takes the routine as it is, so everything that starts it and all
		// it does stand on the card.
		for _, t := range o.Routine.Triggers {
			card.over += " · " + kit.BotTriggerWhen(tx, t, zone)
		}
		if o.Routine.Flow != nil && o.Routine.Flow.Name != "" {
			card.over += " · " + o.Routine.Flow.Name
		}
		if card.text = o.Routine.Instruction; o.Detail != "" && o.Detail != card.text {
			card.text = strings.TrimSpace(o.Detail + "\n\n" + card.text)
		}
		card.whole = true
	}
	answer := func(accept bool) func() {
		return func() {
			a.Host.TouchHapticSelection(c)
			bots.AnswerOfferAsync(e, o.ID, accept, func(err error) {
				if err != nil {
					a.Host.QueueToast("error", o.Title, err.Error())
				}
			})
		}
	}
	switch botOfferState(e, o) {
	case agentproto.BotOfferAccepted:
		card.ended, card.good = saidYes, true
	case agentproto.BotOfferDismissed:
		card.ended = saidNo
	case agentproto.BotOfferOpen:
		card.buttons = func() {
			kit.ChatButton(c, "bot-offer-yes-"+o.ID, yes, true).Disabled(!ok || e.Offline).OnClick(answer(true))
			kit.ChatButton(c, "bot-offer-no-"+o.ID, no, false).Disabled(!ok || e.Offline).OnClick(answer(false))
		}
	}
	a.renderBotCard(c, args, card)
}

// botCardOutcome is how a card ended, in a few words.
func (a *Controller) botCardOutcome(args botTimelineRowArgs) (icon kit.IconRef, text string) {
	tx, rec := args.Tx, args.Item.SchedulerEvent.Bot.Card
	computer := ""
	if rec.Computer != nil {
		if computer = rec.Computer.Name; rec.Computer.Here {
			home, _ := kit.SplitServerEntityID(args.Session.ID)
			computer = a.gwMgr.ServerLabel(home)
		}
	}
	switch rec.Outcome {
	case agentproto.BotCardAllowed:
		return kit.CheckIcon, tx.BotsCardAllowedOnce()
	case agentproto.BotCardSaved:
		return kit.CheckIcon, tx.BotsComputerOpened(computer)
	case agentproto.BotCardDenied:
		if computer != "" {
			return kit.CloseIcon, tx.BotsComputerClosed(computer)
		}
		return kit.CloseIcon, tx.BotsCardDenied()
	case agentproto.BotCardExpired, agentproto.BotCardClosed:
		return kit.CloseIcon, tx.BotsCardExpired()
	case agentproto.BotCardAnswered:
		return kit.CheckIcon, FirstSingleLine(rec.Detail)
	}
	return kit.IconRef{}, ""
}

// botCardAct is the line for an answered card, with what it was about
// behind a click.
func botCardAct(args botTimelineRowArgs, icon kit.IconRef, outcome string) *botAct {
	rec := args.Item.SchedulerEvent.Bot.Card
	title := kit.FirstNonEmptyString(rec.Title, args.Item.SchedulerEvent.Title)
	act := &botAct{icon: icon, text: outcome}
	if title != "" {
		act.text = title + " · " + outcome
	}
	for _, s := range []string{strings.TrimSpace(rec.Detail), strings.TrimSpace(rec.Why)} {
		if s != "" && s != title && s != outcome {
			act.steps = append(act.steps, s)
		}
	}
	return act
}
