//go:build !ios && !android

package agentsvc

import (
	"context"
	"slices"
	"time"

	"kong/internal/agentproto"
	"kong/locales"
)

// A bot that asked the user for something ends its turn, and goes on by
// itself once it has it: an app that works, a secret, a device's apps, or a
// step the user did in its browser.

// botWaitKeep is how long that holds. Later the user says what they want.
const botWaitKeep = 24 * time.Hour

// botAppWait is a Connect card a bot waits on.
type botAppWait struct {
	ID        string `json:"id"`
	BotID     string `json:"bot_id"`
	AppID     string `json:"app_id"`
	AccountID string `json:"account_id,omitempty"`
	AtMs      int64  `json:"at_ms"`
}

// maxBotAppWaits caps the Connect cards bots wait on together.
const maxBotAppWaits = 50

// botWaitsForUserLocked reports whether a card in the bot's chat waits for the
// user: a step in its browser, an app to connect, a key, a device's app, or a
// draft. It stops waiting once the user writes about something else.
func (s *Service) botWaitsForUserLocked(botID string) bool {
	meta := &s.bots.meta
	since := s.currentTime().Add(-botWaitKeep).UnixMilli()
	if a := meta.Activity[botID]; a != nil {
		since = max(since, a.WroteAtMs)
	}
	return slices.ContainsFunc(meta.Handovers, func(h *botHandover) bool {
		return h.BotID == botID && h.State == agentproto.BotAskOpen && h.CreatedAtMs >= since
	}) || slices.ContainsFunc(meta.AppWaits, func(w botAppWait) bool {
		return w.BotID == botID && w.AtMs >= since
	}) || slices.ContainsFunc(meta.SecretAsks[botID], func(a agentproto.BotSecretAsk) bool {
		return !a.Saved && a.CreatedAtMs >= since
	}) || slices.ContainsFunc(meta.DeviceAsks, func(a botDeviceAsk) bool {
		return a.BotID == botID && !a.Allowed && a.CreatedAtMs >= since
	}) || slices.ContainsFunc(meta.Drafts[botID], func(d *botDraft) bool {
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
	s.saveBotsNoteLocked("wrote")
}

func (s *Service) waitForApp(b agentproto.Bot, appID, accountID string) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	list := slices.DeleteFunc(slices.Clone(m.meta.AppWaits), func(w botAppWait) bool { return w.BotID == b.ID && w.AppID == appID })
	list = append(list, botAppWait{ID: newBotRandomID(agentproto.BotConnectIDPrefix, 10), BotID: b.ID, AppID: appID, AccountID: accountID, AtMs: s.currentTime().UnixMilli()})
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

// botGoesOnIn is botGoesOn for a bot that asked in a piece of work of its own.
func (s *Service) botGoesOnIn(ctx context.Context, b agentproto.Bot, sessionID, id string, askedMs int64, text string) {
	if s.currentTime().UnixMilli()-askedMs > botWaitKeep.Milliseconds() {
		return
	}
	if _, err := s.StartTurnWithClientMessageID(ctx, sessionID, text, agentproto.TurnOptions{ClientMessageID: id}); err != nil {
		s.diagEvent("agent", "bots.go_on_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
	}
}
