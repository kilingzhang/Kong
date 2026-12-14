//go:build !ios && !android

package agentsvc

import "kong/internal/agentproto"

// updateTurnSession commits a change confined to one active session row (turn
// lifecycle, triage) and publishes only that row. A revision gap or an
// observer that needs snapshots retains the full path.
func (s *Service) updateTurnSession(sessionID string, mutate func(*agentproto.Session)) (agentproto.Session, error) {
	prior, _, _ := s.store.FindSession(sessionID)
	sess, revision, err := s.store.updateSession(sessionID, mutate)
	if err != nil {
		return sess, err
	}
	s.syncSelectionMutation(sessionID, prior, sess)
	count := s.pendingCountsForSession(sessionID)
	sess.PendingCount = count.total
	if notify := s.callbacks.onSessionIndexChanged; notify != nil {
		enriched := sess
		enriched.PendingApprovalCount = count.approvals
		s.applySessionBackgroundState(&enriched, s.backgroundTaskStateForSession(sessionID))
		if notify(enriched, revision) {
			s.rescheduleAutoArchive()
			if enriched.BotID != "" {
				s.notifyBotsChangedSoon()
			}
			return sess, nil
		}
	}
	s.notifyIndexChanged(s.store.Snapshot())
	return sess, nil
}
