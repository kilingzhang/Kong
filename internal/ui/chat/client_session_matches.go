package chat

import (
	"sort"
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

func (a *Controller) AgentMatchingSessions(query string) []agentproto.Session {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	scope := a.AgentSessionSearchScope()
	searchHits := a.searchHitsForQuery(query, scope)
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
		sc.scope == scope &&
		sc.searchRev == searchRev &&
		sc.sessLen == len(a.State.Index.Sessions) &&
		sc.projLen == len(a.State.Index.Projects) &&
		sc.filtXOR == filtXOR &&
		sc.sessSeqXOR == sessSeqXOR {
		return sc.matches
	}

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
	indexSessions := a.State.Index.Sessions
	if scope == agentproto.SessionSearchScopeAll {
		indexSessions = append(append([]agentproto.Session(nil), indexSessions...), a.State.Index.ArchivedSessions...)
	}
	for _, sess := range indexSessions {
		if sess.IsHiddenChild() || a.creationHiddenSession(sess) {
			continue
		}
		if !agentproto.SessionInSearchScope(sess, scope) {
			continue
		}
		idMatch := strings.Contains(strings.ToLower(sess.ID), q) || strings.Contains(strings.ToLower(sess.ActiveNativeThreadID()), q)
		if IsUntouchedEmptySession(sess) && !idMatch {
			continue
		}
		if !a.AgentIsSessionInScope(sess) {
			continue
		}
		hit, hasHit := searchHits[sess.ID]
		proj, hasProject := a.AgentFindProject(sess.ProjectID)
		if !hasHit && (!hasProject || !a.AgentSessionMatchesQuery(sess, proj, q)) {
			continue
		}
		score := 0.55
		if hasHit {
			score = max(score, hit.Score)
		}
		addSession(sess, score)
	}
	for _, sess := range a.searchSessionsForQuery(query) {
		if seen[sess.ID] || !agentproto.SessionInSearchScope(sess, scope) || !a.AgentIsSessionInScope(sess) {
			continue
		}
		hit, hasHit := searchHits[sess.ID]
		if !hasHit {
			continue
		}
		addSession(sess, max(0.55, hit.Score))
	}
	pinnedMatches = agentproto.SortPinnedSessions(pinnedMatches)
	sort.SliceStable(restMatches, func(i, j int) bool {
		if restMatches[i].score != restMatches[j].score {
			return restMatches[i].score > restMatches[j].score
		}
		return restMatches[i].sess.UpdatedAt > restMatches[j].sess.UpdatedAt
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
		scope:       scope,
		searchRev:   searchRev,
		sessLen:     len(a.State.Index.Sessions),
		projLen:     len(a.State.Index.Projects),
		filtXOR:     filtXOR,
		sessSeqXOR:  sessSeqXOR,
		matches:     out,
	}
	return out
}
