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

// What happens in the user's sessions reaches the primary bot at once, but
// seldom the user. A small model sorts it: what cannot wait, or is work for the
// bot, starts a hidden turn in its chat, and all the rest waits for the next
// check-in. Nothing is dropped. Alma sorts mail and messages this way; in Kong
// those start routines, which already run in the chat.

const (
	// maxBotNews caps the news kept, sorted and not.
	maxBotNews = 20
	// maxBotSortsPerHour caps the questions to the small model, and
	// maxBotNewsTurns the turns news starts in a day.
	maxBotSortsPerHour = 30
	maxBotNewsTurns    = 30
	// By night news waits for the first check-in, unless the user wrote within
	// botAwakeFor.
	botNightStartHour = 22
	botNightEndHour   = 8
	botAwakeFor       = time.Hour
)

// botTriageDelay gathers a burst of news into one question. Tests shorten it.
var botTriageDelay = 90 * time.Second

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
	for _, e := range events {
		if e.SessionID == "" || e.BotWork && e.Kind == agentproto.BotEventSessionFinished {
			continue // its bot hears about it directly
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
		st.InboxMs = s.currentTime().UnixMilli()
	}
	st.Inbox = capNews(st.Inbox)
	s.saveBotsNoteLocked("news")
}

// capNews puts what needs the user first and drops the end of a long list.
func capNews(events []botEvent) []botEvent {
	sortBotEvents(events)
	return events[:min(len(events), maxBotNews)]
}

// sortNewsIfDue has the primary bot's news sorted once its burst is over.
func (s *Service) sortNewsIfDue(now time.Time) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, b := range m.bots {
		st := m.checkInStateLocked(id)
		if len(st.Inbox) == 0 || st.sorting || now.Sub(time.UnixMilli(st.InboxMs)) < botTriageDelay {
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
		if !b.Primary || b.CheckIn.Off || !awake || st.Own >= maxBotNewsTurns || len(news) == 0 || !m.engine.takeSortSlot(now) {
			st.Events, st.Inbox, st.InboxMs = capNews(append(st.Events, news...)), nil, 0
			s.saveBotsNoteLocked("news")
			continue
		}
		st.sorting = true
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			s.sortNews(*b, news)
		}()
	}
}

// newsIsOldLocked reports a session that waited for the user and no longer
// does: they have seen to it.
func (s *Service) newsIsOldLocked(e botEvent) bool {
	k, known := s.bots.engine.sessions.marks[e.SessionID]
	return known && e.Kind == agentproto.BotEventSessionWaiting && k.Pending == ""
}

// takeSortSlot counts a question to the small model against its hourly limit.
// Callers hold m.mu.
func (e *botEngine) takeSortSlot(now time.Time) bool {
	e.sortTimes = slices.DeleteFunc(e.sortTimes, func(at time.Time) bool { return now.Sub(at) >= time.Hour })
	if len(e.sortTimes) >= maxBotSortsPerHour {
		return false
	}
	e.sortTimes = append(e.sortTimes, now)
	return true
}

// sortNews asks what to do with each piece of news and does it.
func (s *Service) sortNews(b agentproto.Bot, news []botEvent) {
	var now, later []botEvent
	for i, t := range s.triage(b, news) {
		if t.Action == botpersona.TriageWork || t.Action == botpersona.TriageNotify && t.Interrupt {
			now = append(now, news[i])
		} else {
			later = append(later, news[i])
		}
	}
	if len(now) > 0 {
		body := fmt.Sprintf(botpersona.News, "- "+describeBotEvents(now, ""))
		if err := s.wakeBot(b, "News", body); err != nil {
			later, now = append(later, now...), nil
		}
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.bots[b.ID] == nil {
		return // deleted meanwhile
	}
	st := m.checkInStateLocked(b.ID)
	st.sorting = false
	// What came in meanwhile is sorted next, and takes the place of what is
	// older about the same session.
	st.Inbox = slices.DeleteFunc(st.Inbox, func(e botEvent) bool { return slices.Contains(news, e) || s.newsIsOldLocked(e) })
	st.InboxMs = 0
	if len(st.Inbox) > 0 {
		st.InboxMs = s.currentTime().UnixMilli()
	}
	later = slices.DeleteFunc(later, func(e botEvent) bool {
		return slices.ContainsFunc(st.Inbox, func(x botEvent) bool { return x.SessionID == e.SessionID })
	})
	st.Events = capNews(append(st.Events, later...))
	if len(now) > 0 {
		st.Own++
	}
	s.saveBotsNoteLocked("news")
	s.diagEvent("agent", "bots.triage", map[string]any{"bot_id": b.ID, "news": len(news), "now": len(now)})
}

// triage asks the bot's engine about the news. Without an answer the bot looks
// itself at what failed or waits, and what finished can wait.
func (s *Service) triage(b agentproto.Bot, news []botEvent) []botpersona.Triaged {
	if chat, _, ok := s.store.FindSession(b.ChatSessionID); ok {
		lines := make([]string, len(news))
		for i, e := range news {
			lines[i] = e.String()
		}
		about, _ := s.botFileText(b.ID, agentproto.BotFileUser)
		out, err := s.askSmall(chat, botpersona.TriagePrompt(lines, about, s.memoriesAbout(b.ID, strings.Join(lines, "\n"))))
		if list, ok := botpersona.ParseTriage(out, len(news)); err == nil && ok {
			return list
		}
		s.diagEvent("agent", "bots.triage_failed", map[string]any{"bot_id": b.ID, "error": errorText(err)})
	}
	list := make([]botpersona.Triaged, len(news))
	for i, e := range news {
		list[i] = botpersona.Triaged{Action: botpersona.TriageNotify, Interrupt: e.Kind != agentproto.BotEventSessionFinished}
	}
	return list
}

// wakeBot starts a hidden turn in a bot's chat, or queues it there.
func (s *Service) wakeBot(b agentproto.Bot, title, body string) error {
	err := s.deliverToBotChat(b.ChatSessionID, agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:   agentproto.TurnItemSourceBotFollowup,
		Status: agentproto.SubagentStatusCompleted,
		Title:  title,
		Body:   strings.ReplaceAll(body, "</kong_system_event>", ""),
	}))
	if err != nil {
		s.diagEvent("agent", "bots.wake_failed", map[string]any{"bot_id": b.ID, "why": title, "error": err.Error()})
	}
	return err
}
