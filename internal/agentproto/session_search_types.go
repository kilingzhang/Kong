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

// SessionInSearchScope reports whether sess belongs to scope by lifecycle state.
// Callers still filter hidden children, empty sessions, and project/machine filters.
func SessionInSearchScope(sess Session, scope SessionSearchScope) bool {
	archived := sess.ArchivedAt != nil || sess.Status == "archived"
	if archived {
		return NormalizeSessionSearchScope(string(scope)) == SessionSearchScopeAll
	}
	switch NormalizeSessionSearchScope(string(scope)) {
	case SessionSearchScopeActive:
		return sess.SettledAt == nil
	default:
		return true
	}
}

// SessionSearchInput is the payload of agent.session.search.
type SessionSearchInput struct {
	Query      string             `json:"query"`
	Scope      SessionSearchScope `json:"scope,omitempty"`
	SessionIDs []string           `json:"session_ids,omitempty"`
	Semantic   bool               `json:"semantic,omitempty"`
	Limit      int                `json:"limit,omitempty"`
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
