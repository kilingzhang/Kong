//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botrt"
	"kong/internal/kongdb"
)

// clerkDriver is a scripted engine that also answers the clerk's questions:
// the summary of a conversation and the digest of a session. It has no quick
// answer for a message, so every message of the user gets a turn.
type clerkDriver struct {
	*botScriptDriver
	summary, digest string
	// echo is what the clerk learns from how the user took the bots' messages.
	echo      string
	questions []string
	models    []string // the model each question named
	// history is what the engine holds of each session, for whoever reads it.
	history  map[string][]agentproto.HydrateTurn
	reworded string // the answer to a question for today's words
}

// wrote adds a turn to what the engine holds of a session.
func (d *clerkDriver) wrote(sessionID, user, reply string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.history == nil {
		d.history = map[string][]agentproto.HydrateTurn{}
	}
	id := fmt.Sprintf("%s-turn-%d", sessionID, len(d.history[sessionID])+1)
	d.history[sessionID] = append(d.history[sessionID], agentproto.HydrateTurn{TurnID: id, Status: "completed", Items: []agentproto.TurnItem{
		{ID: id + "-user", Kind: "user", Status: "completed", Text: user},
		{ID: id + "-reply", Kind: "assistant", Status: "completed", Text: reply},
	}})
}

func (d *clerkDriver) turnsOf(sessionID string) []agentproto.HydrateTurn {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]agentproto.HydrateTurn(nil), d.history[sessionID]...)
}

func (d *clerkDriver) HydrateSession(_ context.Context, sess agentproto.Session, _ agentproto.Project, _ HydratePage) (agentproto.HydrateResult, error) {
	return agentproto.HydrateResult{Session: sess, Turns: d.turnsOf(sess.ID)}, nil
}

func (d *clerkDriver) LoadPersistedTurns(_ context.Context, sess agentproto.Session, _ agentproto.Project, _ HistoryLoadOptions) (HistorySnapshot, error) {
	return HistorySnapshot{Turns: d.turnsOf(sess.ID), ThreadID: sess.ActiveNativeThreadID()}, nil
}

func (d *clerkDriver) GenerateText(_ context.Context, req agentproto.ProviderTextGenRequest) (agentproto.ProviderTextGenResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.questions, d.models = append(d.questions, req.Prompt), append(d.models, req.Model)
	switch {
	case strings.Contains(req.Prompt, "It names the tool bot_report"):
		return agentproto.ProviderTextGenResult{Text: d.reworded}, nil
	case strings.Contains(req.Prompt, "Write only the summary."):
		return agentproto.ProviderTextGenResult{Text: d.summary}, nil
	case strings.Contains(req.Prompt, "Write the digest of a working session"):
		return agentproto.ProviderTextGenResult{Text: d.digest}, nil
	case strings.Contains(req.Prompt, "sent them without being asked"):
		return agentproto.ProviderTextGenResult{Text: d.echo}, nil
	case strings.Contains(req.Prompt, "promising to do something concrete"):
		return agentproto.ProviderTextGenResult{Text: "NO"}, nil
	}
	return agentproto.ProviderTextGenResult{Text: "hm"}, nil
}

// asked lists the clerk's questions that hold these words.
func (d *clerkDriver) asked(words string) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for _, q := range d.questions {
		if strings.Contains(q, words) {
			out = append(out, q)
		}
	}
	return out
}

func newClerkEnv(t *testing.T) (*botEnv, *clerkDriver) {
	t.Helper()
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	return env, env.withClerk()
}

func (e *botEnv) withClerk() *clerkDriver {
	d := &clerkDriver{botScriptDriver: e.driver, summary: "They planned the Friday release. The user still waits for the changelog.", digest: "It ships the release. The staging deploy is done; production waits for a yes."}
	e.svc.RegisterDriver(d)
	return d
}

// innerTools gives glance the handlers of the helpers' tools, as the gateway does.
func (e *botEnv) innerTools() {
	e.svc.SetBotInnerTool(func(ctx context.Context, sessionID, tool string, args json.RawMessage) (json.RawMessage, error) {
		return e.runTool(ctx, sessionID, tool, args)
	})
}

func (e *botEnv) runTool(ctx context.Context, sessionID, tool string, args json.RawMessage) (json.RawMessage, error) {
	switch tool {
	case botToolSessionList:
		return e.svc.HandleSessionListMCP(ctx, sessionID, args)
	case agentproto.CtrlMCPToolSessionRead:
		return e.svc.HandleSessionReadMCP(ctx, sessionID, args)
	}
	return nil, errors.New("no such tool in this test: " + tool)
}

// workTurn runs one turn in the user's own session, which the engine then
// holds for whoever reads the session.
func (e *botEnv) workTurn(t *testing.T, clerk *clerkDriver, text, reply string) {
	t.Helper()
	clerk.wrote(e.work.ID, text, reply)
	e.driver.push(botTurnStep{reply: reply})
	if _, _, err := e.svc.StartTurnWithOptions(context.Background(), e.work.ID, text, agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	botWait(t, "the turn to begin", func() bool { return strings.Contains(strings.Join(e.driver.allPrompts(), "\n"), text) })
	waitForSessionIdle(t, e.svc, e.work.ID)
}

// tell sends the bot a message the way an app does, which is what counts as
// the user's own words, and waits for the answer.
func (e *botEnv) tell(t *testing.T, text string) {
	t.Helper()
	n := len(e.driver.allPrompts())
	if _, err := e.svc.StartTurnWithClientMessageID(context.Background(), e.bot.ChatSessionID, text, agentproto.TurnOptions{ClientMessageID: "m-" + text}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	e.waitPrompts(t, n+1)
	e.answerKept(t)
}

// answerKept waits until Kong has dealt with the end of the chat's turn: the
// bot's answer is the last thing kept of the talk.
func (e *botEnv) answerKept(t *testing.T) {
	t.Helper()
	botWait(t, "the answer to be kept", func() bool {
		rows, _ := e.svc.db.ListBotTalk(e.bot.ID, 0, math.MaxInt64, 1)
		return len(rows) == 1 && rows[0].Who != kongdb.BotTalkUser
	})
}

func (e *botEnv) convs() []string {
	var out []string
	for _, c := range e.svc.BotConversations(e.bot.ID, 10) {
		state := "open"
		if c.EndMs != 0 {
			state = "ended"
		}
		out = append(out, state)
	}
	return out
}

// A bot's conversation ends after thirty quiet minutes. The clerk writes what
// it came to, and the next message begins a new one with that and the last
// messages. A turn that runs is never cut off.
func TestTalkerConversationEndsWhenQuiet(t *testing.T) {
	env, clerk := newClerkEnv(t)
	if effort, ok := env.svc.TalkerSetup(env.bot.ChatSessionID); !ok || effort != agentproto.BotTalkEffortDefault {
		t.Fatalf("the chat's setup = %q, %v", effort, ok)
	}
	if _, ok := env.svc.TalkerSetup(env.work.ID); ok {
		t.Fatal("the user's own session was set up as a chat that only talks")
	}
	env.driver.push(botTurnStep{reply: "The release is on Friday."})
	env.tell(t, "When is the release?")
	if got := env.convs(); len(got) != 1 || got[0] != "open" {
		t.Fatalf("conversations = %q", got)
	}
	threads := len(env.driver.opened)
	env.later(29 * time.Minute)
	if got := env.convs(); got[0] != "open" {
		t.Fatal("the conversation ended before thirty quiet minutes")
	}

	// A turn that runs keeps it open, however long it takes.
	hold := make(chan struct{})
	env.driver.push(botTurnStep{hold: hold, reply: "The changelog is still open."})
	if _, err := env.svc.StartTurnWithClientMessageID(context.Background(), env.bot.ChatSessionID, "What is left?", agentproto.TurnOptions{ClientMessageID: "m-left"}); err != nil {
		t.Fatal(err)
	}
	botWait(t, "the turn to run", func() bool { return env.svc.activeTurn(env.bot.ChatSessionID) != "" })
	env.later(45 * time.Minute)
	if got := env.convs(); got[0] != "open" || env.svc.activeTurn(env.bot.ChatSessionID) == "" {
		t.Fatalf("a running turn was cut off: %q", got)
	}
	close(hold)
	waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
	env.answerKept(t)
	env.later(29 * time.Minute)
	if got := env.convs(); got[0] != "open" {
		t.Fatal("the quiet time did not start anew with the turn")
	}

	env.later(2 * time.Minute)
	botWait(t, "the summary", func() bool {
		c := env.svc.BotConversations(env.bot.ID, 10)
		return len(c) == 1 && c[0].EndMs != 0 && c[0].Summary == clerk.summary
	})
	closed := env.svc.BotConversations(env.bot.ID, 10)[0]
	if !strings.Contains(closed.ToldJSON, `"why":"quiet"`) || strings.Contains(closed.ToldJSON, `"told"`) {
		t.Fatalf("the closed conversation keeps %s", closed.ToldJSON)
	}
	asked := clerk.asked("Write only the summary.")
	if len(asked) != 1 {
		t.Fatalf("the clerk wrote %d summaries", len(asked))
	}
	mustContain(t, "what the clerk read", asked[0], "User: When is the release?", "Watcher: The release is on Friday.", "Watcher: The changelog is still open.")

	// The next message begins a new conversation: a new thread, with the
	// summary and the last messages, and without the message itself.
	env.driver.push(botTurnStep{reply: "Mira signs it."})
	env.tell(t, "And who signs it?")
	began := env.driver.began
	mustContain(t, "what the new conversation begins with", began, "You are Watcher, a Kong bot",
		botSummaryBefore+"\n"+clerk.summary, botTalkBefore, "- User: When is the release?", "- Watcher: The changelog is still open.")
	if strings.Contains(began, "And who signs it?") {
		t.Fatalf("the message that begins the conversation counts as said before it:\n%s", began)
	}
	if env.driver.notes != "" {
		t.Fatalf("the first message of a conversation came with %q", env.driver.notes)
	}
	if len(env.driver.opened) <= threads {
		t.Fatal("the new conversation went on in the old thread")
	}
	if last := env.driver.opened[len(env.driver.opened)-1]; last.ResumeNativeThreadID != "" {
		t.Fatalf("the new conversation loads the old thread %q", last.ResumeNativeThreadID)
	}
	if got := env.convs(); len(got) != 2 || got[0] != "open" || got[1] != "ended" {
		t.Fatalf("conversations = %q", got)
	}
	if tokens := botrt.Tokens(began); tokens > botrt.BudgetStart {
		t.Fatalf("a conversation begins with %d tokens, want at most %d", tokens, botrt.BudgetStart)
	}
	// What was said before stays as it was told for the whole conversation.
	env.driver.push(botTurnStep{reply: "Tomorrow."})
	env.tell(t, "When?")
	if strings.Contains(env.driver.notes, botTalkBefore) || strings.Contains(env.driver.notes, botSummaryBefore) {
		t.Fatalf("what was said before came again:\n%s", env.driver.notes)
	}
}

// A conversation that has grown to 40,000 tokens ends once its turn is over.
// Its size is that of the last model call: a turn of many calls adds up to far
// more than the conversation holds, and does not end it.
func TestTalkerConversationEndsWhenLarge(t *testing.T) {
	env, clerk := newClerkEnv(t)
	env.driver.push(botTurnStep{reply: "Short.", tokens: 190_000, last: 12_000})
	env.tell(t, "Tell me about the plan.")
	if got := env.convs(); len(got) != 1 || got[0] != "open" {
		t.Fatalf("after a small turn: %q", got)
	}
	if c := env.svc.BotConversations(env.bot.ID, 1); c[0].Tokens != 12_000 {
		t.Fatalf("the conversation counts %d tokens, want its last call", c[0].Tokens)
	}
	env.driver.push(botTurnStep{reply: "A long answer.", tokens: 300_000, last: 41_000})
	env.tell(t, "And all the details?")
	botWait(t, "the large conversation to end", func() bool {
		c := env.svc.BotConversations(env.bot.ID, 10)
		return len(c) >= 1 && c[len(c)-1].EndMs != 0 && c[len(c)-1].Summary == clerk.summary
	})
	c := env.svc.BotConversations(env.bot.ID, 10)
	if last := c[len(c)-1]; last.Tokens < botrt.RenewAtTokens || !strings.Contains(last.ToldJSON, `"why":"size"`) {
		t.Fatalf("the closed conversation = %+v", last)
	}
	env.driver.push(botTurnStep{reply: "Yes."})
	env.tell(t, "Still with me?")
	mustContain(t, "the next conversation", env.driver.began, botSummaryBefore, "- Watcher: A long answer.")
}

// A conversation begins with its first turn, however old the chat is and
// whenever Kong looks at it: it is never taken for one from before Kong
// followed conversations.
func TestTalkerConversationBeginsWithItsFirstTurn(t *testing.T) {
	env, _ := newClerkEnv(t)
	for i, want := range []int{1, 2} {
		env.later(3 * time.Hour) // the one before ends, and Kong looks at the empty chat
		at := env.clock.Now().UnixMilli()
		hold := make(chan struct{})
		env.driver.push(botTurnStep{hold: hold, reply: "Soon."})
		if _, err := env.svc.StartTurnWithClientMessageID(context.Background(), env.bot.ChatSessionID, "When?", agentproto.TurnOptions{ClientMessageID: fmt.Sprint("m-", i)}); err != nil {
			t.Fatal(err)
		}
		botWait(t, "the turn to run", func() bool { return env.svc.activeTurn(env.bot.ChatSessionID) != "" })
		env.later(time.Minute) // Kong looks while the first turn runs
		close(hold)
		waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
		env.answerKept(t)
		c := env.svc.BotConversations(env.bot.ID, 10)
		if len(c) != want || c[0].EndMs != 0 || c[0].StartMs != at {
			t.Fatalf("conversation %d = %+v, want it to begin at %d", want, c, at)
		}
	}
}

// A small question runs on the bot's own model, not on what its engine takes
// without one.
func TestSmallQuestionsUseTheBotsModel(t *testing.T) {
	env, clerk := newClerkEnv(t)
	sess := env.chat(t)
	sess.UserSelection.Model, sess.PendingSelection = "house/model-1", nil
	if _, err := env.svc.askSmall(sess, "What is the summary?"); err != nil {
		t.Fatal(err)
	}
	clerk.mu.Lock()
	defer clerk.mu.Unlock()
	if len(clerk.models) != 1 || clerk.models[0] != "house/model-1" {
		t.Fatalf("the question went to %q", clerk.models)
	}
}

// A chat that already ran before Kong followed conversations has weeks of
// talk in its thread. No message is added to that: the thread is set aside
// before the next one, which begins a short conversation with what the old
// one came to.
func TestThreadFromBeforeConversationsIsSetAside(t *testing.T) {
	env, clerk := newClerkEnv(t)
	env.driver.push(botTurnStep{reply: "The release is on Friday."})
	env.tell(t, "When is the release?")
	chat := env.bot.ChatSessionID
	thread := func() string {
		sess, _, _ := env.svc.store.FindSession(chat)
		return sess.ActiveNativeThreadID()
	}
	old := thread()
	if old == "" {
		t.Fatal("the chat has no thread")
	}
	// As an older Kong left it: a thread, and no conversation on record.
	if err := env.svc.db.DeleteBotRuntime(env.bot.ID); err != nil {
		t.Fatal(err)
	}
	env.svc.bots.mu.Lock()
	delete(env.svc.bots.convs, chat)
	env.svc.bots.mu.Unlock()

	env.later(time.Second)
	botWait(t, "the old thread to be set aside", func() bool {
		c := env.svc.BotConversations(env.bot.ID, 10)
		return len(c) == 1 && c[0].EndMs != 0 && c[0].Thread == old && c[0].Summary == clerk.summary
	})
	if got := thread(); got != "" {
		t.Fatalf("the chat still runs in %q", got)
	}
	threads := len(env.driver.opened)
	env.driver.push(botTurnStep{reply: "Yes, Friday."})
	env.tell(t, "Still Friday?")
	if len(env.driver.opened) != threads+1 {
		t.Fatalf("the next message opened %d threads", len(env.driver.opened)-threads)
	}
	mustContain(t, "the next conversation", env.driver.began, botSummaryBefore, "- Watcher: The release is on Friday.")
}

// Right after Kong starts, its engines are not registered yet. The bots wait
// for theirs: a conversation that is due to end ends once its engine is
// there, which writes what it came to.
func TestBotsWaitForTheirEngines(t *testing.T) {
	stateDir := t.TempDir()
	env := newBotEnvAt(t, stateDir, "")
	env.bot = env.createBot(t, "Watcher")
	env.noCheckIns(t)
	env.driver.push(botTurnStep{reply: "The release is on Friday."})
	env.tell(t, "When is the release?")
	if err := env.svc.Close(); err != nil {
		t.Fatal(err)
	}

	clock := &botTestClock{now: env.clock.Now().Add(45 * time.Minute)}
	svc, err := New(Options{StateDir: stateDir, Now: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	open := func() bool {
		c := svc.BotConversations(env.bot.ID, 10)
		return len(c) == 1 && c[0].EndMs == 0
	}
	svc.tickBots(clock.Now())
	if !open() {
		t.Fatal("the conversation ended before its engine was there")
	}
	clerk := &clerkDriver{botScriptDriver: &botScriptDriver{svc: svc}, summary: "They planned the Friday release."}
	svc.RegisterDriver(clerk)
	botWait(t, "the conversation to end with its summary", func() bool {
		c := svc.BotConversations(env.bot.ID, 10)
		return len(c) == 1 && c[0].EndMs != 0 && c[0].Summary == clerk.summary
	})
}

// What a conversation was told is kept in the database: after a restart of
// Kong it goes on, hears nothing twice, and still ends when it has rested.
func TestTalkerConversationOutlivesARestart(t *testing.T) {
	stateDir := t.TempDir()
	env := newBotEnvAt(t, stateDir, "")
	env.bot = env.createBot(t, "Watcher")
	env.noCheckIns(t)
	env.driver.push(botTurnStep{reply: "Hello."})
	env.tell(t, "Hi")
	before := env.svc.BotConversations(env.bot.ID, 10)
	if len(before) != 1 || before[0].Thread == "" {
		t.Fatalf("conversations = %+v", before)
	}
	if err := env.svc.Close(); err != nil {
		t.Fatal(err)
	}

	again := newBotEnvAt(t, stateDir, "")
	again.bot = env.bot
	again.clock.Advance(5 * time.Minute)
	again.driver.push(botTurnStep{reply: "Still here."})
	again.tell(t, "Still there?")
	if told := again.driver.notes; strings.Contains(told, "You are Watcher, a Kong bot") || strings.Contains(told, "# SOUL.md") {
		t.Fatalf("after the restart the bot heard its block again:\n%s", told)
	}
	after := again.svc.BotConversations(again.bot.ID, 10)
	if len(after) != 1 || after[0].ID != before[0].ID || after[0].EndMs != 0 {
		t.Fatalf("after the restart: %+v, want the same conversation", after)
	}
	again.later(31 * time.Minute)
	botWait(t, "the conversation to end", func() bool { return again.svc.BotConversations(again.bot.ID, 10)[0].EndMs != 0 })
}

// What a bot wants to say later waits with Kong: for a time, for a moment
// that follows from where the user is, or for the next check-in. When the
// user gets to its subject first, it goes back to the bot, which decides anew.
func TestSayLaterWaitsForItsMoment(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	chat := env.bot.ChatSessionID
	bot, _ := env.svc.Bot(env.bot.ID)
	say := func(args string) map[string]any {
		t.Helper()
		raw, err := env.svc.HandleBotSay(context.Background(), chat, json.RawMessage(args))
		if err != nil {
			t.Fatalf("say %s: %v", args, err)
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}
	state := func(id string) agentproto.BotSayingView {
		t.Helper()
		all, err := env.svc.BotSayings(agentproto.BotSayingsInput{BotID: env.bot.ID})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range all {
			if s.ID == id {
				return s
			}
		}
		t.Fatalf("no saying %s", id)
		return agentproto.BotSayingView{}
	}
	here := func(yes bool) {
		env.svc.SetBotPresence(agentproto.BotPresenceInput{ClientID: "mac", Platform: "darwin", Device: "Mac", Here: yes, InUse: yes})
	}
	for _, bad := range []string{
		`{"decision":"later","text":"No moment."}`,
		`{"decision":"later","text":"Past.","at":"2020-01-01T09:00:00+01:00"}`,
		`{"decision":"later","text":"Odd.","moment":"sometime"}`,
	} {
		if _, err := env.svc.HandleBotSay(context.Background(), chat, json.RawMessage(bad)); err == nil {
			t.Fatalf("say %s was accepted", bad)
		}
	}

	// At a time.
	at := env.clock.Now().Add(2 * time.Hour).Format(time.RFC3339)
	timed := say(`{"decision":"later","text":"Stand-up in ten minutes.","reason":"They asked for it.","at":"` + at + `"}`)
	if timed["held"] != true {
		t.Fatalf("say later = %v", timed)
	}
	block, _ := env.svc.botTurnBlock(env.chat(t))
	mustContain(t, "the bot's desk", block, "What you hold to tell them later:", "Stand-up in ten minutes.")
	env.later(time.Hour)
	time.Sleep(30 * time.Millisecond)
	if got := env.reports(); len(got) != 0 {
		t.Fatalf("it was said before its time: %q", got)
	}
	env.later(time.Hour)
	env.posted(t, "Stand-up in ten minutes.")
	if s := state(timed["id"].(string)); s.State != agentproto.BotSayingSaid || s.Reason != "They asked for it." || s.SaidMs == 0 {
		t.Fatalf("the saying = %+v", s)
	}

	// When they are away.
	here(true)
	away := say(`{"decision":"later","text":"The backup finished.","moment":"away"}`)
	env.later(time.Minute)
	time.Sleep(30 * time.Millisecond)
	if got := env.reports(); len(got) != 1 {
		t.Fatalf("it was said while the user sat at the computer: %q", got)
	}
	here(false)
	env.tick()
	env.posted(t, "The backup finished.")
	if s := state(away["id"].(string)); s.State != agentproto.BotSayingSaid {
		t.Fatalf("the saying = %+v", s)
	}

	// At a break: nobody takes one while they are away, so it waits until they
	// are back and pause.
	atBreak := say(`{"decision":"later","text":"The draft is ready.","moment":"break"}`)
	env.later(time.Minute)
	time.Sleep(30 * time.Millisecond)
	if s := state(atBreak["id"].(string)); s.State != agentproto.BotSayingHeld {
		t.Fatalf("it was said at a break while the user was away: %+v", s)
	}
	here(true)
	env.tick()
	if s := state(atBreak["id"].(string)); s.State != agentproto.BotSayingHeld {
		t.Fatalf("it was said while the user was at work: %+v", s)
	}
	env.later(70 * time.Second) // a pause, while what the app said about them still counts
	env.posted(t, "The draft is ready.")

	// The user gets to its subject first: it goes back to the bot.
	here(true)
	subject := agentproto.Subject(agentproto.SubjectSession, env.work.ID)
	held := say(`{"decision":"later","text":"The release session waits for your yes.","moment":"away","subject":"` + subject + `"}`)
	// Kong's own loop may see it before the test looks.
	n := len(env.driver.allPrompts())
	env.driver.push(botTurnStep{reply: "", say: &agentproto.BotSay{Decision: agentproto.BotSayNothing, Reason: "They answered it themselves."}})
	env.clock.Advance(time.Minute)
	if err := env.svc.NoteUserTraces(agentproto.UserTraceInput{Traces: []agentproto.UserTrace{{Kind: agentproto.UserTraceAnswered, Subject: subject, Detail: "Fix release script", Device: "Mac"}}}); err != nil {
		t.Fatal(err)
	}
	here(false)
	env.tick()
	prompts := env.waitPrompts(t, n+1)
	mustContain(t, "what the bot gets back", prompts[n], "This is Kong, not the user.", "The release session waits for your yes.", "the user got there themselves", "Decide anew with say")
	if s := state(held["id"].(string)); s.State != agentproto.BotSayingBack || !strings.Contains(s.Back, "got there themselves") {
		t.Fatalf("the saying = %+v", s)
	}
	time.Sleep(30 * time.Millisecond)
	for _, text := range env.reports() {
		if strings.Contains(text, "waits for your yes") {
			t.Fatal("the user was told what they had just dealt with")
		}
	}

	// For the next check-in: the check-in is handed it and decides.
	kept := say(`{"decision":"later","text":"Two PRs merged overnight.","moment":"check_in"}`)
	env.later(time.Hour)
	if s := state(kept["id"].(string)); s.State != agentproto.BotSayingHeld {
		t.Fatalf("it did not wait for the check-in: %+v", s)
	}
	if lines := env.svc.heldForCheckIn(bot); len(lines) != 1 || lines[0] != "- Two PRs merged overnight." {
		t.Fatalf("the check-in is handed %q", lines)
	}
	if s := state(kept["id"].(string)); s.State != agentproto.BotSayingBack {
		t.Fatalf("after the check-in took it: %+v", s)
	}
}

// A bot's chat looks at single things, searches what the two said, and writes
// a line down, each in at most a page. It needs no helper for those.
func TestTalkerLooksRecallsAndNotes(t *testing.T) {
	env, clerk := newClerkEnv(t)
	env.innerTools()
	chat := env.bot.ChatSessionID
	glance := func(args string) string {
		t.Helper()
		raw, err := env.svc.HandleBotGlance(context.Background(), chat, json.RawMessage(args))
		if err != nil {
			t.Fatalf("glance %s: %v", args, err)
		}
		return string(raw)
	}
	env.workTurn(t, clerk, "Ship it", "Shipped to staging.")

	// The list of the user's sessions, and which of them changed since the last look.
	list := glance(`{"at":"sessions"}`)
	mustContain(t, "the list", list, env.work.ID+" | Fix release script | ", "You have not looked at this list before")
	if strings.Contains(list, chat) {
		t.Fatalf("the bot's own chat is in the list of the user's sessions:\n%s", list)
	}
	mustContain(t, "the second look", glance(`{"at":"sessions"}`), "Nothing in this list changed since you last looked")
	env.clock.Advance(time.Minute)
	env.workTurn(t, clerk, "And production?", "Production waits for your yes.")
	mustContain(t, "the third look", glance(`{"at":"sessions"}`), "1 of 1 changed since you last looked", env.work.ID, "Fix release script", ", moved")
	if got := glance(`{"at":"sessions","query":"nothing like it"}`); strings.Contains(got, "Fix release script |") {
		t.Fatalf("words did not narrow the list:\n%s", got)
	}

	// One session: its digest by the clerk, and its last message.
	one := glance(`{"at":"session","id":"Fix release script"}`)
	mustContain(t, "one session", one, `"last_message":"assistant: Production waits for your yes."`, `"digest":"`+clerk.digest+`"`, `"messages":4`)
	glance(`{"at":"session","id":"` + env.work.ID + `"}`)
	if n := len(clerk.asked("Write the digest of a working session")); n != 1 {
		t.Fatalf("the clerk wrote the digest %d times for a session that did not move", n)
	}

	// A file of its own, and what it cannot look at.
	mustContain(t, "its file", glance(`{"at":"file","id":"SOUL.md"}`), `"file":"SOUL.md"`, "SOUL.md")
	for _, bad := range []string{`{"at":"file","id":"../kong.db"}`, `{"at":"file","id":"NOPE.md"}`, `{"at":"session","id":"No such"}`, `{"at":"nowhere"}`} {
		if _, err := env.svc.HandleBotGlance(context.Background(), chat, json.RawMessage(bad)); err == nil {
			t.Fatalf("glance %s was answered", bad)
		}
	}
	if _, err := env.svc.HandleBotGlance(context.Background(), env.work.ID, json.RawMessage(`{"at":"devices"}`)); err == nil {
		t.Fatal("an ordinary session glanced as a bot")
	}
	mustContain(t, "the devices", glance(`{"at":"devices"}`), "this computer, where you live")

	// What the two said before.
	env.driver.push(botTurnStep{reply: "The release is on Friday."})
	env.tell(t, "When is the release?")
	recall := func(args string) string {
		t.Helper()
		raw, err := env.svc.HandleBotRecall(context.Background(), chat, json.RawMessage(args))
		if err != nil {
			t.Fatalf("recall %s: %v", args, err)
		}
		return string(raw)
	}
	mustContain(t, "what it recalls", recall(`{"query":"release"}`), "User: When is the release?", "Watcher: The release is on Friday.")
	mustContain(t, "nothing to recall", recall(`{"query":"zebra crossing"}`), "Nothing found")
	if got := recall(`{"query":"release","before":"2026-12-14"}`); strings.Contains(got, "Friday") {
		t.Fatalf("it recalls today from before today:\n%s", got)
	}

	// A line in one of its files.
	note := func(args string) (string, error) {
		raw, err := env.svc.HandleBotMemory(chat, json.RawMessage(args))
		return string(raw), err
	}
	if _, err := note(`{"action":"note","file":"user","content":"Prefers short answers."}`); err != nil {
		t.Fatal(err)
	}
	if text, _ := env.svc.botFileText(env.bot.ID, agentproto.BotFileUser); !strings.Contains(text, "- Prefers short answers.") {
		t.Fatalf("USER.md = %q", text)
	}
	if out, err := note(`{"action":"note","file":"user","content":"Prefers short answers."}`); err != nil || !strings.Contains(out, "It says so already.") {
		t.Fatalf("the same line again = %s, %v", out, err)
	}
	if _, err := note(`{"action":"note","content":"Asked about the release."}`); err != nil {
		t.Fatal(err)
	}
	if text, _ := env.svc.botFileText(env.bot.ID, agentproto.BotNotesDir+"/2026-12-14.md"); !strings.Contains(text, " Asked about the release.") {
		t.Fatalf("today's notes = %q", text)
	}
	for _, bad := range []string{
		`{"action":"note","file":"soul","content":"Be someone else."}`,
		`{"action":"note","file":"user","content":""}`,
		`{"action":"note","file":"user","content":"` + strings.Repeat("long ", 200) + `"}`,
	} {
		if _, err := note(bad); err == nil {
			t.Fatalf("note %.60s was written", bad)
		}
	}
}

// Whoever writes to the bot has the break a message waits for: it follows the
// answer whole and once, and the bot knows that it does. What it puts
// off in that very turn waits for the next one.
func TestWhatWaitsForABreakFollowsTheAnswer(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	const waits = "Your releases are slow because every build signs twice. The fix is in the file."
	hold := func(sessionID, text string) {
		raw, _ := json.Marshal(agentproto.BotSay{Decision: agentproto.BotSayLater, Text: text, Reason: "It can wait.", Moment: agentproto.BotMomentBreak})
		if _, err := env.svc.HandleBotSay(context.Background(), sessionID, raw); err != nil {
			t.Error(err)
		}
	}
	hold(env.bot.ChatSessionID, waits)
	env.later(time.Minute)
	if n := env.posts(); n != 0 {
		t.Fatalf("it was said with nobody there: %q", env.reports())
	}
	env.driver.push(botTurnStep{reply: "One thing, here it comes.", during: func(chatID string) { hold(chatID, "And the garden needs water.") }})
	env.writes(t, "anything new?")
	mustContain(t, "what the bot was given", env.driver.given(), botNextPart+"\n- Your releases are slow")
	env.posted(t, waits)
	env.later(time.Minute)
	if got := env.reports(); len(got) != 1 {
		t.Fatalf("they were told %q", got)
	}
	env.clock.Advance(time.Minute)
	env.writes(t, "thanks")
	env.posted(t, "And the garden needs water.")
	if got := env.reports(); len(got) != 2 {
		t.Fatalf("they were told %q", got)
	}
}
