//go:build !ios && !android

package claude

import (
	"encoding/json"
	"fmt"
	"kong/internal/agentsvc"
	"slices"
	"strings"
	"time"
)

type claudeResultFrameUsage struct {
	InputTokens              *int64                 `json:"input_tokens"`
	CacheCreationInputTokens int64                  `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64                  `json:"cache_read_input_tokens"`
	OutputTokens             *int64                 `json:"output_tokens"`
	Iterations               []claudeUsageIteration `json:"iterations,omitempty"`
	OutputTokensDetails      *struct {
		ThinkingTokens int64 `json:"thinking_tokens"`
	} `json:"output_tokens_details,omitempty"`
}

type claudeResultFrame struct {
	Subtype          string                  `json:"subtype"`
	IsError          bool                    `json:"is_error"`
	Result           string                  `json:"result"`
	Errors           []string                `json:"errors"`
	TerminalReason   string                  `json:"terminal_reason,omitempty"`
	APIErrorStatus   int                     `json:"api_error_status,omitempty"`
	LocalCommand     string                  `json:"local_command,omitempty"`
	NumTurns         *int                    `json:"num_turns,omitempty"`
	DurationAPIMs    int64                   `json:"duration_api_ms,omitempty"`
	SessionID        string                  `json:"session_id"`
	UserMessageUUID  string                  `json:"user_message_uuid,omitempty"`
	UserMessageUUIDs []string                `json:"user_message_uuids,omitempty"`
	ModelUsage       json.RawMessage         `json:"modelUsage,omitempty"`
	Usage            *claudeResultFrameUsage `json:"usage"`
}

type claudeResultTurnSnapshot struct {
	ctxWindow           *int64
	turnID              string
	nativeID            string
	doneCh              chan struct{}
	proc                *liveClaudeProcess
	priorSegUsage       claudeTurnUsageAccum
	priorLedgerUsage    LedgerDeltaUsage
	priorFallbackText   string
	openCompactID       string
	echoMode            string
	cacheTTL            int64
	rootModels          []string
	rejectedBuckets     map[string]int64
	tails               []*activeTaskTail
	priorLedgerValid    bool
	emittedText         bool
	checkMCP            bool
	hasSubagents        bool
	hadCompactionTokens bool
}

func (s *Session) finishSteeredAbortedSegmentLocked(res *claudeResultFrame, ledgerDelta *LedgerDeltaUsage) {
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
	if txt := strings.TrimSpace(res.Result); txt != "" {
		if s.usage.steeredFallbackText != "" {
			s.usage.steeredFallbackText += "\n\n" + txt
		} else {
			s.usage.steeredFallbackText = txt
		}
	}
	turnID := s.turn.activeTurnID
	nativeID := s.nativeThreadID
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
	s.flushOpenStreamItemWithStatus(nativeID, turnID, "interrupted")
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
	}
	if turnID != "" {
		s.turn.lastTurnID = turnID
	}
	s.turn.activeTurnID = ""
	s.turn.activeTurnDone = nil
	s.turn.activePromptUUID = ""
	s.turn.promptStartedSeen = false
	s.turn.steersClosed = true
	s.turn.userInterrupted = false
	s.turn.wasSteered = false
	s.turn.heldResult = nil
	s.usage.steeredSegmentUsage = claudeTurnUsageAccum{}
	s.usage.steeredLedgerUsage = LedgerDeltaUsage{}
	s.usage.steeredLedgerValid = true
	s.usage.steeredFallbackText = ""
	s.stream.emittedAssistantText = false
	s.stream.compactionItemID = ""
	s.turn.rejectedRateLimits = nil
	s.tasks.inFlightTools = nil
	for tid := range s.tasks.inFlightSubagents {
		if _, isBg := s.tasks.activeBgTasks[tid]; !isBg {
			delete(s.tasks.inFlightSubagents, tid)
		}
	}
	s.reconcileTurnSubagentMetaLocked()
	s.tasks.foregroundTasks = nil
	s.tasks.workflowStates = nil
	s.stream.streamBlocks = nil
	s.tasks.turnHasSubagents = false
	s.tasks.turnRootModels = nil
	s.stopRetryBudgetTimerLocked()
	s.stopUnansweredTimerLocked()
	snap.tails = s.detachAllTaskTailsLocked()
	s.stream.streamedThinking = false
	s.stream.streamedText = false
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
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  snap.nativeID,
		TurnID:    snap.turnID,
		ItemID:    snap.openCompactID,
		Status:    st,
		Item: &agentsvc.TurnItem{
			ID:     snap.openCompactID,
			Kind:   "compaction",
			Status: st,
		},
	})
}

func resolveClaudeResultTurnStatus(res *claudeResultFrame, tr string, rejectedBuckets map[string]int64) (string, string, string) {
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
	_, trIsError := formatClaudeErrorTerminalReason(tr, strings.TrimSpace(res.Result))
	needsErr := tr == "aborted_tools" || tr == "aborted_streaming" || trIsError ||
		res.IsError || res.APIErrorStatus == 429 || res.APIErrorStatus == 529 || res.APIErrorStatus == 403 ||
		(res.Subtype != "" && res.Subtype != "success") ||
		(usageLimited && strings.EqualFold(strings.TrimSpace(res.LocalCommand), "compact"))
	if needsErr {
		status, errMsg, resetAt = FormatTurnErrorDetailed(res.Subtype, res.Result, res.Errors, res.TerminalReason, res.APIErrorStatus, time.Now())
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
			if DetectClaudeConversationMissing(e) {
				errMsg = e
				break
			}
		}
	}
	return status, errMsg, resetAt
}

func (s *Session) maybeEmitFallbackResultAssistant(res *claudeResultFrame, snap *claudeResultTurnSnapshot, status string) {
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
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  snap.nativeID,
		TurnID:    snap.turnID,
		ItemID:    itemID,
		Status:    "completed",
		Item: &agentsvc.TurnItem{
			ID:            itemID,
			Kind:          "assistant",
			Text:          fb,
			Status:        "completed",
			StartedAtMs:   nowMs,
			CompletedAtMs: nowMs,
		},
	})
}

func (s *Session) finalizeClaudeResultUsage(res *claudeResultFrame, snap *claudeResultTurnSnapshot, ledgerDelta *LedgerDeltaUsage) {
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
		var iterations []claudeUsageIteration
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
		// Clamp thinking tokens ONCE against summed output tokens (T3 Code ClaudeTurnTokenUsage:39-48).
		reasoningTok = min(outTok, reasoningTok)

		// Include subagent + compaction work captured by process-wide modelUsage ledger delta,
		// propagating nil if any steered segment had an invalid/backwards ledger delta.
		totalIn := inTok
		totalOut := outTok
		var otherUsage *agentsvc.TokenUsagePair
		if priorLedgerValid && ledgerDelta != nil {
			combLedgerIn := priorLedgerUsage.InputTokens + ledgerDelta.InputTokens
			combLedgerOut := priorLedgerUsage.OutputTokens + ledgerDelta.OutputTokens
			if combLedgerIn > inTok || combLedgerOut > outTok {
				otherUsage = &agentsvc.TokenUsagePair{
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
	} else {
		s.mu.Lock()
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
	}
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

	s.emitEvent(agentsvc.SessionEvent{
		Type:      "turn_completed",
		SessionID: s.sessionID,
		ThreadID:  snap.nativeID,
		TurnID:    snap.turnID,
		Status:    status,
		Error:     errMsg,
		ResetAt:   resetAt,
	})
	if shouldRequeueUnread {
		if status == "interrupted" || status == "cancelled" {
			var texts []string
			for _, st := range unreadSteers {
				if p := strings.TrimSpace(st.req.Prompt); p != "" {
					texts = append(texts, p)
				}
			}
			if len(texts) > 0 {
				s.emitEvent(agentsvc.SessionEvent{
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
