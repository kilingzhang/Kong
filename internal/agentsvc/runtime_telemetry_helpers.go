//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package agentsvc

import (
	"encoding/json"
	"kong/internal/agentproto"
	"maps"
	"slices"
	"time"
)

func (s *Service) resetAllRuntimeMaps() {
	s.turnRT.runtimeMu.Lock()
	s.turnRT.activeTurnBySession = make(map[string]string)
	s.turnRT.startingTurnBySession = make(map[string]*pendingTurnStart)
	s.turnRT.turnStartedAt = make(map[turnKey]time.Time)
	s.turnRT.thoughtStartedAt = make(map[itemKey]time.Time)
	s.turnRT.liveFileChanges = make(map[itemKey][]agentproto.FileChangeMeta)
	s.turnRT.runningCompactions = make(map[turnKey][]string)
	s.turnRT.stepTimingBySession = make(map[string]*stepTimingState)
	s.turnRT.turnDiffBySession = make(map[string]string)
	s.turnRT.warningsBySession = make(map[string][]string)
	s.turnRT.dismissedWarnBySess = make(map[string]map[string]bool)
	s.turnRT.modelRerouteBySession = make(map[string]string)
	cancelJobs := s.takeAllPromptSamplesLocked(true)
	s.turnRT.runtimeMu.Unlock()
	s.tokens.tokenMu.Lock()
	s.tokens.speedBySession = make(map[string]*sessionSpeedTracker)
	s.tokens.tokenMu.Unlock()
	s.streams.itemMetaMu.Lock()
	s.streams.injectedDevItemsBySess = make(map[string][]json.RawMessage)
	s.streams.awaitingContextRestore = make(map[string]bool)
	s.streams.itemMetaMu.Unlock()
	s.resetAllStreamState()
	s.finishCancelPromptSamples(cancelJobs)
}

// itemStartsAtResponseEnd reports whether an item is created the moment the
// model response that requested it finishes streaming. Tool outputs are
// excluded on purpose: they appear after the tool has already run, so treating
// their start as the response end would count execution time as decode time.
func itemStartsAtResponseEnd(kind string) bool {
	switch kind {
	case "command", "file_change", "mcp_tool", "web_search", "collab", "image_gen", "sleep":
		return true
	default:
		return false
	}
}

// seedTokenUsageIfAbsent populates the in-memory token usage map from persisted session
// history on hydrate so subsequent turns preserve prior context window & cumulative totals.
func (s *Service) seedTokenUsageIfAbsent(sessionID string, usage *agentproto.TokenUsageSnapshot) {
	if sessionID == "" || usage == nil {
		return
	}
	s.tokens.tokenMu.Lock()
	defer s.tokens.tokenMu.Unlock()
	if s.tokens.tokenUsageBySession == nil {
		s.tokens.tokenUsageBySession = make(map[string]agentproto.TokenUsageSnapshot)
	}
	if _, exists := s.tokens.tokenUsageBySession[sessionID]; !exists {
		s.tokens.tokenUsageBySession[sessionID] = *cloneTokenUsage(usage)
	}
}

func (s *Service) activeTurn(sessionID string) string {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	return s.turnRT.activeTurnBySession[sessionID]
}

func (s *Service) clearActiveTurn(sessionID string) string {
	s.turnRT.runtimeMu.Lock()
	tid := s.turnRT.activeTurnBySession[sessionID]
	delete(s.turnRT.activeTurnBySession, sessionID)
	delete(s.turnRT.startingTurnBySession, sessionID)
	for tk := range s.turnRT.turnStartedAt {
		if tk.sessionID == sessionID {
			delete(s.turnRT.turnStartedAt, tk)
		}
	}
	for ik := range s.turnRT.thoughtStartedAt {
		if ik.sessionID == sessionID {
			delete(s.turnRT.thoughtStartedAt, ik)
		}
	}
	for ik := range s.turnRT.liveFileChanges {
		if ik.sessionID == sessionID {
			delete(s.turnRT.liveFileChanges, ik)
		}
	}
	for tk := range s.turnRT.runningCompactions {
		if tk.sessionID == sessionID {
			delete(s.turnRT.runningCompactions, tk)
		}
	}
	cancelJob := s.invalidatePromptSuggestionLocked(sessionID, true)
	idle := len(s.turnRT.activeTurnBySession) == 0 && len(s.turnRT.startingTurnBySession) == 0
	s.turnRT.runtimeMu.Unlock()
	s.recordClearedResourceTurn(sessionID, tid)
	s.finishCancelPromptSample(cancelJob)
	if idle {
		s.maybeRecycleDeferredDaemonAsync()
	}
	return tid
}

func (s *Service) setLiveFileChanges(sessionID, turnID, itemID string, changes []agentproto.FileChangeMeta) {
	if sessionID == "" || itemID == "" || len(changes) == 0 {
		return
	}
	copied := append([]agentproto.FileChangeMeta(nil), changes...)
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.liveFileChanges == nil {
		s.turnRT.liveFileChanges = make(map[itemKey][]agentproto.FileChangeMeta)
	}
	s.turnRT.liveFileChanges[itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID}] = copied
	s.turnRT.runtimeMu.Unlock()
}

func (s *Service) lookupLiveFileChanges(sessionID, turnID, itemID string) []agentproto.FileChangeMeta {
	if sessionID == "" || itemID == "" {
		return nil
	}
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	if ch := s.turnRT.liveFileChanges[itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID}]; len(ch) > 0 {
		return append([]agentproto.FileChangeMeta(nil), ch...)
	}
	for ik, ch := range s.turnRT.liveFileChanges {
		if ik.sessionID == sessionID && ik.itemID == itemID && len(ch) > 0 {
			return append([]agentproto.FileChangeMeta(nil), ch...)
		}
	}
	return nil
}

func (s *Service) deleteLiveFileChanges(sessionID, turnID, itemID string) {
	if sessionID == "" || itemID == "" {
		return
	}
	s.turnRT.runtimeMu.Lock()
	if turnID != "" {
		delete(s.turnRT.liveFileChanges, itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID})
	} else {
		for ik := range s.turnRT.liveFileChanges {
			if ik.sessionID == sessionID && ik.itemID == itemID {
				delete(s.turnRT.liveFileChanges, ik)
			}
		}
	}
	s.turnRT.runtimeMu.Unlock()
}

func (s *Service) markThoughtStarted(sessionID, turnID, itemID string) {
	s.turnRT.runtimeMu.Lock()
	k := itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID}
	if _, exists := s.turnRT.thoughtStartedAt[k]; !exists {
		s.turnRT.thoughtStartedAt[k] = time.Now()
	}
	s.turnRT.runtimeMu.Unlock()
}

func (s *Service) takeThoughtDurationMs(sessionID, turnID, itemID string) int64 {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	k := itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID}
	started, ok := s.turnRT.thoughtStartedAt[k]
	delete(s.turnRT.thoughtStartedAt, k)
	if !ok {
		return 0
	}
	if ms := time.Since(started).Milliseconds(); ms > 0 {
		return ms
	}
	return 1
}

// checkpointBackgroundWork records only session membership. Task counts, stalls, and
// wakeup timers belong to the live process. Serialize sampling with the write so an
// older event cannot overwrite a newer transition. Freeze before provider teardown.
func (s *Service) checkpointBackgroundWork(shuttingDown bool) {
	if s.db == nil {
		return
	}
	s.bgSearch.backgroundRecoveryMu.Lock()
	defer s.bgSearch.backgroundRecoveryMu.Unlock()
	if s.bgSearch.backgroundRecoveryFrozen {
		return
	}
	s.bgSearch.backgroundRecoveryFrozen = shuttingDown
	states := s.backgroundTaskStatesBySession()
	if err := s.store.setBackgroundSessionIDs(slices.Sorted(maps.Keys(states))); err != nil {
		s.diagEvent("agent", "background_recovery.persist_failed", map[string]any{"error": err.Error()})
	}
}

func (s *Service) notifyBackgroundWorkChanged() {
	s.checkpointBackgroundWork(false)
	s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
}

func (s *Service) notifyIndexChanged(snap agentproto.IndexSnapshot) {
	if s.callbacks.onIndexChanged != nil {
		s.callbacks.onIndexChanged(s.withPendingCounts(snap))
	}
}

func (s *Service) emitEvent(ev agentproto.SessionEvent) {
	if s.batcher != nil {
		s.batcher.EmitOrdered(ev)
		return
	}
	s.deliverSessionEvent(ev)
}

// diagEvent records a low-noise diagnostic record. It is a no-op unless a Diag
// sink is configured, so callers may invoke it freely from event handlers.
func (s *Service) diagEvent(category, event string, fields map[string]any) {
	if s == nil || s.diag == nil {
		return
	}
	s.diag(category, event, fields)
}

// diagTurnItemStats summarizes one turn's items without exposing any text: item
// kinds, whether a final assistant answer exists, and that answer's byte length.
// It also returns the last item kind so a missing answer is easy to spot.
func diagTurnItemStats(items []agentproto.TurnItem) (kinds map[string]int, hasAnswer bool, answerLen int, lastKind string) {
	kinds = make(map[string]int)
	answerLen = -1
	for i := range items {
		it := &items[i]
		kind := it.Kind
		if kind == "" {
			kind = "unknown"
		}
		kinds[kind]++
		lastKind = kind
		if kind == "assistant" && it.Phase != "commentary" {
			hasAnswer = true
			answerLen = len(it.Text)
		}
	}
	return kinds, hasAnswer, answerLen, lastKind
}

// DiagHydrateFields builds the structured diagnostic record logged after thread hydration.
func DiagHydrateFields(sess agentproto.Session, res agentproto.HydrateResult, historyMode string, ephemeral bool, rolloutPath string, elapsedMs int64) map[string]any {
	kinds := make(map[string]int)
	items := 0
	for i := range res.Turns {
		k, _, _, _ := diagTurnItemStats(res.Turns[i].Items)
		for key, v := range k {
			kinds[key] += v
		}
		items += len(res.Turns[i].Items)
	}
	fields := map[string]any{
		"session_id":   sess.ID,
		"thread_id":    sess.ActiveNativeThreadID(),
		"turns":        len(res.Turns),
		"items":        items,
		"item_kinds":   kinds,
		"active_turn":  res.ActiveTurnID,
		"status":       res.Session.Status,
		"history_mode": historyMode,
		"ephemeral":    ephemeral,
		"rollout":      rolloutPath != "",
		"truncated":    res.Truncated,
		"elapsed_ms":   elapsedMs,
	}
	if n := len(res.Turns); n > 0 {
		last := res.Turns[n-1]
		k, hasAnswer, answerLen, lastKind := diagTurnItemStats(last.Items)
		fields["last_turn_id"] = last.TurnID
		fields["last_turn_status"] = last.Status
		fields["last_turn_items"] = len(last.Items)
		fields["last_turn_item_kinds"] = k
		fields["last_turn_has_answer"] = hasAnswer
		fields["last_turn_last_kind"] = lastKind
		if hasAnswer {
			fields["last_turn_answer_len"] = answerLen
		}
	}
	return fields
}
