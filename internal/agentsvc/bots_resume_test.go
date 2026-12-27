//go:build !ios && !android

package agentsvc

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// A routine's helper that Kong cut off when it stopped goes on once after the
// restart, in the same run and the same session. Cut off again, the run ends
// as failed.
func TestBotHelperGoesOnAfterARestart(t *testing.T) {
	stateDir := t.TempDir()
	env := newBotEnvAt(t, stateDir, "")
	env.bot = env.createBot(t, "Watcher")
	r := env.addRoutine(t, "Brief", agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule, TimeOfDay: "08:00"})
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	env.driver.push(botTurnStep{hold: block})
	if err := env.svc.TestBotRoutine(r.ID); err != nil {
		t.Fatalf("TestBotRoutine: %v", err)
	}
	helper := env.runHelper(t, r.ID)
	run := env.detail(t, r.ID).Runs[0].ID
	if err := env.svc.Close(); err != nil {
		t.Fatal(err)
	}

	again := newBotEnvAt(t, stateDir, "")
	again.bot = env.bot
	if chat := again.chat(t); chat.InterruptedByRestart {
		t.Fatal("an app would write Continue in the user's name")
	}
	if d := again.detail(t, r.ID); !d.Running || d.Runs[0].ID != run {
		t.Fatalf("after the restart: %+v, want the same run under way", d.Runs)
	}
	again.driver.push(botTurnStep{hold: block})
	again.tick()
	botWait(t, "the helper to go on", func() bool { return len(again.driver.allPrompts()) == 1 && again.svc.activeTurn(helper) != "" })
	mustContain(t, "what the helper gets", again.driver.lastPrompt(), botGoOnNote)
	if n := len(again.events(agentproto.BotEventReport)); n != 0 {
		t.Fatalf("the restart put %d messages in the chat", n)
	}
	if err := again.svc.Close(); err != nil {
		t.Fatal(err)
	}

	last := newBotEnvAt(t, stateDir, "")
	last.bot = env.bot
	last.tick()
	last.noPrompts(t, 0, "it went on once already")
	botWait(t, "the run to end", func() bool { return !last.detail(t, r.ID).Running })
	if d := last.detail(t, r.ID); d.Runs[0].Error != agentproto.BotRunErrRestart {
		t.Fatalf("after the second restart: %+v", d.Runs)
	}
	// A failure is always told.
	botWait(t, "the user to hear of it", func() bool { return len(last.events(agentproto.BotEventReport)) == 1 })
	if last.chat(t).InterruptedByRestart {
		t.Fatal("the app would go on with a turn the bot gave up")
	}
}

// The user's own turn, and a run that ended, are left as they are.
func TestRestartLeavesOtherBotTurnsAlone(t *testing.T) {
	stateDir := t.TempDir()
	env := newBotEnvAt(t, stateDir, "")
	env.bot = env.createBot(t, "Watcher")
	r := env.addRoutine(t, "Brief", agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule, TimeOfDay: "08:00"})
	if err := env.svc.TestBotRoutine(r.ID); err != nil {
		t.Fatalf("TestBotRoutine: %v", err)
	}
	botWait(t, "the run to end", func() bool { return !env.detail(t, r.ID).Running })
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	env.driver.push(botTurnStep{hold: block})
	if _, _, err := env.svc.StartTurnWithOptions(t.Context(), env.bot.ChatSessionID, "Hi", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	botWait(t, "the user's turn to start", func() bool { return len(env.driver.allPrompts()) == 2 })
	if err := env.svc.Close(); err != nil {
		t.Fatal(err)
	}

	again := newBotEnvAt(t, stateDir, "")
	again.bot = env.bot
	again.tick()
	again.noPrompts(t, 0, "only the app goes on with the user's turn")
	if !again.chat(t).InterruptedByRestart {
		t.Fatal("the app no longer goes on with the user's turn")
	}
	if got := again.detail(t, r.ID).Runs[0]; got.Status != agentproto.BotRunSucceeded || strings.TrimSpace(got.Error) != "" {
		t.Fatalf("the run that ended = %+v", got)
	}
}
