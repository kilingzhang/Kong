//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

type multiEngineTurnBucket struct {
	engine           string
	bindingCreatedAt int64
	turns            []HydrateTurn
}

// hydrateMultiEngineSession merges persisted turns across every provider engine that has run
// inside sess (e.g. Codex + Claude + Antigravity + generic ACP) into a single chronological
// timeline so switching engines in-session never hides earlier turns on hydrate or restart.
func (s *Service) hydrateMultiEngineSession(ctx context.Context, sess Session, proj Project) (HydrateResult, error) {
	s.FlushSession(sess.ID)
	sess.PendingCount = s.pendingCountForSession(sess.ID)
	s.applySessionBackgroundState(&sess, s.backgroundTaskStateForSession(sess.ID))

	res := HydrateResult{
		Session:         sess,
		ActiveTurnID:    s.activeTurn(sess.ID),
		PendingRequests: s.PendingRequests(sess.ID),
		AnsweredInputs:  s.answeredInputsForSession(sess.ID),
		QueuedTurns:     s.QueuedTurns(sess.ID),
		TokenUsage:      s.tokenUsageForSession(sess.ID),
		Goal:            cloneGoal(sess.Schedulers.Goal),
		LastSeq:         s.SessionLastSeq(sess.ID),
	}

	buckets, tokenFallback, diffFallback := s.loadMultiEngineTurnBuckets(ctx, sess, proj, true)
	turns := mergeChronologicalMultiEngineTurns(buckets)
	turns, res.ActiveTurnID = s.overlayLiveStreamOnHydrate(sess.ID, res.ActiveTurnID, turns)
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
	if res.Session.EffectiveEngine() == EngineAntigravity {
		agyThreadID := res.Session.NativeThreadIDForEngine(EngineAntigravity)
		res.TokenUsage = s.healAntigravityHydratedTokenUsage(res.Session, agyThreadID, res.TokenUsage)
	}
	res.TurnDiff = firstNonEmptyString(s.sessionTurnDiff(sess.ID), diffFallback)
	res.Session.PendingCount = s.pendingCountForSession(sess.ID)
	s.applySessionBackgroundState(&res.Session, s.backgroundTaskStateForSession(sess.ID))
	res.PendingRequests = s.PendingRequests(sess.ID)
	res.AnsweredInputs = s.answeredInputsForSession(sess.ID)
	res.QueuedTurns = s.QueuedTurns(sess.ID)
	res.Warnings = s.sessionWarnings(sess.ID)
	res.ModelReroute = s.sessionModelReroute(sess.ID)
	res.LastSeq = s.SessionLastSeq(sess.ID)
	if res.ActiveTurnID == "" && res.Session.Status == "idle" && len(res.QueuedTurns) == 0 && !res.Session.IsCreation() {
		if ps := s.promptSuggestionForSession(sess.ID); ps != nil {
			if len(res.Turns) == 0 || res.Turns[len(res.Turns)-1].TurnID == ps.TurnID {
				res.PromptSuggestion = ps
			}
		}
	}

	trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	return res, nil
}

func (s *Service) loadMultiEngineTurnBuckets(
	ctx context.Context,
	sess Session,
	proj Project,
	allowSpawnCodex bool,
) ([]multiEngineTurnBucket, *TokenUsageSnapshot, string) {
	engines := sess.DistinctProviderEngines()
	if len(engines) == 0 {
		engines = []string{sess.EffectiveEngine()}
	}

	bindingCreatedByEngine := make(map[string]int64, len(sess.ProviderThreads))
	for _, pt := range sess.ProviderThreads {
		eng := EngineForProfile(ExecutionProfile{
			Driver:             pt.Driver,
			ProviderInstanceID: pt.ProviderInstanceID,
			ServerID:           pt.ServerID,
		})
		if prev, ok := bindingCreatedByEngine[eng]; !ok || (pt.CreatedAt > 0 && (prev == 0 || pt.CreatedAt < prev)) {
			bindingCreatedByEngine[eng] = pt.CreatedAt
		}
	}

	activeEngine := sess.EffectiveEngine()
	var (
		buckets       []multiEngineTurnBucket
		tokenFallback *TokenUsageSnapshot
		diffFallback  string
		loadedACP     bool
	)
	recordFallback := func(eng string, usage *TokenUsageSnapshot, diff string) {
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

	for _, eng := range engines {
		switch {
		case eng == EngineAntigravity:
			turns, usage, diff := s.loadAntigravityTurnsForMultiEngine(sess)
			recordFallback(eng, usage, diff)
			if len(turns) > 0 {
				buckets = append(buckets, multiEngineTurnBucket{
					engine:           eng,
					bindingCreatedAt: bindingCreatedByEngine[eng],
					turns:            turns,
				})
			}

		case eng == EngineClaude:
			turns, usage, diff := s.loadClaudeTurnsForMultiEngine(sess)
			recordFallback(eng, usage, diff)
			if len(turns) > 0 {
				buckets = append(buckets, multiEngineTurnBucket{
					engine:           eng,
					bindingCreatedAt: bindingCreatedByEngine[eng],
					turns:            turns,
				})
			}

		case isNonAntigravityACPEngine(eng):
			if loadedACP {
				continue
			}
			loadedACP = true
			hist := s.loadACPSessionData(sess.ID)
			recordFallback(eng, hist.TokenUsage, hist.TurnDiff)
			if len(hist.Turns) > 0 {
				turns := make([]HydrateTurn, len(hist.Turns))
				for i, t := range hist.Turns {
					turns[i] = cloneTurnForBudget(t)
				}
				buckets = append(buckets, multiEngineTurnBucket{
					engine:           eng,
					bindingCreatedAt: bindingCreatedByEngine[eng],
					turns:            turns,
				})
			}

		case eng == EngineCodex:
			turns := s.loadCodexTurnsBestEffort(ctx, sess, proj, allowSpawnCodex)
			if len(turns) > 0 {
				buckets = append(buckets, multiEngineTurnBucket{
					engine:           eng,
					bindingCreatedAt: bindingCreatedByEngine[eng],
					turns:            turns,
				})
			}
		}
	}
	return buckets, tokenFallback, diffFallback
}

func (s *Service) loadAntigravityTurnsForMultiEngine(sess Session) ([]HydrateTurn, *TokenUsageSnapshot, string) {
	hist := s.loadRawAntigravitySessionData(sess.ID)
	threadID := firstNonEmptyString(sess.NativeThreadIDForEngine(EngineAntigravity), hist.ThreadID)
	if len(hist.Turns) == 0 && threadID != "" && sess.Status != "running" && !s.hasActiveAntigravityTurn(sess.ID) {
		if imported := s.hydrateExternalAntigravityTranscript(threadID, hist.ExternalAppDataDir); len(imported) > 0 {
			hist.Turns = imported
			hist.ThreadID = threadID
			s.saveAntigravitySessionData(sess.ID, hist)
		}
	}
	if deduped, changed := dedupeAntigravityTranscriptShadowTurns(hist.Turns, threadID); changed {
		hist.Turns = deduped
		s.saveAntigravitySessionData(sess.ID, hist)
	}
	turns := make([]HydrateTurn, len(hist.Turns))
	for i, t := range hist.Turns {
		turns[i] = cloneTurnForBudget(t)
	}
	s.overlayAntigravityDetachedToolOutputs(threadID, turns)
	return turns, hist.TokenUsage, hist.TurnDiff
}

func (s *Service) loadClaudeTurnsForMultiEngine(sess Session) ([]HydrateTurn, *TokenUsageSnapshot, string) {
	hist := s.loadClaudeSessionData(sess.ID)
	effThreadID := firstNonEmptyString(sess.NativeThreadIDForEngine(EngineClaude), hist.ThreadID)
	turns := make([]HydrateTurn, len(hist.Turns))
	for i, t := range hist.Turns {
		turns[i] = cloneTurnForBudget(t)
	}
	if len(turns) == 0 && effThreadID != "" {
		cfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
		if nativeTurns, _ := ReadClaudeTranscriptTurns(cfgDir, effThreadID); len(nativeTurns) > 0 {
			turns = nativeTurns
		}
	}
	return turns, hist.TokenUsage, hist.TurnDiff
}

func (s *Service) loadCodexTurnsBestEffort(ctx context.Context, sess Session, proj Project, allowSpawn bool) []HydrateTurn {
	threadID := sess.NativeThreadIDForEngine(EngineCodex)
	if threadID == "" {
		return nil
	}
	proc, _, ok := s.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		if !allowSpawn {
			return nil
		}
		var err error
		proc, _, err = s.ensureProcess(ctx)
		if err != nil || proc == nil || proc.Client == nil {
			return nil
		}
	}

	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	profile := s.ProtocolProfile()
	var (
		rawTurns    []protocol.Turn
		rolloutPath string
		historyMode protocol.ThreadHistoryMode
		ephemeral   bool
		preview     string
	)
	readParams := protocol.ThreadReadParams{ThreadID: threadID}
	if !profile.UsePaginatedHydration {
		readParams.IncludeTurns = protocol.Ptr(true)
	}
	readResp, err := proc.Client.Thread.Read(rpcCtx, readParams)
	if err != nil && !s.isThreadLoaded(threadID) {
		sandbox, _, approval := protocolSandboxConfig(sess.RuntimeMode)
		resumeParams := protocol.ThreadResumeParams{
			ThreadID:       threadID,
			Cwd:            protocol.Ptr(proj.RootPath),
			ApprovalPolicy: &approval,
			Sandbox:        &sandbox,
		}
		if profile.UsePaginatedHydration {
			resumeParams.ExcludeTurns = protocol.Ptr(true)
		}
		if sess.EffectiveEngine() == EngineCodex {
			if sess.UserSelection.Model != "" {
				resumeParams.Model = protocol.Ptr(sess.UserSelection.Model)
			}
			if cfg := codexResumeEffortConfig(sess.UserSelection.Effort); len(cfg) > 0 {
				resumeParams.Config = cfg
			}
		}
		if resumeResp, rErr := proc.Client.Thread.Resume(rpcCtx, resumeParams); rErr == nil {
			s.markThreadLoaded(resumeResp.Thread.ID)
			rawTurns = resumeResp.Thread.Turns
			historyMode = resumeResp.Thread.HistoryMode
			ephemeral = resumeResp.Thread.Ephemeral
			preview = resumeResp.Thread.Preview
			if resumeResp.Thread.Path != nil {
				rolloutPath = *resumeResp.Thread.Path
				recordCodexRolloutPath(threadID, rolloutPath)
			}
			err = nil
		}
	} else if err == nil {
		rawTurns = readResp.Thread.Turns
		historyMode = readResp.Thread.HistoryMode
		ephemeral = readResp.Thread.Ephemeral
		preview = readResp.Thread.Preview
		if readResp.Thread.Path != nil {
			rolloutPath = *readResp.Thread.Path
			recordCodexRolloutPath(threadID, rolloutPath)
		}
	}
	if err != nil {
		return nil
	}
	if len(rawTurns) == 0 && profile.UsePaginatedHydration {
		switch {
		case !ephemeral && historyMode == protocol.ThreadHistoryModePaginated:
			rawTurns, _, _ = s.hydratePaginatedTurnsWithPrev(rpcCtx, proc, threadID)
		case ephemeral || (historyMode == protocol.ThreadHistoryModeLegacy && (strings.TrimSpace(preview) != "" || rolloutPath != "")):
			if fullResp, fErr := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{
				ThreadID:     threadID,
				IncludeTurns: protocol.Ptr(true),
			}); fErr == nil {
				rawTurns = fullResp.Thread.Turns
				if fullResp.Thread.Path != nil {
					rolloutPath = *fullResp.Thread.Path
					recordCodexRolloutPath(threadID, rolloutPath)
				}
			}
		}
	}
	if len(rawTurns) == 0 {
		return nil
	}
	turns := convertTurns(rawTurns)
	s.enrichHydratedTurns(sess.ID, threadID, rawTurns, turns)
	s.overlayHydratedTurnMeta(sess.ID, rawTurns, turns)
	s.foldHydratedSubagentItemsWithRollout(sess, rolloutPath, rawTurns, turns)
	hydrateCompactionItemsFromRollout(rolloutPath, turns)
	if sess.EffectiveEngine() == EngineCodex {
		s.hydrateTokenUsageFromRollout(sess.ID, rolloutPath)
	}
	return turns
}

type chronologicalTurnEntry struct {
	turn        HydrateTurn
	sortTsMs    int64
	bucketOrder int
	turnOrder   int
}

func turnChronologicalTimestampMs(t HydrateTurn, bindingFallbackMs int64) int64 {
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

func mergeChronologicalMultiEngineTurns(buckets []multiEngineTurnBucket) []HydrateTurn {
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
	out := make([]HydrateTurn, len(entries))
	for i, e := range entries {
		out[i] = e.turn
	}
	return out
}

// collectSessionTurnsForHandoff gathers prior conversation turns across engines for budgeted
// cross-agent context handoff. When returningToExisting is true and the target engine already
// saw earlier turns, only turns strictly after the target engine's latest turn are returned
// (matching T3 Code's delta_since_target_last_seen strategy).
func (s *Service) collectSessionTurnsForHandoff(
	ctx context.Context,
	sess Session,
	proj Project,
	targetEngine string,
	returningToExisting bool,
) (turns []HydrateTurn, strategy string) {
	buckets, _, _ := s.loadMultiEngineTurnBuckets(ctx, sess, proj, false)
	allTurns := mergeChronologicalMultiEngineTurns(buckets)
	allTurns, _ = s.overlayLiveStreamOnHydrate(sess.ID, "", allTurns)
	if len(allTurns) == 0 {
		return nil, "full_thread_summary"
	}

	if returningToExisting {
		normTarget := NormalizeEngine(targetEngine)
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
			var delta []HydrateTurn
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

func (s *Service) loadSingleHydratedTurnMultiEngine(
	ctx context.Context,
	sess Session,
	proj Project,
	cleanTurnID string,
	cleanItemID string,
) (HydrateTurn, bool, error) {
	buckets, _, _ := s.loadMultiEngineTurnBuckets(ctx, sess, proj, true)
	turns := mergeChronologicalMultiEngineTurns(buckets)
	turns, _ = s.overlayLiveStreamOnHydrate(sess.ID, "", turns)
	stripConversationContextFromTurns(turns, sess)
	for _, t := range turns {
		if cleanTurnID != "" && t.TurnID != cleanTurnID {
			continue
		}
		if cleanItemID == "" {
			return t, true, nil
		}
		for _, it := range t.Items {
			if it.ID == cleanItemID {
				return t, true, nil
			}
		}
	}
	return HydrateTurn{}, false, nil
}

// rollbackMultiEngineSession rolls back the last numTurns chronological turns across EVERY engine
// represented in a multi-engine session.
func (s *Service) rollbackMultiEngineSession(ctx context.Context, sess Session, proj Project, numTurns uint32) (HydrateResult, error) {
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
func (s *Service) revertMultiEngineSession(ctx context.Context, sess Session, proj Project, beforeTurnID string) (HydrateResult, error) {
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
		return HydrateResult{}, errors.New("turn not found in multi-engine session history")
	}
	return s.applyMultiEngineRewind(ctx, sess, proj, allTurns, cutIdx)
}

func (s *Service) applyMultiEngineRewind(ctx context.Context, sess Session, proj Project, allTurns []HydrateTurn, cutIdx int) (HydrateResult, error) {
	_ = s.interruptAntigravityTurn(ctx, sess)
	s.closeLiveProviderSession(sess.ID)
	s.firstMessages.invalidate(sess.ID)
	s.cancelPendingRequestsForSession(sess.ID, "cancelled")
	s.clearActiveTurn(sess.ID)
	s.clearSessionRuntimeMeta(sess.ID)
	s.clearSessionTurnDiff(sess.ID)
	s.invalidatePromptSuggestion(sess.ID)
	s.clearSessionStreamState(sess.ID)

	keptTurns := allTurns[:cutIdx]
	droppedTurns := allTurns[cutIdx:]
	droppedTurnIDs := make(map[string]bool, len(droppedTurns))
	var cutTsMs int64
	for i, t := range droppedTurns {
		if tid := strings.TrimSpace(t.TurnID); tid != "" {
			droppedTurnIDs[tid] = true
		}
		if i == 0 {
			cutTsMs = turnChronologicalTimestampMs(t, 0)
		}
	}

	dropEngineBindings := make(map[string]bool)
	keptTurnsByEngine := make(map[string]int)
	engineByTurnID := make(map[string]string, len(allTurns))
	engines := sess.DistinctProviderEngines()
	trimmedACP := false

	for _, eng := range engines {
		switch {
		case eng == EngineAntigravity:
			hist := s.loadRawAntigravitySessionData(sess.ID)
			kept := make([]HydrateTurn, 0, len(hist.Turns))
			droppedAny := false
			for _, t := range hist.Turns {
				ts := turnChronologicalTimestampMs(t, 0)
				if droppedTurnIDs[strings.TrimSpace(t.TurnID)] || (cutTsMs > 0 && ts >= cutTsMs) {
					droppedAny = true
					continue
				}
				kept = append(kept, t)
				engineByTurnID[strings.TrimSpace(t.TurnID)] = EngineAntigravity
			}
			keptTurnsByEngine[EngineAntigravity] = len(kept)
			if droppedAny {
				oldAgyTID := sess.NativeThreadIDForEngine(EngineAntigravity)
				hist.Turns = kept
				hist.ThreadID = ""
				hist.TurnDiff = ""
				if len(kept) == 0 {
					hist.TokenUsage = nil
				}
				s.saveAntigravitySessionData(sess.ID, hist)
				dropEngineBindings[EngineAntigravity] = true
				if oldAgyTID != "" {
					var cancels []context.CancelFunc
					s.agyRuntimeMu.Lock()
					curClient := s.antigravityClientForThreadLocked(oldAgyTID)
					delete(s.agyLoadedSessions, oldAgyTID)
					for _, ref := range s.agyDetachedTools[oldAgyTID] {
						if ref != nil && ref.tailCancel != nil {
							cancels = append(cancels, ref.tailCancel)
						}
					}
					delete(s.agyDetachedTools, oldAgyTID)
					s.agyRuntimeMu.Unlock()
					for _, cancel := range cancels {
						cancel()
					}
					if curClient != nil {
						closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
						_ = curClient.SessionClose(closeCtx, oldAgyTID)
						cancel()
					}
				}
			}

		case eng == EngineClaude:
			hist := s.loadClaudeSessionData(sess.ID)
			kept := make([]HydrateTurn, 0, len(hist.Turns))
			droppedAny := false
			for _, t := range hist.Turns {
				ts := turnChronologicalTimestampMs(t, 0)
				if droppedTurnIDs[strings.TrimSpace(t.TurnID)] || (cutTsMs > 0 && ts >= cutTsMs) {
					droppedAny = true
					continue
				}
				kept = append(kept, t)
				engineByTurnID[strings.TrimSpace(t.TurnID)] = EngineClaude
			}
			keptTurnsByEngine[EngineClaude] = len(kept)
			if droppedAny {
				hist.Turns = kept
				hist.TurnDiff = ""
				if len(kept) == 0 {
					if strings.TrimSpace(hist.ForkHeadUUID) != "" && sess.NativeThreadIDForEngine(EngineClaude) != "" {
						hist.ResumeSessionAt = strings.TrimSpace(hist.ForkHeadUUID)
					} else {
						hist.ThreadID = ""
						hist.ResumeSessionAt = ""
						hist.TokenUsage = nil
						dropEngineBindings[EngineClaude] = true
					}
				} else if claudeTID := sess.NativeThreadIDForEngine(EngineClaude); claudeTID != "" {
					cfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
					if resumeAt := ResolveClaudeResumeSessionAt(cfgDir, claudeTID, len(kept)); resumeAt != "" {
						hist.ResumeSessionAt = resumeAt
					} else {
						hist.ThreadID = ""
						hist.ResumeSessionAt = ""
						dropEngineBindings[EngineClaude] = true
					}
				}
				s.saveClaudeSessionData(sess.ID, hist)
			}

		case isNonAntigravityACPEngine(eng):
			if trimmedACP {
				continue
			}
			trimmedACP = true
			hist := s.loadACPSessionData(sess.ID)
			kept := make([]HydrateTurn, 0, len(hist.Turns))
			droppedAny := false
			for _, t := range hist.Turns {
				ts := turnChronologicalTimestampMs(t, 0)
				if droppedTurnIDs[strings.TrimSpace(t.TurnID)] || (cutTsMs > 0 && ts >= cutTsMs) {
					droppedAny = true
					continue
				}
				kept = append(kept, t)
				engineByTurnID[strings.TrimSpace(t.TurnID)] = eng
			}
			keptTurnsByEngine[eng] = len(kept)
			if droppedAny {
				hist.Turns = kept
				hist.ThreadID = ""
				hist.TurnDiff = ""
				if len(kept) == 0 {
					hist.TokenUsage = nil
				}
				s.saveACPSessionData(sess.ID, hist)
				for _, e2 := range engines {
					if isNonAntigravityACPEngine(e2) {
						dropEngineBindings[e2] = true
					}
				}
			}

		case eng == EngineCodex:
			codexTID := sess.NativeThreadIDForEngine(EngineCodex)
			if codexTID == "" {
				continue
			}
			codexTurns := s.loadCodexTurnsBestEffort(ctx, sess, proj, false)
			firstDroppedCodexTurn := ""
			droppedCodexCount := uint32(0)
			keptCodex := 0
			for _, t := range codexTurns {
				ts := turnChronologicalTimestampMs(t, 0)
				if droppedTurnIDs[strings.TrimSpace(t.TurnID)] || (cutTsMs > 0 && ts >= cutTsMs) {
					if firstDroppedCodexTurn == "" {
						firstDroppedCodexTurn = strings.TrimSpace(t.TurnID)
					}
					droppedCodexCount++
				} else {
					keptCodex++
					engineByTurnID[strings.TrimSpace(t.TurnID)] = EngineCodex
				}
			}
			keptTurnsByEngine[EngineCodex] = keptCodex
			if droppedCodexCount > 0 {
				revertedNative := false
				if proc, _, ok := s.currentProc(); ok && proc != nil && proc.Client != nil {
					rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
					if s.ProtocolProfile().UseThreadRevert && firstDroppedCodexTurn != "" {
						if revResp, rErr := proc.Client.Thread.Revert(rpcCtx, protocol.ThreadRevertParams{
							ThreadID:     codexTID,
							BeforeTurnID: firstDroppedCodexTurn,
						}); rErr == nil {
							s.markThreadLoaded(revResp.Thread.ID)
							revertedNative = true
						}
					} else if rbResp, rbErr := proc.Client.Thread.Rollback(rpcCtx, protocol.ThreadRollbackParams{
						ThreadID: codexTID,
						NumTurns: droppedCodexCount,
					}); rbErr == nil {
						s.markThreadLoaded(rbResp.Thread.ID)
						revertedNative = true
					}
					cancel()
				}
				if !revertedNative || int(droppedCodexCount) >= len(codexTurns) {
					s.unmarkThreadLoaded(codexTID)
					dropEngineBindings[EngineCodex] = true
				}
			}
		}
	}

	s.prunePersistedSchedulerEvents(sess.ID, droppedTurnIDs, cutTsMs)

	// Determine the engine at the new timeline tip after rewind.
	lastKeptEngine := ""
	for i := len(keptTurns) - 1; i >= 0; i-- {
		if eng := engineByTurnID[strings.TrimSpace(keptTurns[i].TurnID)]; eng != "" {
			lastKeptEngine = eng
			break
		}
	}
	nextActiveEngine := sess.EffectiveEngine()
	if lastKeptEngine != "" && keptTurnsByEngine[nextActiveEngine] == 0 {
		nextActiveEngine = lastKeptEngine
	}
	activeEngineDropped := dropEngineBindings[nextActiveEngine]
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

	updated, snap, _, err := s.store.UpdateSessionAny(sess.ID, true, func(st *Session) bool {
		if len(dropEngineBindings) > 0 {
			filtered := make([]ProviderThreadBinding, 0, len(st.ProviderThreads))
			for _, pt := range st.ProviderThreads {
				ptEng := EngineForProfile(ExecutionProfile{
					Driver:             pt.Driver,
					ProviderInstanceID: pt.ProviderInstanceID,
					ServerID:           pt.ServerID,
				})
				if dropEngineBindings[ptEng] {
					if keptTurnsByEngine[ptEng] > 0 {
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
			drv, inst := DriverAndInstanceForEngine(nextActiveEngine)
			st.UserSelection.Driver = drv
			st.UserSelection.ProviderInstanceID = inst
			st.UserSelection.Model = ""
			st.UserSelection.Effort = ""
			st.UserSelection.ServiceTier = ""
		}
		st.Status = "idle"
		st.TurnStartedAt = nil
		st.LastError = ""
		st.PendingHandoff = nil
		st.MessageCount = len(keptTurns)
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
		sess = updated
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
	s.emitEvent(SessionEvent{
		Type:      "thread_reverted",
		SessionID: sess.ID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})
	return s.HydrateSession(ctx, sess.ID)
}
