//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// asksBot has the user ask their bot for something. The turn runs until the
// returned channel is closed, and ends as step says.
func asksBot(t *testing.T, env *botEnv, step botTurnStep) (turnID string, hold chan struct{}) {
	t.Helper()
	chat := env.bot.ChatSessionID
	hold = make(chan struct{})
	step.hold = hold
	env.driver.push(step)
	if _, _, err := env.svc.StartTurnWithOptions(context.Background(), chat, "Paint the shed", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	botWait(t, "the turn", func() bool { return env.svc.activeTurn(chat) != "" && env.svc.TurnOrigin(chat) == TurnOriginUser })
	return env.svc.activeTurn(chat), hold
}

func (e *botEnv) wakes(t *testing.T, title, body string) {
	t.Helper()
	if err := e.svc.wakeBot(e.bot.Bot, title, body); err != nil {
		t.Fatal(err)
	}
}

// An answer that came while the bot was at work waited for good when that turn
// failed or was stopped, and everything after it waited too
// (docs/incidents/2026-12-31-a-bot-was-stopped-and-its-news-stayed-behind.md).
func TestWhatWaitsForABotGoesOnHoweverItsTurnEnded(t *testing.T) {
	for _, end := range []botTurnStep{
		{status: "failed", errText: "provider exploded"},
		{status: "failed", errText: "429 Too Many Requests: hit your 5-hour limit"},
		{status: "interrupted"},
		{reply: "Done."},
	} {
		t.Run(firstNonEmptyString(end.errText, end.status, "completed"), func(t *testing.T) {
			env := newBotEnv(t, nil)
			env.noCheckIns(t)
			end.hold = make(chan struct{})
			env.driver.push(end)
			if err := env.svc.wakeBot(env.bot.Bot, wakeFollowUp, "Look at the build."); err != nil {
				t.Fatal(err)
			}
			botWait(t, "the turn", func() bool { return env.svc.activeTurn(env.bot.ChatSessionID) != "" })
			for _, body := range []string{"The tests are green.", "The site is up."} {
				if err := env.svc.wakeBot(env.bot.Bot, wakeOwnWorkEnded, body); err != nil {
					t.Fatal(err)
				}
			}
			if n := len(env.svc.PendingSystemEvents(env.bot.ChatSessionID)); n != 2 {
				t.Fatalf("%d notices wait, want 2", n)
			}
			close(end.hold)
			prompts := env.waitPrompts(t, 2)
			mustContain(t, "the turn after it", prompts[1], "The tests are green.", "The site is up.")
			if n := len(env.svc.PendingSystemEvents(env.bot.ChatSessionID)); n != 0 {
				t.Fatalf("%d notices still wait", n)
			}
			env.noPrompts(t, 2, "each notice is told once")
		})
	}
}

// A notice whose turn could not start is tried again with the next one.
func TestABotsNoticeThatCouldNotStartGoesWithTheNext(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	hold := make(chan struct{})
	env.driver.push(botTurnStep{hold: hold})
	env.driver.push(botTurnStep{startErr: errors.New("engine unavailable")})
	chat := env.bot.ChatSessionID
	if err := env.svc.wakeBot(env.bot.Bot, wakeFollowUp, "Look at the build."); err != nil {
		t.Fatal(err)
	}
	botWait(t, "the turn", func() bool { return env.svc.activeTurn(chat) != "" })
	if err := env.svc.wakeBot(env.bot.Bot, wakeOwnWorkEnded, "The tests are green."); err != nil {
		t.Fatal(err)
	}
	close(hold)
	botWait(t, "the failed start", func() bool {
		return len(env.driver.allPrompts()) == 2 && env.chat(t).Status == "error" && len(env.svc.PendingSystemEvents(chat)) == 1
	})
	if err := env.svc.wakeBot(env.bot.Bot, wakeOwnWorkEnded, "The site is up."); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "the next turn", env.waitPrompts(t, 3)[2], "The tests are green.", "The site is up.")
	if n := len(env.svc.PendingSystemEvents(chat)); n != 0 {
		t.Fatalf("%d notices still wait", n)
	}
}

// What the user queued in a chat of theirs stays after a turn that failed.
// A bot's chat goes on.
func TestWhenAQueueGoesOn(t *testing.T) {
	env := newBotEnv(t, nil)
	wait := func(id string) {
		env.svc.queue.queueMu.Lock()
		defer env.svc.queue.queueMu.Unlock()
		if env.svc.queue.queuedBySession == nil {
			env.svc.queue.queuedBySession = map[string][]agentproto.QueuedTurn{}
		}
		env.svc.queue.queuedBySession[id] = []agentproto.QueuedTurn{{ID: "q", Prompt: "Next."}}
	}
	chat, work := env.chat(t), env.work
	if env.svc.queueGoesOn(chat, "completed") {
		t.Fatal("nothing waits")
	}
	wait(chat.ID)
	wait(work.ID)
	for _, c := range []struct {
		name   string
		sess   agentproto.Session
		status string
		want   bool
	}{
		{"a chat, completed", work, "completed", true},
		{"a chat, failed", work, "failed", false},
		{"a chat, stopped", work, "interrupted", false},
		{"a bot, failed", chat, "failed", true},
		{"a bot, stopped", chat, "interrupted", true},
	} {
		if got := env.svc.queueGoesOn(c.sess, c.status); got != c.want {
			t.Errorf("%s: goes on = %v, want %v", c.name, got, c.want)
		}
	}
}

// A bot's chat, its helpers and their subagents are warned about when silent,
// and never stopped. A chat of the user's still is.
func TestABotIsNeverStoppedForBeingSilent(t *testing.T) {
	env := newBotEnv(t, nil)
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	env.driver.push(botTurnStep{hold: hold})
	env.giveWork(t, env.bot.ChatSessionID, `{"action":"start","about":"Reading","task":"Read the release session."}`)
	var helper string
	botWait(t, "the helper", func() bool {
		if working, _ := env.helpers(env.bot.ID); len(working) == 1 && env.svc.activeTurn(working[0]) != "" {
			helper = working[0]
		}
		return helper != ""
	})
	for _, id := range []string{env.bot.ChatSessionID, env.work.ID} {
		if _, _, err := env.svc.store.UpdateSession(id, func(st *agentproto.Session) { st.Status = "running" }); err != nil {
			t.Fatal(err)
		}
	}
	start := env.clock.Now()
	for _, openTools := range []bool{false, true} {
		at := func(id string, after time.Duration) stallEvalOutcome {
			return env.svc.stallMonitor.evaluateSessionSnapshot(stallEvalSnapshot{sessionID: id, turnID: "t", lastActivityAt: start, hasOpenTools: openTools}, start.Add(after))
		}
		for name, id := range map[string]string{"the chat": env.bot.ChatSessionID, "a helper": helper} {
			for _, after := range []time.Duration{time.Hour, 48 * time.Hour} {
				if out := at(id, after); out.timedOut || out.nextStall == nil || out.nextStall.TimeoutAtMs != 0 {
					t.Errorf("%s, silent for %v (tools open: %v): %+v, want a warning without a stop", name, after, openTools, out)
				}
			}
		}
		if out := at(env.work.ID, 2*time.Hour); !out.timedOut {
			t.Errorf("the user's chat (tools open: %v) should still be stopped: %+v", openTools, out)
		}
	}
	child := agentproto.Session{ID: "child", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSubagent, ParentSessionID: helper}}
	if !env.svc.neverTimesOut(child) {
		t.Error("a helper's subagent would be stopped")
	}
	child.Lineage.ParentSessionID = env.work.ID
	if env.svc.neverTimesOut(child) {
		t.Error("a subagent of the user's chat goes by that chat")
	}
}

// The real monitor, with limits of a few milliseconds.
func TestASilentBotTurnRunsToItsEnd(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	const short = 20 * time.Millisecond
	configureFastStallMonitor(env.svc, 5*time.Millisecond, short, 2*short, short, 2*short, 2*short)
	hold := make(chan struct{})
	env.driver.push(botTurnStep{hold: hold, reply: "It took a while."})
	if err := env.svc.wakeBot(env.bot.Bot, wakeFollowUp, "Look at the build."); err != nil {
		t.Fatal(err)
	}
	botWait(t, "the turn", func() bool { return env.svc.activeTurn(env.bot.ChatSessionID) != "" })
	env.clock.Advance(time.Hour) // the monitor reads the test's clock
	waitForSessionIndex(t, env.svc, env.bot.ChatSessionID, 3*time.Second, func(s agentproto.Session) bool { return s.TurnStall != nil })
	env.clock.Advance(24 * time.Hour)
	time.Sleep(50 * time.Millisecond)
	if env.svc.activeTurn(env.bot.ChatSessionID) == "" {
		t.Fatal("the turn was stopped")
	}
	close(hold)
	waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
	if chat := env.chat(t); chat.Status != "idle" || strings.Contains(chat.LastError, "timed out") {
		t.Fatalf("the chat ended as %q: %q", chat.Status, chat.LastError)
	}
}

// A bot's conversation was renewed while a check-in was just beginning. The
// turn ran in an engine Kong had stopped listening to, so it never ended.
func TestAnEngineIsNotTakenFromATurnThatIsStarting(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	env.say(t, "Hello")
	chat := env.bot.ChatSessionID
	engine := env.svc.activeProviderSession(chat)
	if engine == nil {
		t.Fatal("the chat has no engine")
	}
	botWait(t, "the chat to rest", func() bool { return !env.svc.isTurnActive(chat) })

	// The turn has its slot and has not reached the engine yet.
	env.svc.markTurnSlotActive(chat)
	if env.svc.hasActiveOrStartingTurn(chat) {
		t.Fatal("the turn is further than this test is about")
	}
	if env.svc.renewBotConv(env.bot.Bot, "quiet") {
		t.Error("the conversation was renewed under a turn that is starting")
	}
	settled := time.Now().UnixMilli()
	lent, _, err := env.svc.store.UpdateSession(chat, func(st *agentproto.Session) {
		st.ProjectHost, st.SettledAt = "other-computer", &settled
	})
	if err != nil {
		t.Fatal(err)
	}
	env.svc.giveBackSettled([]agentproto.Session{lent})
	if env.svc.activeProviderSession(chat) != engine {
		t.Fatal("the engine was taken from a turn that is starting")
	}

	env.svc.releaseTurnSlot(chat)
	env.svc.giveBackSettled([]agentproto.Session{lent})
	if env.svc.activeProviderSession(chat) != nil {
		t.Fatal("a chat at rest keeps its engine")
	}
}

// The turn the engine died in no longer counts as running: what comes later
// begins at once, for a bot and in any other chat.
func TestNothingWaitsForATurnTheEngineDiedIn(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	_, hold := asksBot(t, env, botTurnStep{})
	t.Cleanup(func() { close(hold) })
	env.driver.push(botTurnStep{hold: hold})
	if _, _, err := env.svc.StartTurnWithOptions(context.Background(), env.work.ID, "Fix it", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	env.svc.OnCodexDaemonExited("codex app-server exited", "", false)
	env.wakes(t, wakeNews, "The site is up.")
	if _, err := env.svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{SessionID: env.work.ID, Prompt: "Go on"}); err != nil {
		t.Fatal(err)
	}
	botWait(t, "both turns", func() bool { return len(env.driver.allPrompts()) == 4 })
	mustContain(t, "the turns after it", strings.Join(env.driver.allPrompts()[2:], "\n"), "The site is up.", "Go on")
}
