//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// giveWork is a work tool call of a bot's chat.
func (e *botEnv) giveWork(t *testing.T, chatID, args string) map[string]any {
	t.Helper()
	raw, err := e.svc.HandleBotWork(context.Background(), chatID, json.RawMessage(args))
	if err != nil {
		t.Fatalf("work %s: %v", args, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("work %s = %s", args, raw)
	}
	return out
}

// helpers lists a bot's helpers by their state.
func (e *botEnv) helpers(botID string) (working, waiting []string) {
	for _, h := range e.svc.BotHelpers(botID) {
		if h.State == agentproto.BotHelperWaiting {
			waiting = append(waiting, h.ID)
		} else {
			working = append(working, h.ID)
		}
	}
	return working, waiting
}

func (e *botEnv) noHelpers(t *testing.T) {
	t.Helper()
	botWait(t, "every helper to be gone", func() bool { return len(e.svc.BotHelpers("")) == 0 })
}

// reports are the texts of the messages that work put in the chat.
func (e *botEnv) reports() []string {
	var out []string
	for _, ev := range e.events(agentproto.BotEventReport) {
		if ev.Bot != nil && ev.Bot.Text != "" {
			out = append(out, ev.Bot.Text)
		}
	}
	return out
}

// A bot talks with little effort and works with the effort the user picked.
// A turn of its chat leaves the picked effort alone, so the helpers that
// follow think as hard as the user chose.
func TestTalkingLeavesTheWorkingEffort(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	chat := env.bot.ChatSessionID
	if _, _, err := env.svc.store.UpdateSession(chat, func(st *agentproto.Session) { st.UserSelection.Effort = "high" }); err != nil {
		t.Fatal(err)
	}
	effortOf := func(sessionID string) string {
		t.Helper()
		env.driver.mu.Lock()
		defer env.driver.mu.Unlock()
		for _, cfg := range slices.Backward(env.driver.opened) {
			if cfg.SessionID == sessionID {
				return cfg.Profile.Effort
			}
		}
		t.Fatalf("session %s was never opened", sessionID)
		return ""
	}
	for i := range 2 {
		env.driver.push(botTurnStep{reply: "On it."})
		env.say(t, "Are you there?")
		sess, _, _ := env.svc.store.FindSession(chat)
		if got := sess.EffectiveUserSelection().Effort; got != "high" {
			t.Fatalf("after chat turn %d the bot's effort for working is %q, want high", i+1, got)
		}
	}
	if got := effortOf(chat); got != agentproto.BotTalkEffortDefault {
		t.Fatalf("the chat talks with effort %q", got)
	}
	env.driver.push(botTurnStep{reply: "The build is green."})
	out := env.giveWork(t, chat, `{"action":"start","about":"Build check","task":"Look whether the build is green."}`)
	id, _ := out["id"].(string)
	env.posted(t, "The build is green.")
	if got := effortOf(id); got != "high" {
		t.Fatalf("the helper works with effort %q, want high", got)
	}
}

// Work no message of the user asked for takes less effort than the user
// picked for the bot: nobody waits for it, and at the effort of the bot's
// agent one such helper used 12.9 million tokens on a real computer. The
// setting own_effort says how much, and never lifts it above the picked one.
func TestWorkNobodyAskedForTakesLessEffort(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	chat := env.bot.ChatSessionID
	pick := func(effort string) {
		t.Helper()
		if _, _, err := env.svc.store.UpdateSession(chat, func(st *agentproto.Session) { st.UserSelection.Effort = effort }); err != nil {
			t.Fatal(err)
		}
	}
	set := func(own string) {
		t.Helper()
		if _, err := env.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, OwnEffort: &own}); err != nil {
			t.Fatalf("own_effort %q: %v", own, err)
		}
	}
	effortOf := func(sessionID string) string {
		t.Helper()
		env.driver.mu.Lock()
		defer env.driver.mu.Unlock()
		for _, cfg := range slices.Backward(env.driver.opened) {
			if cfg.SessionID == sessionID {
				return cfg.Profile.Effort
			}
		}
		t.Fatalf("session %s was never opened", sessionID)
		return ""
	}
	// ownWork has the bot begin work in a turn nobody asked for, and returns
	// the effort its helper ran with.
	ownWork := func() string {
		t.Helper()
		bot, _ := env.svc.Bot(env.bot.ID)
		var started map[string]any
		n := len(env.driver.allPrompts())
		env.driver.push(botTurnStep{reply: "", say: &agentproto.BotSay{Decision: agentproto.BotSayNothing}, during: func(chatID string) {
			started = env.giveWork(t, chatID, `{"action":"start","about":"CI","task":"Look at CI."}`)
		}})
		env.driver.push(botTurnStep{reply: "All green.", say: &agentproto.BotSay{Decision: agentproto.BotSayNothing, Reason: "Nothing changed."}})
		if err := env.svc.wakeBot(bot, wakeNews, "A check of your own."); err != nil {
			t.Fatalf("wakeBot: %v", err)
		}
		env.waitPrompts(t, n+2)
		env.noHelpers(t)
		id, _ := started["id"].(string)
		return effortOf(id)
	}

	// Without the list of the agent's models nothing is changed: an effort
	// the model does not have would fail the helper.
	pick("xhigh")
	if got := ownWork(); got != "xhigh" {
		t.Fatalf("with no list of models the helper ran with effort %q, want the picked xhigh", got)
	}
	lists := func(efforts ...string) {
		sess, _, _ := env.svc.store.FindSession(chat)
		model := firstNonEmptyString(sess.EffectiveUserSelection().Model, "m")
		env.driver.mu.Lock()
		env.driver.models = []agentproto.ModelOption{{ID: model, Model: model, IsDefault: true, DefaultReasoningEffort: "high", SupportedEfforts: efforts}}
		env.driver.mu.Unlock()
	}
	// A model without medium takes the next effort it has.
	lists("low", "high", "max", "persistent")
	pick("persistent")
	if got := ownWork(); got != "high" {
		t.Fatalf("on a model without medium the helper ran with effort %q, want high", got)
	}
	lists("low", "medium", "high", "xhigh")
	pick("xhigh")
	if got := ownWork(); got != agentproto.BotOwnEffortDefault {
		t.Fatalf("work the bot began itself ran with effort %q, want %q", got, agentproto.BotOwnEffortDefault)
	}
	set("low")
	if got := ownWork(); got != "low" {
		t.Fatalf("with own_effort low it ran with %q", got)
	}
	set(agentproto.BotOwnEffortAgent)
	if got := ownWork(); got != "xhigh" {
		t.Fatalf("with own_effort agent it ran with %q, want the picked xhigh", got)
	}
	// The setting saves work and never adds any.
	set("high")
	pick("low")
	if got := ownWork(); got != "low" {
		t.Fatalf("own_effort high lifted a bot picked at low to %q", got)
	}
	bad := "enormous"
	if _, err := env.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, OwnEffort: &bad}); err == nil {
		t.Fatal("an effort nobody knows was taken")
	}

	// Work the user asked for keeps the picked effort.
	pick("xhigh")
	set("low")
	env.driver.push(botTurnStep{reply: "The build is green."})
	out := env.giveWork(t, chat, `{"action":"start","about":"Build check","task":"Look whether the build is green."}`)
	id, _ := out["id"].(string)
	env.posted(t, "The build is green.")
	if got := effortOf(id); got != "xhigh" {
		t.Fatalf("work the user asked for ran with effort %q, want the picked xhigh", got)
	}
}

// A helper starts knowing only its task and where the user is. Its answer goes
// to the user as it is, to the bot, or, where nobody asked for the work,
// wherever the helper decides.
func TestHelperAnswers(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	chat := env.bot.ChatSessionID
	bot, _ := env.svc.Bot(env.bot.ID)

	// Work the user asked for answers them, and the chat takes no turn for it.
	env.driver.push(botTurnStep{reply: "The build is green."})
	out := env.giveWork(t, chat, `{"action":"start","about":"Build check","task":"Look whether the build is green."}`)
	id, _ := out["id"].(string)
	if out["started"] != true || out["answer"] != agentproto.BotHelperAnswerUser || id == "" {
		t.Fatalf("work start = %v", out)
	}
	helper, _, ok := env.svc.store.FindSessionAny(id)
	if !ok || helper.Helper == nil || !helper.Helper.ForUser || helper.Helper.About != "Build check" || !helper.IsBotWork() {
		t.Fatalf("the helper = %+v", helper.Helper)
	}
	if _, isTalker := env.svc.TalkerSetup(id); isTalker {
		t.Fatal("a helper was set up as a chat that only talks")
	}
	env.posted(t, "The build is green.")
	env.noHelpers(t)
	prompts := env.driver.allPrompts()
	if len(prompts) != 1 {
		t.Fatalf("the answer took %d turns, want the helper's alone: %q", len(prompts), prompts)
	}
	mustContain(t, "what the helper begins with", prompts[0], "Look whether the build is green.", "Where the user is:", "Now: Monday 2026-12-14")
	if strings.Contains(prompts[0], "SOUL.md") || strings.Contains(prompts[0], "<kong_bot>") {
		t.Fatalf("the helper begins with the bot's block:\n%s", prompts[0])
	}

	// An answer for the bot wakes its chat, and the user reads what the bot makes of it.
	env.driver.push(botTurnStep{reply: "Three tests fail: a, b, c."})
	env.driver.push(botTurnStep{reply: "Three tests fail."})
	out = env.giveWork(t, chat, `{"action":"start","task":"Run the tests.","answer":"me"}`)
	if out["answer"] != agentproto.BotHelperAnswerBot {
		t.Fatalf("work start = %v", out)
	}
	prompts = env.waitPrompts(t, 3)
	mustContain(t, "what the chat hears", prompts[2], "This is Kong, not the user.", `Your helper for "Run the tests."`, "Three tests fail: a, b, c.")
	env.noHelpers(t)
	for _, text := range env.reports() {
		if text == "Three tests fail: a, b, c." {
			t.Fatal("an answer for the bot went to the user as well")
		}
	}

	// Work the bot thought of itself answers nobody. A helper that ends without
	// deciding what the user hears is asked once, in its own session.
	ownWork := func(steps ...botTurnStep) map[string]any {
		t.Helper()
		var started map[string]any
		n := len(env.driver.allPrompts())
		env.driver.push(botTurnStep{reply: "", say: &agentproto.BotSay{Decision: agentproto.BotSayNothing}, during: func(chatID string) {
			started = env.giveWork(t, chatID, `{"action":"start","about":"CI","task":"Look at CI."}`)
		}})
		for _, step := range steps {
			env.driver.push(step)
		}
		if err := env.svc.wakeBot(bot, wakeNews, "A check of your own."); err != nil {
			t.Fatalf("wakeBot: %v", err)
		}
		env.waitPrompts(t, n+2)
		env.noHelpers(t)
		return started
	}
	before := len(env.reports())
	env.driver.mu.Lock()
	env.driver.decides = true
	env.driver.mu.Unlock()
	asked := func() (n int) {
		for _, p := range env.driver.allPrompts() {
			if strings.Contains(p, "You ended without deciding what the user hears") {
				n++
			}
		}
		return n
	}
	started := ownWork(botTurnStep{reply: "I looked at CI. It is red."}, botTurnStep{reply: "Told them.", say: &agentproto.BotSay{Decision: agentproto.BotSayNow, Text: "CI is red since noon.", Reason: "It blocks the release."}})
	if n := asked(); n != 1 {
		t.Fatalf("the helper was asked %d times", n)
	}
	if started["answer"] != agentproto.BotHelperAnswerNone {
		t.Fatalf("work the bot began itself = %v", started)
	}
	if h, _, _ := env.svc.store.FindSessionAny(started["id"].(string)); h.Helper == nil || h.Helper.ForUser {
		t.Fatalf("the helper counts as asked for by the user: %+v", h.Helper)
	}
	env.posted(t, "CI is red since noon.")
	said, err := env.svc.BotSayings(agentproto.BotSayingsInput{BotID: env.bot.ID, State: agentproto.BotSayingSaid})
	if err != nil || len(said) != 1 || said[0].Text != "CI is red since noon." || said[0].Helper != "CI" || said[0].Reason == "" {
		t.Fatalf("sayings = %+v, %v", said, err)
	}
	ownWork(botTurnStep{reply: "All green.", say: &agentproto.BotSay{Decision: agentproto.BotSayNothing, Reason: "Nothing changed."}})
	time.Sleep(40 * time.Millisecond)
	if got := env.reports(); len(got) != before+1 {
		t.Fatalf("a helper that decided to say nothing spoke: %q", got[before:])
	}
	// One that still decides nothing: nothing is sent, and it is on record.
	ownWork(botTurnStep{reply: "Half a page of notes."}, botTurnStep{reply: "Hm."})
	time.Sleep(40 * time.Millisecond)
	if got := env.reports(); len(got) != before+1 || asked() != 2 {
		t.Fatalf("a helper that decided nothing: asked %d times, said %q", asked(), got[before:])
	}
	if left, _ := env.svc.BotSayings(agentproto.BotSayingsInput{BotID: env.bot.ID, State: agentproto.BotSayingUnsaid}); !slices.ContainsFunc(left, func(v agentproto.BotSayingView) bool { return v.Text == "Half a page of notes." && v.Helper == "CI" }) {
		t.Fatalf("what it ended with is not kept: %+v", left)
	}
	unsaid, _ := env.svc.BotSayings(agentproto.BotSayingsInput{BotID: env.bot.ID, State: agentproto.BotSayingUnsaid})
	if !containsSaying(unsaid, "Nothing changed.") {
		t.Fatalf("the decision to say nothing is not kept: %+v", unsaid)
	}
}

func containsSaying(list []agentproto.BotSayingView, reason string) bool {
	for _, s := range list {
		if s.Reason == reason {
			return true
		}
	}
	return false
}

// An answer longer than the bot reads goes back to its helper once, which
// writes it again within the limit. The long one is kept in a file.
func TestHelperShortensALongAnswer(t *testing.T) {
	long := strings.Repeat("One more line of the report. ", 200)
	for _, c := range []struct {
		name   string
		second botTurnStep
		want   []string
	}{
		{"shortened", botTurnStep{reply: "In short: ship it."}, []string{"In short: ship it.", "The long version", ".md"}},
		{"still too long", botTurnStep{reply: long}, []string{"Cut here. The whole answer has", ".md"}},
		{"the second turn failed", botTurnStep{status: "failed", errText: "provider exploded"}, []string{"One more line of the report.", "Cut here. The whole answer has"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := newBotEnv(t, nil)
			env.noCheckIns(t)
			env.driver.push(botTurnStep{reply: long})
			env.driver.push(c.second)
			env.giveWork(t, env.bot.ChatSessionID, `{"action":"start","about":"Report","task":"Write it.","answer":"me"}`)
			prompts := env.waitPrompts(t, 3)
			mustContain(t, "what the helper is asked", prompts[1], "Your answer has", "at most 4000", "Write the answer again")
			mustContain(t, "what the bot reads", prompts[2], c.want...)
			if n := len([]rune(prompts[2])); n > 5000 {
				t.Fatalf("the bot was given %d characters", n)
			}
			env.noHelpers(t)
			env.noPrompts(t, 3, "asked once")
		})
	}
}

// Four helpers work side by side for a bot. The next waits, hears what the bot
// adds meanwhile, and starts by itself. One that comes after another begins
// with that one's answer.
func TestHelpersWaitTheirTurn(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	chat := env.bot.ChatSessionID
	holds := make([]chan struct{}, maxHelpersPerBot+1)
	ids := make([]string, len(holds))
	for i := range holds {
		holds[i] = make(chan struct{})
		env.driver.push(botTurnStep{hold: holds[i], reply: fmt.Sprintf("Answer %d.", i+1)})
	}
	for i := range holds {
		out := env.giveWork(t, chat, fmt.Sprintf(`{"action":"start","about":"Job %d","task":"Do job %d."}`, i+1, i+1))
		ids[i], _ = out["id"].(string)
		if wantWaiting := i == maxHelpersPerBot; (out["waiting"] == true) != wantWaiting || (out["started"] == true) == wantWaiting {
			t.Fatalf("job %d = %v", i+1, out)
		}
		if i == maxHelpersPerBot {
			mustContain(t, "why it waits", fmt.Sprint(out["why"]), "4 helpers are at work")
		}
	}
	botWait(t, "four helpers at work", func() bool {
		working, waiting := env.helpers(env.bot.ID)
		return len(working) == maxHelpersPerBot && len(waiting) == 1 && len(env.driver.allPrompts()) == maxHelpersPerBot
	})

	// The bot adds to one that waits and to one that works.
	last := ids[maxHelpersPerBot]
	if out := env.giveWork(t, chat, `{"action":"tell","id":"`+last+`","task":"Also read the logs."}`); out["waiting"] != true {
		t.Fatalf("tell a waiting helper = %v", out)
	}
	env.giveWork(t, chat, `{"action":"tell","id":"`+ids[1]+`","task":"Skip the slow tests."}`)
	env.driver.heard(t, "Skip the slow tests.")

	// One comes after the first, and one more is stopped before it starts.
	env.driver.push(botTurnStep{reply: "Answer 6."})
	after := env.giveWork(t, chat, `{"action":"start","about":"Job 6","task":"Sum it up.","after":["`+ids[0]+`"]}`)
	if after["waiting"] != true || !strings.Contains(fmt.Sprint(after["why"]), "the answers of the helpers it comes after") {
		t.Fatalf("a helper that comes after another = %v", after)
	}
	dropped := env.giveWork(t, chat, `{"action":"start","about":"Job 7","task":"Never mind.","after":["`+ids[1]+`"]}`)
	env.giveWork(t, chat, `{"action":"stop","id":"`+dropped["id"].(string)+`"}`)
	if _, waiting := env.helpers(env.bot.ID); len(waiting) != 2 {
		t.Fatalf("%d helpers wait, want 2", len(waiting))
	}
	if _, err := env.svc.HandleBotWork(context.Background(), chat, json.RawMessage(`{"action":"start","task":"x","after":["help_none"]}`)); err == nil {
		t.Fatal("a helper may come after one that does not exist")
	}

	// The first ends: its answer goes out, and the one that waited starts with
	// what the bot added.
	close(holds[0])
	env.posted(t, "Answer 1.")
	botWait(t, "the waiting helper to start", func() bool { return len(env.driver.allPrompts()) == maxHelpersPerBot+1 })
	mustContain(t, "what the fifth begins with", env.driver.lastPrompt(), "Do job 5.", "Also read the logs.")
	if working, waiting := env.helpers(env.bot.ID); len(working) != maxHelpersPerBot || len(waiting) != 1 {
		t.Fatalf("after one ended: %d work and %d wait", len(working), len(waiting))
	}

	// A place frees again: the one that came after the first has its answer.
	close(holds[1])
	env.posted(t, "Answer 2.")
	botWait(t, "the sixth to start", func() bool { return len(env.driver.allPrompts()) == maxHelpersPerBot+2 })
	mustContain(t, "what the sixth begins with", env.driver.lastPrompt(), "Sum it up.", "The answer of the helper before you ("+ids[0]+"):\nAnswer 1.")
	env.posted(t, "Answer 6.")

	// A helper the bot stops has nothing to tell.
	env.giveWork(t, chat, `{"action":"stop","id":"`+ids[2]+`"}`)
	for _, hold := range holds[2:] {
		close(hold)
	}
	env.noHelpers(t)
	env.posted(t, "Answer 4.")
	env.posted(t, "Answer 5.")
	time.Sleep(40 * time.Millisecond)
	for _, text := range env.reports() {
		if text == "Answer 3." || strings.Contains(text, "Never mind") {
			t.Fatalf("stopped work reported %q", text)
		}
	}
	if _, err := env.svc.HandleBotWork(context.Background(), chat, json.RawMessage(`{"action":"tell","id":"help_none","task":"x"}`)); err == nil {
		t.Fatal("the bot told a helper that does not exist")
	}
	if _, err := env.svc.HandleBotWork(context.Background(), env.work.ID, json.RawMessage(`{"action":"list"}`)); err == nil {
		t.Fatal("an ordinary session has helpers")
	}
}

// Eight helpers work on one computer, whoever they work for.
func TestHelpersShareTheComputer(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	second, third := env.createBot(t, "Second"), env.createBot(t, "Third")
	hold := make(chan struct{})
	for range maxHelpersHere + 1 {
		env.driver.push(botTurnStep{hold: hold, reply: "Done with it."})
	}
	for _, b := range []agentproto.BotView{env.bot, second} {
		for i := range maxHelpersPerBot {
			if out := env.giveWork(t, b.ChatSessionID, fmt.Sprintf(`{"action":"start","task":"Job %d of %s."}`, i, b.Name)); out["started"] != true {
				t.Fatalf("job %d of %s = %v", i, b.Name, out)
			}
		}
	}
	out := env.giveWork(t, third.ChatSessionID, `{"action":"start","task":"The ninth."}`)
	if out["waiting"] != true {
		t.Fatalf("the ninth helper on this computer = %v", out)
	}
	if working, waiting := env.helpers(""); len(working) != maxHelpersHere || len(waiting) != 1 {
		t.Fatalf("%d work and %d wait", len(working), len(waiting))
	}
	close(hold)
	botWait(t, "the ninth to start", func() bool { return len(env.driver.allPrompts()) == maxHelpersHere+1 })
	env.noHelpers(t)
}

// A helper that fails says so to the user, whoever its answer was for.
func TestHelperFailureIsTold(t *testing.T) {
	for _, answer := range []string{agentproto.BotHelperAnswerUser, agentproto.BotHelperAnswerBot} {
		t.Run(answer, func(t *testing.T) {
			env := newBotEnv(t, nil)
			env.noCheckIns(t)
			env.driver.push(botTurnStep{status: "failed", errText: "provider exploded\nstack"})
			env.giveWork(t, env.bot.ChatSessionID, `{"action":"start","about":"Tests","task":"Run the tests.","answer":"`+answer+`"}`)
			env.noHelpers(t)
			botWait(t, "the user to hear of it", func() bool { return len(env.reports()) == 1 })
			if got := env.reports()[0]; !strings.Contains(got, "provider exploded") || strings.Contains(got, "stack") {
				t.Fatalf("the user reads %q", got)
			}
			if n := len(env.driver.allPrompts()); n != 1 {
				t.Fatalf("the failure took %d turns", n)
			}
		})
	}
}
