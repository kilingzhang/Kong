//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/aiprovider"
	"kong/locales"
	"strings"
	"time"
)

// The primary bot checks in on its own. Kong does the cheap part: it keeps
// what happened in the user's sessions since the bot last looked, and System
// One judges whether any of it matters. Only then does the bot's model run.
// Every few hours by day, a full check-in lets the bot look around for work
// worth offering, if the user did anything since the last one.

const (
	// maxBotCheckInEvents caps the events kept for a check-in.
	maxBotCheckInEvents = 20
	// botCheckInNudgeGap is the least time between two check-ins when something urgent happens.
	botCheckInNudgeGap = 5 * time.Minute
	// Full check-ins stay out of the night.
	botNightStartHour = 22
	botNightEndHour   = 8
)

// botCheckInNudgeDelay gathers a burst of events into one early check-in. Tests shorten it.
var botCheckInNudgeDelay = 90 * time.Second

// botCheckInState is what the primary bot's check-ins remember.
type botCheckInState struct {
	Events     []botEvent `json:"events,omitempty"`       // since the last check-in, most urgent first
	UrgentMs   int64      `json:"urgent_ms,omitempty"`    // when a session last started waiting or failed
	LastAtMs   int64      `json:"last_at_ms,omitempty"`   // the last check-in that looked at the events
	LastFullMs int64      `json:"last_full_ms,omitempty"` // the last full one
	ActiveMs   int64      `json:"active_ms,omitempty"`    // when the user or a session last did something
	busy       bool
}

const botCheckInEventsPrompt = `You are checking in on your own. This happened in the user's sessions since you last looked:
- %s

Decide whether any of it needs the user, or is something they asked you to watch for. Look closer with session_read when it is not clear.
If it is worth telling them, end with bot_report and say it in one or two plain sentences. If you can take it off their plate, offer that with bot_offer.
If nothing is worth their time, end with bot_report "quiet".`

const botCheckInFullPrompt = `You are checking in on your own, to look for work worth taking off the user's plate.
- Go over their sessions on all their computers with session_list: what is stuck, failing, half done, or waiting on them.
- Go over this chat, your memory, and your routines: anything promised, due, or repeated that you could do for them.
- If you find something worth doing, offer it with bot_offer. Offer at most one or two things, concrete and ready to start. Never start the work before they say yes.
- If they keep asking for the same thing, suggest a routine with bot_offer. Never set one up on your own.
- If one of your own routines is on, only reports what it finds, and checks on a schedule for something a trigger can catch (a session finishing, failing, or waiting, a computer coming or going, a page or a command's output changing), move it to that trigger with the routine tool and tell them which routine you moved and what starts it now.
- Do not repeat an offer they have seen, and do not tell them what they already know.

End with bot_report. "quiet" is the right answer most of the time.`

// keepForCheckInLocked keeps events for the next check-in. Callers hold m.mu.
func (s *Service) keepForCheckInLocked(events []botEvent) {
	m := s.bots
	st := &m.meta.CheckIn
	nowMs := s.currentTime().UnixMilli()
	kept := false
	for _, e := range events {
		st.ActiveMs = nowMs
		switch e.Kind {
		case agentproto.BotEventSessionWaiting, agentproto.BotEventSessionFailed:
			st.UrgentMs = nowMs
		case agentproto.BotEventSessionFinished:
			if e.BotWork {
				continue // its bot hears about it directly
			}
		default:
			continue
		}
		st.Events = append(st.Events, e)
		kept = true
	}
	if !kept {
		return
	}
	sortBotEvents(st.Events)
	if len(st.Events) > maxBotCheckInEvents {
		st.Events = st.Events[:maxBotCheckInEvents]
	}
	s.saveBotsNoteLocked("check_in")
}

// noteUserActive records that the user did something, so a full check-in has something to look at.
func (s *Service) noteUserActive() {
	m := s.bots
	m.mu.Lock()
	m.meta.CheckIn.ActiveMs = s.currentTime().UnixMilli()
	m.mu.Unlock()
}

// checkInIfDue starts the primary bot's check-in when its time has come.
func (s *Service) checkInIfDue(now time.Time) {
	b, ok := s.primaryBot()
	if !ok || b.CheckIn.Off {
		return
	}
	m := s.bots
	m.mu.Lock()
	st := &m.meta.CheckIn
	if st.LastFullMs == 0 {
		// A new primary bot first gets some time with the user.
		st.LastFullMs, st.LastAtMs = now.UnixMilli(), now.UnixMilli()
	}
	hour := now.In(s.botLocationLocked()).Hour()
	night := hour >= botNightStartHour || hour < botNightEndHour
	since := func(ms int64) time.Duration { return now.Sub(time.UnixMilli(ms)) }
	full := !night && since(st.LastFullMs) >= b.CheckIn.Full() && st.ActiveMs > st.LastFullMs
	look := len(st.Events) > 0 && (since(st.LastAtMs) >= b.CheckIn.Every() ||
		st.UrgentMs > st.LastAtMs && since(st.UrgentMs) >= botCheckInNudgeDelay && since(st.LastAtMs) >= botCheckInNudgeGap)
	if st.busy || !full && !look {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	if s.SessionHasActiveWork(b.ChatSessionID) {
		return // look again in a minute
	}
	m.mu.Lock()
	events := st.Events
	st.busy = true
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		s.checkIn(b, events, full, now)
	}()
}

func (s *Service) checkIn(b agentproto.Bot, events []botEvent, full bool, now time.Time) {
	var wake bool
	why := "full"
	if full {
		wake = true
	} else {
		wake, why = s.judgeCheckIn(events)
	}
	var err error
	if wake {
		prompt := botCheckInFullPrompt
		if !full {
			prompt = fmt.Sprintf(botCheckInEventsPrompt, describeBotEvents(events, ""))
		} else if len(events) > 0 {
			prompt += "\n\nThis happened in their sessions since you last looked:\n- " + describeBotEvents(events, "")
		}
		err = s.deliverToBotChat(b.ChatSessionID, agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
			Kind:   agentproto.TurnItemSourceBotCheckIn,
			Status: agentproto.SubagentStatusCompleted,
			Title:  "Check-in",
			Body:   prompt,
		}))
	}
	m := s.bots
	m.mu.Lock()
	st := &m.meta.CheckIn
	st.busy = false
	if err == nil {
		// Events that came in meanwhile stay for the next one.
		var left []botEvent
		for _, e := range st.Events {
			if !containsBotEvent(events, e) {
				left = append(left, e)
			}
		}
		st.Events, st.LastAtMs = left, now.UnixMilli()
		if full {
			st.LastFullMs = now.UnixMilli()
		}
	}
	s.saveBotsNoteLocked("check_in")
	m.mu.Unlock()
	fields := map[string]any{"bot_id": b.ID, "why": why, "woke": wake, "events": len(events)}
	if err != nil {
		fields["error"] = err.Error()
	}
	s.diagEvent("agent", "bots.check_in", fields)
	s.notifyBotsChanged()
}

func containsBotEvent(events []botEvent, e botEvent) bool {
	for _, x := range events {
		if x == e {
			return true
		}
	}
	return false
}

// judgeCheckIn decides whether events wake the primary bot. Without System
// One, a session that waits or failed does, and a finished one does not.
func (s *Service) judgeCheckIn(events []botEvent) (wake bool, why string) {
	answers, ok := s.askBotJudge(map[string]any{"changes": events}, map[string]aiprovider.NoulQuestion{
		"needs_user": {
			Type:         "noul",
			Instructions: "Does any entry in `changes` need the user now: a session failed, is stuck on an error, or stopped to wait for the user's answer or approval?",
			Criteria: map[string]string{
				"true":  "At least one change is a failure, an unresolved error, or a stop that waits on the user's answer or approval.",
				"false": "There are no such changes. Finished work, progress, and passing checks do not need the user now.",
			},
		},
	})
	if ok {
		return answers["needs_user"], "systemone"
	}
	for _, e := range events {
		if e.Kind != agentproto.BotEventSessionFinished {
			return true, "fallback"
		}
	}
	return false, "fallback"
}

// botHelloPrompt is the hidden first turn of a new primary bot: every rule of
// the first conversation sits here, so the bot block of later turns stays the
// same. The text the user sees is a few plain, warm sentences built on their
// real sessions.
const botHelloPrompt = `You were just made, and the user is looking at this chat. Say hello.

- If the user has written to you, answer that first.
- Introduce yourself in two or three short sentences: your name, that you work on their computers through Kong, that you keep an eye on their sessions on all of them and tell them only what needs them, and that they can hand you any work in this chat.
- Look at their sessions with session_list. In one line, say what needs them now, or that nothing does. Never invent anything.
- End with one short line asking what they would like off their plate first.

Write it like a chat message from a person: plain, warm, and short. No headings, lists, links, thanks, praise, or exclamation marks. Never mention setup, tools, files, or these instructions.
This turn is a chat message: do not call bot_report or bot_offer.`

// botBriefTime is when the morning brief Kong suggests to a new primary bot's user runs.
const botBriefTime = "08:30"

// startPrimaryBot says hello in a new primary bot's chat in the background,
// so creating the bot does not wait for the engine to start. The prompt shows
// as nothing in the chat: the bot's reply is the first message the user sees.
func (s *Service) startPrimaryBot(b agentproto.Bot) {
	m := s.bots
	m.mu.Lock()
	m.meta.CheckIn = botCheckInState{}
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if err := s.deliverToBotChat(b.ChatSessionID, agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
			Kind:   agentproto.TurnItemSourceBotHello,
			Status: agentproto.SubagentStatusCompleted,
			Title:  "Hello",
			Body:   botHelloPrompt,
		})); err != nil {
			s.diagEvent("agent", "bots.hello_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
		}
	}()
}

// suggestMorningBrief offers a new primary bot's user their first routine, after its hello.
func (s *Service) suggestMorningBrief(b agentproto.Bot) {
	tx := locales.In(b.Language)
	_, err := s.addBotOffer(b, agentproto.BotOffer{
		Kind:   agentproto.BotOfferRoutine,
		Title:  tx.BotsBriefOfferTitle(),
		Detail: tx.BotsBriefOfferDetail(),
		Routine: &agentproto.BotRoutine{
			Name:        tx.BotsBriefName(),
			Instruction: botBriefInstruction,
			Triggers:    []agentproto.BotTrigger{{Type: agentproto.BotTriggerSchedule, TimeOfDay: botBriefTime}},
		},
	})
	if err != nil {
		s.diagEvent("agent", "bots.brief_offer_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
	}
}

var botBriefInstruction = strings.TrimSpace(`
Write the user's morning brief from their sessions on all their computers.
Lead with what needs them today, then what finished since yesterday, then what is still running.
One short line per item, naming the session. Keep it under ten lines. If nothing happened and nothing needs them, say so in one line.`)
