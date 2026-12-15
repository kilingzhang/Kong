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
	told([]string{"<kong_bot_update>", "Now: Monday 2026-12-14 11:00"}, []string{"How you work", "Your rules"})

	if _, err := env.svc.HandleBotMemory(env.bot.ChatSessionID, []byte(`{"action":"save","kind":"rule","text":"Never book before ten."}`)); err != nil {
		t.Fatal(err)
	}
	r := env.addRoutine(t, "Brief", agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule, TimeOfDay: "08:00"})
	told([]string{"Your rules:\n", "Never book before ten.", "Your routines", "Brief"}, []string{"How you work", "What you know", "No longer there"})
	told(nil, []string{"Never book", "Brief"})

	if err := env.svc.DeleteBotRoutine(r.ID); err != nil {
		t.Fatal(err)
	}
	told([]string{"No longer there:\n- Your routines"}, []string{"How you work"})

	// After the engine shortened the conversation, or a restart, the whole block comes again.
	env.svc.deliverSessionEvent(agentproto.SessionEvent{Type: "compacted", SessionID: env.bot.ChatSessionID})
	told([]string{"It replaces every earlier one.", "How you work", "Never book before ten."}, nil)
	told(nil, []string{"How you work"})
}
