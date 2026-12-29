//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"testing"
	"time"
)

// A change to a routine is offered like a new one. Yes saves what the card
// shows and leaves the rest as it is by then.
func TestOfferChangesARoutine(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	chatID := env.bot.ChatSessionID
	r := env.addRoutine(t, "Health", agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule, TimeOfDay: "09:00"})
	// The newest that waits, or else the newest.
	last := func() agentproto.BotOffer {
		list := env.view(t, env.bot.ID).Offers
		for i := len(list) - 1; i >= 0; i-- {
			if list[i].State == agentproto.BotOfferOpen {
				return list[i]
			}
		}
		return list[len(list)-1]
	}
	answer := func(yes bool) error {
		return env.svc.AnswerBotOffer(context.Background(), agentproto.BotOfferAnswerInput{BotID: env.bot.ID, OfferID: last().ID, Accept: yes})
	}

	other := env.createBot(t, "Other")
	if err := offer(env.svc, other.ChatSessionID, `{"kind":"routine","title":"Mine now","routine":{"id":"`+r.ID+`","instruction":"Something else"}}`); !errors.Is(err, errBotRoutineNotFound) {
		t.Fatalf("a change to another bot's routine = %v", err)
	}
	wantInvalid(t, offer(env.svc, chatID, `{"kind":"routine","title":"Same","routine":{"id":"`+r.ID+`","triggers":[{"type":"schedule","time_of_day":"09:00"}]}}`), "routine")
	wantInvalid(t, offer(env.svc, chatID, `{"kind":"routine","title":"No Workflow","routine":{"id":"`+r.ID+`","workflow":"none"}}`), "workflow")

	// Only what changes is on the card, and nothing changes before the yes.
	if err := offer(env.svc, chatID, `{"kind":"routine","title":"Later in the day","routine":{"id":"`+r.ID+`","triggers":[{"type":"schedule","time_of_day":"11:00"}]}}`); err != nil {
		t.Fatalf("offer a change: %v", err)
	}
	if o := last(); o.Was == nil || o.Was.Name != "Health" || o.Routine.Instruction != "" || o.Routine.Name != "" || o.Routine.Triggers[0].TimeOfDay != "11:00" {
		t.Fatalf("offer = %+v", o)
	}
	if now := env.detail(t, r.ID); now.Triggers[0].TimeOfDay != "09:00" {
		t.Fatalf("the routine changed before the yes: %+v", now.Triggers)
	}
	if err := offer(env.svc, chatID, `{"kind":"routine","title":"Another time","routine":{"id":"`+r.ID+`","triggers":[{"type":"schedule","time_of_day":"12:00"}]}}`); err == nil || !strings.Contains(err.Error(), "still waits") {
		t.Fatalf("two open changes to one part = %v", err)
	}
	// Another part of it can wait beside it.
	if err := offer(env.svc, chatID, `{"kind":"routine","title":"Another name","routine":{"id":"`+r.ID+`","name":"Pulse"}}`); err != nil {
		t.Fatalf("a change to another part: %v", err)
	}
	if err := answer(false); err != nil {
		t.Fatal(err)
	}
	// What the user does meanwhile to the rest of it stays.
	name, off := "Morning health", false
	if _, err := env.svc.SaveBotRoutine(context.Background(), agentproto.BotRoutineSaveInput{ID: r.ID, Name: &name, Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if err := answer(true); err != nil {
		t.Fatalf("Yes: %v", err)
	}
	now := env.detail(t, r.ID)
	if now.Name != name || now.Enabled || now.Instruction != r.Instruction || len(now.Triggers) != 1 || now.Triggers[0].TimeOfDay != "11:00" || len(env.view(t, env.bot.ID).Routines) != 1 {
		t.Fatalf("routine = %+v", now)
	}

	// A text the user wrote since is never replaced, and the card is over.
	if err := offer(env.svc, chatID, `{"kind":"routine","title":"Clearer words","routine":{"id":"`+r.ID+`","instruction":"Look at every server."}}`); err != nil {
		t.Fatal(err)
	}
	mine := "Look at the two servers I named."
	if _, err := env.svc.SaveBotRoutine(context.Background(), agentproto.BotRoutineSaveInput{ID: r.ID, Instruction: &mine}); err != nil {
		t.Fatal(err)
	}
	if err := answer(true); !errors.Is(err, errBotOfferOutdated) || last().State != agentproto.BotOfferDismissed || env.detail(t, r.ID).Instruction != mine {
		t.Fatalf("an outdated change = %v, %+v", err, last())
	}
}

// A routine that names the tool say replaced gets its text in today's words on
// a card: once, whole, and only when the user agrees.
func TestRoutineNamingAGoneToolIsReworded(t *testing.T) {
	env, clerk := newClerkEnv(t)
	r := env.addRoutine(t, "Health", agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule, TimeOfDay: "09:00"})
	old := "Look at the servers.\nWithout a change, end quietly (bot_report quiet)."
	if _, err := env.svc.SaveBotRoutine(context.Background(), agentproto.BotRoutineSaveInput{ID: r.ID, Instruction: &old}); err != nil {
		t.Fatal(err)
	}
	asked := func() int { return len(clerk.asked("It names the tool bot_report")) }
	answers := func(text string) {
		clerk.mu.Lock()
		clerk.reworded = text
		clerk.mu.Unlock()
	}
	offers := func() []agentproto.BotOffer { return env.view(t, env.bot.ID).Offers }

	// An answer that lost half of the text is no offer; the next try waits.
	answers("Use say.")
	env.tick()
	botWait(t, "the first try", func() bool { return asked() == 1 })
	env.later(time.Minute)
	if asked() != 1 || len(offers()) != 0 {
		t.Fatalf("asked %d times, offers = %+v", asked(), offers())
	}
	good := "Look at the servers.\nWithout a change, end quietly (say with decision nothing)."
	answers(good)
	env.later(botRewordRetry)
	botWait(t, "the offer", func() bool { return len(offers()) == 1 })
	if o := offers()[0]; o.Was == nil || o.Was.ID != r.ID || o.Routine.Instruction != good || env.detail(t, r.ID).Instruction != old {
		t.Fatalf("offer = %+v", o)
	}
	// A no is final: Kong does not come back with it.
	if err := env.svc.AnswerBotOffer(context.Background(), agentproto.BotOfferAnswerInput{BotID: env.bot.ID, OfferID: offers()[0].ID}); err != nil {
		t.Fatal(err)
	}
	env.later(2 * botRewordRetry)
	if asked() != 2 || len(offers()) != 1 || env.detail(t, r.ID).Instruction != old {
		t.Fatalf("asked %d times, offers = %+v", asked(), offers())
	}
}
