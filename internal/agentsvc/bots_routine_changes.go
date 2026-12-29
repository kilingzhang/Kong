//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
	"kong/locales"
	"reflect"
	"slices"
	"strings"
	"time"
)

// A change to a routine is offered like a new one: the bot, or Kong itself, says
// what would be different, and the routine stays as it is until the user agrees.

// routineOfBot returns a routine of this bot.
func (s *Service) routineOfBot(botID, id string) (agentproto.BotRoutine, error) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.routines[id]
	if r == nil || r.Routine.BotID != botID {
		return agentproto.BotRoutine{}, errBotRoutineNotFound
	}
	return r.Routine.Clone(), nil
}

// routineChange checks an offered change and reduces it to what is different.
func (s *Service) routineChange(b agentproto.Bot, o agentproto.BotOffer) (agentproto.BotOffer, error) {
	was, err := s.routineOfBot(b.ID, o.Routine.ID)
	if err != nil {
		return o, err
	}
	next, given := was.Clone(), o.Routine
	next.Name = firstNonEmptyString(strings.TrimSpace(given.Name), was.Name)
	next.Instruction = firstNonEmptyString(strings.TrimSpace(given.Instruction), was.Instruction)
	if len(given.Triggers) > 0 {
		next.Triggers = given.Triggers
	}
	if next, err = agentproto.ValidateBotRoutine(next); err != nil {
		return o, err
	}
	change := agentproto.BotRoutine{ID: was.ID, BotID: b.ID}
	if next.Name != was.Name {
		change.Name = next.Name
	}
	if next.Instruction != was.Instruction {
		change.Instruction = next.Instruction
	}
	if !sameTriggers(next.Triggers, was.Triggers) {
		change.Triggers = next.Triggers
	}
	if given.Flow != nil {
		if given.Flow.Template == "" {
			return o, &agentproto.BotInvalidError{Field: "workflow", Reason: "a change can name another Workflow, not take it away. The user does that on the routine's page"}
		}
		flow, err := s.pickedRoutineFlow(given.Flow, was.Flow)
		if err != nil {
			return o, err
		}
		if !reflect.DeepEqual(flow, was.Flow) {
			change.Flow = flow
		}
	}
	if change.Name == "" && change.Instruction == "" && change.Triggers == nil && change.Flow == nil {
		return o, &agentproto.BotInvalidError{Field: "routine", Reason: "nothing would change"}
	}
	o.Routine, o.Was = &change, &was
	o.Title = firstNonEmptyString(o.Title, was.Name)
	return o, nil
}

// applyRoutineChange saves an accepted change, unless what it changes is no
// longer as the user saw it.
func (s *Service) applyRoutineChange(ctx context.Context, b agentproto.Bot, o agentproto.BotOffer) error {
	now, err := s.routineOfBot(b.ID, o.Was.ID)
	if err != nil {
		return err
	}
	in := agentproto.BotRoutineSaveInput{ID: o.Was.ID, BotID: b.ID}
	outdated := false
	if o.Routine.Name != "" {
		in.Name = &o.Routine.Name
		outdated = outdated || now.Name != o.Was.Name
	}
	if o.Routine.Instruction != "" {
		in.Instruction = &o.Routine.Instruction
		outdated = outdated || now.Instruction != o.Was.Instruction
	}
	if len(o.Routine.Triggers) > 0 {
		in.Triggers = o.Routine.Triggers
		outdated = outdated || !sameTriggers(now.Triggers, o.Was.Triggers)
	}
	if o.Routine.Flow != nil {
		in.Flow = o.Routine.Flow
		outdated = outdated || !reflect.DeepEqual(now.Flow, o.Was.Flow)
	}
	if outdated {
		return errBotOfferOutdated
	}
	return s.saveBotRoutineFromChat(ctx, in, true)
}

// sameParts reports two changes to one routine that touch the same part of it.
// Others can wait side by side: each saves only its own part.
func sameParts(a, b agentproto.BotOffer) bool {
	if a.Was == nil || b.Was == nil || a.Was.ID != b.Was.ID {
		return false
	}
	x, y := a.Routine, b.Routine
	return x.Name != "" && y.Name != "" || x.Instruction != "" && y.Instruction != "" ||
		len(x.Triggers) > 0 && len(y.Triggers) > 0 || x.Flow != nil && y.Flow != nil
}

// sameTriggers compares triggers without their IDs, which Kong gives them.
func sameTriggers(a, b []agentproto.BotTrigger) bool {
	return slices.EqualFunc(a, b, func(x, y agentproto.BotTrigger) bool {
		x.ID, y.ID = "", ""
		return reflect.DeepEqual(x, y)
	})
}

const (
	// botGoneTool is what say replaced. Instructions saved before may name it.
	botGoneTool    = "bot_report"
	botRewordLimit = 3 * time.Minute // the text can be long
	botRewordRetry = time.Hour
	botRewordTries = 3
)

// offerRewordings has a routine whose instruction names a tool that is gone
// put into today's words, and offers the user that text. Once for a routine.
func (s *Service) offerRewordings(now time.Time) {
	m := s.bots
	type job struct {
		b agentproto.Bot
		r agentproto.BotRoutine
	}
	var due []job
	m.mu.Lock()
	for _, r := range m.routines {
		b := m.bots[r.Routine.BotID]
		if b == nil || r.Reworded || r.rewordTries >= botRewordTries || now.Before(r.rewordAt) || !strings.Contains(r.Routine.Instruction, botGoneTool) {
			continue
		}
		r.rewordTries++
		r.rewordAt = now.Add(botRewordRetry)
		due = append(due, job{*b, r.Routine.Clone()})
	}
	m.mu.Unlock()
	for _, j := range due {
		sess, _, ok := s.store.FindSession(j.b.ChatSessionID)
		if !ok || !s.startBotTalk() {
			continue
		}
		go func() {
			defer m.wg.Done()
			if err := s.offerRewording(j.b, sess, j.r); err != nil {
				s.diagEvent("agent", "bots.reword_failed", map[string]any{"bot_id": j.b.ID, "routine_id": j.r.ID, "error": err.Error()})
			}
		}()
	}
}

func (s *Service) offerRewording(b agentproto.Bot, sess agentproto.Session, r agentproto.BotRoutine) error {
	text, err := s.askBot(sess, botpersona.Reword(r.Instruction, botGoneTool), botSmallTalkEffort, botRewordLimit)
	if err != nil {
		return err
	}
	if !botpersona.Reworded(r.Instruction, text, botGoneTool) {
		return errNoUsableAnswer
	}
	mark := func(done bool) {
		s.bots.mu.Lock()
		defer s.bots.mu.Unlock()
		if rec := s.bots.routines[r.ID]; rec != nil {
			rec.Reworded = done
			s.saveBotRoutineLocked(rec)
		}
	}
	mark(true) // before the card shows, so a quick answer finds it settled
	tx := locales.In(b.Language)
	if _, err = s.addBotOffer(b, agentproto.BotOffer{
		Kind:    agentproto.BotOfferRoutine,
		Title:   tx.BotsRewordOfferTitle(r.Name),
		Detail:  tx.BotsRewordOfferDetail(),
		Routine: &agentproto.BotRoutine{ID: r.ID, Instruction: text},
	}); err != nil {
		mark(false)
	}
	return err
}
