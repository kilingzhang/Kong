//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/locales"
	"slices"
	"strings"
)

// An offer is what a bot proposes: work to do, a routine to add, or a change to
// one it has. It shows as a card in the bot's chat, and nothing happens until the user says yes.

// errBotOfferAnswered reports an offer that is gone or was answered before.
var errBotOfferAnswered = &agentproto.BotInvalidError{Field: "offer_id", Reason: "this offer was answered already"}

// errBotOfferOutdated reports a change to a routine that is no longer as it
// was when the change was offered.
var errBotOfferOutdated = &agentproto.BotInvalidError{Field: "offer_id", Reason: "the routine changed since this was suggested"}

type botOfferToolArgs struct {
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Detail  string `json:"detail"`
	Routine *struct {
		agentproto.BotRoutine
		botRoutineFlowArg
	} `json:"routine"`
}

// HandleBotOffer runs a bot_offer tool call from a bot's chat.
func (s *Service) HandleBotOffer(ctx context.Context, sessionID string, raw json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfChat(sessionID, "bot_offer")
	if err != nil {
		return nil, err
	}
	var args botOfferToolArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "args", Reason: err.Error()}
	}
	in := agentproto.BotOffer{Kind: args.Kind, Title: args.Title, Detail: args.Detail}
	if args.Routine != nil {
		in.Routine = &args.Routine.BotRoutine
		var has *agentproto.BotRoutineFlow
		if id := strings.TrimSpace(in.Routine.ID); id != "" {
			was, err := s.routineOfBot(b.ID, id)
			if err != nil {
				return nil, err
			}
			has = was.Flow
		}
		if in.Routine.Flow, err = s.routineFlowSet(ctx, args.Routine.botRoutineFlowArg, has); err != nil {
			return nil, err
		}
	}
	offer, err := s.addBotOffer(b, in)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"offer_id": offer.ID, "state": "The user sees the offer as a card in this chat. Wait for their answer."})
}

// addBotOffer checks an offer, keeps it, and shows its card in the bot's chat.
func (s *Service) addBotOffer(b agentproto.Bot, o agentproto.BotOffer) (agentproto.BotOffer, error) {
	o.Kind = strings.TrimSpace(o.Kind)
	o.Title = agentproto.TruncateRunes(strings.Join(strings.Fields(o.Title), " "), agentproto.MaxBotOfferTitleRunes)
	o.Detail = agentproto.TruncateRunes(strings.TrimSpace(o.Detail), agentproto.MaxBotOfferDetailRunes)
	switch o.Kind {
	case agentproto.BotOfferWork:
		o.Routine, o.Was = nil, nil
	case agentproto.BotOfferRoutine:
		if o.Routine == nil {
			return o, &agentproto.BotInvalidError{Field: "routine", Reason: "say which routine"}
		}
		o.Was = nil
		if o.Routine.ID = strings.TrimSpace(o.Routine.ID); o.Routine.ID != "" {
			var err error
			if o, err = s.routineChange(b, o); err != nil {
				return o, err
			}
			break
		}
		r := agentproto.BotRoutine{Name: firstNonEmptyString(o.Routine.Name, o.Title), Instruction: o.Routine.Instruction, Triggers: o.Routine.Triggers}
		r, err := agentproto.ValidateBotRoutine(r)
		if err != nil {
			return o, err
		}
		if o.Routine.Flow != nil {
			if r.Flow, err = s.pickedRoutineFlow(o.Routine.Flow, nil); err != nil {
				return o, err
			}
		}
		o.Routine = &r
		o.Title = firstNonEmptyString(o.Title, r.Name)
	default:
		return o, &agentproto.BotInvalidError{Field: "kind", Reason: "use work or routine"}
	}
	if o.Title == "" {
		return o, &agentproto.BotInvalidError{Field: "title", Reason: "required"}
	}
	nowMs := s.currentTime().UnixMilli()
	o.ID, o.State, o.CreatedAtMs, o.AnsweredMs = newBotRandomID("offer_", 10), agentproto.BotOfferOpen, nowMs, 0
	m := s.bots
	m.mu.Lock()
	if m.bots[b.ID] == nil {
		m.mu.Unlock()
		return o, agentproto.ErrBotNotFound
	}
	list := m.meta.Offers[b.ID]
	for _, have := range list {
		if have.State == agentproto.BotOfferOpen && sameParts(have, o) {
			m.mu.Unlock()
			return o, errors.New("a change to this part of the routine still waits for the user's answer. Wait for it")
		}
		if have.Kind == o.Kind && strings.EqualFold(have.Title, o.Title) && have.State != agentproto.BotOfferAccepted {
			m.mu.Unlock()
			return o, fmt.Errorf("the user has seen this offer already (%s). Do not repeat it", have.State)
		}
	}
	list = append(slices.Clone(list), o)
	if n := len(list) - agentproto.MaxBotOffers; n > 0 {
		list = list[n:]
	}
	if m.meta.Offers == nil {
		m.meta.Offers = map[string][]agentproto.BotOffer{}
	}
	m.meta.Offers[b.ID] = list
	err := s.saveBotsLocked()
	m.mu.Unlock()
	if err != nil {
		return o, err
	}
	s.EmitSchedulerEvent(b.ChatSessionID, agentproto.SchedulerEventMeta{
		Module:      agentproto.SchedulerModuleBot,
		EventKind:   agentproto.BotEventOffer,
		Title:       o.Title,
		Detail:      o.Detail,
		CreatedAtMs: nowMs,
		Bot:         &agentproto.BotEventDetail{BotID: b.ID, Offer: &o},
	})
	// A turn the user started ends with a message that notifies them.
	alone := !s.TurnUserDirected(b.ChatSessionID)
	s.noteBotMessage(b, botMessageNote{text: o.Title, unread: alone, tell: alone})
	return o, nil
}

// AnswerBotOffer records the user's yes or no. Yes to a routine adds it as
// the card shows it; yes to work starts it as if the user had asked.
func (s *Service) AnswerBotOffer(ctx context.Context, in agentproto.BotOfferAnswerInput) error {
	b, ok := s.Bot(in.BotID)
	if !ok {
		return agentproto.ErrBotNotFound
	}
	take := func(from, to string) (agentproto.BotOffer, error) {
		m := s.bots
		m.mu.Lock()
		defer m.mu.Unlock()
		list := m.meta.Offers[b.ID]
		i := slices.IndexFunc(list, func(o agentproto.BotOffer) bool { return o.ID == in.OfferID && o.State == from })
		if i < 0 {
			return agentproto.BotOffer{}, errBotOfferAnswered
		}
		list[i].State, list[i].AnsweredMs = to, s.currentTime().UnixMilli()
		return list[i], s.saveBotsLocked()
	}
	if !in.Accept {
		_, err := take(agentproto.BotOfferOpen, agentproto.BotOfferDismissed)
		s.notifyBotsChanged()
		return err
	}
	o, err := take(agentproto.BotOfferOpen, agentproto.BotOfferAccepted)
	if err != nil {
		return err
	}
	switch o.Kind {
	case agentproto.BotOfferRoutine:
		r := o.Routine
		if o.Was != nil {
			if err := s.applyRoutineChange(ctx, b, o); errors.Is(err, errBotOfferOutdated) || errors.Is(err, errBotRoutineNotFound) {
				// Another try would end the same way, so the card is over.
				_, _ = take(agentproto.BotOfferAccepted, agentproto.BotOfferDismissed)
				s.notifyBotsChanged()
				return err
			} else if err != nil {
				_, _ = take(agentproto.BotOfferAccepted, agentproto.BotOfferOpen)
				s.notifyBotsChanged()
				return err
			}
			break
		}
		_, err = s.SaveBotRoutine(ctx, agentproto.BotRoutineSaveInput{BotID: b.ID, Name: &r.Name, Instruction: &r.Instruction, Triggers: r.Triggers, Flow: r.Flow})
	default:
		_, err = s.StartTurnWithClientMessageID(ctx, b.ChatSessionID, locales.In(b.Language).BotsOfferAcceptMessage(o.Title), agentproto.TurnOptions{ClientMessageID: o.ID})
	}
	if err != nil {
		// Nothing started, so the card stays open for another try.
		_, _ = take(agentproto.BotOfferAccepted, agentproto.BotOfferOpen)
	}
	s.notifyBotsChanged()
	return err
}

// botOffersNote lists for the bot what it offered lately, so it does not repeat itself.
func botOffersNote(offers []agentproto.BotOffer) []string {
	var out []string
	for i := len(offers) - 1; i >= 0 && len(out) < 8; i-- {
		o := offers[i]
		state := "waiting for their answer"
		switch o.State {
		case agentproto.BotOfferAccepted:
			state = "they said yes"
		case agentproto.BotOfferDismissed:
			state = "they said no"
		}
		out = append(out, fmt.Sprintf("- %s (%s)", o.Title, state))
	}
	slices.Reverse(out)
	return out
}
