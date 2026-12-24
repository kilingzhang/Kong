//go:build !ios && !android

package agentsvc

import (
	"context"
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
	awayHealth := withApps("phone-away", "ios", "Ann's iPhone", agentproto.DeviceApps{Health: "allowed", Location: "allowed", Alarms: "allowed"})
	awayHealth.Focused = false
	here := withApps("here", "darwin", "Laptop", ask)
	here.BotID = bot
	for _, tc := range []struct {
		name, app, device string
		open              []botPresence
		want, why         string
	}{
		{name: "where it is allowed", app: "calendar", open: []botPresence{open(mac, 0), open(laptop, time.Minute)}, want: "laptop"},
		{name: "by name", app: "calendar", device: "studio", open: []botPresence{open(mac, 0), open(laptop, 0)}, want: "mac"},
		{name: "where the chat is", app: "calendar", open: []botPresence{open(mac, 0), open(here, time.Minute)}, want: "here"},
		{name: "used last", app: "calendar", open: []botPresence{open(mac, time.Minute), open(withApps("pc", "darwin", "Mini", ask), 0)}, want: "pc"},
		{name: "a Mac and a phone", app: "calendar", open: []botPresence{open(mac, 0), open(phone, 0)}, want: "mac"},
		{name: "a phone that has the app", app: "alarms", open: []botPresence{open(mac, 0), open(phone, 0)}, want: "phone"},
		{name: "a phone put away", app: "alarms", open: []botPresence{open(away, 0)}, want: "phone"},
		{name: "health is on the phone", app: "health", open: []botPresence{open(laptop, 0), open(phone, time.Minute)}, want: "phone"},
		{name: "health from a phone put away", app: "health", open: []botPresence{open(awayHealth, 0)}, want: "phone-away"},
		{name: "location from a phone put away", app: "location", open: []botPresence{open(awayHealth, 0)}, want: "phone-away"},
		{name: "alarms from a phone put away", app: "alarms", open: []botPresence{open(awayHealth, 0)}, want: "phone-away"},
		{name: "health with no phone", app: "health", why: "needs Kong running"},
		{name: "a calendar is on a Mac", app: "calendar", open: []botPresence{open(phone, 0)}, why: "open Kong on their Mac"},
		{name: "an app no device has", app: "home", open: []botPresence{open(mac, 0), open(phone, 0)}, why: "on their iPhone or iPad"},
		{name: "a name nobody has", app: "calendar", device: "ipad", open: []botPresence{open(mac, 0)}, why: "ipad"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, why := pickBotDevice(tc.open, bot, tc.app, tc.device)
			if p.ClientID != tc.want && tc.why == "" || (why == "") != (tc.why == "") || !strings.Contains(why, tc.why) {
				t.Fatalf("picked %q, %q; want %q, %q", p.ClientID, why, tc.want, tc.why)
			}
		})
	}
}

func TestBotUsesAnAppOfADevice(t *testing.T) {
	e := newCardEnv(t)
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
	// With nothing open, health comes from the phone's last report, which
	// here says that nothing was reported yet.
	if out, err := use(look); err != nil || !strings.Contains(out, "phone_report") || !strings.Contains(out, "has not reported any of those days") {
		t.Fatalf("with nothing open: %s %v", out, err)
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

// A routine reads what a report holds from the phone's last report, even
// with the phone open in the background; what a report cannot hold, such as
// Health's latest, it reads from the phone there.
func TestBotReadsPhoneAppsFromABackgroundPhoneInARoutine(t *testing.T) {
	env := newBotEnv(t, nil)
	r := env.addRoutine(t, "Hourly check", agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule, EveryMinutes: 60})
	hold := make(chan struct{})
	env.driver.push(botTurnStep{hold: hold, reply: "Checked."})
	if err := env.svc.TestBotRoutine(r.ID); err != nil {
		t.Fatalf("TestBotRoutine: %v", err)
	}
	chatID := env.bot.ChatSessionID
	botWait(t, "the routine's turn", func() bool {
		return env.svc.TurnOrigin(chatID) == TurnOriginRoutine && env.chat(t).Status == "running"
	})
	if env.svc.TurnUserDirected(chatID) {
		t.Fatal("a routine turn counted as directed by the user")
	}
	phone := withApps("phone-1", "ios", "Ann's iPhone", agentproto.DeviceApps{
		Health: agentproto.DeviceAllowed, Location: agentproto.DeviceAllowed,
		Alarms: agentproto.DeviceAllowed, Home: agentproto.DeviceAllowed,
	})
	phone.Focused = false // Kong is in the background there
	env.svc.SetBotPresence(phone)
	var calls []agentproto.BotDeviceCall
	env.svc.callbacks.onBotDeviceCall = func(c agentproto.BotDeviceCall) {
		calls = append(calls, c)
		env.svc.AnswerDeviceCall(agentproto.BotDeviceAnswerInput{
			ID: c.ID, Result: json.RawMessage(`{"latest":{"steps":{"value":6000}}}`),
		})
	}
	out, err := env.svc.HandlePersonalApps(context.Background(), chatID, json.RawMessage(`{"app":"health","action":"latest","args":{"what":"steps"}}`))
	if err != nil || !strings.Contains(string(out), "6000") || !strings.Contains(string(out), phone.Device) {
		t.Fatalf("latest read = %s %v", out, err)
	}
	for _, tc := range []struct{ app, action string }{{"location", "where"}, {"alarms", "list"}, {"home", "list"}} {
		out, err := env.svc.HandlePersonalApps(context.Background(), chatID, json.RawMessage(
			`{"app":"`+tc.app+`","action":"`+tc.action+`","args":{}}`))
		if err != nil || !strings.Contains(string(out), "phone_report") || !strings.Contains(string(out), "has not reported its ") {
			t.Fatalf("%s read = %s %v", tc.app, out, err)
		}
	}
	if len(calls) != 1 || calls[0].App != "health" || calls[0].ClientID != "phone-1" {
		t.Fatalf("calls = %+v", calls)
	}
	close(hold)
	env.waitRuns(t, r.ID, 1)
}

// A routine does not show the card that asks for an app: what a report
// holds answers from the report with a note that says the user has not
// allowed it, and what needs the phone reports that as an error.
func TestBotRoutineReportsPhoneAppThatIsNotAllowed(t *testing.T) {
	for _, tc := range []struct {
		app, action string
		fromReport  bool
	}{
		{agentproto.DeviceHealth, "latest", false},
		{agentproto.DeviceLocation, "where", true},
		{agentproto.DeviceAlarms, "list", true},
		{agentproto.DeviceHome, "list", true},
	} {
		t.Run(tc.app, func(t *testing.T) {
			env := newBotEnv(t, nil)
			r := env.addRoutine(t, "Hourly check", agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule, EveryMinutes: 60})
			hold := make(chan struct{})
			env.driver.push(botTurnStep{hold: hold, reply: "Checked."})
			if err := env.svc.TestBotRoutine(r.ID); err != nil {
				t.Fatalf("TestBotRoutine: %v", err)
			}
			chatID := env.bot.ChatSessionID
			botWait(t, "the routine's turn", func() bool {
				return env.svc.TurnOrigin(chatID) == TurnOriginRoutine && env.chat(t).Status == "running"
			})
			phone := withApps("phone-1", "ios", "Ann's iPhone", agentproto.DeviceAppsOf(map[string]string{tc.app: agentproto.DeviceAsk}))
			phone.Focused = false
			env.svc.SetBotPresence(phone)
			env.svc.callbacks.onBotDeviceCall = func(c agentproto.BotDeviceCall) {
				t.Errorf("a routine asked the device to use %s", c.App)
			}
			out, err := env.svc.HandlePersonalApps(context.Background(), chatID, json.RawMessage(`{"app":"`+tc.app+`","action":"`+tc.action+`"}`))
			if tc.fromReport {
				if err != nil || !strings.Contains(string(out), "phone_report") || !strings.Contains(string(out), "has not allowed "+tc.app+" on "+phone.Device) {
					t.Fatalf("out = %s %v", out, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "has not allowed "+tc.app+" on "+phone.Device) {
				t.Fatalf("err = %v", err)
			}
			if got := env.events(agentproto.BotEventDevice); len(got) != 0 {
				t.Fatalf("a routine showed a card: %+v", got)
			}
			close(hold)
			env.waitRuns(t, r.ID, 1)
		})
	}
}
