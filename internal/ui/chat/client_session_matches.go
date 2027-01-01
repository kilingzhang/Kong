package chat

import (
	"cmp"
	"iter"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

func hashStringSetXOR(m map[string]bool) uint64 {
	var out uint64 = uint64(len(m)) * 1099511628211
	for k, ok := range m {
		if !ok {
			continue
		}
		var h uint64 = 14695981039346656037
		for i := 0; i < len(k); i++ {
			h ^= uint64(k[i])
			h *= 1099511628211
		}
		out ^= h
	}
	return out
}

// AgentSearchedSessions are the chats a search looks at, or those of them in the
// archive: also the helpers, which have no row in the lists. A side chat, the
// one chat of a Bot, and Creation Mode where it is off are found elsewhere.
func (a *Controller) AgentSearchedSessions(archived bool) iter.Seq[*agentproto.Session] {
	sessions := a.State.Index.Sessions
	if archived {
		sessions = a.State.Index.ArchivedSessions
	}
	return func(yield func(*agentproto.Session) bool) {
		for i := range sessions {
			if s := &sessions[i]; !s.IsHiddenChild() && !s.IsBotChat() && !a.hiddenCreation(*s) && !yield(s) {
				return
			}
		}
	}
}

// AgentMatchingSessions are the chats that a search finds: the pinned ones, the
// others the user has in their list, then those that work for something else.
func (a *Controller) AgentMatchingSessions(query string) []agentproto.Session {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	filter := a.sessionSearchFilter()
	searchRev := a.AgentSessionSearchRev()
	offlineHash := a.gwMgr.ConfirmedOfflineRemoteHostsHash()
	gwRev := a.gwMgr.StateRev()
	filtXOR := hashStringSetXOR(a.State.SidebarSearch.ProjectFilterIDs) ^ (hashStringSetXOR(a.State.SidebarSearch.MachineFilterIDs) * 0x9e3779b97f4a7c15)
	var sessSeqXOR uint64 = uint64(len(a.State.Sessions)) * 1099511628211
	for id, sv := range a.State.Sessions {
		if sv == nil {
			continue
		}
		var sh uint64 = 14695981039346656037
		for i := 0; i < len(id); i++ {
			sh ^= uint64(id[i])
			sh *= 1099511628211
		}
		sessSeqXOR ^= sh ^ (sv.ContentSeq * 1099511628211)
	}
	sc := &a.State.StatCaches.search
	if sc.valid &&
		sc.query == q &&
		sc.indexRev == a.State.Index.Revision &&
		sc.mutSeq == a.State.StatCaches.indexMutSeq &&
		sc.gwStateRev == gwRev &&
		sc.offlineHash == offlineHash &&
		sc.filter == filter &&
		sc.searchRev == searchRev &&
		sc.sessLen == len(a.State.Index.Sessions) &&
		sc.projLen == len(a.State.Index.Projects) &&
		sc.filtXOR == filtXOR &&
		sc.sessSeqXOR == sessSeqXOR {
		return sc.matches
	}

	searchHits := a.searchHitsForQuery(query, filter)
	type scoredMatch struct {
		sess  agentproto.Session
		score float64
	}
	var pinnedMatches []agentproto.Session
	var restMatches []scoredMatch
	seen := make(map[string]bool)
	addSession := func(sess agentproto.Session, score float64) {
		if seen[sess.ID] {
			return
		}
		seen[sess.ID] = true
		if sess.PinnedAt != nil {
			pinnedMatches = append(pinnedMatches, sess)
			return
		}
		restMatches = append(restMatches, scoredMatch{sess: sess, score: score})
	}
	look := func(s *agentproto.Session) {
		sess := *s
		if !filter.takes(s) {
			return
		}
		idMatch := strings.Contains(strings.ToLower(sess.ID), q) || strings.Contains(strings.ToLower(sess.ActiveNativeThreadID()), q)
		if IsUntouchedEmptySession(sess) && !idMatch || !a.AgentIsSessionInScope(sess) {
			return
		}
		hit, hasHit := searchHits[sess.ID]
		proj, hasProject := a.AgentFindProject(sess.ProjectID)
		if !hasHit && (!hasProject || !a.AgentSessionMatchesQuery(sess, proj, q)) {
			return
		}
		score := 0.55
		if hasHit {
			score = max(score, hit.Score)
		}
		addSession(sess, score)
	}
	for sess := range a.AgentSearchedSessions(false) {
		look(sess)
	}
	if filter.scope == agentproto.SessionSearchScopeAll {
		for sess := range a.AgentSearchedSessions(true) {
			look(sess)
		}
	}
	for _, sess := range a.searchSessionsForQuery(query, filter) {
		if seen[sess.ID] || !filter.takes(&sess) || !a.AgentIsSessionInScope(sess) {
			continue
		}
		hit, hasHit := searchHits[sess.ID]
		if !hasHit {
			continue
		}
		addSession(sess, max(0.55, hit.Score))
	}
	pinnedMatches = agentproto.SortPinnedSessions(pinnedMatches)
	slices.SortStableFunc(restMatches, func(x, y scoredMatch) int {
		return cmp.Or(agentproto.CompareInList(&x.sess, &y.sess), cmp.Compare(y.score, x.score), cmp.Compare(y.sess.UpdatedAt, x.sess.UpdatedAt))
	})
	out := append([]agentproto.Session(nil), pinnedMatches...)
	for _, match := range restMatches {
		out = append(out, match.sess)
	}
	*sc = matchingSessionsCache{
		valid:       true,
		query:       q,
		indexRev:    a.State.Index.Revision,
		mutSeq:      a.State.StatCaches.indexMutSeq,
		gwStateRev:  gwRev,
		offlineHash: offlineHash,
		filter:      filter,
		searchRev:   searchRev,
		sessLen:     len(a.State.Index.Sessions),
		projLen:     len(a.State.Index.Projects),
		filtXOR:     filtXOR,
		sessSeqXOR:  sessSeqXOR,
		matches:     out,
	}
	return out
}
