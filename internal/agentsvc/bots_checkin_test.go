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
	// The offer shows a moment before it marks the chat unread, and a mark
	// that lands after the chat was read below reads as a later message.
	botWait(t, "the offer's unread mark", func() bool { return strings.HasPrefix(env.chat(t).LastUnreadKey, "bot:") })
	env.tick()
	if _, _, err := env.svc.SetSessionUnread(env.bot.ChatSessionID, false); err != nil {
		t.Fatalf("SetSessionUnread: %v", err)
	}
	return env
}

// checkInSession is where the primary bot wakes, once it has.
func (e *botEnv) checkInSession(t *testing.T) agentproto.Session {
	t.Helper()
	var out []agentproto.Session
	for _, sess := range e.svc.store.Snapshot().Sessions {
		if sess.IsBotCheckIn() {
			out = append(out, sess)
		}
	}
	if len(out) != 1 {
		t.Fatalf("check-in sessions = %d, want 1", len(out))
	}
	return out[0]
}

// checkedIn moves the clock, waits for the wake-up it brings to be over, and
// returns what woke the bot.
func (e *botEnv) checkedIn(t *testing.T, d time.Duration) agentproto.SystemEventEnvelope {
	t.Helper()
	n, at := len(e.driver.allPrompts()), e.view(t, e.bot.ID).CheckedInAtMs
	e.later(d)
	botWait(t, "a wake-up", func() bool { return e.view(t, e.bot.ID).CheckedInAtMs > at && len(e.driver.allPrompts()) > n })
	waitForSessionIdle(t, e.svc, e.checkInSession(t).ID)
	time.Sleep(60 * time.Millisecond) // the turn settles
	ev, ok := agentproto.ParseSystemEventPrompt(e.driver.allPrompts()[n])
	if !ok || ev.Kind != agentproto.TurnItemSourceBotCheckIn {
		t.Fatalf("woke with %q", e.driver.allPrompts()[n])
	}
	return ev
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
			if len(env.events(agentproto.BotEventReport)) != 0 || v.LatestText == "" {
				t.Fatalf("the hello is a plain message: %+v", v)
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

// everyTime lets the bot wake at every look, whether or not anything happened.
func (e *botEnv) everyTime(t *testing.T) {
	t.Helper()
	c := agentproto.BotCheckIn{IdleMinutes: agentproto.MinBotCheckInMinutes}
	if _, err := e.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: e.bot.ID, CheckIn: &c}); err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
}

// With nothing new the bot sleeps on at no cost, but not for longer than the
// user allows, and System One judges what happened before it wakes.
func TestCheckInSleepsWhileNothingHappens(t *testing.T) {
	sys := &fakeSystemOne{scores: map[string]float64{"wake": 0.1}}
	env := newPrimaryEnv(t, sys, "en")
	env.checkedIn(t, 30*time.Minute) // its first wake-up
	env.later(30 * time.Minute)
	env.noPrompts(t, 2, "nothing happened")
	if n := len(sys.asked()); n != 0 {
		t.Fatalf("System One was asked %d times with nothing new", n)
	}

	env.setWork(t, finishedTurn("turn-1", "Rewrote the release script."))
	env.later(30 * time.Minute)
	botWait(t, "System One", func() bool { return len(sys.asked()) == 1 })
	env.noPrompts(t, 2, "what System One says can wait")
	mustContain(t, "what System One was asked", sys.asked()[0], `"event":"session_finished"`, "Rewrote the release script.")
	env.later(30 * time.Minute)
	env.noPrompts(t, 2, "the same news again")

	// Two hours after the last wake-up it wakes without asking.
	ev := env.checkedIn(t, 30*time.Minute)
	mustContain(t, "the wake-up", ev.Body, "finished: Rewrote the release script.")
	if n := len(sys.asked()); n != 1 {
		t.Fatalf("System One was asked %d times, want 1", n)
	}

	sys.mu.Lock()
	sys.scores["wake"] = 0.9
	sys.mu.Unlock()
	env.later(time.Minute)
	env.setWork(t, failedTurn("turn-2", "exit status 1"))
	env.tick()
	ev = env.checkedIn(t, botCheckInNudgeGap)
	mustContain(t, "the early wake-up", ev.Body, "failed: exit status 1")

	_, err := env.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, CheckIn: &agentproto.BotCheckIn{IdleMinutes: 1}})
	wantInvalid(t, err, "check_in.idle_minutes")
}

// Without System One whatever is new wakes the bot at its next look.
func TestCheckInWithoutSystemOneWakesForNews(t *testing.T) {
	env := newPrimaryEnv(t, nil, "en")
	env.checkedIn(t, 30*time.Minute)
	env.later(30 * time.Minute)
	env.noPrompts(t, 2, "nothing happened")
	env.setWork(t, finishedTurn("turn-1", "Done."))
	env.checkedIn(t, 30*time.Minute)
}

// Every half hour the primary bot wakes beside its chat, starting fresh, and
// the chat hears only what it has to say.
func TestCheckInWakesFreshBesideTheChat(t *testing.T) {
	env := newPrimaryEnv(t, nil, "en")
	env.everyTime(t)
	env.later(29 * time.Minute)
	env.noPrompts(t, 1, "before the half hour")

	env.driver.push(botTurnStep{reply: "Nothing to do.", report: &agentproto.BotReport{Status: agentproto.BotReportQuiet}})
	ev := env.checkedIn(t, time.Minute)
	mustContain(t, "the wake-up", ev.Body, "Go through your HEARTBEAT.md")
	beat := env.checkInSession(t)
	if beat.ID == env.bot.ChatSessionID || beat.BotID != env.bot.ID || beat.RuntimeMode != agentproto.RuntimeModeFullAccess {
		t.Fatalf("check-in session = %+v", beat)
	}
	block, ok := env.svc.botTurnBlock(beat)
	if !ok {
		t.Fatal("the bot is not itself where it wakes")
	}
	mustContain(t, "the block of a wake-up", block, "# HEARTBEAT.md\n", "- Look for sessions on all their computers that are stuck, failing, or waiting on them.", "This is where you work on your own")
	chatBlock, _ := env.svc.botTurnBlock(env.chat(t))
	mustContain(t, "the chat's block", chatBlock, "Stay with the user", "HEARTBEAT.md is your checklist")
	if strings.Contains(chatBlock, "# HEARTBEAT.md\n") {
		t.Fatalf("the checklist is for waking up:\n%s", chatBlock)
	}
	if strings.Contains(block, "Stay with the user") {
		t.Fatalf("a wake-up keeps nobody waiting:\n%s", block)
	}
	if len(env.events(agentproto.BotEventReport)) != 0 || env.chat(t).HasUnread {
		t.Fatal("a quiet wake-up reached the chat")
	}

	said := &agentproto.BotReport{Status: agentproto.BotReportNeedsYou}
	env.driver.push(botTurnStep{reply: "The release script failed.", report: said})
	env.checkedIn(t, 30*time.Minute)
	botWait(t, "the message in the chat", func() bool { return len(env.events(agentproto.BotEventReport)) == 1 })
	if r := env.events(agentproto.BotEventReport)[0].Bot; r.Text != "The release script failed." || !env.chat(t).HasUnread {
		t.Fatalf("report = %+v", r)
	}
	if again := env.checkInSession(t); again.ID != beat.ID {
		t.Fatalf("a second session %s beside %s", again.ID, beat.ID)
	}
	env.driver.mu.Lock()
	var opened []string
	for _, cfg := range env.driver.opened {
		if cfg.SessionID == beat.ID {
			opened = append(opened, cfg.ResumeNativeThreadID)
		}
	}
	env.driver.mu.Unlock()
	if len(opened) != 2 || opened[0] != "" || opened[1] != "" {
		t.Fatalf("each wake-up starts fresh, resumed %q", opened)
	}
	chatBlock, _ = env.svc.botTurnBlock(env.chat(t))
	mustContain(t, "what the chat knows it said", chatBlock, "What you wrote in your chat on your own lately", "The release script failed.")

	env.driver.push(botTurnStep{reply: "The release script failed.", report: said})
	env.checkedIn(t, 30*time.Minute)
	if n := len(env.events(agentproto.BotEventReport)); n != 1 {
		t.Fatalf("the same words again: %d messages", n)
	}

	if err := env.svc.DeleteBot(context.Background(), env.bot.ID); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	if _, _, ok := env.svc.store.FindSession(beat.ID); ok {
		t.Fatal("the session a deleted bot woke in stayed")
	}
}

func TestCheckInWakesEarlyForTrouble(t *testing.T) {
	env := newPrimaryEnv(t, nil, "en")
	env.everyTime(t)
	env.setWork(t, finishedTurn("turn-1", "Rewrote the release script."))
	env.later(10 * time.Minute)
	env.noPrompts(t, 1, "a finished session waits for the half hour")
	env.setWork(t, failedTurn("turn-2", "exit status 1"))
	env.tick()
	env.noPrompts(t, 1, "a failure just now")
	ev := env.checkedIn(t, botCheckInNudgeDelay)
	mustContain(t, "the wake-up", ev.Body, "failed: exit status 1", "finished: Rewrote the release script.")
	if strings.Index(ev.Body, "exit status 1") > strings.Index(ev.Body, "Rewrote") {
		t.Fatalf("what is urgent comes first:\n%s", ev.Body)
	}
	if ev := env.checkedIn(t, 30*time.Minute); strings.Contains(ev.Body, "exit status 1") {
		t.Fatalf("the same events again:\n%s", ev.Body)
	}

	if _, err := env.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, CheckIn: &agentproto.BotCheckIn{Off: true}}); err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	env.setWork(t, failedTurn("turn-3", "exit status 2"))
	env.tick()
	env.later(5 * time.Hour)
	env.noPrompts(t, 3, "check-ins turned off")
}

// Nothing to go through costs nothing, and nights stay quiet.
func TestCheckInSkipsAnEmptyChecklistAndTheNight(t *testing.T) {
	env := newPrimaryEnv(t, nil, "en")
	writeBotFile(t, env.svc, env.bot.ID, agentproto.BotFileHeartbeat, "# HEARTBEAT.md\n\n<!-- nothing\nyet -->\n\n## Later\n\n- \n- [ ]\n")
	env.later(2 * time.Hour) // 11:00
	env.noPrompts(t, 1, "an empty checklist, which the bot does not get again")

	writeBotFile(t, env.svc, env.bot.ID, agentproto.BotFileHeartbeat, "# HEARTBEAT.md\n\n- Watch the release.\n")
	env.later(11 * time.Hour) // 22:00
	env.noPrompts(t, 1, "at night")
	env.later(9*time.Hour + 59*time.Minute)
	env.noPrompts(t, 1, "still night")
	env.checkedIn(t, time.Minute) // 08:00
}

// Every bot wakes on its own list, and only while it has one. A bot that
// hears nothing about sessions wakes once the longest sleep is over.
func TestEveryBotWakesOnItsOwnList(t *testing.T) {
	env := newBotEnv(t, nil)
	woke := func() int64 { return env.view(t, env.bot.ID).CheckedInAtMs }
	env.later(3 * time.Hour) // 12:00
	env.noPrompts(t, 0, "a new bot has nothing to check")

	writeBotFile(t, env.svc, env.bot.ID, agentproto.BotFileHeartbeat, "# HEARTBEAT.md\n\n- Look at the release page.\n")
	env.driver.push(botTurnStep{reply: "The release page is up.", report: &agentproto.BotReport{Status: agentproto.BotReportMessage}})
	env.later(30 * time.Minute)
	botWait(t, "its first wake-up", func() bool { return woke() > 0 && len(env.events(agentproto.BotEventReport)) == 1 })
	env.waitPrompts(t, 1)
	mustContain(t, "what woke it", env.driver.lastPrompt(), "Go through your HEARTBEAT.md")
	first := woke()

	env.later(90 * time.Minute)
	env.noPrompts(t, 1, "before two hours are up")
	env.later(30 * time.Minute)
	botWait(t, "the next wake-up", func() bool { return woke() > first })

	// The primary bot's sessions are not this bot's news.
	env.setWork(t, failedTurn("turn-1", "exit status 1"))
	env.tick()
	env.later(botCheckInNudgeGap)
	env.noPrompts(t, 2, "another bot does not hear about sessions")
}

// What the bot starts where it wakes reports to its chat, in the bot's mode,
// whatever it asks for.
func TestCheckInWorkReportsToTheChat(t *testing.T) {
	env := newPrimaryEnv(t, nil, "en")
	var startErr error
	env.driver.push(botTurnStep{reply: "Started.", report: &agentproto.BotReport{Status: agentproto.BotReportQuiet}, during: func(id string) {
		_, startErr = env.svc.HandleSessionStartMCP(context.Background(), id, json.RawMessage(`{"title":"Check the build","prompt":"Check the build.","runtime_mode":"workspace-write"}`))
	}})
	env.driver.push(botTurnStep{reply: "The build is fine.", hold: make(chan struct{})})
	env.later(30 * time.Minute)
	var work agentproto.Session
	botWait(t, "the work", func() bool {
		for _, sess := range env.svc.store.Snapshot().Sessions {
			if sess.Title == "Check the build" {
				work = sess
				return true
			}
		}
		return false
	})
	if startErr != nil {
		t.Fatalf("session_start: %v", startErr)
	}
	chat := env.bot.ChatSessionID
	if work.BotID != env.bot.ID || work.Lineage.SpawnedBySessionID != chat || work.Lineage.WakeParentSessionID != chat || work.RuntimeMode != agentproto.RuntimeModeFullAccess {
		t.Fatalf("work = mode %q, lineage %+v", work.RuntimeMode, work.Lineage)
	}
	for _, args := range []string{`{"offer":true,"title":"x"}`, `{"proposal":true,"prompt":"x"}`, `{"proposal_id":"p1"}`} {
		if _, err := env.svc.HandleSessionStartMCP(context.Background(), chat, json.RawMessage(args)); !errors.Is(err, ErrCapabilityDenied) {
			t.Fatalf("%s = %v, want bots to offer with bot_offer", args, err)
		}
	}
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
