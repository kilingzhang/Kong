//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/aiprovider"
	"kong/locales"
	"slices"
	"strings"
	"time"
)

// A bot wakes on its own while its HEARTBEAT.md lists something. It goes
// through the list, does what is safe to do without asking, and says something
// only when there is something to say. Each wake-up starts fresh in a session
// beside the chat, so it stays small however long the chat has grown, and the
// chat stays free. The primary bot also hears what happens in the user's
// sessions, and a session that gets stuck wakes it early.

const (
	// maxBotCheckInEvents caps the events kept for a check-in.
	maxBotCheckInEvents = 20
	// botCheckInNudgeGap is the least time between two check-ins when something urgent happens.
	botCheckInNudgeGap = 5 * time.Minute
	// Check-ins stay out of the night.
	botNightStartHour = 22
	botNightEndHour   = 8
	// A bot is reminded of the last maxBotSaid messages it wrote on its own
	// within botSaidKeep, and does not write any of them again.
	maxBotSaid      = 10
	botSaidKeep     = 24 * time.Hour
	maxBotSaidRunes = 500
)

// botCheckInNudgeDelay gathers a burst of events into one early check-in. Tests shorten it.
var botCheckInNudgeDelay = 90 * time.Second

// botCheckInState is what a bot's check-ins remember.
type botCheckInState struct {
	Events     []botEvent `json:"events,omitempty"`       // since the bot last woke, most urgent first
	UrgentMs   int64      `json:"urgent_ms,omitempty"`    // when a session last started waiting or failed
	NewsMs     int64      `json:"news_ms,omitempty"`      // when the last event came in
	LastAtMs   int64      `json:"last_at_ms,omitempty"`   // when Kong last looked whether to wake it
	LastWokeMs int64      `json:"last_woke_ms,omitempty"` // when it last woke
	SessionID  string     `json:"session_id,omitempty"`   // where it wakes
	Seeded     bool       `json:"seeded,omitempty"`       // it was given its first checklist
	Said       []botSaid  `json:"said,omitempty"`         // what it wrote on its own lately
	busy       bool
}

// checkInStateLocked is a bot's check-in state. Callers hold m.mu.
func (m *botManager) checkInStateLocked(botID string) *botCheckInState {
	st := m.meta.CheckIns[botID]
	if st == nil {
		if m.meta.CheckIns == nil {
			m.meta.CheckIns = map[string]*botCheckInState{}
		}
		st = &botCheckInState{}
		m.meta.CheckIns[botID] = st
	}
	return st
}

// botSaid is one message a bot wrote on its own.
type botSaid struct {
	AtMs int64  `json:"at_ms"`
	Text string `json:"text"`
}

const botCheckInPrompt = `Kong woke you on your own. Nobody is waiting, and nobody asked for anything just now. This is a fresh start beside your chat: you have what your instructions say and your files, not the conversation.

Go through your HEARTBEAT.md and do what is safe to do without asking. Keep it current: take out what is done, and add what you mean to come back to, with its date.
When one of your own routines is on, only reports what it finds, and checks on a schedule for something a trigger can catch (a session finishing, failing, or waiting, a computer coming or going, a page or a command's output changing), move it to that trigger with the routine tool and tell them which one.
End with bot_report as your very last step. "quiet" is the right answer most of the time. Say something only when they would want to know it now, and write it like a message from a person, with the result first.`

// keepForCheckInLocked keeps events for the primary bot's next check-in.
// Callers hold m.mu.
func (s *Service) keepForCheckInLocked(events []botEvent) {
	m := s.bots
	primary := ""
	for id, b := range m.bots {
		if b.Primary {
			primary = id
		}
	}
	if primary == "" {
		return
	}
	st := m.checkInStateLocked(primary)
	kept := false
	for _, e := range events {
		switch e.Kind {
		case agentproto.BotEventSessionWaiting, agentproto.BotEventSessionFailed:
			st.UrgentMs = s.currentTime().UnixMilli()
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
	st.NewsMs = s.currentTime().UnixMilli()
	sortBotEvents(st.Events)
	if len(st.Events) > maxBotCheckInEvents {
		st.Events = st.Events[:maxBotCheckInEvents]
	}
	s.saveBotsNoteLocked("check_in")
}

// checkInIfDue wakes each bot whose time has come.
func (s *Service) checkInIfDue(now time.Time) {
	m := s.bots
	m.mu.Lock()
	var bots []agentproto.Bot
	for _, b := range m.bots {
		if !b.CheckIn.Off {
			bots = append(bots, *b)
		}
	}
	m.mu.Unlock()
	slices.SortFunc(bots, func(a, b agentproto.Bot) int { return strings.Compare(a.ID, b.ID) })
	for _, b := range bots {
		s.checkBotInIfDue(b, now)
	}
}

func (s *Service) checkBotInIfDue(b agentproto.Bot, now time.Time) {
	m := s.bots
	m.mu.Lock()
	st := m.checkInStateLocked(b.ID)
	if st.LastAtMs == 0 {
		st.LastAtMs = now.UnixMilli() // a new bot first gets some time with the user
	}
	hour := now.In(s.botLocationLocked()).Hour()
	night := hour >= botNightStartHour || hour < botNightEndHour
	since := func(ms int64) time.Duration { return now.Sub(time.UnixMilli(ms)) }
	due := since(st.LastAtMs) >= b.CheckIn.Every()
	urgent := st.UrgentMs > st.LastAtMs && since(st.UrgentMs) >= botCheckInNudgeDelay && since(st.LastAtMs) >= botCheckInNudgeGap
	last, busy := st.SessionID, st.busy
	m.mu.Unlock()
	if night || busy || !due && !urgent {
		return
	}
	// Not while the chat is at work, or the last wake-up still is.
	for _, id := range []string{b.ChatSessionID, last} {
		if turnID, _ := s.runningTurn(id); turnID != "" {
			return // look again in a minute
		}
	}
	listed := urgent || s.hasBotHeartbeat(b.ID)
	m.mu.Lock()
	// With nothing new since the last look it sleeps on, at no cost, but not
	// for longer than the user allows: mail and calendars change unseen.
	overslept := since(st.LastWokeMs) >= b.CheckIn.Idle()
	if !listed || !overslept && st.NewsMs <= st.LastAtMs {
		st.LastAtMs = now.UnixMilli()
		s.saveBotsNoteLocked("check_in")
		m.mu.Unlock()
		return
	}
	events := slices.Clone(st.Events)
	st.busy = true
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		if !overslept && !s.botWorthWaking(events) {
			// What happened can wait; the events stay for the next wake-up.
			m.mu.Lock()
			st.busy, st.LastAtMs = false, now.UnixMilli()
			s.saveBotsNoteLocked("check_in")
			m.mu.Unlock()
			s.diagEvent("agent", "bots.check_in_skipped", map[string]any{"bot_id": b.ID, "events": len(events)})
			return
		}
		s.checkIn(b, last, events, now)
	}()
}

// botWorthWaking asks System One whether what happened in the user's sessions
// is worth waking the bot for now. Without System One it is.
func (s *Service) botWorthWaking(events []botEvent) bool {
	answers, ok := s.askBotJudge(map[string]any{"changes": events}, map[string]aiprovider.NoulQuestion{
		"wake": {
			Type:         "noul",
			Instructions: "Does any entry in `changes` call for help now: a session failed, is stuck on an error, stopped to wait for the user's answer or approval, or finished leaving an obvious next step undone?",
			Criteria: map[string]string{
				"true":  "At least one change is a failure, an unresolved error, a stop that waits on the user, or finished work with a clear next step left to do.",
				"false": "Everything is finished work, progress, or passing checks that can wait.",
			},
		},
	})
	return !ok || answers["wake"]
}

// checkIn wakes the bot once. last is the session it woke in the time before.
func (s *Service) checkIn(b agentproto.Bot, last string, events []botEvent, now time.Time) {
	ctx, cancel := context.WithTimeout(s.bots.ctx, scheduledTaskDispatchTimeout)
	defer cancel()
	id, err := s.freshCheckInSession(ctx, b, last)
	if err == nil {
		prompt := botCheckInPrompt
		if len(events) > 0 {
			prompt += "\n\nThis happened in their sessions since you last looked:\n- " + describeBotEvents(events, "")
		}
		_, _, _, _, err = s.deliverSystemEventTurn(ctx, id, agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
			Kind:   agentproto.TurnItemSourceBotCheckIn,
			Status: agentproto.SubagentStatusCompleted,
			Title:  "Check-in",
			Body:   prompt,
		}), agentproto.TurnOptions{}, false, nil)
	}
	m := s.bots
	m.mu.Lock()
	st := m.checkInStateLocked(b.ID)
	st.busy, st.LastAtMs = false, now.UnixMilli()
	if id != "" {
		st.SessionID = id
	}
	if err == nil {
		st.LastWokeMs = now.UnixMilli()
		// Events that came in meanwhile stay for the next one.
		st.Events = slices.DeleteFunc(st.Events, func(e botEvent) bool { return slices.Contains(events, e) })
	}
	s.saveBotsNoteLocked("check_in")
	m.mu.Unlock()
	fields := map[string]any{"bot_id": b.ID, "events": len(events)}
	if err != nil {
		fields["error"] = err.Error()
	}
	s.diagEvent("agent", "bots.check_in", fields)
	s.notifyBotsChanged()
}

// freshCheckInSession returns the session the bot wakes in, with nothing left
// in it from the time before. It runs on what the bot's chat runs on.
func (s *Service) freshCheckInSession(ctx context.Context, b agentproto.Bot, last string) (string, error) {
	chat, _, ok := s.store.FindSession(b.ChatSessionID)
	if !ok {
		return "", ErrSessionNotFound
	}
	profile := chat.EffectiveUserSelection()
	if sess, _, ok := s.store.FindSession(last); ok && sess.IsBotCheckIn() && sess.BotID == b.ID && sess.ArchivedAt == nil {
		if _, err := s.dropProviderThreads(last, true); err != nil {
			return "", err
		}
		_, _, err := s.store.UpdateSession(last, func(st *agentproto.Session) { st.UserSelection, st.RuntimeMode = profile.Clone(), chat.RuntimeMode })
		return last, err
	}
	proj, err := s.ensureBotsProject()
	if err != nil {
		return "", err
	}
	sess, _, err := s.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
		ProjectID:     proj.ID,
		Title:         b.Name,
		UserSelection: &profile,
		RuntimeMode:   chat.RuntimeMode,
		Lineage:       &agentproto.SessionLineage{Kind: agentproto.LineageKindBotCheckIn},
		BotID:         b.ID,
	})
	return sess.ID, err
}

// deleteCheckInSessions removes the sessions a bot woke in. They hold nothing
// the user can see, and would turn into ordinary sessions without their bot.
func (s *Service) deleteCheckInSessions(ctx context.Context, botID string) {
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.BotID != botID || !sess.IsBotCheckIn() {
			continue
		}
		if _, err := s.DeleteSessionWithOptions(ctx, sess.ID, false); err != nil {
			s.diagEvent("agent", "bots.check_in_delete_failed", map[string]any{"bot_id": botID, "error": err.Error()})
		}
	}
}

// sayFromCheckIn puts what a wake-up has to say into the chat as a message of
// the bot. The rest of it stays in the session where the bot woke.
func (s *Service) sayFromCheckIn(b agentproto.Bot, outcome TurnOutcome) {
	r := botReportFromOutcome(outcome, true)
	text := agentproto.TruncateUTF8Bytes(strings.TrimSpace(firstNonEmptyString(r.Text, outcome.AssistantItemText, outcome.AssistantText)), agentproto.MaxBotReportTextBytes)
	if r.Status == agentproto.BotReportQuiet || text == "" || !s.keepBotSaid(b.ID, text) {
		s.notifyBotsChanged()
		return
	}
	s.EmitSchedulerEvent(b.ChatSessionID, agentproto.SchedulerEventMeta{
		Module:       agentproto.SchedulerModuleBot,
		EventKind:    agentproto.BotEventReport,
		Title:        firstLine(text),
		TargetTurnID: outcome.TurnID,
		CreatedAtMs:  s.currentTime().UnixMilli(),
		Bot:          &agentproto.BotEventDetail{BotID: b.ID, Status: r.Status, Text: text},
	})
	s.noteBotMessage(b, botMessageNote{text: text, unread: true, tell: true, needsYou: r.Status == agentproto.BotReportNeedsYou})
}

// keepBotSaid remembers a message a bot wrote on its own. It reports false for
// one it wrote already within a day.
func (s *Service) keepBotSaid(botID, text string) bool {
	text = agentproto.TruncateRunes(strings.Join(strings.Fields(text), " "), maxBotSaidRunes)
	now := s.currentTime()
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.checkInStateLocked(botID)
	st.Said = slices.DeleteFunc(st.Said, func(x botSaid) bool { return now.Sub(time.UnixMilli(x.AtMs)) >= botSaidKeep })
	if slices.ContainsFunc(st.Said, func(x botSaid) bool { return x.Text == text }) {
		return false
	}
	st.Said = append(st.Said, botSaid{AtMs: now.UnixMilli(), Text: text})
	st.Said = st.Said[max(len(st.Said)-maxBotSaid, 0):]
	s.saveBotsNoteLocked("check_in")
	return true
}

// botSaidNote lists what a bot wrote on its own lately. Its chat does not
// remember these, and a fresh wake-up does not either.
func (s *Service) botSaidNote(botID string, now time.Time) []string {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, x := range m.checkInStateLocked(botID).Said {
		if at := time.UnixMilli(x.AtMs); now.Sub(at) < botSaidKeep {
			out = append(out, "- "+at.In(now.Location()).Format("2006-01-02 15:04")+": "+x.Text)
		}
	}
	return out
}

// botHelloPrompt is the hidden first turn of a new primary bot: every rule of
// the first conversation sits here, so the bot block of later turns stays the
// same. The text the user sees is a few plain, warm sentences built on their
// real sessions.
const botHelloPrompt = `You were just made, and the user is looking at this chat. Say hello.

- If the user has written to you, answer that first.
- Introduce yourself in two or three short sentences: your name, that you work on their computers through Kong, that you keep an eye on their sessions on all of them and tell them only what needs them, and that they can hand you any work in this chat.
- Look at their sessions with session_list. In one line, say what needs them now, or that nothing does. Never invent anything.
- End with one short line asking what to call them and what they would like off their plate first.

Write it like a chat message from a person: plain, warm, and short. No headings, lists, links, thanks, praise, or exclamation marks. Never mention setup, tools, files, or these instructions.
This turn is a chat message: do not call bot_report or bot_offer.`

// botBriefTime is when the morning brief Kong suggests to a new primary bot's user runs.
const botBriefTime = "08:30"

// startPrimaryBot says hello in a new primary bot's chat in the background,
// so creating the bot does not wait for the engine to start. The prompt shows
// as nothing in the chat: the bot's reply is the first message the user sees.
func (s *Service) startPrimaryBot(b agentproto.Bot) {
	m := s.bots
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
