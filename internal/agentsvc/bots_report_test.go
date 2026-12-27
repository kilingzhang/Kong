//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// How a routine's helper ends decides what the user sees: nothing when it
// decided so, its message marks the chat unread, and needs_you asks for them.
func TestBotRoutineReportsSetUnreadAndAttention(t *testing.T) {
	env := newBotEnv(t, nil)
	r := env.addRoutine(t, "Morning brief", schedule(agentproto.BotTrigger{TimeOfDay: "08:30"}))
	run := func(step botTurnStep, speaks bool) agentproto.BotView {
		t.Helper()
		n := len(env.detail(t, r.ID).Runs)
		reports := len(env.events(agentproto.BotEventReport))
		env.driver.push(step)
		if err := env.svc.TestBotRoutine(r.ID); err != nil {
			t.Fatalf("TestBotRoutine: %v", err)
		}
		env.waitRuns(t, r.ID, n+1)
		if speaks {
			botWait(t, "the message", func() bool { return len(env.events(agentproto.BotEventReport)) == reports+1 })
		}
		time.Sleep(30 * time.Millisecond)
		if got := len(env.events(agentproto.BotEventReport)) - reports; !speaks && got != 0 {
			t.Fatalf("a run that said nothing put %d messages in the chat", got)
		}
		return env.view(t, env.bot.ID)
	}
	nothing := &agentproto.BotSay{Decision: agentproto.BotSayNothing}
	v := run(botTurnStep{reply: "Nothing new.", say: nothing}, false)
	if v.UnreadCount != 0 || v.AttentionCount != 0 || v.State != agentproto.BotStateQuiet || v.LatestText != "" || env.chat(t).HasUnread {
		t.Fatalf("after a quiet run: %+v", v)
	}
	v = run(botTurnStep{reply: "**Two PRs** merged: 12 and 13."}, true)
	if v.UnreadCount != 1 || v.AttentionCount != 0 || v.LatestText != "Two PRs merged: 12 and 13." || !env.chat(t).HasUnread {
		t.Fatalf("after a message: %+v", v)
	}
	v = run(botTurnStep{reply: "Done.", say: &agentproto.BotSay{Decision: agentproto.BotSayNow, Text: "The release waits for your review.", NeedsYou: true}}, true)
	if v.UnreadCount != 2 || v.AttentionCount != 1 || v.State != agentproto.BotStateNeedsYou || v.LatestText != "The release waits for your review." {
		t.Fatalf("after needs_you: %+v", v)
	}
	// A later quiet run does not take away what still waits for the user.
	v = run(botTurnStep{reply: "Nothing new.", say: nothing}, false)
	if v.UnreadCount != 2 || v.AttentionCount != 1 || v.LatestText != "The release waits for your review." {
		t.Fatalf("after a later quiet run: %+v", v)
	}
	// A run that ends without deciding shows its last message, and one that failed says why.
	v = run(botTurnStep{reply: "CI is green again."}, true)
	if v.UnreadCount != 3 || v.LatestText != "CI is green again." {
		t.Fatalf("after a run that decided nothing: %+v", v)
	}
	v = run(botTurnStep{status: "failed", errText: "provider exploded\nstack"}, true)
	if v.UnreadCount != 4 || !strings.Contains(v.LatestText, "provider exploded") || strings.Contains(v.LatestText, "stack") {
		t.Fatalf("after a failed run: %+v", v)
	}
	if d := env.detail(t, r.ID); d.Runs[0].Status != agentproto.BotRunFailed || d.Runs[0].Error != "provider exploded" {
		t.Fatalf("the failed run = %+v", d.Runs[0])
	}

	ev := env.events(agentproto.BotEventReport)[1]
	if ev.Bot == nil || ev.Bot.Status != agentproto.BotReportNeedsYou || ev.Bot.Text != "The release waits for your review." ||
		ev.Bot.RoutineID != r.ID || ev.Bot.RoutineName != "Morning brief" || ev.TargetTurnID == "" || ev.Bot.SayingID == "" {
		t.Fatalf("event = %+v", ev)
	}

	if _, _, err := env.svc.MarkSessionRead(env.bot.ChatSessionID); err != nil {
		t.Fatalf("MarkSessionRead: %v", err)
	}
	if v := env.view(t, env.bot.ID); v.UnreadCount != 0 || v.AttentionCount != 0 || v.State != agentproto.BotStateQuiet || v.LatestText == "" {
		t.Fatalf("after reading the chat: %+v", v)
	}
}

// A message waiting for the user stays unread when another routine ended
// quietly after it.
func TestBotReportStaysUnreadBehindAQuietRun(t *testing.T) {
	env := newBotEnv(t, nil)
	first := env.addRoutine(t, "Morning brief", schedule(agentproto.BotTrigger{TimeOfDay: "08:30"}))
	second := env.addRoutine(t, "CI check", schedule(agentproto.BotTrigger{TimeOfDay: "08:30"}))
	env.driver.push(botTurnStep{say: &agentproto.BotSay{Decision: agentproto.BotSayNow, Text: "Release waits on you.", NeedsYou: true}})
	if err := env.svc.TestBotRoutine(first.ID); err != nil {
		t.Fatalf("TestBotRoutine: %v", err)
	}
	env.waitRuns(t, first.ID, 1)
	botWait(t, "the message", func() bool { return env.view(t, env.bot.ID).AttentionCount == 1 })
	env.driver.push(botTurnStep{reply: "Checked.", say: &agentproto.BotSay{Decision: agentproto.BotSayNothing}})
	if err := env.svc.TestBotRoutine(second.ID); err != nil {
		t.Fatalf("TestBotRoutine: %v", err)
	}
	env.waitRuns(t, second.ID, 1)
	time.Sleep(30 * time.Millisecond)
	v := env.view(t, env.bot.ID)
	if !env.chat(t).HasUnread || v.AttentionCount != 1 || v.State != agentproto.BotStateNeedsYou || v.LatestText != "Release waits on you." {
		t.Fatalf("after a quiet run behind it: %+v", v)
	}
}

func TestBotUserTurnsProduceNoReport(t *testing.T) {
	env := newBotEnv(t, nil)
	env.driver.push(botTurnStep{reply: "Sure, **noted**. See [`plan.md`](/tmp/plan.md), 2 * 3 and __init__."})
	env.say(t, "What needs me today?")
	botWait(t, "the reply in the roster", func() bool {
		return env.view(t, env.bot.ID).LatestText == "Sure, noted. See plan.md, 2 * 3 and __init__."
	})
	if n := len(env.events(agentproto.BotEventReport)); n != 0 {
		t.Fatalf("a user's turn produced %d reports", n)
	}
	if v := env.view(t, env.bot.ID); v.UnreadCount != 1 {
		t.Fatalf("after a user's turn: %+v, want the reply unread", v)
	}
	if _, err := env.svc.HandleBotSay(context.Background(), env.bot.ChatSessionID, json.RawMessage(`{"decision":"maybe"}`)); err == nil {
		t.Fatal("an invalid decision was accepted")
	}
	if _, err := env.svc.HandleBotSay(context.Background(), env.bot.ChatSessionID, json.RawMessage(`{"decision":"now"}`)); err == nil {
		t.Fatal("a message without words was accepted")
	}
	if _, err := env.svc.HandleBotSay(context.Background(), env.work.ID, json.RawMessage(`{"decision":"nothing"}`)); err == nil {
		t.Fatal("an ordinary session spoke as a bot")
	}
}
