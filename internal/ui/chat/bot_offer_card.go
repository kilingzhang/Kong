package chat

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// offer shows what the bot proposes: work it can do, a routine it can add, or a
// change to one it has, with the user's answer once there is one.
func (r botRow) offer() {
	tx, bots, o := r.Tx, r.Host.Bots(), *r.about().Offer
	off := func() bool {
		e, ok := bots.FindByChat(r.sid())
		return !ok || e.Offline
	}
	yes, no, saidYes, saidNo := tx.BotsOfferYes(), tx.BotsOfferNo(), tx.BotsOfferSaidYes(), tx.BotsOfferSaidNo()
	if o.Kind == agentproto.BotOfferRoutine && o.Routine != nil {
		yes, no, saidYes, saidNo = tx.BotsOfferAdd(), tx.BotsOfferDismiss(), tx.BotsOfferAdded(), tx.BotsOfferDismissed()
		if o.Was != nil {
			yes, saidYes = tx.BotsOfferChange(), tx.BotsOfferChanged()
		}
	}
	state := live.Of(func() string {
		e, _ := bots.FindByChat(r.sid())
		return botOfferState(e, o)
	})
	answer := func(key, label string, accept bool) cardButton {
		return cardButton{"bot-offer-" + key + "-" + o.ID, label, accept, off, func() {
			e, _ := bots.FindByChat(r.sid())
			bots.AnswerOfferAsync(e, o.ID, accept, func(err error) {
				if err != nil {
					r.Host.QueueToast("error", o.Title, err.Error())
				}
			})
		}}
	}
	r.botCard(botCard{
		key: "bot-offer-" + o.ID, fresh: r.fresh(),
		says: func() botCardSays {
			now := r.offers(o)
			switch state() {
			case agentproto.BotOfferAccepted:
				now.ended, now.good = saidYes, true
			case agentproto.BotOfferDismissed:
				now.ended = saidNo
			}
			return now
		},
		buttons: func() []cardButton {
			if state() != agentproto.BotOfferOpen {
				return nil
			}
			return []cardButton{answer("yes", yes, true), answer("no", no, false)}
		},
	})
}

// offers are the words of an offer. Yes takes a routine as it is, so everything
// that starts it and all it does stand on the card.
func (r botRow) offers(o agentproto.BotOffer) botCardSays {
	tx, says := r.Tx, botCardSays{title: o.Title, text: o.Detail}
	if o.Kind != agentproto.BotOfferRoutine || o.Routine == nil {
		return says
	}
	_, zone := r.Host.Bots().TimeZone()
	says.over = tx.BotsOfferRoutine()
	if was := o.Was; was != nil {
		says.over = tx.BotsOfferRoutineChange() + " · " + was.Name
		if o.Routine.Name != "" {
			says.over += " → " + o.Routine.Name
		}
	}
	for _, t := range o.Routine.Triggers {
		says.over += " · " + kit.BotTriggerWhen(tx, t, zone)
	}
	if o.Routine.Flow != nil && o.Routine.Flow.Name != "" {
		says.over += " · " + o.Routine.Flow.Name
	}
	if says.text = o.Routine.Instruction; o.Detail != "" && o.Detail != says.text {
		says.text = strings.TrimSpace(o.Detail + "\n\n" + says.text)
	}
	says.whole = true
	return says
}

// outcome is how a card ended, in a few words.
func (r botRow) outcome() (icon kit.IconRef, text string) {
	tx, rec := r.Tx, r.Item.SchedulerEvent.Bot.Card
	computer := ""
	if rec.Computer != nil {
		if computer = rec.Computer.Name; rec.Computer.Here {
			home, _ := kit.SplitServerEntityID(r.sid())
			computer = r.gwMgr.ServerLabel(home)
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

// act is the line for an answered card, with what it was about
// behind a click.
func (r botRow) act(icon kit.IconRef, outcome string) botAct {
	rec := r.Item.SchedulerEvent.Bot.Card
	title := kit.FirstNonEmptyString(rec.Title, r.Item.SchedulerEvent.Title)
	act := botAct{icon: icon, text: outcome}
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
