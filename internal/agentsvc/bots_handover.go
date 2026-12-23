//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/locales"
)

// What only the user can do or know in a page, above all signing in, they do
// themselves: the bot shows a Take over card in its chat, the user does the
// step in the bot's browser, and then the bot goes on by itself. The browser
// keeps the sign-in, so this is needed once per website.

// maxBotHandovers caps the cards this computer keeps for all its bots.
const maxBotHandovers = 200

// botHandover is a Take over card and whose it is.
type botHandover struct {
	BotID string `json:"bot_id"`
	agentproto.BotHandover
}

// HandleHandOver shows the card that asks the user to do a step themselves.
func (s *Service) HandleHandOver(ctx context.Context, sessionID string, raw json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfSession(ctx, sessionID, "hand_over")
	if err != nil {
		return nil, err
	}
	var args struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "args", Reason: err.Error()}
	}
	reason := agentproto.TruncateRunes(strings.Join(strings.Fields(args.Reason), " "), 300)
	if reason == "" {
		return nil, &agentproto.BotInvalidError{Field: "reason", Reason: "say what the user should do"}
	}
	site := ""
	if scr, err := s.openBotScreen(ctx, sessionID); err == nil {
		site, _ = scr.Page()
	}
	if site == "" {
		return nil, &agentproto.BotInvalidError{Field: "page", Reason: "no page is open in your browser. Open it first"}
	}
	s.closeHandovers(sessionID)
	h := botHandover{BotID: b.ID, BotHandover: agentproto.BotHandover{
		ID: newBotRandomID(agentproto.BotHandoverIDPrefix, 10), SessionID: sessionID, Reason: reason, Site: site, State: agentproto.BotAskOpen, CreatedAtMs: s.currentTime().UnixMilli(),
	}}
	m := s.bots
	m.mu.Lock()
	list := append(slices.Clone(m.meta.Handovers), &h)
	m.meta.Handovers = list[max(0, len(list)-maxBotHandovers):]
	err = s.saveBotsLocked()
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.emitHandover(b, h.BotHandover)
	if !s.TurnUserDirected(b.ChatSessionID) {
		s.noteBotMessage(b, botMessageNote{text: reason, unread: true, tell: true})
	}
	return json.Marshal(map[string]any{"state": "waiting", "note": "The user sees a card with Take over below your message. Leave your browser on that page for them. " + workOnWithout})
}

func (s *Service) emitHandover(b agentproto.Bot, h agentproto.BotHandover) {
	s.EmitSchedulerEvent(b.ChatSessionID, agentproto.SchedulerEventMeta{
		Module:      agentproto.SchedulerModuleBot,
		EventKind:   agentproto.BotEventHandover,
		Title:       h.Reason,
		CreatedAtMs: s.currentTime().UnixMilli(),
		Bot:         &agentproto.BotEventDetail{BotID: b.ID, Handover: &h},
	})
	s.notifyBotsChangedSoon()
	s.botScreenChanged(h.SessionID)
}

// openHandover is what a bot wants the user to do on a screen, if anything.
func (s *Service) openHandover(sessionID string) string {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, h := range m.meta.Handovers {
		if h.SessionID == sessionID && h.State == agentproto.BotAskOpen {
			return h.Reason
		}
	}
	return ""
}

// endHandovers settles the open cards of a session and returns them.
func (s *Service) endHandovers(sessionID, state string) (ended []botHandover) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, h := range m.meta.Handovers {
		if h.SessionID == sessionID && h.State == agentproto.BotAskOpen {
			h.State = state
			ended = append(ended, *h)
		}
	}
	if len(ended) > 0 {
		_ = s.saveBotsLocked()
	}
	return ended
}

// closeHandovers ends the open cards of a session without the step they asked for.
func (s *Service) closeHandovers(sessionID string) {
	for _, h := range s.endHandovers(sessionID, agentproto.BotAskClosed) {
		if b, ok := s.Bot(h.BotID); ok {
			s.emitHandover(b, h.BotHandover)
		}
	}
}

// handoverDone lets a bot go on after the user did the step it asked for.
func (s *Service) handoverDone(ctx context.Context, sessionID string) {
	for _, h := range s.endHandovers(sessionID, agentproto.BotAskDone) {
		if b, ok := s.Bot(h.BotID); ok {
			s.emitHandover(b, h.BotHandover)
			s.botGoesOnIn(ctx, b, sessionID, h.ID, h.CreatedAtMs, locales.In(b.Language).BotsHandoverDoneMessage())
		}
	}
}
