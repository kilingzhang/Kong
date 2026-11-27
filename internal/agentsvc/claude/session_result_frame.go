//go:build !ios && !android

package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"kong/internal/agentsvc"
	"slices"
	"strings"
	"time"
)

func (s *Session) finalizeResultFrame(line []byte, releasingHeld bool) {
	var res claudeResultFrame
	if json.Unmarshal(line, &res) != nil {
		return
	}

	curLedger, reportedWindows := ParseModelLedger(res.ModelUsage)
	tr := strings.ToLower(strings.TrimSpace(res.TerminalReason))

	if res.NumTurns != nil && *res.NumTurns == 0 {
		s.mu.Lock()
		activePrompt := s.turn.activePromptUUID
		hasActive := s.turn.activeTurnID != ""
		s.mu.Unlock()
		if hasActive && activePrompt != "" && res.UserMessageUUID != "" && res.UserMessageUUID != activePrompt {
			return
		}
	}

	s.mu.Lock()
	if sid := strings.TrimSpace(res.SessionID); sid != "" {
		s.nativeThreadID = sid
	}
	if len(reportedWindows) > 0 {
		if s.usage.contextWindows == nil {
			s.usage.contextWindows = make(map[string]int64, len(reportedWindows))
		}
		for m, cw := range reportedWindows {
			s.usage.contextWindows[m] = cw
		}
	}
	ledgerDelta := ComputeLedgerDelta(s.usage.modelLedger, curLedger)
	if ledgerDelta != nil || curLedger != nil {
		s.usage.modelLedger = curLedger
	}

	if !s.turn.userInterrupted && s.turn.wasSteered && (tr == "aborted_streaming" || tr == "aborted_tools") {
		s.finishSteeredAbortedSegmentLocked(&res, ledgerDelta)
		return
	}

	hasEchoedUUID := strings.TrimSpace(res.UserMessageUUID) != "" || len(res.UserMessageUUIDs) > 0
	isCleanSuccess := !res.IsError && (res.Subtype == "" || res.Subtype == "success") && (tr == "" || tr == "completed")
	if !releasingHeld && isCleanSuccess && len(s.turn.pendingSteers) > 0 && hasEchoedUUID && len(s.turn.heldResult) == 0 {
		s.turn.heldResult = append([]byte(nil), line...)
		s.mu.Unlock()
		return
	}

	snap := s.snapshotAndResetTurnResultStateLocked(reportedWindows)
	if snap.proc != nil && snap.proc.pipes.PID > 0 {
		sharedDescendantTracker.MarkSettled(snap.proc.pipes.PID)
	}
	drainDetachedTaskTails(snap.tails)
	s.emitOpenCompactionResult(&snap, res.IsError)

	status, errMsg, resetAt := resolveClaudeResultTurnStatus(&res, tr, snap.rejectedBuckets)
	if status == "completed" {
		s.flushOpenStreamItem(snap.nativeID, snap.turnID)
	} else {
		s.flushOpenStreamItemWithStatus(snap.nativeID, snap.turnID, "interrupted")
	}

	s.maybeEmitFallbackResultAssistant(&res, &snap, status)
	if strings.EqualFold(strings.TrimSpace(res.LocalCommand), "rename") && s.driver.onSessionTitleChanged != nil {
		if title := extractClaudeRenameResultTitle(res.Result); title != "" {
			s.driver.onSessionTitleChanged(s.sessionID, title)
		}
	}

	s.finalizeClaudeResultUsage(&res, &snap, ledgerDelta)
	s.finishClaudeResultTurnAndSteers(&snap, status, errMsg, resetAt)
}

func extractClaudeRenameResultTitle(result string) string {
	trimmed := strings.TrimSpace(result)
	if trimmed == "" {
		return ""
	}
	for _, prefix := range []string{"Session renamed to:", "Renamed session to:", "Session renamed to "} {
		if idx := strings.Index(trimmed, prefix); idx >= 0 {
			cand := strings.TrimSpace(trimmed[idx+len(prefix):])
			cand = strings.Trim(cand, `"'`+"`")
			if cand != "" {
				return cand
			}
		}
	}
	return ""
}

func (s *Session) streamTextChunk(nativeID, turnID, itemKind, deltaType, delta string) {
	s.mu.Lock()
	preClose, hadText, started, curID := s.stream.textStream.BeginOrAppend(&s.stream.itemSeq, s.sessionID, nativeID, turnID, itemKind, delta)
	if hadText {
		s.stream.emittedAssistantText = true
	}
	s.mu.Unlock()

	agentsvc.EmitTextChunkEvents(s.emitEvent, agentsvc.TextChunkEventInput{
		SessionID: s.sessionID,
		NativeID:  nativeID,
		TurnID:    turnID,
		ItemKind:  itemKind,
		DeltaType: deltaType,
		Delta:     delta,
		CurID:     curID,
		PreClose:  preClose,
		Started:   started,
	})
}

func (s *Session) flushOpenStreamItem(nativeID, turnID string) {
	s.flushOpenStreamItemWithStatus(nativeID, turnID, "completed")
}

func (s *Session) flushOpenStreamItemWithStatus(nativeID, turnID, finalStatus string) {
	s.mu.Lock()
	ev, ok := s.closeOpenStreamLocked(nativeID, turnID, finalStatus)
	s.mu.Unlock()
	if ok {
		s.emitEvent(ev)
	}
}

func (s *Session) closeOpenStreamLocked(nativeID, turnID, finalStatus string) (agentsvc.SessionEvent, bool) {
	ev, hadText, ok := s.stream.textStream.Close(s.sessionID, nativeID, turnID, finalStatus)
	if ok && hadText {
		s.stream.emittedAssistantText = true
	}
	return ev, ok
}

func (s *Session) emitEvent(ev agentsvc.SessionEvent) {
	if s.onEvent != nil {
		s.onEvent(ev)
	}
}

func (s *Session) emitStep(step agentsvc.StepEvent) {
	if s.onStep != nil {
		s.onStep(step)
	}
}

func buildClaudePromptTextWithOffset(req agentsvc.ProviderTurnRequest) (string, int) {
	var buf bytes.Buffer
	if req.Handoff != nil {
		buf.WriteString(agentsvc.FormatHandoffContext(*req.Handoff))
		buf.WriteString("\n\n")
	}
	var ctxBlocks []string
	for _, extra := range req.AppendContext {
		if trimmed := strings.TrimSpace(extra); trimmed != "" && !slices.Contains(ctxBlocks, trimmed) {
			ctxBlocks = append(ctxBlocks, trimmed)
		}
	}
	if len(ctxBlocks) > 0 {
		buf.WriteString("<kong_scheduler_context>\n")
		buf.WriteString(strings.Join(ctxBlocks, "\n\n"))
		buf.WriteString("\n</kong_scheduler_context>\n\n")
	}
	mentionsFrom := buf.Len()
	buf.WriteString(req.Prompt)
	return buf.String(), mentionsFrom
}

func (s *Session) acknowledgeSteerUUIDs(uuids ...string) {
	if len(uuids) == 0 {
		return
	}
	acked := make(map[string]bool, len(uuids))
	for _, u := range uuids {
		if trimmed := strings.TrimSpace(u); trimmed != "" {
			acked[trimmed] = true
		}
	}
	if len(acked) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.turn.pendingSteers) == 0 {
		return
	}
	kept := s.turn.pendingSteers[:0]
	for _, st := range s.turn.pendingSteers {
		if acked[st.uuid] {
			if s.usage.attachmentBudget != nil {
				s.usage.attachmentBudget.Commit(st.uuid)
			}
		} else {
			kept = append(kept, st)
		}
	}
	s.turn.pendingSteers = kept
}

func (s *Session) handleRateLimitEvent(line []byte) {
	if s.driver.onRateLimitEventInst != nil {
		s.driver.onRateLimitEventInst(s.providerInstanceID, append(json.RawMessage(nil), line...))
	} else if s.driver.onRateLimitEvent != nil {
		s.driver.onRateLimitEvent(append(json.RawMessage(nil), line...))
	}
	var ev struct {
		RateLimitInfo *struct {
			Status         string   `json:"status"`
			RateLimitType  string   `json:"rateLimitType"`
			ResetsAt       *float64 `json:"resetsAt"`
			OverageStatus  string   `json:"overageStatus"`
			IsUsingOverage bool     `json:"isUsingOverage"`
			OverageInUse   bool     `json:"overageInUse"`
		} `json:"rate_limit_info"`
	}
	if json.Unmarshal(line, &ev) != nil || ev.RateLimitInfo == nil {
		return
	}
	info := ev.RateLimitInfo
	limitType := strings.TrimSpace(info.RateLimitType)
	if limitType == "" {
		limitType = "unknown"
	}
	overageAllowed := info.OverageStatus == "allowed" || info.OverageStatus == "allowed_warning" ||
		info.IsUsingOverage || info.OverageInUse
	if info.Status != "rejected" || overageAllowed {
		// Clear rejected bucket when allowed/warning/overage resumes (matching T3 Code:11066-11079).
		s.mu.Lock()
		delete(s.turn.rejectedRateLimits, limitType)
		s.mu.Unlock()
		return
	}
	var resetsAtUnix int64
	if info.ResetsAt != nil && *info.ResetsAt > 0 {
		resetsAtUnix = int64(*info.ResetsAt)
	}
	key := fmt.Sprintf("%s:%d", limitType, resetsAtUnix)

	s.mu.Lock()
	turnID := s.turn.activeTurnID
	nativeID := s.nativeThreadID
	if s.turn.rejectedRateLimits == nil {
		s.turn.rejectedRateLimits = make(map[string]int64)
	}
	s.turn.rejectedRateLimits[limitType] = resetsAtUnix
	if s.turn.announcedLimits == nil {
		s.turn.announcedLimits = make(map[string]bool)
	}
	if s.turn.announcedLimits[key] {
		s.mu.Unlock()
		return
	}
	s.turn.announcedLimits[key] = true
	s.mu.Unlock()

	scopedName := ""
	if s.driver.resolveScopedLimInst != nil {
		scopedName = s.driver.resolveScopedLimInst(s.providerInstanceID)
	} else if s.driver.resolveScopedLim != nil {
		scopedName = s.driver.resolveScopedLim()
	}
	notice := describeClaudeUsageLimitNotice(limitType, resetsAtUnix, scopedName, time.Now())
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "warning",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Text:      notice,
	})
}

func describeClaudeUsageLimitNotice(limitType string, resetsAtUnix int64, scopedName string, now time.Time) string {
	label := "Claude usage limit"
	switch limitType {
	case "five_hour":
		label = "Claude 5-hour session limit"
	case "seven_day":
		label = "Claude weekly limit"
	case "seven_day_overage_included":
		if strings.TrimSpace(scopedName) != "" {
			label = fmt.Sprintf("Claude weekly %s limit", strings.TrimSpace(scopedName))
		} else {
			label = "Claude weekly model limit"
		}
	}
	if resetsAtUnix > 0 {
		rem := time.Unix(resetsAtUnix, 0).Sub(now)
		if rem > time.Minute {
			hours := int(rem.Hours())
			mins := int(rem.Minutes()) % 60
			if hours >= 24 {
				days := hours / 24
				remHours := hours % 24
				return fmt.Sprintf("%s reached · resets in %dd %dh. Waiting for window to reopen (or press Stop).", label, days, remHours)
			}
			if hours > 0 {
				return fmt.Sprintf("%s reached · resets in %dh %dm. Waiting for window to reopen (or press Stop).", label, hours, mins)
			}
			return fmt.Sprintf("%s reached · resets in %dm. Waiting for window to reopen (or press Stop).", label, mins)
		}
	}
	return fmt.Sprintf("%s reached. Waiting for window to reopen (or press Stop).", label)
}

func isClaudeToolResultBlockType(blockType string) bool {
	switch strings.TrimSpace(blockType) {
	case "tool_result",
		"mcp_tool_result",
		"web_search_tool_result",
		"web_fetch_tool_result",
		"code_execution_tool_result",
		"bash_code_execution_tool_result",
		"text_editor_code_execution_tool_result",
		"advisor_tool_result",
		"tool_search_tool_result":
		return true
	default:
		return false
	}
}

type claudeResultUsageCommit struct {
	nativeID       string
	turnID         string
	subtype        string
	isError        bool
	localCommand   string
	durationAPIMs  int64
	inTok          int64
	cachedTok      int64
	cacheCreateTok int64
	outTok         int64
	reasoningTok   int64
	totalIn        int64
	totalOut       int64
	turnTotal      int64
	iterations     []claudeUsageIteration
	rawIn          int64
	rawOut         int64
	rawCacheRead   int64
	ctxWindow      *int64
	usageStatus    string
	otherUsage     *agentsvc.TokenUsagePair
	cacheTTL       int64
	hasSubagents   bool
	rootModels     []string
}

func resolveClaudeResultSpeedModel(rootModels []string, turnModel string) string {
	for i := len(rootModels) - 1; i >= 0; i-- {
		m := strings.TrimSpace(rootModels[i])
		if m != "" && !strings.EqualFold(m, "<synthetic>") && !strings.EqualFold(m, "unknown") {
			return m
		}
	}
	m := strings.TrimSpace(turnModel)
	if m != "" && !strings.EqualFold(m, "<synthetic>") && !strings.EqualFold(m, "unknown") {
		return m
	}
	return ""
}

func (s *Session) commitAndEmitResultTokenUsage(p claudeResultUsageCommit) {
	s.mu.Lock()
	s.usage.cumUsage.InputTokens += p.totalIn
	s.usage.cumUsage.CachedInputTokens += p.cachedTok
	s.usage.cumUsage.CacheCreationTokens += p.cacheCreateTok
	s.usage.cumUsage.OutputTokens += p.totalOut
	s.usage.cumUsage.ReasoningOutputTokens += p.reasoningTok
	s.usage.cumUsage.TotalTokens += p.turnTotal
	cum := s.usage.cumUsage
	stepSnap := s.usage.lastStepUsage
	stepCount := s.tasks.turnStepCount
	measuredSteps := s.usage.turnMeasuredSteps
	turnModel := s.model
	hasCompactionTokens := s.usage.hasCompactionTokens
	compactionTokens := s.usage.compactionTokens
	s.usage.curMsgID = ""
	s.usage.curMsgStepCounted = false
	s.usage.curMsgUsage = nil
	s.usage.lastStepUsage = nil
	s.tasks.turnStepCount = 0
	s.usage.turnStepCum = agentsvc.TokenUsageSnapshot{}
	s.usage.compactionTokens = 0
	s.usage.hasCompactionTokens = false
	s.usage.stepStartedAt = time.Time{}
	s.usage.stepMeasured = false
	s.usage.turnMeasuredSteps = 0
	s.mu.Unlock()

	if p.turnTotal == 0 && !hasCompactionTokens && stepSnap == nil && p.otherUsage == nil && p.ctxWindow == nil {
		return
	}

	// Compaction / reset results with no following step keep bare occupancy (`LastTurnTotalTokens`)
	// without fabricating cache/input/output breakdowns; otherwise take the latest single step.
	var lastIn, lastCached, lastOut, lastReason, lastTotal int64
	if hasCompactionTokens {
		lastTotal = compactionTokens
	} else if hasClaudeMessageIteration(p.iterations) {
		lastIn, lastCached, lastOut = extractClaudeContextTokens(p.iterations, p.rawIn, p.cacheCreateTok, p.rawCacheRead, p.rawOut)
		lastReason = min(lastOut, p.reasoningTok)
		lastTotal = lastIn + lastOut
	} else if stepSnap != nil && stepSnap.LastInputTokens > 0 {
		lastIn = stepSnap.LastInputTokens
		lastCached = stepSnap.LastCachedInputTokens
		lastOut = stepSnap.LastOutputTokens
		lastReason = stepSnap.LastReasoningOutputTokens
		if stepCount <= 1 {
			if p.outTok > lastOut {
				lastOut = p.outTok
			}
			if p.reasoningTok > lastReason {
				lastReason = min(lastOut, p.reasoningTok)
			}
		}
		lastTotal = lastIn + lastOut
	} else {
		lastIn = p.inTok
		lastCached = p.cachedTok
		lastOut = p.outTok
		lastReason = p.reasoningTok
		lastTotal = p.inTok + p.outTok
	}

	speedModel := resolveClaudeResultSpeedModel(p.rootModels, turnModel)
	evStatus := agentsvc.TokenUsageStatusTurnSummary
	var evDurationMs int64
	if measuredSteps == 0 && p.durationAPIMs > 0 && lastOut > 0 && p.subtype == "success" && !p.isError {
		evStatus = agentsvc.TokenUsageStatusStepFinal
		evDurationMs = p.durationAPIMs
	}

	snap := &agentsvc.TokenUsageSnapshot{
		TotalTokens:               cum.TotalTokens,
		InputTokens:               cum.InputTokens,
		CachedInputTokens:         cum.CachedInputTokens,
		CacheCreationTokens:       cum.CacheCreationTokens,
		OutputTokens:              cum.OutputTokens,
		ReasoningOutputTokens:     cum.ReasoningOutputTokens,
		LastTurnTotalTokens:       lastTotal,
		LastInputTokens:           lastIn,
		LastCachedInputTokens:     lastCached,
		LastOutputTokens:          lastOut,
		LastReasoningOutputTokens: lastReason,
		SpeedModel:                speedModel,
		ModelContextWindow:        p.ctxWindow,
		UsageStatus:               p.usageStatus,
		OtherUsage:                p.otherUsage,
		PromptCacheTTLMs:          p.cacheTTL,
		LocalCommand:              strings.TrimSpace(p.localCommand) != "",
		HasSubagents:              p.hasSubagents,
		RootModels:                p.rootModels,
	}
	s.mu.Lock()
	s.usage.lastTurnUsage = snap
	s.mu.Unlock()
	s.emitEvent(agentsvc.SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  s.sessionID,
		ThreadID:   p.nativeID,
		TurnID:     p.turnID,
		Status:     evStatus,
		DurationMs: evDurationMs,
		TokenUsage: snap,
	})
	s.emitStep(agentsvc.StepEvent{
		TurnID:      p.turnID,
		Kind:        agentsvc.StepKindTokenUsage,
		TokensDelta: p.turnTotal,
		TotalTokens: cum.TotalTokens,
	})
}
