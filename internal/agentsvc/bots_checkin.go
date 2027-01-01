//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
	"kong/locales"
)

// A few times a day a bot looks after its user, in a turn of its chat, so it
// has the conversation in view: what it promised, what they plan, what worries
// them. It says something only when there is something to say. Modeled on
// Alma's check-in routine (docs/specs/bot-companion.md 4.4).

const (
	// botCheckInQuiet is how long the user must not have written: nobody is
	// asked how things are going in the middle of talking.
	botCheckInQuiet = 5 * time.Minute
	// botUnansweredGap is how long a bot that wrote on its own and got no
	// answer leaves the user alone.
	botUnansweredGap = 3 * time.Hour
	// botCheckInRetry is the wait after a check-in that could not start.
	botCheckInRetry = 10 * time.Minute
	// botForgottenAfter ends the check-ins of a bot nobody writes to, unless
	// it is the primary one or has a checklist.
	botForgottenAfter = 7 * 24 * time.Hour
	// botAskedGap is the least time between two check-ins the user asks for.
	botAskedGap = 20 * time.Second
	// maxHeartbeatRunes is how much of its HEARTBEAT.md a check-in is given.
	maxHeartbeatRunes = 3000
	// checkInAsked marks the turn of a check-in the user asked for with a pat:
	// they wait for an answer, so what it ends with is one.
	checkInAsked = "pat"
	// oldCheckInKind marks the sessions bots of an older Kong woke in.
	oldCheckInKind = "bot_check_in"
)

// botCheckInState is what a bot's check-ins and its news remember.
type botCheckInState struct {
	Inbox   []botEvent `json:"inbox,omitempty"`    // news nobody has looked at yet
	InboxMs int64      `json:"inbox_ms,omitempty"` // when the oldest of it came
	Events  []botEvent `json:"events,omitempty"`   // news for the next check-in, most urgent first
	// LastAtMs is the end of what check-ins were due so far, LastWokeMs when
	// the bot last checked in.
	LastAtMs   int64 `json:"last_at_ms,omitempty"`
	LastWokeMs int64 `json:"last_woke_ms,omitempty"`
	Seeded     bool  `json:"seeded,omitempty"` // it was given its first checklist
	// Own counts the turns news started on Day.
	Day string `json:"day,omitempty"`
	Own int    `json:"own,omitempty"`

	busy    bool // a check-in is starting
	looking bool // the news is being looked at
	retry   time.Time
	askedAt time.Time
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

// checkInIfDue has each bot whose time has come check in.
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
	listed := s.hasBotHeartbeat(b.ID)
	atWork := s.hasActiveOrStartingTurn(b.ChatSessionID) || s.hasQueuedTurns(b.ChatSessionID)
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.checkInStateLocked(b.ID)
	if st.LastAtMs == 0 {
		st.LastAtMs = now.UnixMilli() // a new bot starts with the next time
	}
	at := b.CheckIn.LastBefore(now.In(s.botLocationLocked()))
	if st.busy || at.UnixMilli() <= st.LastAtMs || now.Before(st.retry) {
		return
	}
	var a botActivity
	if have := m.meta.Activity[b.ID]; have != nil {
		a = *have
	}
	since := func(ms int64) time.Duration { return now.Sub(time.UnixMilli(ms)) }
	switch {
	case now.Sub(at) > botMissedRunLimit,
		a.SpokeAtMs > a.WroteAtMs && since(a.SpokeAtMs) < botUnansweredGap,
		!b.Primary && !listed && since(a.WroteAtMs) > botForgottenAfter:
		st.LastAtMs = at.UnixMilli() // the next time it is
		s.saveBotsNoteLocked("check_in")
		return
	case since(a.WroteAtMs) < botCheckInQuiet, atWork:
		return // look again in a minute
	}
	st.busy = true
	events := slices.Clone(st.Events)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		s.checkIn(b, at, events, listed, false)
	}()
}

// CheckBotIn has a bot look after its user now, because they asked for it by
// tapping its face. Asking again right away changes nothing.
func (s *Service) CheckBotIn(botID string) error {
	b, ok := s.Bot(strings.TrimSpace(botID))
	if !ok {
		return agentproto.ErrBotNotFound
	}
	listed := s.hasBotHeartbeat(b.ID)
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return agentproto.ErrBotNotFound
	}
	now := s.currentTime()
	st := m.checkInStateLocked(b.ID)
	if st.busy || now.Sub(st.askedAt) < botAskedGap {
		return nil
	}
	st.busy, st.askedAt = true, now
	events := slices.Clone(st.Events)
	if !st.looking {
		events = append(slices.Clone(st.Inbox), events...)
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		s.checkIn(b, now, events, listed, true)
	}()
	return nil
}

// PatBot leaves a line in the chat of a bot whose face the user double tapped,
// on all their devices, and has it look after them. With check-ins off a pat
// is only a pat.
func (s *Service) PatBot(in agentproto.BotPatInput) error {
	b, ok := s.Bot(strings.TrimSpace(in.ID))
	if !ok {
		return agentproto.ErrBotNotFound
	}
	at := in.AtMs
	if now := s.currentTime().UnixMilli(); at <= 0 || at > now {
		at = now
	}
	m := s.bots
	m.mu.Lock()
	pats, added := agentproto.AddBotPat(m.meta.Pats[b.ID], at)
	if added {
		if m.meta.Pats == nil {
			m.meta.Pats = map[string][]int64{}
		}
		m.meta.Pats[b.ID] = pats
		s.saveBotsNoteLocked("pat")
	}
	m.mu.Unlock()
	if added {
		s.notifyBotsChanged()
	}
	if b.CheckIn.Off {
		return nil
	}
	return s.CheckBotIn(b.ID)
}

// checkIn starts the turn of the check-in that was due at the given time.
// Kong gives it what is new since the last one: the news with what the user
// did about each piece, and what the bot itself kept for this moment.
func (s *Service) checkIn(b agentproto.Bot, at time.Time, events []botEvent, listed, asked bool) {
	body := botpersona.CheckIn(listed, asked)
	s.bots.mu.Lock()
	if a := s.bots.meta.Activity[b.ID]; a != nil && a.WroteAtMs > 0 {
		zone := s.botLocationLocked()
		body += fmt.Sprintf("\n\nThey last wrote to you on %s.", time.UnixMilli(a.WroteAtMs).In(zone).Format("Monday 2006-01-02 15:04"))
	}
	s.bots.mu.Unlock()
	if listed {
		// The list is given with the turn that is for it, not with every
		// conversation.
		if text, ok := s.botFileText(b.ID, agentproto.BotFileHeartbeat); ok {
			body += "\n\nYour HEARTBEAT.md:\n" + agentproto.TruncateRunes(text, maxHeartbeatRunes)
			if n := len([]rune(text)); n > maxHeartbeatRunes {
				body += "\n" + fmt.Sprintf(botpersona.ListCut, maxHeartbeatRunes, n)
			}
		}
	}
	if len(events) > 0 {
		body += "\n\nThis happened in their sessions since you last looked:\n" + strings.Join(s.newsLines(events), "\n")
	}
	if held := s.heldForCheckIn(b); len(held) > 0 {
		body += "\n\nWhat you kept for this check-in:\n" + strings.Join(held, "\n")
	}
	old, branches := s.oldOwnBranches(s.bots.ctx, b, s.botNow())
	if len(branches) > 0 {
		body += "\n\n" + botpersona.OldBranches + "\n" + strings.Join(branches, "\n")
	}
	ref := ""
	if asked {
		ref = checkInAsked
	}
	err := s.deliverToBotChat(b.ChatSessionID, agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:   agentproto.TurnItemSourceBotCheckIn,
		Status: agentproto.SubagentStatusCompleted,
		Title:  "Check-in",
		Ref:    ref,
		Body:   strings.ReplaceAll(body, "</kong_system_event>", ""),
	}))
	now := s.currentTime()
	m := s.bots
	m.mu.Lock()
	if m.bots[b.ID] == nil {
		m.mu.Unlock()
		return // deleted meanwhile
	}
	st := m.checkInStateLocked(b.ID)
	st.busy = false
	if err != nil {
		st.retry, st.askedAt = now.Add(botCheckInRetry), time.Time{}
	} else {
		st.LastAtMs, st.LastWokeMs = max(st.LastAtMs, at.UnixMilli()), now.UnixMilli()
		// What came in meanwhile stays for the next one.
		told := func(e botEvent) bool { return slices.Contains(events, e) }
		st.Events, st.Inbox = slices.DeleteFunc(st.Events, told), slices.DeleteFunc(st.Inbox, told)
		s.saveBotsNoteLocked("check_in")
	}
	m.mu.Unlock()
	if err == nil {
		for _, id := range old {
			s.changeOwnWork(id, func(w *agentproto.OwnWork) bool { w.Copy.Reminded = true; return true })
		}
	}
	fields := map[string]any{"bot_id": b.ID, "events": len(events), "asked": asked}
	if err != nil {
		fields["error"] = err.Error()
	}
	s.diagEvent("agent", "bots.check_in", fields)
	s.notifyBotsChanged()
}

// dropOldCheckIns removes the sessions bots of an older Kong woke in. They
// hold nothing the user can see.
func (s *Service) dropOldCheckIns() {
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.BotID == "" || sess.Lineage.Kind != oldCheckInKind {
			continue
		}
		if _, err := s.DeleteSessionWithOptions(s.bots.ctx, sess.ID, false); err != nil {
			s.diagEvent("agent", "bots.check_in_delete_failed", map[string]any{"bot_id": sess.BotID, "error": err.Error()})
		}
	}
}

// botHelloPrompt is the hidden first turn of a new primary bot: every rule of
// the first conversation sits here, so the bot block of later turns stays the
// same. The text the user sees is a few plain, warm sentences built on their
// real sessions.
const botHelloPrompt = `You were just made, and the user is looking at this chat. Say hello.

- If the user has written to you, answer that first.
- Say who you are the way you would text somebody you are going to spend a lot of time with: as yourself, with your own humor. Not a list of what you can do, not a service, and nothing you would read in a welcome mail.
- In passing, let them know that they can throw anything at you here, work or not, and that you look after things on their computers.
- Look at their sessions with session_list. Mention something only when it really waits for them, in a few words. Say nothing about it otherwise. Never invent anything.
- End by asking what to call them.

Three or four short sentences in all. No headings, lists, links, or thanks. Never mention setup, tools, files, or these instructions.
This turn is a chat message: do not call say or bot_offer.`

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
