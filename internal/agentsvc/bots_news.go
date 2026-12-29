//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
)

// What happens in the user's sessions reaches the primary bot, and Kong
// decides without a model when that is worth a turn: once a burst is over,
// something that waits for the user or failed, and that they have not got to
// themselves, wakes the bot. Everything else waits for its next check-in.
// The bot is given all of it together with what the user did about each, and
// judges itself what to say. Nothing is dropped (docs/specs/bot-runtime.md,
// section 7.4).

const (
	// maxBotNews caps the news kept, looked at and not.
	maxBotNews = 20
	// maxBotNewsTurns caps the turns news starts in a day.
	maxBotNewsTurns = 30
	// By night news waits for the first check-in, unless the user wrote within
	// botAwakeFor.
	botNightStartHour = 22
	botNightEndHour   = 8
	botAwakeFor       = time.Hour
)

// botNewsDelay gathers a burst of news into one look. Tests shorten it.
var botNewsDelay = 90 * time.Second

// keepNewsLocked keeps what happened for the primary bot. A session has one
// entry, its latest. Callers hold m.mu.
func (s *Service) keepNewsLocked(events []botEvent) {
	m := s.bots
	var st *botCheckInState
	for id, b := range m.bots {
		if b.Primary {
			st = m.checkInStateLocked(id)
		}
	}
	if st == nil {
		return
	}
	kept := false
	nowMs := s.currentTime().UnixMilli()
	for _, e := range events {
		if e.SessionID == "" || e.BotWork && e.Kind == agentproto.BotEventSessionFinished {
			continue // its bot hears about it directly
		}
		if e.AtMs == 0 {
			e.AtMs = nowMs
		}
		older := func(have botEvent) bool { return have.SessionID == e.SessionID }
		st.Events = slices.DeleteFunc(st.Events, older)
		st.Inbox = append(slices.DeleteFunc(st.Inbox, older), e)
		kept = true
	}
	if !kept {
		return
	}
	if st.InboxMs == 0 {
		st.InboxMs = nowMs
	}
	st.Inbox = capNews(st.Inbox)
	s.saveBotsNoteLocked("news")
}

// capNews puts what needs the user first and drops the end of a long list.
func capNews(events []botEvent) []botEvent {
	sortBotEvents(events)
	return events[:min(len(events), maxBotNews)]
}

// newsIsOldLocked reports a session that waited for the user and no longer
// does: they have seen to it.
func (s *Service) newsIsOldLocked(e botEvent) bool {
	k, known := s.bots.engine.sessions.marks[e.SessionID]
	return known && e.Kind == agentproto.BotEventSessionWaiting && k.Pending == ""
}

// userGotTo reports whether the user did something about the session of a
// piece of news after it happened.
func (s *Service) userGotTo(e botEvent) bool {
	if s.db == nil || e.SessionID == "" {
		return false
	}
	rows, _ := s.db.ListUserTraces([]string{agentproto.Subject(agentproto.SubjectSession, e.SessionID)}, e.AtMs, 1)
	return len(rows) > 0
}

// lookAtNewsIfDue looks at the primary bot's news once its burst is over.
func (s *Service) lookAtNewsIfDue(now time.Time) {
	type look struct {
		bot  agentproto.Bot
		news []botEvent
		may  bool // a turn may start now
	}
	var looks []look
	m := s.bots
	m.mu.Lock()
	for id, b := range m.bots {
		st := m.checkInStateLocked(id)
		if len(st.Inbox) == 0 || st.looking || now.Sub(time.UnixMilli(st.InboxMs)) < botNewsDelay {
			continue
		}
		hour := now.In(s.botLocationLocked()).Hour()
		awake := hour >= botNightEndHour && hour < botNightStartHour
		if a := m.meta.Activity[id]; a != nil && now.Sub(time.UnixMilli(a.WroteAtMs)) < botAwakeFor {
			awake = true
		}
		if day := now.In(s.botLocationLocked()).Format("2006-01-02"); st.Day != day {
			st.Day, st.Own = day, 0
		}
		news := slices.DeleteFunc(slices.Clone(st.Inbox), s.newsIsOldLocked)
		st.looking = true
		looks = append(looks, look{bot: *b, news: news, may: b.Primary && !b.CheckIn.Off && awake && st.Own < maxBotNewsTurns})
	}
	m.mu.Unlock()
	for _, l := range looks {
		woke := false
		if l.may && slices.ContainsFunc(l.news, func(e botEvent) bool {
			return e.Kind != agentproto.BotEventSessionFinished && !s.userGotTo(e)
		}) {
			woke = s.wakeBot(l.bot, wakeNews, fmt.Sprintf(botpersona.News, strings.Join(s.newsLines(l.news), "\n"))) == nil
		}
		s.newsLookedAt(l.bot.ID, l.news, woke)
	}
}

// newsLines is news as a bot reads it: each piece with what the user did
// about its session since.
func (s *Service) newsLines(news []botEvent) []string {
	lines := make([]string, 0, len(news))
	for _, e := range news {
		line := "- " + e.String()
		if s.db != nil && e.SessionID != "" {
			rows, _ := s.db.ListUserTraces([]string{agentproto.Subject(agentproto.SubjectSession, e.SessionID)}, e.AtMs, 3)
			for _, trace := range s.traceLines(rows) {
				line += "\n  " + strings.TrimPrefix(trace, "- ")
			}
		}
		lines = append(lines, line)
	}
	return lines
}

// newsLookedAt records a look at news: what a turn was started for is told,
// and the rest waits for the next check-in.
func (s *Service) newsLookedAt(botID string, news []botEvent, woke bool) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.bots[botID] == nil {
		return // deleted meanwhile
	}
	st := m.checkInStateLocked(botID)
	st.looking = false
	// What came in meanwhile is looked at next, and takes the place of what
	// is older about the same session.
	st.Inbox = slices.DeleteFunc(st.Inbox, func(e botEvent) bool { return slices.Contains(news, e) || s.newsIsOldLocked(e) })
	st.InboxMs = 0
	if len(st.Inbox) > 0 {
		st.InboxMs = s.currentTime().UnixMilli()
	}
	if woke {
		st.Own++
	} else {
		later := slices.DeleteFunc(slices.Clone(news), func(e botEvent) bool {
			return slices.ContainsFunc(st.Inbox, func(x botEvent) bool { return x.SessionID == e.SessionID })
		})
		st.Events = capNews(append(st.Events, later...))
	}
	s.saveBotsNoteLocked("news")
	s.diagEvent("agent", "bots.news", map[string]any{"bot_id": botID, "news": len(news), "woke": woke})
}

// wakeBot starts a hidden turn in a bot's chat, or queues it there.
func (s *Service) wakeBot(b agentproto.Bot, title, body string) error {
	return s.wakeBotAbout(b, title, "", body)
}

// wakeBotAbout is wakeBot with what the turn is tracked by.
func (s *Service) wakeBotAbout(b agentproto.Bot, title, ref, body string) error {
	err := s.deliverToBotChat(b.ChatSessionID, agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:   agentproto.TurnItemSourceBotFollowup,
		Status: agentproto.SubagentStatusCompleted,
		Title:  title,
		Ref:    ref,
		Body:   strings.ReplaceAll(body, "</kong_system_event>", ""),
	}))
	if err != nil {
		s.diagEvent("agent", "bots.wake_failed", map[string]any{"bot_id": b.ID, "why": title, "error": err.Error()})
	}
	return err
}
