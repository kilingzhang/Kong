//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/redact"
	"kong/internal/usagesvc"
	"slices"
	"strings"
	"time"
)

func (s *Service) prepareAntigravityAutoResume(ctx context.Context, ts *agyActiveTurnState, stopReason string) (string, bool) {
	if ts == nil || ts.autoResumed || ts.cancelRequested.Load() || ts.inactivityTimedOut.Load() || ctx.Err() != nil {
		return "", false
	}
	if !s.resourceTurnAllowed(ts.sessionID, "") {
		return "", false
	}
	outcome := inspectAntigravityTurnOutcomeFn(ts.dbPath, ts.preStepIdx, stopReason, time.Now())
	resumePrompt := antigravityAutoResumePrompt(outcome, ts.isOutOfTurn)
	if resumePrompt == "" {
		ts.preInspectedChecked = true
		ts.preInspectedOutcome = outcome
		return "", false
	}

	if s.closed.Load() {
		ts.preInspectedChecked = true
		ts.preInspectedOutcome = outcome
		return "", false
	}

	s.agy.rt.mu.Lock()
	stillActive := s.agy.rt.activeTurns[ts.threadID] == ts
	s.agy.rt.mu.Unlock()
	if !stillActive || !s.resourceTurnAllowed(ts.sessionID, "") {
		return "", false
	}

	// Give agy's background OAuth refresh goroutine (browser.go) or transient edge fault
	// a brief window to settle before sending the single automatic continuation prompt.
	backoff := agyAutoResumeBackoff
	if backoff > 0 && outcome.Code != "UNAUTHENTICATED" {
		backoff = min(backoff, 500*time.Millisecond)
	}
	if backoff > 0 {
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", false
		case <-timer.C:
		}
	}
	if ts.cancelRequested.Load() || ts.inactivityTimedOut.Load() || ctx.Err() != nil {
		return "", false
	}

	ts.autoResumed = true
	ts.preInspectedChecked = false
	ts.preInspectedOutcome = nil
	if ts.dbPath != "" {
		if idx, idxErr := usagesvc.InspectAntigravityMaxStepIndex(ts.dbPath); idxErr == nil && idx >= 0 {
			ts.preStepIdx = idx
		}
	}
	ts.touchActivity()

	s.diagEvent("antigravity", "turn.auto_resume", map[string]any{
		"session_id":  ts.sessionID,
		"thread_id":   ts.threadID,
		"turn_id":     ts.turnID,
		"out_of_turn": ts.isOutOfTurn,
		"code":        outcome.Code,
		"reason":      redact.Line(outcome.Message),
	})
	return resumePrompt, true
}

func (s *Service) resetBrokenAntigravityThread(sessionID, oldThreadID string, client *agyACPClient, turns []agentproto.HydrateTurn) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	if oldThreadID != "" {
		s.agy.rt.mu.Lock()
		delete(s.agy.rt.loadedSessions, oldThreadID)
		s.agy.rt.mu.Unlock()
		if client != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = client.SessionClose(closeCtx, oldThreadID)
			cancel()
		}
	}
	handoffCtx := BuildPortableHistoryHandoff(
		"broken_thread_recovery",
		sessionID,
		turns,
		HandoffBudgetInput{
			TokenCap:           ResolveHandoffTokenCap(),
			ModelContextWindow: s.resolveSessionModelContextWindow(sessionID),
		},
	)
	if _, snap, _, err := s.store.UpdateSessionAny(sessionID, true, func(st *agentproto.Session) bool {
		st.ClearActiveProviderThread()
		sc := st.EnsureSideChatState()
		if strings.TrimSpace(handoffCtx) != "" {
			sc.ContextFraming = "The previous Antigravity native session could not be resumed. Continue using the conversation history below as context."
			sc.ContextDigest = handoffCtx
			sc.ContextDelivered = false
		} else {
			sc.ContextFraming = ""
			sc.ContextDigest = ""
			sc.ContextDelivered = false
		}
		return true
	}); err == nil {
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
}

func (s *Service) beginAntigravityTurnFinish(ts *agyActiveTurnState) chan struct{} {
	if ts == nil {
		return nil
	}
	finCh := make(chan struct{})
	s.agy.rt.mu.Lock()
	if s.agy.rt.activeTurns[ts.threadID] == ts {
		delete(s.agy.rt.activeTurns, ts.threadID)
	}
	if s.agy.rt.finishing == nil {
		s.agy.rt.finishing = make(map[string]chan struct{})
	}
	if prev := s.agy.rt.finishing[ts.threadID]; prev != nil {
		close(prev)
	}
	s.agy.rt.finishing[ts.threadID] = finCh
	s.agy.rt.mu.Unlock()
	return finCh
}

func (s *Service) endAntigravityTurnFinish(threadID string, finCh chan struct{}) {
	if finCh == nil {
		return
	}
	s.agy.rt.mu.Lock()
	if s.agy.rt.finishing != nil && s.agy.rt.finishing[threadID] == finCh {
		delete(s.agy.rt.finishing, threadID)
	}
	s.agy.rt.mu.Unlock()
	close(finCh)
}

func (s *Service) waitAntigravityTurnFinish(threadID string) {
	if strings.TrimSpace(threadID) == "" {
		return
	}
	for {
		s.agy.rt.mu.Lock()
		finCh := s.agy.rt.finishing[threadID]
		s.agy.rt.mu.Unlock()
		if finCh == nil {
			return
		}
		<-finCh
	}
}

func (s *Service) recordAntigravitySettledToolsLocked(threadID string, toolIDs []string) {
	if strings.TrimSpace(threadID) == "" || len(toolIDs) == 0 {
		return
	}
	if s.agy.rt.loadedSessions == nil {
		s.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	meta := s.agy.rt.loadedSessions[threadID]
	for _, id := range toolIDs {
		id = strings.TrimSpace(id)
		if id == "" || slices.Contains(meta.recentSettledToolIDs, id) {
			continue
		}
		meta.recentSettledToolIDs = append(meta.recentSettledToolIDs, id)
	}
	const maxRecentSettled = 64
	if len(meta.recentSettledToolIDs) > maxRecentSettled {
		meta.recentSettledToolIDs = append([]string(nil), meta.recentSettledToolIDs[len(meta.recentSettledToolIDs)-maxRecentSettled:]...)
	}
	s.agy.rt.loadedSessions[threadID] = meta
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func readAntigravityDBTokenUsage(dbPath string) (latest agentproto.TokenUsageSnapshot, cumulative agentproto.TokenUsageSnapshot, stepCount int, lastStepIdx int64, hasStepIdx bool, latestWasCompaction bool, ok bool) {
	if strings.TrimSpace(dbPath) == "" {
		return agentproto.TokenUsageSnapshot{}, agentproto.TokenUsageSnapshot{}, 0, -1, false, false, false
	}
	steps, err := usagesvc.LoadAntigravityConversationUsage(dbPath)
	if err != nil || len(steps) == 0 {
		return agentproto.TokenUsageSnapshot{}, agentproto.TokenUsageSnapshot{}, 0, -1, false, false, false
	}
	var lastRegular *agentproto.TokenUsageSnapshot
	var fallbackLast *agentproto.TokenUsageSnapshot
	var speed sessionSpeedTracker
	lastStepIdx = -1
	for _, u := range steps {
		uncached := max(u.Totals.UncachedInputTokens, 0) + max(u.Totals.CacheCreationTokens, 0)
		cached := max(u.Totals.CachedInputTokens, 0)
		inTok := uncached + cached
		outTok := max(u.Totals.OutputTokens, 0)
		reasonTok := min(max(u.Totals.ReasoningTokens, 0), outTok)
		callTotal := inTok + outTok
		if callTotal <= 0 {
			continue
		}
		stepCount++
		if u.HasStepIdx {
			hasStepIdx = true
			if u.StepIdx > lastStepIdx {
				lastStepIdx = u.StepIdx
			}
		}
		stepModel := normalizeSpeedModel(u.Model)
		if u.DurationNs > 0 {
			speed.recordStep(stepModel, outTok, time.Duration(u.DurationNs), u.IsCompaction || u.IsImageGen)
		} else {
			speed.resetIfModelChanged(stepModel)
		}
		cumulative.InputTokens += inTok
		cumulative.CachedInputTokens += cached
		cumulative.OutputTokens += outTok
		cumulative.ReasoningOutputTokens += reasonTok
		cumulative.TotalTokens += callTotal
		latestWasCompaction = u.IsCompaction
		snap := agentproto.TokenUsageSnapshot{
			LastTurnTotalTokens:       callTotal,
			LastInputTokens:           inTok,
			LastCachedInputTokens:     cached,
			LastOutputTokens:          outTok,
			LastReasoningOutputTokens: reasonTok,
		}
		fallbackLast = &snap
		if !u.IsCompaction && !u.IsImageGen {
			lastRegular = &snap
		}
	}
	chosen := lastRegular
	if chosen == nil {
		chosen = fallbackLast
	}
	if chosen == nil {
		return agentproto.TokenUsageSnapshot{}, agentproto.TokenUsageSnapshot{}, 0, -1, false, false, false
	}
	chosen.TokensPerSecond = speed.displayRate()
	chosen.SpeedModel = speed.model
	return *chosen, cumulative, stepCount, lastStepIdx, hasStepIdx, latestWasCompaction, true
}

func normalizeAntigravityPromptUsage(u *agyPromptUsage) (inTok, cachedTok, outTok, reasonTok, totalTok int64) {
	if u == nil {
		return 0, 0, 0, 0, 0
	}
	return NormalizePromptUsage(RawPromptUsage{
		InputTokens:       u.InputTokens,
		OutputTokens:      u.OutputTokens,
		CachedReadTokens:  u.CachedReadTokens,
		CachedWriteTokens: u.CachedWriteTokens,
		ThoughtTokens:     u.ThoughtTokens,
		TotalTokens:       u.TotalTokens,
	})
}

func (s *Service) applyAntigravityUsageUpdate(ts *agyActiveTurnState, reportedUsed, reportedSize int64) {
	if ts == nil || (reportedUsed <= 0 && reportedSize <= 0) {
		return
	}
	latest, cumulative, stepCount, lastStepIdx, hasStepIdx, latestWasCompaction, dbOK := readAntigravityDBTokenUsage(ts.dbPath)

	ts.mu.Lock()
	var dbHasNewStep bool
	if dbOK && stepCount > 0 {
		if hasStepIdx {
			dbHasNewStep = lastStepIdx > ts.lastUsageStepIdx
		} else {
			dbHasNewStep = stepCount > ts.lastUsageDBSteps
		}
		if dbHasNewStep {
			ts.lastUsageDBSteps = stepCount
			if hasStepIdx && lastStepIdx > ts.lastUsageStepIdx {
				ts.lastUsageStepIdx = lastStepIdx
			}
		}
	}
	ts.mu.Unlock()

	dbMatchesReported := dbOK && stepCount > 0 && (reportedUsed <= 0 || absInt64(latest.LastTurnTotalTokens-reportedUsed) <= max(int64(64), reportedUsed/100))

	s.tokens.tokenMu.Lock()
	prev, hasPrev := s.tokens.tokenUsageBySession[ts.sessionID]
	var ctxWin *int64
	if reportedSize > 0 {
		sz := reportedSize
		ctxWin = &sz
	} else if hasPrev && prev.ModelContextWindow != nil {
		sz := *prev.ModelContextWindow
		ctxWin = &sz
	}

	var next agentproto.TokenUsageSnapshot
	if (dbHasNewStep || dbMatchesReported) && !(latestWasCompaction && reportedUsed > 0 && !dbMatchesReported) {
		next = agentproto.TokenUsageSnapshot{
			TotalTokens:               cumulative.TotalTokens,
			InputTokens:               cumulative.InputTokens,
			CachedInputTokens:         cumulative.CachedInputTokens,
			OutputTokens:              cumulative.OutputTokens,
			ReasoningOutputTokens:     cumulative.ReasoningOutputTokens,
			LastTurnTotalTokens:       latest.LastTurnTotalTokens,
			LastInputTokens:           latest.LastInputTokens,
			LastCachedInputTokens:     latest.LastCachedInputTokens,
			LastOutputTokens:          latest.LastOutputTokens,
			LastReasoningOutputTokens: latest.LastReasoningOutputTokens,
			TokensPerSecond:           latest.TokensPerSecond,
			SpeedModel:                latest.SpeedModel,
			ModelContextWindow:        ctxWin,
		}
		if next.TokensPerSecond <= 0 {
			next.TokensPerSecond, next.SpeedModel = s.retainSessionSpeedLocked(ts.sessionID, latest.SpeedModel, prev, hasPrev)
		}
	} else {
		// ACP usage_update carries only {used, size} with no cache/output breakdown
		// (or reports freshly compacted occupancy while the DB's latest step is a compaction step).
		totalTok := max(prev.TotalTokens, reportedUsed)
		inTok := prev.InputTokens
		cachedTok := prev.CachedInputTokens
		outTok := prev.OutputTokens
		reasonTok := prev.ReasoningOutputTokens
		if dbOK && cumulative.TotalTokens > 0 {
			totalTok = max(totalTok, cumulative.TotalTokens)
			inTok = cumulative.InputTokens
			cachedTok = cumulative.CachedInputTokens
			outTok = cumulative.OutputTokens
			reasonTok = cumulative.ReasoningOutputTokens
		}
		next = agentproto.TokenUsageSnapshot{
			TotalTokens:           totalTok,
			InputTokens:           inTok,
			CachedInputTokens:     cachedTok,
			OutputTokens:          outTok,
			ReasoningOutputTokens: reasonTok,
			LastTurnTotalTokens:   reportedUsed,
			TokensPerSecond:       prev.TokensPerSecond,
			SpeedModel:            prev.SpeedModel,
			ModelContextWindow:    ctxWin,
		}
		if latest.TokensPerSecond > 0 {
			next.TokensPerSecond = latest.TokensPerSecond
			next.SpeedModel = latest.SpeedModel
		}
	}
	nextUsed := s.notePreCompactionFromUsageLocked(ts.sessionID, hasPrev, prev, next)
	if s.tokens.tokenUsageBySession == nil {
		s.tokens.tokenUsageBySession = make(map[string]agentproto.TokenUsageSnapshot)
	}
	s.tokens.tokenUsageBySession[ts.sessionID] = next
	s.tokens.tokenMu.Unlock()
	s.fillPendingCompactionToTokens(ts.sessionID, nextUsed)

	snapCopy := cloneTokenUsage(&next)
	s.emitEvent(agentproto.SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  ts.sessionID,
		ThreadID:   ts.threadID,
		TurnID:     ts.turnID,
		TokenUsage: snapCopy,
	})
}

func (s *Service) reconcileAntigravityTurnTokenUsage(ts *agyActiveTurnState, promptUsage *agyPromptUsage) {
	if ts == nil {
		return
	}
	latest, cumulative, stepCount, lastStepIdx, hasStepIdx, _, dbOK := readAntigravityDBTokenUsage(ts.dbPath)
	if dbOK && stepCount > 0 {
		ts.mu.Lock()
		if stepCount > ts.lastUsageDBSteps {
			ts.lastUsageDBSteps = stepCount
		}
		if hasStepIdx && lastStepIdx > ts.lastUsageStepIdx {
			ts.lastUsageStepIdx = lastStepIdx
		}
		ts.mu.Unlock()

		s.tokens.tokenMu.Lock()
		prev, hasPrev := s.tokens.tokenUsageBySession[ts.sessionID]
		var ctxWin *int64
		if hasPrev && prev.ModelContextWindow != nil {
			sz := *prev.ModelContextWindow
			ctxWin = &sz
		}
		next := agentproto.TokenUsageSnapshot{
			TotalTokens:               cumulative.TotalTokens,
			InputTokens:               cumulative.InputTokens,
			CachedInputTokens:         cumulative.CachedInputTokens,
			OutputTokens:              cumulative.OutputTokens,
			ReasoningOutputTokens:     cumulative.ReasoningOutputTokens,
			LastTurnTotalTokens:       latest.LastTurnTotalTokens,
			LastInputTokens:           latest.LastInputTokens,
			LastCachedInputTokens:     latest.LastCachedInputTokens,
			LastOutputTokens:          latest.LastOutputTokens,
			LastReasoningOutputTokens: latest.LastReasoningOutputTokens,
			TokensPerSecond:           latest.TokensPerSecond,
			SpeedModel:                latest.SpeedModel,
			ModelContextWindow:        ctxWin,
		}
		if next.TokensPerSecond <= 0 {
			next.TokensPerSecond, next.SpeedModel = s.retainSessionSpeedLocked(ts.sessionID, latest.SpeedModel, prev, hasPrev)
		}
		unchanged := hasPrev && tokenUsageSnapshotsEqual(prev, next)
		nextUsed := s.notePreCompactionFromUsageLocked(ts.sessionID, hasPrev, prev, next)
		if s.tokens.tokenUsageBySession == nil {
			s.tokens.tokenUsageBySession = make(map[string]agentproto.TokenUsageSnapshot)
		}
		s.tokens.tokenUsageBySession[ts.sessionID] = next
		s.tokens.tokenMu.Unlock()
		s.fillPendingCompactionToTokens(ts.sessionID, nextUsed)

		if !unchanged {
			s.emitEvent(agentproto.SessionEvent{
				Type:       "token_usage_updated",
				SessionID:  ts.sessionID,
				ThreadID:   ts.threadID,
				TurnID:     ts.turnID,
				TokenUsage: cloneTokenUsage(&next),
			})
		}
		return
	}

	if promptUsage == nil || (promptUsage.InputTokens <= 0 && promptUsage.OutputTokens <= 0 && promptUsage.CachedReadTokens <= 0 && promptUsage.TotalTokens <= 0) {
		return
	}
	inTok, cachedTok, outTok, reasonTok, turnTotal := normalizeAntigravityPromptUsage(promptUsage)
	if turnTotal <= 0 {
		return
	}

	s.tokens.tokenMu.Lock()
	prev, hasPrev := s.tokens.tokenUsageBySession[ts.sessionID]
	nextSnap := prev
	// Accumulate session totals cleanly (if prev only held an un-broken-down usage_update seed, start from 0).
	if prev.InputTokens == 0 && prev.OutputTokens == 0 && prev.CachedInputTokens == 0 {
		nextSnap.TotalTokens = turnTotal
		nextSnap.InputTokens = inTok
		nextSnap.CachedInputTokens = cachedTok
		nextSnap.OutputTokens = outTok
		nextSnap.ReasoningOutputTokens = reasonTok
	} else {
		nextSnap.TotalTokens = prev.TotalTokens + turnTotal
		nextSnap.InputTokens = prev.InputTokens + inTok
		nextSnap.CachedInputTokens = prev.CachedInputTokens + cachedTok
		nextSnap.OutputTokens = prev.OutputTokens + outTok
		nextSnap.ReasoningOutputTokens = prev.ReasoningOutputTokens + reasonTok
	}
	// promptRes.Usage is turn-summed across all tool steps; only populate Last* context occupancy
	// when it matches a single-step turn (never overwrite usage_update with multi-step totals).
	tol := max(int64(128), prev.LastTurnTotalTokens/20)
	if prev.LastTurnTotalTokens <= 0 || turnTotal <= prev.LastTurnTotalTokens+tol {
		nextSnap.LastTurnTotalTokens = turnTotal
		nextSnap.LastInputTokens = inTok
		nextSnap.LastCachedInputTokens = cachedTok
		nextSnap.LastOutputTokens = outTok
		nextSnap.LastReasoningOutputTokens = reasonTok
	}
	nextUsed := s.notePreCompactionFromUsageLocked(ts.sessionID, hasPrev, prev, nextSnap)
	if s.tokens.tokenUsageBySession == nil {
		s.tokens.tokenUsageBySession = make(map[string]agentproto.TokenUsageSnapshot)
	}
	s.tokens.tokenUsageBySession[ts.sessionID] = nextSnap
	s.tokens.tokenMu.Unlock()
	s.fillPendingCompactionToTokens(ts.sessionID, nextUsed)

	s.emitEvent(agentproto.SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  ts.sessionID,
		ThreadID:   ts.threadID,
		TurnID:     ts.turnID,
		TokenUsage: cloneTokenUsage(&nextSnap),
	})
}

func tokenUsageSnapshotsEqual(a, b agentproto.TokenUsageSnapshot) bool {
	if a.TotalTokens != b.TotalTokens ||
		a.InputTokens != b.InputTokens ||
		a.CachedInputTokens != b.CachedInputTokens ||
		a.OutputTokens != b.OutputTokens ||
		a.ReasoningOutputTokens != b.ReasoningOutputTokens ||
		a.LastTurnTotalTokens != b.LastTurnTotalTokens ||
		a.LastInputTokens != b.LastInputTokens ||
		a.LastCachedInputTokens != b.LastCachedInputTokens ||
		a.LastOutputTokens != b.LastOutputTokens ||
		a.LastReasoningOutputTokens != b.LastReasoningOutputTokens ||
		a.TokensPerSecond != b.TokensPerSecond ||
		a.SpeedModel != b.SpeedModel {
		return false
	}
	if (a.ModelContextWindow == nil) != (b.ModelContextWindow == nil) {
		return false
	}
	if a.ModelContextWindow != nil && *a.ModelContextWindow != *b.ModelContextWindow {
		return false
	}
	return true
}

func (s *Service) healAntigravityHydratedTokenUsage(sess agentproto.Session, threadID string, cur *agentproto.TokenUsageSnapshot) *agentproto.TokenUsageSnapshot {
	needsHeal := cur == nil ||
		(cur.LastTurnTotalTokens > 0 && cur.LastCachedInputTokens == 0 && cur.LastOutputTokens == 0) ||
		(cur.LastCachedInputTokens > cur.LastInputTokens) ||
		(cur.ModelContextWindow != nil && *cur.ModelContextWindow > 0 && cur.LastTurnTotalTokens > *cur.ModelContextWindow) ||
		(cur.LastTurnTotalTokens > 0 && cur.TokensPerSecond <= 0)
	if !needsHeal {
		return cur
	}
	dbPath, _ := s.resolveAntigravityWireFiles(sess, threadID)
	latest, cumulative, stepCount, _, _, _, ok := readAntigravityDBTokenUsage(dbPath)
	if !ok || stepCount == 0 {
		return cur
	}
	healed := &agentproto.TokenUsageSnapshot{
		TotalTokens:               cumulative.TotalTokens,
		InputTokens:               cumulative.InputTokens,
		CachedInputTokens:         cumulative.CachedInputTokens,
		OutputTokens:              cumulative.OutputTokens,
		ReasoningOutputTokens:     cumulative.ReasoningOutputTokens,
		LastTurnTotalTokens:       latest.LastTurnTotalTokens,
		LastInputTokens:           latest.LastInputTokens,
		LastCachedInputTokens:     latest.LastCachedInputTokens,
		LastOutputTokens:          latest.LastOutputTokens,
		LastReasoningOutputTokens: latest.LastReasoningOutputTokens,
		TokensPerSecond:           latest.TokensPerSecond,
		SpeedModel:                latest.SpeedModel,
	}
	if cur != nil {
		if healed.TokensPerSecond <= 0 && cur.TokensPerSecond > 0 &&
			(healed.SpeedModel == "" || cur.SpeedModel == "" || strings.EqualFold(healed.SpeedModel, cur.SpeedModel)) {
			healed.TokensPerSecond = cur.TokensPerSecond
			healed.SpeedModel = firstNonEmptyString(healed.SpeedModel, cur.SpeedModel)
		}
		if cur.ModelContextWindow != nil && *cur.ModelContextWindow > 0 {
			w := *cur.ModelContextWindow
			healed.ModelContextWindow = &w
		}
	}
	if healed.ModelContextWindow == nil {
		if w := defaultAntigravityContextWindow(sess.UserSelection.Model); w > 0 {
			healed.ModelContextWindow = &w
		}
	}
	s.tokens.tokenMu.Lock()
	if s.tokens.tokenUsageBySession == nil {
		s.tokens.tokenUsageBySession = make(map[string]agentproto.TokenUsageSnapshot)
	}
	s.tokens.tokenUsageBySession[sess.ID] = *cloneTokenUsage(healed)
	s.tokens.tokenMu.Unlock()
	return healed
}
