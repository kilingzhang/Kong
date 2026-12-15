//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// newPrimaryEnv is a botEnv whose bot is the primary one, after its hello.
func newPrimaryEnv(t *testing.T, sys *fakeSystemOne, lang string) *botEnv {
	t.Helper()
	url := ""
	if sys != nil {
		url = sys.serve(t)
	}
	env := newBotEnvAt(t, t.TempDir(), url)
	proj, _, err := env.svc.AddProject("Kong", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env.work, _, err = env.svc.CreateSession(proj.ID, "Fix release script", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	env.driver.push(botTurnStep{reply: "Hi, I'm your assistant."})
	in := botInput("Assistant")
	in.Primary, in.Language = true, &lang
	env.bot, err = env.svc.UpsertBot(context.Background(), in)
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	env.waitPrompts(t, 1)
	botWait(t, "the first offer", func() bool { return len(env.view(t, env.bot.ID).Offers) == 1 })
	env.tick()
	return env
}

func TestPrimaryBotSaysHelloAndSuggestsABrief(t *testing.T) {
	for lang, brief := range map[string]string{"en": "Morning brief", "zh-Hans": "晨间简报"} {
		t.Run(lang, func(t *testing.T) {
			env := newPrimaryEnv(t, nil, lang)
			hello, ok := agentproto.ParseSystemEventPrompt(env.driver.lastPrompt())
			if !ok || hello.Kind != agentproto.TurnItemSourceBotHello {
				t.Fatalf("first turn = %q, want the hidden hello", env.driver.lastPrompt())
			}
			v := env.view(t, env.bot.ID)
			if len(env.events(agentproto.BotEventReport)) != 0 || !env.chat(t).HasUnread {
				t.Fatalf("the hello is a plain, unread message: %+v", v)
			}
			o := v.Offers[0]
			if o.Kind != agentproto.BotOfferRoutine || o.State != agentproto.BotOfferOpen || o.Routine == nil || o.Routine.Name != brief || o.Routine.Triggers[0].TimeOfDay != botBriefTime {
				t.Fatalf("offer = %+v, want the %s", o, brief)
			}
			if len(v.Routines) != 0 {
				t.Fatalf("routines = %+v, want none until the user says yes", v.Routines)
			}
			if err := env.svc.AnswerBotOffer(context.Background(), agentproto.BotOfferAnswerInput{BotID: v.ID, OfferID: o.ID, Accept: true}); err != nil {
				t.Fatalf("AnswerBotOffer: %v", err)
			}
			v = env.view(t, env.bot.ID)
			if len(v.Routines) != 1 || v.Routines[0].Name != brief || !v.Routines[0].Enabled || v.Offers[0].State != agentproto.BotOfferAccepted {
				t.Fatalf("after Add: %+v", v)
			}
			// Another bot says nothing on its own.
			env.createBot(t, "Plain")
			env.noPrompts(t, 1, "an ordinary bot")
		})
	}
}

// Nothing new costs nothing. What happened is judged by System One every
// quarter hour, sooner when a session waits or failed.
func TestCheckInAsksSystemOneBeforeWaking(t *testing.T) {
	sys := &fakeSystemOne{scores: map[string]float64{"needs_user": 0.1}}
	env := newPrimaryEnv(t, sys, "en")
	env.later(time.Hour)
	if n := len(sys.asked()); n != 0 {
		t.Fatalf("System One was asked %d times with nothing new", n)
	}
	checkedIn := func(d time.Duration) {
		t.Helper()
		n := env.view(t, env.bot.ID).CheckedInAtMs
		env.later(d)
		botWait(t, "the check-in", func() bool { return env.view(t, env.bot.ID).CheckedInAtMs > n })
	}
	env.setWork(t, finishedTurn("turn-1", "Rewrote the release script."))
	checkedIn(time.Minute) // the last check-in was an hour ago
	env.noPrompts(t, 1, "a finished session System One turned down")
	mustContain(t, "what System One was asked", sys.asked()[0], `"event":"session_finished"`, "Rewrote the release script.")

	env.setWork(t, finishedTurn("turn-2", "Tidied up."))
	env.later(10 * time.Minute)
	if n := len(sys.asked()); n != 1 {
		t.Fatalf("System One was asked %d times before the quarter hour", n)
	}

	// A failure does not wait for the quarter hour.
	sys.mu.Lock()
	sys.scores["needs_user"] = 0.9
	sys.mu.Unlock()
	env.setWork(t, failedTurn("turn-3", "exit status 1"))
	env.tick()
	env.noPrompts(t, 1, "a failure just now")
	env.driver.push(botTurnStep{reply: "The release script failed.", report: &agentproto.BotReport{Status: agentproto.BotReportNeedsYou}})
	checkedIn(botCheckInNudgeDelay)
	prompt := env.waitPrompts(t, 2)[1]
	ev, _ := agentproto.ParseSystemEventPrompt(prompt)
	if ev.Kind != agentproto.TurnItemSourceBotCheckIn {
		t.Fatalf("check-in prompt = %q", prompt)
	}
	mustContain(t, "the check-in", ev.Body, "failed: exit status 1", "finished: Tidied up.")
	if strings.Index(ev.Body, "exit status 1") > strings.Index(ev.Body, "Tidied up") {
		t.Fatalf("what is urgent comes first:\n%s", ev.Body)
	}
	botWait(t, "the chat to need the user", func() bool { return env.view(t, env.bot.ID).State == agentproto.BotStateNeedsYou })
	env.later(20 * time.Minute)
	env.noPrompts(t, 2, "the same events again")
}

func TestCheckInWithoutSystemOneWakesOnlyForTrouble(t *testing.T) {
	env := newPrimaryEnv(t, nil, "en")
	env.setWork(t, finishedTurn("turn-1", "Done."))
	env.later(20 * time.Minute)
	env.noPrompts(t, 1, "a finished session")
	env.setWork(t, failedTurn("turn-2", "exit status 1"))
	env.tick()
	env.later(20 * time.Minute)
	env.waitPrompts(t, 2)

	// Off means off, and what happens meanwhile is not saved up for a model.
	if _, err := env.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, CheckIn: &agentproto.BotCheckIn{Off: true}}); err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	env.setWork(t, failedTurn("turn-3", "exit status 2"))
	env.tick()
	env.later(5 * time.Hour)
	env.noPrompts(t, 2, "check-ins turned off")
}

// Every few hours by day the bot looks around, if anything happened since.
func TestFullCheckIn(t *testing.T) {
	env := newPrimaryEnv(t, nil, "en")
	env.later(4 * time.Hour) // 13:00
	env.noPrompts(t, 1, "a full check-in with nothing since the last one")
	env.say(t, "How are you?")
	env.later(time.Minute)
	prompt := env.waitPrompts(t, 3)[2]
	mustContain(t, "the full check-in", prompt, "kind: bot_check_in", "to look for work worth taking off the user's plate")
	// It needs the user or a session to have done something since.
	env.later(4 * time.Hour)
	env.noPrompts(t, 3, "a second full check-in with nothing since")
	env.say(t, "And now?")
	env.later(time.Minute)
	env.waitPrompts(t, 5)
	env.later(5*time.Hour + 30*time.Minute) // 22:32
	env.say(t, "Still up?")
	env.later(time.Minute)
	env.noPrompts(t, 6, "a full check-in at night")
	env.later(10 * time.Hour)
	env.waitPrompts(t, 7)
}

func offer(svc *Service, chatID, args string) error {
	_, err := svc.HandleBotOffer(chatID, json.RawMessage(args))
	return err
}

func TestBotOffers(t *testing.T) {
	env := newBotEnv(t, nil)
	chatID := env.bot.ChatSessionID
	answer := func(o agentproto.BotOffer, yes bool) error {
		return env.svc.AnswerBotOffer(context.Background(), agentproto.BotOfferAnswerInput{BotID: env.bot.ID, OfferID: o.ID, Accept: yes})
	}
	offers := func() []agentproto.BotOffer { return env.view(t, env.bot.ID).Offers }

	wantInvalid(t, offer(env.svc, chatID, `{"kind":"gift","title":"x"}`), "kind")
	wantInvalid(t, offer(env.svc, chatID, `{"kind":"work"}`), "title")
	wantInvalid(t, offer(env.svc, chatID, `{"kind":"routine","title":"x"}`), "routine")
	if err := offer(env.svc, env.work.ID, `{"kind":"work","title":"x"}`); err == nil {
		t.Fatal("an ordinary session made an offer")
	}

	// Work: the card shows in the chat, and Yes starts it as if the user had asked.
	if err := offer(env.svc, chatID, `{"kind":"work","title":"Fix the flaky test","detail":"It failed three times today."}`); err != nil {
		t.Fatalf("bot_offer: %v", err)
	}
	cards := env.events(agentproto.BotEventOffer)
	if len(cards) != 1 || cards[0].Bot == nil || cards[0].Bot.Offer == nil || cards[0].Bot.Offer.Title != "Fix the flaky test" || !env.chat(t).HasUnread {
		t.Fatalf("cards = %+v", cards)
	}
	if err := offer(env.svc, chatID, `{"kind":"work","title":"fix the flaky TEST"}`); err == nil {
		t.Fatal("the same offer was made twice")
	}
	var origin string
	env.driver.push(botTurnStep{reply: "On it.", during: func(id string) { origin = env.svc.TurnOrigin(id) }})
	if err := answer(offers()[0], true); err != nil {
		t.Fatalf("Yes: %v", err)
	}
	env.waitPrompts(t, 1)
	if origin != TurnOriginUser || env.driver.lastPrompt() != "Yes, please do this: Fix the flaky test" {
		t.Fatalf("Yes started a %q turn with %q", origin, env.driver.lastPrompt())
	}
	if err := answer(offers()[0], true); !errors.Is(err, errBotOfferAnswered) {
		t.Fatalf("answering again = %v", err)
	}

	// No thanks is remembered.
	if err := offer(env.svc, chatID, `{"kind":"work","title":"Tidy the changelog"}`); err != nil {
		t.Fatalf("bot_offer: %v", err)
	}
	if err := answer(offers()[1], false); err != nil || offers()[1].State != agentproto.BotOfferDismissed {
		t.Fatalf("No thanks = %v, %+v", err, offers()[1])
	}
	if err := offer(env.svc, chatID, `{"kind":"work","title":"Tidy the changelog"}`); err == nil || !strings.Contains(err.Error(), "dismissed") {
		t.Fatalf("an offer turned down before = %v", err)
	}

	// A yes that could not start leaves the card open.
	if err := offer(env.svc, chatID, `{"kind":"work","title":"Update the docs"}`); err != nil {
		t.Fatalf("bot_offer: %v", err)
	}
	env.driver.push(botTurnStep{startErr: errors.New("engine unavailable")})
	if err := answer(offers()[2], true); err == nil || offers()[2].State != agentproto.BotOfferOpen {
		t.Fatalf("a failed start = %v, %+v", err, offers()[2])
	}

	// The list keeps the newest.
	for i := range agentproto.MaxBotOffers + 2 {
		if err := offer(env.svc, chatID, `{"kind":"work","title":"Offer `+string(rune('A'+i%26))+strings.Repeat("x", i/26)+`"}`); err != nil {
			t.Fatalf("offer %d: %v", i, err)
		}
	}
	if n := len(offers()); n != agentproto.MaxBotOffers {
		t.Fatalf("offers kept = %d", n)
	}
}
