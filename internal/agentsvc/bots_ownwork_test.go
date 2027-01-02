//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botinterests"
	"kong/internal/agentsvc/botownwork"
	"kong/internal/agentsvc/botpersona"
	"kong/internal/kongdb"
)

// ownDriver is an engine whose bot looks for work of its own and takes the
// steps of it. Everything else a bot is woken for stays without a word.
type ownDriver struct {
	*interestsDriver
	chooses func(question string) string
	steps   func(work string, step int, prompt string) botTurnStep
	looks   []agentproto.ProviderTextGenRequest
	taken   []string // the first message of each step
	asked   []string // what steps were asked that lacked something
	at      []string // the sessions that took a step
	// holds and whole are how the engine is held to the folders of a step.
	holds, whole bool
}

func (d *ownDriver) HoldsSteps() (ok, whole bool) { return d.holds, d.whole }

func (d *ownDriver) GenerateText(ctx context.Context, req agentproto.ProviderTextGenRequest) (agentproto.ProviderTextGenResult, error) {
	if !strings.Contains(req.Prompt, "Choose the one thing you will take further now") {
		return d.interestsDriver.GenerateText(ctx, req)
	}
	d.interestsDriver.mu.Lock()
	defer d.interestsDriver.mu.Unlock()
	d.looks = append(d.looks, req)
	return agentproto.ProviderTextGenResult{Text: d.chooses(req.Prompt)}, nil
}

var ownStepLine = regexp.MustCompile(`(?s)^This is step (\d+) of work .*own-work/(own-\w+), also`)

func (d *ownDriver) route(sessionID, prompt string) (botTurnStep, bool) {
	ev, wakes := agentproto.ParseSystemEventPrompt(prompt)
	if wakes {
		prompt = ev.Body
	}
	m := ownStepLine.FindStringSubmatch(prompt)
	d.interestsDriver.mu.Lock()
	defer d.interestsDriver.mu.Unlock()
	switch {
	case m != nil:
		n := 0
		_, _ = fmt.Sscan(m[1], &n)
		d.taken, d.at = append(d.taken, prompt), append(d.at, sessionID)
		return d.steps(m[2], n, prompt), true
	case slices.Contains(d.at, sessionID):
		d.asked = append(d.asked, prompt)
		return botTurnStep{}, true
	case wakes && ev.Kind == agentproto.TurnItemSourceBotCheckIn:
		return quietTurn, true
	}
	return botTurnStep{}, false
}

func (d *ownDriver) seen() (looks []string, taken, asked []string) {
	d.interestsDriver.mu.Lock()
	defer d.interestsDriver.mu.Unlock()
	for _, r := range d.looks {
		looks = append(looks, r.Prompt)
	}
	return looks, slices.Clone(d.taken), slices.Clone(d.asked)
}

type ownEnv struct {
	*botEnv
	own *ownDriver
}

func ownDriverOn(env *botEnv) *ownEnv {
	d := &ownDriver{interestsDriver: &interestsDriver{botScriptDriver: env.driver, answer: func(string) (string, error) { return "[]", nil }}}
	d.chooses = func(string) string { return `{"nothing":"Nothing is worth it."}` }
	d.steps = func(string, int, string) botTurnStep { return botTurnStep{reply: "Done."} }
	env.driver.mu.Lock()
	env.driver.route = d.route
	env.driver.mu.Unlock()
	env.svc.RegisterDriver(d)
	return &ownEnv{botEnv: env, own: d}
}

func newOwnEnv(t *testing.T) *ownEnv {
	t.Helper()
	return ownDriverOn(newPrimaryEnv(t, nil, "en"))
}

// learned puts something on the list as a night would have.
func (e *ownEnv) learned(t *testing.T, subject string) string {
	t.Helper()
	now := e.clock.Now()
	it := agentproto.Interest{
		ID: newID("int"), Subject: subject, Kind: "worry", State: agentproto.InterestActive, Days: []string{agentproto.InterestDay(now)},
		Quotes: []agentproto.InterestQuote{{AtMs: now.UnixMilli(), Text: subject + " bothers me"}}, ChangedMs: now.UnixMilli(),
	}
	if err := e.svc.changeInterests(botinterests.List{it}, nil); err != nil {
		t.Fatal(err)
	}
	return it.ID
}

func (e *ownEnv) interest(t *testing.T, id string) agentproto.Interest {
	t.Helper()
	l, err := e.svc.interests()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(l, func(it agentproto.Interest) bool { return it.ID == id })
	if i < 0 {
		t.Fatalf("interest %s is gone", id)
	}
	return l[i]
}

// until looks again and again without moving the clock.
func (e *ownEnv) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	botWait(t, what, func() bool { e.look(); return ok() })
}

// look has the loop look at the bots' own work now.
func (e *ownEnv) look() {
	m := e.svc.bots
	m.mu.Lock()
	m.own.lookAt = time.Time{}
	m.mu.Unlock()
	e.tick()
}

// quiet checks that a moment of looking begins nothing.
func (e *ownEnv) quiet(t *testing.T, why string, looks, taken int) {
	t.Helper()
	for range 5 {
		e.look()
		time.Sleep(10 * time.Millisecond)
	}
	l, s, _ := e.own.seen()
	if len(l) != looks || len(s) != taken {
		t.Fatalf("%s: %d looks and %d steps, want %d and %d", why, len(l), len(s), looks, taken)
	}
}

func (e *ownEnv) pieces(t *testing.T) []agentproto.OwnWork {
	t.Helper()
	view, err := e.svc.BotOwnWork(agentproto.BotOwnWorkInput{})
	if err != nil {
		t.Fatal(err)
	}
	return view.Work
}

// rests waits until the newest piece of work is in a state between steps.
func (e *ownEnv) rests(t *testing.T, state string) agentproto.OwnWork {
	t.Helper()
	var w agentproto.OwnWork
	e.until(t, "the work to be "+state, func() bool {
		all := e.pieces(t)
		if len(all) == 0 {
			return false
		}
		w = all[0]
		return w.State == state && w.StepMs == 0
	})
	e.noHelpers(t)
	return w
}

// keeps is a keep tool call of a step.
func (e *ownEnv) keeps(t *testing.T, sessionID string, args map[string]any) string {
	raw, _ := json.Marshal(args)
	out, err := e.svc.HandleBotKeep(context.Background(), sessionID, raw)
	if err != nil {
		t.Errorf("keep %s: %v", raw, err)
	}
	return string(out)
}

func (e *ownEnv) says(sessionID string, say agentproto.BotSay) error {
	raw, _ := json.Marshal(say)
	_, err := e.svc.HandleBotSay(context.Background(), sessionID, raw)
	return err
}

func chosen(t *testing.T, q, subject, title string) string {
	return fmt.Sprintf(`{"number":%s,"title":%q,"goal":"The cause, with the times that prove it","first_step":"Time every stage","why":"It came up three times"}`, entryOf(t, q, subject), title)
}

// entryOf is the number an entry has in the question about work.
func entryOf(t *testing.T, question, subject string) string {
	t.Helper()
	for line := range strings.Lines(question) {
		if m := regexp.MustCompile(`^(\d+)\. `).FindStringSubmatch(line); m != nil && strings.Contains(line, subject) {
			return m[1]
		}
	}
	t.Errorf("%q is not offered:\n%s", subject, question)
	return "0"
}

// finishes ends a step with something in hand and tells the user.
func (e *ownEnv) finishes(t *testing.T, text string) botTurnStep {
	return botTurnStep{during: func(id string) {
		e.keeps(t, id, map[string]any{"end": "finished", "brought": "The cause and a fix"})
		if err := e.says(id, agentproto.BotSay{Decision: agentproto.BotSayNow, Text: text, Reason: "They keep asking."}); err != nil {
			t.Errorf("say: %v", err)
		}
	}}
}

func (e *ownEnv) takes(t *testing.T, sayingID, taken string) {
	t.Helper()
	if err := e.svc.ReactToBotSaying(agentproto.BotSayingReactInput{BotID: e.bot.ID, ID: sayingID, Taken: taken}); err != nil {
		t.Fatal(err)
	}
}

// A bot takes something further by itself: it chooses once, works a step at a
// time over days and a restart, keeps quiet on the way, and tells once.
func TestABotTakesSomethingFurther(t *testing.T) {
	env := newOwnEnv(t)
	id := env.learned(t, "Slow releases")
	const told = "Your releases are slow because every build signs twice."
	during := func(e *ownEnv) func(string, int, string) botTurnStep {
		return func(_ string, n int, _ string) botTurnStep {
			if n == 2 {
				return e.finishes(t, told)
			}
			return botTurnStep{reply: "I timed the stages.", last: 700, tokens: 700, during: func(id string) {
				for _, say := range []agentproto.BotSay{{Decision: agentproto.BotSayNow, Text: "I am on it.", Reason: "x"}, {Decision: agentproto.BotSayLater, Text: "I am on it.", Reason: "x"}} {
					if err := e.says(id, say); err == nil {
						t.Errorf("a step may say %q before anything is in hand", say.Decision)
					}
				}
				if out, err := e.svc.HandleBotProgress(id, json.RawMessage(`{"text":"Half way there"}`)); err != nil || !strings.Contains(string(out), `"sent":false`) {
					t.Errorf("progress = %s, %v", out, err)
				}
				mustContain(t, "the answer to keep", e.keeps(t, id, map[string]any{"notes": "Signing takes 40 of 60 minutes.", "brought": "Where the time goes"}), "say how the work goes on")
				mustContain(t, "the answer to keep", e.keeps(t, id, map[string]any{"next_step": "Find out why it signs twice.", "next_look": 24 * 60}), "2026-12-15")
			}}
		}
	}
	env.own.steps = during(env)
	env.own.chooses = func(q string) string { return chosen(t, q, "Slow releases", "Why releases take an hour") }
	w := env.rests(t, agentproto.OwnWorkResting)
	looks, taken, asked := env.own.seen()
	if len(looks) != 1 || len(taken) != 1 || len(asked) != 0 || env.own.looks[0].Effort != ownWorkEffort {
		t.Fatalf("%d looks, %d steps, asked %q", len(looks), len(taken), asked)
	}
	mustContain(t, "the look", looks[0], "You are Assistant", "1. Slow releases (worry, came up on 1 days", `they wrote: "Slow releases bothers me"`, "Fix release script (Kong)")
	mustContain(t, "the first step", taken[0], "This is step 1 of work Assistant took up", "What they have in hand at the end: The cause, with the times that prove it",
		"something they care about: Slow releases", "This step: Time every stage", filepath.Join(ownWorkDir, w.ID))
	if w.InterestID != id || w.For != "Slow releases" || w.Count != 1 || w.Tokens != 700 || w.UntilMs != env.clock.Now().Add(24*time.Hour).UnixMilli() {
		t.Fatalf("work = %+v", w)
	}
	if got := env.interest(t, id).Work; len(got) != 1 || got[0].State != agentproto.OwnWorkResting || got[0].Title != "Why releases take an hour" {
		t.Fatalf("the list says %+v", got)
	}
	if n := env.posts(); n != 0 {
		t.Fatalf("the user heard %d messages on the way: %q", n, env.reports())
	}
	mustContain(t, "what the bot knows", strings.Join(env.svc.ownWorkLines(env.bot.Bot, env.svc.botNow()), "\n"), "Why releases take an hour ("+w.ID+"): goes on Tue 12-15")
	env.clock.Advance(23 * time.Hour)
	env.quiet(t, "before its time", 1, 1)

	// Kong starts again, and a day has passed.
	at := env.clock.Now().Add(time.Hour)
	_ = env.svc.Close()
	next := newBotEnvAt(t, env.stateDir, "")
	next.clock.Advance(at.Sub(next.clock.Now()))
	next.bot = env.bot
	again := ownDriverOn(next)
	again.own.steps = during(again)
	w = again.rests(t, agentproto.OwnWorkFinished)
	_, taken, _ = again.own.seen()
	mustContain(t, "the second step", taken[0], "This is step 2", ": Where the time goes", "What the step before kept for you:\nSigning takes 40 of 60 minutes.", "This step: Find out why it signs twice.")
	detail := again.posted(t, told)
	if detail.For != "Slow releases" || detail.SayingID != w.Saying || detail.Why != "They keep asking." || again.posts() != 1 {
		t.Fatalf("the message = %+v of %d, the work %+v", detail, again.posts(), w)
	}
	if w.Result != "The cause and a fix" || w.How != "" {
		t.Fatalf("work = %+v", w)
	}

	// They have not seen it, so nothing new begins. They like it, so it goes deeper.
	again.learned(t, "A second monitor")
	again.quiet(t, "an unseen result", 0, 1)
	again.takes(t, w.Saying, agentproto.BotTakenUseful)
	again.until(t, "a look for more", func() bool { looks, _, _ := again.own.seen(); return len(looks) == 1 })
	looks, _, _ = again.own.seen()
	mustContain(t, "the next look", looks[0], "Tried 2026-12-14: Why releases take an hour: The cause and a fix (they called it useful)", "A second monitor")
	again.quiet(t, "a day on which nothing is worth it", 1, 1)
	view, _ := again.svc.BotOwnWork(agentproto.BotOwnWorkInput{BotID: again.bot.ID})
	if len(view.Looked) != 1 || view.Looked[0].Nothing != "Nothing is worth it." {
		t.Fatalf("looked = %+v", view.Looked)
	}
	again.clock.Advance(24 * time.Hour)
	again.until(t, "the look of the next day", func() bool { looks, _, _ := again.own.seen(); return len(looks) == 2 })
}

// A result that waits for a break: the bot knows that there is one, and has no
// words of it to tell before they have it.
func TestAResultThatWaitsIsNotToldTwice(t *testing.T) {
	env := newOwnEnv(t)
	env.learned(t, "Slow releases")
	env.own.chooses = func(q string) string { return chosen(t, q, "Slow releases", "Why releases are slow") }
	env.own.steps = func(string, int, string) botTurnStep {
		return botTurnStep{during: func(id string) {
			env.keeps(t, id, map[string]any{"end": "finished", "brought": "Every build signs twice"})
			if err := env.says(id, agentproto.BotSay{Decision: agentproto.BotSayLater, Moment: agentproto.BotMomentBreak, Text: "Every build signs twice, so I wrote down a fix.", Reason: "It can wait."}); err != nil {
				t.Error(err)
			}
		}}
	}
	env.rests(t, agentproto.OwnWorkFinished)
	env.clock.Advance(time.Minute)
	env.driver.push(botTurnStep{reply: "There is something."})
	env.writes(t, "anything new?")
	given := env.driver.givenTo(env.bot.ChatSessionID)
	mustContain(t, "what the bot was given", given, botNextPart+"\n- Why releases are slow", "they do not know yet")
	if strings.Contains(given, "signs twice") {
		t.Fatalf("it has the result to tell before they do:\n%s", given)
	}
	if got := env.posted(t, "Every build signs twice, so I wrote down a fix."); got.For != "Slow releases" {
		t.Fatalf("the message = %+v", got)
	}
	env.driver.push(botTurnStep{reply: "Glad you like it."})
	env.writes(t, "nice")
	// Their word may set off the next piece of work, whose turn begins beside this one.
	botWait(t, "the chat to know what they were told", func() bool {
		return strings.Contains(env.driver.givenTo(env.bot.ChatSessionID), "Every build signs twice")
	})
	if n := env.posts(); n != 1 {
		t.Fatalf("they were told %q", env.reports())
	}
}

// What nobody needed is not tried again until they come back to it, and
// neither is what they left unread twice.
func TestWhatWasNotWelcomeRests(t *testing.T) {
	env := newOwnEnv(t)
	id := env.learned(t, "Slow releases")
	env.own.chooses = func(q string) string { return chosen(t, q, "Slow releases", "Why releases are slow") }
	env.own.steps = func(string, int, string) botTurnStep { return env.finishes(t, "Here is why.") }
	w := env.rests(t, agentproto.OwnWorkFinished)
	env.posted(t, "Here is why.")
	env.takes(t, w.Saying, agentproto.BotTakenUnneeded)
	env.until(t, "the interest to rest", func() bool { return env.interest(t, id).State == agentproto.InterestResting })
	env.clock.Advance(30 * 24 * time.Hour)
	env.quiet(t, "after it was not needed", 1, 1)

	// Two results nobody opened, a week apart.
	left := env.learned(t, "A tidy desk")
	env.own.chooses = func(q string) string { return chosen(t, q, "A tidy desk", "A tidy desk") }
	env.until(t, "its work", func() bool { return len(env.pieces(t)) == 2 })
	env.rests(t, agentproto.OwnWorkFinished)
	env.clock.Advance(25 * time.Hour)
	env.until(t, "it to count as left", func() bool { return env.pieces(t)[0].How == agentproto.BotTakenLeft })
	if it := env.interest(t, left); it.State != agentproto.InterestActive {
		t.Fatalf("one unread result made it %s", it.State)
	}
	env.quiet(t, "in the week after", 2, 2)
	env.clock.Advance(7 * 24 * time.Hour)
	env.until(t, "the second try", func() bool { return len(env.pieces(t)) == 3 })
	env.rests(t, agentproto.OwnWorkFinished)
	env.clock.Advance(25 * time.Hour)
	env.until(t, "it to rest", func() bool { return env.interest(t, left).State == agentproto.InterestResting })
}

// The user talks about the work in the chat: it goes on with their words, also
// while a step is under way, and it ends when they do not need it.
func TestTheUserHasAWordInTheWork(t *testing.T) {
	env := newOwnEnv(t)
	id := env.learned(t, "Slow releases")
	env.own.chooses = func(q string) string { return chosen(t, q, "Slow releases", "Why releases are slow") }
	hold := make(chan struct{})
	env.own.steps = func(_ string, n int, _ string) botTurnStep {
		step := botTurnStep{during: func(id string) { env.keeps(t, id, map[string]any{"brought": "a", "next_step": "b", "next_look": 3000}) }}
		if n == 2 {
			step.hold = hold
		}
		return step
	}
	w := env.rests(t, agentproto.OwnWorkResting)
	chat := env.bot.ChatSessionID
	list := env.giveWork(t, chat, `{"action":"list"}`)
	mustContain(t, "the list", fmt.Sprint(list["own_work"]), w.ID, "goes on")
	env.driver.push(botTurnStep{reply: "I will.", during: func(string) {
		env.giveWork(t, chat, fmt.Sprintf(`{"action":"tell","id":%q,"task":"Leave signing alone."}`, w.ID))
	}})
	env.writes(t, "good, but do not touch signing")
	env.until(t, "the second step", func() bool { _, taken, _ := env.own.seen(); return len(taken) == 2 })
	_, taken, _ := env.own.seen()
	mustContain(t, "the second step", taken[1], "What the user said about it since. This comes first now:\n> Leave signing alone.\n> Their own words: good, but do not touch signing")
	botWait(t, "the step at work", func() bool { w, _ := env.helpers(env.bot.ID); return len(w) == 1 })
	helper, _ := env.helpers(env.bot.ID)
	botWait(t, "its turn", func() bool { return env.svc.activeTurn(helper[0]) != "" })
	env.giveWork(t, chat, fmt.Sprintf(`{"action":"tell","id":%q,"task":"Look at the cache as well."}`, w.ID))
	env.driver.heard(t, "Look at the cache as well.")
	close(hold)
	env.rests(t, agentproto.OwnWorkResting)

	env.driver.push(botTurnStep{reply: "Stopped.", during: func(string) {
		env.giveWork(t, chat, fmt.Sprintf(`{"action":"stop","id":%q}`, w.ID))
	}})
	env.writes(t, "never mind, I do not need that")
	w = env.rests(t, agentproto.OwnWorkGivenUp)
	if w.How != agentproto.BotTakenUnneeded || env.interest(t, id).State != agentproto.InterestResting {
		t.Fatalf("work = %+v, interest %s", w, env.interest(t, id).State)
	}
	env.quiet(t, "after they stopped it", 1, 2)
	// And after all.
	env.giveWork(t, chat, fmt.Sprintf(`{"action":"tell","id":%q,"task":"They want it after all."}`, w.ID))
	env.until(t, "the work to go on", func() bool { _, taken, _ := env.own.seen(); return len(taken) == 3 })
	if it := env.interest(t, id); it.State != agentproto.InterestActive {
		t.Fatalf("the interest is %s", it.State)
	}
}

// Whoever stops the helper of a step stops the work with it.
func TestStoppingAStepEndsTheWork(t *testing.T) {
	env := newOwnEnv(t)
	env.learned(t, "Slow releases")
	env.own.chooses = func(q string) string { return chosen(t, q, "Slow releases", "Why releases are slow") }
	hold := make(chan struct{})
	defer close(hold)
	env.own.steps = func(string, int, string) botTurnStep { return botTurnStep{hold: hold} }
	env.until(t, "the step at work", func() bool { w, _ := env.helpers(env.bot.ID); return len(w) == 1 && env.svc.activeTurn(w[0]) != "" })
	w, _ := env.helpers(env.bot.ID)
	env.giveWork(t, env.bot.ChatSessionID, fmt.Sprintf(`{"action":"stop","id":%q}`, w[0]))
	if got := env.rests(t, agentproto.OwnWorkGivenUp); got.Result != "It was stopped." {
		t.Fatalf("work = %+v", got)
	}
}

// No two bots work on the same thing, on one computer or on two, and what a
// deleted bot was on is free again.
func TestOneBotForOneInterest(t *testing.T) {
	env := newOwnEnv(t)
	other := env.createBot(t, "Other")
	env.svc.HearUser(context.Background(), other.ChatSessionID, "hello there")
	id := env.learned(t, "Slow releases")
	env.own.steps = func(string, int, string) botTurnStep {
		return botTurnStep{during: func(id string) { env.keeps(t, id, map[string]any{"brought": "a", "next_step": "b", "next_look": 600}) }}
	}
	env.own.chooses = func(q string) string { return chosen(t, q, "Slow releases", "Why releases are slow") }
	w := env.rests(t, agentproto.OwnWorkResting)
	env.look()
	time.Sleep(30 * time.Millisecond)
	if all := env.pieces(t); len(all) != 1 || len(env.interest(t, id).Work) != 1 {
		t.Fatalf("two bots took it: %+v", all)
	}

	// Another computer was on it a moment before, and this one hears of it late.
	it := env.interest(t, id)
	it.Work = append(it.Work, agentproto.InterestWork{ID: "own-there", BotID: "bot-there", Title: "The same", State: agentproto.OwnWorkOpen, MadeMs: w.MadeMs - 1, ChangedMs: w.MadeMs})
	if err := env.svc.applyInterests(context.Background(), "studio", agentproto.InterestsNote{Interests: []agentproto.Interest{it}}); err != nil {
		t.Fatal(err)
	}
	if got := env.rests(t, agentproto.OwnWorkGivenUp); got.ID != w.ID || got.Result != "Another bot was on it first." {
		t.Fatalf("work = %+v", got)
	}

	// A deleted bot.
	env.clock.Advance(time.Minute)
	second := env.learned(t, "A tidy desk")
	env.own.chooses = func(q string) string { return chosen(t, q, "A tidy desk", "A tidy desk") }
	env.until(t, "the second work", func() bool { return len(env.interest(t, second).Work) == 1 })
	w = env.rests(t, agentproto.OwnWorkResting)
	if err := env.svc.DeleteBot(context.Background(), w.BotID); err != nil {
		t.Fatal(err)
	}
	if got := env.interest(t, second).Work; got[0].State != agentproto.OwnWorkGivenUp || len(env.pieces(t)) > 1 {
		t.Fatalf("after its bot was deleted: %+v, %d pieces", got, len(env.pieces(t)))
	}
	if rows, err := env.svc.db.ListOwnWork(); err != nil || slices.ContainsFunc(rows, func(r kongdb.OwnWorkRow) bool { return r.BotID == w.BotID }) {
		t.Fatalf("rows %+v, %v", rows, err)
	}
}

// Work the user asked for goes first: while it needs every place, or waits for
// one, the bot begins nothing of its own.
func TestTheUsersWorkGoesFirst(t *testing.T) {
	env := newOwnEnv(t)
	hold := make(chan struct{})
	for range maxHelpersPerBot {
		env.driver.push(botTurnStep{reply: "Done.", hold: hold})
		env.giveWork(t, env.bot.ChatSessionID, `{"action":"start","about":"Theirs","task":"Do what they asked."}`)
	}
	env.learned(t, "Slow releases")
	env.own.chooses = func(q string) string { return chosen(t, q, "Slow releases", "Why releases are slow") }
	env.quiet(t, "while every place is taken", 0, 0)
	close(hold)
	env.until(t, "its own work", func() bool { _, taken, _ := env.own.seen(); return len(taken) == 1 })
}

// A step that breaks off is tried again later, and nobody hears of it. After
// some tries the work is given up, also without a word.
func TestAStepThatBreaksOffIsTriedAgain(t *testing.T) {
	env := newOwnEnv(t)
	env.learned(t, "Slow releases")
	env.own.chooses = func(q string) string { return chosen(t, q, "Slow releases", "Why releases are slow") }
	env.own.steps = func(string, int, string) botTurnStep {
		return botTurnStep{status: "failed", errText: "out of its limit"}
	}
	for _, wait := range []time.Duration{30 * time.Minute, 3 * time.Hour, 12 * time.Hour, 24 * time.Hour} {
		w := env.rests(t, agentproto.OwnWorkResting)
		if got := time.UnixMilli(w.UntilMs).Sub(env.clock.Now()); got != wait || w.Count != 0 {
			t.Fatalf("it is tried again in %s, want %s: %+v", got, wait, w)
		}
		env.clock.Advance(wait)
	}
	w := env.rests(t, agentproto.OwnWorkGivenUp)
	for _, p := range env.driver.allPrompts() {
		if strings.Contains(p, "failed: out of its limit") {
			t.Fatalf("a step that broke off is news for the bot:\n%s", p)
		}
	}
	mustContain(t, "the result", w.Result, "It broke off again and again", "out of its limit")
	if n := env.posts(); n != 0 {
		t.Fatalf("the user heard of it: %q", env.reports())
	}
	if _, taken, asked := env.own.seen(); len(taken) != 5 || len(asked) != 0 {
		t.Fatalf("%d steps, asked %q", len(taken), asked)
	}
}

// A step that ends without a word on how the work goes on is asked once, and
// so is one that has something in hand and does not say what they hear of it.
func TestAStepIsAskedWhatItLeftOpen(t *testing.T) {
	env := newOwnEnv(t)
	env.learned(t, "Slow releases")
	env.own.chooses = func(q string) string { return chosen(t, q, "Slow releases", "Why releases are slow") }
	env.own.steps = func(_ string, n int, _ string) botTurnStep {
		if n == 1 {
			return botTurnStep{reply: "Signing takes 40 minutes."}
		}
		return botTurnStep{reply: "It is all in the file.", during: func(id string) { env.keeps(t, id, map[string]any{"end": "finished", "brought": "The cause"}) }}
	}
	w := env.rests(t, agentproto.OwnWorkFinished)
	_, taken, asked := env.own.seen()
	if len(asked) != 2 || asked[0] != botownwork.Undecided || !strings.Contains(asked[1], strings.SplitN(botpersona.UndecidedHelper, "%", 2)[0][:60]) {
		t.Fatalf("asked %q", asked)
	}
	mustContain(t, "the second step", taken[1], "kept nothing for you:\nSigning takes 40 minutes.")
	if w.Saying != "" || env.posts() != 0 {
		t.Fatalf("a result nobody told: %+v, %q", w, env.reports())
	}
}

// Work that waits for a session goes on when something happens in it.
func TestWorkWaitsForASession(t *testing.T) {
	env := newOwnEnv(t)
	env.learned(t, "Slow releases")
	env.own.chooses = func(q string) string { return chosen(t, q, "Slow releases", "Why releases are slow") }
	env.own.steps = func(_ string, n int, _ string) botTurnStep {
		return botTurnStep{during: func(id string) {
			if _, err := env.svc.HandleBotKeep(context.Background(), id, json.RawMessage(`{"next_step":"x","wait_for":"sess-nobody-has"}`)); err == nil {
				t.Error("it waits for a session that is not there")
			}
			env.keeps(t, id, map[string]any{"brought": fmt.Sprint("part ", n), "next_step": "See what came of it.", "wait_for": env.work.ID})
		}}
	}
	w := env.rests(t, agentproto.OwnWorkResting)
	if w.Session != env.work.ID {
		t.Fatalf("work = %+v", w)
	}
	env.clock.Advance(time.Hour)
	env.quiet(t, "while the session is still", 1, 1)
	env.setWork(t, finishedTurn("turn-9", "The release script is fast now."))
	env.until(t, "the next step", func() bool { _, taken, _ := env.own.seen(); return len(taken) == 2 })
	_, taken, _ := env.own.seen()
	mustContain(t, "the next step", taken[1], "What this waited for happened: ", "The release script is fast now.", "See what came of it.")
}

// A bot does nothing of its own when its check-ins are off, when nobody writes
// to it any more, and once what the work was for is off the list.
func TestWhenABotDoesNothingOfItsOwn(t *testing.T) {
	env := newOwnEnv(t)
	env.createBot(t, "Nobody writes to it") // and it chooses first in no case
	id := env.learned(t, "Slow releases")
	off := func(off bool) {
		t.Helper()
		if _, err := env.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, CheckIn: &agentproto.BotCheckIn{Off: off}}); err != nil {
			t.Fatal(err)
		}
	}
	off(true)
	env.clock.Advance(8 * 24 * time.Hour)
	env.quiet(t, "with check-ins off", 0, 0)
	off(false)
	env.own.chooses = func(q string) string { return chosen(t, q, "Slow releases", "Why releases are slow") }
	env.own.steps = func(string, int, string) botTurnStep {
		return botTurnStep{during: func(id string) { env.keeps(t, id, map[string]any{"brought": "a", "next_step": "b", "next_look": 60}) }}
	}
	w := env.rests(t, agentproto.OwnWorkResting)
	if err := env.svc.RemoveInterest(agentproto.BotInterestRemoveInput{ID: id}); err != nil {
		t.Fatal(err)
	}
	if got := env.rests(t, agentproto.OwnWorkGivenUp); got.ID != w.ID || got.Result != "They took it off the list of what they care about." {
		t.Fatalf("work = %+v", got)
	}
	env.clock.Advance(2 * time.Hour)
	env.quiet(t, "after it was taken off the list", 1, 1)
}

// An answer that cannot be used is asked for three times, and then not before
// the next day. The loop needs no guidance of the bot for any of it.
func TestAnUnusableChoiceIsAskedAgain(t *testing.T) {
	env := newOwnEnv(t)
	root, err := env.svc.bots.files.dir(env.bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{agentproto.BotFileAgents, agentproto.BotFileUser, agentproto.BotFileMemory, "HEARTBEAT.md"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env.learned(t, "Slow releases")
	var mu sync.Mutex
	n := 0
	env.own.chooses = func(string) string { mu.Lock(); defer mu.Unlock(); n++; return "I would look at the releases." }
	for i := range ownWorkTries {
		env.until(t, "the next try", func() bool { looks, _, _ := env.own.seen(); return len(looks) == i+1 })
		env.quiet(t, "right after a try", i+1, 0)
		env.clock.Advance(ownWorkRetry)
	}
	env.quiet(t, "after the last try", ownWorkTries, 0)
	view, _ := env.svc.BotOwnWork(agentproto.BotOwnWorkInput{})
	if len(view.Looked) != 1 || view.Looked[0].Error == "" {
		t.Fatalf("looked = %+v", view.Looked)
	}
	env.own.chooses = func(q string) string { return chosen(t, q, "Slow releases", "Why releases are slow") }
	env.clock.Advance(24 * time.Hour)
	env.until(t, "the work of the next day", func() bool { _, taken, _ := env.own.seen(); return len(taken) == 1 })
}

// A step is told where the projects are that its work may be about: those of
// the chats the interest came up in, and those it names.
func TestAStepKnowsTheProjects(t *testing.T) {
	env := newOwnEnv(t)
	var roots []string
	for _, name := range []string{"Shop", "App", "Garden", "商店"} {
		p, _, err := env.svc.AddProject(name, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, p.RootPath)
	}
	work := agentproto.OwnWork{Title: "Why releases of the shop are slow", Goal: "A happy end"}
	it := agentproto.Interest{Subject: "更快地发布商店", Quotes: []agentproto.InterestQuote{{SessionID: env.work.ID}, {Text: "no chat"}}}
	got := strings.Join(env.svc.ownWorkProjects(work, it), "\n")
	mustContain(t, "the projects", got, "- Kong: ", "- Shop: "+roots[0], "- 商店: "+roots[3])
	if strings.Contains(got, "App") || strings.Contains(got, "Garden") || strings.Contains(got, botsProjectName+":") {
		t.Fatalf("projects it has nothing to do with: %s", got)
	}
	mustContain(t, "the step", botownwork.FirstMessage(botownwork.Step{Work: work, Interest: it, Projects: []string{got}, Now: env.clock.Now()}), "Projects of theirs it may be about, to read:\n- ")
}
