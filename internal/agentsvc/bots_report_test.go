//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// How a routine's turn ends decides what the user sees: quiet hides it, a
// message marks the chat unread, and needs_you asks for them.
func TestBotRoutineReportsSetUnreadAndAttention(t *testing.T) {
	env := newBotEnv(t, nil)
	r := env.addRoutine(t, "Morning brief", schedule(agentproto.BotTrigger{TimeOfDay: "08:30"}))
	run := func(step botTurnStep) agentproto.BotView {
		t.Helper()
		n := len(env.detail(t, r.ID).Runs)
		reports := len(env.events(agentproto.BotEventReport))
		env.driver.push(step)
		if err := env.svc.TestBotRoutine(r.ID); err != nil {
			t.Fatalf("TestBotRoutine: %v", err)
		}
		env.waitRuns(t, r.ID, n+1)
		botWait(t, "the report", func() bool { return len(env.events(agentproto.BotEventReport)) == reports+1 })
		time.Sleep(20 * time.Millisecond)
		return env.view(t, env.bot.ID)
	}
	v := run(botTurnStep{reply: "Nothing new.", report: &agentproto.BotReport{Status: agentproto.BotReportQuiet}})
	if v.UnreadCount != 0 || v.AttentionCount != 0 || v.State != agentproto.BotStateQuiet || v.LatestText != "" || env.chat(t).HasUnread {
		t.Fatalf("after a quiet run: %+v", v)
	}
	v = run(botTurnStep{reply: "## Two PRs merged\n\n- #12\n- #13", report: &agentproto.BotReport{Status: agentproto.BotReportMessage}})
	if v.UnreadCount != 1 || v.AttentionCount != 0 || v.LatestText != "Two PRs merged" || !env.chat(t).HasUnread {
		t.Fatalf("after a message: %+v", v)
	}
	v = run(botTurnStep{reply: "Done.", report: &agentproto.BotReport{Status: agentproto.BotReportNeedsYou, Text: "The release waits for your review."}})
	if v.UnreadCount != 2 || v.AttentionCount != 1 || v.State != agentproto.BotStateNeedsYou || v.LatestText != "The release waits for your review." {
		t.Fatalf("after needs_you: %+v", v)
	}
	// A later quiet run does not take away what still waits for the user.
	v = run(botTurnStep{reply: "Nothing new.", report: &agentproto.BotReport{Status: agentproto.BotReportQuiet}})
	if v.UnreadCount != 2 || v.AttentionCount != 1 || v.LatestText != "The release waits for your review." {
		t.Fatalf("after a later quiet run: %+v", v)
	}
	// A run that ends without a report shows its last message, and one that failed says why.
	v = run(botTurnStep{reply: "CI is green again."})
	if v.UnreadCount != 3 || v.LatestText != "CI is green again." {
		t.Fatalf("after a run without a report: %+v", v)
	}
	v = run(botTurnStep{status: "failed", errText: "provider exploded\nstack"})
	if v.UnreadCount != 4 || v.LatestText != "provider exploded" {
		t.Fatalf("after a failed run: %+v", v)
	}
	if d := env.detail(t, r.ID); d.Runs[0].Status != agentproto.BotRunFailed || d.Runs[0].Error != "provider exploded" {
		t.Fatalf("the failed run = %+v", d.Runs[0])
	}

	ev := env.events(agentproto.BotEventReport)[2]
	if ev.Bot == nil || ev.Bot.Status != agentproto.BotReportNeedsYou || ev.Bot.Text != "The release waits for your review." ||
		ev.Bot.RoutineID != r.ID || ev.Bot.RoutineName != "Morning brief" || ev.TargetTurnID == "" {
		t.Fatalf("event = %+v", ev)
	}

	if _, _, err := env.svc.MarkSessionRead(env.bot.ChatSessionID); err != nil {
		t.Fatalf("MarkSessionRead: %v", err)
	}
	if v := env.view(t, env.bot.ID); v.UnreadCount != 0 || v.AttentionCount != 0 || v.State != agentproto.BotStateQuiet || v.LatestText == "" {
		t.Fatalf("after reading the chat: %+v", v)
	}
}

// A report waiting for the user stays unread when another routine ran behind it.
func TestBotReportStaysUnreadBehindAQueuedRun(t *testing.T) {
	env := newBotEnv(t, nil)
	first := env.addRoutine(t, "Morning brief", schedule(agentproto.BotTrigger{TimeOfDay: "08:30"}))
	second := env.addRoutine(t, "CI check", schedule(agentproto.BotTrigger{TimeOfDay: "08:30"}))
	hold := make(chan struct{})
	env.driver.push(botTurnStep{hold: hold, reply: "Release waits on you.", report: &agentproto.BotReport{Status: agentproto.BotReportNeedsYou}})
	env.driver.push(botTurnStep{reply: "Checked.", report: &agentproto.BotReport{Status: agentproto.BotReportQuiet}})
	for i, id := range []string{first.ID, second.ID} {
		if err := env.svc.TestBotRoutine(id); err != nil {
			t.Fatalf("TestBotRoutine: %v", err)
		}
		if i == 0 {
			botWait(t, "the first run", func() bool { return env.svc.TurnOrigin(env.bot.ChatSessionID) == TurnOriginRoutine })
		}
	}
	botWait(t, "the second run to queue", func() bool { return len(env.svc.PendingSystemEvents(env.bot.ChatSessionID)) == 1 })
	close(hold)
	env.waitRuns(t, second.ID, 1)
	v := env.view(t, env.bot.ID)
	if !env.chat(t).HasUnread || v.AttentionCount != 1 || v.State != agentproto.BotStateNeedsYou || v.LatestText != "Release waits on you." {
		t.Fatalf("after a queued quiet run: %+v", v)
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
	if err := env.svc.RecordBotReport(env.bot.ChatSessionID, json.RawMessage(`{"status":"maybe"}`)); err == nil {
		t.Fatal("an invalid report status was accepted")
	}
	if err := env.svc.RecordBotReport(env.work.ID, json.RawMessage(`{"status":"quiet"}`)); err == nil {
		t.Fatal("an ordinary session reported")
	}
}

func TestBotUsageBySource(t *testing.T) {
	env := newBotEnv(t, nil)
	r := env.addRoutine(t, "Morning brief", schedule(agentproto.BotTrigger{TimeOfDay: "08:30"}))
	env.driver.push(botTurnStep{reply: "Hi.", tokens: 300})
	env.say(t, "Hi")
	env.driver.push(botTurnStep{reply: "Brief.", tokens: 1200})
	if err := env.svc.TestBotRoutine(r.ID); err != nil {
		t.Fatalf("TestBotRoutine: %v", err)
	}
	env.waitRuns(t, r.ID, 1)
	env.clock.Advance(24 * time.Hour)
	env.driver.push(botTurnStep{reply: "Hi.", tokens: 50})
	env.say(t, "Hi again")
	env.svc.addBotUsage(env.bot.ID, agentproto.BotUsageWork, 7)
	rows := func(days int) string {
		var sb strings.Builder
		for _, row := range env.svc.BotUsage(agentproto.BotUsageInput{Days: days}).Rows {
			raw, _ := json.Marshal(row.Tokens)
			sb.WriteString(row.Day + " " + row.Source + " " + string(raw) + "\n")
		}
		return sb.String()
	}
	today := "2026-12-15 chat 50\n2026-12-15 work 7\n"
	want := "2026-12-14 chat 300\n2026-12-14 routine 1200\n" + today
	botWait(t, "the usage of all turns", func() bool { return rows(7) == want })
	if got := rows(1); got != today {
		t.Fatalf("one day = %q", got)
	}
	if days := env.svc.BotUsage(agentproto.BotUsageInput{}).Days; len(days) != 7 || days[6] != "2026-12-15" {
		t.Fatalf("days = %v", days)
	}
	// Old days go.
	env.clock.Advance(40 * 24 * time.Hour)
	env.svc.addBotUsage(env.bot.ID, agentproto.BotUsageWork, 1)
	env.svc.bots.mu.Lock()
	n := len(env.svc.bots.meta.Usage[env.bot.ID])
	env.svc.bots.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d days kept, want the old ones gone", n)
	}
}
