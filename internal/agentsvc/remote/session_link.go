//go:build !ios && !android

package remote

import (
	"context"
	"time"

	"kong/internal/agentproto"
)

// errTurnLost ends a turn whose agent is gone. The text reaches the user.
const errTurnLost = "The computer that ran the agent restarted or was away too long, so this turn ended. Send a message to go on."

// handleLinkBack settles what happened while the remote computer was away.
func (s *Session) handleLinkBack(turnID string, caughtUp bool) {
	s.mu.Lock()
	stop := s.stopOnReturn && turnID != ""
	s.stopOnReturn = false
	s.mu.Unlock()
	if stop {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = s.InterruptTurn(ctx, turnID)
		return
	}
	if turnID == "" && !caughtUp {
		s.endTurnHere("failed", errTurnLost)
	}
}

// endTurnHere ends the running turn without word from the remote session.
func (s *Session) endTurnHere(status, errText string) {
	s.mu.Lock()
	turnID := s.activeTurnID
	if turnID == "" || !s.alive {
		s.mu.Unlock()
		return
	}
	s.activeTurnID, s.endedTurnID, s.endedLocally = "", turnID, true
	s.mu.Unlock()
	if s.onEvent != nil {
		s.onEvent(agentproto.SessionEvent{
			Type:      "turn_completed",
			SessionID: s.sessionID,
			ThreadID:  s.remoteSessionID,
			TurnID:    turnID,
			Status:    status,
			Error:     errText,
		})
	}
}

// admitEvent tracks the running turn. It refuses what a turn still sends
// after it ended here.
func (s *Session) admitEvent(ev agentproto.SessionEvent) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ev.TurnID == "" {
		return true
	}
	if s.endedLocally && ev.TurnID == s.endedTurnID {
		return false
	}
	switch ev.Type {
	case "turn_started":
		s.activeTurnID = ev.TurnID
	case "turn_completed":
		if s.activeTurnID == ev.TurnID {
			s.activeTurnID = ""
		}
		s.endedTurnID, s.endedLocally = ev.TurnID, false
	}
	return true
}
