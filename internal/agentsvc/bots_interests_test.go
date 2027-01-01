//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botrt"
)

// interestsDriver answers the nightly question about what the user wrote.
type interestsDriver struct {
	*botScriptDriver
	mu     sync.Mutex
	answer func(question string) (string, error)
	asked  []agentproto.ProviderTextGenRequest
}

func (d *interestsDriver) GenerateText(_ context.Context, req agentproto.ProviderTextGenRequest) (agentproto.ProviderTextGenResult, error) {
	if !strings.Contains(req.Prompt, "What they wrote, by chat:") {
		return agentproto.ProviderTextGenResult{Text: "NO"}, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked = append(d.asked, req)
	text, err := d.answer(req.Prompt)
	return agentproto.ProviderTextGenResult{Text: text}, err
}

func (d *interestsDriver) questions() []agentproto.ProviderTextGenRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.asked)
}

// numberOf is the number a question gives a message or an entry that holds words.
func numberOf(t *testing.T, question, words string) string {
	t.Helper()
	_, shown, _ := strings.Cut(question, "\n\nThe list:")
	for line := range strings.Lines(shown) {
		if m := regexp.MustCompile(`^\[?(\d+)[\].]`).FindStringSubmatch(line); m != nil && strings.Contains(line, words) {
			return m[1]
		}
	}
	t.Errorf("the question does not hold %q:\n%s", words, shown)
	return "0"
}

func newInterestsEnv(t *testing.T, answer func(string) (string, error)) (*botEnv, *interestsDriver) {
	t.Helper()
	env := newPrimaryEnv(t, nil, "en")
	d := &interestsDriver{botScriptDriver: env.driver, answer: answer}
	env.svc.RegisterDriver(d)
	env.noCheckIns(t)
	env.night(t)
	return env, d
}

// night moves the clock to the next morning at four and waits until what the
// user wrote is read.
func (e *botEnv) night(t *testing.T) {
	t.Helper()
	now := e.svc.currentTime()
	next := time.Date(now.Year(), now.Month(), now.Day(), 4, 0, 0, 0, now.Location())
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	e.later(next.Sub(now))
	e.interestsRest(t)
}

func (e *botEnv) interestsRest(t *testing.T) {
	t.Helper()
	botWait(t, "the reading to end", func() bool {
		e.svc.bots.mu.Lock()
		defer e.svc.bots.mu.Unlock()
		return !e.svc.bots.meta.Interests.busy
	})
}

func (e *botEnv) cares(t *testing.T, botID string) (out []string) {
	t.Helper()
	view, err := e.svc.BotInterests(agentproto.BotInterestsInput{BotID: botID})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range view.Interests {
		out = append(out, it.State+": "+it.Subject)
	}
	return out
}

func text(s string) *string { return &s }

// What they come back to on a second day is on the list, with their words, and
// both the bot and its helpers begin with it. What agents and Kong wrote is
// not read.
func TestInterestsAreLearnedAtNight(t *testing.T) {
	env, d := newInterestsEnv(t, nil)
	d.answer = func(q string) (string, error) {
		if strings.Contains(q, "mentioned on one day so far") {
			return fmt.Sprintf(`[{"op":"seen","number":%s,"said":[{"message":%s,"quote":"still far too slow"}]}]`, numberOf(t, q, "A fast release"), numberOf(t, q, "still far too slow")), nil
		}
		return fmt.Sprintf(`[{"op":"add","subject":"A fast release","about":"it takes far too long","kind":"worry","said":[{"message":%s,"quote":"takes an hour"}]}]`, numberOf(t, q, "takes an hour")), nil
	}
	ctx := context.Background()
	if n := len(d.questions()); n != 0 {
		t.Fatalf("a night without a word cost %d questions", n)
	}
	env.later(5 * time.Hour)
	env.svc.HearUser(ctx, env.work.ID, "This release takes an hour, why is that?\nThe password is hunter2")
	env.svc.HearUser(ctx, env.work.ID, "ok")
	env.svc.HearUser(AsAgentCall(ctx), env.work.ID, "An agent wrote this with a tool")
	env.svc.HearUser(ctx, env.work.ID, agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSessionMessage, Body: "Kong wrote this about a session"}))
	env.svc.HearUser(ctx, env.bot.ChatSessionID, "How is the release going today?")
	env.night(t)
	qs := d.questions()
	if len(qs) != 1 || qs[0].Effort != "low" {
		t.Fatalf("%d questions: %+v", len(qs), qs)
	}
	mustContain(t, "the question", qs[0].Prompt, "The list: empty.", "# Fix release script (project Kong)", "This release takes an hour, why is that?", "# with their assistant", "How is the release going today?")
	for _, no := range []string{"hunter2", "An agent wrote this", "Kong wrote this"} {
		if strings.Contains(qs[0].Prompt, no) {
			t.Errorf("the question holds %q", no)
		}
	}
	if got := env.cares(t, env.bot.ID); len(got) != 0 {
		t.Fatalf("one mention made %q", got)
	}

	env.later(6 * time.Hour)
	env.svc.HearUser(ctx, env.work.ID, "the release is still far too slow")
	env.night(t)
	if qs = d.questions(); len(qs) != 2 || strings.Contains(qs[1].Prompt, "takes an hour, why") {
		t.Fatalf("%d questions, or what was read before is read again", len(qs))
	}
	view, err := env.svc.BotInterests(agentproto.BotInterestsInput{BotID: env.bot.ID})
	if err != nil || len(view.Interests) != 1 || view.Reader != env.bot.ID || view.ReadMs == 0 || view.Reading || view.Error != "" {
		t.Fatalf("view = %+v, %v", view, err)
	}
	it := view.Interests[0]
	if it.State != agentproto.InterestActive || len(it.Quotes) != 2 || it.Quotes[0].Text != "takes an hour" || it.Quotes[1].Text != "still far too slow" || it.Quotes[1].SessionID != env.work.ID {
		t.Fatalf("interest = %+v", it)
	}
	block, _ := env.svc.botTurnBlock(env.chat(t))
	mustContain(t, "the block", block, botInterestsPart+"\n- A fast release: it takes far too long")
	first := env.svc.helperFirstMessage(env.bot.Bot, &botWaitingHelper{In: sessionStartMCPInput{Prompt: "Look into it."}})
	mustContain(t, "a helper's first message", first, botHelperInterestsPart+"\n- A fast release: it takes far too long")
	// A night with nothing new asks nothing and keeps the list.
	env.night(t)
	if n := len(d.questions()); n != 2 {
		t.Fatalf("a quiet night made it %d questions", n)
	}
}

// What the user says about the list counts, at once and for good.
func TestTheUserChangesInterests(t *testing.T) {
	env, d := newInterestsEnv(t, nil)
	svc := env.svc
	other := env.createBot(t, "Other")
	mine, err := svc.SaveInterest(agentproto.BotInterestSaveInput{Subject: text("  A  tidy desk "), Kind: text("plan")})
	if err != nil || mine.Subject != "A tidy desk" || mine.State != agentproto.InterestActive || !mine.ByUser || !mine.Worded {
		t.Fatalf("added %+v, %v", mine, err)
	}
	own, err := svc.SaveInterest(agentproto.BotInterestSaveInput{Subject: text("Sleeping better"), BotID: env.bot.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got := env.cares(t, other.ID); !slices.Equal(got, []string{"active: A tidy desk"}) {
		t.Fatalf("another bot sees %q", got)
	}
	if got := env.cares(t, env.bot.ID); len(got) != 2 {
		t.Fatalf("its own bot sees %q", got)
	}
	block, _ := svc.botTurnBlock(env.chat(t))
	mustContain(t, "the block", block, "- Sleeping better", "- A tidy desk")

	// A model that rewords it, or says it again after it was removed, changes nothing.
	d.answer = func(q string) (string, error) {
		return fmt.Sprintf(`[{"op":"seen","number":%s,"subject":"Cleaning","said":[1]}, {"op":"add","subject":"a tidy desk","said":[1]}]`, numberOf(t, q, "A tidy desk")), nil
	}
	env.later(time.Hour)
	svc.HearUser(context.Background(), env.work.ID, "my desk is a mess once more")
	if err := svc.ReadInterests(); err != nil {
		t.Fatal(err)
	}
	env.interestsRest(t)
	if got := env.cares(t, ""); !slices.Equal(got, []string{"active: A tidy desk"}) {
		t.Fatalf("after a model reworded it: %q", got)
	}
	if _, err := svc.SaveInterest(agentproto.BotInterestSaveInput{ID: mine.ID, State: text(agentproto.InterestResting)}); err != nil {
		t.Fatal(err)
	}
	if err := svc.RemoveInterest(agentproto.BotInterestRemoveInput{ID: own.ID}); err != nil {
		t.Fatal(err)
	}
	if got := env.cares(t, env.bot.ID); !slices.Equal(got, []string{"resting: A tidy desk"}) {
		t.Fatalf("after resting one and removing one: %q", got)
	}
	if block, _ := svc.botTurnBlock(env.chat(t)); strings.Contains(block, "tidy desk") || strings.Contains(block, botInterestsPart) {
		t.Fatal("the bot still begins with what rests")
	}
	if err := svc.RemoveInterest(agentproto.BotInterestRemoveInput{ID: mine.ID}); err != nil {
		t.Fatal(err)
	}
	env.later(time.Hour)
	svc.HearUser(context.Background(), env.work.ID, "that desk again, so messy")
	if err := svc.ReadInterests(); err != nil {
		t.Fatal(err)
	}
	env.interestsRest(t)
	if got := env.cares(t, env.bot.ID); len(got) != 0 {
		t.Fatalf("a removed one came back: %q", got)
	}

	for name, in := range map[string]agentproto.BotInterestSaveInput{
		"nothing": {}, "no words": {Subject: text(" ")}, "too long": {Subject: text(strings.Repeat("x", 81))},
		"a secret": {Subject: text("my password is hunter2")}, "a kind": {Subject: text("x"), Kind: text("hobby")},
		"a state": {Subject: text("x"), State: text("removed")}, "an id": {ID: "care-none", State: text("active")},
	} {
		var bad *agentproto.BotInvalidError
		if _, err := svc.SaveInterest(in); !errors.As(err, &bad) {
			t.Errorf("%s was taken: %v", name, err)
		}
	}
}

// A model that fails is asked again, and what it read is not read twice.
func TestReadingInterestsIsTriedAgain(t *testing.T) {
	env, d := newInterestsEnv(t, nil)
	d.answer = func(string) (string, error) { return "", errors.New("the model is away") }
	env.svc.HearUser(context.Background(), env.work.ID, "I want a quieter keyboard")
	env.night(t)
	view, _ := env.svc.BotInterests(agentproto.BotInterestsInput{})
	if view.Error != "the model is away" {
		t.Fatalf("view = %+v", view)
	}
	env.later(time.Minute)
	env.interestsRest(t)
	if n := len(d.questions()); n != 1 {
		t.Fatalf("asked %d times within a minute", n)
	}
	d.answer = func(string) (string, error) { return "[]", nil }
	env.later(botMemoryRetry)
	env.interestsRest(t)
	view, _ = env.svc.BotInterests(agentproto.BotInterestsInput{})
	if n := len(d.questions()); n != 2 || view.Error != "" || view.ReadMs == 0 {
		t.Fatalf("asked %d times, view = %+v", n, view)
	}
	env.night(t)
	if n := len(d.questions()); n != 2 {
		t.Fatalf("read it again: %d questions", n)
	}
}

// Switched off, Kong keeps nothing they write and forgets what it kept, and a
// chat they delete takes its words along.
func TestWordsAreForgotten(t *testing.T) {
	env, _ := newInterestsEnv(t, nil)
	svc, ctx := env.svc, context.Background()
	kept := func() (out []string) {
		res, err := svc.UserWords(agentproto.UserWordsInput{})
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range res.Words {
			out = append(out, w.Text)
		}
		return out
	}
	gone, _, err := svc.CreateSession(env.work.ProjectID, "Another", "", "")
	if err != nil {
		t.Fatal(err)
	}
	svc.HearUser(ctx, gone.ID, "words in a chat that goes")
	svc.HearUser(ctx, env.work.ID, "words in a chat that stays")
	if _, err := svc.DeleteSession(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	if got := kept(); !slices.Equal(got, []string{"words in a chat that stays"}) {
		t.Fatalf("kept %q", got)
	}
	svc.SetBotSenses(agentproto.BotAttentionSetInput{Senses: agentproto.BotSenses{WordsOff: true}})
	svc.HearUser(ctx, env.work.ID, "words nobody may keep")
	if err := svc.ReadInterests(); err == nil {
		t.Fatal("it reads although that is off")
	}
	svc.SetBotSenses(agentproto.BotAttentionSetInput{})
	if got := kept(); len(got) != 0 {
		t.Fatalf("kept %q", got)
	}
	svc.HearUser(ctx, env.work.ID, "words from after that")
	if err := svc.ClearBotAttention(); err != nil {
		t.Fatal(err)
	}
	if got := kept(); len(got) != 0 {
		t.Fatalf("kept %q", got)
	}
}

// Two computers: what the user wrote on one is read by the primary bot on the
// other, and both have the same list, whichever one it is changed on.
func TestInterestsOnTwoComputers(t *testing.T) {
	ctx := context.Background()
	mac, d := newInterestsEnv(t, nil)
	studio := newBotEnvAt(t, t.TempDir(), "")
	studioBot := studio.createBot(t, "Helper of the studio")
	var mu sync.Mutex
	online := true
	services := map[string]*Service{"mac": mac.svc, "studio": studio.svc}
	setOnline := func(on bool) {
		mu.Lock()
		online = on
		mu.Unlock()
	}
	for self, svc := range services {
		there := func(id string) (*Service, error) {
			mu.Lock()
			defer mu.Unlock()
			if !online || services[id] == nil {
				return nil, ErrPeerOffline
			}
			return services[id], nil
		}
		svc.SetBotDevices(func() []BotDevice {
			mu.Lock()
			defer mu.Unlock()
			var out []BotDevice
			for _, id := range []string{"mac", "studio"} {
				out = append(out, BotDevice{HostID: id, Name: id, Online: id == self || online, Self: id == self})
			}
			return out
		})
		svc.SetPeerNoteDeliverer(func(ctx context.Context, to string, notes []agentproto.PeerNote) (int64, error) {
			peer, err := there(to)
			if err != nil {
				return 0, err
			}
			return peer.ApplyPeerNotes(ctx, agentproto.DeliverPeerNotesInput{From: self, Notes: notes})
		})
		svc.SetBotComputers(BotComputers{
			Words: func(_ context.Context, id string, in agentproto.UserWordsInput) (agentproto.UserWordsResult, error) {
				peer, err := there(id)
				if err != nil {
					return agentproto.UserWordsResult{}, err
				}
				return peer.UserWords(in)
			},
			Interests: func(_ context.Context, id string) (agentproto.InterestsNote, error) {
				peer, err := there(id)
				if err != nil {
					return agentproto.InterestsNote{}, err
				}
				return peer.AllInterests()
			},
		})
	}
	d.answer = func(q string) (string, error) {
		return fmt.Sprintf(`[{"op":"add","subject":"The game","kind":"project","said":[%s,%s]}]`, numberOf(t, q, "the map of my game"), numberOf(t, q, "the hero of my game")), nil
	}
	proj, _, err := studio.svc.AddProject("Game", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	chat, _, err := studio.svc.CreateSession(proj.ID, "Hero", "", "")
	if err != nil {
		t.Fatal(err)
	}
	// The mac is a day ahead, and its next night is still to come.
	studio.svc.HearUser(ctx, chat.ID, "the hero of my game looks odd")
	studio.later(44 * time.Hour)
	mac.later(5 * time.Hour)
	mac.svc.HearUser(ctx, mac.work.ID, "the map of my game is too small")
	mac.night(t)
	want := []string{"active: The game"}
	if got := mac.cares(t, ""); !slices.Equal(got, want) {
		t.Fatalf("the mac has %q", got)
	}
	botWait(t, "the list on the studio", func() bool { return slices.Equal(studio.cares(t, studioBot.ID), want) })
	view, _ := studio.svc.BotInterests(agentproto.BotInterestsInput{})
	if q := view.Interests[0].Quotes; len(q) != 2 || q[0].Device != "studio" || q[1].Device != "mac" || view.Reader != "" {
		t.Fatalf("the studio's view = %+v", view)
	}
	if err := studio.svc.ReadInterests(); err == nil {
		t.Fatal("the studio reads although the primary bot is on the mac")
	}

	// Removed on the studio while the mac is off, it goes on the mac as well.
	setOnline(false)
	if err := studio.svc.RemoveInterest(agentproto.BotInterestRemoveInput{ID: view.Interests[0].ID}); err != nil {
		t.Fatal(err)
	}
	setOnline(true)
	studio.svc.PeerConnected("mac")
	botWait(t, "the mac to hear of it", func() bool { return len(mac.cares(t, "")) == 0 })

	// A computer that knows nothing yet asks for the list.
	if _, err := mac.svc.SaveInterest(agentproto.BotInterestSaveInput{Subject: text("A new keyboard")}); err != nil {
		t.Fatal(err)
	}
	fresh := newBotEnvAt(t, t.TempDir(), "")
	fresh.createBot(t, "New")
	fresh.svc.SetBotDevices(func() []BotDevice {
		return []BotDevice{{HostID: "fresh", Online: true, Self: true}, {HostID: "mac", Online: true}, {HostID: "off"}}
	})
	fresh.svc.SetBotComputers(BotComputers{Interests: func(_ context.Context, id string) (agentproto.InterestsNote, error) { return mac.svc.AllInterests() }})
	fresh.tick()
	botWait(t, "the list on the new computer", func() bool { return slices.Equal(fresh.cares(t, ""), []string{"active: A new keyboard"}) })
}

// A long list keeps to its share of what a conversation begins with.
func TestInterestsKeepToTheirShare(t *testing.T) {
	env, _ := newInterestsEnv(t, nil)
	for i := range 30 {
		if _, err := env.svc.SaveInterest(agentproto.BotInterestSaveInput{Subject: text(fmt.Sprintf("第%d件我一直在意的事情", i)), About: text(strings.Repeat("想要它更好", 10))}); err != nil {
			t.Fatal(err)
		}
	}
	part := env.svc.interestsPart(env.bot.ID, botInterestsPart).Text()
	if n := botrt.Tokens(part); n > botrt.BudgetInterests || n < botrt.BudgetInterests*3/4 {
		t.Fatalf("%d tokens of %d", n, botrt.BudgetInterests)
	}
	if strings.Contains(part, "Cut here") {
		t.Fatal("a line was cut")
	}
}
