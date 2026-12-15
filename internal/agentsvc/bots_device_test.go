//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func withApps(id, platform, device string, apps agentproto.DeviceApps) agentproto.BotPresenceInput {
	return agentproto.BotPresenceInput{ClientID: id, Platform: platform, Device: device, Focused: true, Apps: apps}
}

func TestPickBotDevice(t *testing.T) {
	const bot = "bot_1"
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	open := func(in agentproto.BotPresenceInput, idle time.Duration) botPresence {
		return botPresence{BotPresenceInput: in, lastInput: now.Add(-idle)}
	}
	allowed, ask := agentproto.DeviceApps{Calendar: "allowed"}, agentproto.DeviceApps{Calendar: "ask"}
	mac := withApps("mac", "darwin", "Studio", ask)
	laptop := withApps("laptop", "darwin", "Ann's Laptop", allowed)
	phone := withApps("phone", "ios", "Ann's iPhone", agentproto.DeviceApps{Alarms: "allowed", Health: "ask"})
	away := phone
	away.Focused = false
	here := withApps("here", "darwin", "Laptop", ask)
	here.BotID = bot
	for _, tc := range []struct {
		name, app, device string
		open              []botPresence
		routine           bool
		want, why         string
	}{
		{name: "where it is allowed", app: "calendar", open: []botPresence{open(mac, 0), open(laptop, time.Minute)}, want: "laptop"},
		{name: "by name", app: "calendar", device: "studio", open: []botPresence{open(mac, 0), open(laptop, 0)}, want: "mac"},
		{name: "where the chat is", app: "calendar", open: []botPresence{open(mac, 0), open(here, time.Minute)}, want: "here"},
		{name: "used last", app: "calendar", open: []botPresence{open(mac, time.Minute), open(withApps("pc", "darwin", "Mini", ask), 0)}, want: "pc"},
		{name: "a Mac in a routine", app: "calendar", routine: true, open: []botPresence{open(mac, 0), open(phone, 0)}, want: "mac"},
		{name: "a phone in a routine", app: "alarms", routine: true, open: []botPresence{open(mac, 0), open(phone, 0)}, why: "only while the user is talking"},
		{name: "a phone put away", app: "alarms", open: []botPresence{open(away, 0)}, why: "not in front"},
		{name: "health is on the phone", app: "health", open: []botPresence{open(laptop, 0), open(phone, time.Minute)}, want: "phone"},
		{name: "a calendar is on a Mac", app: "calendar", open: []botPresence{open(phone, 0)}, why: "open Kong on their Mac"},
		{name: "an app no device has", app: "home", open: []botPresence{open(mac, 0), open(phone, 0)}, why: "open Kong on their iPhone"},
		{name: "a name nobody has", app: "calendar", device: "ipad", open: []botPresence{open(mac, 0)}, why: "ipad"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, why := pickBotDevice(tc.open, bot, tc.app, tc.device, !tc.routine)
			if p.ClientID != tc.want && tc.why == "" || (why == "") != (tc.why == "") || !strings.Contains(why, tc.why) {
				t.Fatalf("picked %q, %q; want %q, %q", p.ClientID, why, tc.want, tc.why)
			}
		})
	}
}

func TestBotUsesAnAppOfADevice(t *testing.T) {
	e := newReviewEnv(t)
	var calls []agentproto.BotDeviceCall
	answer := agentproto.BotDeviceAnswerInput{Result: json.RawMessage(`[{"asleep_minutes":432}]`)}
	e.svc.callbacks.onBotDeviceCall = func(c agentproto.BotDeviceCall) {
		calls = append(calls, c)
		a := answer
		a.ID = c.ID
		go e.svc.AnswerDeviceCall(a)
	}
	use := func(args string) (string, error) {
		out, err := e.svc.HandlePersonalApps(t.Context(), e.bot.ChatSessionID, json.RawMessage(args))
		return string(out), err
	}
	const look = `{"app":"health","action":"sleep","args":{"limit":5}}`
	end := e.begin(t, "How did I sleep?")
	if _, err := use(look); err == nil || !strings.Contains(err.Error(), "open Kong") {
		t.Fatalf("with nothing open: %v", err)
	}
	if _, err := use(`{"app":"mail","action":"list"}`); err == nil {
		t.Fatal("an unknown app worked")
	}

	// The first use shows a card, once, and the device is not asked for anything.
	phone := withApps("phone-1", "ios", "Ann's iPhone", agentproto.DeviceApps{Health: agentproto.DeviceAsk})
	e.svc.SetBotPresence(phone)
	for range 2 {
		if out, err := use(look); err != nil || !strings.Contains(out, "waiting") {
			t.Fatalf("ask = %s %v", out, err)
		}
	}
	if got := e.events(agentproto.BotEventDevice); len(got) != 1 || got[0].Bot.Device.App != "health" || got[0].Bot.Device.Device != "Ann's iPhone" || got[0].Bot.Device.Allowed || len(calls) != 0 {
		t.Fatalf("cards = %+v, calls = %+v", got, calls)
	}
	if block, _ := e.svc.botTurnBlock(e.chat(t)); !strings.Contains(block, "Ann's iPhone: health (the user is asked first)") {
		t.Fatalf("the bot does not know of the device:\n%s", block)
	}
	end()

	// Allowing it lets the bot go on, also when Kong there started again meanwhile.
	before := len(e.driver.allPrompts())
	phone.ClientID, phone.Apps.Health = "phone-2", agentproto.DeviceAllowed
	e.svc.SetBotPresence(phone)
	botWait(t, "the bot to go on", func() bool { return len(e.driver.allPrompts()) > before })
	if p := e.driver.allPrompts(); !strings.Contains(p[len(p)-1], "I allowed Health on Ann's iPhone.") {
		t.Fatalf("prompt = %q", p[len(p)-1])
	}
	if got := e.events(agentproto.BotEventDevice); len(got) != 2 || !got[1].Bot.Device.Allowed || got[1].Bot.Device.ID != got[0].Bot.Device.ID {
		t.Fatalf("cards = %+v", got)
	}
	botWait(t, "the turn to end", func() bool { return !e.svc.TurnUserDirected(e.bot.ChatSessionID) })

	end = e.begin(t, "And the night before?")
	defer end()
	out, err := use(look)
	if err != nil || !strings.Contains(out, "432") || !strings.Contains(out, "Ann's iPhone") {
		t.Fatalf("list = %s %v", out, err)
	}
	if len(calls) != 1 || calls[0].ClientID != "phone-2" || calls[0].App != "health" || calls[0].Action != "sleep" || string(calls[0].Args) != `{"limit":5}` {
		t.Fatalf("calls = %+v", calls)
	}
	answer = agentproto.BotDeviceAnswerInput{Problem: "there is no such night"}
	if _, err = use(look); err == nil || !strings.Contains(err.Error(), "no such night") {
		t.Fatalf("problem = %v", err)
	}
	answer = agentproto.BotDeviceAnswerInput{Result: json.RawMessage(`"` + strings.Repeat("x", maxBotDeviceResult) + `"`)}
	if _, err = use(look); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("a long answer = %v", err)
	}
	e.svc.bots.mu.Lock()
	waiting := len(e.svc.bots.deviceCalls)
	e.svc.bots.mu.Unlock()
	if waiting != 0 {
		t.Fatalf("%d calls still wait", waiting)
	}
	e.svc.AnswerDeviceCall(agentproto.BotDeviceAnswerInput{ID: calls[0].ID}) // late, and for nobody
}
