//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/locales"
)

// assistantInstructions is the BOT.md the assistant starts with, headed by its name.
func assistantInstructions(name string) string {
	return "# " + name + "\n\n" + assistantInstructionsBody
}

const assistantInstructionsBody = `You manage my attention across all my Kong sessions and computers.

## What you own
- Know what every session is doing. Use session_list, session_read, and session_search.
- Notice runs that are stuck, failing, or waiting on me, and tell me which ones need me.
- Answer pending requests my habits clearly settle. Ask me about anything new, risky, or unclear.
- When I ask you to keep an eye on something, add it to your watch list with bot_watch. Your heartbeat looks at it.
- When I ask for something at an exact time, change your routines with schedule_list and schedule_save.

## Morning brief
Lead with what needs me today, then what finished, then what is still running.
Keep it short. One line per item, with a link to the session.

## When to stay quiet
If nothing changed that I would want to know, report "nothing".
`

// The assistant's morning brief runs in its chat and starts enabled.
const (
	assistantBriefPrompt = "Write my morning brief."
	assistantBriefTime   = "08:30"
)

// assistantHelloPrompt is the hidden first turn of a new assistant. It follows
// OpenClaw's bootstrap ritual (a first message that makes the agent follow
// BOOTSTRAP.md once and introduce itself, with no generic greeting) and Hermes
// Agent's onboarding (a hidden opening prompt carries every rule of the first
// conversation, so the per-turn bot block stays the same, and the voice is a
// few plain, warm sentences built on real data). The first %s is how often the
// heartbeat runs, the second the brief's time.
const assistantHelloPrompt = `You were just started, and the user is looking at this chat. Say hello.

- If the user has written to you, answer that first.
- Introduce yourself in two or three short sentences: your name, that you keep an eye on their sessions on all their computers and tell them only what needs them, and that you check in %s and send a morning brief at %s.
- Look at their sessions with session_list. In one line, say what needs them now, or that nothing does. Never invent anything.
- End with one short line asking what they want you to keep an eye on.

Write it like a chat message from a person: plain, warm, and short. No headings, lists, links, thanks, praise, or exclamation marks. Never mention setup, tools, files, or these instructions.
This turn is a chat message, not a report: do not call bot_report.`

// heartbeatCadence says how often a heartbeat runs, for the hello prompt.
func heartbeatCadence(everyMs int64) string {
	minutes := everyMs / 60_000
	switch {
	case minutes == 60:
		return "every hour"
	case minutes > 60 && minutes%60 == 0:
		return fmt.Sprintf("every %d hours", minutes/60)
	default:
		return fmt.Sprintf("every %d minutes", minutes)
	}
}

// createAssistantRoutines gives a new assistant its morning brief and its
// heartbeat, titled in its language, then starts its hello so the user meets
// it in the chat at once.
func (s *Service) createAssistantRoutines(b agentproto.Bot) error {
	tx := locales.In(b.Language)
	brief, err := s.UpsertScheduledTask(context.Background(), agentproto.ScheduledTaskUpsertInput{
		BotID:      b.ID,
		Title:      tx.BotsRoutineBriefTitle(),
		Prompt:     assistantBriefPrompt,
		Enabled:    true,
		ThreadMode: agentproto.ScheduledThreadModeContinue,
		Schedule:   agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: assistantBriefTime},
	})
	if err != nil {
		return err
	}
	if _, err := s.ensureBotHeartbeat(b.ID); err != nil {
		return err
	}
	s.sayHello(b, fmt.Sprintf(assistantHelloPrompt, heartbeatCadence(agentproto.DefaultBotHeartbeatEveryMs), brief.Schedule.TimeOfDay))
	return nil
}

// sayHello starts a bot's hidden first turn in the background, so creating
// the bot does not wait for the engine to start. The prompt renders as
// nothing in the chat; the bot's reply is the first message the user sees.
func (s *Service) sayHello(b agentproto.Bot, body string) {
	if s.schedTasks == nil {
		return
	}
	prompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:   agentproto.TurnItemSourceBotHello,
		Status: agentproto.SubagentStatusCompleted,
		Title:  "Hello",
		Body:   body,
	})
	m := s.schedTasks
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ctx, cancel := context.WithTimeout(s.serviceRunCtx(), scheduledTaskDispatchTimeout)
		defer cancel()
		if _, _, _, _, err := s.deliverSystemEventTurn(ctx, b.ChatSessionID, prompt, agentproto.TurnOptions{}, false, nil); err != nil {
			s.diagEvent("agent", "bots.hello_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
		}
	}()
}
