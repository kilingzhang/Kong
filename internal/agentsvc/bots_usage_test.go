//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// usageRows lists the usage of the last days, a line for each owner and day.
func usageRows(env *botEnv, days int) string {
	var sb strings.Builder
	for _, r := range env.svc.BotUsage(agentproto.BotUsageInput{Days: days}).Rows {
		fmt.Fprintf(&sb, "%s %s %s calls=%d tokens=%d\n", r.Day, r.Kind, r.OwnerName, r.Calls, r.Tokens)
	}
	return sb.String()
}

func TestBotUsageHasAnOwner(t *testing.T) {
	env := newBotEnv(t, nil)
	r := env.addRoutine(t, "Morning brief", schedule(agentproto.BotTrigger{TimeOfDay: "08:30"}))
	env.driver.push(botTurnStep{reply: "Hi.", tokens: 300})
	env.say(t, "Hi")
	env.driver.push(botTurnStep{reply: "Brief.", tokens: 1200})
	if err := env.svc.TestBotRoutine(r.ID); err != nil {
		t.Fatalf("TestBotRoutine: %v", err)
	}
	env.waitRuns(t, r.ID, 1)
	// The next day, but before the routine is due again: it would take the reply.
	env.clock.Advance(16 * time.Hour)
	env.driver.push(botTurnStep{reply: "Hi.", tokens: 50})
	env.say(t, "Hi again")
	env.svc.addBotUsage(env.bot.ID, agentproto.BotUsageWork, "", agentproto.ModelUse{Calls: 3, Tokens: 7})
	env.svc.addBotUsage(env.bot.ID, agentproto.BotUsageWork, "", agentproto.ModelUse{Calls: 2, Tokens: 5})
	today := "2026-12-15 talk  calls=1 tokens=50\n2026-12-15 work  calls=5 tokens=12\n"
	want := "2026-12-14 routine Morning brief calls=1 tokens=1200\n2026-12-14 talk  calls=1 tokens=300\n" + today
	botWait(t, "the usage of all turns", func() bool { return usageRows(env, 7) == want })
	if got := usageRows(env, 1); got != today {
		t.Fatalf("one day = %q", got)
	}
	if days := env.svc.BotUsage(agentproto.BotUsageInput{}).Days; len(days) != 7 || days[6] != "2026-12-15" {
		t.Fatalf("days = %v", days)
	}
	// Old days go, and a deleted bot's count with it.
	env.clock.Advance((botUsageKeepDays + 5) * 24 * time.Hour)
	env.svc.addBotUsage(env.bot.ID, agentproto.BotUsageWork, "", agentproto.ModelUse{Tokens: 1})
	if rows := env.svc.BotUsage(agentproto.BotUsageInput{Days: botUsageKeepDays}).Rows; len(rows) != 1 {
		t.Fatalf("%d rows kept, want the old ones gone: %+v", len(rows), rows)
	}
	if err := env.svc.DeleteBot(context.Background(), env.bot.ID); err != nil {
		t.Fatal(err)
	}
	if rows := env.svc.BotUsage(agentproto.BotUsageInput{Days: 7}).Rows; len(rows) != 0 {
		t.Fatalf("a deleted bot kept its usage: %+v", rows)
	}
}

// After a restart an engine repeats the usage its conversation had before.
// That sets the totals of the first turn and adds nothing to it; the numbers
// are the ones of the live run that showed the last call counted twice.
func TestReplayedUsageIsNotCountedAgain(t *testing.T) {
	env := newBotEnv(t, nil)
	sid := env.work.ID
	if _, _, err := env.svc.store.UpdateSession(sid, func(s *agentproto.Session) { s.SetActiveNativeThreadID("thr-resumed") }); err != nil {
		t.Fatal(err)
	}
	// Kong has just started, so it knows nothing of the conversation.
	env.svc.beginTurnTracking(sid, "Look after them.", agentproto.ExecutionProfile{}, false, false)
	env.svc.SyncCodexTokenUsage("thr-resumed", agentproto.TokenUsageSnapshot{TotalTokens: 380_001, InputTokens: 378_000, OutputTokens: 2_001, LastTurnTotalTokens: 26_789, LastInputTokens: 26_766, LastOutputTokens: 23})
	env.svc.RecordCodexTokenUsage("thr-resumed", "", agentproto.TokenUsageSnapshot{TotalTokens: 407_598, InputTokens: 405_558, OutputTokens: 2_040, LastTurnTotalTokens: 27_597, LastInputTokens: 27_558, LastOutputTokens: 39})
	env.svc.RecordCodexTokenUsage("thr-resumed", "", agentproto.TokenUsageSnapshot{TotalTokens: 435_252, InputTokens: 433_194, OutputTokens: 2_058, LastTurnTotalTokens: 27_654, LastInputTokens: 27_636, LastOutputTokens: 18})
	env.svc.sched.schedMu.Lock()
	tr := env.svc.sched.turnTrackBySess[sid]
	env.svc.sched.schedMu.Unlock()
	if tr == nil {
		t.Fatal("the turn is not tracked")
	}
	got := tr.use.total(env.svc.sessionTokenUsage(sid))
	if want := (agentproto.ModelUse{Calls: 2, Tokens: 55_251, Input: 55_194, Output: 57}); got != want {
		t.Fatalf("the turn used %+v, want %+v", got, want)
	}
}

// A single question beside the conversation is counted under the clerk.
func TestBotUsageCountsSmallQuestions(t *testing.T) {
	env, d := newTalkEnv(t, "fine", "no")
	d.use = agentproto.ModelUse{Calls: 1, Tokens: 4321, Input: 4000, Cached: 3000, Output: 321}
	if _, err := env.svc.askSmall(env.chat(t), "How are things?"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.askSmall(env.chat(t), "And now?"); err != nil {
		t.Fatal(err)
	}
	rows := env.svc.BotUsage(agentproto.BotUsageInput{Days: 1}).Rows
	if len(rows) != 1 || rows[0].Kind != agentproto.BotUsageClerk || rows[0].Calls != 2 || rows[0].Tokens != 8642 || rows[0].Cached != 6000 || rows[0].Output != 642 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestTurnUseCount(t *testing.T) {
	snap := func(total, in, cached, out, lastTotal, lastIn, lastCached, lastOut int64) agentproto.TokenUsageSnapshot {
		return agentproto.TokenUsageSnapshot{
			TotalTokens: total, InputTokens: in, CachedInputTokens: cached, OutputTokens: out,
			LastTurnTotalTokens: lastTotal, LastInputTokens: lastIn, LastCachedInputTokens: lastCached, LastOutputTokens: lastOut,
		}
	}
	t.Run("running totals from before the turn", func(t *testing.T) {
		var c turnUseCount
		c.begin(snap(1000, 900, 500, 100, 0, 0, 0, 0), true)
		// Three calls, each of which carries the whole conversation again.
		c.step(StepEvent{TotalTokens: 1100}, snap(2100, 1900, 1400, 200, 1100, 1000, 900, 100), true)
		c.step(StepEvent{TotalTokens: 1300}, snap(3400, 3100, 2500, 300, 1300, 1200, 1100, 100), true)
		c.step(StepEvent{TotalTokens: 1500}, snap(4900, 4500, 3800, 400, 1500, 1400, 1300, 100), true)
		got := c.total(snap(4900, 4500, 3800, 400, 1500, 1400, 1300, 100), true)
		if want := (agentproto.ModelUse{Calls: 3, Tokens: 3900, Input: 3600, Cached: 3300, Output: 300}); got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
	t.Run("nothing known before the turn", func(t *testing.T) {
		var c turnUseCount
		c.begin(agentproto.TokenUsageSnapshot{}, false)
		c.step(StepEvent{TotalTokens: 1100}, snap(2100, 1900, 1400, 200, 1100, 1000, 900, 100), true)
		c.step(StepEvent{TotalTokens: 1300}, snap(3400, 3100, 2500, 300, 1300, 1200, 1100, 100), true)
		got := c.total(snap(3400, 3100, 2500, 300, 1300, 1200, 1100, 100), true)
		if want := (agentproto.ModelUse{Calls: 2, Tokens: 2400, Input: 2200, Cached: 2000, Output: 200}); got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
	t.Run("an engine without totals", func(t *testing.T) {
		var c turnUseCount
		c.step(StepEvent{TokensDelta: 300}, agentproto.TokenUsageSnapshot{}, false)
		c.step(StepEvent{TokensDelta: 200}, agentproto.TokenUsageSnapshot{}, false)
		if got := c.total(agentproto.TokenUsageSnapshot{}, false); got != (agentproto.ModelUse{Calls: 2, Tokens: 500}) {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("the conversation began again", func(t *testing.T) {
		var c turnUseCount
		c.begin(snap(90_000, 80_000, 70_000, 10_000, 0, 0, 0, 0), true)
		c.step(StepEvent{TotalTokens: 5000}, snap(5000, 4800, 0, 200, 5000, 4800, 0, 200), true)
		if got := c.total(snap(5000, 4800, 0, 200, 5000, 4800, 0, 200), true); got.Tokens != 5000 || got.Input != 4800 {
			t.Fatalf("got %+v", got)
		}
	})
}

var rolloutsWritten int

// writeRollout writes a record of a Codex conversation as Codex does.
func writeRollout(t *testing.T, dir, id, parent string, review bool, totals ...int64) string {
	t.Helper()
	source := `"vscode"`
	switch {
	case review:
		source = `{"subagent":{"other":"guardian"}}`
	case parent != "":
		source = fmt.Sprintf(`{"subagent":{"thread_spawn":{"parent_thread_id":%q,"depth":1}}}`, parent)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, `{"type":"session_meta","payload":{"id":%q,"parent_thread_id":%q,"source":%s,"base_instructions":{"text":%q}}}`+"\n", id, parent, source, strings.Repeat("rules ", 2000))
	for _, total := range totals {
		sb.WriteString(`{"type":"response_item","payload":{"type":"message"}}` + "\n")
		sb.WriteString(`{"type":"event_msg","payload":{"type":"token_count","info":null}}` + "\n")
		ev, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "token_count", "info": map[string]any{
			"total_token_usage": map[string]int64{"input_tokens": total - 10, "cached_input_tokens": total / 2, "output_tokens": 10, "total_tokens": total},
		}}})
		sb.Write(append(ev, '\n'))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Codex names a record after the moment its conversation began.
	rolloutsWritten++
	file := filepath.Join(dir, fmt.Sprintf("rollout-2026-12-14T09-00-%02d-%s.jsonl", rolloutsWritten, id))
	if old, _ := filepath.Glob(filepath.Join(dir, "rollout-*-"+id+".jsonl")); len(old) > 0 {
		file = old[0] // the same conversation goes on
	}
	if err := os.WriteFile(file, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

// The engine's reviews of a bot's commands are counted from the engine's own
// records, each token once.
func TestBotUsageCountsCommandReviews(t *testing.T) {
	env := newBotEnv(t, nil)
	root := t.TempDir()
	day := filepath.Join(root, "2026", "12", "14")
	writeRollout(t, day, "chat-thread", "", false, 9000)
	review := writeRollout(t, day, "review-1", "chat-thread", true, 1000, 2500)
	writeRollout(t, day, "review-other", "another-thread", true, 7000)
	if h := readCodexRolloutHead(review); h.id != "review-1" || h.parent != "chat-thread" || h.kind != botReviewKind {
		t.Fatalf("head = %+v", h)
	}
	if got := codexSessionsDir(review); got != root {
		t.Fatalf("sessions dir = %q, want %q", got, root)
	}
	now := env.clock.Now()
	count := func() { env.svc.countBotSides(env.bot.ID, "chat-thread", root, now, agentproto.BotUsageWork, "") }
	count()
	count() // nothing new
	if got, want := usageRows(env, 1), "2026-12-14 review  calls=2 tokens=2500\n"; got != want {
		t.Fatalf("usage = %q, want %q", got, want)
	}
	// The same review conversation goes on, and a second one begins.
	writeRollout(t, day, "review-1", "chat-thread", true, 1000, 2500, 4000)
	writeRollout(t, day, "review-2", "chat-thread", true, 600)
	count()
	if got, want := usageRows(env, 1), "2026-12-14 review  calls=4 tokens=4600\n"; got != want {
		t.Fatalf("usage = %q, want %q", got, want)
	}
}

// A side conversation that began before Kong counted anything has used
// tokens on days Kong has no row for. Those are not put on today: it is
// counted from where it stands. One that began later counts in full.
func TestSideConversationsFromBeforeCountingStartWhereTheyStand(t *testing.T) {
	env := newBotEnv(t, nil)
	root := t.TempDir()
	day := filepath.Join(root, "2026", "12", "14")
	writeRollout(t, day, "chat-thread", "", false, 9000)
	began := func(file string, at time.Time) {
		t.Helper()
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		// Codex writes the moment a conversation began at the head of its record.
		stamped := fmt.Sprintf(`{"timestamp":%q,`, at.UTC().Format(time.RFC3339Nano)) + string(raw)[1:]
		if err := os.WriteFile(file, []byte(stamped), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	since, err := env.svc.db.BotUsageSinceMs()
	if err != nil || since == 0 {
		t.Fatalf("counting began at %d, %v", since, err)
	}
	old := time.UnixMilli(since).Add(-48 * time.Hour)
	began(writeRollout(t, day, "review-old", "chat-thread", true, 3000, 5000), old)
	now := env.clock.Now()
	count := func() { env.svc.countBotSides(env.bot.ID, "chat-thread", root, now, agentproto.BotUsageWork, "") }
	count()
	if got := usageRows(env, 1); got != "" {
		t.Fatalf("what was used before counting began was counted: %q", got)
	}
	// It goes on, and one begins after Kong counts.
	began(writeRollout(t, day, "review-old", "chat-thread", true, 3000, 5000, 6500), old)
	began(writeRollout(t, day, "review-new", "chat-thread", true, 800), time.UnixMilli(since).Add(time.Hour))
	count()
	if got, want := usageRows(env, 1), "2026-12-14 review  calls=2 tokens=2300\n"; got != want {
		t.Fatalf("usage = %q, want %q", got, want)
	}
}

// The sub-agents an engine starts itself are conversations Kong does not own
// either. What they use counts for whoever the session works for, and what
// their own reviews and sub-agents use counts too, each token once.
func TestBotUsageCountsTheEnginesSubAgents(t *testing.T) {
	env := newBotEnv(t, nil)
	root := t.TempDir()
	day := filepath.Join(root, "2026", "12", "14")
	writeRollout(t, day, "helper-thread", "", false, 9000)
	writeRollout(t, day, "sub-1", "helper-thread", false, 3000, 5000)
	writeRollout(t, day, "sub-of-sub", "sub-1", false, 700)
	writeRollout(t, day, "review-of-sub", "sub-1", true, 400)
	writeRollout(t, day, "sub-other", "another-thread", false, 8000)
	now := env.clock.Now()
	count := func() { env.svc.countBotSides(env.bot.ID, "helper-thread", root, now, agentproto.BotUsageWork, "") }
	count()
	count() // nothing new
	want := "2026-12-14 review  calls=1 tokens=400\n2026-12-14 work  calls=3 tokens=5700\n"
	if got := usageRows(env, 1); got != want {
		t.Fatalf("usage = %q, want %q", got, want)
	}
	writeRollout(t, day, "sub-1", "helper-thread", false, 3000, 5000, 6000)
	count()
	want = "2026-12-14 review  calls=1 tokens=400\n2026-12-14 work  calls=4 tokens=6700\n"
	if got := usageRows(env, 1); got != want {
		t.Fatalf("usage = %q, want %q", got, want)
	}
}

// What an older Kong counted beside the bots moves to the owners of today.
func TestOldBotUsageMoves(t *testing.T) {
	dir := t.TempDir()
	env := newBotEnvAt(t, dir, "")
	b := env.createBot(t, "Watcher")
	old := fmt.Sprintf(`{"usage_by_source":{%q:{"2026-12-13":{"chat":100,"check_in":20},"2026-12-14":{"routine":3000,"work":40}}}}`, b.ID)
	env.svc.moveOldBotUsage(old)
	want := "2026-12-13 on_its_own  calls=1 tokens=20\n2026-12-13 talk  calls=1 tokens=100\n2026-12-14 routine  calls=1 tokens=3000\n2026-12-14 work  calls=1 tokens=40\n"
	if got := usageRows(env, 7); got != want {
		t.Fatalf("usage = %q, want %q", got, want)
	}
}

// A conversation that belongs to no session keeps its usage until whoever
// asked takes it, once.
func TestLooseThreadUse(t *testing.T) {
	env := newBotEnv(t, nil)
	env.svc.RecordCodexTokenUsage("loose-1", "", agentproto.TokenUsageSnapshot{TotalTokens: 700, InputTokens: 650, CachedInputTokens: 100, OutputTokens: 50})
	env.svc.RecordCodexTokenUsage("loose-1", "", agentproto.TokenUsageSnapshot{TotalTokens: 1500, InputTokens: 1400, CachedInputTokens: 800, OutputTokens: 100})
	if got, want := env.svc.TakeThreadUse("loose-1"), (agentproto.ModelUse{Calls: 2, Tokens: 1500, Input: 1400, Cached: 800, Output: 100}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if got := env.svc.TakeThreadUse("loose-1"); got != (agentproto.ModelUse{}) {
		t.Fatalf("taken twice: %+v", got)
	}
	for i := range looseThreadsKept + 10 {
		env.svc.RecordCodexTokenUsage(fmt.Sprintf("many-%d", i), "", agentproto.TokenUsageSnapshot{TotalTokens: 1})
	}
	if got := env.svc.TakeThreadUse("many-0"); got.Tokens != 0 {
		t.Fatalf("the oldest was kept: %+v", got)
	}
	if got := env.svc.TakeThreadUse(fmt.Sprintf("many-%d", looseThreadsKept+9)); got.Tokens != 1 {
		t.Fatalf("the newest was dropped: %+v", got)
	}
}
