//go:build !ios && !android

package claude

import (
	"fmt"
	claudeSDK "github.com/kilingzhang/claude-sdk-go/claude"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"
)

type leftoverClaudeTool struct {
	id   string
	meta inFlightClaudeTool
}

type claudeResultTurnSnapshot struct {
	ctxWindow           *int64
	turnID              string
	nativeID            string
	doneCh              chan struct{}
	proc                *claudeSDK.Session
	priorSegUsage       claudeTurnUsageAccum
	priorLedgerUsage    protocol.LedgerDeltaUsage
	priorFallbackText   string
	openCompactID       string
	echoMode            string
	cacheTTL            int64
	rootModels          []string
	rejectedBuckets     map[string]int64
	tails               []*activeTaskTail
	leftoverTools       []leftoverClaudeTool
	priorLedgerValid    bool
	emittedText         bool
	checkMCP            bool
	hasSubagents        bool
	hadCompactionTokens bool
	armedHeldWakeup     bool
}

func (s *Session) finishSteeredAbortedSegmentLocked(res *protocol.ResultFrame, ledgerDelta *protocol.LedgerDeltaUsage) {
	if res.Usage != nil {
		var inRaw, outRaw int64
		if res.Usage.InputTokens != nil {
			inRaw = *res.Usage.InputTokens
		}
		if res.Usage.OutputTokens != nil {
			outRaw = *res.Usage.OutputTokens
		}
		inSeg := inRaw + res.Usage.CacheCreationInputTokens + res.Usage.CacheReadInputTokens
		s.usage.steeredSegmentUsage.InputTokens += inSeg
		s.usage.steeredSegmentUsage.CachedTokens += res.Usage.CacheReadInputTokens
		s.usage.steeredSegmentUsage.OutputTokens += outRaw
		if res.Usage.OutputTokensDetails != nil && res.Usage.OutputTokensDetails.ThinkingTokens > 0 {
			s.usage.steeredSegmentUsage.ReasoningTokens += res.Usage.OutputTokensDetails.ThinkingTokens
		}
	}
	if ledgerDelta != nil && s.usage.steeredLedgerValid {
		s.usage.steeredLedgerUsage.InputTokens += ledgerDelta.InputTokens
		s.usage.steeredLedgerUsage.OutputTokens += ledgerDelta.OutputTokens
	} else {
		s.usage.steeredLedgerValid = false
	}
	immediateSegText := ""
	if !s.stream.emittedAssistantText {
		if txt := strings.TrimSpace(res.Result); txt != "" {
			immediateSegText = txt
		}
	}
	deferredThinking := s.stream.deferredThinkingText
	s.stream.deferredThinkingText = ""
	s.stream.streamPromotedThinking = ""
	turnID := s.turn.activeTurnID
	nativeID := s.nativeThreadID
	var segItemID string
	if immediateSegText != "" {
		s.stream.itemSeq++
		segItemID = fmt.Sprintf("%s-assistant-%d", turnID, s.stream.itemSeq)
	}
	s.stream.emittedAssistantText = false
	s.stream.streamedThinking = false
	s.stream.streamedText = false
	s.stream.streamBlocks = make(map[int]*claudeStreamBlockState)
	s.usage.curMsgID = ""
	s.usage.curMsgStepCounted = false
	s.usage.curMsgUsage = nil
	s.usage.lastStepUsage = nil
	s.usage.stepStartedAt = time.Time{}
	s.usage.stepMeasured = false
	s.mu.Unlock()
	if strings.TrimSpace(deferredThinking) != "" {
		s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", deferredThinking)
	}
	s.flushOpenStreamItemWithStatus(nativeID, turnID, "interrupted")
	if segItemID != "" {
		nowMs := time.Now().UnixMilli()
		s.emitEvent(agentproto.SessionEvent{
			Type:      "item_completed",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    segItemID,
			Status:    "completed",
			Item: &agentproto.TurnItem{
				ID:            segItemID,
				Kind:          "assistant",
				Text:          immediateSegText,
				Status:        "completed",
				StartedAtMs:   nowMs,
				CompletedAtMs: nowMs,
			},
		})
	}
}

func (s *Session) snapshotAndResetTurnResultStateLocked(reportedWindows map[string]int64) claudeResultTurnSnapshot {
	ctxWindow := s.resolveContextWindowLocked(reportedWindows)
	turnID := s.turn.activeTurnID
	var rootModels []string
	for m := range s.tasks.turnRootModels {
		rootModels = append(rootModels, m)
	}
	slices.Sort(rootModels)
	rejectedBuckets := make(map[string]int64, len(s.turn.rejectedRateLimits))
	for k, v := range s.turn.rejectedRateLimits {
		rejectedBuckets[k] = v
	}
	snap := claudeResultTurnSnapshot{
		ctxWindow:           ctxWindow,
		turnID:              turnID,
		nativeID:            s.nativeThreadID,
		doneCh:              s.turn.activeTurnDone,
		proc:                s.proc,
		priorSegUsage:       s.usage.steeredSegmentUsage,
		priorLedgerUsage:    s.usage.steeredLedgerUsage,
		priorLedgerValid:    s.usage.steeredLedgerValid,
		priorFallbackText:   s.usage.steeredFallbackText,
		emittedText:         s.stream.emittedAssistantText,
		openCompactID:       s.stream.compactionItemID,
		checkMCP:            s.mcp.checkMCPSignIns,
		echoMode:            s.turn.promptEchoMode,
		cacheTTL:            s.usage.promptCacheTTLMs,
		hasSubagents:        s.tasks.turnHasSubagents,
		hadCompactionTokens: s.usage.hasCompactionTokens,
		rootModels:          rootModels,
		rejectedBuckets:     rejectedBuckets,
		leftoverTools:       s.snapshotLeftoverInFlightToolsLocked(),
	}
	if turnID != "" {
		s.turn.lastTurnID = turnID
	}
	s.turn.activeTurnID = ""
	s.turn.activeTurnDone = nil
	s.turn.activePromptUUID = ""
	s.turn.turnPromptUUIDs = nil
	s.stream.streamThinkingCount = 0
	s.stream.deferredThinkingText = ""
	s.stream.streamPromotedThinking = ""
	s.turn.promptStartedSeen = false
	s.turn.steersClosed = true
	s.turn.userInterrupted = false
	s.turn.wasSteered = false
	s.turn.heldResult = nil
	s.usage.steeredSegmentUsage = claudeTurnUsageAccum{}
	s.usage.steeredLedgerUsage = protocol.LedgerDeltaUsage{}
	s.usage.steeredLedgerValid = true
	s.usage.steeredFallbackText = ""
	s.stream.emittedAssistantText = false
	s.stream.compactionItemID = ""
	s.turn.rejectedRateLimits = nil
	s.tasks.inFlightTools = nil
	s.tasks.ignoredTaskIds = nil
	for tid := range s.tasks.inFlightSubagents {
		if _, isBg := s.tasks.activeBgTasks[tid]; !isBg {
			delete(s.tasks.inFlightSubagents, tid)
		}
	}
	s.reconcileTurnSubagentMetaLocked()
	s.tasks.foregroundTasks = nil
	s.stream.streamBlocks = nil
	s.tasks.turnHasSubagents = false
	s.tasks.turnRootModels = nil
	s.stopRetryBudgetTimerLocked()
	s.stopUnansweredTimerLocked()
	snap.tails = s.detachAllTaskTailsLocked()
	s.stream.streamedThinking = false
	s.stream.streamedText = false
	heldWakeCount := len(s.tasks.heldWakeNotifications)
	s.tasks.heldWakeNotifications = nil
	s.tasks.heldForkedSkillNotifications = nil
	s.tasks.monitorCallIDs = nil
	armedHeldWake := false
	if heldWakeCount > 0 && s.runningBackgroundTaskCountLocked() == 0 {
		armedHeldWake = s.armPendingWakeupLocked()
	}
	snap.armedHeldWakeup = armedHeldWake
	s.mu.Unlock()
	return snap
}

func (s *Session) emitOpenCompactionResult(snap *claudeResultTurnSnapshot, isError bool) {
	if snap.openCompactID == "" {
		return
	}
	st := "completed"
	if isError {
		st = "failed"
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  snap.nativeID,
		TurnID:    snap.turnID,
		ItemID:    snap.openCompactID,
		Status:    st,
		Item: &agentproto.TurnItem{
			ID:     snap.openCompactID,
			Kind:   "compaction",
			Status: st,
		},
	})
}

func (s *Session) snapshotLeftoverInFlightToolsLocked() []leftoverClaudeTool {
	if len(s.tasks.inFlightTools) == 0 {
		return nil
	}
	out := make([]leftoverClaudeTool, 0, len(s.tasks.inFlightTools))
	for id, meta := range s.tasks.inFlightTools {
		if isChecklistClaudeTool(meta.ToolName) {
			continue
		}
		out = append(out, leftoverClaudeTool{id: id, meta: meta})
	}
	if len(out) == 0 {
		return nil
	}
	slices.SortFunc(out, func(a, b leftoverClaudeTool) int {
		if a.meta.StartedAtMs != b.meta.StartedAtMs {
			if a.meta.StartedAtMs < b.meta.StartedAtMs {
				return -1
			}
			return 1
		}
		return strings.Compare(a.id, b.id)
	})
	return out
}

func (s *Session) emitLeftoverInFlightToolResults(nativeID, turnID, turnStatus string, leftovers []leftoverClaudeTool) {
	if len(leftovers) == 0 {
		return
	}
	toolStatus := "failed"
	if turnStatus == "interrupted" {
		toolStatus = "interrupted"
	}
	nowMs := time.Now().UnixMilli()
	for _, entry := range leftovers {
		var durMs int64
		if entry.meta.StartedAtMs > 0 && nowMs > entry.meta.StartedAtMs {
			durMs = nowMs - entry.meta.StartedAtMs
		}
		s.emitEvent(agentproto.SessionEvent{
			Type:      "item_completed",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    entry.id,
			Status:    toolStatus,
			Item: &agentproto.TurnItem{
				ID:            entry.id,
				Kind:          entry.meta.ItemKind,
				ToolName:      entry.meta.ToolName,
				Command:       entry.meta.Command,
				Cwd:           entry.meta.Cwd,
				Changes:       entry.meta.Changes,
				Status:        toolStatus,
				StartedAtMs:   entry.meta.StartedAtMs,
				CompletedAtMs: nowMs,
				DurationMs:    durMs,
			},
		})
	}
}

func resolveClaudeResultTurnStatus(res *protocol.ResultFrame, tr string, rejectedBuckets map[string]int64) (string, string, string) {
	status := "completed"
	errMsg := ""
	resetAt := ""
	usageLimited := len(rejectedBuckets) > 0
	var maxBucketReset int64
	for _, ts := range rejectedBuckets {
		if ts > maxBucketReset {
			maxBucketReset = ts
		}
	}
	_, trIsError := protocol.FormatErrorTerminalReason(tr, strings.TrimSpace(res.Result))
	needsErr := tr == "aborted_tools" || tr == "aborted_streaming" || trIsError ||
		res.IsError || res.APIErrorStatus == 429 || res.APIErrorStatus == 529 || res.APIErrorStatus == 403 ||
		(res.Subtype != "" && res.Subtype != "success") ||
		(usageLimited && strings.EqualFold(strings.TrimSpace(res.LocalCommand), "compact"))
	if needsErr {
		status, errMsg, resetAt = protocol.FormatTurnErrorDetailed(res.Subtype, res.Result, res.Errors, res.TerminalReason, res.APIErrorStatus, time.Now())
		if usageLimited && errMsg == "" {
			status = "failed"
			errMsg = "Claude API rate limit reached. Try again later."
		}
	}
	if maxBucketReset > 0 {
		bucketRFC := time.Unix(maxBucketReset, 0).UTC().Format(time.RFC3339)
		if resetAt == "" {
			resetAt = bucketRFC
		} else if existingT, err := time.Parse(time.RFC3339, resetAt); err == nil && time.Unix(maxBucketReset, 0).After(existingT) {
			resetAt = bucketRFC
		}
	}
	if status == "failed" {
		for _, e := range res.Errors {
			if protocol.DetectConversationMissing(e) {
				errMsg = e
				break
			}
		}
	}
	return status, errMsg, resetAt
}

func (s *Session) maybeEmitFallbackResultAssistant(res *protocol.ResultFrame, snap *claudeResultTurnSnapshot, status string) {
	if status != "completed" || snap.emittedText {
		return
	}
	fb := strings.TrimSpace(res.Result)
	if snap.priorFallbackText != "" {
		if fb != "" {
			fb = snap.priorFallbackText + "\n\n" + fb
		} else {
			fb = snap.priorFallbackText
		}
	}
	if fb == "" || strings.EqualFold(strings.TrimSpace(res.LocalCommand), "compact") {
		return
	}
	s.mu.Lock()
	s.stream.itemSeq++
	itemID := fmt.Sprintf("%s-assistant-%d", snap.turnID, s.stream.itemSeq)
	s.mu.Unlock()
	nowMs := time.Now().UnixMilli()
	s.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  snap.nativeID,
		TurnID:    snap.turnID,
		ItemID:    itemID,
		Status:    "completed",
		Item: &agentproto.TurnItem{
			ID:            itemID,
			Kind:          "assistant",
			Text:          fb,
			Status:        "completed",
			StartedAtMs:   nowMs,
			CompletedAtMs: nowMs,
		},
	})
}

func (s *Session) finalizeClaudeResultUsage(res *protocol.ResultFrame, snap *claudeResultTurnSnapshot, ledgerDelta *protocol.LedgerDeltaUsage) {
	priorSegUsage := snap.priorSegUsage
	priorLedgerUsage := snap.priorLedgerUsage
	priorLedgerValid := snap.priorLedgerValid
	nativeID, turnID := snap.nativeID, snap.turnID
	ctxWindow, cacheTTL := snap.ctxWindow, snap.cacheTTL
	hasSubagents, rootModels := snap.hasSubagents, snap.rootModels
	hadCompactionTokens := snap.hadCompactionTokens
	if res.Usage != nil || ledgerDelta != nil || priorSegUsage.InputTokens > 0 || priorSegUsage.OutputTokens > 0 || hadCompactionTokens {
		var inTok, cachedTok, cacheCreateTok, outTok, reasoningTok int64
		var rawIn, rawOut, rawCacheRead int64
		var iterations []protocol.UsageIteration
		usageStatus := "complete"
		if res.Usage != nil {
			if res.Usage.InputTokens == nil || res.Usage.OutputTokens == nil {
				usageStatus = "partial"
			}
			if res.Usage.InputTokens != nil {
				rawIn = *res.Usage.InputTokens
			}
			if res.Usage.OutputTokens != nil {
				rawOut = *res.Usage.OutputTokens
			}
			cacheCreateTok = res.Usage.CacheCreationInputTokens
			rawCacheRead = res.Usage.CacheReadInputTokens
			iterations = res.Usage.Iterations
			inTok = rawIn + cacheCreateTok + rawCacheRead
			cachedTok = rawCacheRead
			outTok = rawOut
			if res.Usage.OutputTokensDetails != nil && res.Usage.OutputTokensDetails.ThinkingTokens > 0 {
				reasoningTok = res.Usage.OutputTokensDetails.ThinkingTokens
			}
		} else {
			usageStatus = "partial"
		}
		inTok += priorSegUsage.InputTokens
		cachedTok += priorSegUsage.CachedTokens
		outTok += priorSegUsage.OutputTokens
		reasoningTok += priorSegUsage.ReasoningTokens
		reasoningTok = min(outTok, reasoningTok)

		totalIn := inTok
		totalOut := outTok
		var otherUsage *agentproto.TokenUsagePair
		if priorLedgerValid && ledgerDelta != nil {
			combLedgerIn := priorLedgerUsage.InputTokens + ledgerDelta.InputTokens
			combLedgerOut := priorLedgerUsage.OutputTokens + ledgerDelta.OutputTokens
			if combLedgerIn > inTok || combLedgerOut > outTok {
				otherUsage = &agentproto.TokenUsagePair{
					InputTokens:  max(0, combLedgerIn-inTok),
					OutputTokens: max(0, combLedgerOut-outTok),
				}
			}
			if combLedgerIn > totalIn {
				totalIn = combLedgerIn
			}
			if combLedgerOut > totalOut {
				totalOut = combLedgerOut
			}
		}
		turnTotal := totalIn + totalOut

		s.commitAndEmitResultTokenUsage(claudeResultUsageCommit{
			nativeID:       nativeID,
			turnID:         turnID,
			subtype:        res.Subtype,
			isError:        res.IsError,
			localCommand:   res.LocalCommand,
			durationAPIMs:  res.DurationAPIMs,
			inTok:          inTok,
			cachedTok:      cachedTok,
			cacheCreateTok: cacheCreateTok,
			outTok:         outTok,
			reasoningTok:   reasoningTok,
			totalIn:        totalIn,
			totalOut:       totalOut,
			turnTotal:      turnTotal,
			iterations:     iterations,
			rawIn:          rawIn,
			rawOut:         rawOut,
			rawCacheRead:   rawCacheRead,
			ctxWindow:      ctxWindow,
			usageStatus:    usageStatus,
			otherUsage:     otherUsage,
			cacheTTL:       cacheTTL,
			hasSubagents:   hasSubagents,
			rootModels:     rootModels,
		})
		return
	}
	s.mu.Lock()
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
}

// withoutNotices gives Kong its notices back among the messages that Claude did
// not read, and returns the rest, which the user wrote.
func (s *Session) withoutNotices(unread []pendingClaudeSteer) []pendingClaudeSteer {
	return slices.DeleteFunc(unread, func(st pendingClaudeSteer) bool {
		return s.driver.svc != nil && s.driver.svc.TakeBackNotice(s.sessionID, st.req.ClientMessageID)
	})
}

func (s *Session) finishClaudeResultTurnAndSteers(snap *claudeResultTurnSnapshot, status, errMsg, resetAt string) {
	s.mu.Lock()
	unreadSteers := append([]pendingClaudeSteer(nil), s.turn.pendingSteers...)
	s.turn.pendingSteers = nil
	s.turn.announcedLimits = nil
	budget := s.usage.attachmentBudget
	s.mu.Unlock()

	shouldRequeueUnread := len(unreadSteers) > 0 && (snap.echoMode != "" || status == "interrupted" || status == "cancelled")
	if shouldRequeueUnread && budget != nil {
		for _, st := range unreadSteers {
			budget.Refund(st.uuid)
		}
	} else if !shouldRequeueUnread && budget != nil {
		for _, st := range unreadSteers {
			budget.Commit(st.uuid)
		}
	}

	s.emitEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: s.sessionID,
		ThreadID:  snap.nativeID,
		TurnID:    snap.turnID,
		Status:    status,
		Error:     errMsg,
		ResetAt:   resetAt,
	})
	if snap.armedHeldWakeup {
		s.emitEvent(agentproto.SessionEvent{
			Type:                    "background_tasks_changed",
			SessionID:               s.sessionID,
			ThreadID:                snap.nativeID,
			TurnID:                  snap.turnID,
			BackgroundTaskCount:     0,
			BackgroundWakeupPending: true,
		})
	}
	if shouldRequeueUnread {
		if status == "interrupted" || status == "cancelled" {
			var texts []string
			for _, st := range s.withoutNotices(unreadSteers) {
				if p := strings.TrimSpace(st.req.Prompt); p != "" {
					texts = append(texts, p)
				}
			}
			if len(texts) > 0 {
				s.emitEvent(agentproto.SessionEvent{
					Type:      "warning",
					SessionID: s.sessionID,
					ThreadID:  snap.nativeID,
					TurnID:    snap.turnID,
					Text:      "Claude stopped before reading your steered message: " + strings.Join(texts, " / "),
				})
			}
		} else if s.driver.onUnreadSteer != nil {
			for _, st := range unreadSteers {
				s.driver.onUnreadSteer(s.sessionID, st.req)
			}
		}
	}
	if snap.checkMCP && snap.proc != nil && snap.proc.Alive() {
		go s.checkExternalMCPAuthAsync(snap.proc)
	}
	if snap.doneCh != nil {
		close(snap.doneCh)
	}
	s.armIdleTimer()
}
