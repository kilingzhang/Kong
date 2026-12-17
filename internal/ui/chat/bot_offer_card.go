package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// renderBotOffer shows what the bot proposes: work it can do, or a routine it
// can add, with the user's answer once there is one.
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
		// Add takes the routine as it is, so everything that starts it and all
		// it does stand on the card.
		for _, t := range o.Routine.Triggers {
			card.over += " · " + kit.BotTriggerWhen(tx, t, zone)
		}
		if card.text = o.Routine.Instruction; o.Detail != "" && o.Detail != card.text {
			card.text = o.Detail + "\n\n" + card.text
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

// botReviewOutcome is how an action ended that Auto Review did not let run by
// itself, in a few words. rule is what the user can still allow for the next
// time, after nobody answered in time.
func (a *Controller) botReviewOutcome(args botTimelineRowArgs) (icon kit.IconRef, text, rule string) {
	tx, rec := args.Tx, args.Item.SchedulerEvent.Bot.Review
	computer := ""
	if rec.Computer != nil {
		if computer = rec.Computer.Name; rec.Computer.Here {
			home, _ := kit.SplitServerEntityID(args.Session.ID)
			computer = a.gwMgr.ServerLabel(home)
		}
	}
	switch rec.Outcome {
	case agentproto.BotReviewAllowed:
		return kit.CheckIcon, tx.BotsReviewAllowedOnce(), ""
	case agentproto.BotReviewSaved:
		if computer != "" {
			return kit.CheckIcon, tx.BotsComputerOpened(computer), ""
		}
		return kit.CheckIcon, tx.BotsReviewSaved(), ""
	case agentproto.BotReviewDenied:
		if computer != "" {
			return kit.CloseIcon, tx.BotsComputerClosed(computer), ""
		}
		return kit.CloseIcon, tx.BotsReviewDenied(), ""
	case agentproto.BotReviewExpired, agentproto.BotReviewClosed:
		if rec.Rule != "" && a.Host.Bots().Review().Allows(rec.Rule) {
			return kit.CheckIcon, tx.BotsReviewSaved(), ""
		}
		return kit.CloseIcon, tx.BotsReviewExpired(), rec.Rule
	case agentproto.BotReviewBlocked:
		return kit.AgentShieldWriteIcon, tx.BotsReviewBlocked(), ""
	case agentproto.BotReviewAnswered:
		return kit.CheckIcon, FirstSingleLine(rec.Detail), ""
	}
	return kit.IconRef{}, "", ""
}

// botReviewAct is the line for a reviewed action, with what it was about
// behind a click.
func botReviewAct(args botTimelineRowArgs, icon kit.IconRef, outcome string) *botAct {
	rec := args.Item.SchedulerEvent.Bot.Review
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

// renderBotReview lets the user allow an action for the next time, after
// nobody answered in time.
func (a *Controller) renderBotReview(c *ui.Context, args botTimelineRowArgs, outcome, rule string) {
	tx, rec := args.Tx, args.Item.SchedulerEvent.Bot.Review
	title := kit.FirstNonEmptyString(rec.Title, args.Item.SchedulerEvent.Title)
	card := botCard{key: "bot-review-" + args.Item.ID, over: outcome, title: title}
	if detail := strings.TrimSpace(rec.Detail); detail != title {
		card.text = detail
	}
	card.buttons = func() {
		kit.ChatButton(c, "bot-review-next-"+args.Item.ID, tx.BotsReviewAllowNext(), false).Tooltip(tx.BotsReviewAlwaysSaves(rule)).OnClick(func() {
			a.Host.TouchHapticSelection(c)
			a.Host.Bots().AllowAlwaysAsync(rule, func(err error) {
				if err != nil {
					a.Host.QueueToast("error", title, err.Error())
				}
			})
		})
	}
	a.renderBotCard(c, args, card)
}
