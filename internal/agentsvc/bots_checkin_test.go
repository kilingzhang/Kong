//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/locales"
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

// checkedIn moves the clock and returns the check-in that brings.
func (e *botEnv) checkedIn(t *testing.T, d time.Duration) agentproto.SystemEventEnvelope {
	t.Helper()
	n := len(e.driver.allPrompts())
	e.later(d)
	p := e.waitPrompts(t, n+1)[n]
	ev, ok := agentproto.ParseSystemEventPrompt(p)
	if !ok || ev.Kind != agentproto.TurnItemSourceBotCheckIn {
		t.Fatalf("woke with %q", p)
	}
	return ev
}

// writes sends the bot a message the way the app does, and waits for the answer.
func (e *botEnv) writes(t *testing.T, text string) {
	t.Helper()
	n := len(e.driver.allPrompts())
	if _, err := e.svc.StartTurnWithClientMessageID(context.Background(), e.bot.ChatSessionID, text, agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	e.waitPrompts(t, n+1)
}

// asksUser has the user's session wait for their yes to a command, until
// answer is called.
func (e *botEnv) asksUser(command string) (answer func()) {
	r := &e.svc.reqs
	r.reqMu.Lock()
	defer r.reqMu.Unlock()
	r.pendingReqs["req-1"] = &pendingRequestEntry{cancelCh: make(chan struct{}), req: agentproto.PendingRequest{
		ID: "req-1", Kind: agentproto.PendingRequestCommandExecution, SessionID: e.work.ID, Command: command,
	}}
	return func() {
		r.reqMu.Lock()
		delete(r.pendingReqs, "req-1")
		r.reqMu.Unlock()
	}
}

var quietTurn = botTurnStep{say: &agentproto.BotSay{Decision: agentproto.BotSayNothing}}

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

// A whole day minute by minute: a check-in at each of its times, none by night,
// and one after the computer slept through a time.
func TestCheckInsOfADay(t *testing.T) {
	env := newPrimaryEnv(t, nil, "en")
	var at []string
	step := func(d time.Duration) {
		env.driver.push(quietTurn)
		n := len(env.driver.allPrompts())
		env.later(d)
		time.Sleep(time.Millisecond)
		m := env.svc.bots
		m.mu.Lock()
		starting := m.checkInStateLocked(env.bot.ID).busy
		m.mu.Unlock()
		if starting || env.svc.hasActiveOrStartingTurn(env.bot.ChatSessionID) || len(env.driver.allPrompts()) > n {
			env.waitPrompts(t, n+1)
			botWait(t, "the check-in to settle", func() bool {
				m.mu.Lock()
				defer m.mu.Unlock()
				return !m.checkInStateLocked(env.bot.ID).busy
			})
			at = append(at, env.clock.Now().Format("15:04"))
			return
		}
		env.driver.mu.Lock()
		env.driver.steps = nil
		env.driver.mu.Unlock()
	}
	for range 24 * 60 {
		step(time.Minute)
	}
	if want := []string{"09:30", "13:30", "17:30", "21:30"}; !slices.Equal(at, want) {
		t.Fatalf("checked in at %v, want %v", at, want)
	}
	// Asleep from 9:00 to 14:40: one check-in, for the last time that passed.
	at = nil
	step(5*time.Hour + 40*time.Minute)
	for range 30 {
		step(time.Minute)
	}
	if want := []string{"14:40"}; !slices.Equal(at, want) {
		t.Fatalf("after sleep it checked in at %v, want %v", at, want)
	}
	// Asleep until long after the last time: that one is over.
	at = nil
	step(10 * time.Hour) // 01:10
	if len(at) != 0 {
		t.Fatalf("a check-in in the night at %v", at)
	}
	v := env.view(t, env.bot.ID)
	if len(env.events(agentproto.BotEventReport)) != 5 || v.UnreadCount != 0 {
		t.Fatalf("quiet check-ins left %d reports and %d unread", len(env.events(agentproto.BotEventReport)), v.UnreadCount)
	}
}

// A check-in is a turn of the chat, and what it says is a message of the bot.
func TestCheckInSpeaksInTheChat(t *testing.T) {
	env := newPrimaryEnv(t, nil, "en")
	env.driver.push(botTurnStep{say: &agentproto.BotSay{Decision: agentproto.BotSayNow, Text: "Your train is at five, so leave by four."}})
	ev := env.checkedIn(t, 30*time.Minute)
	// Its list of what to look at comes with the check-in, and takes no room
	// in the conversations between them.
	mustContain(t, "the check-in", ev.Body, "The conversation above", "Your HEARTBEAT.md", "End it with say", "# HEARTBEAT.md\n", "- Look for sessions on all their computers")
	botWait(t, "the message", func() bool { return env.view(t, env.bot.ID).LatestText == "Your train is at five, so leave by four." })
	if block, _ := env.svc.botTurnBlock(env.chat(t)); strings.Contains(block, "# HEARTBEAT.md") {
		t.Fatalf("the chat's block carries HEARTBEAT.md:\n%s", block)
	}

	// It wrote at 9:30 and got no answer: another own message at 12:00 would
	// put the check-in at 13:30 too close, so that one is left out.
	env.clock.Advance(150 * time.Minute)
	env.svc.noteBotMessage(env.bot.Bot, botMessageNote{text: "And pack an umbrella.", own: true})
	n := len(env.driver.allPrompts())
	env.later(90 * time.Minute)
	env.later(time.Hour)
	env.noPrompts(t, n, "two messages without an answer")
	// Once they answered the next one comes, but not while they are talking.
	env.clock.Advance(2*time.Hour + 58*time.Minute) // 17:28
	env.writes(t, "thanks!")
	n = len(env.driver.allPrompts())
	env.later(3 * time.Minute)
	env.noPrompts(t, n, "in the middle of talking")
	env.checkedIn(t, 3*time.Minute)
}

// What a bot says in a turn nobody asked for is what it decides with say. A
// turn that ends with a text and without that is asked once to decide; the
// text itself is never sent, and stays on record.
func TestUnaskedMessagesAreOnRecord(t *testing.T) {
	sayings := func(t *testing.T, env *botEnv, state string) []agentproto.BotSayingView {
		t.Helper()
		out, err := env.svc.BotSayings(agentproto.BotSayingsInput{BotID: env.bot.ID, State: state})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	said := func(t *testing.T, env *botEnv) []agentproto.BotSayingView {
		t.Helper()
		return sayings(t, env, agentproto.BotSayingSaid)
	}
	asked := func(env *botEnv) int {
		env.driver.mu.Lock()
		defer env.driver.mu.Unlock()
		return env.driver.undecided
	}
	const leftover = "<html><body>Silence is my reply.</body></html>"
	t.Run("a check-in that decides nothing, twice", func(t *testing.T) {
		env := newPrimaryEnv(t, nil, "en")
		env.driver.decides = true
		env.driver.push(botTurnStep{reply: leftover})
		env.driver.push(botTurnStep{reply: "Still thinking."})
		env.later(30 * time.Minute)
		prompts := env.waitPrompts(t, 3)
		mustContain(t, "what it is asked", prompts[2], "This is Kong, not the user.", leftover, "Decide now with say")
		env.noPrompts(t, 3, "asked once")
		if n := asked(env); n != 1 {
			t.Fatalf("it was asked %d times", n)
		}
		if got := said(t, env); len(got) != 0 || len(env.reports()) != 0 {
			t.Fatalf("a text nobody decided on was sent: %+v, %q", got, env.reports())
		}
		if got := sayings(t, env, agentproto.BotSayingUnsaid); len(got) != 1 || got[0].Text != leftover || got[0].Reason != locales.In("en").BotsWhyEndedWith() {
			t.Fatalf("the record is %+v", got)
		}
	})
	t.Run("a check-in that decides when asked", func(t *testing.T) {
		env := newPrimaryEnv(t, nil, "en")
		env.driver.decides = true
		env.driver.push(botTurnStep{reply: "The train is at five, I should tell them."})
		env.driver.push(botTurnStep{reply: "done", say: &agentproto.BotSay{Decision: agentproto.BotSayNow, Text: "Leave by four.", Reason: "The train is at five."}})
		env.later(30 * time.Minute)
		env.posted(t, "Leave by four.")
		waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
		env.noPrompts(t, 3, "after it decided")
		if got := said(t, env); len(got) != 1 || got[0].Text != "Leave by four." || got[0].Reason != "The train is at five." {
			t.Fatalf("its decision is the one message, got %+v", got)
		}
		botWait(t, "the text to count as decided about", func() bool {
			return len(sayings(t, env, agentproto.BotSayingUnsaid)) == 0 && len(sayings(t, env, agentproto.BotSayingBack)) == 1
		})
	})
	t.Run("a pat, which the user waits on", func(t *testing.T) {
		env := newPrimaryEnv(t, nil, "en")
		env.driver.push(botTurnStep{reply: "Hey you."})
		if err := env.svc.CheckBotIn(env.bot.ID); err != nil {
			t.Fatal(err)
		}
		botWait(t, "the answer", func() bool { return env.view(t, env.bot.ID).LatestText == "Hey you." })
		if n := asked(env); n != 0 {
			t.Fatal("the answer to a pat was held back")
		}
	})
	t.Run("a check-in that decided", func(t *testing.T) {
		env := newPrimaryEnv(t, nil, "en")
		env.driver.push(botTurnStep{reply: "done", say: &agentproto.BotSay{Decision: agentproto.BotSayNow, Text: "Leave by four.", Reason: "The train is at five."}})
		env.checkedIn(t, 30*time.Minute)
		botWait(t, "the record", func() bool { return len(said(t, env)) == 1 })
		waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
		if got := said(t, env); len(got) != 1 || got[0].Reason != "The train is at five." {
			t.Fatalf("its own decision is the one record, got %+v", got)
		}
	})
	t.Run("an answer to the user", func(t *testing.T) {
		env := newPrimaryEnv(t, nil, "en")
		env.driver.push(botTurnStep{reply: "At five."})
		env.say(t, "When is my train?")
		waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
		if got := said(t, env); len(got) != 0 {
			t.Fatalf("an answer is on record as unasked: %+v", got)
		}
	})
	t.Run("news", func(t *testing.T) {
		env, _ := newNewsEnv(t)
		env.driver.push(botTurnStep{reply: "The build of your deploy failed."})
		env.setWork(t, failedTurn("turn-1", "exit status 1"))
		env.tick()
		env.later(botNewsDelay)
		botWait(t, "it to be asked", func() bool { return asked(env) == 1 })
		waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
		if got := said(t, env); len(got) != 0 {
			t.Fatalf("news nobody decided on was told: %+v", got)
		}
	})
}

func TestCheckInWaitsForTheChat(t *testing.T) {
	env := newPrimaryEnv(t, nil, "en")
	hold := make(chan struct{})
	env.driver.push(botTurnStep{reply: "Painted.", hold: hold})
	if _, _, err := env.svc.StartTurnWithOptions(context.Background(), env.bot.ChatSessionID, "Paint the shed", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	env.later(35 * time.Minute)
	env.noPrompts(t, 2, "while it is at work")
	close(hold)
	waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
	env.later(10 * time.Minute)
	mustContain(t, "the check-in after the work", env.waitPrompts(t, 3)[2], "Check in on the user")
}

// A check-in that cannot start is tried again, and gives up with its time.
func TestCheckInTriesAgain(t *testing.T) {
	env := newPrimaryEnv(t, nil, "en")
	env.driver.push(botTurnStep{startErr: errors.New("engine unavailable")})
	env.later(30 * time.Minute)
	m := env.svc.bots
	botWait(t, "the failed start", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return !m.checkInStateLocked(env.bot.ID).retry.IsZero()
	})
	n := len(env.driver.allPrompts())
	env.later(time.Minute)
	env.noPrompts(t, n, "right after a failed start")
	env.checkedIn(t, botCheckInRetry)
}

// Which bots check in, and when, is the user's to say.
func TestCheckInTimes(t *testing.T) {
	env := newBotEnv(t, nil)
	env.later(40 * time.Minute)
	env.noPrompts(t, 0, "a bot nobody ever wrote to, with nothing on its list")

	writeBotFile(t, env.svc, env.bot.ID, agentproto.BotFileHeartbeat, "# HEARTBEAT.md\n\n- Look at the release page.\n")
	set := func(c agentproto.BotCheckIn) {
		t.Helper()
		if _, err := env.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, CheckIn: &c}); err != nil {
			t.Fatalf("UpsertBot: %v", err)
		}
	}
	set(agentproto.BotCheckIn{Times: []string{"18:00", "7:05", "11:00", "11:00"}})
	if got := env.view(t, env.bot.ID).CheckIn.Times; !slices.Equal(got, []string{"07:05", "11:00", "18:00"}) {
		t.Fatalf("times = %v", got)
	}
	env.driver.push(quietTurn)
	env.checkedIn(t, 80*time.Minute) // 11:00
	set(agentproto.BotCheckIn{Off: true})
	n := len(env.driver.allPrompts())
	env.later(7 * time.Hour)
	env.noPrompts(t, n, "check-ins turned off")
}

// Tapping the bot's face has it look now, and always gets an answer.
func TestCheckInNow(t *testing.T) {
	env := newPrimaryEnv(t, nil, "en")
	if err := env.svc.CheckBotIn("nobody"); !errors.Is(err, agentproto.ErrBotNotFound) {
		t.Fatalf("CheckBotIn(nobody) = %v", err)
	}
	for range 3 {
		if err := env.svc.CheckBotIn(env.bot.ID); err != nil {
			t.Fatalf("CheckBotIn: %v", err)
		}
	}
	prompts := env.waitPrompts(t, 2)
	mustContain(t, "what it is told", prompts[1], "pat on the head", "always answer")
	env.noPrompts(t, 2, "tapping again and again")
}

// A pat leaves its line on every device and has the bot look, or only the line
// when it does not check in.
func TestPatBot(t *testing.T) {
	env := newPrimaryEnv(t, nil, "en")
	if err := env.svc.PatBot(agentproto.BotPatInput{ID: "nobody"}); !errors.Is(err, agentproto.ErrBotNotFound) {
		t.Fatalf("PatBot(nobody) = %v", err)
	}
	at := env.svc.currentTime().UnixMilli()
	for range 2 {
		if err := env.svc.PatBot(agentproto.BotPatInput{ID: env.bot.ID, AtMs: at}); err != nil {
			t.Fatal(err)
		}
	}
	if pats := env.svc.ListBots().Bots[0].Pats; !slices.Equal(pats, []int64{at}) {
		t.Errorf("the pats are %v", pats)
	}
	mustContain(t, "what it is told", env.waitPrompts(t, 2)[1], "pat on the head")

	if _, err := env.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, CheckIn: &agentproto.BotCheckIn{Off: true}}); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.PatBot(agentproto.BotPatInput{ID: env.bot.ID, AtMs: at - 60_000}); err != nil {
		t.Fatal(err)
	}
	if pats := env.svc.ListBots().Bots[0].Pats; len(pats) != 2 {
		t.Errorf("the pats are %v", pats)
	}
	env.noPrompts(t, 2, "a pat with check-ins off")
}

// newNewsEnv is a primary bot whose engine would answer a single question
// with "IGNORE", so a test sees when one is asked.
func newNewsEnv(t *testing.T) (*botEnv, *talkingDriver) {
	t.Helper()
	env := newPrimaryEnv(t, nil, "en")
	alone := false // its mood and its diary ask questions too
	if _, err := env.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, Companion: &alone}); err != nil {
		t.Fatal(err)
	}
	d := &talkingDriver{botScriptDriver: env.driver, side: "IGNORE", promise: "NO", asked: make(chan string, 200)}
	env.svc.RegisterDriver(d)
	return env, d
}

func (e *botEnv) news() (inbox, later int) {
	m := e.svc.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.checkInStateLocked(e.bot.ID)
	if st.looking {
		return -1, -1
	}
	return len(st.Inbox), len(st.Events)
}

// userDid records an act of the user about the work session.
func (e *botEnv) userDid(t *testing.T, kind string) {
	t.Helper()
	err := e.svc.NoteUserTraces(agentproto.UserTraceInput{Traces: []agentproto.UserTrace{{
		Kind: kind, Subject: agentproto.Subject(agentproto.SubjectSession, e.work.ID), Device: "MacBook", Detail: "Fix release script",
	}}})
	if err != nil {
		t.Fatal(err)
	}
}

// Kong decides without a model when news is worth a turn: what failed or
// waits, and what the user has not got to themselves. The bot then reads all
// of it with what the user did, and judges itself.
func TestNewsWakesWithoutAModel(t *testing.T) {
	for _, c := range []struct {
		name  string
		work  func(*agentproto.Session)
		saw   bool
		wakes bool
	}{
		{"failed and unseen", failedTurn("turn-1", "exit status 1"), false, true},
		{"failed, and they opened it", failedTurn("turn-1", "exit status 1"), true, false},
		{"finished", finishedTurn("turn-1", "exit status 1 is fixed."), false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			env, d := newNewsEnv(t)
			env.setWork(t, c.work)
			env.tick()
			env.noPrompts(t, 1, "a burst may still go on")
			if c.saw {
				env.clock.Advance(time.Second)
				env.userDid(t, agentproto.UserTraceOpened)
			}
			env.later(botNewsDelay)
			if c.wakes {
				ev, _ := agentproto.ParseSystemEventPrompt(env.waitPrompts(t, 2)[1])
				mustContain(t, "the news", ev.Body, "exit status 1", "yours to judge")
			}
			botWait(t, "the news to be looked at", func() bool { inbox, _ := env.news(); return inbox == 0 })
			if !c.wakes {
				env.noPrompts(t, 1, "news that can wait")
				ev := env.checkedIn(t, 30*time.Minute)
				mustContain(t, "the check-in", ev.Body, "This happened in their sessions", "exit status 1")
				if c.saw {
					// The bot sees what they did; Kong decided nothing for it.
					mustContain(t, "the check-in", ev.Body, "looked at")
				}
			}
			if _, later := env.news(); later != 0 {
				t.Fatalf("%d pieces of news left over", later)
			}
			if len(d.asked) != 0 {
				t.Fatalf("a model was asked about the news: %s", <-d.asked)
			}
		})
	}
}

// Nothing is lost, and nothing old is told.
func TestNewsIsNeitherLostNorOld(t *testing.T) {
	env, _ := newNewsEnv(t)
	env.setWork(t, finishedTurn("turn-1", "Wrote the script."))
	env.tick()
	env.later(botNewsDelay)
	botWait(t, "the first look", func() bool { inbox, later := env.news(); return inbox == 0 && later == 1 })
	env.noPrompts(t, 1, "finished work")

	// A question they answered themselves is no news.
	env.setWork(t, func(st *agentproto.Session) { st.Status, st.LastError = "", "" })
	answer := env.asksUser("rm -r build")
	env.tick()
	answer()
	env.tick()
	env.later(botNewsDelay)
	botWait(t, "it to be dropped", func() bool { inbox, later := env.news(); return inbox == 0 && later == 0 })
	env.noPrompts(t, 1, "what they answered themselves")
}

func TestNewsWaitsForTheMorning(t *testing.T) {
	env, _ := newNewsEnv(t)
	env.driver.push(quietTurn)
	env.checkedIn(t, 30*time.Minute)
	env.driver.push(quietTurn)
	env.checkedIn(t, 12*time.Hour) // 21:30
	env.later(90 * time.Minute)    // 23:00
	n := len(env.driver.allPrompts())
	env.setWork(t, failedTurn("turn-1", "exit status 1"))
	env.tick()
	env.later(botNewsDelay)
	env.noPrompts(t, n, "at night")
	ev := env.checkedIn(t, 10*time.Hour+28*time.Minute+30*time.Second) // 09:30
	mustContain(t, "the first check-in", ev.Body, "exit status 1")

	// While they are up and talking it does not wait.
	env.clock.Advance(14 * time.Hour) // 23:30
	env.tick()
	waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
	env.writes(t, "still up")
	waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
	env.setWork(t, failedTurn("turn-2", "exit status 2"))
	env.tick()
	env.later(botNewsDelay)
	botWait(t, "the news turn", func() bool {
		return slices.ContainsFunc(env.driver.allPrompts(), func(p string) bool { return strings.Contains(p, "exit status 2") })
	})
}

// Sessions an older Kong woke bots in are gone after an update.
func TestOldCheckInSessionsAreRemoved(t *testing.T) {
	env := newBotEnv(t, nil)
	sess, _, err := env.svc.CreateSessionWithContext(context.Background(), agentproto.CreateSessionOptions{
		ProjectID: env.chat(t).ProjectID, Title: "Watcher", BotID: env.bot.ID, Lineage: &agentproto.SessionLineage{Kind: oldCheckInKind},
	})
	if err != nil {
		t.Fatal(err)
	}
	env.svc.dropOldCheckIns()
	if _, _, ok := env.svc.store.FindSession(sess.ID); ok {
		t.Fatal("it is still there")
	}
	env.chat(t)
	if _, _, ok := env.svc.store.FindSession(env.work.ID); !ok {
		t.Fatal("a session of the user's went with it")
	}
}

func TestToday(t *testing.T) {
	env, _ := newNewsEnv(t)
	today := func(days int) agentproto.BotTodayResult {
		t.Helper()
		got, err := env.svc.BotToday(agentproto.BotTodayInput{ID: env.bot.ID, Days: days})
		if err != nil {
			t.Fatalf("BotToday: %v", err)
		}
		return got
	}
	r := env.addRoutine(t, "Morning brief", schedule(agentproto.BotTrigger{TimeOfDay: "09:10"}))
	env.driver.push(botTurnStep{say: &agentproto.BotSay{Decision: agentproto.BotSayNow, Text: "## Morning brief\n\nHere is what matters:\n- **Two** reviews wait for you.\n- CI is green."}})
	env.later(10 * time.Minute)
	env.waitRuns(t, r.ID, 1)
	env.driver.push(quietTurn)
	env.checkedIn(t, 20*time.Minute)
	env.asksUser("rm -r build")
	botWait(t, "both to be recorded", func() bool { d := today(1); return len(d.Done) == 1 && len(d.Quiet) == 1 })
	d := today(0)
	if row := d.Done[0]; row.Kind != agentproto.BotTodayRoutine || row.Title != "Morning brief" || row.Text != "Two reviews wait for you." || row.RoutineID != r.ID || row.TurnID == "" {
		t.Fatalf("the routine's row = %+v", row)
	}
	if d.Quiet[0].Kind != agentproto.BotTodayCheckIn {
		t.Fatalf("quiet = %+v", d.Quiet)
	}
	if len(d.Waiting) != 1 || d.Waiting[0].SessionID != env.work.ID || d.Waiting[0].Text != "rm -r build" {
		t.Fatalf("waiting = %+v", d.Waiting)
	}

	// What needs them stops waiting once they write.
	env.driver.push(botTurnStep{say: &agentproto.BotSay{Decision: agentproto.BotSayNow, Text: "Pay the invoice today.", NeedsYou: true}})
	env.checkedIn(t, 4*time.Hour)
	botWait(t, "the message", func() bool { return len(today(1).Waiting) == 2 })
	env.clock.Advance(time.Minute)
	env.writes(t, "paid")
	if d := today(1); len(d.Waiting) != 1 || len(d.Done) != 2 {
		t.Fatalf("after the answer: %+v", d)
	}

	env.clock.Advance(24 * time.Hour)
	if d := today(1); len(d.Done)+len(d.Quiet) != 0 {
		t.Fatalf("the next day: %+v", d)
	}
	if d := today(2); len(d.Done) != 2 || len(d.Quiet) != 1 {
		t.Fatalf("two days: %+v", d)
	}
	if _, err := env.svc.BotToday(agentproto.BotTodayInput{ID: "nobody"}); !errors.Is(err, agentproto.ErrBotNotFound) {
		t.Fatalf("BotToday(nobody) = %v", err)
	}
}

func offer(svc *Service, chatID, args string) error {
	_, err := svc.HandleBotOffer(context.Background(), chatID, json.RawMessage(args))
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

// A check-in is given the beginning of a long HEARTBEAT.md, and says so: the
// bot would otherwise take the part for the whole.
func TestCheckInSaysThatTheListIsCut(t *testing.T) {
	env := newPrimaryEnv(t, nil, "en")
	list := "# HEARTBEAT.md\n" + strings.Repeat("- Look at one more thing.\n", 400)
	if err := env.svc.bots.files.write(env.bot.ID, agentproto.BotFileHeartbeat, list); err != nil {
		t.Fatal(err)
	}
	env.driver.push(quietTurn)
	mustContain(t, "the check-in", env.checkedIn(t, 30*time.Minute).Body, "Cut here", "first 3000 of its "+strconv.Itoa(len([]rune(strings.TrimSpace(list)))), "have a helper shorten it")
}
