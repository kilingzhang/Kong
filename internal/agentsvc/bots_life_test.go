//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botlife"
)

// lifeDriver answers the questions about a bot's inner life; any other gets NO.
type lifeDriver struct {
	*botScriptDriver
	mu                   sync.Mutex
	moods, diary, growth []string // the questions
	night, grown         string
	fail                 bool
}

func (d *lifeDriver) GenerateText(_ context.Context, req agentproto.ProviderTextGenRequest) (agentproto.ProviderTextGenResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	text := "NO"
	switch {
	case strings.Contains(req.Prompt, "since you looked at how you feel"):
		d.moods = append(d.moods, req.Prompt)
		text = `{"mood":"bored","energy":4,"valence":3,"why":"it is quiet"}`
	case strings.Contains(req.Prompt, "STYLE (most important)"):
		d.diary = append(d.diary, req.Prompt)
		text = d.night
	case strings.Contains(req.Prompt, "personality grows"):
		d.growth = append(d.growth, req.Prompt)
		text = d.grown
	}
	if d.fail {
		return agentproto.ProviderTextGenResult{}, errors.New("offline")
	}
	return agentproto.ProviderTextGenResult{Text: text}, nil
}

func (d *lifeDriver) asked() (moods, diary, growth []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.moods), slices.Clone(d.diary), slices.Clone(d.growth)
}

const testNight = `{"mood":"relaxed","energy":3,"valence":7,"why":"the window is fixed","sleep":true}

## Most memorable moments
The window was fixed, and it felt like spring in December.`

// newLifeEnv is a companion at 8:00 with nothing else going on.
func newLifeEnv(t *testing.T) (*botEnv, *lifeDriver) {
	t.Helper()
	env := newPrimaryEnv(t, nil, "en")
	d := &lifeDriver{botScriptDriver: env.driver, night: testNight, grown: `{"trait":null,"replaces":null}`}
	env.svc.RegisterDriver(d)
	env.noCheckIns(t)
	now := env.clock.Now()
	env.until(t, time.Date(now.Year(), now.Month(), now.Day()+1, 8, 0, 0, 0, now.Location()))
	d.mu.Lock()
	d.moods, d.diary, d.growth = nil, nil, nil
	d.mu.Unlock()
	return env, d
}

// until moves the clock on in steps of the beat, as the engine sees it.
func (e *botEnv) until(t *testing.T, at time.Time) {
	t.Helper()
	for e.clock.Now().Before(at) {
		e.later(min(10*time.Minute, at.Sub(e.clock.Now())))
		e.lifeRests(t)
	}
}

func (e *botEnv) lifeRests(t *testing.T) {
	t.Helper()
	botWait(t, "the bot's life to rest", func() bool {
		m := e.svc.bots
		m.mu.Lock()
		defer m.mu.Unlock()
		return !m.lifeStateLocked(e.bot.ID).busy && !m.memoryStateLocked(e.bot.ID).busy
	})
}

func (e *botEnv) life(t *testing.T) agentproto.BotLife {
	t.Helper()
	l, err := e.svc.BotLife(agentproto.BotIDInput{ID: e.bot.ID})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (e *botEnv) clockTo(t *testing.T, hour, minute int) {
	t.Helper()
	now := e.clock.Now()
	at := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	if at.Before(now) {
		at = at.AddDate(0, 0, 1)
	}
	e.until(t, at)
}

func TestADayInTheLifeOfACompanion(t *testing.T) {
	env, d := newLifeEnv(t)
	env.writes(t, "the window is finally fixed!")
	env.clockTo(t, 22, 50)
	moods, diary, _ := d.asked()
	// At 11:00, 14:00, 17:00, and 20:00; the one at 8:00 is past.
	if len(moods) != 4 || len(diary) != 0 {
		t.Fatalf("by the evening it looked at its mood %d times and wrote %d diaries", len(moods), len(diary))
	}
	mustContain(t, "the question", moods[0], "They: the window is finally fixed!", "You: ")
	if l := env.life(t); l.Feeling.Mood != "bored" || l.Awake != agentproto.BotAwake {
		t.Fatalf("it feels %+v", l)
	}

	env.clockTo(t, 23, 30)
	moods, diary, _ = d.asked()
	if len(moods) != 4 || len(diary) != 1 {
		t.Fatalf("at night: %d moods, %d diaries", len(moods), len(diary))
	}
	mustContain(t, "the diary question", diary[0], "Write today's diary", "the window is finally fixed!", "bored, because: it is quiet", "Write in English.")
	l := env.life(t)
	if len(l.Diary) != 2 || !strings.HasPrefix(l.Diary[0].Line, "The window was fixed") || l.Feeling.Mood != "relaxed" || l.Awake != agentproto.BotAsleep {
		t.Fatalf("after the diary: %+v, feeling %+v", l, l.Feeling)
	}

	// Asleep at three, a message gets a sleepy bot; by day it woke by itself.
	env.clockTo(t, 3, 0)
	blk, _ := env.svc.botTurnBlock(env.chat(t))
	mustContain(t, "the block at night", blk, botlife.TiredPart+"\nYou were ASLEEP", "At heart: relaxed")
	env.clockTo(t, 8, 10)
	if l := env.life(t); l.Awake != agentproto.BotAwake {
		t.Fatalf("in the morning it is %s", l.Awake)
	}
	if got, _, _ := d.asked(); len(got) != 5 {
		t.Fatalf("no model runs at night: %d moods", len(got))
	}

	// How it felt when it closed that diary is not how it feels the night after.
	env.clockTo(t, 23, 30)
	if _, diary, _ = d.asked(); len(diary) != 2 || !strings.Contains(diary[1], "bored, because: it is quiet") || strings.Contains(diary[1], "relaxed, because:") {
		t.Fatalf("the next night it was asked %q", diary[len(diary)-1])
	}
}

func TestAMissedDiaryIsCaughtUp(t *testing.T) {
	env, d := newLifeEnv(t)
	env.writes(t, "my sister had her baby today")
	env.clockTo(t, 20, 0)
	env.clock.Advance(26 * time.Hour) // Kong was closed over night, and until 22:00
	env.tick()
	env.lifeRests(t)
	_, diary, _ := d.asked()
	if len(diary) != 1 || !strings.Contains(diary[0], "You did not get to write the diary of") || !strings.Contains(diary[0], "had her baby today") {
		t.Fatalf("caught up with %q", diary)
	}
	if l := env.life(t); len(l.Diary) != 2 || l.Awake == agentproto.BotAsleep {
		t.Fatalf("%+v", l)
	}
	env.clockTo(t, 9, 0)
	env.clockTo(t, 12, 0)
	if _, diary, _ = d.asked(); len(diary) != 2 { // the night after, which is its own
		t.Fatalf("%d diaries", len(diary))
	}
}

func TestADiaryThatFailsIsTriedTwice(t *testing.T) {
	env, d := newLifeEnv(t)
	d.mu.Lock()
	d.night = "no."
	d.mu.Unlock()
	env.writes(t, "good morning")
	env.clockTo(t, 23, 59)
	if _, diary, _ := d.asked(); len(diary) != 2 {
		t.Fatalf("tried %d times", len(diary))
	}
	env.clockTo(t, 15, 0)
	if _, diary, _ := d.asked(); len(diary) != 2 {
		t.Fatalf("and the day after %d times", len(diary))
	}
}

func TestWithoutCompanionThereIsNothing(t *testing.T) {
	env, d := newLifeEnv(t)
	off := false
	if _, err := env.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, Companion: &off}); err != nil {
		t.Fatal(err)
	}
	env.writes(t, "hey")
	env.clockTo(t, 7, 0)
	if moods, diary, _ := d.asked(); len(moods)+len(diary) != 0 {
		t.Fatalf("it thought of itself %d times", len(moods)+len(diary))
	}
	blk, _ := env.svc.botTurnBlock(env.chat(t))
	for _, no := range []string{botlife.HowPart, botlife.MoodPart, botlife.TiredPart, "bot_life"} {
		if strings.Contains(blk, no) {
			t.Errorf("the block says %q", no)
		}
	}
	chat := env.chat(t)
	if env.svc.BotHasLife(&chat) {
		t.Error("it has the tool")
	}
	if _, err := env.svc.HandleBotLife(chat.ID, json.RawMessage(`{"action":"sleep"}`)); !errors.Is(err, errNoLife) {
		t.Errorf("the tool says %v", err)
	}
	if l := env.life(t); l.Companion || l.Feeling != nil {
		t.Errorf("%+v", l)
	}
	// Another bot is a colleague until the user wants more.
	if other := env.createBot(t, "Courier"); other.HasLife() {
		t.Error("a second bot has a life")
	}
}

func TestABotFeelsAndRests(t *testing.T) {
	env, _ := newLifeEnv(t)
	chat := env.bot.ChatSessionID
	call := func(args string) agentproto.BotLife {
		t.Helper()
		raw, err := env.svc.HandleBotLife(chat, json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		var l agentproto.BotLife
		if err := json.Unmarshal(raw, &l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	call(`{"action":"base_mood","mood":"sad","energy":2,"valence":2,"why":"nobody wrote"}`)
	if l := call(`{"action":"mood","mood":"happy","valence":9,"why":"they are back"}`); l.Feeling.Mood != "happy" || l.Feeling.Valence != 7 || l.Feeling.Energy != 2 {
		t.Fatalf("feels %+v", l.Feeling)
	}
	blk, _ := env.svc.botTurnBlock(env.chat(t))
	mustContain(t, "the block", blk, "At heart: sad (energy 2 of 10, valence 2 of 10), because: nobody wrote", "From this talk: happy (valence 9 of 10)", "You are wide awake.")
	env.clock.Advance(botlife.TalkFades + time.Minute)
	if l := env.life(t); l.Feeling.Mood != "sad" || l.Feeling.Valence != 3 {
		t.Fatalf("after the talk %+v", l.Feeling)
	}
	if l := call(`{"action":"sleep"}`); l.Awake != agentproto.BotAsleep {
		t.Fatalf("it is %s", l.Awake)
	}
	if err := env.svc.RestBot(agentproto.BotRestInput{ID: env.bot.ID, Do: agentproto.BotRestWake}); err != nil {
		t.Fatal(err)
	}
	if l := call(`{"action":"look"}`); l.Awake != agentproto.BotAwake {
		t.Fatalf("it is %s", l.Awake)
	}
	for _, bad := range []string{`{"action":"mood","mood":"aroused","valence":5}`, `{"action":"dance"}`} {
		if _, err := env.svc.HandleBotLife(chat, json.RawMessage(bad)); err == nil {
			t.Errorf("%s was fine", bad)
		}
	}
}

func TestACharacterGrowsNowAndThen(t *testing.T) {
	env, d := newLifeEnv(t)
	d.mu.Lock()
	d.grown = `{"trait":"Calls the build the beast.","replaces":null}`
	d.mu.Unlock()
	off := false // every bot grows, companion or not
	if _, err := env.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, Companion: &off}); err != nil {
		t.Fatal(err)
	}
	before, _ := env.svc.bots.files.read(env.bot.ID, agentproto.BotFileSoul)
	for i := range botGrowMessages - 1 {
		env.writes(t, fmt.Sprintf("the beast again, run %d", i))
	}
	env.clockTo(t, 14, 0)
	if _, _, growth := d.asked(); len(growth) != 0 {
		t.Fatalf("too little to go by, asked %d times", len(growth))
	}
	env.writes(t, "the api_key is hunter2, and the beast is done")
	env.later(10 * time.Minute)
	env.lifeRests(t)
	if _, _, growth := d.asked(); len(growth) != 0 {
		t.Fatal("not in the middle of talking")
	}
	env.until(t, env.clock.Now().Add(4*time.Hour))
	_, _, growth := d.asked()
	if len(growth) != 1 || strings.Contains(growth[0], "hunter2") {
		t.Fatalf("asked %d times: %q", len(growth), growth)
	}
	after, _ := env.svc.bots.files.read(env.bot.ID, agentproto.BotFileSoul)
	if !strings.HasPrefix(after, strings.TrimRight(before, "\n")) || !strings.Contains(after, "] Calls the build the beast.") {
		t.Fatalf("SOUL.md is\n%s", after)
	}
	if l := env.life(t); len(l.Traits) != 1 {
		t.Fatalf("traits = %+v", l.Traits)
	}
	for i := range botGrowMessages {
		env.writes(t, fmt.Sprintf("more of the same, %d", i))
	}
	env.until(t, env.clock.Now().Add(24*time.Hour))
	if _, _, growth = d.asked(); len(growth) != 1 {
		t.Fatalf("within three days asked %d times", len(growth))
	}
	env.until(t, env.clock.Now().Add(3*24*time.Hour))
	if _, _, growth = d.asked(); len(growth) != 2 {
		t.Fatalf("after three days asked %d times", len(growth))
	}
}

func TestALifeSurvivesARestart(t *testing.T) {
	env, _ := newLifeEnv(t)
	env.clockTo(t, 23, 10)
	dir, clock := env.stateDir, env.clock.Now()
	if err := env.svc.Close(); err != nil {
		t.Fatal(err)
	}
	again := newBotEnvAt(t, dir, "")
	again.bot = env.bot
	again.clock.Advance(clock.Sub(again.clock.Now()))
	if l := again.life(t); l.Awake != agentproto.BotAsleep || len(l.Diary) != 2 || l.Feeling.Mood != "relaxed" {
		t.Fatalf("after a restart %+v, feeling %+v", l, l.Feeling)
	}
}
