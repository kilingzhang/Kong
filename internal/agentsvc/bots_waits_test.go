//go:build !ios && !android

package agentsvc

import (
	"testing"
	"time"

	"kong/internal/agentproto"
)

// A bot that showed a Connect card goes on once the app works, unless that was long ago.
func TestBotGoesOnAfterTheSignIn(t *testing.T) {
	e := newAppEnv(t)
	end := e.begin(t, "Look at my mail")
	if _, err := e.call("apps", `{"action":"add","app":"gmail"}`); err != nil {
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
	e.svc.waitForApp(b, apps[0].ID, "")
	e.later(25 * time.Hour)
	before = len(e.driver.allPrompts())
	e.svc.BotAppSignedIn(t.Context(), signIn())
	e.noPrompts(t, before, "a day later")
}
