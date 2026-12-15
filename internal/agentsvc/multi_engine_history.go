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
	"time"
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
	buckets, tokenFallback, diffFallback := s.loadMultiEngineTurnBuckets(ctx, sess, proj, true)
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

func (s *Service) loadMultiEngineTurnBuckets(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	allowSpawnCodex bool,
) ([]multiEngineTurnBucket, *agentproto.TokenUsageSnapshot, string) {
	engines := sess.DistinctProviderEngines()
	if len(engines) == 0 {
		engines = []string{sess.EffectiveEngine()}
	}
	return s.loadMultiEngineTurnBucketsForEngines(ctx, sess, proj, engines, allowSpawnCodex)
}

func (s *Service) loadMultiEngineTurnBucketsForEngines(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	engines []string,
	allowSpawnCodex bool,
) ([]multiEngineTurnBucket, *agentproto.TokenUsageSnapshot, string) {
	bindingCreatedByEngine := make(map[string]int64, len(sess.ProviderThreads))
	for _, pt := range sess.ProviderThreads {
		eng := agentproto.EngineForProfile(agentproto.ExecutionProfile{
			Driver:             pt.Driver,
			ProviderInstanceID: pt.ProviderInstanceID,
			ServerID:           pt.ServerID,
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
	if len(reqs) == 1 {
		snap, ok, err := s.loadPersistedHistoryForEngine(ctx, reqs[0], sess, proj, HistoryLoadOptions{AllowSpawn: allowSpawnCodex})
		if err == nil && ok {
			results[0] = engineLoadRes{snap: snap, ok: true}
		}
	} else if len(reqs) > 1 {
		var wg sync.WaitGroup
		for i, eng := range reqs {
			wg.Add(1)
			go func(idx int, engineName string) {
				defer wg.Done()
				snap, ok, err := s.loadPersistedHistoryForEngine(ctx, engineName, sess, proj, HistoryLoadOptions{AllowSpawn: allowSpawnCodex})
				if err == nil && ok {
					results[idx] = engineLoadRes{snap: snap, ok: true}
				}
			}(i, eng)
		}
		wg.Wait()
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
	return buckets, tokenFallback, diffFallback
}

func (s *Service) loadCodexTurnsBestEffort(ctx context.Context, sess agentproto.Session, proj agentproto.Project, allowSpawn bool) []agentproto.HydrateTurn {
	if sess.NativeThreadIDForEngine(agentproto.EngineCodex) == "" {
		return nil
	}
	drv, ok := s.DriverForEngine(agentproto.EngineCodex)
	if !ok || drv == nil {
		return nil
	}
	hp, ok := drv.(HistoryProvider)
	if !ok {
		return nil
	}
	snap, err := hp.LoadPersistedTurns(ctx, sess, proj, HistoryLoadOptions{AllowSpawn: allowSpawn})
	if err != nil {
		return nil
	}
	return snap.Turns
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
	buckets, _, _ := s.loadMultiEngineTurnBuckets(ctx, sess, proj, false)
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
	buckets, _, _ := s.loadMultiEngineTurnBuckets(ctx, sess, proj, true)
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
				Turns:   combined,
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
		Turns:   slice,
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
		localBuckets, _, _ := s.loadMultiEngineTurnBucketsForEngines(ctx, sess, proj, localEngines, false)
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
	codexBuckets, _, _ := s.loadMultiEngineTurnBucketsForEngines(ctx, sess, proj, []string{agentproto.EngineCodex}, true)
	codexTurns := mergeChronologicalMultiEngineTurns(codexBuckets)
	stripConversationContextFromTurns(codexTurns, sess)
	if match, ok := findMultiEngineTurnMatch(codexTurns, cleanTurnID, cleanItemID); ok {
		return match, true, nil
	}
	return agentproto.HydrateTurn{}, false, nil
}

// rollbackMultiEngineSession rolls back the last numTurns chronological turns across EVERY engine
// represented in a multi-engine session.
func (s *Service) rollbackMultiEngineSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, numTurns uint32) (agentproto.HydrateResult, error) {
	if numTurns == 0 {
		numTurns = 1
	}
	buckets, _, _ := s.loadMultiEngineTurnBuckets(ctx, sess, proj, true)
	allTurns := mergeChronologicalMultiEngineTurns(buckets)
	if len(allTurns) == 0 {
		return s.HydrateSession(ctx, sess.ID)
	}
	keep := len(allTurns) - int(numTurns)
	if keep < 0 {
		keep = 0
	}
	if keep >= len(allTurns) {
		return s.HydrateSession(ctx, sess.ID)
	}
	return s.applyMultiEngineRewind(ctx, sess, proj, allTurns, keep)
}

// revertMultiEngineSession reverts a multi-engine session before beforeTurnID, atomically trimming
// every engine's persisted history and native thread state for turns at or after the revert boundary.
func (s *Service) revertMultiEngineSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, beforeTurnID string) (agentproto.HydrateResult, error) {
	buckets, _, _ := s.loadMultiEngineTurnBuckets(ctx, sess, proj, true)
	allTurns := mergeChronologicalMultiEngineTurns(buckets)
	cutIdx := -1
	for i, t := range allTurns {
		if strings.TrimSpace(t.TurnID) == beforeTurnID {
			cutIdx = i
			break
		}
	}
	if cutIdx < 0 {
		return agentproto.HydrateResult{}, errors.New("turn not found in multi-engine session history")
	}
	return s.applyMultiEngineRewind(ctx, sess, proj, allTurns, cutIdx)
}

type multiEngineRewindState struct {
	droppedTurnIDs     map[string]bool
	cutTsMs            int64
	dropEngineBindings map[string]bool
	keptTurnsByEngine  map[string]int
	engineByTurnID     map[string]string
	engines            []string
	trimmedACP         bool
}

func (s *Service) applyMultiEngineRewind(ctx context.Context, sess agentproto.Session, proj agentproto.Project, allTurns []agentproto.HydrateTurn, cutIdx int) (agentproto.HydrateResult, error) {
	if drv, ok := s.DriverForEngine(agentproto.EngineAntigravity); ok && drv != nil {
		if intr, ok := drv.(SessionInterruptDriver); ok {
			_ = intr.InterruptSession(ctx, sess)
		}
	}
	s.ResetSessionRuntimeForRewind(sess.ID)

	keptTurns := allTurns[:cutIdx]
	droppedTurns := allTurns[cutIdx:]
	rw := &multiEngineRewindState{
		droppedTurnIDs:     make(map[string]bool, len(droppedTurns)),
		dropEngineBindings: make(map[string]bool),
		keptTurnsByEngine:  make(map[string]int),
		engineByTurnID:     make(map[string]string, len(allTurns)),
		engines:            sess.DistinctProviderEngines(),
	}
	for i, t := range droppedTurns {
		if tid := strings.TrimSpace(t.TurnID); tid != "" {
			rw.droppedTurnIDs[tid] = true
		}
		if i == 0 {
			rw.cutTsMs = turnChronologicalTimestampMs(t, 0)
		}
	}

	for _, eng := range rw.engines {
		switch {
		case isRemoteTargetServerID(sess.UserSelection.ServerID):
			s.rewindRemoteHistoryForCut(sess, eng, rw)
		case eng == agentproto.EngineAntigravity:
			s.rewindAntigravityHistoryForCut(sess, rw)
		case eng == agentproto.EngineClaude:
			s.rewindClaudeHistoryForCut(sess, rw)
		case eng == agentproto.EngineFake:
			if droppedAny := s.rewindLocalNamespaceHistoryForCut(sess, LocalHistoryNamespaceFake, agentproto.EngineFake, rw); droppedAny {
				rw.dropEngineBindings[agentproto.EngineFake] = true
			}
		case isNonAntigravityACPEngine(eng):
			s.rewindACPHistoryForCut(sess, eng, rw)
		case eng == agentproto.EngineCodex:
			s.rewindCodexHistoryForCut(ctx, sess, proj, rw)
		}
	}

	s.prunePersistedSchedulerEvents(sess.ID, rw.droppedTurnIDs, rw.cutTsMs)
	return s.commitMultiEngineRewindState(ctx, sess, keptTurns, rw)
}

// rewindRemoteHistoryForCut drops the turns engine ran on another computer.
// The session there keeps them, so the next turn opens a new one.
func (s *Service) rewindRemoteHistoryForCut(sess agentproto.Session, eng string, rw *multiEngineRewindState) {
	ns := remoteHistoryNamespace(eng)
	if ns == LocalHistoryNamespaceACP {
		if rw.trimmedACP {
			return
		}
		rw.trimmedACP = true
	}
	if !s.rewindLocalNamespaceHistoryForCut(sess, ns, eng, rw) {
		return
	}
	for _, other := range rw.engines {
		if remoteHistoryNamespace(other) == ns {
			rw.dropEngineBindings[other] = true
		}
	}
}

func (s *Service) rewindAntigravityHistoryForCut(sess agentproto.Session, rw *multiEngineRewindState) {
	hist := s.loadLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID)
	kept := make([]agentproto.HydrateTurn, 0, len(hist.Turns))
	droppedAny := false
	for _, t := range hist.Turns {
		ts := turnChronologicalTimestampMs(t, 0)
		if rw.droppedTurnIDs[strings.TrimSpace(t.TurnID)] || (rw.cutTsMs > 0 && ts >= rw.cutTsMs) {
			droppedAny = true
			continue
		}
		kept = append(kept, t)
		rw.engineByTurnID[strings.TrimSpace(t.TurnID)] = agentproto.EngineAntigravity
	}
	rw.keptTurnsByEngine[agentproto.EngineAntigravity] = len(kept)
	if !droppedAny {
		return
	}
	oldAgyTID := sess.NativeThreadIDForEngine(agentproto.EngineAntigravity)
	hist.Turns = kept
	hist.ThreadID = ""
	hist.TurnDiff = ""
	if len(kept) == 0 {
		hist.TokenUsage = nil
	}
	s.saveLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID, hist)
	rw.dropEngineBindings[agentproto.EngineAntigravity] = true
	if oldAgyTID != "" {
		if drv, ok := s.DriverForEngine(agentproto.EngineAntigravity); ok && drv != nil {
			if hk, ok := drv.(DriverHistoryHook); ok {
				hk.OnThreadRewound(oldAgyTID)
			}
		}
	}
}

func (s *Service) rewindClaudeHistoryForCut(sess agentproto.Session, rw *multiEngineRewindState) {
	hist := s.loadLocalHistory(LocalHistoryNamespaceClaude, sess.ID)
	kept := make([]agentproto.HydrateTurn, 0, len(hist.Turns))
	droppedAny := false
	for _, t := range hist.Turns {
		ts := turnChronologicalTimestampMs(t, 0)
		if rw.droppedTurnIDs[strings.TrimSpace(t.TurnID)] || (rw.cutTsMs > 0 && ts >= rw.cutTsMs) {
			droppedAny = true
			continue
		}
		kept = append(kept, t)
		rw.engineByTurnID[strings.TrimSpace(t.TurnID)] = agentproto.EngineClaude
	}
	rw.keptTurnsByEngine[agentproto.EngineClaude] = len(kept)
	if !droppedAny {
		return
	}
	hist.Turns = kept
	hist.TurnDiff = ""
	if len(kept) == 0 {
		if strings.TrimSpace(hist.ForkHeadUUID) != "" && sess.NativeThreadIDForEngine(agentproto.EngineClaude) != "" {
			hist.ResumeSessionAt = strings.TrimSpace(hist.ForkHeadUUID)
		} else {
			hist.ThreadID = ""
			hist.ResumeSessionAt = ""
			hist.TokenUsage = nil
			rw.dropEngineBindings[agentproto.EngineClaude] = true
		}
	} else if claudeTID := sess.NativeThreadIDForEngine(agentproto.EngineClaude); claudeTID != "" {
		if resumeAt := s.ResolveResumeSessionAt(sess, len(kept)); resumeAt != "" {
			hist.ResumeSessionAt = resumeAt
		} else {
			hist.ThreadID = ""
			hist.ResumeSessionAt = ""
			rw.dropEngineBindings[agentproto.EngineClaude] = true
		}
	}
	s.saveLocalHistory(LocalHistoryNamespaceClaude, sess.ID, hist)
}

func (s *Service) rewindLocalNamespaceHistoryForCut(sess agentproto.Session, namespace, eng string, rw *multiEngineRewindState) bool {
	hist := s.loadLocalHistory(namespace, sess.ID)
	kept := make([]agentproto.HydrateTurn, 0, len(hist.Turns))
	droppedAny := false
	for _, t := range hist.Turns {
		ts := turnChronologicalTimestampMs(t, 0)
		if rw.droppedTurnIDs[strings.TrimSpace(t.TurnID)] || (rw.cutTsMs > 0 && ts >= rw.cutTsMs) {
			droppedAny = true
			continue
		}
		kept = append(kept, t)
		rw.engineByTurnID[strings.TrimSpace(t.TurnID)] = eng
	}
	rw.keptTurnsByEngine[eng] = len(kept)
	if !droppedAny {
		return false
	}
	hist.Turns = kept
	hist.ThreadID = ""
	hist.TurnDiff = ""
	if len(kept) == 0 {
		hist.TokenUsage = nil
	}
	s.saveLocalHistory(namespace, sess.ID, hist)
	return true
}

func (s *Service) rewindACPHistoryForCut(sess agentproto.Session, eng string, rw *multiEngineRewindState) {
	if rw.trimmedACP {
		return
	}
	rw.trimmedACP = true
	if !s.rewindLocalNamespaceHistoryForCut(sess, LocalHistoryNamespaceACP, eng, rw) {
		return
	}
	for _, e2 := range rw.engines {
		if isNonAntigravityACPEngine(e2) {
			rw.dropEngineBindings[e2] = true
		}
	}
}

func (s *Service) rewindCodexHistoryForCut(ctx context.Context, sess agentproto.Session, proj agentproto.Project, rw *multiEngineRewindState) {
	codexTID := sess.NativeThreadIDForEngine(agentproto.EngineCodex)
	if codexTID == "" {
		return
	}
	codexTurns := s.loadCodexTurnsBestEffort(ctx, sess, proj, false)
	firstDroppedCodexTurn := ""
	droppedCodexCount := uint32(0)
	keptCodex := 0
	for _, t := range codexTurns {
		ts := turnChronologicalTimestampMs(t, 0)
		if rw.droppedTurnIDs[strings.TrimSpace(t.TurnID)] || (rw.cutTsMs > 0 && ts >= rw.cutTsMs) {
			if firstDroppedCodexTurn == "" {
				firstDroppedCodexTurn = strings.TrimSpace(t.TurnID)
			}
			droppedCodexCount++
		} else {
			keptCodex++
			rw.engineByTurnID[strings.TrimSpace(t.TurnID)] = agentproto.EngineCodex
		}
	}
	rw.keptTurnsByEngine[agentproto.EngineCodex] = keptCodex
	if droppedCodexCount == 0 {
		return
	}
	revertedNative := false
	if drv, ok := s.DriverForEngine(agentproto.EngineCodex); ok && drv != nil {
		if rb, ok := drv.(SessionRollbackDriver); ok {
			rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			revertedNative = rb.RewindNativeThread(rpcCtx, sess, proj, firstDroppedCodexTurn, droppedCodexCount)
			cancel()
		}
	}
	if !revertedNative || int(droppedCodexCount) >= len(codexTurns) {
		rw.dropEngineBindings[agentproto.EngineCodex] = true
	}
}

func (s *Service) commitMultiEngineRewindState(ctx context.Context, sess agentproto.Session, keptTurns []agentproto.HydrateTurn, rw *multiEngineRewindState) (agentproto.HydrateResult, error) {
	// Determine the engine at the new timeline tip after rewind.
	lastKeptEngine := ""
	for i := len(keptTurns) - 1; i >= 0; i-- {
		if eng := rw.engineByTurnID[strings.TrimSpace(keptTurns[i].TurnID)]; eng != "" {
			lastKeptEngine = eng
			break
		}
	}
	nextActiveEngine := sess.EffectiveEngine()
	if lastKeptEngine != "" && rw.keptTurnsByEngine[nextActiveEngine] == 0 {
		nextActiveEngine = lastKeptEngine
	}
	targetEngine := sess.EffectiveUserSelectionEngine()
	activeEngineDropped := rw.dropEngineBindings[nextActiveEngine] || rw.dropEngineBindings[targetEngine]
	var rewindDigest string
	if activeEngineDropped && len(keptTurns) > 0 {
		rewindDigest = BuildPortableHistoryHandoff(
			"rewind_history",
			sess.ID,
			keptTurns,
			HandoffBudgetInput{
				TokenCap:           ResolveHandoffTokenCap(),
				ModelContextWindow: s.resolveSessionModelContextWindow(sess.ID),
			},
		)
	}

	updated, snap, _, err := s.store.UpdateSessionAny(sess.ID, true, func(st *agentproto.Session) bool {
		if len(rw.dropEngineBindings) > 0 {
			filtered := make([]agentproto.ProviderThreadBinding, 0, len(st.ProviderThreads))
			for _, pt := range st.ProviderThreads {
				ptEng := agentproto.EngineForProfile(agentproto.ExecutionProfile{
					Driver:             pt.Driver,
					ProviderInstanceID: pt.ProviderInstanceID,
					ServerID:           pt.ServerID,
				})
				if rw.dropEngineBindings[ptEng] {
					if rw.keptTurnsByEngine[ptEng] > 0 {
						// Keep an unbound provenance marker so hydrateMultiEngineSession still
						// merges this engine's retained turns while next turn opens a fresh thread.
						pt.NativeThreadID = ""
						filtered = append(filtered, pt)
					}
					continue
				}
				filtered = append(filtered, pt)
			}
			st.ProviderThreads = filtered
			activeFound := false
			for _, pt := range filtered {
				if pt.Ref == st.ActiveThreadRef && pt.NativeThreadID != "" {
					activeFound = true
					break
				}
			}
			if !activeFound {
				st.ActiveThreadRef = ""
				for i := len(filtered) - 1; i >= 0; i-- {
					if filtered[i].NativeThreadID != "" {
						st.ActiveThreadRef = filtered[i].Ref
						break
					}
				}
			}
		}
		if nextActiveEngine != "" && nextActiveEngine != st.EffectiveEngine() {
			latest := st.EffectiveUserSelection()
			latestEngine := agentproto.EngineForProfile(latest)
			if latestEngine != nextActiveEngine {
				desired := latest.Clone()
				st.PendingSelection = &desired
			}
			if latestEngine != nextActiveEngine || st.PendingSelection != nil {
				drv, inst := agentproto.DriverAndInstanceForEngine(nextActiveEngine)
				st.UserSelection.Driver = drv
				st.UserSelection.ProviderInstanceID = inst
				st.UserSelection.Model = ""
				st.UserSelection.Effort = ""
				st.UserSelection.ServiceTier = ""
				st.UserSelection.ContextWindow = ""
				st.UserSelection.AlwaysThinking = nil
				st.UserSelection.Ultracode = false
			}
		}
		st.Status = "idle"
		st.AwaitingInput = false
		st.TurnStartedAt = nil
		st.ClearErrorState()
		st.UsageLimitRecovery = nil
		st.PendingHandoff = nil
		st.MessageCount = len(keptTurns)
		syncSideChatAfterRewind(st, keptTurns, false)
		if activeEngineDropped {
			sc := st.EnsureSideChatState()
			if strings.TrimSpace(rewindDigest) != "" {
				sc.ContextFraming = "Conversation rewound to an earlier point. Use the kept history below as context."
				sc.ContextDigest = rewindDigest
				sc.ContextDelivered = false
			} else {
				sc.ContextFraming = ""
				sc.ContextDigest = ""
				sc.ContextDelivered = false
			}
		}
		return true
	})
	if err == nil {
		s.syncSelectionMutation(sess.ID, sess, updated)
		sess = updated
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "thread_reverted",
		SessionID: sess.ID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})
	return s.hydrateSessionFresh(ctx, sess.ID)
}
