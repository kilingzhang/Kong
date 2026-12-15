//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"slices"
	"testing"
	"time"
)

func desktop(id string, set func(*agentproto.BotPresenceInput)) agentproto.BotPresenceInput {
	p := agentproto.BotPresenceInput{ClientID: id, Platform: "darwin", InUse: true}
	if set != nil {
		set(&p)
	}
	return p
}

func TestRouteBotNotice(t *testing.T) {
	const bot = "bot_1"
	idle := func(p *agentproto.BotPresenceInput) { p.InUse = false }
	watching := func(p *agentproto.BotPresenceInput) { p.Focused, p.BotID = true, bot }
	for _, tc := range []struct {
		name     string
		clients  []agentproto.BotPresenceInput
		needsYou bool
		want     botNoticeRoute
	}{
		{name: "nothing is open", want: botNoticeRoute{phone: true}},
		{name: "a desktop in use", clients: []agentproto.BotPresenceInput{desktop("mac", nil)}, want: botNoticeRoute{clients: []string{"mac"}, delay: botPhoneDelay}},
		{name: "a desktop in use, and the bot waits", clients: []agentproto.BotPresenceInput{desktop("mac", nil)}, needsYou: true, want: botNoticeRoute{clients: []string{"mac"}, phone: true, delay: botPhoneDelay}},
		{name: "the desktop used last", clients: []agentproto.BotPresenceInput{
			desktop("mac", func(p *agentproto.BotPresenceInput) { p.IdleSeconds = 200 }), desktop("pc", nil),
		}, want: botNoticeRoute{clients: []string{"pc"}, delay: botPhoneDelay}},
		{name: "nobody is at the desktops", clients: []agentproto.BotPresenceInput{
			desktop("pc", idle), desktop("mac", idle), desktop("open", func(p *agentproto.BotPresenceInput) { p.InUse, p.Focused = false, true }),
		}, want: botNoticeRoute{clients: []string{"mac", "pc"}, phone: true}},
		{name: "looking at the bot", clients: []agentproto.BotPresenceInput{desktop("pc", nil), desktop("mac", watching)}, needsYou: true, want: botNoticeRoute{seen: true}},
		{name: "left open on the bot", clients: []agentproto.BotPresenceInput{
			desktop("mac", func(p *agentproto.BotPresenceInput) { watching(p); idle(p) }),
		}, want: botNoticeRoute{phone: true}},
		{name: "looking at the bot on the phone", clients: []agentproto.BotPresenceInput{{ClientID: "phone", Platform: "ios", Focused: true, BotID: bot}}, want: botNoticeRoute{seen: true}},
		{name: "another chat on the phone", clients: []agentproto.BotPresenceInput{{ClientID: "phone", Platform: "ios", Focused: true}}, want: botNoticeRoute{phone: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
			var clients []botPresence
			for _, p := range tc.clients {
				clients = append(clients, botPresence{BotPresenceInput: p, lastInput: now.Add(-time.Duration(p.IdleSeconds) * time.Second)})
			}
			got := routeBotNotice(clients, bot, tc.needsYou)
			if !slices.Equal(got.clients, tc.want.clients) || got.phone != tc.want.phone || got.seen != tc.want.seen || (got.delay != tc.want.delay) {
				t.Fatalf("route = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// askBot has the bot's chat wait for an answer until the returned function is called.
func (e *botEnv) askBot(t *testing.T, question string) (answer func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = e.svc.waitPendingRequest(ctx, agentproto.PendingRequest{
			ID: "req-" + question, SessionID: e.bot.ChatSessionID, Kind: agentproto.PendingRequestUserInput,
			Questions: []agentproto.PendingQuestion{{ID: "q", Question: question}},
		}, nil, func(agentproto.RequestDecision) (any, string, error) { return nil, "answered", nil })
	}()
	return func() { cancel(); <-done }
}

// The bots write in the language of the app in front, not of one in the background.
func TestBotsFollowTheAppsLanguage(t *testing.T) {
	env := newBotEnv(t, nil)
	says := func(language string, focused bool) string {
		env.svc.SetBotPresence(desktop("mac", func(p *agentproto.BotPresenceInput) { p.Language, p.Focused = language, focused }))
		b, _ := env.svc.Bot(env.bot.ID)
		return b.Language
	}
	if got := says("zh-Hans", true); got != "zh-Hans" {
		t.Fatalf("language = %q, want the app's", got)
	}
	if got := says("en", false) + says("", true); got != "zh-Hanszh-Hans" {
		t.Fatalf("an app in the background, or an old one, changed the language: %q", got)
	}
	if got := says("en", true); got != "en" {
		t.Fatalf("language = %q, want the app's", got)
	}
}

func TestBotNoticeGoesWhereTheUserIs(t *testing.T) {
	env := newBotEnv(t, nil)
	env.svc.SetBotPresence(desktop("mac", nil))

	env.driver.push(botTurnStep{reply: "The release is out."})
	env.say(t, "Tell me when the release is out")
	botWait(t, "the desktop's notice", func() bool { return len(env.seenNotices()) == 1 })
	n := env.seenNotices()[0]
	if n.BotID != env.bot.ID || n.ChatSessionID != env.bot.ChatSessionID || n.Title != "Watcher" || n.Text != "The release is out." || n.NeedsYou || !slices.Equal(n.ClientIDs, []string{"mac"}) {
		t.Fatalf("notice = %+v", n)
	}
	env.svc.SetBotPresence(desktop("mac", nil))
	env.later(10 * time.Minute)
	if got := env.seenAlerts(); len(got) != 0 {
		t.Fatalf("the phone was told of a finished task while the desktop is in use: %+v", got)
	}

	// Opening the chat takes the notice back.
	env.svc.SetBotPresence(desktop("mac", func(p *agentproto.BotPresenceInput) { p.Focused, p.BotID = true, env.bot.ID }))
	botWait(t, "the notice to go", func() bool { all := env.seenNotices(); return len(all) == 2 && all[1].Clear })

	// While they are looking, there is nothing to tell.
	env.say(t, "Thanks")
	time.Sleep(60 * time.Millisecond)
	if got := env.seenNotices(); len(got) != 2 {
		t.Fatalf("a notice for a chat on screen: %+v", got)
	}
}

func TestBotThatWaitsReachesThePhone(t *testing.T) {
	env := newBotEnv(t, nil)
	env.svc.SetBotPresence(desktop("mac", nil))
	answer := env.askBot(t, "Which account?")
	defer answer()
	botWait(t, "the desktop's notice", func() bool { return len(env.seenNotices()) == 1 })
	if n := env.seenNotices()[0]; !n.NeedsYou || n.Text != "Which account?" {
		t.Fatalf("notice = %+v", n)
	}
	env.later(2 * time.Minute)
	if got := env.seenAlerts(); len(got) != 0 {
		t.Fatalf("the phone was told after two minutes: %+v", got)
	}

	// The relay is down at first, then takes it. It is told once.
	env.mu.Lock()
	env.alertErr, env.alertRetry = errors.New("relay is down"), true
	env.mu.Unlock()
	env.later(time.Minute)
	botWait(t, "the first try", func() bool { return len(env.seenAlerts()) == 1 })
	env.mu.Lock()
	env.alertErr = nil
	env.mu.Unlock()
	env.later(botPhoneRetry)
	botWait(t, "the second try", func() bool { return len(env.seenAlerts()) == 2 })
	botWait(t, "the alert to count as sent", func() bool { return env.phoneAt() == 0 })
	env.later(10 * time.Minute)
	if got := env.seenAlerts(); len(got) != 2 || got[1].Text != "Which account?" || got[1].Title != "Watcher" {
		t.Fatalf("alerts = %+v", got)
	}
}

func TestBotNoticeSurvivesARestartAndGivesUp(t *testing.T) {
	stateDir := t.TempDir()
	env := newBotEnvAt(t, stateDir, "")
	env.bot = env.createBot(t, "Watcher")
	env.mu.Lock()
	env.alertErr, env.alertRetry = errors.New("offline"), true
	env.mu.Unlock()
	env.svc.noticeBot(env.bot.ID, "Which account?", true)
	botWait(t, "the first try", func() bool { return len(env.seenAlerts()) > 0 })
	_ = env.svc.Close()

	env2 := newBotEnvAt(t, stateDir, "")
	env2.bot = env.bot
	env2.later(2 * time.Minute)
	botWait(t, "the alert after a restart", func() bool { return len(env2.seenAlerts()) == 1 })

	env2.mu.Lock()
	env2.alertErr, env2.alertRetry = errors.New("offline"), true
	env2.mu.Unlock()
	env2.svc.noticeBot(env.bot.ID, "Still there?", true)
	botWait(t, "the next alert", func() bool { return len(env2.seenAlerts()) == 2 })
	env2.later(time.Hour)
	env2.later(time.Minute)
	if got := env2.seenAlerts(); len(got) != 2 {
		t.Fatalf("an hour later the phone still hears of it: %+v", got)
	}
}

func TestBotNotificationsOff(t *testing.T) {
	env := newBotEnv(t, nil)
	off := true
	if _, err := env.svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, NotificationsOff: &off}); err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	if v := env.view(t, env.bot.ID); !v.NotificationsOff {
		t.Fatal("the bot's notifications are still on")
	}
	env.svc.SetBotPresence(desktop("mac", nil))
	env.say(t, "Hello")
	env.later(10 * time.Minute)
	time.Sleep(60 * time.Millisecond)
	if n, a := env.seenNotices(), env.seenAlerts(); len(n) != 0 || len(a) != 0 {
		t.Fatalf("told although notifications are off: %+v %+v", n, a)
	}
}

// phoneAt is when the phone hears of the bot, 0 when it does not.
func (e *botEnv) phoneAt() int64 {
	m := e.svc.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if n := m.meta.Notices[e.bot.ID]; n != nil {
		return n.PhoneAtMs
	}
	return 0
}
