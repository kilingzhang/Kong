//go:build !ios && !android

package antigravity

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/redact"
	"slices"
	"strings"
	"time"
)

func (d *Driver) prepareAntigravityAutoResume(ctx context.Context, ts *agyActiveTurnState, stopReason string) (string, bool) {
	if ts == nil || ts.autoResumed || ts.cancelRequested.Load() || ts.inactivityTimedOut.Load() || ctx.Err() != nil {
		return "", false
	}
	if !d.svc.ResourceTurnAllowed(ts.sessionID, "") {
		return "", false
	}
	outcome := inspectAntigravityTurnOutcomeFn(ts.dbPath, ts.preStepIdx, stopReason, time.Now())
	resumePrompt := antigravityAutoResumePrompt(outcome, ts.isOutOfTurn)
	if resumePrompt == "" {
		ts.preInspectedChecked = true
		ts.preInspectedOutcome = outcome
		return "", false
	}

	if d.svc.Closed() {
		ts.preInspectedChecked = true
		ts.preInspectedOutcome = outcome
		return "", false
	}

	d.agy.rt.mu.Lock()
	stillActive := d.agy.rt.activeTurns[ts.threadID] == ts
	d.agy.rt.mu.Unlock()
	if !stillActive || !d.svc.ResourceTurnAllowed(ts.sessionID, "") {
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
		if idx, idxErr := InspectAntigravityMaxStepIndex(ts.dbPath); idxErr == nil && idx >= 0 {
			ts.preStepIdx = idx
		}
	}
	ts.touchActivity()

	d.svc.DiagEvent("antigravity", "turn.auto_resume", map[string]any{
		"session_id":  ts.sessionID,
		"thread_id":   ts.threadID,
		"turn_id":     ts.turnID,
		"out_of_turn": ts.isOutOfTurn,
		"code":        outcome.Code,
		"reason":      redact.Line(outcome.Message),
	})
	return resumePrompt, true
}

func (d *Driver) resetBrokenAntigravityThread(sessionID, oldThreadID string, client *agyACPClient, turns []agentproto.HydrateTurn) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	if oldThreadID != "" {
		d.agy.rt.mu.Lock()
		delete(d.agy.rt.loadedSessions, oldThreadID)
		d.agy.rt.mu.Unlock()
		if client != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = client.SessionClose(closeCtx, oldThreadID)
			cancel()
		}
	}
	handoffCtx := agentsvc.BuildPortableHistoryHandoff(
		"broken_thread_recovery",
		sessionID,
		turns,
		agentsvc.HandoffBudgetInput{
			TokenCap:           agentsvc.ResolveHandoffTokenCap(),
			ModelContextWindow: d.svc.ResolveSessionModelContextWindow(sessionID),
		},
	)
	if _, snap, _, err := d.svc.Store().UpdateSessionAny(sessionID, true, func(st *agentproto.Session) bool {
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
		d.svc.NotifyIndexChanged(d.svc.WithPendingCounts(snap))
	}
}

func (d *Driver) beginAntigravityTurnFinish(ts *agyActiveTurnState) chan struct{} {
	if ts == nil {
		return nil
	}
	finCh := make(chan struct{})
	d.agy.rt.mu.Lock()
	if d.agy.rt.activeTurns[ts.threadID] == ts {
		delete(d.agy.rt.activeTurns, ts.threadID)
	}
	if d.agy.rt.finishing == nil {
		d.agy.rt.finishing = make(map[string]chan struct{})
	}
	if prev := d.agy.rt.finishing[ts.threadID]; prev != nil {
		close(prev)
	}
	d.agy.rt.finishing[ts.threadID] = finCh
	d.agy.rt.mu.Unlock()
	return finCh
}

func (d *Driver) endAntigravityTurnFinish(threadID string, finCh chan struct{}) {
	if finCh == nil {
		return
	}
	d.agy.rt.mu.Lock()
	if d.agy.rt.finishing != nil && d.agy.rt.finishing[threadID] == finCh {
		delete(d.agy.rt.finishing, threadID)
	}
	d.agy.rt.mu.Unlock()
	close(finCh)
}

func (d *Driver) waitAntigravityTurnFinish(threadID string) {
	if strings.TrimSpace(threadID) == "" {
		return
	}
	for {
		d.agy.rt.mu.Lock()
		finCh := d.agy.rt.finishing[threadID]
		d.agy.rt.mu.Unlock()
		if finCh == nil {
			return
		}
		<-finCh
	}
}

func (d *Driver) recordAntigravitySettledToolsLocked(threadID string, toolIDs []string) {
	if strings.TrimSpace(threadID) == "" || len(toolIDs) == 0 {
		return
	}
	if d.agy.rt.loadedSessions == nil {
		d.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	meta := d.agy.rt.loadedSessions[threadID]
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
	d.agy.rt.loadedSessions[threadID] = meta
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
	steps, err := agentsvc.LoadAntigravityConversationUsage(dbPath)
	if err != nil || len(steps) == 0 {
		return agentproto.TokenUsageSnapshot{}, agentproto.TokenUsageSnapshot{}, 0, -1, false, false, false
	}
	var lastRegular *agentproto.TokenUsageSnapshot
	var fallbackLast *agentproto.TokenUsageSnapshot
	var speed agentsvc.SessionSpeedTracker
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
		stepModel := agentsvc.NormalizeSpeedModel(NormalizeAntigravityCatalogModelSlug(u.Model))
		if u.DurationNs > 0 {
			speed.RecordStep(stepModel, outTok, time.Duration(u.DurationNs), u.IsCompaction || u.IsImageGen)
		} else {
			speed.ResetIfModelChanged(stepModel)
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
	chosen.TokensPerSecond = speed.DisplayRate()
	chosen.SpeedModel = speed.Model()
	if chosen.SpeedModel == "" {
		if execModel := ReadAntigravityExecutedModel(dbPath); execModel != "" {
			chosen.SpeedModel = agentsvc.NormalizeSpeedModel(NormalizeAntigravityCatalogModelSlug(execModel))
		}
	}
	return *chosen, cumulative, stepCount, lastStepIdx, hasStepIdx, latestWasCompaction, true
}

func normalizeAntigravityPromptUsage(u *agyPromptUsage) (inTok, cachedTok, outTok, reasonTok, totalTok int64) {
	if u == nil {
		return 0, 0, 0, 0, 0
	}
	return agentsvc.NormalizePromptUsage(agentsvc.RawPromptUsage{
		InputTokens:       u.InputTokens,
		OutputTokens:      u.OutputTokens,
		CachedReadTokens:  u.CachedReadTokens,
		CachedWriteTokens: u.CachedWriteTokens,
		ThoughtTokens:     u.ThoughtTokens,
		TotalTokens:       u.TotalTokens,
	})
}

func (d *Driver) applyAntigravityUsageUpdate(ts *agyActiveTurnState, reportedUsed, reportedSize int64) {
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
	sessModel := latest.SpeedModel
	if sess, _, okSess := d.svc.Store().FindSessionAny(ts.sessionID); okSess {
		sessModel = agentsvc.FirstNonEmptyString(sess.UserSelection.Model, sessModel)
	}

	var stepDelta, prevTotal int64
	next, updated := d.svc.UpdateSessionTokenUsage(ts.sessionID, func(prev agentproto.TokenUsageSnapshot, hasPrev bool, retainSpeed func(string) (float64, string)) (agentproto.TokenUsageSnapshot, bool) {
		var prevWin int64
		if hasPrev && prev.ModelContextWindow != nil {
			prevWin = *prev.ModelContextWindow
		}
		ctxWin := agentsvc.ResolveContextWindowPtr(reportedSize, prevWin, agentsvc.DefaultAntigravityContextWindow(sessModel))
		prevTotal = prev.TotalTokens

		var cand agentproto.TokenUsageSnapshot
		if (dbHasNewStep || dbMatchesReported) && !(latestWasCompaction && reportedUsed > 0 && !dbMatchesReported) {
			cand = agentproto.TokenUsageSnapshot{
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
			if cand.TokensPerSecond <= 0 {
				cand.TokensPerSecond, cand.SpeedModel = retainSpeed(latest.SpeedModel)
			}
		} else {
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
			cand = agentproto.TokenUsageSnapshot{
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
				cand.TokensPerSecond = latest.TokensPerSecond
				cand.SpeedModel = latest.SpeedModel
			}
		}
		stepDelta = max(int64(0), cand.TotalTokens-prev.TotalTokens)
		return cand, true
	})
	if !updated {
		return
	}

	snapCopy := agentsvc.CloneTokenUsage(&next)
	agentsvc.EmitTokenUsage(d.svc.EmitSessionEvent, func(st agentsvc.StepEvent) {
		d.svc.ObserveStep(context.Background(), ts.sessionID, st)
	}, agentsvc.TokenUsageEmitInput{
		SessionID:   ts.sessionID,
		NativeID:    ts.threadID,
		TurnID:      ts.turnID,
		Usage:       snapCopy,
		TokensDelta: stepDelta,
		TurnTotal:   next.LastTurnTotalTokens,
		SkipStep:    stepDelta <= 0 && prevTotal > 0,
	})
}

func (d *Driver) reconcileAntigravityTurnTokenUsage(ts *agyActiveTurnState, promptUsage *agyPromptUsage) {
	if ts == nil {
		return
	}
	sessModel := ""
	if sess, _, okSess := d.svc.Store().FindSessionAny(ts.sessionID); okSess {
		sessModel = sess.UserSelection.Model
	}
	emitUsage := func(snap *agentproto.TokenUsageSnapshot, delta, turnTotal int64, skipStep bool) {
		agentsvc.EmitTokenUsage(d.svc.EmitSessionEvent, func(st agentsvc.StepEvent) {
			d.svc.ObserveStep(context.Background(), ts.sessionID, st)
		}, agentsvc.TokenUsageEmitInput{
			SessionID:   ts.sessionID,
			NativeID:    ts.threadID,
			TurnID:      ts.turnID,
			Usage:       snap,
			TokensDelta: delta,
			TurnTotal:   turnTotal,
			SkipStep:    skipStep,
		})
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

		unchanged := false
		var stepDelta, prevTotal int64
		next, ok := d.svc.UpdateSessionTokenUsage(ts.sessionID, func(prev agentproto.TokenUsageSnapshot, hasPrev bool, retainSpeed func(string) (float64, string)) (agentproto.TokenUsageSnapshot, bool) {
			var prevWin int64
			if hasPrev && prev.ModelContextWindow != nil {
				prevWin = *prev.ModelContextWindow
			}
			ctxWin := agentsvc.ResolveContextWindowPtr(prevWin, agentsvc.DefaultAntigravityContextWindow(agentsvc.FirstNonEmptyString(sessModel, latest.SpeedModel)))
			prevTotal = prev.TotalTokens
			cand := agentproto.TokenUsageSnapshot{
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
			if cand.TokensPerSecond <= 0 {
				cand.TokensPerSecond, cand.SpeedModel = retainSpeed(latest.SpeedModel)
			}
			unchanged = hasPrev && tokenUsageSnapshotsEqual(prev, cand)
			stepDelta = max(int64(0), cand.TotalTokens-prev.TotalTokens)
			return cand, true
		})

		if ok && !unchanged {
			emitUsage(agentsvc.CloneTokenUsage(&next), stepDelta, next.LastTurnTotalTokens, stepDelta <= 0 && prevTotal > 0)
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

	nextSnap, ok := d.svc.UpdateSessionTokenUsage(ts.sessionID, func(prev agentproto.TokenUsageSnapshot, hasPrev bool, _ func(string) (float64, string)) (agentproto.TokenUsageSnapshot, bool) {
		cand := prev
		if prev.InputTokens == 0 && prev.OutputTokens == 0 && prev.CachedInputTokens == 0 {
			cand.TotalTokens = turnTotal
			cand.InputTokens = inTok
			cand.CachedInputTokens = cachedTok
			cand.OutputTokens = outTok
			cand.ReasoningOutputTokens = reasonTok
		} else {
			cand.TotalTokens = prev.TotalTokens + turnTotal
			cand.InputTokens = prev.InputTokens + inTok
			cand.CachedInputTokens = prev.CachedInputTokens + cachedTok
			cand.OutputTokens = prev.OutputTokens + outTok
			cand.ReasoningOutputTokens = prev.ReasoningOutputTokens + reasonTok
		}
		tol := max(int64(128), prev.LastTurnTotalTokens/20)
		if prev.LastTurnTotalTokens <= 0 || turnTotal <= prev.LastTurnTotalTokens+tol {
			cand.LastTurnTotalTokens = turnTotal
			cand.LastInputTokens = inTok
			cand.LastCachedInputTokens = cachedTok
			cand.LastOutputTokens = outTok
			cand.LastReasoningOutputTokens = reasonTok
		}
		if cand.SpeedModel == "" {
			if execModel := ReadAntigravityExecutedModel(ts.dbPath); execModel != "" {
				cand.SpeedModel = agentsvc.NormalizeSpeedModel(NormalizeAntigravityCatalogModelSlug(execModel))
			}
		}
		var prevWin int64
		if hasPrev && prev.ModelContextWindow != nil {
			prevWin = *prev.ModelContextWindow
		}
		cand.ModelContextWindow = agentsvc.ResolveContextWindowPtr(prevWin, agentsvc.DefaultAntigravityContextWindow(agentsvc.FirstNonEmptyString(sessModel, cand.SpeedModel)))
		return cand, true
	})
	if !ok {
		return
	}

	emitUsage(agentsvc.CloneTokenUsage(&nextSnap), 0, turnTotal, false)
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

func (d *Driver) healAntigravityHydratedTokenUsage(sess agentproto.Session, threadID string, cur *agentproto.TokenUsageSnapshot) *agentproto.TokenUsageSnapshot {
	needsHeal := cur == nil ||
		(cur.LastTurnTotalTokens > 0 && cur.LastCachedInputTokens == 0 && cur.LastOutputTokens == 0) ||
		(cur.LastCachedInputTokens > cur.LastInputTokens) ||
		(cur.ModelContextWindow != nil && *cur.ModelContextWindow > 0 && cur.LastTurnTotalTokens > *cur.ModelContextWindow) ||
		(cur.LastTurnTotalTokens > 0 && cur.TokensPerSecond <= 0)
	if !needsHeal {
		return cur
	}
	dbPath, _ := d.svc.ResolveAntigravityWireFilesForSession(sess, threadID)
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
			healed.SpeedModel = agentsvc.FirstNonEmptyString(healed.SpeedModel, cur.SpeedModel)
		}
		if cur.ModelContextWindow != nil && *cur.ModelContextWindow > 0 {
			w := *cur.ModelContextWindow
			healed.ModelContextWindow = &w
		}
	}
	if healed.ModelContextWindow == nil {
		if w := agentsvc.DefaultAntigravityContextWindow(sess.UserSelection.Model); w > 0 {
			healed.ModelContextWindow = &w
		}
	}
	d.svc.SetSessionTokenUsage(sess.ID, *agentsvc.CloneTokenUsage(healed))
	return healed
}
