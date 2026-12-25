//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// How the questions about the screen are told from others.
const (
	screenPrompt  = "one session of a user's on-screen activity"
	journalPrompt = "first-person work journal"
)

// screenAnswers is what the small model says to questions about the screen.
type screenAnswers struct {
	mu     sync.Mutex
	sense  string
	report string
	asked  []string
}

func (a *screenAnswers) answer(prompt string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case strings.Contains(prompt, screenPrompt):
		a.asked = append(a.asked, prompt)
		if a.sense == "" {
			return "", errors.New("offline")
		}
		return a.sense, nil
	case strings.Contains(prompt, journalPrompt):
		a.asked = append(a.asked, prompt)
		return a.report, nil
	}
	return "NO", nil
}

func (a *screenAnswers) says(sense string) (asked int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sense = sense
	return len(a.asked)
}

func span(id string, from, to time.Time, words string) agentproto.ActivitySpan {
	return agentproto.ActivitySpan{
		ID: id, DeviceName: "Desk", StartMs: from.UnixMilli(), EndMs: to.UnixMilli(), Pictures: 4,
		Apps:  []agentproto.ActivityApp{{ID: "com.apple.dt.Xcode", Name: "Xcode", Ms: to.Sub(from).Milliseconds()}},
		Words: []agentproto.ActivityLine{{AtMs: from.UnixMilli(), App: "Xcode", Text: words}},
	}
}

const loginSense = `{"worth":true,"title":"Fix the login screen","description":"The keyboard covered the button.","project":"shop","topics":["login"],
	"highlights":["Fixed the keyboard"],"entities":{},"memoryCandidates":[{"type":"project","content":"The shop app supports iOS 18 and later."},{"type":"user","content":"Their password: hunter2"}]}`

func TestScreenMemory(t *testing.T) {
	a := &screenAnswers{report: "# A good day"}
	env, _ := newMemoryEnv(t, a.answer)
	svc := env.svc
	now := svc.currentTime()
	take := func(s agentproto.ActivitySpan) {
		t.Helper()
		if err := svc.applyActivity(context.Background(), "desk", s); err != nil {
			t.Fatal(err)
		}
	}
	take(span("act_1", now.Add(-40*time.Minute), now.Add(-30*time.Minute), "The button is hidden"))
	take(span("act_2", now.Add(-28*time.Minute), now.Add(-20*time.Minute), "Invoice 77"))
	take(span("act_3", now.Add(-3*time.Minute), now.Add(-2*time.Minute), "still going"))

	// Without a model everything waits, and is tried again later.
	svc.sortActivity(0)
	svc.sortActivity(0)
	if n := a.says(loginSense); n != 1 {
		t.Fatalf("asked %d times without an answer", n)
	}
	env.later(activityRetry + time.Minute)
	svc.sortActivity(0)
	got, err := svc.ActivitySession(agentproto.ActivityAskInput{ID: "act_1"})
	if err != nil || got.Status != agentproto.ActivityAnalyzed || got.Title != "Fix the login screen" || len(got.Words) != 2 || got.Device != "desk" {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := svc.ActivitySession(agentproto.ActivityAskInput{ID: "act_2"}); err == nil {
		t.Error("a span that went on with another is still there")
	}
	facts := env.remembers(t)
	if !slices.Contains(facts, "The shop app supports iOS 18 and later.") || slices.ContainsFunc(facts, func(f string) bool { return strings.Contains(f, "hunter2") }) {
		t.Errorf("remembers %v", facts)
	}

	// The bot's next turn knows what the message may be about.
	chat := env.chat(t)
	reads := func() string { block, _ := svc.botTurnBlock(chat); return block }
	svc.noteBotTalk(chat.ID, botTalkUser, "is the login screen done?")
	mustContain(t, "the turn", reads(), "for 20m: Fix the login screen [shop]", "agent.bots.activity.report")
	svc.noteBotTalk(chat.ID, botTalkUser, "hello!")
	mustContain(t, "the turn after a hello", reads(), "Fix the login screen", "The user just said hello")
	svc.noteBotTalk(chat.ID, env.bot.Name, "Hey you.")
	if strings.Contains(reads(), "said hello") {
		t.Error("a turn nobody wrote for greets them")
	}

	if out, _ := svc.ActivityDigest(agentproto.ActivityAskInput{}); !strings.Contains(out.Text, "act_1") {
		t.Errorf("digest %q", out.Text)
	}
	if out, _ := svc.SearchActivity(agentproto.ActivityAskInput{Query: "invoice"}); !strings.Contains(out.Text, "Invoice 77") || !strings.Contains(out.Text, "Desk") {
		t.Errorf("search %q", out.Text)
	}
	day := time.UnixMilli(got.StartMs).In(svc.botNow().Location()).Format("2006-01-02")
	for range 2 {
		out, err := svc.ActivityReport(agentproto.ActivityAskInput{Day: day})
		if err != nil || out.Text != "# A good day" {
			t.Fatalf("report %q, %v", out.Text, err)
		}
	}
	if _, err := svc.ActivityReport(agentproto.ActivityAskInput{Day: "someday"}); err == nil {
		t.Error("a day that is none was taken")
	}

	// A Mac that forgets takes everything along, whatever it was called.
	if err := svc.applyActivityGone(context.Background(), "desk", agentproto.ActivityGone{Device: "other"}); err != nil {
		t.Fatal(err)
	}
	if out, _ := svc.SearchActivity(agentproto.ActivityAskInput{Query: "invoice"}); strings.Contains(out.Text, "77") {
		t.Error("it is not forgotten")
	}
}

// The Mac that watches and the computer of the primary bot can be two.
func TestSpansGoToThePrimaryBot(t *testing.T) {
	env, _ := newMemoryEnv(t, (&screenAnswers{}).answer)
	svc := env.svc
	svc.passSpanOn(agentproto.ActivitySpan{ID: "act_tiny"})
	now := svc.currentTime()
	svc.passSpanOn(span("act_9", now.Add(-time.Hour), now, "hello"))
	botWait(t, "the span", func() bool { _, ok := svc.activityWithWords("act_9"); return ok })
	if _, ok := svc.activityWithWords("act_tiny"); ok {
		t.Error("a span with nothing in it was kept")
	}

	yes, no := true, false
	before := svc.BotActivity()
	if before.On || !slices.Contains(before.HiddenApps, "com.apple.Passwords") || before.MaxGB != 10 {
		t.Fatalf("starts as %+v", before)
	}
	gb := 5
	set, err := svc.SetBotActivity(agentproto.ActivitySetInput{On: &yes, MaxGB: &gb, HideWords: &[]string{" acme ", ""}})
	if err != nil || !set.On || set.MaxGB != 5 || !slices.Equal(set.HideWords, []string{"acme"}) || len(set.HiddenApps) != len(before.HiddenApps) {
		t.Fatalf("set %+v, %v", set, err)
	}
	if _, err := svc.SetBotActivity(agentproto.ActivitySetInput{On: &no}); err != nil {
		t.Fatal(err)
	}
	bad := 0
	if _, err := svc.SetBotActivity(agentproto.ActivitySetInput{MaxGB: &bad}); err == nil {
		t.Error("no room at all was taken")
	}
	svc.bots.mu.Lock()
	raw, _ := json.Marshal(svc.bots.meta)
	svc.bots.mu.Unlock()
	if !strings.Contains(string(raw), `"hide_words":["acme"]`) {
		t.Error("the settings are not kept")
	}
}

// Without the primary bot here, spans, messages, and forgetting go to its
// computer, which may be away, and nowhere before Kong found it.
func TestPrimaryBotElsewhere(t *testing.T) {
	env, _ := newMemoryEnv(t, (&screenAnswers{}).answer)
	svc := env.svc
	if err := svc.DeleteBot(context.Background(), env.bot.ID); err != nil {
		t.Fatal(err)
	}
	svc.SetBotDevices(func() []BotDevice {
		return []BotDevice{{HostID: "me", Name: "Desk", Online: true, Self: true}, {HostID: "off", Name: "Old"}, {HostID: "studio", Name: "Studio", Online: true}}
	})
	at := ""
	var mu sync.Mutex
	svc.SetBotComputers(BotComputers{HasPrimary: func(_ context.Context, id string) (bool, error) {
		mu.Lock()
		defer mu.Unlock()
		return id == at, nil
	}})
	notes := func() (kinds []string) {
		rows, err := svc.db.ListPeerNotes("studio", 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			kinds = append(kinds, r.Kind)
		}
		return kinds
	}
	if _, ok := svc.primaryHome(); ok {
		t.Fatal("found a bot that is nowhere")
	}
	mu.Lock()
	at = "studio"
	mu.Unlock()
	env.later(primaryHomeFor + time.Minute)
	now := svc.currentTime()
	svc.passSpanOn(span("act_1", now.Add(-time.Hour), now, "hello"))
	botWait(t, "the span to go", func() bool { return len(notes()) == 1 })
	svc.receive(agentproto.Inbound{Source: agentproto.InboundMail, From: "mina", Text: "hi"})
	botWait(t, "the message to go", func() bool { return len(notes()) == 2 })
	if _, err := svc.ForgetBotActivity(); err != nil {
		t.Fatal(err)
	}
	if got := notes(); !slices.Equal(got, []string{agentproto.PeerNoteActivity, agentproto.PeerNoteInbound, agentproto.PeerNoteActivityGone}) {
		t.Fatalf("sent %v", got)
	}
	rows, _ := svc.db.ListPeerNotes("studio", 1)
	var sent agentproto.ActivitySpan
	if json.Unmarshal([]byte(rows[0].BodyJSON), &sent) != nil || sent.Device != "me" || sent.DeviceName != "Desk" {
		t.Errorf("the span names %q, %q", sent.Device, sent.DeviceName)
	}
}
