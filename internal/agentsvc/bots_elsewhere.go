//go:build !ios && !android

package agentsvc

import (
	"context"
	"slices"

	"kong/internal/agentproto"
)

// A Bot lives on one computer, and work it starts may run on another one
// (docs/specs/chat-home.md 8). There the work is a chat like any other that
// names the Bot and its computer. Its cards show in the Bot's chat, and the
// Bot hears of it as it does of work on its own computer.

// botOf is the Bot whose work a caller starts, and the computer that Bot lives
// on, empty for this one.
func (s *Service) botOf(ctx context.Context, caller *agentproto.Session) (botID, host string) {
	if caller == nil || caller.BotID == "" {
		return "", ""
	}
	host = caller.BotHost
	if from := callFromElsewhere(ctx); from != nil && host == "" {
		host = from.Device
	}
	if host == s.thisComputer() {
		host = ""
	}
	return caller.BotID, host
}

// botSession finds a session of a Bot here: its chat, or work it started on
// this or another computer.
func (s *Service) botSession(ctx context.Context, sessionID string) (agentproto.Session, bool) {
	if sess, _, ok := s.store.FindSession(sessionID); ok {
		return sess, true
	}
	if from := callFromElsewhere(ctx); from != nil {
		if from.Session == nil || from.Session.ID != sessionID || !s.ownsWork(*from.Session) {
			return agentproto.Session{}, false
		}
		sess := *from.Session
		sess.BotHost = ""
		return sess, true
	}
	_, sess, ok := s.chatElsewhere(ctx, sessionID)
	if !ok || !s.ownsWork(sess) {
		return agentproto.Session{}, false
	}
	sess.BotHost = ""
	return sess, true
}

// computerOf is the other computer that a session is on, empty for this one.
func (s *Service) computerOf(ctx context.Context, sessionID string) string {
	if from := callFromElsewhere(ctx); from != nil && from.Session != nil && from.Session.ID == sessionID {
		return from.Device
	}
	at, _, _ := s.chatElsewhere(ctx, sessionID)
	return at.HostID
}

// userAskedFor reports whether the user themselves asked for the turn a
// session is in.
func (s *Service) userAskedFor(ctx context.Context, sessionID string) bool {
	if from := callFromElsewhere(ctx); from != nil {
		return from.ForUser
	}
	return s.TurnUserDirected(sessionID)
}

// botWorkFolder is the folder on this computer that a session of a Bot works
// in, or the one all Bots here share when it works on another computer's files.
func (s *Service) botWorkFolder(ctx context.Context, sessionID string) (string, error) {
	if sess, proj, ok := s.folderUser(sessionID); ok {
		return s.resolveSessionCwd(sess, proj), nil
	}
	if _, ok := s.botSession(ctx, sessionID); !ok {
		return "", ErrSessionNotFound
	}
	return s.bots.files.ensureWorkspace()
}

// ownsWork reports whether a chat on another computer is work of a Bot here.
func (s *Service) ownsWork(sess agentproto.Session) bool {
	return sess.BotID != "" && sess.BotHost != "" && sess.BotHost == s.thisComputer() && !sess.IsBotChat()
}

// workElsewhere lists the work a Bot here has on the user's other computers.
func (s *Service) workElsewhere(botID string) []computerSession {
	return sessionsElsewhere(s.otherComputers(), nil, func(_ SessionComputer, sess agentproto.Session) bool {
		return sess.BotID == botID && s.ownsWork(sess)
	})
}

// tellWorkComputers tells the computers that run a Bot's work news about it.
func (s *Service) tellWorkComputers(news agentproto.BotChanged) {
	for _, c := range s.otherComputers() {
		if slices.ContainsFunc(c.Sessions, func(sess agentproto.Session) bool { return sess.BotID == news.BotID && s.ownsWork(sess) }) {
			s.noteOwner(c.HostID, agentproto.PeerNoteBotChanged, news)
		}
	}
}

// applyBotChanged gives the work a Bot has here the Bot's mode, or makes it the
// user's own once the Bot is gone.
func (s *Service) applyBotChanged(_ context.Context, from string, news agentproto.BotChanged) error {
	if news.Deleted {
		s.closeBotAsks(agentproto.BotCardClosed, func(a botAsk) bool { return a.BotID == news.BotID && a.BotHost == from })
		s.clearBotIDOnSessions(news.BotID)
		s.bots.mu.Lock()
		delete(s.bots.meta.Guests, news.BotID)
		s.saveBotsNoteLocked("guest")
		s.bots.mu.Unlock()
		return nil
	}
	if news.RuntimeMode == "" {
		return nil
	}
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.BotID == news.BotID && sess.BotHost == from && sess.RuntimeMode != news.RuntimeMode {
			s.setBotSessionMode(sess.ID, news.RuntimeMode)
		}
	}
	return nil
}

// asGuest is what a computer that runs a Bot's work has to know of the Bot.
func (s *Service) asGuest(b agentproto.Bot) *agentproto.GuestBot {
	rules, _ := s.botFileText(b.ID, agentproto.BotFileAgents)
	return &agentproto.GuestBot{
		ID: b.ID, Name: b.Name, Chat: b.ChatSessionID, Language: b.Language, Rules: agentproto.TruncateRunes(rules, maxBotRulesRunes),
		Voice: s.helperVoice(b), Guidance: s.BotGuidance().Text,
	}
}

// guestBot asks the computer of the Bot that owns a chat here about the Bot,
// for a turn of the chat. When it cannot say, what it last said still holds.
func (s *Service) guestBot(ctx context.Context, sess agentproto.Session) (agentproto.GuestBot, bool) {
	ctx, cancel := context.WithTimeout(ctx, ownerTurnTimeout)
	defer cancel()
	out, err := s.askOwner(ctx, sess.BotHost, agentproto.OwnerTurnInput{Session: agentproto.CallerRecord(sess)})
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	known, ok := m.meta.Guests[sess.BotID]
	if err != nil || out.Bot == nil {
		return known, ok
	}
	if !ok || known != *out.Bot {
		if m.meta.Guests == nil {
			m.meta.Guests = map[string]agentproto.GuestBot{}
		}
		m.meta.Guests[sess.BotID] = *out.Bot
		s.saveBotsNoteLocked("guest")
	}
	return *out.Bot, true
}

// passBotCard shows a card of a Bot's work in the Bot's chat on another
// computer, or tells the other computer that keeps the card how it ended.
func (s *Service) passBotCard(device string, ask botAsk, opens bool) {
	card := agentproto.BotCard{ID: ask.Req.ID, BotID: ask.BotID, WorkID: ask.WorkID, Key: ask.Key, Answer: ask.Answer, Ended: ask.Ended}
	if opens {
		req := clonePendingRequest(ask.Req)
		if req.Card != nil && req.Card.Computer != nil && req.Card.Computer.Here {
			about := *req.Card
			about.Computer = &agentproto.CardComputer{ID: s.thisComputer(), Name: s.thisComputerName()}
			req.Card = &about
		}
		card.Request = &req
	}
	s.noteOwner(device, agentproto.PeerNoteBotCard, card)
}

// applyBotCard shows a card for work that a Bot here has on another computer,
// or ends one that was answered there.
func (s *Service) applyBotCard(_ context.Context, from string, card agentproto.BotCard) error {
	if card.Request == nil {
		d := agentproto.RequestDecision{Action: "decline"}
		if card.Answer != nil {
			d = *card.Answer
		}
		// It may have ended here at the same time, which is just as well.
		_ = s.endBotAsk(card.ID, d, card.Ended, "", from)
		return nil
	}
	b, ok := s.Bot(card.BotID)
	if !ok {
		s.passBotCard(from, botAsk{Req: agentproto.PendingRequest{ID: card.ID}, BotID: card.BotID, Ended: agentproto.BotCardClosed}, false)
		return nil
	}
	ask := botAsk{Req: clonePendingRequest(*card.Request), BotID: b.ID, WorkID: card.WorkID, WorkHost: from, Twin: true, Key: card.Key}
	ask.Req.ID, ask.Req.SessionID = card.ID, b.ChatSessionID
	if c := ask.Req.Card; c != nil && c.Computer != nil {
		c.Computer.Here = c.Computer.ID == s.thisComputer()
	}
	m := s.bots
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return context.Canceled
	}
	if i := slices.IndexFunc(m.meta.Asks, func(a botAsk) bool { return a.Req.ID == card.ID }); i >= 0 {
		m.meta.Asks[i].WorkID = card.WorkID
		s.saveBotsNoteLocked("ask")
		m.mu.Unlock()
		return nil
	}
	m.meta.Asks = append(m.meta.Asks, ask)
	s.saveBotsNoteLocked("ask")
	m.mu.Unlock()
	s.showNewBotAsk(ask)
	return nil
}

// goOnElsewhere starts a turn of a Bot's work on another computer with what
// the user decided or did for it here.
func (s *Service) goOnElsewhere(device string, in agentproto.GoOn) {
	s.noteOwner(device, agentproto.PeerNoteGoOn, in)
}

func (s *Service) applyGoOn(ctx context.Context, from string, in agentproto.GoOn) error {
	sess, _, ok := s.store.FindSession(in.SessionID)
	switch {
	case !ok || sess.BotHost != from:
	case in.Aside:
		_, _ = s.sendInternalSteer(sess.ID, in.Text)
	default:
		s.botGoesOnIn(ctx, agentproto.Bot{ID: sess.BotID}, sess.ID, in.MessageID, in.AskedAtMs, in.Text)
	}
	return nil
}
