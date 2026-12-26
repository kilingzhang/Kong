//go:build !ios && !android

package agentsvc

import (
	"slices"

	"kong/internal/agentproto"
)

// A turn that a routine, a check-in, or Kong started in a bot's chat can be
// cut off when Kong stops. The bot then gets what started the turn once more
// and goes on, so nobody has to write "Continue" in the user's name.

// botOwnTurn is such a turn, kept while it runs.
type botOwnTurn struct {
	Prompt string `json:"prompt"`
	TurnID string `json:"turn_id,omitempty"`
	// Again says it went on after a restart already, which happens once.
	Again bool `json:"again,omitempty"`
}

const botGoOnNote = "Kong restarted while you were on this. What you had done is above: go on from there, and do nothing twice."

// noteBotTurnBegins keeps what started a bot's own turn, and forgets it once
// the chat goes on with something else.
func (s *Service) noteBotTurnBegins(chatID, prompt, origin string) {
	if s.bots == nil {
		return
	}
	own := false
	if _, isEvent := agentproto.ParseSystemEventPrompts(prompt); isEvent && origin != TurnOriginUser {
		sess, _, ok := s.store.FindSession(chatID)
		own = ok && sess.IsBotChat()
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.meta.OwnTurns[chatID]
	switch {
	case own:
		if m.meta.OwnTurns == nil {
			m.meta.OwnTurns = make(map[string]*botOwnTurn)
		}
		m.meta.OwnTurns[chatID] = &botOwnTurn{Prompt: prompt, Again: old != nil && old.Again && old.Prompt == prompt}
	case old != nil:
		delete(m.meta.OwnTurns, chatID)
	default:
		return
	}
	s.saveBotsNoteLocked("own_turn")
}

func (s *Service) noteBotTurnID(chatID, turnID string) {
	if s.bots == nil {
		return
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if turn := m.meta.OwnTurns[chatID]; turn != nil && turn.TurnID != turnID {
		turn.TurnID = turnID
		s.saveBotsNoteLocked("own_turn")
	}
}

// noteBotTurnEnded remembers the turn a bot's chat ended with. Talk that starts
// no turn joins it.
func (s *Service) noteBotTurnEnded(chatID, turnID string) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if turnID != "" && m.meta.LastTurns[chatID] != turnID {
		if m.meta.LastTurns == nil {
			m.meta.LastTurns = map[string]string{}
		}
		m.meta.LastTurns[chatID] = turnID
		s.saveBotsNoteLocked("last_turn")
	}
	if m.meta.OwnTurns[chatID] != nil {
		delete(m.meta.OwnTurns, chatID)
		s.saveBotsNoteLocked("own_turn")
	}
}

// findCutBotTurns sets aside the bots' own turns that Kong cut off when it
// stopped. The engine's first look lets them go on. It runs before any app
// connects, as an app would continue an interrupted chat itself.
func (s *Service) findCutBotTurns() {
	m := s.bots
	m.mu.Lock()
	turns := m.meta.OwnTurns
	m.meta.OwnTurns = nil
	m.mu.Unlock()
	if len(turns) == 0 {
		return
	}
	cut := make(map[string]*botOwnTurn)
	for chatID, turn := range turns {
		sess, _, ok := s.store.FindSession(chatID)
		if turn == nil || !ok || !sess.InterruptedByRestart && sess.LastError != errTurnStartLostToRestart {
			continue
		}
		s.consumeRestartInterruption(chatID)
		if !turn.Again {
			turn.Again = true
			cut[chatID] = turn
		}
	}
	m.mu.Lock()
	m.meta.OwnTurns = cut
	m.engine.cut = cut
	s.saveBotsNoteLocked("own_turn")
	m.mu.Unlock()
}

// goesOnLocked reports whether a routine run belongs to a turn that goes on
// after the restart. Callers hold m.mu.
func (m *botManager) goesOnLocked(runID string) bool {
	for _, turn := range m.engine.cut {
		if slices.Contains(turnRefsForPrompt(turn.Prompt), runID) {
			return true
		}
	}
	return false
}

// goOnWithCutTurns gives the bots back the turns a restart cut off.
func (s *Service) goOnWithCutTurns() {
	m := s.bots
	m.mu.Lock()
	cut := make(map[string]botOwnTurn, len(m.engine.cut))
	for chatID, turn := range m.engine.cut {
		cut[chatID] = *turn
	}
	m.engine.cut = nil
	m.wg.Add(len(cut))
	m.mu.Unlock()
	for chatID, turn := range cut {
		go func() {
			defer m.wg.Done()
			s.hideCutBotTurn(chatID, turn.TurnID)
			if err := s.deliverToBotChat(chatID, turn.Prompt, botGoOnNote); err != nil {
				s.noteBotTurnEnded(chatID, "")
				s.finishBotRuns(turnRefsForPrompt(turn.Prompt), agentproto.BotRunFailed, firstLine(err.Error()), "")
			}
		}()
	}
}

// hideCutBotTurn takes the half-done turn out of the chat: the one that goes
// on in its place shows the result.
func (s *Service) hideCutBotTurn(chatID, turnID string) {
	sess, _, ok := s.store.FindSession(chatID)
	if !ok || turnID == "" {
		return
	}
	s.EmitSchedulerEvent(chatID, agentproto.SchedulerEventMeta{
		Module:       agentproto.SchedulerModuleBot,
		EventKind:    agentproto.BotEventReport,
		TargetTurnID: turnID,
		CreatedAtMs:  s.currentTime().UnixMilli(),
		Bot:          &agentproto.BotEventDetail{BotID: sess.BotID, Status: agentproto.BotReportQuiet},
	})
}
