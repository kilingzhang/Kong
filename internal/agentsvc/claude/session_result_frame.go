//go:build !ios && !android

package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"slices"
	"strings"
	"time"
)

func (s *Session) finalizeResultFrame(res *protocol.ResultFrame, releasingHeld bool) {
	if res == nil {
		return
	}
	curLedger, reportedWindows := protocol.ParseModelLedger(res.ModelUsage)
	tr := strings.ToLower(strings.TrimSpace(res.TerminalReason))

	if res.HasEchoedUUID() {
		s.mu.Lock()
		mismatch := s.turn.activeTurnID != "" && s.turn.activePromptUUID != "" &&
			!s.claudeResultMatchesActiveTurnLocked(res)
		s.mu.Unlock()
		if mismatch {
			return
		}
	}

	if res.Origin != nil && strings.TrimSpace(res.Origin.Kind) != "" {
		s.mu.Lock()
		preStartOrigin := s.turn.activeTurnID != "" &&
			s.turn.activePromptUUID != "" &&
			s.turn.promptEchoMode == "acknowledged" &&
			!s.turn.promptStartedSeen &&
			!s.claudeResultMatchesActiveTurnLocked(res)
		if preStartOrigin {
			if len(reportedWindows) > 0 {
				if s.usage.contextWindows == nil {
					s.usage.contextWindows = make(map[string]int64, len(reportedWindows))
				}
				for m, cw := range reportedWindows {
					s.usage.contextWindows[m] = cw
				}
			}
			if curLedger != nil {
				s.usage.modelLedger = curLedger
			}
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
	}

	s.mu.Lock()
	if sid := strings.TrimSpace(res.SessionID); sid != "" {
		s.nativeThreadID = sid
	}
	if !res.IsError || res.Subtype == "success" {
		s.mcp.openedNativeThread = true
	}
	if len(reportedWindows) > 0 {
		if s.usage.contextWindows == nil {
			s.usage.contextWindows = make(map[string]int64, len(reportedWindows))
		}
		for m, cw := range reportedWindows {
			s.usage.contextWindows[m] = cw
		}
	}
	ledgerDelta := protocol.ComputeLedgerDelta(s.usage.modelLedger, curLedger)
	if curLedger != nil && ledgerDelta == nil && len(s.usage.modelLedger) > 0 {
		s.usage.modelLedger = nil
		if s.driver != nil {
			s.driver.storeModelLedger(s.nativeThreadID, nil)
		}
	} else if curLedger != nil || ledgerDelta != nil {
		s.usage.modelLedger = curLedger
		if s.driver != nil {
			s.driver.storeModelLedger(s.nativeThreadID, curLedger)
		}
	}

	if !s.turn.userInterrupted && s.turn.wasSteered && (tr == "aborted_streaming" || tr == "aborted_tools") {
		s.finishSteeredAbortedSegmentLocked(res, ledgerDelta)
		return
	}

	isCleanSuccess := !res.IsError && (res.Subtype == "" || res.Subtype == "success") && (tr == "" || tr == "completed")
	if !releasingHeld && isCleanSuccess && len(s.turn.pendingSteers) > 0 && res.HasEchoedUUID() && s.turn.heldResult == nil {
		cp := *res
		s.turn.heldResult = &cp
		s.mu.Unlock()
		return
	}

	if s.turn.activeTurnID == "" {
		if isClaudeConversationNotFoundResult(res) {
			s.mu.Unlock()
			return
		}
		hasPayload := res.IsError || len(res.Errors) > 0 || strings.TrimSpace(res.Result) != "" || (res.Subtype != "" && res.Subtype != "success")
		if !hasPayload {
			wasWakeup := s.clearPendingWakeupLocked()
			nativeID := s.nativeThreadID
			bgCount := s.runningBackgroundTaskCountLocked()
			s.mu.Unlock()
			if wasWakeup {
				s.emitEvent(agentproto.SessionEvent{
					Type:                    "background_tasks_changed",
					SessionID:               s.sessionID,
					ThreadID:                nativeID,
					BackgroundTaskCount:     bgCount,
					BackgroundWakeupPending: false,
				})
				s.armIdleTimer()
			}
			return
		}
		s.mu.Unlock()
		s.ensureAutonomousTurn()
		s.mu.Lock()
	}

	deferredThinking := s.stream.deferredThinkingText
	s.stream.deferredThinkingText = ""
	pollers := s.detachAllForkedSkillPollersLocked()
	heldForkNotifs := s.releaseHeldForkedSkillNotificationsLocked()
	snap := s.snapshotAndResetTurnResultStateLocked(reportedWindows)
	if snap.proc != nil && snap.proc.PID() > 0 {
		sharedDescendantTracker.MarkSettled(snap.proc.PID())
	}
	stopForkedSkillPollers(pollers)
	drainDetachedTaskTails(snap.tails)
	for _, fn := range heldForkNotifs {
		s.settleAndSyncClaudeSubagentRecord(fn.input)
	}
	s.emitOpenCompactionResult(&snap, res.IsError)

	status, errMsg, resetAt := resolveClaudeResultTurnStatus(res, tr, snap.rejectedBuckets)
	if strings.TrimSpace(deferredThinking) != "" {
		s.streamTextChunk(snap.nativeID, snap.turnID, "thought", "reasoning_text_delta", deferredThinking)
	}
	if status == "completed" {
		s.flushOpenStreamItem(snap.nativeID, snap.turnID)
	} else {
		s.flushOpenStreamItemWithStatus(snap.nativeID, snap.turnID, "interrupted")
	}
	s.emitLeftoverInFlightToolResults(snap.nativeID, snap.turnID, status, snap.leftoverTools)

	s.maybeEmitFallbackResultAssistant(res, &snap, status)
	if strings.EqualFold(strings.TrimSpace(res.LocalCommand), "rename") && s.driver.onSessionTitleChanged != nil {
		if title := res.ExtractRenameTitle(); title != "" {
			s.driver.onSessionTitleChanged(s.sessionID, title)
		}
	}

	s.finalizeClaudeResultUsage(res, &snap, ledgerDelta)
	s.finishClaudeResultTurnAndSteers(&snap, status, errMsg, resetAt)
}

func isClaudeConversationNotFoundResult(res *protocol.ResultFrame) bool {
	if res == nil || (res.Subtype == "success" && !res.IsError) {
		return false
	}
	for _, errMsg := range res.Errors {
		if protocol.DetectConversationMissing(errMsg) {
			return true
		}
	}
	return protocol.DetectConversationMissing(res.Result)
}

func (s *Session) claudeResultMatchesActiveTurnLocked(res *protocol.ResultFrame) bool {
	matches := func(raw string) bool {
		u := strings.TrimSpace(raw)
		if u == "" {
			return false
		}
		if u == s.turn.activePromptUUID {
			return true
		}
		_, ok := s.turn.turnPromptUUIDs[u]
		return ok
	}
	if matches(res.UserMessageUUID) {
		return true
	}
	for _, u := range res.UserMessageUUIDs {
		if matches(u) {
			return true
		}
	}
	return false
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

func (s *Session) closeOpenStreamLocked(nativeID, turnID, finalStatus string) (agentproto.SessionEvent, bool) {
	ev, hadText, ok := s.stream.textStream.Close(s.sessionID, nativeID, turnID, finalStatus)
	if ok && hadText {
		s.stream.emittedAssistantText = true
	}
	return ev, ok
}

func (s *Session) emitEvent(ev agentproto.SessionEvent) {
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

func (s *Session) handleRateLimitEvent(ev protocol.RateLimitEvent) {
	if len(ev.MetaData.Raw) > 0 {
		if s.driver.onRateLimitEventInst != nil {
			s.driver.onRateLimitEventInst(s.providerInstanceID, append(json.RawMessage(nil), ev.MetaData.Raw...))
		} else if s.driver.onRateLimitEvent != nil {
			s.driver.onRateLimitEvent(append(json.RawMessage(nil), ev.MetaData.Raw...))
		}
	}
	s.handleRateLimitInfo(ev.RateLimitInfo)
}

func (s *Session) handleAssistantRateLimitJSON(rawInfo json.RawMessage) {
	wrapped, _ := json.Marshal(map[string]json.RawMessage{"rate_limit_info": rawInfo})
	if len(wrapped) > 0 {
		if s.driver.onRateLimitEventInst != nil {
			s.driver.onRateLimitEventInst(s.providerInstanceID, append(json.RawMessage(nil), wrapped...))
		} else if s.driver.onRateLimitEvent != nil {
			s.driver.onRateLimitEvent(append(json.RawMessage(nil), wrapped...))
		}
	}
	var info protocol.RateLimitInfo
	if json.Unmarshal(rawInfo, &info) == nil {
		s.handleRateLimitInfo(&info)
	}
}

func (s *Session) handleRateLimitInfo(info *protocol.RateLimitInfo) {
	if info == nil {
		return
	}
	limitType := info.EffectiveLimitType()
	if info.Status != "rejected" || info.IsOverageAllowed() {
		s.mu.Lock()
		delete(s.turn.rejectedRateLimits, limitType)
		s.mu.Unlock()
		return
	}
	resetsAtUnix := info.ResetsAtUnix()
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
	s.emitEvent(agentproto.SessionEvent{
		Type:      "warning",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Text:      protocol.FormatUsageLimitNotice(limitType, resetsAtUnix, scopedName, time.Now()),
	})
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
	iterations     []protocol.UsageIteration
	rawIn          int64
	rawOut         int64
	rawCacheRead   int64
	ctxWindow      *int64
	usageStatus    string
	otherUsage     *agentproto.TokenUsagePair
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
	s.usage.turnStepCum = agentproto.TokenUsageSnapshot{}
	s.usage.compactionTokens = 0
	s.usage.hasCompactionTokens = false
	s.usage.stepStartedAt = time.Time{}
	s.usage.stepMeasured = false
	s.usage.turnMeasuredSteps = 0
	s.mu.Unlock()

	if p.turnTotal == 0 && !hasCompactionTokens && stepSnap == nil && p.otherUsage == nil && p.ctxWindow == nil {
		return
	}

	var lastIn, lastCached, lastOut, lastReason, lastTotal int64
	if hasCompactionTokens {
		lastTotal = compactionTokens
	} else if protocol.HasMessageIteration(p.iterations) {
		lastIn, lastCached, lastOut = protocol.ExtractContextTokens(p.iterations, p.rawIn, p.cacheCreateTok, p.rawCacheRead, p.rawOut)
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

	snap := &agentproto.TokenUsageSnapshot{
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
	s.emitEvent(agentproto.SessionEvent{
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
