//go:build !ios && !android

package agentsvc

import (
	"context"
	"slices"
	"time"

	"kong/internal/agentproto"
	"kong/locales"
)

// A bot that needs the user for something shows a card and works on without
// it. Once it has it, it goes on by itself: an app that works, a secret, a
// device's apps, or a step the user did in its browser.

// botWaitKeep is how long that holds. Later the user says what they want.
const botWaitKeep = 24 * time.Hour

// workOnWithout is what the bot hears with each such card.
const workOnWithout = "Do not wait for it. Do everything that does not depend on it, then end your turn and say in a sentence what waits for them. Kong tells you when they have done it, and you go on then."

// botAppWait is a Connect card a bot waits on.
type botAppWait struct {
	ID        string `json:"id"`
	BotID     string `json:"bot_id"`
	AppID     string `json:"app_id"`
	Name      string `json:"name"`
	AccountID string `json:"account_id,omitempty"`
	AtMs      int64  `json:"at_ms"`
}

// maxBotAppWaits caps the Connect cards bots wait on together.
const maxBotAppWaits = 50

// openCardsLocked lists what waits for the user on cards a bot showed since
// then, as the bot is told of it: a step in its browser, an app to connect, a
// key, or a device's app.
func (s *Service) openCardsLocked(botID string, since int64) (lines []string) {
	meta := &s.bots.meta
	for _, h := range meta.Handovers {
		if h.BotID == botID && h.State == agentproto.BotAskOpen && h.CreatedAtMs >= since {
			lines = append(lines, "- A step in your browser, on "+h.Site+": "+h.Reason)
		}
	}
	for _, w := range meta.AppWaits {
		if w.BotID == botID && w.AtMs >= since {
			lines = append(lines, "- Signing in to "+w.Name)
		}
	}
	for _, a := range meta.SecretAsks[botID] {
		if !a.Saved && a.CreatedAtMs >= since {
			lines = append(lines, "- The secret "+a.Name)
		}
	}
	for _, a := range meta.DeviceAsks {
		if a.BotID == botID && a.CreatedAtMs >= since {
			lines = append(lines, "- Allowing "+a.App+" on "+a.Device)
		}
	}
	return lines
}

// botWaitsForUserLocked reports whether a card in the bot's chat waits for the
// user. It stops waiting once the user writes about something else.
func (s *Service) botWaitsForUserLocked(botID string) bool {
	meta := &s.bots.meta
	since := s.currentTime().Add(-botWaitKeep).UnixMilli()
	if a := meta.Activity[botID]; a != nil {
		since = max(since, a.WroteAtMs)
	}
	return len(s.openCardsLocked(botID, since)) > 0 || slices.ContainsFunc(meta.Drafts[botID], func(d *botDraft) bool {
		return d.Draft.State == agentproto.BotDraftOpen && d.CreatedAtMs >= since
	})
}

// noteUserWrote records that the user wrote to a bot.
func (s *Service) noteUserWrote(botID string) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.meta.Activity == nil {
		m.meta.Activity = map[string]*botActivity{}
	}
	a := m.meta.Activity[botID]
	if a == nil {
		a = &botActivity{}
		m.meta.Activity[botID] = a
	}
	a.WroteAtMs = s.currentTime().UnixMilli()
	s.tireBotLocked(botID)
	s.saveBotsNoteLocked("wrote")
}

func (s *Service) waitForApp(b agentproto.Bot, a agentproto.BotApp, accountID string) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	list := slices.DeleteFunc(slices.Clone(m.meta.AppWaits), func(w botAppWait) bool { return w.BotID == b.ID && w.AppID == a.ID })
	list = append(list, botAppWait{ID: newBotRandomID(agentproto.BotConnectIDPrefix, 10), BotID: b.ID, AppID: a.ID, Name: a.Name, AccountID: accountID, AtMs: s.currentTime().UnixMilli()})
	m.meta.AppWaits = list[max(0, len(list)-maxBotAppWaits):]
	_ = s.saveBotsLocked()
}

// BotAppSignedIn lets the bots that wait for an app go on once it works.
func (s *Service) BotAppSignedIn(ctx context.Context, a agentproto.BotApp) {
	m := s.bots
	m.mu.Lock()
	var ready []botAppWait
	m.meta.AppWaits = slices.DeleteFunc(slices.Clone(m.meta.AppWaits), func(w botAppWait) bool {
		acc, ok := a.Account(w.AccountID)
		if w.AppID != a.ID || !ok || acc.State != agentproto.BotAppReady {
			return false
		}
		ready = append(ready, w)
		return true
	})
	if len(ready) > 0 {
		_ = s.saveBotsLocked()
	}
	m.mu.Unlock()
	for _, w := range ready {
		if b, ok := s.Bot(w.BotID); ok {
			s.botGoesOn(ctx, b, w.ID, w.AtMs, locales.In(b.Language).BotsAppConnectedMessage(a.Name))
		}
	}
}

// botGoesOn tells a bot, as the user's own message, that it has what it asked
// for. The user just gave it that, so this is their go-ahead.
func (s *Service) botGoesOn(ctx context.Context, b agentproto.Bot, id string, askedMs int64, text string) {
	s.botGoesOnIn(ctx, b, b.ChatSessionID, id, askedMs, text)
}

// jobGoesOn has the chat of a bot hear again how a job of its ends. A job that
// stopped to wait for the user has reported its end already.
func (s *Service) jobGoesOn(b agentproto.Bot, sessionID string) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || !sess.IsBotWork() || sess.Lineage.WakeParentSessionID != "" {
		return
	}
	home, device := sess.Lineage.SpawnedBySessionID, sess.Lineage.SpawnedByDevice
	if device == "" && (home == "" || home != b.ChatSessionID) {
		return // work of its work
	}
	s.registerSessionWakeOnDone(sessionID, device, home, sess.Title)
}

// botGoesOnIn is botGoesOn for a bot that asked in a piece of work of its own.
func (s *Service) botGoesOnIn(ctx context.Context, b agentproto.Bot, sessionID, id string, askedMs int64, text string) {
	if s.currentTime().UnixMilli()-askedMs > botWaitKeep.Milliseconds() {
		return
	}
	if device := s.computerOf(ctx, sessionID); device != "" {
		s.goOnElsewhere(device, agentproto.GoOn{SessionID: sessionID, MessageID: id, Text: text, AskedAtMs: askedMs})
		return
	}
	s.jobGoesOn(b, sessionID)
	if s.activeTurn(sessionID) != "" {
		// What is under way hears of it at once, as of any message of the user.
		if _, _, _, err := s.SteerTurnDetailed(ctx, agentproto.StartTurnOptions{SessionID: sessionID, Prompt: text, ClientMessageID: id, SkipTranslation: true}); err == nil {
			return
		}
	}
	if _, err := s.StartTurnWithClientMessageID(ctx, sessionID, text, agentproto.TurnOptions{ClientMessageID: id}); err != nil {
		s.diagEvent("agent", "bots.go_on_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
	}
}
