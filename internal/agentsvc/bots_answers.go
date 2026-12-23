//go:build !ios && !android

package agentsvc

import (
	"context"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/locales"
)

// What happens once the user answers a card of a bot (bots_asks.go): the bot
// hears of it in the turn under way, or in one that starts now.

// answerBotAsk takes the user's answer on a card and lets the bot go on with
// it. ended says how the card ended when that was not their answer. writing
// is the session in which a message of theirs is about to reach the bot.
func (s *Service) answerBotAsk(id string, d agentproto.RequestDecision, ended, writing string) error {
	return s.endBotAsk(id, d, ended, writing, "")
}

// endBotAsk is answerBotAsk for an answer that comes from another computer,
// which keeps the card too, or from here when from is empty.
func (s *Service) endBotAsk(id string, d agentproto.RequestDecision, ended, writing, from string) error {
	m := s.bots
	yes := ended == "" && acceptsRequest(d)
	m.mu.Lock()
	i := slices.IndexFunc(m.meta.Asks, func(a botAsk) bool { return a.Req.ID == id && a.open() })
	if i < 0 {
		m.mu.Unlock()
		s.hideBotAsk(id, agentproto.BotCardClosed)
		return agentproto.ErrRequestNotFound
	}
	ask := m.meta.Asks[i]
	ask.Answer = &agentproto.RequestDecision{Action: "decline"}
	if yes {
		ask.Answer = &agentproto.RequestDecision{Action: "accept", Answers: d.Answers, HandlerAttribution: "user"}
	}
	ask.AnsweredMs, ask.Ended = s.currentTime().UnixMilli(), ended
	// An answer in words reaches the bot as a message. Of a no, the chat's
	// next turn hears.
	inWords := yes && ask.Req.Kind == agentproto.PendingRequestUserInput
	if inWords || ended == agentproto.BotCardClosed || yes && ask.Twin {
		m.meta.Asks = slices.Delete(m.meta.Asks, i, i+1)
	} else {
		m.meta.Asks[i] = ask
	}
	s.saveBotsNoteLocked("ask")
	m.mu.Unlock()

	outcome := firstNonEmptyString(ended, agentproto.BotCardDenied)
	if yes {
		outcome = agentproto.BotCardAllowed
	}
	s.hideBotAsk(id, outcome)
	if ask.Req.Card != nil {
		s.noteCardAnswer(ask, d, ended)
	}
	other := ask.BotHost
	if ask.Twin {
		other = ask.WorkHost
	}
	if other != "" && other != from {
		told := ask
		told.Answer = &d
		s.passBotCard(other, told, false)
	}
	s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
	s.noteBotSessionChange()
	switch {
	case ask.Twin:
		if inWords {
			s.noteBotAnswer(ask)
		}
	case inWords:
		s.sayBotAnswer(ask)
	case yes:
		s.goOnWithOK(ask, writing)
	case ended == "" && s.isTurnActive(ask.WorkID):
		said := botSaidNo
		if ask.Req.Card == nil {
			said = skippedCard
		}
		s.tellRunningTurn(ask.WorkID, said+"\nThis is about: "+ask.text())
	case ended != agentproto.BotCardClosed && ask.WorkID != ask.Req.SessionID:
		// The work ended long ago and only this kept it open.
		s.triggerSessionWakeOnDone(ask.WorkID, "completed", "")
	}
	return nil
}

// botWorkWaits reports whether a session has a card open, or is about to go
// on with what the user allowed, so it is not done yet.
func (s *Service) botWorkWaits(sessionID string) bool {
	m := s.bots
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.ContainsFunc(m.meta.Asks, func(a botAsk) bool { return a.WorkID == sessionID && (a.open() || a.allowed()) })
}

// sayBotAnswer hands the bot what the user answered to its questions, as
// their message.
func (s *Service) sayBotAnswer(ask botAsk) {
	text := botAnswerText(ask.Req.Questions, ask.Answer.Answers)
	if text == "" {
		return
	}
	if ask.WorkID != ask.Req.SessionID {
		s.noteBotAnswer(ask)
	}
	s.startFromUser(ask, text, newBotRandomID(agentproto.BotAnswerIDPrefix, 12), nil)
}

// noteBotAnswer keeps a line in the chat about an answer to a piece of work,
// where the message with it shows.
func (s *Service) noteBotAnswer(ask botAsk) {
	text := botAnswerText(ask.Req.Questions, ask.Answer.Answers)
	if chat, _, ok := s.store.FindSession(ask.Req.SessionID); ok && text != "" {
		s.recordBotCard(chat, ask.Req, agentproto.BotCardRecord{Outcome: agentproto.BotCardAnswered, Title: botRequestText(ask.Req), Detail: text})
	}
}

// botAnswerText is an answer as the user would write it: what they picked,
// after the question when there were several.
func botAnswerText(questions []agentproto.PendingQuestion, answers map[string][]string) string {
	var parts []string
	for _, q := range questions {
		answer := strings.TrimSpace(strings.Join(answers[q.ID], ", "))
		if answer == "" {
			continue
		}
		if len(questions) > 1 {
			answer = strings.TrimSpace(firstNonEmptyString(q.Question, q.Header)) + "\n" + answer
		}
		parts = append(parts, answer)
	}
	return strings.Join(parts, "\n\n")
}

// goOnWithOK tells the bot that it may do what it asked for.
func (s *Service) goOnWithOK(ask botAsk, writing string) {
	if s.hasActiveOrStartingTurn(ask.WorkID) {
		// When this turn does not get to it, its end starts another.
		s.tellRunningTurn(ask.WorkID, "The user has just allowed this, once. Do it now, exactly as it was:\n"+ask.text())
		return
	}
	if writing == ask.WorkID {
		return // their message starts the turn
	}
	s.startAllowed(ask.WorkID)
}

// startAllowed starts a turn for what the user allowed in a session and no
// turn knows of yet. One such turn is on its way at a time: its end starts
// the next.
func (s *Service) startAllowed(sessionID string) {
	m := s.bots
	var asks []botAsk
	lang := ""
	m.mu.Lock()
	if slices.ContainsFunc(m.meta.Asks, func(a botAsk) bool { return a.WorkID == sessionID && a.allowed() && a.Told }) {
		m.mu.Unlock()
		return
	}
	for i := range m.meta.Asks {
		a := &m.meta.Asks[i]
		if a.WorkID != sessionID || !a.allowed() {
			continue
		}
		a.Told = true
		asks = append(asks, *a)
		if b := m.bots[a.BotID]; b != nil {
			lang = b.Language
		}
	}
	if len(asks) == 0 {
		m.mu.Unlock()
		return
	}
	s.saveBotsNoteLocked("ask")
	m.mu.Unlock()
	tx := locales.In(lang)
	var parts []string
	for _, a := range asks {
		if a.Req.Card == nil {
			parts = append(parts, tx.BotsFormDoneMessage(firstNonEmptyString(a.Req.ServerName, a.text())))
		} else {
			parts = append(parts, tx.BotsCardAllowedMessage(a.text()))
		}
	}
	s.startFromUser(asks[0], strings.Join(parts, "\n\n"), newBotRandomID(agentproto.BotOKIDPrefix, 12), func() {
		// Nothing started, so the next turn of the session hears of them.
		m.mu.Lock()
		defer m.mu.Unlock()
		for i := range m.meta.Asks {
			if slices.ContainsFunc(asks, func(a botAsk) bool { return a.Req.ID == m.meta.Asks[i].Req.ID }) {
				m.meta.Asks[i].Told = false
			}
		}
		s.saveBotsNoteLocked("ask")
	})
}

// startFromUser starts a turn of what asked for it with what the user decided
// on a card.
func (s *Service) startFromUser(ask botAsk, text, messageID string, failed func()) {
	sessionID := ask.WorkID
	if ask.WorkHost != "" {
		s.goOnElsewhere(ask.WorkHost, agentproto.GoOn{SessionID: sessionID, MessageID: messageID, Text: text, AskedAtMs: s.currentTime().UnixMilli()})
		return
	}
	m := s.bots
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		ctx, cancel := context.WithTimeout(m.ctx, scheduledTaskDispatchTimeout)
		defer cancel()
		if _, err := s.StartTurnWithClientMessageID(ctx, sessionID, text, agentproto.TurnOptions{ClientMessageID: messageID}); err != nil {
			s.diagEvent("agent", "bots.go_on_failed", map[string]any{"session_id": sessionID, "error": err.Error()})
			if failed != nil {
				failed()
			}
		}
	}()
}

// takeBotOK uses up what the user allowed once.
func (s *Service) takeBotOK(sessionID, key string) (agentproto.RequestDecision, bool) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.meta.Asks, func(a botAsk) bool { return a.WorkID == sessionID && a.Key == key && a.allowed() })
	if i < 0 {
		return agentproto.RequestDecision{}, false
	}
	d := *m.meta.Asks[i].Answer
	m.meta.Asks = slices.Delete(m.meta.Asks, i, i+1)
	s.saveBotsNoteLocked("ask")
	return d, true
}

// forgetKnownAnswers drops the answers that the turn which ends now knew of,
// before the next one learns of more. Of a no to its other work the chat is
// the one to know.
func (s *Service) forgetKnownAnswers(sessionID string) {
	if s.bots == nil {
		return
	}
	s.closeBotAsks("", func(a botAsk) bool {
		return !a.open() && a.Told && (a.WorkID == sessionID || a.Req.SessionID == sessionID && !a.allowed())
	})
}

// answerCardsInWords lets a message of the user answer what is open: a plain
// yes or no settles the one action that waits, and whatever they write takes
// the place of an answer to a question.
func (s *Service) answerCardsInWords(sessionID, text string) {
	m := s.bots
	var actions, questions []string
	m.mu.Lock()
	for _, a := range m.meta.Asks {
		switch {
		case !a.open() || a.Req.SessionID != sessionID && a.WorkID != sessionID:
		case a.Req.Card != nil:
			actions = append(actions, a.Req.ID)
		case a.WorkID == sessionID && a.Req.Kind == agentproto.PendingRequestUserInput:
			questions = append(questions, a.Req.ID)
		}
	}
	m.mu.Unlock()
	if len(actions) == 1 && len(questions) == 0 {
		switch {
		case saysYes(text):
			_ = s.answerBotAsk(actions[0], agentproto.RequestDecision{Action: "accept"}, "", sessionID)
		case saysNo(text):
			_ = s.answerBotAsk(actions[0], agentproto.RequestDecision{Action: "decline"}, "", sessionID)
		}
	}
	for _, id := range questions {
		_ = s.answerBotAsk(id, agentproto.RequestDecision{Action: "decline"}, agentproto.BotCardClosed, sessionID)
	}
}

// dropWorkQuestions takes away what a piece of work asks the user once the bot
// tells it how to go on, with what they wrote in the chat or by itself.
func (s *Service) dropWorkQuestions(workID string) {
	s.closeBotAsks(agentproto.BotCardClosed, func(a botAsk) bool {
		return a.open() && a.WorkID == workID && a.Req.Kind == agentproto.PendingRequestUserInput
	})
}

// botAskLines lists for a bot's next turn what waits for the user, and, in its
// chat, what they decided since the last one. Elsewhere the decisions stay
// untold, so the chat still hears of them.
func (s *Service) botAskLines(b agentproto.Bot, chat bool) (waiting, decided []string) {
	m := s.bots
	var asks []botAsk
	m.mu.Lock()
	told := false
	for i := range m.meta.Asks {
		a := &m.meta.Asks[i]
		if a.BotID != b.ID || a.allowed() && a.WorkID != b.ChatSessionID || !chat && !a.open() {
			continue // other work goes on with its yes by itself
		}
		asks = append(asks, *a)
		if !a.open() && !a.Told {
			a.Told, told = true, true
		}
	}
	if told {
		s.saveBotsNoteLocked("ask")
	}
	m.mu.Unlock()
	for _, a := range asks {
		line := "- " + strings.ReplaceAll(a.text(), "\n", "\n  ")
		if a.WorkID != b.ChatSessionID {
			if sess, ok := s.botSession(context.Background(), a.WorkID); ok {
				line += "\n  (for your work \"" + sess.Title + "\")"
				if a.open() && a.Req.Kind == agentproto.PendingRequestUserInput {
					line += "\n  When the user answers it in this chat, or you know the answer, pass it on with session_send to " + a.WorkID + "."
				}
			}
		}
		switch {
		case a.open():
			waiting = append(waiting, line)
		case a.allowed():
			decided = append(decided, line+"\n  Allowed once and not done yet. Do it now, exactly as it was.")
		case a.Ended == agentproto.BotCardExpired:
			decided = append(decided, line+"\n  They did not answer in time, so it is not done.")
		case a.Req.Kind == agentproto.PendingRequestUserInput:
			decided = append(decided, line+"\n  They skipped the question.")
		default:
			decided = append(decided, line+"\n  They said no.")
		}
	}
	return waiting, decided
}
