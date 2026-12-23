//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"slices"
	"sort"
	"strings"
	"sync"
)

type multiEngineTurnBucket struct {
	engine           string
	bindingCreatedAt int64
	turns            []agentproto.HydrateTurn
}

// hydrateMultiEngineSession merges persisted turns across every provider engine that has run
// inside sess (e.g. Codex + Claude + Antigravity + generic ACP) into a single chronological
// timeline so switching engines in-session never hides earlier turns on hydrate or restart.
func (s *Service) hydrateMultiEngineSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project) (agentproto.HydrateResult, error) {
	s.FlushSession(sess.ID)
	sess.PendingCount = s.pendingCountForSession(sess.ID)
	s.applySessionBackgroundState(&sess, s.backgroundTaskStateForSession(sess.ID))

	res := agentproto.HydrateResult{
		Session:             sess,
		ActiveTurnID:        s.activeTurn(sess.ID),
		PendingRequests:     s.PendingRequests(sess.ID),
		AnsweredInputs:      s.answeredInputsForSession(sess.ID),
		QueuedTurns:         s.QueuedTurns(sess.ID),
		PendingSystemEvents: s.PendingSystemEvents(sess.ID),
		TokenUsage:          s.tokenUsageForSession(sess.ID),
		Goal:                agentproto.CloneGoal(sess.Schedulers.Goal),
		LastSeq:             s.SessionLastSeq(sess.ID),
	}

	preSeq := res.LastSeq
	preActive := res.ActiveTurnID
	buckets, tokenFallback, diffFallback, err := s.loadMultiEngineTurnBuckets(ctx, sess, proj, wholeHistory)
	if err != nil {
		return agentproto.HydrateResult{}, err
	}
	turns := mergeChronologicalMultiEngineTurns(buckets)
	turns, res.ActiveTurnID, res.LastSeq = s.overlayLiveStreamOnHydrateWithSeq(sess.ID, res.ActiveTurnID, turns, preSeq, preActive)
	turns = s.overlayPersistedSchedulerEvents(sess.ID, turns)
	if current, _, ok := s.store.FindSessionAny(sess.ID); ok {
		res.Session = current
	}
	stripConversationContextFromTurns(turns, res.Session)

	res.Turns = turns
	hasEarlier := false
	res.HasEarlierTurns = &hasEarlier
	if res.TokenUsage == nil && tokenFallback != nil {
		res.TokenUsage = cloneTokenUsage(tokenFallback)
		s.seedTokenUsageIfAbsent(sess.ID, res.TokenUsage)
	}
	if drv, ok := s.DriverForEngine(res.Session.EffectiveEngine()); ok && drv != nil {
		if hk, ok := drv.(DriverHistoryHook); ok {
			hk.HealHydratedTokenUsage(res.Session, turns)
			if res.TokenUsage == nil {
				res.TokenUsage = s.tokenUsageForSession(sess.ID)
			}
		}
	}
	res.TurnDiff = firstNonEmptyString(s.sessionTurnDiff(sess.ID), diffFallback)
	res.Session.PendingCount = s.pendingCountForSession(sess.ID)
	s.applySessionBackgroundState(&res.Session, s.backgroundTaskStateForSession(sess.ID))
	res.PendingRequests = s.PendingRequests(sess.ID)
	res.AnsweredInputs = s.answeredInputsForSession(sess.ID)
	res.QueuedTurns = s.QueuedTurns(sess.ID)
	res.PendingSystemEvents = s.PendingSystemEvents(sess.ID)
	res.Warnings = s.sessionWarnings(sess.ID)
	res.ModelReroute = s.sessionModelReroute(sess.ID)
	if res.ActiveTurnID == "" && res.Session.Status == "idle" && len(res.QueuedTurns) == 0 && len(res.PendingSystemEvents) == 0 && !res.Session.IsCreation() {
		if ps := s.promptSuggestionForSession(sess.ID); ps != nil {
			if len(res.Turns) == 0 || res.Turns[len(res.Turns)-1].TurnID == ps.TurnID {
				res.PromptSuggestion = ps
			}
		}
	}

	pageHydrateResult(&res)
	return res, nil
}

// wholeHistory reads a session that spans agents without leaving out what was
// slow to arrive.
var wholeHistory = HistoryLoadOptions{AllowSpawn: true, Whole: true}

func (s *Service) loadMultiEngineTurnBuckets(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	opts HistoryLoadOptions,
) ([]multiEngineTurnBucket, *agentproto.TokenUsageSnapshot, string, error) {
	engines := sess.DistinctProviderEngines()
	if len(engines) == 0 {
		engines = []string{sess.EffectiveEngine()}
	}
	return s.loadMultiEngineTurnBucketsForEngines(ctx, sess, proj, engines, opts)
}

func (s *Service) loadMultiEngineTurnBucketsForEngines(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	engines []string,
	opts HistoryLoadOptions,
) ([]multiEngineTurnBucket, *agentproto.TokenUsageSnapshot, string, error) {
	bindingCreatedByEngine := make(map[string]int64, len(sess.ProviderThreads))
	for _, pt := range sess.ProviderThreads {
		eng := agentproto.EngineForProfile(agentproto.ExecutionProfile{
			Driver:             pt.Driver,
			ProviderInstanceID: pt.ProviderInstanceID,
		})
		if prev, ok := bindingCreatedByEngine[eng]; !ok || (pt.CreatedAt > 0 && (prev == 0 || pt.CreatedAt < prev)) {
			bindingCreatedByEngine[eng] = pt.CreatedAt
		}
	}

	reqs := make([]string, 0, len(engines))
	loadedACP := false
	for _, eng := range engines {
		if isNonAntigravityACPEngine(eng) {
			if loadedACP {
				continue
			}
			loadedACP = true
		}
		reqs = append(reqs, eng)
	}

	type engineLoadRes struct {
		snap HistorySnapshot
		ok   bool
	}
	results := make([]engineLoadRes, len(reqs))
	var (
		mu   sync.Mutex
		late error // a read that ran out of time
	)
	if len(reqs) == 1 {
		snap, ok, err := s.loadPersistedHistoryForEngine(ctx, reqs[0], sess, proj, opts)
		if err == nil && ok {
			results[0] = engineLoadRes{snap: snap, ok: true}
		}
		late = err
	} else if len(reqs) > 1 {
		var wg sync.WaitGroup
		for i, eng := range reqs {
			wg.Add(1)
			go func(idx int, engineName string) {
				defer wg.Done()
				snap, ok, err := s.loadPersistedHistoryForEngine(ctx, engineName, sess, proj, opts)
				if err == nil && ok {
					results[idx] = engineLoadRes{snap: snap, ok: true}
				} else if errors.Is(err, context.DeadlineExceeded) {
					mu.Lock()
					late = err
					mu.Unlock()
				}
			}(i, eng)
		}
		wg.Wait()
	}

	if !errors.Is(late, context.DeadlineExceeded) {
		late = nil
	}

	activeEngine := sess.EffectiveEngine()
	var (
		buckets       []multiEngineTurnBucket
		tokenFallback *agentproto.TokenUsageSnapshot
		diffFallback  string
	)
	recordFallback := func(eng string, usage *agentproto.TokenUsageSnapshot, diff string) {
		if eng == activeEngine {
			if usage != nil {
				tokenFallback = usage
			}
			if diff != "" {
				diffFallback = diff
			}
			return
		}
		if tokenFallback == nil && usage != nil {
			tokenFallback = usage
		}
		if diffFallback == "" && diff != "" {
			diffFallback = diff
		}
	}
	for i, eng := range reqs {
		r := results[i]
		if !r.ok {
			continue
		}
		recordFallback(eng, r.snap.TokenUsage, r.snap.TurnDiff)
		if len(r.snap.Turns) > 0 {
			buckets = append(buckets, multiEngineTurnBucket{
				engine:           eng,
				bindingCreatedAt: bindingCreatedByEngine[eng],
				turns:            r.snap.Turns,
			})
		}
	}
	return buckets, tokenFallback, diffFallback, late
}

type chronologicalTurnEntry struct {
	turn        agentproto.HydrateTurn
	sortTsMs    int64
	bucketOrder int
	turnOrder   int
}

func turnChronologicalTimestampMs(t agentproto.HydrateTurn, bindingFallbackMs int64) int64 {
	if t.StartedAtMs > 0 {
		return t.StartedAtMs
	}
	for _, it := range t.Items {
		if it.StartedAtMs > 0 {
			return it.StartedAtMs
		}
	}
	if t.CompletedAtMs > 0 {
		return t.CompletedAtMs
	}
	return bindingFallbackMs
}

func mergeChronologicalMultiEngineTurns(buckets []multiEngineTurnBucket) []agentproto.HydrateTurn {
	var entries []chronologicalTurnEntry
	byTurnID := make(map[string]int)
	for bIdx, bucket := range buckets {
		for tIdx, t := range bucket.turns {
			tid := strings.TrimSpace(t.TurnID)
			ts := turnChronologicalTimestampMs(t, bucket.bindingCreatedAt)
			if tid != "" {
				if existingIdx, dup := byTurnID[tid]; dup {
					if len(t.Items) > len(entries[existingIdx].turn.Items) {
						entries[existingIdx].turn = t
						if ts > 0 && (entries[existingIdx].sortTsMs == 0 || ts < entries[existingIdx].sortTsMs) {
							entries[existingIdx].sortTsMs = ts
						}
					}
					continue
				}
				byTurnID[tid] = len(entries)
			}
			entries = append(entries, chronologicalTurnEntry{
				turn:        t,
				sortTsMs:    ts,
				bucketOrder: bIdx,
				turnOrder:   tIdx,
			})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		ti, tj := entries[i].sortTsMs, entries[j].sortTsMs
		if ti != tj && ti > 0 && tj > 0 {
			return ti < tj
		}
		if entries[i].bucketOrder != entries[j].bucketOrder {
			return entries[i].bucketOrder < entries[j].bucketOrder
		}
		return entries[i].turnOrder < entries[j].turnOrder
	})
	out := make([]agentproto.HydrateTurn, len(entries))
	for i, e := range entries {
		out[i] = e.turn
	}
	return out
}

// collectSessionTurnsForHandoff gathers prior conversation turns across engines for budgeted
// cross-agent context handoff. When returningToExisting is true and the target engine already
// saw earlier turns, only turns strictly after the target engine's latest turn are returned
// (matching T3 Code's delta_since_target_last_seen strategy). Turns from before
// the session's context was last cleared are never handed on.
func (s *Service) collectSessionTurnsForHandoff(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	targetEngine string,
	returningToExisting bool,
) (turns []agentproto.HydrateTurn, strategy string) {
	buckets, _, _, _ := s.loadMultiEngineTurnBuckets(ctx, sess, proj, HistoryLoadOptions{})
	allTurns := mergeChronologicalMultiEngineTurns(buckets)
	allTurns, _ = s.overlayLiveStreamOnHydrate(sess.ID, "", allTurns)
	if cut := sess.ContextClearedAtMs; cut > 0 {
		allTurns = slices.DeleteFunc(allTurns, func(t agentproto.HydrateTurn) bool {
			return turnChronologicalTimestampMs(t, 0) < cut
		})
	}
	if len(allTurns) == 0 {
		return nil, "full_thread_summary"
	}

	if returningToExisting {
		normTarget := agentproto.NormalizeEngine(targetEngine)
		var targetLastTs int64
		targetTurnIDs := make(map[string]bool)
		for _, b := range buckets {
			if b.engine != normTarget {
				continue
			}
			for _, t := range b.turns {
				if tid := strings.TrimSpace(t.TurnID); tid != "" {
					targetTurnIDs[tid] = true
				}
				if ts := turnChronologicalTimestampMs(t, b.bindingCreatedAt); ts > targetLastTs {
					targetLastTs = ts
				}
			}
		}
		if len(targetTurnIDs) > 0 || targetLastTs > 0 {
			var delta []agentproto.HydrateTurn
			for _, t := range allTurns {
				if tid := strings.TrimSpace(t.TurnID); tid != "" && targetTurnIDs[tid] {
					continue
				}
				ts := turnChronologicalTimestampMs(t, 0)
				if targetLastTs > 0 && ts > 0 && ts <= targetLastTs {
					continue
				}
				delta = append(delta, t)
			}
			if len(delta) > 0 {
				return delta, "delta_since_target_last_seen"
			}
			// Target engine already saw everything up to the latest turn; no redundant replay needed.
			return nil, "delta_since_target_last_seen"
		}
	}
	return allTurns, "full_thread_summary"
}

func findMultiEngineTurnMatch(turns []agentproto.HydrateTurn, cleanTurnID, cleanItemID string) (agentproto.HydrateTurn, bool) {
	for _, t := range turns {
		if cleanTurnID != "" && t.TurnID != cleanTurnID {
			continue
		}
		if cleanItemID == "" {
			return t, true
		}
		for _, it := range t.Items {
			if it.ID == cleanItemID {
				return t, true
			}
		}
	}
	return agentproto.HydrateTurn{}, false
}

func (s *Service) codexHistoryPageProvider(sess agentproto.Session) (HistoryPageProvider, bool) {
	if sess.NativeThreadIDForEngine(agentproto.EngineCodex) == "" {
		return nil, false
	}
	drv, ok := s.DriverForEngine(agentproto.EngineCodex)
	if !ok || drv == nil {
		return nil, false
	}
	hp, ok := drv.(HistoryPageProvider)
	return hp, ok
}

func (s *Service) loadOlderMultiEngineTurns(ctx context.Context, sess agentproto.Session, proj agentproto.Project, beforeTurnID string) (agentproto.OlderTurnsResult, error) {
	cleanBefore := strings.TrimSpace(beforeTurnID)
	if cleanBefore == "" {
		return agentproto.OlderTurnsResult{}, nil
	}
	buckets, _, _, err := s.loadMultiEngineTurnBuckets(ctx, sess, proj, wholeHistory)
	if err != nil {
		return agentproto.OlderTurnsResult{}, err
	}
	allTurns := mergeChronologicalMultiEngineTurns(buckets)
	allTurns, _ = s.overlayLiveStreamOnHydrate(sess.ID, s.activeTurn(sess.ID), allTurns)
	allTurns = s.overlayPersistedSchedulerEvents(sess.ID, allTurns)

	codexDrv, codexPagingOK := s.codexHistoryPageProvider(sess)
	codexOldestID, codexBucketLen := "", 0
	for _, b := range buckets {
		if b.engine == agentproto.EngineCodex && len(b.turns) > 0 {
			codexBucketLen = len(b.turns)
			codexOldestID = strings.TrimSpace(b.turns[0].TurnID)
			break
		}
	}

	idx := -1
	for i, t := range allTurns {
		if t.TurnID == cleanBefore {
			idx = i
			break
		}
	}
	if codexPagingOK && (idx == 0 || idx < 0 || (codexBucketLen >= hydrateTurnsPage && cleanBefore == codexOldestID)) {
		res, err := codexDrv.LoadOlderTurns(ctx, sess, proj, cleanBefore)
		if err != nil {
			return agentproto.OlderTurnsResult{}, err
		}
		if idx > 0 && !res.HasMore {
			olderNonCodex := allTurns[:idx]
			combined := make([]agentproto.HydrateTurn, 0, len(olderNonCodex)+len(res.Turns))
			for _, t := range olderNonCodex {
				combined = append(combined, cloneHydrateTurn(t))
			}
			combined = append(combined, res.Turns...)
			stripConversationContextFromTurns(combined, sess)
			CompactHistoricalTurnTraces(combined)
			total := len(combined)
			combined = combined[pageStart(combined, olderTurnsTargetTurns):]
			return agentproto.OlderTurnsResult{
				Turns:   FitTurns(combined),
				HasMore: len(combined) < total,
			}, nil
		}
		if len(res.Turns) > 0 || idx <= 0 {
			return res, nil
		}
	}
	if idx <= 0 {
		return agentproto.OlderTurnsResult{}, nil
	}
	olderAll := allTurns[:idx]
	start := pageStart(olderAll, olderTurnsTargetTurns)
	slice := make([]agentproto.HydrateTurn, len(olderAll[start:]))
	for i, t := range olderAll[start:] {
		slice[i] = cloneHydrateTurn(t)
	}
	stripConversationContextFromTurns(slice, sess)
	CompactHistoricalTurnTraces(slice)
	hasMore := start > 0
	if !hasMore && codexPagingOK && codexBucketLen >= hydrateTurnsPage && codexOldestID != "" && olderAll[0].TurnID == codexOldestID {
		hasMore = true
	}
	return agentproto.OlderTurnsResult{
		Turns:   FitTurns(slice),
		HasMore: hasMore,
	}, nil
}

func (s *Service) loadSingleHydratedTurnMultiEngine(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	cleanTurnID string,
	cleanItemID string,
	textCap int,
	outputCap int,
) (agentproto.HydrateTurn, bool, error) {
	engines := sess.DistinctProviderEngines()
	localEngines := make([]string, 0, len(engines))
	hasCodex := false
	for _, eng := range engines {
		if agentproto.NormalizeEngine(eng) == agentproto.EngineCodex {
			hasCodex = true
			continue
		}
		localEngines = append(localEngines, eng)
	}
	var localTurns []agentproto.HydrateTurn
	if len(localEngines) > 0 {
		localBuckets, _, _, _ := s.loadMultiEngineTurnBucketsForEngines(ctx, sess, proj, localEngines, HistoryLoadOptions{})
		localTurns = mergeChronologicalMultiEngineTurns(localBuckets)
	}
	localTurns, _ = s.overlayLiveStreamOnHydrate(sess.ID, "", localTurns)
	stripConversationContextFromTurns(localTurns, sess)
	if match, ok := findMultiEngineTurnMatch(localTurns, cleanTurnID, cleanItemID); ok {
		return match, true, nil
	}
	if !hasCodex || sess.NativeThreadIDForEngine(agentproto.EngineCodex) == "" {
		return agentproto.HydrateTurn{}, false, nil
	}
	if codexDrv, ok := s.codexHistoryPageProvider(sess); ok {
		match, found, err := codexDrv.LoadSingleHydratedTurn(ctx, sess, proj, cleanTurnID, cleanItemID, textCap, outputCap)
		if err != nil {
			return agentproto.HydrateTurn{}, false, err
		}
		if found {
			return match, true, nil
		}
	}
	codexBuckets, _, _, _ := s.loadMultiEngineTurnBucketsForEngines(ctx, sess, proj, []string{agentproto.EngineCodex}, HistoryLoadOptions{AllowSpawn: true})
	codexTurns := mergeChronologicalMultiEngineTurns(codexBuckets)
	stripConversationContextFromTurns(codexTurns, sess)
	if match, ok := findMultiEngineTurnMatch(codexTurns, cleanTurnID, cleanItemID); ok {
		return match, true, nil
	}
	return agentproto.HydrateTurn{}, false, nil
}
