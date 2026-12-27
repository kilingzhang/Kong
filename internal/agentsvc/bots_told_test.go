//go:build !ios && !android

package agentsvc

import (
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// Codex reads the bot block when a conversation begins. Later messages carry
// what changed since, and nothing else.
func TestBotHearsWhatChangedInItsBlock(t *testing.T) {
	env := newBotEnv(t, nil)
	told := func(want, not []string) {
		t.Helper()
		env.say(t, "Hi")
		mustContain(t, "what came with the message", env.driver.notes, want...)
		for _, text := range not {
			if strings.Contains(env.driver.notes, text) {
				t.Errorf("%q came again:\n%s", text, env.driver.notes)
			}
		}
	}
	env.say(t, "Hi")
	if env.driver.notes != "" {
		t.Fatalf("the first message came with %q, want the block in the instructions alone", env.driver.notes)
	}

	env.clock.Advance(2 * time.Hour)
	told([]string{"<kong_bot_update>", "Now: Monday 2026-12-14 11:00"}, []string{"You are Watcher, a Kong bot", "# SOUL.md"})

	writeBotFile(t, env.svc, env.bot.ID, agentproto.BotFileAgents, "# AGENTS.md\n\n- Never book before ten.\n")
	r := env.addRoutine(t, "Brief", agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule, TimeOfDay: "08:00"})
	told([]string{"# AGENTS.md\n", "Never book before ten.", "Your routines", "Brief"}, []string{"You are Watcher, a Kong bot", "# SOUL.md", "No longer there"})
	told(nil, []string{"Never book", "Brief"})

	if err := env.svc.DeleteBotRoutine(r.ID); err != nil {
		t.Fatal(err)
	}
	told([]string{"No longer there:\n- Your routines"}, []string{"You are Watcher, a Kong bot"})

	// After the engine shortened the conversation, or a restart, the whole block comes again.
	env.svc.deliverSessionEvent(agentproto.SessionEvent{Type: "compacted", SessionID: env.bot.ChatSessionID})
	told([]string{"It replaces every earlier one.", "You are Watcher, a Kong bot", "Never book before ten."}, nil)
	told(nil, []string{"You are Watcher, a Kong bot"})
}
