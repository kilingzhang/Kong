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

// A bot that showed a Connect card goes on once the app works, unless that was long ago.
func TestBotGoesOnAfterTheSignIn(t *testing.T) {
	e := newAppEnv(t)
	e.noCheckIns(t)
	end := e.begin(t, "Look at my mail")
	if _, err := e.call("apps", `{"action":"connect","app":"gmail"}`); err != nil {
		t.Fatal(err)
	}
	end()
	signIn := func() agentproto.BotApp {
		apps, _ := e.svc.BotApps().List()
		if _, err := e.svc.BotApps().StartSignIn(t.Context(), agentproto.BotAppSignInInput{AppID: apps[0].ID, Token: "good"}); err != nil {
			t.Fatal(err)
		}
		apps, _ = e.svc.BotApps().List()
		return apps[0]
	}
	before := len(e.driver.allPrompts())
	apps, _ := e.svc.BotApps().List()
	e.svc.BotAppSignedIn(t.Context(), apps[0]) // not signed in yet
	e.noPrompts(t, before, "the app does not work yet")
	e.svc.BotAppSignedIn(t.Context(), signIn())
	e.waitPrompts(t, before+1)
	mustContain(t, "the prompt", e.driver.lastPrompt(), "I connected Gmail")
	botWait(t, "the turn to end", func() bool { return !e.svc.isTurnActive(e.bot.ChatSessionID) })
	e.svc.BotAppSignedIn(t.Context(), signIn())
	e.noPrompts(t, before+1, "it went on already")

	b, _ := e.svc.Bot(e.bot.ID)
	e.svc.waitForApp(b, apps[0], "")
	e.later(25 * time.Hour)
	before = len(e.driver.allPrompts())
	e.svc.BotAppSignedIn(t.Context(), signIn())
	e.noPrompts(t, before, "a day later")
}

// No card is a reason to stop: the bot hears to work on, its next turn knows
// what waits, and what the user then does reaches the work under way at once.
func TestCardsNeverStopABot(t *testing.T) {
	e := newAppEnv(t)
	mac := withApps("mac", "darwin", "Studio", agentproto.DeviceApps{Calendar: agentproto.DeviceAsk, Reminders: agentproto.DeviceAsk})
	e.svc.SetBotPresence(mac)
	device := func(app string) (string, error) {
		out, err := e.svc.HandlePersonalApps(t.Context(), e.bot.ChatSessionID, json.RawMessage(`{"app":"`+app+`","action":"list"}`))
		return string(out), err
	}
	e.noCheckIns(t)
	end := e.begin(t, "Plan my day")
	for _, card := range []struct {
		what string
		show func() (string, error)
	}{
		{"an app to connect", func() (string, error) { return e.call("apps", `{"action":"connect","app":"gmail"}`) }},
		{"a secret", func() (string, error) {
			out, err := e.svc.HandleSecretRequest(context.Background(), e.bot.ChatSessionID, json.RawMessage(`{"name":"LINEAR_API_KEY","description":"Your Linear key"}`))
			return string(out), err
		}},
		{"the calendar", func() (string, error) { return device("calendar") }},
		{"the reminders", func() (string, error) { return device("reminders") }},
	} {
		out, err := card.show()
		if err != nil {
			t.Fatalf("%s: %v", card.what, err)
		}
		mustContain(t, card.what, out, workOnWithout)
	}
	end()
	waits := []string{"- Signing in to Gmail", "- The secret LINEAR_API_KEY", "- Allowing calendar on Studio", "- Allowing reminders on Studio"}
	block, _ := e.svc.botTurnBlock(e.chat(t))
	mustContain(t, "the next turn", block, append(waits, "What waits for the user, each on a card in this chat.")...)

	// Hours later the user allows both apps with one step.
	e.later(5 * time.Hour)
	before := len(e.driver.allPrompts())
	hold := make(chan struct{})
	e.driver.push(botTurnStep{hold: hold, reply: "Done."})
	mac.Apps = agentproto.DeviceApps{Calendar: agentproto.DeviceAllowed, Reminders: agentproto.DeviceAllowed}
	e.svc.SetBotPresence(mac)
	botWait(t, "the bot to go on", func() bool { return len(e.driver.allPrompts()) > before })
	mustContain(t, "the prompt", e.driver.lastPrompt(), "I allowed Calendar on Studio")
	e.driver.heard(t, "I allowed Reminders on Studio")
	if n := len(e.svc.QueuedTurns(e.bot.ChatSessionID)); n != 0 {
		t.Fatalf("%d messages stand in line", n)
	}
	close(hold)
	botWait(t, "the turn to end", func() bool { return !e.svc.isTurnActive(e.bot.ChatSessionID) })
	e.noPrompts(t, before+1, "the turn heard of both")
	if block, _ = e.svc.botTurnBlock(e.chat(t)); strings.Contains(block, "- Allowing ") {
		t.Fatalf("the bot still waits for an app it may use:\n%s", block)
	}
	mustContain(t, "what is left", block, waits[:2]...)
}
