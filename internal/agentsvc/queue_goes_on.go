//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"strings"
)

// queueGoesOn reports whether what waits in a session begins its next turn
// after one that ended with status. What the user queued in a chat of theirs
// stays after a failed or stopped turn, for them to send or drop.
//
// A bot's chat goes on however a turn ended. What waits there is mostly
// Kong's own (an answer of a helper, news), which nobody can send by hand, and
// whatever comes later waits behind it.
func (s *Service) queueGoesOn(sess agentproto.Session, status string) bool {
	if !s.hasQueuedTurns(sess.ID) {
		return false
	}
	status = strings.ToLower(strings.TrimSpace(status))
	return status == "completed" || sess.IsBotChat() || status == "interrupted" && s.hasQueuedPriorityTurn(sess.ID)
}

// goOnAtRest begins what waits in a bot's chat that has no turn under way. It
// catches what a failed start left behind: anything that comes for the bot
// tries again.
func (s *Service) goOnAtRest(sessionID string) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || !sess.IsBotChat() || s.isSessionBusyForQueue(sessionID, sess) {
		return
	}
	go s.drainNextQueuedTurn(sessionID)
}
