//go:build !ios && !android

package claude

import (
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"time"
)

func claudeStreamUsageFromFrame(model string, u *protocol.StreamMessageUsage) claudeStreamMessageUsage {
	var thinkTok, eph1h, eph5m int64
	if u.OutputTokensDetails != nil && u.OutputTokensDetails.ThinkingTokens > 0 {
		thinkTok = u.OutputTokensDetails.ThinkingTokens
	}
	if u.CacheCreation != nil {
		eph1h = u.CacheCreation.Ephemeral1hInputTokens
		eph5m = u.CacheCreation.Ephemeral5mInputTokens
	}
	return claudeStreamMessageUsage{
		Model:                    model,
		InputTokens:              u.InputTokens,
		CacheCreationInputTokens: u.CacheCreationInputTokens,
		CacheReadInputTokens:     u.CacheReadInputTokens,
		OutputTokens:             u.OutputTokens,
		ThinkingTokens:           thinkTok,
		Ephemeral1hInputTokens:   eph1h,
		Ephemeral5mInputTokens:   eph5m,
		Iterations:               u.Iterations,
	}
}

func (s *Session) prepareAssistantStepUsageLocked(msgID, model string, u *protocol.StreamMessageUsage) (*claudeStreamMessageUsage, bool, string) {
	if u == nil {
		return nil, false, ""
	}
	sameMsg := s.usage.curMsgUsage != nil && (msgID == "" || s.usage.curMsgID == "" || s.usage.curMsgID == msgID)
	snapUsage := claudeStreamUsageFromFrame(model, u)
	if !sameMsg {
		s.commitActiveStepToTurnCumLocked()
		s.usage.curMsgID = msgID
		s.usage.curMsgStepCounted = false
		s.usage.curMsgUsage = nil
		s.usage.stepMeasured = false
		return &snapUsage, true, agentsvc.TokenUsageStatusStepFinal
	}
	curCopy := *s.usage.curMsgUsage
	curInTok, _, _ := protocol.ExtractContextTokens(curCopy.Iterations, curCopy.InputTokens, curCopy.CacheCreationInputTokens, curCopy.CacheReadInputTokens, curCopy.OutputTokens)
	snapInTok, _, _ := protocol.ExtractContextTokens(snapUsage.Iterations, snapUsage.InputTokens, snapUsage.CacheCreationInputTokens, snapUsage.CacheReadInputTokens, snapUsage.OutputTokens)
	if (curInTok <= 0 && snapInTok > 0) || snapUsage.OutputTokens > curCopy.OutputTokens {
		merged := snapUsage
		if merged.Model == "" {
			merged.Model = curCopy.Model
		}
		if curInTok > 0 && snapInTok <= 0 {
			merged.InputTokens = curCopy.InputTokens
			merged.CacheCreationInputTokens = curCopy.CacheCreationInputTokens
			merged.CacheReadInputTokens = curCopy.CacheReadInputTokens
		}
		if curCopy.OutputTokens > merged.OutputTokens {
			merged.OutputTokens = curCopy.OutputTokens
		}
		if curCopy.ThinkingTokens > merged.ThinkingTokens {
			merged.ThinkingTokens = curCopy.ThinkingTokens
		}
		if merged.Ephemeral1hInputTokens == 0 {
			merged.Ephemeral1hInputTokens = curCopy.Ephemeral1hInputTokens
		}
		if merged.Ephemeral5mInputTokens == 0 {
			merged.Ephemeral5mInputTokens = curCopy.Ephemeral5mInputTokens
		}
		if len(merged.Iterations) == 0 {
			merged.Iterations = curCopy.Iterations
		}
		return &merged, !s.usage.curMsgStepCounted, agentsvc.TokenUsageStatusStepSync
	}
	return nil, false, ""
}

func (s *Session) handleStreamEvent(ev protocol.StreamEvent) {
	if strings.TrimSpace(ev.MetaData.ParentToolUseID) != "" {
		return
	}

	s.mu.Lock()
	turnID := s.turn.activeTurnID
	nativeID := s.nativeThreadID
	if s.stream.streamBlocks == nil {
		s.stream.streamBlocks = make(map[int]*claudeStreamBlockState)
	}
	s.mu.Unlock()

	if turnID == "" {
		isSyntheticStart := ev.Event.Type == "message_start" &&
			ev.Event.Message != nil &&
			strings.EqualFold(strings.TrimSpace(ev.Event.Message.Model), "<synthetic>")
		if !isSyntheticStart &&
			(ev.Event.Type == "message_start" ||
				ev.Event.Type == "content_block_start" ||
				ev.Event.Type == "content_block_delta") {
			turnID, nativeID = s.ensureAutonomousTurn()
		}
	}

	switch ev.Event.Type {
	case "message_start":
		s.handleStreamMessageStart(nativeID, turnID, ev.Event.Message)
	case "message_delta":
		s.handleStreamMessageDelta(nativeID, turnID, ev.Event.Usage)
	case "content_block_start":
		if cb := ev.Event.ContentBlock; cb != nil {
			s.handleStreamContentBlockStart(nativeID, turnID, ev.Event.Index, cb)
		}
	case "content_block_stop":
		s.handleStreamContentBlockStop(nativeID, turnID, ev.Event.Index)
	case "content_block_delta":
		s.handleStreamContentBlockDelta(nativeID, turnID, ev.Event.Index, ev.Event.Delta)
	}
}

func (s *Session) effectiveStreamModelLocked() string {
	var m string
	if s.usage.curMsgUsage != nil {
		m = s.usage.curMsgUsage.Model
	}
	return agentsvc.FirstNonEmptyString(strings.TrimSpace(m), s.model)
}

func (s *Session) handleStreamContentBlockStop(nativeID, turnID string, idx int) {
	s.mu.Lock()
	st := s.stream.streamBlocks[idx]
	deferred := st != nil && st.deferred
	s.mu.Unlock()
	if deferred {
		return
	}
	s.flushOpenStreamItem(nativeID, turnID)
}

func (s *Session) handleStreamContentBlockStart(nativeID, turnID string, idx int, cb *protocol.StreamContentBlock) {
	st := &claudeStreamBlockState{blockType: cb.Type}
	switch cb.Type {
	case "thinking":
		s.flushDeferredClaudeThinking(nativeID, turnID)
		s.mu.Lock()
		effModel := s.effectiveStreamModelLocked()
		s.stream.streamThinkingCount++
		s.stream.streamPromotedThinking = ""
		if protocol.WritesUpdatesAsThinking(effModel) && s.stream.streamThinkingCount >= 2 {
			st.deferred = true
			if cb.Thinking != "" {
				st.streamed = true
				st.text = cb.Thinking
				s.stream.deferredThinkingText += cb.Thinking
			}
			s.stream.streamBlocks[idx] = st
			s.mu.Unlock()
			return
		}
		if cb.Thinking != "" {
			s.stream.streamedThinking = true
			st.streamed = true
			st.text = cb.Thinking
		}
		s.stream.streamBlocks[idx] = st
		s.mu.Unlock()
		if cb.Thinking != "" {
			s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", cb.Thinking)
		}
	case "tool_use":
		s.mu.Lock()
		s.stream.streamBlocks[idx] = st
		promote := ""
		if strings.TrimSpace(s.stream.deferredThinkingText) != "" {
			promote = s.stream.deferredThinkingText
			s.stream.deferredThinkingText = ""
			s.stream.streamPromotedThinking = promote
			s.stream.lastThinkingPromoted = true
		}
		s.mu.Unlock()
		if promote != "" {
			s.emitPromotedClaudeThinking(nativeID, turnID, promote)
		}
	case "text":
		s.flushDeferredClaudeThinking(nativeID, turnID)
		s.mu.Lock()
		if cb.Text != "" {
			s.stream.streamedText = true
			st.streamed = true
			st.text = cb.Text
		}
		s.stream.streamBlocks[idx] = st
		s.mu.Unlock()
		if cb.Text != "" {
			s.streamTextChunk(nativeID, turnID, "assistant", "agent_delta", cb.Text)
		}
	default:
		s.flushDeferredClaudeThinking(nativeID, turnID)
		s.mu.Lock()
		s.stream.streamBlocks[idx] = st
		s.mu.Unlock()
	}
}

func (s *Session) handleStreamContentBlockDelta(nativeID, turnID string, idx int, d protocol.StreamDelta) {
	switch d.Type {
	case "thinking_delta":
		if d.Thinking == "" {
			return
		}
		s.mu.Lock()
		st := s.stream.streamBlocks[idx]
		if st == nil {
			effModel := s.effectiveStreamModelLocked()
			s.stream.streamThinkingCount++
			st = &claudeStreamBlockState{
				blockType: "thinking",
				deferred:  protocol.WritesUpdatesAsThinking(effModel) && s.stream.streamThinkingCount >= 2,
			}
			s.stream.streamBlocks[idx] = st
		}
		st.streamed = true
		st.text += d.Thinking
		if st.deferred {
			s.stream.deferredThinkingText += d.Thinking
			s.mu.Unlock()
			return
		}
		s.stream.streamedThinking = true
		s.mu.Unlock()
		s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", d.Thinking)
	case "text_delta":
		if d.Text == "" {
			return
		}
		s.flushDeferredClaudeThinking(nativeID, turnID)
		s.mu.Lock()
		s.stream.streamedText = true
		if st := s.stream.streamBlocks[idx]; st != nil {
			st.streamed = true
			st.text += d.Text
		} else {
			s.stream.streamBlocks[idx] = &claudeStreamBlockState{blockType: "text", streamed: true, text: d.Text}
		}
		s.mu.Unlock()
		s.streamTextChunk(nativeID, turnID, "assistant", "agent_delta", d.Text)
	}
}

func (s *Session) handleStreamMessageStart(nativeID, turnID string, msg *protocol.StreamMessage) {
	s.flushDeferredClaudeThinking(nativeID, turnID)
	var msgID, msgModel string
	if msg != nil {
		msgID = strings.TrimSpace(msg.ID)
		msgModel = strings.TrimSpace(msg.Model)
	}
	isSynthetic := strings.EqualFold(msgModel, "<synthetic>")
	s.mu.Lock()
	s.stopRetryBudgetTimerLocked()
	s.stream.streamBlocks = make(map[int]*claudeStreamBlockState)
	s.stream.streamThinkingCount = 0
	s.stream.streamPromotedThinking = ""
	s.stream.streamedThinking = false
	s.stream.streamedText = false
	if !isSynthetic {
		s.commitActiveStepToTurnCumLocked()
		s.usage.curMsgID = msgID
		s.usage.curMsgStepCounted = false
		s.usage.curMsgUsage = &claudeStreamMessageUsage{Model: msgModel}
		s.usage.stepMeasured = false
		if s.usage.stepStartedAt.IsZero() {
			s.usage.stepStartedAt = time.Now()
		}
		if msgModel != "" {
			if s.tasks.turnRootModels == nil {
				s.tasks.turnRootModels = make(map[string]bool)
			}
			s.tasks.turnRootModels[msgModel] = true
		}
	}
	s.mu.Unlock()
	if msg != nil && !isSynthetic && msg.Usage != nil {
		s.recordClaudeStepUsage(nativeID, turnID, claudeStreamUsageFromFrame(msgModel, msg.Usage), true, agentsvc.TokenUsageStatusStepStart)
	}
}

func (s *Session) handleStreamMessageDelta(nativeID, turnID string, u *protocol.StreamDeltaUsage) {
	if u == nil {
		return
	}
	s.mu.Lock()
	if s.usage.curMsgUsage == nil {
		s.mu.Unlock()
		return
	}
	merged := *s.usage.curMsgUsage
	if u.InputTokens != nil {
		merged.InputTokens = *u.InputTokens
	}
	if u.CacheCreationInputTokens != nil {
		merged.CacheCreationInputTokens = *u.CacheCreationInputTokens
	}
	if u.CacheReadInputTokens != nil {
		merged.CacheReadInputTokens = *u.CacheReadInputTokens
	}
	if u.OutputTokens > merged.OutputTokens {
		merged.OutputTokens = u.OutputTokens
	}
	if u.OutputTokensDetails != nil && u.OutputTokensDetails.ThinkingTokens > merged.ThinkingTokens {
		merged.ThinkingTokens = u.OutputTokensDetails.ThinkingTokens
	}
	if len(u.Iterations) > 0 {
		merged.Iterations = u.Iterations
	}
	isNewStep := !s.usage.curMsgStepCounted
	stepStatus := agentsvc.TokenUsageStatusStepSync
	if !s.usage.stepMeasured {
		stepStatus = agentsvc.TokenUsageStatusStepFinal
	}
	s.mu.Unlock()
	s.recordClaudeStepUsage(nativeID, turnID, merged, isNewStep, stepStatus)
}

func (s *Session) commitActiveStepToTurnCumLocked() {
	if s.usage.lastStepUsage == nil {
		return
	}
	st := s.usage.lastStepUsage
	s.usage.turnStepCum.InputTokens += st.LastInputTokens
	s.usage.turnStepCum.CachedInputTokens += st.LastCachedInputTokens
	s.usage.turnStepCum.OutputTokens += st.LastOutputTokens
	s.usage.turnStepCum.ReasoningOutputTokens += st.LastReasoningOutputTokens
	s.usage.turnStepCum.TotalTokens += st.LastTurnTotalTokens
	if s.usage.curMsgUsage != nil && s.usage.curMsgUsage.CacheCreationInputTokens > 0 {
		s.usage.turnStepCum.CacheCreationTokens += s.usage.curMsgUsage.CacheCreationInputTokens
	}
	s.usage.lastStepUsage = nil
}

func (s *Session) recordClaudeStepUsage(nativeID, turnID string, u claudeStreamMessageUsage, isNewStep bool, stepStatus string) {
	inTok, cachedTok, outTok := protocol.ExtractContextTokens(u.Iterations, u.InputTokens, u.CacheCreationInputTokens, u.CacheReadInputTokens, u.OutputTokens)
	s.mu.Lock()
	cp := u
	if inTok <= 0 {
		if s.usage.curMsgUsage == nil {
			s.usage.curMsgUsage = &cp
		}
		s.mu.Unlock()
		return
	}
	s.usage.curMsgUsage = &cp
	s.usage.hasCompactionTokens = false
	s.usage.compactionTokens = 0
	cumStepIn := max(u.InputTokens, 0) + max(u.CacheCreationInputTokens, 0) + max(u.CacheReadInputTokens, 0)
	if cumStepIn <= 0 {
		cumStepIn = inTok
	}
	cumStepCached := min(max(u.CacheReadInputTokens, 0), cumStepIn)
	cumStepOut := max(u.OutputTokens, 0)
	if cumStepOut <= 0 {
		cumStepOut = outTok
	}
	reasonTok := min(max(u.ThinkingTokens, 0), outTok)

	if u.Ephemeral1hInputTokens > 0 {
		s.usage.promptCacheTTLMs = int64(time.Hour / time.Millisecond)
	} else if u.Ephemeral5mInputTokens > 0 {
		s.usage.promptCacheTTLMs = int64(5 * time.Minute / time.Millisecond)
	}
	if isNewStep && !s.usage.curMsgStepCounted {
		s.tasks.turnStepCount++
		s.usage.curMsgStepCounted = true
	}
	var stepDurationMs int64
	if stepStatus == agentsvc.TokenUsageStatusStepFinal {
		if !s.usage.stepMeasured && !s.usage.stepStartedAt.IsZero() {
			if d := time.Since(s.usage.stepStartedAt); d > 0 {
				stepDurationMs = max(int64(1), d.Milliseconds())
				s.usage.turnMeasuredSteps++
			}
		}
		s.usage.stepStartedAt = time.Time{}
		s.usage.stepMeasured = true
	}
	speedModel := strings.TrimSpace(u.Model)
	if speedModel == "" || strings.EqualFold(speedModel, "<synthetic>") {
		speedModel = strings.TrimSpace(s.model)
	}
	if strings.EqualFold(speedModel, "<synthetic>") || strings.EqualFold(speedModel, "unknown") {
		speedModel = ""
	}
	ctxWin := s.resolveContextWindowLocked(nil)
	stepSnap := &agentproto.TokenUsageSnapshot{
		LastTurnTotalTokens:       inTok + outTok,
		LastInputTokens:           inTok,
		LastCachedInputTokens:     cachedTok,
		LastOutputTokens:          outTok,
		LastReasoningOutputTokens: reasonTok,
		SpeedModel:                speedModel,
		ModelContextWindow:        ctxWin,
		PromptCacheTTLMs:          s.usage.promptCacheTTLMs,
	}
	s.usage.lastStepUsage = stepSnap
	cum := s.usage.cumUsage
	stepCum := s.usage.turnStepCum
	cacheTTL := s.usage.promptCacheTTLMs
	s.mu.Unlock()

	emitSnap := &agentproto.TokenUsageSnapshot{
		TotalTokens:               max(cum.TotalTokens, cum.TotalTokens+stepCum.TotalTokens+cumStepIn+cumStepOut),
		InputTokens:               cum.InputTokens + stepCum.InputTokens + cumStepIn,
		CachedInputTokens:         cum.CachedInputTokens + stepCum.CachedInputTokens + cumStepCached,
		CacheCreationTokens:       cum.CacheCreationTokens + stepCum.CacheCreationTokens + max(u.CacheCreationInputTokens, 0),
		OutputTokens:              cum.OutputTokens + stepCum.OutputTokens + cumStepOut,
		ReasoningOutputTokens:     cum.ReasoningOutputTokens + stepCum.ReasoningOutputTokens + reasonTok,
		LastTurnTotalTokens:       stepSnap.LastTurnTotalTokens,
		LastInputTokens:           stepSnap.LastInputTokens,
		LastCachedInputTokens:     stepSnap.LastCachedInputTokens,
		LastOutputTokens:          stepSnap.LastOutputTokens,
		LastReasoningOutputTokens: stepSnap.LastReasoningOutputTokens,
		SpeedModel:                speedModel,
		ModelContextWindow:        ctxWin,
		PromptCacheTTLMs:          cacheTTL,
	}
	agentsvc.EmitTokenUsage(s.emitEvent, s.emitStep, agentsvc.TokenUsageEmitInput{
		SessionID:  s.sessionID,
		NativeID:   nativeID,
		TurnID:     turnID,
		Status:     stepStatus,
		DurationMs: stepDurationMs,
		Usage:      emitSnap,
		TurnTotal:  stepCum.TotalTokens + cumStepIn + cumStepOut,
	})
}

// PromptCacheTTLMs returns the latest observed prompt-cache TTL (1h or 5m in ms) from Claude stream usage.
func (s *Session) PromptCacheTTLMs() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.usage.promptCacheTTLMs
}

// resolveContextWindowLocked resolves context capacity preferring the current frame's
// modelUsage, then explicit 200K/1M selection, cached windows, and catalog defaults.
func (s *Session) resolveContextWindowLocked(reportedWindows map[string]int64) *int64 {
	lookupWindow := func(windows map[string]int64, key string) int64 {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" || len(windows) == 0 {
			return 0
		}
		if w := windows[trimmed]; w > 0 {
			return w
		}
		// Claude Code drops trailing `[1m]` from Claude model IDs in result.modelUsage
		// (e.g. `anthropic/claude-opus-5-5[1m]` -> `anthropic/claude-opus-5-5`), while
		// non-Claude gateway models keep the suffix (#46029).
		if stripped := stripClaudeContextWindowSuffix(trimmed); stripped != "" && stripped != trimmed {
			if w := windows[stripped]; w > 0 {
				return w
			}
		}
		return 0
	}
	for _, key := range []string{s.model, s.procState.startedWithModel} {
		if w := lookupWindow(reportedWindows, key); w > 0 {
			v := w
			return &v
		}
	}
	wantCanon := agentproto.ResolveClaudeReportedModelSlug(s.model)
	var reportedMatched int64
	for k, w := range reportedWindows {
		if w <= 0 {
			continue
		}
		if wantCanon != "" && agentproto.ResolveClaudeReportedModelSlug(k) == wantCanon && w > reportedMatched {
			reportedMatched = w
		}
	}
	if reportedMatched > 0 {
		return &reportedMatched
	}

	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(s.model)), "[1m]") {
		if w := lookupWindow(s.usage.contextWindows, s.model); w > 0 {
			v := w
			return &v
		}
		v := int64(1_000_000)
		return &v
	}
	switch strings.ToLower(strings.TrimSpace(s.contextWindow)) {
	case "1m", "1000000":
		v := int64(1_000_000)
		return &v
	case "200k", "200000":
		v := int64(200_000)
		return &v
	}

	for _, key := range []string{s.model, s.procState.startedWithModel} {
		if w := lookupWindow(s.usage.contextWindows, key); w > 0 {
			v := w
			return &v
		}
	}
	var cachedMatched int64
	for k, w := range s.usage.contextWindows {
		if w <= 0 {
			continue
		}
		if wantCanon != "" && agentproto.ResolveClaudeReportedModelSlug(k) == wantCanon && w > cachedMatched {
			cachedMatched = w
		}
	}
	if cachedMatched > 0 {
		return &cachedMatched
	}

	if w := agentproto.ResolveClaudeEffectiveContextTokens(s.model, s.contextWindow); w > 0 {
		return &w
	}
	var maxWin int64
	for _, w := range reportedWindows {
		if w > maxWin {
			maxWin = w
		}
	}
	if maxWin > 0 {
		return &maxWin
	}
	return nil
}
