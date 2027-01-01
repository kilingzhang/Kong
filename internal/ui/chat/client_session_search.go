package chat

import (
	"context"
	"maps"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

const (
	// sessionSearchDebounce is the pause in typing after which the words are
	// looked up, and sessionSearchModelDelay how much longer it has to last
	// before a model is asked too.
	sessionSearchDebounce   = 150 * time.Millisecond
	sessionSearchModelDelay = 250 * time.Millisecond
)

type sessionSearchRuntime struct {
	mu sync.Mutex

	timer    *time.Timer
	cancel   context.CancelFunc
	query    string
	filter   sessionSearchFilter
	semantic bool
	seq      uint64
	busy     bool

	// answers has the last answers of each computer. hits and sessions are
	// what they give together, shown for the applied query. appliedAt is when
	// its search ended, zero while answers are missing.
	answers         map[sessionSearchPart]sessionSearchAnswer
	hits            map[string]agentproto.SessionSearchHit
	sessions        map[string]agentproto.Session
	appliedQuery    string
	appliedFilter   sessionSearchFilter
	appliedSemantic bool
	appliedAt       time.Time
	rev             uint64

	notice    string
	available bool
	hasResult bool
	warmAt    time.Time
}

// sessionSearchFilter is which chats a search is for: those of a stage of their
// life, opened by the user, by agents, or by either.
type sessionSearchFilter struct {
	scope    agentproto.SessionSearchScope
	openedBy string
}

func (f sessionSearchFilter) takes(sess *agentproto.Session) bool {
	return agentproto.SessionInSearchScope(*sess, f.scope) && agentproto.WasOpenedBy(sess, f.openedBy)
}

// sessionSearchPart is what one computer is asked: to look up the words, or
// to ask a model as well.
type sessionSearchPart struct {
	serverID string
	semantic bool
}

// sessionSearchAnswer is what came back, and in which search.
type sessionSearchAnswer struct {
	seq    uint64
	result agentproto.SessionSearchResult
}

// sessionSearchRun is one search over all computers.
type sessionSearchRun struct {
	seq       uint64
	query     string
	filter    sessionSearchFilter
	semantic  bool
	serverIDs []string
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

// AgentSessionSearchOpenedBy says whose chats the search is for, one of the
// OpenedBy constants.
func (a *Controller) AgentSessionSearchOpenedBy() string {
	if a == nil {
		return agentproto.OpenedByAll
	}
	return agentproto.NormalizeOpenedBy(a.State.SidebarSearch.OpenedBy)
}

func (a *Controller) sessionSearchFilter() sessionSearchFilter {
	return sessionSearchFilter{scope: a.AgentSessionSearchScope(), openedBy: a.AgentSessionSearchOpenedBy()}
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
	a.sessionSearchBump()
	a.AgentSessionSearchQueryChanged(query, composing)
	return next
}

// AgentCycleSessionSearchOpenedBy turns to the next of those who open chats.
func (a *Controller) AgentCycleSessionSearchOpenedBy(query string) string {
	if a == nil {
		return agentproto.OpenedByAll
	}
	next := agentproto.NextOpenedBy(a.AgentSessionSearchOpenedBy())
	a.State.SidebarSearch.OpenedBy = next
	a.sessionSearchBump()
	a.AgentSessionSearchQueryChanged(query, false)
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
	filter := a.sessionSearchFilter()
	if q == "" {
		a.sessionSearch.mu.Lock()
		a.sessionSearch.stop()
		a.sessionSearch.forget()
		a.sessionSearch.seq++
		a.sessionSearch.query = ""
		a.sessionSearch.hasResult = false
		a.sessionSearch.notice = ""
		a.sessionSearch.mu.Unlock()
		a.State.StatCaches.search.valid = false
		return
	}

	semantic := a.AgentSessionSearchSemanticEnabled() && utf8.RuneCountInString(q) >= 2
	a.sessionSearch.mu.Lock()
	if a.sessionSearch.busy &&
		a.sessionSearch.query == q &&
		a.sessionSearch.filter == filter &&
		a.sessionSearch.semantic == semantic {
		a.sessionSearch.mu.Unlock()
		return
	}
	a.sessionSearch.stop()
	a.sessionSearch.query = q
	a.sessionSearch.filter = filter
	a.sessionSearch.semantic = semantic
	if a.sessionSearch.appliedQuery == q &&
		a.sessionSearch.appliedFilter == filter &&
		a.sessionSearch.appliedSemantic == semantic &&
		time.Since(a.sessionSearch.appliedAt) < 2*time.Second {
		a.sessionSearch.mu.Unlock()
		return
	}
	if a.sessionSearch.appliedFilter != filter || !oneQueryContinuesTheOther(a.sessionSearch.appliedQuery, q) {
		a.sessionSearch.forget()
	}
	a.sessionSearch.busy = true
	run := sessionSearchRun{query: q, filter: filter, semantic: semantic, serverIDs: a.sessionSearchServerIDs()}
	a.sessionSearch.timer = time.AfterFunc(sessionSearchDebounce, func() {
		a.runSessionSearch(run)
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
	go a.runSessionSearch(sessionSearchRun{filter: a.sessionSearchFilter(), serverIDs: a.sessionSearchServerIDs()})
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

// runSessionSearch asks every computer for the words and, when the query
// stays, for what a model finds. Each answer is shown as it comes, so no
// computer waits for a slower one.
func (a *Controller) runSessionSearch(run sessionSearchRun) {
	if a == nil || a.gwMgr == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := &a.sessionSearch
	st.mu.Lock()
	if st.query != run.query {
		st.mu.Unlock()
		return
	}
	st.seq++
	run.seq = st.seq
	st.cancel = cancel
	st.mu.Unlock()

	var asked sync.WaitGroup
	ask := func(semantic bool) {
		for _, serverID := range run.serverIDs {
			if serverID != kit.LocalServerID && a.gwMgr.IsRemoteHostConfirmedOffline(serverID) {
				continue
			}
			asked.Go(func() {
				var out agentproto.SessionSearchResult
				if _, err := a.gwMgr.CallAgentRPC(ctx, serverID, "agent.session.search", map[string]any{
					"query":     run.query,
					"scope":     run.filter.scope,
					"opened_by": run.filter.openedBy,
					"semantic":  semantic,
				}, &out); err != nil {
					return
				}
				a.AgentRunMain(func() {
					a.takeSessionSearch(run, sessionSearchPart{serverID: serverID, semantic: semantic}, out)
				})
			})
		}
	}
	ask(false)
	if run.semantic {
		select {
		case <-ctx.Done():
		case <-time.After(sessionSearchModelDelay):
			ask(true)
		}
	}
	asked.Wait()
	a.AgentRunMain(func() { a.finishSessionSearch(run) })
}

// takeSessionSearch shows one answer. What the same computer said to the
// query before it stays until then.
func (a *Controller) takeSessionSearch(run sessionSearchRun, part sessionSearchPart, result agentproto.SessionSearchResult) {
	st := &a.sessionSearch
	st.mu.Lock()
	if !st.current(run) {
		st.mu.Unlock()
		return
	}
	if st.answers == nil {
		st.answers = map[sessionSearchPart]sessionSearchAnswer{}
	}
	st.answers[part] = sessionSearchAnswer{seq: run.seq, result: result}
	st.appliedQuery, st.appliedFilter, st.appliedAt = run.query, run.filter, time.Time{}
	st.show()
	st.mu.Unlock()
	a.State.StatCaches.search.valid = false
	a.Host.InvalidateAllWindows()
}

// finishSessionSearch ends a search: every computer has answered or failed,
// and what is left from the query before it goes away.
func (a *Controller) finishSessionSearch(run sessionSearchRun) {
	st := &a.sessionSearch
	st.mu.Lock()
	if !st.current(run) {
		st.mu.Unlock()
		return
	}
	maps.DeleteFunc(st.answers, func(_ sessionSearchPart, answer sessionSearchAnswer) bool {
		return answer.seq != run.seq
	})
	st.notice, st.available = "", false
	for _, serverID := range run.serverIDs {
		for _, semantic := range []bool{true, false} {
			result := st.answers[sessionSearchPart{serverID: serverID, semantic: semantic}].result
			st.available = st.available || result.SemanticAvailable
			if st.notice == "" {
				st.notice = result.Notice
			}
		}
	}
	if len(st.answers) == 0 && run.query != "" {
		st.notice = "search_failed"
	}
	st.timer, st.cancel, st.busy = nil, nil, false
	st.appliedQuery, st.appliedFilter, st.appliedSemantic, st.appliedAt = run.query, run.filter, run.semantic, time.Now()
	st.hasResult = true
	st.show()
	st.mu.Unlock()
	a.State.StatCaches.search.valid = false
	a.Host.InvalidateAllWindows()
}

// The functions of the search state below are called with mu held.

// current reports whether run is the search under way.
func (st *sessionSearchRuntime) current(run sessionSearchRun) bool {
	return st.seq == run.seq && st.query == run.query
}

// stop ends the search under way, or the one about to start.
func (st *sessionSearchRuntime) stop() {
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	st.busy = false
}

// forget drops everything found.
func (st *sessionSearchRuntime) forget() {
	st.answers, st.hits, st.sessions = nil, nil, nil
	st.appliedQuery, st.appliedSemantic, st.appliedAt = "", false, time.Time{}
	st.rev++
}

// show puts together what the computers found.
func (st *sessionSearchRuntime) show() {
	st.hits = map[string]agentproto.SessionSearchHit{}
	st.sessions = map[string]agentproto.Session{}
	for _, semantic := range []bool{false, true} {
		for part, answer := range st.answers {
			if part.semantic != semantic {
				continue
			}
			for _, hit := range answer.result.Hits {
				hit.SessionID = kit.QualifyServerEntityID(part.serverID, hit.SessionID)
				if existing, ok := st.hits[hit.SessionID]; !ok || hit.Score > existing.Score {
					st.hits[hit.SessionID] = hit
				}
			}
			for _, sess := range answer.result.Sessions {
				if part.serverID != kit.LocalServerID {
					sess.ID = kit.QualifyServerEntityID(part.serverID, sess.ID)
					sess.ProjectID = kit.QualifyServerEntityID(part.serverID, sess.ProjectID)
				}
				st.sessions[sess.ID] = sess
			}
		}
	}
	st.rev++
}

// shows reports whether what was found is for query. While the answers to
// query are on their way, what was found for the letters before it counts too,
// so the rows do not go away with every key.
func (st *sessionSearchRuntime) shows(query string, filter sessionSearchFilter) bool {
	if query == "" || st.appliedQuery == "" || st.appliedFilter != filter {
		return false
	}
	return st.appliedQuery == query ||
		st.busy && st.query == query && oneQueryContinuesTheOther(st.appliedQuery, query)
}

func oneQueryContinuesTheOther(a, b string) bool {
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

func (a *Controller) AgentSessionSearchHit(query, sessionID string) (agentproto.SessionSearchHit, bool) {
	if a == nil {
		return agentproto.SessionSearchHit{}, false
	}
	// A list asks for every session's hit each frame, so this looks the one
	// hit up rather than copying the hits as searchHitsForQuery does.
	q := compactSearchQuery(query)
	filter := a.sessionSearchFilter()
	a.sessionSearch.mu.Lock()
	defer a.sessionSearch.mu.Unlock()
	if !a.sessionSearch.shows(q, filter) {
		return agentproto.SessionSearchHit{}, false
	}
	hit, ok := a.sessionSearch.hits[sessionID]
	return hit, ok
}

func (a *Controller) AgentSessionSearchSessions(query string) []agentproto.Session {
	if a == nil {
		return nil
	}
	return a.searchSessionsForQuery(query, a.sessionSearchFilter())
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
	// What the index does not have is in the archive, which stays on its computer.
	a.AgentUnarchiveSessionWithDone(sessionID, func() { a.BindActivePaneToSession(sessionID) })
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

func (a *Controller) searchHitsForQuery(query string, filter sessionSearchFilter) map[string]agentproto.SessionSearchHit {
	if a == nil {
		return nil
	}
	q := compactSearchQuery(query)
	a.sessionSearch.mu.Lock()
	defer a.sessionSearch.mu.Unlock()
	if !a.sessionSearch.shows(q, filter) {
		return nil
	}
	out := make(map[string]agentproto.SessionSearchHit, len(a.sessionSearch.hits))
	for id, hit := range a.sessionSearch.hits {
		out[id] = hit
	}
	return out
}

func (a *Controller) searchSessionsForQuery(query string, filter sessionSearchFilter) []agentproto.Session {
	if a == nil {
		return nil
	}
	q := compactSearchQuery(query)
	a.sessionSearch.mu.Lock()
	defer a.sessionSearch.mu.Unlock()
	if !a.sessionSearch.shows(q, filter) {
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
