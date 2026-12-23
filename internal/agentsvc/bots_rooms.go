//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// A room a bot opens is its work (docs/specs/hive.md 7.6). Kong wakes the
// bot's chat with what the room has for the person and with the room's end,
// and the bot tells the user. News that comes within a moment reaches the bot
// as one wake.

// maxRoomWakesPerHour keeps a room that keeps calling for the person from
// keeping its bot busy. The room's end always gets through.
const maxRoomWakesPerHour = 20

// roomNewsWait gathers a room's news that comes together into one wake.
var roomNewsWait = 2 * time.Second

// botRooms is what bots know of the rooms they opened.
type botRooms struct {
	// lines lists a bot's rooms at work for its block.
	lines   func(botID string) []string
	pending map[string]*botRoomWake // by room ID
}

// botRoomWake is the news of one room on its way to the bot.
type botRoomWake struct {
	botID string
	texts []string
	end   bool
}

// botHive is a hive that a bot here opened on another computer.
type botHive struct {
	BotID string `json:"bot_id"`
	Host  string `json:"host"`
	// Line says where it stands, as last heard. It is empty once it is done.
	Line string `json:"line,omitempty"`
}

// SetBotRooms gives bots the lines of their rooms at work, for their block.
func (s *Service) SetBotRooms(lines func(botID string) []string) {
	if s == nil || s.bots == nil {
		return
	}
	s.bots.mu.Lock()
	s.bots.rooms.lines = lines
	s.bots.mu.Unlock()
}

// botRoomLines are a bot's rooms at work.
func (s *Service) botRoomLines(botID string) []string {
	s.bots.mu.Lock()
	lines := s.bots.rooms.lines
	var away []botHive
	for _, id := range slices.Sorted(maps.Keys(s.bots.meta.Hives)) {
		if h := s.bots.meta.Hives[id]; h.BotID == botID && h.Line != "" {
			away = append(away, h)
		}
	}
	s.bots.mu.Unlock()
	var out []string
	if lines != nil {
		out = lines(botID)
	}
	for _, h := range away {
		if !s.computerOnline(h.Host) {
			h.Line += fmt.Sprintf(" (when %s was last online)", s.computerName(h.Host))
		}
		out = append(out, h.Line)
	}
	return out
}

// hivesElsewhere are the hives a bot here opened on other computers.
func (s *Service) hivesElsewhere(botID string) map[string]botHive {
	s.bots.mu.Lock()
	defer s.bots.mu.Unlock()
	out := map[string]botHive{}
	for id, h := range s.bots.meta.Hives {
		if h.BotID == botID {
			out[id] = h
		}
	}
	return out
}

// keepHive notes where a hive of a bot here is and how it stands, or forgets
// one that is over.
func (s *Service) keepHive(roomID string, h botHive, over bool) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if was, known := m.meta.Hives[roomID]; m.closed || known && !over && was == h || !known && over {
		return
	}
	if over {
		delete(m.meta.Hives, roomID)
	} else {
		if m.meta.Hives == nil {
			m.meta.Hives = map[string]botHive{}
		}
		m.meta.Hives[roomID] = h
	}
	s.saveBotsNoteLocked("hive")
}

// applyRoomBot hears of a hive that a bot here opened on the computer from.
func (s *Service) applyRoomBot(_ context.Context, from string, news agentproto.RoomBotNews) error {
	if _, ok := s.Bot(news.BotID); !ok {
		return nil
	}
	s.keepHive(news.RoomID, botHive{BotID: news.BotID, Host: from, Line: news.Line}, news.Over)
	if news.Text == "" {
		return nil
	}
	if len(news.Files) == 0 {
		s.TellBotAboutRoom("", news)
		return nil
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return context.Canceled
	}
	m.wg.Add(1)
	go func() { // a large file takes longer than a note may
		defer m.wg.Done()
		for at, here := range s.fetchRoomFiles(m.ctx, from, news.Files) {
			news.Text = strings.ReplaceAll(news.Text, at, here)
		}
		s.TellBotAboutRoom("", news)
	}()
	return nil
}

// TellBotAboutRoom wakes the bot that opened a room, on the computer host or
// on this one, with news for the person. It never blocks: the wake goes out a
// moment later, with whatever else the room has by then.
func (s *Service) TellBotAboutRoom(host string, news agentproto.RoomBotNews) {
	if host != "" {
		s.noteOwner(host, agentproto.PeerNoteRoomBot, news)
		return
	}
	botID, roomID, text, end := news.BotID, news.RoomID, news.Text, news.End
	m := s.bots
	if m == nil || botID == "" || strings.TrimSpace(text) == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	if m.rooms.pending == nil {
		m.rooms.pending = map[string]*botRoomWake{}
	}
	w := m.rooms.pending[roomID]
	if w == nil {
		w = &botRoomWake{botID: botID}
		m.rooms.pending[roomID] = w
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			select {
			case <-m.ctx.Done():
				return
			case <-time.After(roomNewsWait):
			}
			s.deliverRoomNews(roomID)
		}()
	}
	w.texts = append(w.texts, text)
	w.end = w.end || end
}

// deliverRoomNews wakes the bot's chat with a room's news.
func (s *Service) deliverRoomNews(roomID string) {
	m := s.bots
	m.mu.Lock()
	w := m.rooms.pending[roomID]
	delete(m.rooms.pending, roomID)
	if w == nil || m.closed {
		m.mu.Unlock()
		return
	}
	allowed := w.end || m.engine.takeRunSlot("room:"+roomID, maxRoomWakesPerHour, s.currentTime())
	m.mu.Unlock()
	if !allowed {
		s.diagEvent("agent", "bots.room_wake_limited", map[string]any{"room_id": roomID, "bot_id": w.botID})
		return
	}
	b, ok := s.Bot(w.botID)
	if !ok || b.ChatSessionID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(m.ctx, scheduledTaskDispatchTimeout)
	defer cancel()
	prompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:   agentproto.TurnItemSourceRoomWake,
		Status: agentproto.SubagentStatusCompleted,
		Detail: agentproto.KongWake(agentproto.RoomWakeRoomNews, "").Detail(),
		Ref:    roomID,
		Body:   strings.ReplaceAll(strings.Join(w.texts, "\n\n"), "</kong_system_event>", ""),
	})
	if _, _, _, _, err := s.deliverSystemEventTurn(ctx, b.ChatSessionID, prompt, agentproto.TurnOptions{Translation: agentproto.TranslationSkip}, false, nil); err != nil {
		s.diagEvent("agent", "bots.room_wake_failed", map[string]any{"room_id": roomID, "bot_id": w.botID, "error": err.Error()})
	}
}
