package agentproto

import "strings"

// SessionSearchScope selects which session lifecycle states a search may return.
type SessionSearchScope string

const (
	// SessionSearchScopeActive searches sessions that are neither settled nor archived.
	SessionSearchScopeActive SessionSearchScope = "active"
	// SessionSearchScopeUnarchived searches every session that is not archived, including settled ones.
	SessionSearchScopeUnarchived SessionSearchScope = "unarchived"
	// SessionSearchScopeAll includes archived sessions.
	SessionSearchScopeAll SessionSearchScope = "all"
)

// NormalizeSessionSearchScope maps unknown values to the smallest search scope.
func NormalizeSessionSearchScope(raw string) SessionSearchScope {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(SessionSearchScopeUnarchived):
		return SessionSearchScopeUnarchived
	case string(SessionSearchScopeAll):
		return SessionSearchScopeAll
	default:
		return SessionSearchScopeActive
	}
}

// NextSessionSearchScope cycles active -> unarchived -> all -> active.
func NextSessionSearchScope(scope SessionSearchScope) SessionSearchScope {
	switch NormalizeSessionSearchScope(string(scope)) {
	case SessionSearchScopeActive:
		return SessionSearchScopeUnarchived
	case SessionSearchScopeUnarchived:
		return SessionSearchScopeAll
	default:
		return SessionSearchScopeActive
	}
}

// Who opened the chats that a list or a search returns.
const (
	OpenedByAll    = "all"
	OpenedByUser   = "user"   // those with a row of their own in the user's list
	OpenedByAgents = "agents" // those that work for another chat, a run, a schedule or a Bot
)

// NormalizeOpenedBy maps unknown values to all.
func NormalizeOpenedBy(raw string) string {
	switch by := strings.ToLower(strings.TrimSpace(raw)); by {
	case OpenedByUser, OpenedByAgents:
		return by
	}
	return OpenedByAll
}

// NextOpenedBy cycles all -> user -> agents -> all.
func NextOpenedBy(by string) string {
	switch NormalizeOpenedBy(by) {
	case OpenedByAll:
		return OpenedByUser
	case OpenedByUser:
		return OpenedByAgents
	}
	return OpenedByAll
}

// WasOpenedBy reports whether a chat is one of those that by names.
func WasOpenedBy(s *Session, by string) bool {
	by = NormalizeOpenedBy(by)
	return by == OpenedByAll || (by == OpenedByUser) == InUserList(s)
}

// CompareInList puts the chats the user has in their list before the others.
func CompareInList(a, b *Session) int {
	switch mine := InUserList(a); {
	case mine == InUserList(b):
		return 0
	case mine:
		return -1
	}
	return 1
}

// SessionInSearchScope reports whether sess belongs to scope by lifecycle state.
// A helper settles by itself, which does not say that the user is done with it,
// so it counts as active until it is in the archive. Callers still filter hidden children, empty sessions, and project/machine filters.
func SessionInSearchScope(sess Session, scope SessionSearchScope) bool {
	archived := sess.ArchivedAt != nil || sess.Status == "archived"
	if archived {
		return NormalizeSessionSearchScope(string(scope)) == SessionSearchScopeAll
	}
	switch NormalizeSessionSearchScope(string(scope)) {
	case SessionSearchScopeActive:
		return sess.SettledAt == nil || sess.IsHelper()
	default:
		return true
	}
}

// SessionSearchInput is the payload of agent.session.search.
type SessionSearchInput struct {
	Query      string             `json:"query"`
	Scope      SessionSearchScope `json:"scope,omitempty"`
	SessionIDs []string           `json:"session_ids,omitempty"`
	// OpenedBy is one of the OpenedBy constants, all of them when empty.
	OpenedBy string `json:"opened_by,omitempty"`
	Semantic bool   `json:"semantic,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

// SessionSearchHit is one matching session plus the evidence that matched.
type SessionSearchHit struct {
	SessionID string  `json:"session_id"`
	Source    string  `json:"source"` // "outline" | "semantic"
	Score     float64 `json:"score,omitempty"`
	Subtitle  string  `json:"subtitle,omitempty"`
	TurnID    string  `json:"turn_id,omitempty"`
}

// SessionSearchResult is returned by agent.session.search.
type SessionSearchResult struct {
	Hits []SessionSearchHit `json:"hits"`
	// Sessions carries archived hits that the client index may not have loaded.
	// Active and settled sessions are already present in the client index.
	Sessions          []Session `json:"sessions,omitempty"`
	SemanticAvailable bool      `json:"semantic_available"`
	SemanticUsed      bool      `json:"semantic_used"`
	Indexed           int       `json:"indexed"`
	Candidates        int       `json:"candidates"`
	Notice            string    `json:"notice,omitempty"` // "semantic_cooldown" | "semantic_failed" | "semantic_unavailable"
}
