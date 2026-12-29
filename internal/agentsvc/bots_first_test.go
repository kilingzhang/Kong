//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// sendsFree sends a message to a bot that is free, as an app does.
func sendsFree(t *testing.T, env *botEnv, text string) agentproto.EnqueueTurnResult {
	t.Helper()
	res, err := env.svc.StartTurnWithClientMessageID(context.Background(), env.bot.ChatSessionID, text, agentproto.TurnOptions{ClientMessageID: "m-" + text})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// Light talk ends with the quick answer. No turn starts, and the next one
// reads about it.
func TestLightTalkStartsNoTurn(t *testing.T) {
	env, d := newTalkEnv(t, "CHAT\nright here, what's up?", "NO")
	chat := env.bot.ChatSessionID
	env.say(t, "Paint the shed")
	<-d.asked // whether that reply promised something
	env.svc.bots.mu.Lock()
	last := env.svc.bots.meta.LastTurns[chat]
	env.svc.bots.mu.Unlock()

	res := sendsFree(t, env, "you there?")
	if res.TurnID != last || last == "" || !res.Replayed || res.Queued != nil || res.Session.Status == "running" {
		t.Fatalf("the app hears %+v, want the last turn %q", res, last)
	}
	mustContain(t, "the question", <-d.asked, "They just sent you a message", "Who you are:\n# SOUL.md", "What they just wrote:\nyou there?")
	if got := sideReplies(env); !slices.Equal(got, []string{"right here, what's up?"}) {
		t.Fatalf("the chat shows %q", got)
	}
	env.noPrompts(t, 1, "light talk")
	if texts, sources := shownMessages(env, last); !slices.Equal(texts, []string{"Paint the shed", "you there?"}) || sources[1] != agentproto.TurnItemSourceBotAside {
		t.Fatalf("the chat shows %q from %q", texts, sources)
	}
	// Sent again after a lost reply, it is still one message.
	if again := sendsFree(t, env, "you there?"); !again.Replayed || len(sideReplies(env)) != 1 {
		t.Fatalf("sent twice it shows %q", sideReplies(env))
	}
	block, _ := env.svc.botTurnBlock(env.chat(t))
	mustContain(t, "the next turn", block, "- They wrote: you there?\n  You answered: right here, what's up?")
}

// Anything else has a first word at once and a turn that knows it. Without a
// usable first word the turn answers alone.
func TestWorkHasAFirstWord(t *testing.T) {
	for _, c := range []struct {
		name, answer string
		said         []string
	}{
		{"work", "WORK\nlet me see what the fence needs", []string{"let me see what the fence needs"}},
		{"nothing usable", "hm", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			env, d := newTalkEnv(t, c.answer, "NO")
			env.say(t, "Paint the shed")
			res := sendsFree(t, env, "And the fence?")
			env.waitPrompts(t, 2)
			if res.Replayed || !res.Dispatched || !strings.Contains(d.lastPrompt(), "And the fence?") {
				t.Fatalf("the app hears %+v, the bot %q", res, d.lastPrompt())
			}
			if got := sideReplies(env); !slices.Equal(got, c.said) {
				t.Fatalf("the chat shows %q, want %q", got, c.said)
			}
			if knows := strings.Contains(d.told(), botAnsweredFirst); knows != (c.said != nil) {
				t.Fatalf("the turn was told %q", d.told())
			}
			if c.said != nil && env.events(agentproto.BotEventSideReply)[0].TargetTurnID != res.TurnID {
				t.Fatal("the first word is not in the turn of its message")
			}
		})
	}
}

// What has no quick answer: the first message, one with a command, and one
// after so much talk that the bot has to hear of it.
func TestWhatTheBotAnswersItself(t *testing.T) {
	env, d := newTalkEnv(t, "CHAT\nhi", "NO")
	d.asked = make(chan string, 5*maxBotAsides) // nobody reads them here
	sendsFree(t, env, "hello")
	env.waitPrompts(t, 1)
	botWait(t, "the first turn on record", func() bool {
		_, ok := env.svc.answersFirst(env.chat(t), "hi", agentproto.TurnOptions{})
		return ok
	})
	chat := env.chat(t)
	if _, ok := env.svc.answersFirst(chat, "/compact", agentproto.TurnOptions{}); ok {
		t.Fatal("a command is no talk")
	}
	if _, ok := env.svc.answersFirst(chat, "look", agentproto.TurnOptions{Attachments: []string{"a.png"}}); ok {
		t.Fatal("the small model sees no files")
	}
	for i := range maxBotAsides {
		sendsFree(t, env, fmt.Sprint("hi ", i))
	}
	if got := len(sideReplies(env)); got != maxBotAsides {
		t.Fatalf("%d quick answers, want %d", got, maxBotAsides)
	}
	lastTurn := func() string {
		env.svc.bots.mu.Lock()
		defer env.svc.bots.mu.Unlock()
		return env.svc.bots.meta.LastTurns[chat.ID]
	}
	first := lastTurn()
	sendsFree(t, env, "still there?")
	env.waitPrompts(t, 2)
	botWait(t, "the second turn on record", func() bool { return lastTurn() != first })
	if got := len(sideReplies(env)); got != maxBotAsides {
		t.Fatal("the bot never hears of the talk")
	}
	if err := env.svc.NewBotChat(context.Background(), env.bot.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := env.svc.answersFirst(env.chat(t), "hello", agentproto.TurnOptions{}); ok {
		t.Fatal("a new chat starts with the bot itself")
	}
}

// After a restart the quick answer still knows what was said.
func TestQuickAnswerKnowsTheTalkFromBefore(t *testing.T) {
	env, _ := newTalkEnv(t, "CHAT\nyes", "NO")
	env.svc.keepBotTalk(env.bot.ID, kongdb.BotTalkUser, "Red or blue?")
	env.svc.keepBotTalk(env.bot.ID, "", "Blue.")
	env.svc.noteBotTalk(env.bot.ChatSessionID, botTalkUser, "sure?")
	lines, wrote := env.svc.botTalkOf(env.bot.ChatSessionID)
	if want := []string{"User: Red or blue?", env.bot.Name + ": Blue.", "User: sure?"}; !slices.Equal(lines, want) || wrote != 1 {
		t.Fatalf("it knows %q, want %q", lines, want)
	}
}

func TestTalkBefore(t *testing.T) {
	lines := []string{"User: a", "Bot: b", "User: a", "User: c", "Bot: d"}
	if got := talkBefore(lines, "User: a"); !slices.Equal(got, []string{"User: a", "Bot: b", "Bot: d"}) {
		t.Fatalf("%q", got)
	}
	if got := talkBefore(lines, "User: x"); !slices.Equal(got, lines) {
		t.Fatalf("%q", got)
	}
}

// Talk beside the turns does not push other events out, nor they it.
func TestTalkIsKeptApartFromEvents(t *testing.T) {
	var recs []persistedSchedulerEvent
	add := func(kind string, n int) {
		for i := range n {
			recs = append(recs, persistedSchedulerEvent{ID: fmt.Sprint(kind, i), Meta: agentproto.SchedulerEventMeta{EventKind: kind}})
		}
	}
	add(agentproto.BotEventHeld, maxPersistedTalk+1)
	add(agentproto.BotEventReport, maxPersistedSchedulerEventsPerSession+1)
	got := boundSchedulerEventHistory(recs)
	if len(got) != maxPersistedTalk+maxPersistedSchedulerEventsPerSession || got[0].ID != agentproto.BotEventHeld+"1" || got[maxPersistedTalk].ID != agentproto.BotEventReport+"1" {
		t.Fatalf("%d kept, from %q", len(got), got[0].ID)
	}
}
