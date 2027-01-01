//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/aiprovider"
	"kong/internal/sessionsearch"
)

const (
	sessionSearchCacheTTL      = 45 * time.Second
	sessionSearchCacheLimit    = 32
	sessionSearchSemanticWait  = 1500 * time.Millisecond
	sessionSearchChunkSize     = 40
	sessionSearchMaxCandidates = 120
	sessionSearchDefaultLimit  = 50
	sessionSearchMaxLimit      = 100
)

type sessionSearchCacheEntry struct {
	result agentproto.SessionSearchResult
	at     time.Time
}

type sessionSearchState struct {
	index *sessionsearch.Index
	mu    sync.Mutex
	cache map[string]sessionSearchCacheEntry
}

type semanticCandidate struct {
	meta    sessionsearch.Meta
	digest  string
	literal float64
	turn    sessionsearch.Turn
}

func (s *Service) initSessionSearch() {
	if s == nil {
		return
	}
	s.sessionSearch.index = sessionsearch.New(sessionsearch.Options{
		CodexHome: sessionsearch.CodexHome(),
		Load: func() (sessionsearch.Snapshot, bool) {
			var snap sessionsearch.Snapshot
			if !s.readConfigJSON("agent.session_search.outlines", &snap) {
				return sessionsearch.Snapshot{}, false
			}
			return snap, true
		},
		Save: func(snap sessionsearch.Snapshot) error {
			if s.db == nil {
				return nil
			}
			return s.writeConfigJSON("agent.session_search.outlines", snap)
		},
		Now: s.currentTime,
	})
	s.sessionSearch.mu.Lock()
	s.sessionSearch.cache = make(map[string]sessionSearchCacheEntry)
	s.sessionSearch.mu.Unlock()
}

// SearchSessions runs zero-token outline matching and optional SystemOne
// relevance scoring over the sessions visible in scope.
func (s *Service) SearchSessions(ctx context.Context, in agentproto.SessionSearchInput) (agentproto.SessionSearchResult, error) {
	result := agentproto.SessionSearchResult{Hits: []agentproto.SessionSearchHit{}}
	if s == nil || s.sessionSearch.index == nil {
		return result, nil
	}
	query := sessionsearch.Normalize(in.Query)
	scope := agentproto.NormalizeSessionSearchScope(string(in.Scope))
	limit := in.Limit
	if limit <= 0 {
		limit = sessionSearchDefaultLimit
	}
	if limit > sessionSearchMaxLimit {
		limit = sessionSearchMaxLimit
	}

	snap := s.store.Snapshot()
	openedBy := agentproto.NormalizeOpenedBy(in.OpenedBy)
	metas := sessionSearchMetas(snap, scope, openedBy, in.SessionIDs)
	s.sessionSearch.index.Warm(metas)

	evaluator, semanticAvailable, semanticCooldown := s.sessionSearchEvaluator(s.currentTime())
	result.SemanticAvailable = semanticAvailable
	result.Candidates = len(metas)
	result.Indexed = s.sessionSearch.index.Indexed(metas)
	if query == "" {
		if semanticCooldown {
			result.Notice = "semantic_cooldown"
		}
		return result, nil
	}

	cacheKey := sessionSearchCacheKey(query, scope, openedBy, limit, in.Semantic, in.SessionIDs) +
		"|r" + strconv.FormatUint(s.sessionSearch.index.Revision(), 10)
	if cached, ok := s.loadSessionSearchCache(cacheKey); ok {
		return cached, nil
	}

	// The user's own chats come first, also when there are more helpers than
	// the answer takes.
	helpers := map[string]bool{}
	for _, meta := range metas {
		if meta.Helper {
			helpers[meta.ID] = true
		}
	}
	literal, _ := s.sessionSearch.index.Search(query, metas, len(metas))
	hitByID := make(map[string]agentproto.SessionSearchHit, len(literal))
	for _, hit := range literal {
		hitByID[hit.SessionID] = agentproto.SessionSearchHit{
			SessionID: hit.SessionID,
			Source:    "outline",
			Score:     hit.Score,
			Subtitle:  hit.Subtitle,
			TurnID:    hit.TurnID,
		}
	}

	notice := ""
	if semanticCooldown {
		notice = "semantic_cooldown"
	}
	if in.Semantic && semanticAvailable && !sessionsearch.ShouldSkipSemantic(query, literal, metas) {
		candidates := semanticCandidates(query, metas, literal, s.sessionSearch.index)
		semanticHits, used, semNotice := s.runSemanticSessionSearch(ctx, evaluator, query, candidates)
		result.SemanticUsed = used
		if semNotice != "" {
			notice = semNotice
		}
		for _, hit := range semanticHits {
			if existing, ok := hitByID[hit.SessionID]; ok {
				if hit.Score > existing.Score {
					existing.Score = hit.Score
				}
				if existing.Subtitle == "" {
					existing.Subtitle = hit.Subtitle
				}
				hitByID[hit.SessionID] = existing
				continue
			}
			hitByID[hit.SessionID] = hit
		}
	} else if in.Semantic && !semanticAvailable && notice == "" {
		notice = "semantic_unavailable"
	}

	hits := make([]agentproto.SessionSearchHit, 0, len(hitByID))
	for _, hit := range hitByID {
		hits = append(hits, hit)
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if a, b := helpers[hits[i].SessionID], helpers[hits[j].SessionID]; a != b {
			return b
		}
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return sessionUpdatedAt(snap, hits[i].SessionID) > sessionUpdatedAt(snap, hits[j].SessionID)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	result.Hits = hits
	result.Notice = notice
	result.Sessions = sessionSearchWireSessions(snap, hits)

	if notice == "" || notice == "semantic_cooldown" {
		s.storeSessionSearchCache(cacheKey, result)
	}
	return result, nil
}

func (s *Service) sessionSearchEvaluator(now time.Time) (aiprovider.NoulEvaluator, bool, bool) {
	if s == nil || s.sched.triage == nil {
		return nil, false, false
	}
	eval, ok := s.sched.triage.resolveSystemOneEvaluator()
	if !ok {
		return nil, false, false
	}
	if sys, isSys := eval.(*aiprovider.SystemOneProvider); isSys && !sys.CanEvaluate(now) {
		return eval, false, true
	}
	return eval, true, false
}

func (s *Service) runSemanticSessionSearch(
	ctx context.Context,
	eval aiprovider.NoulEvaluator,
	query string,
	candidates []semanticCandidate,
) ([]agentproto.SessionSearchHit, bool, string) {
	if eval == nil || len(candidates) == 0 {
		return nil, false, ""
	}
	ctx, cancel := context.WithTimeout(ctx, sessionSearchSemanticWait)
	defer cancel()

	type chunkResult struct {
		answers map[int]float64
		err     error
	}
	chunks := (len(candidates) + sessionSearchChunkSize - 1) / sessionSearchChunkSize
	results := make(chan chunkResult, chunks)
	var wg sync.WaitGroup
	sem := make(chan struct{}, 3)
	for chunk := 0; chunk < chunks; chunk++ {
		start := chunk * sessionSearchChunkSize
		end := min(len(candidates), start+sessionSearchChunkSize)
		part := candidates[start:end]
		wg.Add(1)
		go func(offset int, part []semanticCandidate) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				results <- chunkResult{err: ctx.Err()}
				return
			}
			defer func() { <-sem }()
			answers, err := evaluateSemanticChunk(ctx, eval, query, offset, part)
			results <- chunkResult{answers: answers, err: err}
		}(start, part)
	}
	go func() {
		wg.Wait()
		close(results)
	}()

	scores := make(map[int]float64)
	used := false
	cooldown := false
	failed := false
	for res := range results {
		if res.err != nil {
			failed = true
			if errors.Is(res.err, aiprovider.ErrCircuitOpen) {
				cooldown = true
			}
			continue
		}
		used = true
		for idx, score := range res.answers {
			if score > scores[idx] {
				scores[idx] = score
			}
		}
	}

	hits := make([]agentproto.SessionSearchHit, 0, len(scores))
	for idx, score := range scores {
		if score < 0.5 || idx < 0 || idx >= len(candidates) {
			continue
		}
		candidate := candidates[idx]
		subtitle := ""
		turnID := ""
		if candidate.turn.User != "" {
			subtitle = sessionsearch.TruncateRunes(candidate.turn.User, 90)
			turnID = candidate.turn.TurnID
		}
		hits = append(hits, agentproto.SessionSearchHit{
			SessionID: candidate.meta.ID,
			Source:    "semantic",
			Score:     score,
			Subtitle:  subtitle,
			TurnID:    turnID,
		})
	}
	notice := ""
	switch {
	case cooldown:
		notice = "semantic_cooldown"
	case failed && !used:
		notice = "semantic_failed"
	}
	return hits, used, notice
}

func evaluateSemanticChunk(
	ctx context.Context,
	eval aiprovider.NoulEvaluator,
	query string,
	offset int,
	part []semanticCandidate,
) (map[int]float64, error) {
	var state strings.Builder
	state.WriteString("TASK| The user is looking for one of their sessions. Mark a session true when its title, project, or conversation would help them continue that work. Mark unrelated sessions false.\n")
	state.WriteString("USER_QUERY| ")
	state.WriteString(strconv.Quote(query))
	state.WriteByte('\n')
	questions := make(map[string]aiprovider.NoulQuestion, len(part))
	for i, candidate := range part {
		state.WriteString("SESSION ")
		state.WriteString(fmt.Sprintf("%d", i))
		state.WriteString("| ")
		state.WriteString(candidate.digest)
		state.WriteByte('\n')
		key := "s" + fmt.Sprintf("%d", i)
		questions[key] = aiprovider.NoulQuestion{
			Type:         "noul",
			Instructions: "Is SESSION " + fmt.Sprintf("%d", i) + " relevant to USER_QUERY?",
			Criteria: map[string]string{
				"true":  "The session is about the query, contains the requested work, or would be a useful place to continue it.",
				"false": "The session is unrelated, shares only generic words, or would not help with the request.",
			},
		}
	}
	req := aiprovider.NoulRequest{State: state.String(), Questions: questions}
	var resp aiprovider.NoulResponse
	var err error
	if best, ok := eval.(interface {
		EvaluateNoulBestEffort(context.Context, aiprovider.NoulRequest) (aiprovider.NoulResponse, error)
	}); ok {
		resp, err = best.EvaluateNoulBestEffort(ctx, req)
	} else {
		resp, err = eval.EvaluateNoul(ctx, req)
	}
	if err != nil {
		return nil, err
	}
	out := make(map[int]float64, len(part))
	for i := range part {
		answer, ok := resp.Answers["s"+fmt.Sprintf("%d", i)]
		if !ok {
			continue
		}
		out[offset+i] = answer.Noul
	}
	return out, nil
}

func semanticCandidates(
	query string,
	metas []sessionsearch.Meta,
	literal []sessionsearch.Hit,
	idx *sessionsearch.Index,
) []semanticCandidate {
	scoreByID := make(map[string]float64, len(literal))
	for _, hit := range literal {
		scoreByID[hit.SessionID] = hit.Score
	}
	candidates := make([]semanticCandidate, 0, len(metas))
	for _, meta := range metas {
		outline, _ := idx.Outline(meta.ID)
		digest := sessionsearch.Digest(meta.ID, meta.Title, outline.Turns, meta.Summary)
		turn := sessionsearch.BestTurnForQuery(query, outline.Turns)
		candidates = append(candidates, semanticCandidate{
			meta:    meta,
			digest:  digest,
			literal: scoreByID[meta.ID],
			turn:    turn,
		})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if a, b := candidates[i].meta.Helper, candidates[j].meta.Helper; a != b {
			return b
		}
		if candidates[i].literal != candidates[j].literal {
			return candidates[i].literal > candidates[j].literal
		}
		return candidates[i].meta.UpdatedAt > candidates[j].meta.UpdatedAt
	})
	if len(candidates) > sessionSearchMaxCandidates {
		candidates = candidates[:sessionSearchMaxCandidates]
	}
	return candidates
}

func sessionSearchMetas(snap agentproto.IndexSnapshot, scope agentproto.SessionSearchScope, openedBy string, only []string) []sessionsearch.Meta {
	projects := make(map[string]agentproto.Project, len(snap.Projects)+len(snap.ProjectRefs))
	for _, project := range slices.Concat(snap.ProjectRefs, snap.Projects) {
		projects[project.ID] = project
	}
	allow := make(map[string]bool, len(only))
	for _, id := range only {
		if id = strings.TrimSpace(id); id != "" {
			allow[id] = true
		}
	}
	seen := make(map[string]bool)
	out := make([]sessionsearch.Meta, 0, len(snap.Sessions)+len(snap.ArchivedSessions))
	appendSession := func(sess agentproto.Session) {
		if sess.ID == "" || seen[sess.ID] || sess.IsHiddenChild() {
			return
		}
		if len(allow) > 0 && !allow[sess.ID] {
			return
		}
		if !agentproto.SessionInSearchScope(sess, scope) || !agentproto.WasOpenedBy(&sess, openedBy) {
			return
		}
		seen[sess.ID] = true
		project := projects[sess.ProjectID]
		threadIDs := make([]string, 0, len(sess.ProviderThreads))
		for _, thread := range sess.ProviderThreads {
			if id := strings.TrimSpace(thread.NativeThreadID); id != "" {
				threadIDs = append(threadIDs, id)
			}
		}
		summary := ""
		if sess.Triage != nil {
			summary = sess.Triage.Summary
		}
		out = append(out, sessionsearch.Meta{
			ID:             sess.ID,
			Title:          sess.Title,
			NativeThreadID: sess.ActiveNativeThreadID(),
			ThreadIDs:      threadIDs,
			ProjectName:    project.Name,
			ProjectPath:    project.OwnRoot(),
			Summary:        summary,
			UpdatedAt:      sess.UpdatedAt,
			Archived:       sess.ArchivedAt != nil || sess.Status == "archived",
			Settled:        sess.SettledAt != nil,
			Helper:         sess.IsHelper(),
		})
	}
	for _, sess := range snap.Sessions {
		appendSession(sess)
	}
	for _, sess := range snap.ArchivedSessions {
		appendSession(sess)
	}
	return out
}

func sessionSearchWireSessions(snap agentproto.IndexSnapshot, hits []agentproto.SessionSearchHit) []agentproto.Session {
	byID := make(map[string]agentproto.Session, len(snap.ArchivedSessions))
	for _, sess := range snap.ArchivedSessions {
		byID[sess.ID] = sess
	}
	out := make([]agentproto.Session, 0, len(hits))
	for _, hit := range hits {
		sess, ok := byID[hit.SessionID]
		if !ok {
			continue
		}
		out = append(out, agentproto.ProjectSessionForWire(sess))
	}
	return out
}

func sessionUpdatedAt(snap agentproto.IndexSnapshot, sessionID string) int64 {
	for _, sess := range snap.Sessions {
		if sess.ID == sessionID {
			return sess.UpdatedAt
		}
	}
	for _, sess := range snap.ArchivedSessions {
		if sess.ID == sessionID {
			return sess.UpdatedAt
		}
	}
	return 0
}

func sessionSearchCacheKey(query string, scope agentproto.SessionSearchScope, openedBy string, limit int, semantic bool, ids []string) string {
	key := strings.ToLower(query) + "|" + string(scope) + "|" + openedBy + "|" + fmt.Sprintf("%d", limit)
	if semantic {
		key += "|semantic"
	}
	if len(ids) > 0 {
		key += "|" + strings.Join(ids, ",")
	}
	return key
}

func (s *Service) loadSessionSearchCache(key string) (agentproto.SessionSearchResult, bool) {
	s.sessionSearch.mu.Lock()
	defer s.sessionSearch.mu.Unlock()
	entry, ok := s.sessionSearch.cache[key]
	if !ok || s.currentTime().Sub(entry.at) > sessionSearchCacheTTL {
		if ok {
			delete(s.sessionSearch.cache, key)
		}
		return agentproto.SessionSearchResult{}, false
	}
	return entry.result, true
}

func (s *Service) storeSessionSearchCache(key string, result agentproto.SessionSearchResult) {
	s.sessionSearch.mu.Lock()
	defer s.sessionSearch.mu.Unlock()
	if s.sessionSearch.cache == nil {
		s.sessionSearch.cache = make(map[string]sessionSearchCacheEntry)
	}
	if len(s.sessionSearch.cache) >= sessionSearchCacheLimit {
		var oldestKey string
		var oldest time.Time
		for k, entry := range s.sessionSearch.cache {
			if oldestKey == "" || entry.at.Before(oldest) {
				oldestKey, oldest = k, entry.at
			}
		}
		delete(s.sessionSearch.cache, oldestKey)
	}
	s.sessionSearch.cache[key] = sessionSearchCacheEntry{result: result, at: s.currentTime()}
}

type sessionSearchHit struct {
	SessionID   string   `json:"session_id"`
	ProjectID   string   `json:"project_id"`
	Title       string   `json:"title"`
	Status      string   `json:"status"`
	Archived    bool     `json:"archived"`
	UpdatedAtMs int64    `json:"updated_at_ms"`
	Snippets    []string `json:"snippets,omitempty"`
	Computer    string   `json:"computer,omitempty"` // another of the user's computers
	// Owner is what the chat works for, when it is not one of the user's own.
	Owner *sessionOwnerEntry `json:"owner,omitempty"`
}

// HandleSessionSearchMCP implements `session_search` / `kong session search`.
// It searches the user's other computers at the same time.
func (s *Service) HandleSessionSearchMCP(ctx context.Context, _ string, rawArgs json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Query           string `json:"query"`
		ProjectID       string `json:"project_id"`
		IncludeArchived bool   `json:"include_archived"`
		OpenedBy        string `json:"opened_by"`
		Limit           int    `json:"limit"`
	}
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return nil, fmt.Errorf("invalid session_search arguments: %w", err)
	}
	query := strings.TrimSpace(in.Query)
	if query == "" {
		return nil, errors.New("query is required")
	}
	lowerQuery := strings.ToLower(query)
	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	projectFilter := strings.TrimSpace(in.ProjectID)
	others := s.searchElsewhere(ctx, rawArgs)
	snap := s.Index()
	sessions := append([]agentproto.Session(nil), snap.Sessions...)
	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].UpdatedAt > sessions[j].UpdatedAt
	})

	hits := make([]sessionSearchHit, 0, limit)
	for _, sess := range sessions {
		if sess.IsHiddenChild() || !agentproto.WasOpenedBy(&sess, in.OpenedBy) {
			continue
		}
		if projectFilter != "" && sess.ProjectID != projectFilter {
			continue
		}
		isArchived := sess.ArchivedAt != nil || sess.Status == "archived"
		if isArchived && !in.IncludeArchived {
			continue
		}
		matched := strings.Contains(strings.ToLower(sess.Title), lowerQuery)
		var snippets []string
		turns, _ := s.loadTurnsForThreadRead(ctx, sess)
		for _, msg := range HistoricalMessagesFromTurns(sess.ID, turns) {
			if msg.Text == "" {
				continue
			}
			idx := strings.Index(strings.ToLower(msg.Text), lowerQuery)
			if idx < 0 {
				continue
			}
			matched = true
			if len(snippets) < 2 {
				snippets = append(snippets, extractSearchSnippet(msg.Text, idx, len(query)))
			}
		}
		if matched {
			hits = append(hits, sessionSearchHit{
				SessionID:   sess.ID,
				ProjectID:   sess.ProjectID,
				Title:       sess.Title,
				Status:      sess.Status,
				Archived:    isArchived,
				UpdatedAtMs: sess.UpdatedAt,
				Snippets:    snippets,
				Owner:       ownerEntry(&sess),
			})
			if len(hits) >= limit {
				break
			}
		}
	}
	out := map[string]any{
		"query": query,
		"hits":  hits,
	}
	if others != nil {
		var unsearched []unsearchedComputer
		out["hits"], unsearched = mergeSearchHits(hits, <-others, limit)
		if len(unsearched) > 0 {
			out["unsearched_computers"] = unsearched
		}
	}
	return json.Marshal(out)
}

func extractSearchSnippet(text string, matchByteIdx, queryLen int) string {
	start := matchByteIdx - 60
	if start < 0 {
		start = 0
	}
	for start > 0 && start < len(text) && !utf8.RuneStart(text[start]) {
		start--
	}
	end := matchByteIdx + queryLen + 100
	if end > len(text) {
		end = len(text)
	}
	for end > start && end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	snippet := strings.TrimSpace(strings.ReplaceAll(text[start:end], "\n", " "))
	if start > 0 {
		snippet = "..." + snippet
	}
	if end < len(text) {
		snippet += "..."
	}
	return snippet
}
