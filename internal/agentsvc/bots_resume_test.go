//go:build !ios && !android

package agentsvc

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// A routine's turn that Kong cut off when it stopped goes on once after the
// restart, in the same run. Cut off again, the run ends as failed.
func TestBotGoesOnWithItsOwnTurnAfterARestart(t *testing.T) {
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
	botWait(t, "the run to start", func() bool { return len(env.driver.allPrompts()) == 1 })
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
	botWait(t, "the bot to go on", func() bool { return len(again.driver.allPrompts()) == 1 })
	mustContain(t, "what the bot gets", again.driver.lastPrompt(), `Run your routine "Brief" now.`)
	mustContain(t, "what the bot is told besides", again.driver.notes, botGoOnNote)
	if evs := again.events(agentproto.BotEventReport); len(evs) != 1 || evs[0].TargetTurnID == "" || evs[0].Bot.Status != agentproto.BotReportQuiet {
		t.Fatalf("reports = %+v, want the half-done turn taken out of the chat", evs)
	}
	if err := again.svc.Close(); err != nil {
		t.Fatal(err)
	}

	last := newBotEnvAt(t, stateDir, "")
	last.bot = env.bot
	last.tick()
	last.noPrompts(t, 0, "it went on once already")
	if d := last.detail(t, r.ID); d.Running || d.Runs[0].Error != agentproto.BotRunErrRestart {
		t.Fatalf("after the second restart: %+v", d.Runs)
	}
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
