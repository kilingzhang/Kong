//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

func (e *botEnv) waiting() int { return len(e.svc.PendingSystemEvents(e.bot.ChatSessionID)) }

// messageFrom has the user's own chat write to the bot.
func (e *botEnv) messageFrom(t *testing.T, text string, more map[string]any) map[string]any {
	t.Helper()
	args := map[string]any{"session_id": e.bot.ChatSessionID, "prompt": text}
	for k, v := range more {
		args[k] = v
	}
	raw, _ := json.Marshal(args)
	res, err := e.svc.HandleSessionSendMCP(context.Background(), e.work.ID, raw)
	if err != nil {
		t.Fatalf("session_send: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(res, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (d *botScriptDriver) steerCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.steers)
}

// What the user waits for goes into the turn under way and gets no other one.
func TestWhatTheUserWaitsForJoinsTheTurn(t *testing.T) {
	for _, title := range []string{wakeHelperAnswered, wakeRunNews} {
		t.Run(title, func(t *testing.T) {
			env := newBotEnv(t, nil)
			env.noCheckIns(t)
			turnID, hold := asksBot(t, env, botTurnStep{reply: "The shed is painted, and the build is green."})
			env.wakes(t, title, "The build is green.")
			heard := env.driver.steered()
			mustContain(t, "what the turn was told", heard, "The build is green.", botJoinNote)
			if strings.Contains(heard, botSteerNote) || env.waiting() != 0 {
				t.Fatalf("it came as a message of the user, or still waits (%d):\n%s", env.waiting(), heard)
			}
			if env.svc.TurnUserDirected(env.bot.ChatSessionID) != true || env.svc.sched.turnTrackBySess[env.bot.ChatSessionID].direction.userSteered {
				t.Fatal("a notice counted as the user speaking")
			}
			if texts, _ := shownMessages(env, turnID); strings.Contains(strings.Join(texts, "\n"), "The build is green.") {
				t.Fatalf("the notice shows in the chat: %q", texts)
			}
			close(hold)
			env.waitPrompts(t, 1)
			env.noPrompts(t, 1, "a notice that joined gets no turn")
		})
	}
}

func TestAnotherChatsMessageJoinsABotsTurn(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	_, hold := asksBot(t, env, botTurnStep{reply: "Painted."})
	if out := env.messageFrom(t, "Use the red paint.", nil); out["dispatched"] != true {
		t.Fatalf("session_send = %v", out)
	}
	mustContain(t, "what the turn was told", env.driver.steered(), "Use the red paint.", "session_message", botJoinNote)
	wake := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSessionWake, Status: agentproto.SubagentStatusCompleted, Title: "Release", Body: "The release is out."})
	if err := env.svc.deliverToBotChat(env.bot.ChatSessionID, wake); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "what the turn was told", env.driver.steered(), "The release is out.")
	close(hold)
	env.waitPrompts(t, 1)
	env.noPrompts(t, 1, "both joined")
}

// What the bot has to judge by itself waits for a turn of its own.
func TestWhatABotJudgesWaitsForItsOwnTurn(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	_, hold := asksBot(t, env, botTurnStep{reply: "Painted."})
	titles := append([]string{wakeFollowUp}, unaskedWakes...)
	for _, title := range titles {
		env.wakes(t, title, "Something about "+title)
	}
	if err := env.svc.deliverToBotChat(env.bot.ChatSessionID, agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind: agentproto.TurnItemSourceBotCheckIn, Status: agentproto.SubagentStatusCompleted, Title: "Check-in", Body: "Look around.",
	})); err != nil {
		t.Fatal(err)
	}
	if n := env.driver.steerCount(); n != 0 || env.waiting() != len(titles)+1 {
		t.Fatalf("%d joined and %d wait, want all %d to wait:\n%s", n, env.waiting(), len(titles)+1, env.driver.steered())
	}
	close(hold)
	botWait(t, "all of them to be told", func() bool { return env.waiting() == 0 })
}

// The turn takes a notice in with the model it runs on. What the user picked
// meanwhile stands, and begins with the next turn.
func TestANoticeLeavesTheUsersPickAlone(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	chat := env.bot.ChatSessionID
	_, hold := asksBot(t, env, botTurnStep{})
	picked := env.chat(t).EffectiveUserSelection()
	picked.Model, picked.Effort = "gpt-picked-meanwhile", "xhigh"
	if _, _, err := env.svc.store.UpdateSession(chat, func(st *agentproto.Session) { st.UserSelection = picked }); err != nil {
		t.Fatal(err)
	}
	env.wakes(t, wakeHelperAnswered, "The build is green.")
	mustContain(t, "what the turn was told", env.driver.steered(), "The build is green.")
	if got := env.chat(t).EffectiveUserSelection(); got.Model != picked.Model || got.Effort != picked.Effort {
		t.Fatalf("the chat is set to %s %s, want what the user picked", got.Model, got.Effort)
	}
	close(hold)
	env.waitPrompts(t, 1)
}

// An answer the user waits for stays out of a turn in which only say reaches
// them, until the user writes into it.
func TestNothingJoinsATurnNobodyAskedFor(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	chat := env.bot.ChatSessionID
	hold := make(chan struct{})
	env.driver.push(botTurnStep{hold: hold, say: &agentproto.BotSay{Decision: agentproto.BotSayNothing, Reason: "Old news."}})
	env.wakes(t, wakeNews, "The site was slow for a minute.")
	botWait(t, "the turn", func() bool { return env.svc.activeTurn(chat) != "" })
	env.wakes(t, wakeHelperAnswered, "The build is green.")
	if env.driver.steerCount() != 0 || env.waiting() != 1 {
		t.Fatalf("the answer joined a turn that may end without a word:\n%s", env.driver.steered())
	}
	env.svc.markTurnUserSteered(chat)
	env.wakes(t, wakeHelperAnswered, "The site is up.")
	mustContain(t, "what the user's turn was told", env.driver.steered(), "The site is up.")
	close(hold)
	mustContain(t, "the next turn", env.waitPrompts(t, 2)[1], "The build is green.")
	env.noPrompts(t, 2, "each is told once")
}

func TestNothingJoinsATurnThatWaitsForTheUser(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	_, hold := asksBot(t, env, botTurnStep{})
	r := &env.svc.reqs
	r.reqMu.Lock()
	r.pendingReqs["req-1"] = &pendingRequestEntry{cancelCh: make(chan struct{}), req: agentproto.PendingRequest{
		ID: "req-1", Kind: agentproto.PendingRequestCommandExecution, SessionID: env.bot.ChatSessionID, Command: "rm paint",
	}}
	r.reqMu.Unlock()
	env.wakes(t, wakeHelperAnswered, "The build is green.")
	if env.driver.steerCount() != 0 || env.waiting() != 1 {
		t.Fatal("it went in while the turn waits for the user")
	}
	r.reqMu.Lock()
	delete(r.pendingReqs, "req-1")
	r.reqMu.Unlock()
	close(hold)
	mustContain(t, "the next turn", env.waitPrompts(t, 2)[1], "The build is green.")
}

// breakingDriver takes a message in only by breaking off the turn, as Grok,
// Kimi, Cursor and OpenCode do.
type breakingDriver struct{ *botScriptDriver }

func (d breakingDriver) Capabilities() agentproto.ProviderCapabilities {
	caps := agentproto.DefaultCapabilitiesForEngine(agentproto.EngineCodex)
	caps.SupportsNonDestructiveSteer = false
	return caps
}

func TestAnEngineThatWouldBreakOffKeepsTheNoticeWaiting(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	env.svc.RegisterDriver(breakingDriver{env.driver})
	_, hold := asksBot(t, env, botTurnStep{})
	env.wakes(t, wakeHelperAnswered, "The build is green.")
	if env.driver.steerCount() != 0 || env.waiting() != 1 {
		t.Fatal("the turn was broken off for a notice")
	}
	close(hold)
	mustContain(t, "the next turn", env.waitPrompts(t, 2)[1], "The build is green.")
}

// A notice is never lost with the turn it went into, and never told twice.
func TestANoticeComesBackFromATurnThatBrokeOff(t *testing.T) {
	for _, end := range []botTurnStep{{status: "failed", errText: "provider exploded"}, {status: "interrupted"}} {
		t.Run(end.status, func(t *testing.T) {
			env := newBotEnv(t, nil)
			env.noCheckIns(t)
			_, hold := asksBot(t, env, end)
			env.wakes(t, wakeHelperAnswered, "The build is green.")
			env.messageFrom(t, "Use the red paint.", nil)
			env.wakes(t, wakeOwnWorkEnded, "The attic is tidy.")
			if env.driver.steerCount() != 2 || env.waiting() != 1 {
				t.Fatalf("%d joined and %d wait", env.driver.steerCount(), env.waiting())
			}
			close(hold)
			prompts := env.waitPrompts(t, 4)
			for i, want := range []string{"The build is green.", "Use the red paint.", "The attic is tidy."} {
				if strings.Count(strings.Join(prompts[1:], "\n"), want) != 1 || !strings.Contains(prompts[i+1], want) {
					t.Fatalf("%q is not told once, as number %d: %q", want, i+1, prompts[1:])
				}
			}
			env.noPrompts(t, 4, "each is told once")
			if env.waiting() != 0 {
				t.Fatalf("%d still wait", env.waiting())
			}
		})
	}
	t.Run("told that it broke off", func(t *testing.T) {
		env := newBotEnv(t, nil)
		env.noCheckIns(t)
		_, hold := asksBot(t, env, botTurnStep{status: "failed", errText: "provider exploded"})
		env.wakes(t, wakeHelperAnswered, "The build is green.")
		close(hold)
		env.waitPrompts(t, 2)
		mustContain(t, "what the bot alone was told", env.driver.told(), botBackNote)
	})
}

// The engine of every Codex chat is one process. When it dies no turn reports
// its end, and what went into one goes on all the same.
func TestANoticeComesBackWhenTheEngineDies(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	_, hold := asksBot(t, env, botTurnStep{})
	t.Cleanup(func() { close(hold) })
	env.wakes(t, wakeHelperAnswered, "The build is green.")
	env.svc.OnCodexDaemonExited("codex app-server exited", "", false)
	botWait(t, "the next turn", func() bool { return len(env.driver.allPrompts()) == 2 })
	mustContain(t, "the next turn", env.driver.lastPrompt(), "The build is green.")
}

// What went into a turn that is gone without a word comes back with the end of
// the next one.
func TestANoticeComesBackFromATurnThatIsGone(t *testing.T) {
	env := newBotEnv(t, nil)
	chat := env.bot.ChatSessionID
	rec := newPendingSystemEvent(agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceBotFollowup, Title: wakeHelperAnswered, Body: "The build is green."}), agentproto.TurnOptions{}, false)
	env.svc.queue.joined = map[string][]*joinedNotice{chat: {{id: "one", turnID: "gone", rec: rec}}}
	env.svc.endJoinedNotices(chat, "next", "completed")
	env.svc.endJoinedNotices(chat, "one more", "completed")
	if env.waiting() != 1 || len(env.svc.queue.joined) != 0 {
		t.Fatalf("%d wait, and %v is kept", env.waiting(), env.svc.queue.joined)
	}
}

// refusingDriver takes no message into a running turn.
type refusingDriver struct{ *botScriptDriver }

type refusingSession struct{ *botScriptSession }

func (d refusingDriver) OpenSession(ctx context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
	ps, err := d.botScriptDriver.OpenSession(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return refusingSession{ps.(*botScriptSession)}, nil
}

func (refusingSession) SteerTurn(context.Context, ProviderTurnRequest) (string, bool, error) {
	return "", false, errors.New("not now")
}

func TestANoticeTheEngineRefusedWaits(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	env.svc.RegisterDriver(refusingDriver{env.driver})
	_, hold := asksBot(t, env, botTurnStep{})
	env.wakes(t, wakeHelperAnswered, "The build is green.")
	if env.waiting() != 1 || len(env.svc.queue.joined[env.bot.ChatSessionID]) != 0 {
		t.Fatalf("%d wait, want the notice in the queue and nowhere else", env.waiting())
	}
	close(hold)
	mustContain(t, "the next turn", env.waitPrompts(t, 2)[1], "The build is green.")
	env.noPrompts(t, 2, "it is told once")
}

// An engine can end a turn well and say that it never read what went in.
func TestTheEngineGivesANoticeBack(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	chat := env.bot.ChatSessionID
	_, hold := asksBot(t, env, botTurnStep{reply: "Painted."})
	env.wakes(t, wakeHelperAnswered, "The build is green.")
	env.svc.queue.queueMu.Lock()
	id := env.svc.queue.joined[chat][0].id
	env.svc.queue.queueMu.Unlock()
	close(hold)
	env.waitPrompts(t, 1)
	if env.svc.TakeBackNotice(chat, "steer-of-the-user") || env.svc.TakeBackNotice(chat, "") {
		t.Fatal("a message of the user was taken for a notice")
	}
	if !env.svc.TakeBackNotice(chat, id) || !env.svc.TakeBackNotice(chat, id) {
		t.Fatal("the notice was not taken back")
	}
	mustContain(t, "the next turn", env.waitPrompts(t, 2)[1], "The build is green.")
	env.noPrompts(t, 2, "it is told once")
}

// A chat that asked the bot gets its answer from the turn the question joined,
// and from the next one when that turn broke off.
func TestABotAnswersAnAskThatJoined(t *testing.T) {
	for _, status := range []string{"completed", "failed"} {
		t.Run(status, func(t *testing.T) {
			env := newBotEnv(t, nil)
			env.noCheckIns(t)
			step := botTurnStep{reply: "The key is under the mat."}
			if status == "failed" {
				step = botTurnStep{status: "failed", errText: "provider exploded"}
			}
			_, hold := asksBot(t, env, step)
			if status == "failed" {
				env.driver.push(botTurnStep{reply: "The key is under the mat."})
			}
			env.messageFrom(t, "Where is the key?", map[string]any{"wake_when_done": true})
			if a := askFor(env.svc, env.bot.ChatSessionID); a == nil || !a.Started {
				t.Fatalf("the turn did not take the question: %+v", a)
			}
			close(hold)
			botWait(t, "the answer", func() bool {
				return strings.Contains(strings.Join(env.driver.allPrompts(), "\n"), "answered:\nThe key is under the mat.")
			})
			if all := strings.Join(env.driver.allPrompts(), "\n"); strings.Contains(all, "did not answer") {
				t.Fatalf("the chat was told of a failure: %s", all)
			}
		})
	}
}
