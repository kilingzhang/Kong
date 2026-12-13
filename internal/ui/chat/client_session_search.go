package chat

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

const (
	sessionSearchDebounce = 400 * time.Millisecond
	sessionSearchTimeout  = 4 * time.Second
)

type sessionSearchRuntime struct {
	mu sync.Mutex

	timer           *time.Timer
	query           string
	scope           agentproto.SessionSearchScope
	semantic        bool
	appliedQuery    string
	appliedScope    agentproto.SessionSearchScope
	appliedSemantic bool
	appliedAt       time.Time
	lastServerIDs   []string
	hits            map[string]agentproto.SessionSearchHit
	sessions        map[string]agentproto.Session
	rev             uint64
	seq             uint64
	busy            bool
	notice          string
	available       bool
	used            bool
	indexed         int
	candidates      int
	hasResult       bool
	warmAt          time.Time
}

func compactSearchQuery(raw string) string {
	if agentproto.SingleSpaced(raw) {
		return raw
	}
	return strings.Join(strings.Fields(raw), " ")
}

func (a *Controller) AgentSessionSearchScope() agentproto.SessionSearchScope {
	if a == nil {
		return agentproto.SessionSearchScopeActive
	}
	return agentproto.NormalizeSessionSearchScope(string(a.State.SidebarSearch.SessionScope))
}

func (a *Controller) AgentSessionSearchSemanticEnabled() bool {
	return a != nil && !a.State.SidebarSearch.SemanticDisabled
}

func (a *Controller) AgentSessionSearchSemanticAvailable() bool {
	if a == nil {
		return false
	}
	a.sessionSearch.mu.Lock()
	defer a.sessionSearch.mu.Unlock()
	if !a.sessionSearch.hasResult {
		return true
	}
	return a.sessionSearch.available
}

func (a *Controller) AgentCycleSessionSearchScope(query string, composing bool) agentproto.SessionSearchScope {
	if a == nil {
		return agentproto.SessionSearchScopeActive
	}
	next := agentproto.NextSessionSearchScope(a.AgentSessionSearchScope())
	a.State.SidebarSearch.SessionScope = next
	a.State.StatCaches.search.valid = false
	a.sessionSearchBump()
	a.AgentSessionSearchQueryChanged(query, composing)
	return next
}

func (a *Controller) AgentToggleSessionSearchSemantic(query string) bool {
	if a == nil {
		return false
	}
	a.State.SidebarSearch.SemanticDisabled = !a.State.SidebarSearch.SemanticDisabled
	a.State.StatCaches.search.valid = false
	a.sessionSearchBump()
	a.AgentSessionSearchQueryChanged(query, false)
	return !a.State.SidebarSearch.SemanticDisabled
}

func (a *Controller) AgentSessionSearchQueryChanged(query string, composing bool) {
	if a == nil || composing {
		return
	}
	q := compactSearchQuery(query)
	scope := a.AgentSessionSearchScope()
	if q == "" {
		a.sessionSearch.mu.Lock()
		if a.sessionSearch.timer != nil {
			a.sessionSearch.timer.Stop()
			a.sessionSearch.timer = nil
		}
		clear(a.sessionSearch.hits)
		clear(a.sessionSearch.sessions)
		a.sessionSearch.rev++
		a.sessionSearch.seq++
		a.sessionSearch.query = ""
		a.sessionSearch.semantic = false
		a.sessionSearch.appliedQuery = ""
		a.sessionSearch.appliedSemantic = false
		a.sessionSearch.hasResult = false
		a.sessionSearch.busy = false
		a.sessionSearch.notice = ""
		a.sessionSearch.used = false
		a.sessionSearch.indexed = 0
		a.sessionSearch.candidates = 0
		a.sessionSearch.mu.Unlock()
		a.State.StatCaches.search.valid = false
		return
	}

	semantic := a.AgentSessionSearchSemanticEnabled() && utf8.RuneCountInString(q) >= 2
	a.sessionSearch.mu.Lock()
	if a.sessionSearch.appliedQuery == q &&
		a.sessionSearch.appliedScope == scope &&
		a.sessionSearch.appliedSemantic == semantic &&
		time.Since(a.sessionSearch.appliedAt) < 2*time.Second {
		a.sessionSearch.mu.Unlock()
		return
	}
	a.sessionSearch.query = q
	a.sessionSearch.scope = scope
	a.sessionSearch.semantic = semantic
	a.sessionSearch.busy = true
	if a.sessionSearch.timer != nil {
		a.sessionSearch.timer.Stop()
	}
	serverIDs := a.sessionSearchServerIDs()
	a.sessionSearch.lastServerIDs = append([]string(nil), serverIDs...)
	a.sessionSearch.timer = time.AfterFunc(sessionSearchDebounce, func() {
		a.startSessionSearch(q, scope, semantic, serverIDs)
	})
	a.sessionSearch.mu.Unlock()
	a.Host.InvalidateAllWindows()
}

func (a *Controller) AgentSessionSearchWarmUp() {
	if a == nil {
		return
	}
	a.sessionSearch.mu.Lock()
	if !a.sessionSearch.warmAt.IsZero() && time.Since(a.sessionSearch.warmAt) < 2*time.Minute {
		a.sessionSearch.mu.Unlock()
		return
	}
	a.sessionSearch.warmAt = time.Now()
	a.sessionSearch.mu.Unlock()
	serverIDs := a.sessionSearchServerIDs()
	go a.startSessionSearch("", a.AgentSessionSearchScope(), false, serverIDs)
}

func (a *Controller) sessionSearchBump() {
	a.sessionSearch.mu.Lock()
	a.sessionSearch.rev++
	a.sessionSearch.mu.Unlock()
	a.State.StatCaches.search.valid = false
}

func (a *Controller) sessionSearchServerIDs() []string {
	seen := map[string]bool{}
	out := make([]string, 0, 4)
	add := func(sid string) {
		if sid == "" || seen[sid] {
			return
		}
		seen[sid] = true
		out = append(out, sid)
	}
	add(kit.LocalServerID)
	if a.gwMgr != nil {
		for _, host := range a.gwMgr.RemoteHostsSnapshot() {
			if host.Disabled || !a.gwMgr.HasControlBackendFor(host.ID) {
				continue
			}
			add(host.ID)
		}
	}
	for _, sess := range a.State.Index.Sessions {
		add(kit.AgentSessionServerID(sess))
	}
	for _, sess := range a.State.Index.ArchivedSessions {
		add(kit.AgentSessionServerID(sess))
	}
	return out
}

func (a *Controller) startSessionSearch(query string, scope agentproto.SessionSearchScope, semantic bool, serverIDs []string) {
	if a == nil || a.gwMgr == nil {
		return
	}
	a.sessionSearch.mu.Lock()
	a.sessionSearch.seq++
	seq := a.sessionSearch.seq
	if query != "" {
		a.sessionSearch.busy = true
	}
	a.sessionSearch.mu.Unlock()
	if query != "" {
		a.Host.InvalidateAllWindows()
	}

	ctx, cancel := context.WithTimeout(context.Background(), sessionSearchTimeout)
	defer cancel()
	type serverResult struct {
		sid    string
		result agentproto.SessionSearchResult
		err    error
	}
	results := make(chan serverResult, len(serverIDs))
	for _, sid := range serverIDs {
		if sid != kit.LocalServerID && a.gwMgr != nil && a.gwMgr.IsRemoteHostConfirmedOffline(sid) {
			results <- serverResult{sid: sid, err: errRemoteHostOffline}
			continue
		}
		go func(sid string) {
			var out agentproto.SessionSearchResult
			_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.session.search", map[string]any{
				"query":    query,
				"scope":    scope,
				"semantic": semantic,
			}, &out)
			results <- serverResult{sid: sid, result: out, err: err}
		}(sid)
	}

	merged := make(map[string]agentproto.SessionSearchHit)
	sessions := make(map[string]agentproto.Session)
	available, used := false, false
	notice := ""
	indexed, candidates := 0, 0
	okCount := 0
	for i := 0; i < len(serverIDs); i++ {
		res := <-results
		if res.err != nil {
			continue
		}
		okCount++
		if res.result.SemanticAvailable {
			available = true
		}
		if res.result.SemanticUsed {
			used = true
		}
		if notice == "" {
			notice = res.result.Notice
		}
		indexed += res.result.Indexed
		candidates += res.result.Candidates
		for _, hit := range res.result.Hits {
			hit.SessionID = kit.QualifyServerEntityID(res.sid, hit.SessionID)
			existing, ok := merged[hit.SessionID]
			if !ok || hit.Score > existing.Score {
				merged[hit.SessionID] = hit
			}
		}
		for _, sess := range res.result.Sessions {
			if res.sid != kit.LocalServerID {
				sess.ID = kit.QualifyServerEntityID(res.sid, sess.ID)
				sess.ProjectID = kit.QualifyServerEntityID(res.sid, sess.ProjectID)
			}
			sessions[sess.ID] = sess
		}
	}
	if okCount == 0 && query != "" {
		notice = "search_failed"
	}

	a.AgentRunMain(func() {
		a.sessionSearch.mu.Lock()
		if a.sessionSearch.seq != seq || a.sessionSearch.query != query || a.sessionSearch.scope != scope {
			a.sessionSearch.mu.Unlock()
			return
		}
		a.sessionSearch.timer = nil
		a.sessionSearch.busy = false
		a.sessionSearch.appliedQuery = query
		a.sessionSearch.appliedScope = scope
		a.sessionSearch.appliedSemantic = semantic
		a.sessionSearch.appliedAt = time.Now()
		a.sessionSearch.hits = merged
		a.sessionSearch.sessions = sessions
		a.sessionSearch.notice = notice
		a.sessionSearch.available = available
		a.sessionSearch.used = used
		a.sessionSearch.indexed = indexed
		a.sessionSearch.candidates = candidates
		a.sessionSearch.hasResult = true
		a.sessionSearch.rev++
		a.sessionSearch.mu.Unlock()
		a.State.StatCaches.search.valid = false
		a.Host.InvalidateAllWindows()
	})
}

func (a *Controller) AgentSessionSearchHit(query, sessionID string) (agentproto.SessionSearchHit, bool) {
	if a == nil {
		return agentproto.SessionSearchHit{}, false
	}
	// A list asks for every session's hit each frame, so this looks the one
	// hit up rather than copying the hits as searchHitsForQuery does.
	q := compactSearchQuery(query)
	scope := a.AgentSessionSearchScope()
	a.sessionSearch.mu.Lock()
	defer a.sessionSearch.mu.Unlock()
	if q == "" || a.sessionSearch.appliedQuery != q || a.sessionSearch.appliedScope != scope {
		return agentproto.SessionSearchHit{}, false
	}
	hit, ok := a.sessionSearch.hits[sessionID]
	return hit, ok
}

func (a *Controller) AgentSessionSearchSessions(query string) []agentproto.Session {
	if a == nil {
		return nil
	}
	return a.searchSessionsForQuery(query)
}

// AgentOpenSessionFromSearch opens a session result, restoring an archived
// session first so the active pane has a live session to show.
func (a *Controller) AgentOpenSessionFromSearch(sessionID string) {
	if a == nil || sessionID == "" {
		return
	}
	if sess, ok := a.AgentFindSession(sessionID); ok {
		if sess.ArchivedAt == nil && sess.Status != "archived" {
			a.BindActivePaneToSession(sessionID)
			return
		}
		a.AgentUnarchiveSessionWithDone(sessionID, func() {
			a.BindActivePaneToSession(sessionID)
		})
		return
	}
	if _, ok := a.AgentFindSessionAny(sessionID); ok {
		a.AgentUnarchiveSessionWithDone(sessionID, func() {
			a.BindActivePaneToSession(sessionID)
		})
		return
	}
	a.BindActivePaneToSession(sessionID)
}

func (a *Controller) AgentSessionSearchRev() uint64 {
	if a == nil {
		return 0
	}
	a.sessionSearch.mu.Lock()
	defer a.sessionSearch.mu.Unlock()
	return a.sessionSearch.rev
}

func (a *Controller) AgentSessionSearchBusy() bool {
	if a == nil {
		return false
	}
	a.sessionSearch.mu.Lock()
	defer a.sessionSearch.mu.Unlock()
	return a.sessionSearch.busy
}

func (a *Controller) AgentSessionSearchNotice() string {
	if a == nil {
		return ""
	}
	a.sessionSearch.mu.Lock()
	defer a.sessionSearch.mu.Unlock()
	return a.sessionSearch.notice
}

func (a *Controller) searchHitsForQuery(query string, scope agentproto.SessionSearchScope) map[string]agentproto.SessionSearchHit {
	if a == nil {
		return nil
	}
	q := compactSearchQuery(query)
	a.sessionSearch.mu.Lock()
	defer a.sessionSearch.mu.Unlock()
	if q == "" || a.sessionSearch.appliedQuery != q || a.sessionSearch.appliedScope != scope {
		return nil
	}
	out := make(map[string]agentproto.SessionSearchHit, len(a.sessionSearch.hits))
	for id, hit := range a.sessionSearch.hits {
		out[id] = hit
	}
	return out
}

func (a *Controller) searchSessionsForQuery(query string) []agentproto.Session {
	if a == nil {
		return nil
	}
	q := compactSearchQuery(query)
	a.sessionSearch.mu.Lock()
	defer a.sessionSearch.mu.Unlock()
	if q == "" || a.sessionSearch.appliedQuery != q {
		return nil
	}
	out := make([]agentproto.Session, 0, len(a.sessionSearch.sessions))
	for _, sess := range a.sessionSearch.sessions {
		out = append(out, sess)
	}
	return out
}

func (a *Controller) findSessionSearchResult(sessionID string) (agentproto.Session, bool) {
	if a == nil {
		return agentproto.Session{}, false
	}
	a.sessionSearch.mu.Lock()
	defer a.sessionSearch.mu.Unlock()
	sess, ok := a.sessionSearch.sessions[sessionID]
	return sess, ok
}

var errRemoteHostOffline = &sessionSearchOfflineError{}

type sessionSearchOfflineError struct{}

func (*sessionSearchOfflineError) Error() string { return "remote host is offline" }
