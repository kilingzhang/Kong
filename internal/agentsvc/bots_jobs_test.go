//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func (e *botEnv) milestone(t *testing.T, work, text string) string {
	t.Helper()
	out, err := e.svc.HandleBotProgress(work, json.RawMessage(`{"text":"`+text+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// A job texts the user at most three milestones, minutes apart, and what it has
// to say waits while the bot is in a turn.
func TestJobTextsMilestones(t *testing.T) {
	e := newCardEnv(t)
	var later atomic.Int64
	e.svc.now = func() time.Time { return time.Now().Add(time.Duration(later.Load())) }
	endTurn := e.begin(t, "Find me a flat")
	work, endWork := e.startWork(t, "Flat hunt")
	if got := e.milestone(t, work, "Two fit so far"); got != `{"sent":true}` {
		t.Fatalf("the first milestone = %s", got)
	}
	time.Sleep(40 * time.Millisecond)
	if n := e.posts(); n != 0 {
		t.Fatal("a milestone came in the middle of the bot's turn")
	}
	endTurn()
	if got := e.posted(t, "Two fit so far"); got.Quote != "Find me a flat" {
		t.Fatalf("it quotes %q", got.Quote)
	}
	if got := e.milestone(t, work, "Three"); !strings.Contains(got, `"sent":false`) {
		t.Fatalf("right after it = %s", got)
	}
	for _, text := range []string{"Three now", "Four now"} {
		later.Add(int64(botMilestoneGap))
		e.milestone(t, work, text)
		e.posted(t, text)
	}
	later.Add(int64(botMilestoneGap))
	if got := e.milestone(t, work, "Five now"); !strings.Contains(got, `"sent":false`) {
		t.Fatalf("the fourth = %s", got)
	}
	if _, err := e.svc.HandleBotProgress(e.bot.ChatSessionID, json.RawMessage(`{"text":"hi"}`)); err == nil {
		t.Fatal("the bot's own chat can text milestones")
	}
	endWork()
	e.posted(t, "Flat hunt is ready.")
}

// How a job ends decides what the user hears: a quiet one nothing, a failed one
// a sentence, one that a restart cut off as well, one that was stopped nothing.
func TestJobEndings(t *testing.T) {
	env := newBotEnv(t, nil)
	chat := env.bot.ChatSessionID
	end := func(status, summary string, lost bool) {
		env.svc.wakeWithEndedWork(agentproto.WorkEnded{Home: chat, SessionID: "work", Title: "Backup", Status: status, Summary: summary, Lost: lost})
	}
	end("completed", "Nothing new.\n\n(no output)", false)
	end("interrupted", "half of it", false)
	if n := env.posts(); n != 0 {
		t.Fatalf("%d messages about nothing", n)
	}
	end("completed", "## Result\n\nAll 40 files are safe.\n\nOne is empty.", false)
	env.posted(t, "All 40 files are safe.\n\nOne is empty.")
	end("failed", "disk full\nstack trace", false)
	env.posted(t, "I couldn't finish “Backup”: disk full")
	end("failed", "", false)
	env.posted(t, "I couldn't finish “Backup”: something went wrong")
	end("interrupted", "Child session was interrupted", true)
	env.posted(t, "I couldn't finish “Backup”: Kong restarted in the middle of it")

	today, err := env.svc.BotToday(agentproto.BotTodayInput{ID: env.bot.ID})
	if err != nil || len(today.Quiet) != 1 || len(today.Done) != 1 || len(today.Waiting) != 3 {
		t.Fatalf("today = %+v, %v", today, err)
	}
}

// What waits for the end of a turn survives a restart, and a milestone that
// waits is dropped once the job is done.
func TestJobPostsWait(t *testing.T) {
	env, d := newTalkEnv(t, "CHAT\nyes", "NO")
	chat, hold := atWork(t, env, d, "Paint the shed")
	env.svc.noteBotJob(env.chat(t), "work", nil)
	env.svc.tellMilestone(agentproto.WorkProgress{Home: chat, SessionID: "work", Text: "Halfway"})
	env.svc.wakeWithEndedWork(agentproto.WorkEnded{Home: chat, SessionID: "work", Title: "Fence", Status: "completed", Summary: "The fence stands."})
	m := env.svc.bots
	m.mu.Lock()
	waiting := slices.Clone(m.meta.Posts[chat])
	raw, _ := json.Marshal(m.meta)
	m.mu.Unlock()
	if len(waiting) != 1 || waiting[0].Text != "The fence stands." || waiting[0].Quote != "Paint the shed" || !strings.Contains(string(raw), "The fence stands.") {
		t.Fatalf("waiting = %+v", waiting)
	}
	close(hold)
	env.posted(t, "The fence stands.")
	if n := env.posts(); n != 1 {
		t.Fatalf("the chat has %d messages of the job", n)
	}
}

// A job is told how to work, where the conversation is, and that its last
// message goes to the user. A session the bot's chat did not start is not.
func TestJobIsToldWhereItComesFrom(t *testing.T) {
	e := newCardEnv(t)
	e.begin(t, "I like blue")()
	// What the bot said is kept a moment after its turn is over.
	botWait(t, "the reply to be kept", func() bool { return strings.Contains(e.svc.botTalkText(e.bot.Bot), "Done.") })
	endTurn := e.begin(t, "Paint it the usual way")
	work, endWork := e.startWork(t, "Paint")
	defer endTurn()
	defer endWork()
	file := e.svc.botTalkFile(work)
	sess, _, _ := e.svc.store.FindSession(work)
	blk, _ := e.svc.botWorkBlock(context.Background(), sess)
	mustContain(t, "the job", blk, "<kong_bot_job>", "Your last message is your answer", "WHAT YOU HAVE", "never save it as the user's preference", file)
	talk, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "the conversation", string(talk), "## The user, ", "I like blue", "Paint it the usual way", "## "+e.bot.Name+", ")

	sess.Lineage.WakeParentSessionID, sess.Lineage.SpawnedBySessionID = "another", "another"
	if blk, _ := e.svc.botWorkBlock(context.Background(), sess); strings.Contains(blk, "kong_bot_job") {
		t.Fatalf("work of the work is told that it writes to the user:\n%s", blk)
	}
}

// The small model that gives nothing usable is followed by the chat's own.
func TestQuickAnswerAsksTwice(t *testing.T) {
	env, d := newTalkEnv(t, "", "NO")
	d.answers = []string{"hm", "CHAT\nyep"}
	_, hold := atWork(t, env, d, "Paint the shed")
	interject(t, env, "you there?")
	botWait(t, "the answer", func() bool { return slices.Equal(sideReplies(env), []string{"yep"}) })
	close(hold)
	waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
	want := env.chat(t).EffectiveUserSelection().Model
	if got := d.modelsAsked(); len(got) < 2 || got[0] != "" || got[1] != want {
		t.Fatalf("asked %q, want the small model and then %q", got, want)
	}
}

// An emoji of the user is kept with the bot, shown on every device, and gone
// when taken back or when the bot is deleted.
func TestUserReactionIsKept(t *testing.T) {
	env := newBotEnv(t, nil)
	key := agentproto.ReactionKey("turn-1", false, "All done")
	in := agentproto.BotReactInput{ID: env.bot.ID, Message: key, Emoji: "🎉"}
	if err := env.svc.ReactToMessage(in); err != nil {
		t.Fatal(err)
	}
	shown := func() []string {
		v, err := env.svc.botView(env.bot.ID)
		if err != nil {
			t.Fatal(err)
		}
		return agentproto.ReactionsOn(v.Reactions, key)
	}
	if got := shown(); !slices.Equal(got, []string{"🎉"}) {
		t.Fatalf("the message carries %v", got)
	}
	in.Remove = true
	if err := env.svc.ReactToMessage(in); err != nil {
		t.Fatal(err)
	}
	if got := shown(); len(got) != 0 {
		t.Fatalf("taken back, it still carries %v", got)
	}
	in.ID = "nobody"
	if err := env.svc.ReactToMessage(in); err == nil {
		t.Fatal("a bot that does not exist took a reaction")
	}
}

// A job that stopped to wait for a step of the user reports again when it is
// done with the rest, still under what they asked.
func TestJobReportsAfterTheUsersStep(t *testing.T) {
	e := newCardEnv(t)
	endTurn := e.begin(t, "Read my mail")
	work, endWork := e.startWork(t, "Mail")
	endTurn()
	m := e.svc.bots
	m.mu.Lock()
	m.meta.Handovers = append(m.meta.Handovers, &botHandover{BotID: e.bot.ID, BotHandover: agentproto.BotHandover{
		ID: "hand_1", SessionID: work, Reason: "Sign in", State: agentproto.BotAskOpen, CreatedAtMs: e.svc.currentTime().UnixMilli(),
	}})
	m.mu.Unlock()
	endWork()
	if got := e.posted(t, "Mail is ready."); got.Quote != "Read my mail" {
		t.Fatalf("quote = %q", got.Quote)
	}
	e.driver.push(botTurnStep{reply: "Nobody waits for you."})
	e.svc.handoverDone(t.Context(), work)
	if got := e.posted(t, "Nobody waits for you."); got.Quote != "Read my mail" {
		t.Fatalf("quote after the step = %q", got.Quote)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.meta.Jobs[work] != nil {
		t.Error("the job is still remembered")
	}
}
