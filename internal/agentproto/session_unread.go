package agentproto

import "time"

// ClearUnread clears unread state, acknowledges LastUnreadKey, and records the read time.
func (s *Session) ClearUnread() bool {
	return s.ClearUnreadAt(time.Now().UnixMilli())
}

// ClearUnreadAt clears unread state and records nowMs as the read time.
func (s *Session) ClearUnreadAt(nowMs int64) bool {
	nextAcked := s.AckedUnreadKey
	if s.LastUnreadKey != "" {
		nextAcked = s.LastUnreadKey
	}
	if !s.HasUnread && nextAcked == s.AckedUnreadKey {
		return false
	}
	s.HasUnread = false
	s.AckedUnreadKey = nextAcked
	if nowMs > 0 {
		s.LastReadAt = &nowMs
	}
	return true
}
