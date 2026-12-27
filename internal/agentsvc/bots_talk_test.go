//go:build !ios && !android

package agentsvc

import (
	"context"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
)

// talkingDriver is a scripted engine that also answers single questions.
type talkingDriver struct {
	*botScriptDriver
	side, promise string
	hold          chan struct{}
	wait          func(prompt string)
	closing       func()
	asked         chan string
	answers       []string            // to questions beside a turn, before side
	models        []string            // which were asked
	use           agentproto.ModelUse // what each answer used
}

func (d *talkingDriver) modelsAsked() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.models)
}

func (d *talkingDriver) GenerateText(_ context.Context, req agentproto.ProviderTextGenRequest) (agentproto.ProviderTextGenResult, error) {
	d.asked <- req.Prompt
	if d.hold != nil {
		<-d.hold
	}
	if d.wait != nil {
		d.wait(req.Prompt)
	}
	if strings.Contains(req.Prompt, "promising to do something concrete") {
		return agentproto.ProviderTextGenResult{Text: d.promise}, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.models = append(d.models, req.Model)
	if len(d.answers) > 0 {
		text := d.answers[0]
		d.answers = d.answers[1:]
		return agentproto.ProviderTextGenResult{Text: text, Use: d.use}, nil
	}
	return agentproto.ProviderTextGenResult{Text: d.side, Use: d.use}, nil
}

func (d *talkingDriver) Close() error {
	if d.closing != nil {
		d.closing()
	}
	return d.botScriptDriver.Close()
}

func newTalkEnv(t *testing.T, side, promise string) (*botEnv, *talkingDriver) {
	t.Helper()
	env := newBotEnv(t, nil)
	d := &talkingDriver{botScriptDriver: env.driver, side: side, promise: promise, asked: make(chan string, 20)}
	env.svc.RegisterDriver(d)
	return env, d
}

// sideReplies are the quick answers in the chat.
func sideReplies(env *botEnv) []string {
	var out []string
	for _, ev := range env.events(agentproto.BotEventSideReply) {
		out = append(out, ev.Bot.Text)
	}
	return out
}

func TestBotRunsOnItsCharacter(t *testing.T) {
	env := newBotEnv(t, nil)
	chat := env.chat(t)
	if got := env.svc.BotCharacter(chat); !strings.HasPrefix(got, "You are Watcher:") {
		t.Fatalf("the bot runs on %.60q", got)
	}
	if got := env.svc.BotCharacter(env.work); got != "" {
		t.Fatalf("a session of the user's got a character: %.60q", got)
	}
	if got := env.svc.botCharacterApart(chat); got != "" {
		t.Fatal("Codex takes the character as its system prompt, not with each message")
	}
	chat.UserSelection.Driver, chat.UserSelection.ProviderInstanceID = agentproto.DriverACP, ""
	if got := env.svc.botCharacterApart(chat); got == "" {
		t.Fatal("an engine that keeps its own instructions gets the character with the message")
	}
}

func TestBotKeepsItsPromise(t *testing.T) {
	for _, c := range []struct {
		name, answer string
		followed     bool
	}{{"a promise", "YES", true}, {"none", "NO", false}} {
		t.Run(c.name, func(t *testing.T) {
			env, d := newTalkEnv(t, "", c.answer)
			d.push(botTurnStep{reply: "I'll look into it."})
			d.push(botTurnStep{reply: "I'll look again.", say: &agentproto.BotSay{Decision: agentproto.BotSayNothing}})
			env.say(t, "Why is the build slow?")
			mustContain(t, "the question", <-d.asked, "I'll look into it.")
			if !c.followed {
				env.noPrompts(t, 1, "nothing was promised")
				return
			}
			botWait(t, "the promise to be kept", func() bool { return len(d.allPrompts()) == 2 })
			mustContain(t, "the hidden turn", d.lastPrompt(), agentproto.TurnItemSourceBotFollowup, "See to it now: give it to a helper")
			waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
			// What it says there is not asked about again, so it cannot go in circles.
			select {
			case p := <-d.asked:
				t.Fatalf("a hidden turn was checked for promises: %.80q", p)
			default:
			}
		})
	}
}

func TestHandedOffWorkIsNoPromise(t *testing.T) {
	start := agentproto.TurnItem{ToolServer: "kong-ctrlmcp", ToolName: "work", Status: "completed"}
	hive := agentproto.TurnItem{ToolName: "mcp__kong-ctrlmcp__room_open", Status: "completed"}
	failed := start
	failed.Status = "failed"
	looked := agentproto.TurnItem{ToolName: "mcp__kong-ctrlmcp__glance", Status: "completed"}
	if !handedOff([]agentproto.TurnItem{start}) || !handedOff([]agentproto.TurnItem{hive}) {
		t.Fatal("work given to a helper or a hive is under way")
	}
	if handedOff([]agentproto.TurnItem{failed}) || handedOff([]agentproto.TurnItem{looked}) || handedOff(nil) {
		t.Fatal("a start that failed, or a look, gives no work away")
	}
	if !botpersona.IsYes("YES") {
		t.Fatal("IsYes")
	}
}

// A device that does not know the bot is at work sends as if it were free.
func TestAMessageSentAsNewJoinsTheWork(t *testing.T) {
	env, d := newTalkEnv(t, "CHAT\nalmost", "NO")
	chat, hold := env.bot.ChatSessionID, make(chan struct{})
	d.push(botTurnStep{reply: "Done.", hold: hold})
	if _, err := env.svc.StartTurnWithClientMessageID(context.Background(), chat, "Paint the shed", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	botWait(t, "the turn to run", func() bool { return env.svc.activeTurn(chat) != "" })
	running := env.svc.activeTurn(chat)
	res, err := env.svc.StartTurnWithClientMessageID(context.Background(), chat, "how is it going?", agentproto.TurnOptions{ClientMessageID: "m-2"})
	if err != nil || res.Queued != nil || res.TurnID != running {
		t.Fatalf("it went to turn %q, queued %v, %v; want turn %q", res.TurnID, res.Queued, err, running)
	}
	botWait(t, "the quick answer", func() bool { return len(sideReplies(env)) == 1 })
	if lines, wrote := env.svc.botTalkOf(chat); wrote != 2 {
		t.Fatalf("the user wrote twice, noted %d times: %q", wrote, lines)
	}
	close(hold)
	waitForSessionIdle(t, env.svc, chat)
}

// A hidden turn that only says again what the bot just said stays hidden.
func TestBotDoesNotRepeatItself(t *testing.T) {
	for _, c := range []struct{ again, status string }{
		{"The build is slow because the cache is off.", agentproto.BotReportQuiet},
		{"Turned the cache on, it takes 40 seconds now.", agentproto.BotReportMessage},
	} {
		env, d := newTalkEnv(t, "", "YES")
		d.push(botTurnStep{reply: "The build is slow because the cache is off, I'll fix it"})
		d.push(botTurnStep{reply: c.again})
		env.say(t, "Why is the build slow?")
		botWait(t, "the promise to be kept", func() bool { return len(env.events(agentproto.BotEventReport)) == 1 })
		if got := env.events(agentproto.BotEventReport)[0].Bot.Status; got != c.status {
			t.Errorf("%q ends as %s, want %s", c.again, got, c.status)
		}
	}
}

func TestBotReacts(t *testing.T) {
	env := newBotEnv(t, nil)
	if out, err := env.svc.HandleBotReact(env.bot.ChatSessionID, []byte(`{"emoji":" 🎉 "}`)); err != nil || string(out) != `{"emoji":"🎉"}` {
		t.Fatalf("%s, %v", out, err)
	}
	if _, err := env.svc.HandleBotReact(env.bot.ChatSessionID, []byte(`{"emoji":"nice"}`)); err == nil {
		t.Fatal("a word is no reaction")
	}
	if _, err := env.svc.HandleBotReact(env.work.ID, []byte(`{"emoji":"🎉"}`)); err == nil {
		t.Fatal("a session of the user's reacted")
	}
}
