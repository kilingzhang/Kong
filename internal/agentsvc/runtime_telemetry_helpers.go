//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"maps"
	"slices"
	"time"
)

// resetRuntimeMapsForSession drops transient runtime, stream, and prompt-sample state
// for one session after its provider turn is aborted. Other sessions keep their state.
func (s *Service) resetRuntimeMapsForSession(sessionID string) {
	if sessionID == "" {
		return
	}
	s.turnRT.runtimeMu.Lock()
	delete(s.turnRT.stepTimingBySession, sessionID)
	delete(s.turnRT.turnDiffBySession, sessionID)
	delete(s.turnRT.warningsBySession, sessionID)
	delete(s.turnRT.dismissedWarnBySess, sessionID)
	delete(s.turnRT.modelRerouteBySession, sessionID)
	cancelJob := s.invalidatePromptSuggestionLocked(sessionID, true)
	s.turnRT.runtimeMu.Unlock()

	s.tokens.tokenMu.Lock()
	delete(s.tokens.speedBySession, sessionID)
	s.tokens.tokenMu.Unlock()

	s.streams.itemMetaMu.Lock()
	delete(s.streams.injectedDevItemsBySess, sessionID)
	delete(s.streams.awaitingContextRestore, sessionID)
	s.streams.itemMetaMu.Unlock()

	s.clearSessionStreamState(sessionID)
	s.finishCancelPromptSample(cancelJob)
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
	defer s.rescheduleAutoArchive()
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
	copied := shown(s, sessionID, append([]agentproto.FileChangeMeta(nil), changes...))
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
	s.recovery.mu.Lock()
	defer s.recovery.mu.Unlock()
	if s.recovery.frozen {
		return
	}
	s.recovery.frozen = shuttingDown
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
	enriched := s.withPendingCounts(snap)
	s.rescheduleAutoArchiveSessions(enriched.Sessions)
	s.noteHelpersChanged(enriched.Sessions)
	if s.callbacks.onIndexChanged != nil {
		s.callbacks.onIndexChanged(enriched)
	}
	s.notifyBotsChangedSoon()
}

func (s *Service) emitEvent(ev agentproto.SessionEvent) {
	if ev.Item != nil {
		showRemoteControlPicture(ev.Item)
	}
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

type settledLiveItemEntry struct {
	turnID string
	item   agentproto.TurnItem
}

func isOpenLiveItemStatus(status string) bool {
	return status == "" || status == "running" || status == "inProgress" || status == "pending"
}

// settleOpenLiveItemsForSession emits terminal events for every non-terminal live
// stream item in sessionID's active turn before crash turn_completed fires.
func (s *Service) settleOpenLiveItemsForSession(sessionID, threadID, turnID, termStatus string) {
	if s == nil || sessionID == "" {
		return
	}
	if termStatus == "" {
		termStatus = "failed"
	}
	nowMs := time.Now().UnixMilli()

	s.streams.streamMu.Lock()
	st := s.streams.streamBySession[sessionID]
	var settled []settledLiveItemEntry
	if st != nil {
		for _, k := range st.liveOrder {
			li := st.liveItems[k]
			if li == nil {
				continue
			}
			if turnID != "" && li.turnID != "" && li.turnID != turnID {
				continue
			}
			if li.item.Kind == "user" || li.item.Kind == "compaction" || !isOpenLiveItemStatus(li.item.Status) {
				continue
			}
			li.item.Status = termStatus
			if li.item.CompletedAtMs <= 0 {
				li.item.CompletedAtMs = nowMs
			}
			for j := range li.item.Subagents {
				if isOpenLiveItemStatus(li.item.Subagents[j].Status) {
					li.item.Subagents[j].Status = termStatus
					if li.item.Subagents[j].CompletedAtMs <= 0 {
						li.item.Subagents[j].CompletedAtMs = nowMs
					}
				}
			}
			if s.streams.cmdOutput != nil {
				s.streams.cmdOutput.ClearItem(sessionID, li.item.ID)
			}
			evTurn := li.turnID
			if evTurn == "" {
				evTurn = turnID
			}
			settled = append(settled, settledLiveItemEntry{
				turnID: evTurn,
				item:   cloneTurnItem(li.item),
			})
		}
	}
	s.streams.streamMu.Unlock()

	for i := range settled {
		it := settled[i].item
		evTurn := settled[i].turnID
		durMs := s.takeThoughtDurationMs(sessionID, evTurn, it.ID)
		if durMs <= 0 && it.StartedAtMs > 0 && it.CompletedAtMs > it.StartedAtMs {
			durMs = it.CompletedAtMs - it.StartedAtMs
		}
		if it.DurationMs <= 0 && durMs > 0 {
			it.DurationMs = durMs
		}
		evType := "item_completed"
		if it.Kind == "subagent" {
			evType = "subagent_updated"
		}
		s.emitEvent(agentproto.SessionEvent{
			Type:       evType,
			SessionID:  sessionID,
			ThreadID:   threadID,
			TurnID:     evTurn,
			ItemID:     it.ID,
			Status:     termStatus,
			DurationMs: durMs,
			Item:       &it,
		})
	}
}
