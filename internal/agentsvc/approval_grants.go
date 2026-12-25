//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"strings"
)

// grantsSession tells whether the user allowed a request for the whole session.
func grantsSession(dec agentproto.RequestDecision) bool {
	switch strings.ToLower(strings.TrimSpace(dec.Action)) {
	case "acceptforsession":
		return true
	case "accept":
		return strings.EqualFold(strings.TrimSpace(dec.GrantScope), "session")
	}
	return false
}

func (s *Service) approvalGranted(sessionID, key string) bool {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	return s.sched.approvalGrantsBySess[sessionID][key]
}

func (s *Service) rememberApprovalGrant(sessionID, key string) {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if s.sched.approvalGrantsBySess == nil {
		s.sched.approvalGrantsBySess = make(map[string]map[string]bool)
	}
	if s.sched.approvalGrantsBySess[sessionID] == nil {
		s.sched.approvalGrantsBySess[sessionID] = make(map[string]bool)
	}
	s.sched.approvalGrantsBySess[sessionID][key] = true
}
