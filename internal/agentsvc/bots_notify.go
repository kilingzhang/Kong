//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"
)

// A bot tells the user about its message once, where they are: on the desktop
// they are using, or on their phone. Open apps report their presence; this
// computer decides.

const (
	// botPhoneDelay is how long a desktop in use has the user to itself before
	// a bot that needs them also alerts the phone.
	botPhoneDelay = 3 * time.Minute
	botPhoneRetry = time.Minute
	// botPhoneGiveUp is how late an alert may still reach the phone.
	botPhoneGiveUp = 30 * time.Minute

	maxBotNoticeRunes = 240
)

// botPresence is the last thing an open app said about itself.
type botPresence struct {
	agentproto.BotPresenceInput
	lastInput time.Time
	seen      time.Time
}

// watches reports whether someone is looking at the bot's chat in this app.
func (p botPresence) watches(botID string) bool { return p.atIt() && p.BotID == botID }

// atIt reports whether someone is looking at this app.
func (p botPresence) atIt() bool { return p.Focused && (p.InUse || p.IsPhone()) }

// botNotice is what the user has not seen yet of a bot. It outlives a
// restart, so the phone still hears of it.
type botNotice struct {
	Text     string `json:"text"`
	AtMs     int64  `json:"at_ms"`
	NeedsYou bool   `json:"needs_you,omitempty"`
	// PhoneAtMs is when the phone is told, 0 when it is not or has been.
	PhoneAtMs int64 `json:"phone_at_ms,omitempty"`
}

// botNoticeRoute is who hears about a message.
type botNoticeRoute struct {
	clients []string
	phone   bool
	delay   time.Duration // before the phone is told
	seen    bool          // the user is looking at the chat
}

// routeBotNotice decides who hears about a message of a bot.
func routeBotNotice(clients []botPresence, botID string, needsYou bool) botNoticeRoute {
	return routeNotice(clients, func(p botPresence) bool { return p.BotID == botID }, needsYou)
}

// routeNotice decides who hears about something. shows says that an app has it
// in front.
func routeNotice(clients []botPresence, shows func(botPresence) bool, needsYou bool) botNoticeRoute {
	var inUse []botPresence
	for _, p := range clients {
		if p.atIt() && shows(p) {
			return botNoticeRoute{seen: true}
		}
		if p.InUse && !p.IsPhone() {
			inUse = append(inUse, p)
		}
	}
	if len(inUse) > 0 {
		last := slices.MaxFunc(inUse, func(a, b botPresence) int {
			return cmp.Or(a.lastInput.Compare(b.lastInput), cmp.Compare(a.ClientID, b.ClientID))
		})
		return botNoticeRoute{clients: []string{last.ClientID}, phone: needsYou, delay: botPhoneDelay}
	}
	r := botNoticeRoute{phone: true}
	for _, p := range clients {
		if !p.Focused && !p.IsPhone() {
			r.clients = append(r.clients, p.ClientID)
		}
	}
	slices.Sort(r.clients)
	return r
}

// presentLocked lists the apps open now. Callers hold m.mu.
func (m *botManager) presentLocked(now time.Time) []botPresence {
	out := make([]botPresence, 0, len(m.presence))
	for id, p := range m.presence {
		if now.Sub(p.seen) > agentproto.BotPresenceKeepSeconds*time.Second {
			delete(m.presence, id)
			continue
		}
		out = append(out, p)
	}
	return out
}

// SetBotPresence records what an open app says about itself. Coming to a
// bot's chat, or being there when someone returns to the computer, is seeing
// what the bot had to say.
func (s *Service) SetBotPresence(in agentproto.BotPresenceInput) {
	if s == nil || s.bots == nil || strings.TrimSpace(in.ClientID) == "" {
		return
	}
	now := s.currentTime()
	m := s.bots
	m.mu.Lock()
	before := m.presence[in.ClientID]
	if in.Seq < before.Seq {
		m.mu.Unlock()
		return
	}
	if in.Gone {
		delete(m.presence, in.ClientID)
		m.tracker.Forget(in.ClientID)
		m.mu.Unlock()
		s.wakeBotEngine() // a message may have waited for them to leave
		return
	}
	p := botPresence{BotPresenceInput: in, lastInput: now.Add(-time.Duration(max(in.IdleSeconds, 0)) * time.Second), seen: now}
	if m.presence == nil {
		m.presence = map[string]botPresence{}
	}
	m.presence[in.ClientID] = p
	looked, saw := s.noteFrontLocked(in, before, now)
	m.mu.Unlock()
	if saw {
		s.noteUserTrace(looked)
	}
	if in.Apps != before.Apps || before.ClientID == "" {
		s.deviceAppsAllowed(in)
	}
	if in.Focused {
		s.botsSpeak(in.Language)
	}
	if came := in.Focused && in.BotID != "" && (!before.Focused || before.BotID != in.BotID); came || p.watches(in.BotID) {
		s.clearBotNotice(in.BotID)
	}
}

// botsSpeak has every bot here write in the language of the app the user is
// looking at.
func (s *Service) botsSpeak(language string) {
	lang := agentproto.NormalizeBotLanguage(language)
	if lang == "" {
		return
	}
	m := s.bots
	m.mu.Lock()
	changed := false
	for _, b := range m.bots {
		if b.Language != lang {
			b.Language, changed = lang, true
		}
	}
	if changed {
		// A failed save costs little: after a restart the first report says it again.
		_ = s.saveBotsLocked()
	}
	m.mu.Unlock()
	if changed {
		s.notifyBotsChanged()
	}
}

// noticeBot tells the user about a bot's message, unless they are looking at
// it or turned the bot's notifications off.
func (s *Service) noticeBot(botID, text string, needsYou bool) {
	text = agentproto.TruncateRunes(strings.TrimSpace(text), maxBotNoticeRunes)
	now := s.currentTime()
	m := s.bots
	m.mu.Lock()
	b := m.bots[botID]
	if b == nil || b.NotificationsOff || text == "" && !needsYou || m.closed {
		m.mu.Unlock()
		return
	}
	route := routeBotNotice(m.presentLocked(now), botID, needsYou)
	if route.seen {
		m.mu.Unlock()
		return
	}
	n := &botNotice{Text: text, AtMs: now.UnixMilli(), NeedsYou: needsYou}
	if before := m.meta.Notices[botID]; before != nil {
		n.NeedsYou = n.NeedsYou || before.NeedsYou
		// What already waits for the phone does not wait longer for being told again.
		n.PhoneAtMs = before.PhoneAtMs
	}
	if at := now.Add(route.delay).UnixMilli(); route.phone && (n.PhoneAtMs == 0 || at < n.PhoneAtMs) {
		n.PhoneAtMs = at
	}
	if m.meta.Notices == nil {
		m.meta.Notices = map[string]*botNotice{}
	}
	m.meta.Notices[botID] = n
	s.saveBotsNoteLocked("notice")
	out := agentproto.BotNotice{
		BotID: botID, ChatSessionID: b.ChatSessionID, Title: b.Name,
		Text: text, NeedsYou: n.NeedsYou, AtMs: n.AtMs, ClientIDs: route.clients,
	}
	m.mu.Unlock()
	if len(route.clients) > 0 && s.callbacks.onBotNotice != nil {
		s.callbacks.onBotNotice(out)
	}
	if route.phone && route.delay == 0 {
		s.wakeBotEngine()
	}
}

// clearBotNotice takes back what the user was told about a bot: open apps
// drop the notice, and the phone is not told any more.
func (s *Service) clearBotNotice(botID string) {
	m := s.bots
	m.mu.Lock()
	if m.meta.Notices[botID] == nil {
		m.mu.Unlock()
		return
	}
	delete(m.meta.Notices, botID)
	s.saveBotsNoteLocked("notice")
	out := agentproto.BotNotice{BotID: botID, Clear: true}
	if b := m.bots[botID]; b != nil {
		out.ChatSessionID = b.ChatSessionID
	}
	closed := m.closed
	m.mu.Unlock()
	if s.callbacks.onBotNotice != nil && !closed {
		s.callbacks.onBotNotice(out)
	}
}

// clearNoticeOfSaying takes a bot's notice back from every device when it is
// about a message whose subject the user has just opened or dealt with. A
// notice about something newer stays.
func (s *Service) clearNoticeOfSaying(botID string, said botSaying) {
	m := s.bots
	m.mu.Lock()
	n := m.meta.Notices[botID]
	its := n != nil && n.AtMs >= said.SaidMs && n.Text == agentproto.TruncateRunes(strings.TrimSpace(said.Text), maxBotNoticeRunes)
	m.mu.Unlock()
	if its {
		s.clearBotNotice(botID)
	}
}

// clearReadBotNotices takes back the notices of chats the user has read or
// answered from elsewhere. An app left open on a chat reads it with nobody
// there, so reading counts only while someone is at one of them.
func (s *Service) clearReadBotNotices(views []agentproto.BotView) {
	m := s.bots
	m.mu.Lock()
	var read []string
	if len(m.meta.Notices) > 0 {
		there := slices.ContainsFunc(m.presentLocked(s.currentTime()), func(p botPresence) bool { return p.InUse || p.IsPhone() && p.Focused })
		for _, v := range views {
			n := m.meta.Notices[v.ID]
			// A reply's notice comes just before its chat turns unread.
			settled := n != nil && s.currentTime().UnixMilli()-n.AtMs > 2000
			if settled && there && v.UnreadCount == 0 && v.AttentionCount == 0 || n != nil && v.NotificationsOff {
				read = append(read, v.ID)
			}
		}
	}
	m.mu.Unlock()
	for _, id := range read {
		s.clearBotNotice(id)
	}
}

// sendDueBotAlerts tells the phone what is due.
func (s *Service) sendDueBotAlerts(now time.Time) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	send := s.callbacks.sendBotAlert
	changed := false
	for id, n := range m.meta.Notices {
		b := m.bots[id]
		if n.PhoneAtMs == 0 || n.PhoneAtMs > now.UnixMilli() {
			continue
		}
		changed = true
		late := now.UnixMilli()-n.AtMs > (botPhoneDelay + botPhoneGiveUp).Milliseconds()
		// Hiding a bot keeps what it needs off the phone, as turning its notifications off does.
		if b == nil || b.NotificationsOff || b.Hidden || late || send == nil {
			n.PhoneAtMs = 0
			continue
		}
		n.PhoneAtMs = now.Add(botPhoneRetry).UnixMilli() // if this one fails
		alert := agentproto.BotNotice{BotID: id, ChatSessionID: b.ChatSessionID, Title: b.Name, Text: n.Text, NeedsYou: n.NeedsYou, AtMs: n.AtMs}
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			ctx, cancel := context.WithTimeout(m.ctx, botPhoneRetry/2)
			defer cancel()
			retry, err := send(ctx, alert)
			if err != nil {
				s.diagEvent("agent", "bots.alert_failed", map[string]any{"bot_id": id, "error": err.Error(), "retry": retry})
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			// A newer message has its own time.
			if n := m.meta.Notices[id]; n != nil && n.AtMs == alert.AtMs && (err == nil || !retry) {
				n.PhoneAtMs = 0
				s.saveBotsNoteLocked("notice")
			}
		}()
	}
	if changed {
		s.saveBotsNoteLocked("notice")
	}
}

// botRequestText is what a question or an approval asks, in one line. It is
// empty when the request does not say; apps then say that the bot waits.
func botRequestText(req agentproto.PendingRequest) string {
	for _, q := range req.Questions {
		if line := firstLine(q.Question); line != "" {
			return line
		}
	}
	if r := req.Card; r != nil && r.Title != "" {
		// "Run this command?" alone would not say which.
		if r.Computer == nil && req.Kind == agentproto.PendingRequestCommandExecution {
			return firstNonEmptyString(firstLine(req.Reason), firstLine(req.Command), r.Title)
		}
		return r.Title
	}
	return firstNonEmptyString(firstLine(req.Reason), firstLine(req.Command), strings.TrimSpace(req.ToolName))
}

// noticeBotRequest tells the user that a bot's chat waits for their answer.
func (s *Service) noticeBotRequest(req agentproto.PendingRequest) {
	if s.bots == nil {
		return
	}
	sess, _, ok := s.store.FindSession(req.SessionID)
	if !ok || !sess.IsBotChat() || sess.BotID == "" {
		return
	}
	s.noticeBot(sess.BotID, botRequestText(req), true)
}
