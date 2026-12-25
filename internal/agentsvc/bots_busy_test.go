//go:build !ios && !android

package agentsvc

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/citation"
)

// atWork has the bot of env in a turn, which runs until the channel is closed.
func atWork(t *testing.T, env *botEnv, d *talkingDriver, prompt string) (chat string, hold chan struct{}) {
	t.Helper()
	chat, hold = env.bot.ChatSessionID, make(chan struct{})
	d.push(botTurnStep{reply: "Done.", hold: hold})
	if _, err := env.svc.StartTurnWithClientMessageID(context.Background(), chat, prompt, agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	botWait(t, "the turn to run", func() bool { return env.svc.activeTurn(chat) != "" })
	return chat, hold
}

func interject(t *testing.T, env *botEnv, text string) {
	t.Helper()
	chat := env.bot.ChatSessionID
	turnID := env.svc.activeTurn(chat)
	if _, got, steered, err := env.svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{SessionID: chat, Prompt: text}); err != nil || !steered || got != turnID {
		t.Fatalf("sent to %q, want %q, steered %v, %v", got, turnID, steered, err)
	}
}

func (d *botScriptDriver) steered() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.steers, "\n---\n")
}

func (e *botEnv) heldNow() int {
	e.svc.bots.mu.Lock()
	defer e.svc.bots.mu.Unlock()
	return len(e.svc.bots.meta.Held)
}

// shownMessages are the user's messages in the chat as an app opens it, where
// the engine's own history has the prompt and what took of the rest.
func shownMessages(env *botEnv, turnID string, took ...string) (texts, sources []string) {
	turn := agentproto.HydrateTurn{TurnID: turnID, Items: []agentproto.TurnItem{{ID: "prompt", Kind: "user", Text: "Paint the shed"}}}
	for _, text := range took {
		turn.Items = append(turn.Items, agentproto.TurnItem{ID: "native-" + text, Kind: "user", Phase: "steer", Text: text})
	}
	turn.Items = append(turn.Items, agentproto.TurnItem{ID: "reply", Kind: "assistant", Text: "Done.", CompletedAtMs: 1 << 50})
	for _, turn := range env.svc.overlayPersistedSchedulerEvents(env.bot.ChatSessionID, []agentproto.HydrateTurn{turn}) {
		for _, it := range turn.Items {
			if it.Kind == "user" {
				texts, sources = append(texts, it.Text), append(sources, it.Source)
			}
		}
	}
	return texts, sources
}

// Talk ends with the quick answer: the running turn never sees the message,
// the next one reads about it, once, also after a restart.
func TestTalkStaysOutOfTheWork(t *testing.T) {
	env, d := newTalkEnv(t, "CHAT\nstill at it, nearly there", "NO")
	chat, hold := atWork(t, env, d, "Paint the shed")
	step := agentproto.TurnItem{ID: "step", Kind: "command", Command: "buy paint", Status: "running"}
	env.svc.DispatchDriverSessionEvent(chat, agentproto.SessionEvent{Type: "item_started", SessionID: chat, TurnID: env.svc.activeTurn(chat), ItemID: step.ID, Item: &step})
	botWait(t, "the step", func() bool { steps, _ := env.svc.botTurnSoFar(chat, env.svc.activeTurn(chat)); return len(steps) == 1 })

	turnID := env.svc.activeTurn(chat)
	interject(t, env, "how is it going?")
	if texts, _ := shownMessages(env, turnID); !slices.Contains(texts, "how is it going?") {
		t.Fatalf("the chat shows %q before the answer is there", texts)
	}
	mustContain(t, "the question", <-d.asked, "User: Paint the shed", "- Step under way: buy paint", "What they just wrote:\nhow is it going?", "Who you are:\n# SOUL.md")
	botWait(t, "the quick answer", func() bool { return slices.Equal(sideReplies(env), []string{"still at it, nearly there"}) })
	botWait(t, "the message to be dealt with", func() bool { return env.heldNow() == 0 })
	if quote := env.events(agentproto.BotEventSideReply)[0].Bot.Quote; quote != "" {
		t.Fatalf("right below the message it quotes %q", quote)
	}
	if got := d.steered(); got != "" || d.stops != 0 {
		t.Fatalf("the turn was told %q, and stopped %d times", got, d.stops)
	}
	close(hold)
	waitForSessionIdle(t, env.svc, chat)
	if texts, sources := shownMessages(env, turnID); !slices.Equal(texts[len(texts)-1:], []string{"how is it going?"}) || sources[len(sources)-1] != agentproto.TurnItemSourceBotAside {
		t.Fatalf("the chat shows %q from %q", texts, sources)
	}

	block, _ := env.svc.botTurnBlock(env.chat(t))
	mustContain(t, "the next turn", block, "- They wrote: how is it going?\n  You answered: still at it, nearly there")
	env.say(t, "nice")
	waitForSessionIdle(t, env.svc, chat)
	botWait(t, "the bot to have heard of it", func() bool { return len(env.svc.botAsideNote(chat)) == 0 })
}

// What is for the work goes into the turn with the answer they have, or alone
// when there is none, and shows once in the chat.
func TestWorkGoesIntoTheTurn(t *testing.T) {
	for _, c := range []struct {
		name, answer string
		replies      []string
		told         string
	}{
		{"new work", "WORK\nI'll see what the fence needs", []string{"I'll see what the fence needs"}, botHeldGoOn + "\nThey have an answer from you already, so do not say it again: I'll see what the fence needs"},
		{"a change", "SAME\nblue it is", []string{"blue it is"}, "do not say it again: blue it is"},
		{"no answer", "no idea", nil, botSteerNote},
	} {
		t.Run(c.name, func(t *testing.T) {
			env, d := newTalkEnv(t, c.answer, "NO")
			chat, hold := atWork(t, env, d, "Paint the shed")
			turnID := env.svc.activeTurn(chat)
			interject(t, env, "in blue please")
			d.heard(t, "in blue please")
			mustContain(t, "what the turn hears", d.steered(), c.told, "\nin blue please")
			botWait(t, "the message to be dealt with", func() bool { return env.heldNow() == 0 })
			if got := sideReplies(env); !slices.Equal(got, c.replies) {
				t.Fatalf("the chat shows %q, want %q", got, c.replies)
			}
			close(hold)
			waitForSessionIdle(t, env.svc, chat)
			if note := env.svc.botAsideNote(chat); len(note) != 0 {
				t.Fatalf("the next turn hears again of %q", note)
			}
			// The engine's own copy of it is not shown, wherever the row comes from.
			own := agentproto.TurnItem{ID: env.svc.loadPersistedSchedulerEvents(chat)[0].ID, Kind: "user", Phase: "steer", Text: "in blue please"}
			copied := agentproto.TurnItem{ID: "native", Kind: "user", Phase: "steer", Text: WrapSchedulerContext(c.told) + "\n\nin blue please"}
			turns := env.svc.overlayPersistedSchedulerEvents(chat, []agentproto.HydrateTurn{{TurnID: turnID, Items: []agentproto.TurnItem{copied, own}}})
			if items := turns[0].Items; items[0].ID != own.ID || slices.ContainsFunc(items, func(it agentproto.TurnItem) bool { return it.ID == "native" }) {
				t.Fatalf("the chat shows %+v", items)
			}
			if texts, sources := shownMessages(env, turnID, "in blue please"); !slices.Equal(texts, []string{"Paint the shed", "in blue please"}) || sources[1] != "" {
				t.Fatalf("the chat shows %q from %q", texts, sources)
			}
		})
	}
}

// Messages are dealt with in the order they came, however long each takes.
func TestMessagesKeepTheirOrder(t *testing.T) {
	env, d := newTalkEnv(t, "SAME\nok", "NO")
	first := make(chan struct{})
	d.wait = func(prompt string) {
		if strings.HasSuffix(strings.TrimSpace(prompt), "make it blue") {
			<-first
		}
	}
	chat, hold := atWork(t, env, d, "Paint the shed")
	quoted := citation.Serialize(citation.Citation{Version: 1, EnvironmentID: "e", ThreadID: chat, MessageID: "m", Text: "red or green?", End: 13})
	if len(citation.Collect(quoted)) != 1 {
		t.Fatal("not a quote")
	}
	interject(t, env, quoted+" make it blue")
	interject(t, env, "no, red")
	botWait(t, "both to be asked about", func() bool { return len(d.asked) == 2 })
	if got := d.steered(); got != "" {
		t.Fatalf("the later one went first: %q", got)
	}
	close(first)
	d.heard(t, "no, red")
	if got := d.steered(); strings.Index(got, "make it blue") > strings.Index(got, "no, red") {
		t.Fatalf("the turn heard %q", got)
	}
	// The question has what they quoted, and nothing that came later.
	for range 2 {
		if asked := <-d.asked; strings.Contains(asked, "make it blue") && !strings.Contains(asked, "no, red") {
			mustContain(t, "the question", asked, "> red or green")
		} else if !strings.HasSuffix(strings.TrimSpace(asked), "no, red") {
			t.Fatalf("asked %q", asked)
		}
	}
	// Each answer came below other messages, so it quotes its own.
	var quotes []string
	for _, ev := range env.events(agentproto.BotEventSideReply) {
		quotes = append(quotes, ev.Bot.Quote)
	}
	if len(quotes) != 2 || !strings.HasSuffix(quotes[0], "make it blue") || quotes[1] != "no, red" {
		t.Fatalf("the answers quote %q", quotes)
	}
	close(hold)
	waitForSessionIdle(t, env.svc, chat)
}

// A message whose turn ends before it is sorted gets a hidden turn. One whose
// turn the user stopped does not start the work again.
func TestAMessageThatCameTooLate(t *testing.T) {
	for _, c := range []struct {
		name, status string
		prompts      int
	}{{"the turn ended", "", 2}, {"the user stopped it", "interrupted", 1}} {
		t.Run(c.name, func(t *testing.T) {
			env, d := newTalkEnv(t, "WORK\non it", "NO")
			d.hold = make(chan struct{})
			chat, hold := env.bot.ChatSessionID, make(chan struct{})
			d.push(botTurnStep{reply: "Done.", hold: hold, status: c.status})
			if _, err := env.svc.StartTurnWithClientMessageID(context.Background(), chat, "Paint the shed", agentproto.TurnOptions{}); err != nil {
				t.Fatal(err)
			}
			botWait(t, "the turn to run", func() bool { return env.svc.activeTurn(chat) != "" })
			interject(t, env, "and the fence")
			<-d.asked
			close(hold)
			waitForSessionIdle(t, env.svc, chat)
			close(d.hold)
			botWait(t, "the message to be dealt with", func() bool { return env.heldNow() == 0 && len(d.allPrompts()) == c.prompts })
			if c.prompts == 2 {
				mustContain(t, "the hidden turn", d.lastPrompt(), agentproto.TurnItemSourceBotFollowup, "and the fence", "on it")
			}
			waitForSessionIdle(t, env.svc, chat)
		})
	}
}

// A message that was being sorted when Kong stopped is not lost.
func TestAHeldMessageOutlivesARestart(t *testing.T) {
	stateDir := t.TempDir()
	env := newBotEnvAt(t, stateDir, "")
	env.bot = env.createBot(t, "Painter")
	d := &talkingDriver{botScriptDriver: env.driver, asked: make(chan string, 20), hold: make(chan struct{})}
	d.closing = sync.OnceFunc(func() { // the engine goes before the bots do, and what was asked fails
		close(d.hold)
		time.Sleep(30 * time.Millisecond)
	})
	env.svc.RegisterDriver(d)
	_, hold := atWork(t, env, d, "Paint the shed")
	interject(t, env, "and the fence")
	<-d.asked
	if err := env.svc.Close(); err != nil {
		t.Fatal(err)
	}
	close(hold)

	again := newBotEnvAt(t, stateDir, "")
	again.bot = env.bot
	again.tick()
	botWait(t, "the bot to take it up", func() bool { return len(again.driver.allPrompts()) == 1 && again.heldNow() == 0 })
	mustContain(t, "the hidden turn", again.driver.lastPrompt(), "Kong restarted while you were at work", "and the fence")
	again.tick()
	again.noPrompts(t, 1, "it was taken up once")
}
