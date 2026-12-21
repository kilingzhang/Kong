//go:build !ios && !android

package agentsvc

import (
	"context"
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
	s.bots.mu.Unlock()
	if lines == nil {
		return nil
	}
	return lines(botID)
}

// TellBotAboutRoom wakes the bot that opened a room with news for the person.
// It never blocks: the wake goes out a moment later, with whatever else the
// room has by then.
func (s *Service) TellBotAboutRoom(botID, roomID, text string, end bool) {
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
	if _, _, _, _, err := s.deliverSystemEventTurn(ctx, b.ChatSessionID, prompt, agentproto.TurnOptions{SkipTranslation: true}, false, nil); err != nil {
		s.diagEvent("agent", "bots.room_wake_failed", map[string]any{"room_id": roomID, "bot_id": w.botID, "error": err.Error()})
	}
}
