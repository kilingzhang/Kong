//go:build !ios && !android

package acp

import (
	"encoding/json"
	"kong/internal/agentproto"
	"strings"
	"time"

	"github.com/kilingzhang/acp-sdk-go/protocol"
	"kong/internal/agentsvc"
)

func (s *Session) handleSessionToolCallUpdate(tc protocol.ToolCallUpdate, turnID, nativeID string) {
	toolCallID := strings.TrimSpace(tc.ToolCallID)
	if toolCallID == "" {
		return
	}
	status := strings.ToLower(strings.TrimSpace(tc.Status))
	if status == "cancelled" {
		status = "interrupted"
	}
	isTerminal := status == "completed" || status == "failed" || status == "error" || status == "interrupted"

	deltaCmd, deltaCwd := protocol.ParseToolRawInput(tc.RawInput)
	nowMs := time.Now().UnixMilli()

	s.mu.Lock()
	if s.inFlightTools == nil {
		s.inFlightTools = make(map[string]inFlightACPTool)
	}
	meta, hasMeta, fromOutliving, resolvedTurnID, ok := s.lookupACPToolUpdateLocked(toolCallID, turnID, nowMs)
	if !ok {
		s.mu.Unlock()
		return
	}
	turnID = resolvedTurnID
	shouldFlushOpen := turnID != "" && !hasMeta && !s.hasOpenAssistantCodeBlockLocked()
	var flushedEv agentproto.SessionEvent
	var hasFlushed bool
	if shouldFlushOpen {
		flushedEv, hasFlushed = s.closeOpenStreamLocked(nativeID, turnID, "completed")
	}
	applyACPToolUpdateMetadata(&meta, tc, s.cwd, deltaCmd, deltaCwd)

	alreadyStarted := meta.Started
	if isTerminal {
		delete(s.inFlightTools, toolCallID)
		delete(s.bg.outlivingBgTools, toolCallID)
		delete(s.bg.carryoverSubagents, toolCallID)
		if status == "completed" && (strings.HasPrefix(toolCallID, "acp-compaction:") || strings.EqualFold(strings.TrimSpace(tc.Kind), "compaction")) {
			s.turnSawCompaction = true
			s.lastUsedTokens = 0
		}
	} else if fromOutliving {
		meta.Started = true
		s.bg.outlivingBgTools[toolCallID] = meta
	} else {
		meta.Started = true
		s.inFlightTools[toolCallID] = meta
	}
	s.mu.Unlock()
	if hasFlushed {
		s.emitEvent(flushedEv)
	}

	output, stderrText, explicitExit := protocol.ParseToolRawOutput(tc.RawOutput)
	if output == "" && len(tc.Content) > 0 {
		output = protocol.ExtractToolContentText(tc.Content)
	}
	var exitCode *int32
	var stderrTail string
	evType := "item_started"
	if isTerminal {
		evType = "item_completed"
		exitCode = explicitExit
		if meta.StepKind == agentsvc.StepKindCommand && exitCode == nil {
			// An interrupted command has no real exit status. Synthesizing 0
			// would report it as a success and clear the failure streak.
			switch status {
			case "completed":
				code := int32(0)
				exitCode = &code
			case "failed", "error":
				code := int32(1)
				exitCode = &code
			}
		}
		if exitCode != nil && *exitCode != 0 && status == "completed" {
			status = "failed"
		}
		stderrTail = stderrText
		if stderrTail == "" && (status == "failed" || status == "error" || (exitCode != nil && *exitCode != 0)) {
			stderrTail = output
		}
		stderrTail = agentsvc.CapUTF8BytesTail(stderrTail, agentsvc.MaxHandoffCommandTailBytes)
	}

	var completedAtMs, durMs int64
	if isTerminal {
		completedAtMs = nowMs
		if meta.StartedAtMs > 0 && completedAtMs > meta.StartedAtMs {
			durMs = completedAtMs - meta.StartedAtMs
		}
	}
	item := &agentproto.TurnItem{
		ID:            toolCallID,
		Kind:          meta.ItemKind,
		ToolName:      meta.ToolName,
		Command:       meta.Command,
		Query:         meta.Query,
		Cwd:           meta.Cwd,
		Output:        output,
		ExitCode:      exitCode,
		Status:        status,
		StartedAtMs:   meta.StartedAtMs,
		CompletedAtMs: completedAtMs,
		DurationMs:    durMs,
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:       evType,
		SessionID:  s.sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		ItemID:     toolCallID,
		Status:     status,
		DurationMs: durMs,
		Item:       item,
	})
	if isTerminal {
		s.emitStep(agentsvc.StepEvent{
			TurnID:     turnID,
			ItemID:     toolCallID,
			Kind:       meta.StepKind,
			ToolName:   meta.ToolName,
			Command:    meta.Command,
			Cwd:        meta.Cwd,
			ExitCode:   exitCode,
			StderrTail: stderrTail,
			Output:     output,
		})
	} else if !alreadyStarted {
		s.emitStep(agentsvc.StepEvent{
			TurnID:   turnID,
			ItemID:   toolCallID,
			Kind:     meta.StepKind,
			ToolName: meta.ToolName,
			Command:  meta.Command,
			Cwd:      meta.Cwd,
		})
	}
}

func (s *Session) handleSessionUsageUpdate(u protocol.UsageUpdate, turnID, lastTurnID, nativeID string) {
	used := u.Used
	if used <= 0 {
		used = u.UsedTokens
	}
	if used <= 0 {
		used = u.TotalTokens
	}
	hasBreakdown := u.InputTokens > 0 || u.OutputTokens > 0 || u.CachedReadTokens > 0 || u.CachedWriteTokens > 0 || u.ThoughtTokens > 0
	var inTok, cachedTok, outTok, reasonTok int64
	if hasBreakdown {
		inTok, cachedTok, outTok, reasonTok, _ = normalizeACPPromptUsage(&protocol.PromptUsage{
			InputTokens:       u.InputTokens,
			OutputTokens:      u.OutputTokens,
			CachedReadTokens:  u.CachedReadTokens,
			CachedWriteTokens: u.CachedWriteTokens,
			ThoughtTokens:     u.ThoughtTokens,
			TotalTokens:       used,
		})
		if used <= 0 {
			used = inTok + outTok
		}
	}
	if used <= 0 && u.Size <= 0 {
		return
	}

	s.mu.Lock()
	if u.Size > 0 {
		s.lastContextWindow = u.Size
	}
	if used > 0 {
		s.lastUsedTokens = used
	}
	lastCtxWin := s.lastContextWindow
	var cum agentproto.TokenUsageSnapshot
	evTurnID := turnID
	if turnID != "" {
		s.turnUsage.reported = true
		s.turnSawCompaction = false
		s.turnUsage.snap.TotalTokens = max(s.turnUsage.snap.TotalTokens, used)
		if hasBreakdown {
			s.turnUsage.snap.InputTokens = max(s.turnUsage.snap.InputTokens, inTok)
			s.turnUsage.snap.CachedInputTokens = max(s.turnUsage.snap.CachedInputTokens, cachedTok)
			s.turnUsage.snap.OutputTokens = max(s.turnUsage.snap.OutputTokens, outTok)
			s.turnUsage.snap.ReasoningOutputTokens = max(s.turnUsage.snap.ReasoningOutputTokens, reasonTok)
		}
		cum = agentproto.TokenUsageSnapshot{
			TotalTokens:           s.cumUsage.TotalTokens + s.turnUsage.snap.TotalTokens,
			InputTokens:           s.cumUsage.InputTokens + s.turnUsage.snap.InputTokens,
			CachedInputTokens:     s.cumUsage.CachedInputTokens + s.turnUsage.snap.CachedInputTokens,
			OutputTokens:          s.cumUsage.OutputTokens + s.turnUsage.snap.OutputTokens,
			ReasoningOutputTokens: s.cumUsage.ReasoningOutputTokens + s.turnUsage.snap.ReasoningOutputTokens,
		}
	} else {
		// Post-turn usage update (e.g. Kimi reporting context size after prompt settles, #40220).
		evTurnID = lastTurnID
		cum = s.cumUsage
		if cum.TotalTokens < used {
			cum.TotalTokens = used
		}
	}
	s.mu.Unlock()

	snap := &agentproto.TokenUsageSnapshot{
		TotalTokens:           cum.TotalTokens,
		InputTokens:           cum.InputTokens,
		CachedInputTokens:     cum.CachedInputTokens,
		OutputTokens:          cum.OutputTokens,
		ReasoningOutputTokens: cum.ReasoningOutputTokens,
		LastTurnTotalTokens:   used,
		ModelContextWindow:    agentsvc.ResolveContextWindowPtr(lastCtxWin),
	}
	if hasBreakdown {
		snap.LastInputTokens = inTok
		snap.LastCachedInputTokens = cachedTok
		snap.LastOutputTokens = outTok
		snap.LastReasoningOutputTokens = reasonTok
	}
	agentsvc.EmitTokenUsage(s.emitEvent, s.emitStep, agentsvc.TokenUsageEmitInput{
		SessionID: s.sessionID,
		NativeID:  nativeID,
		TurnID:    evTurnID,
		Usage:     snap,
		TurnTotal: used,
		SkipStep:  turnID == "" || used <= 0,
	})
}

func (s *Session) handleSessionPlanUpdate(upd protocol.PlanUpdate, turnID, nativeID string) {
	checklist := upd.FormatChecklist()
	if checklist == "" {
		return
	}
	s.flushOpenStreamItem(nativeID, turnID)
	planID := "acp-plan-" + turnID
	if turnID == "" {
		planID = "acp-plan"
	}
	nowMs := time.Now().UnixMilli()
	s.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    planID,
		Item: &agentproto.TurnItem{
			ID:            planID,
			Kind:          "plan",
			Source:        "checklist",
			Text:          checklist,
			Status:        "completed",
			StartedAtMs:   nowMs,
			CompletedAtMs: nowMs,
		},
	})
}

func (s *Session) lookupACPToolUpdateLocked(toolCallID, turnID string, nowMs int64) (inFlightACPTool, bool, bool, string, bool) {
	meta, hasMeta := s.inFlightTools[toolCallID]
	fromOutliving := false
	if !hasMeta && turnID == "" {
		meta, hasMeta = s.bg.outlivingBgTools[toolCallID]
		if !hasMeta {
			return inFlightACPTool{}, false, false, "", false
		}
		fromOutliving = true
		if meta.TurnID != "" {
			turnID = meta.TurnID
		} else {
			turnID = s.lastTurnID
		}
	}
	if !hasMeta {
		meta = inFlightACPTool{
			TurnID:      turnID,
			ItemKind:    "mcp_tool",
			StepKind:    agentsvc.StepKindToolCall,
			Cwd:         s.cwd,
			StartedAtMs: nowMs,
		}
	} else {
		if meta.TurnID == "" && turnID != "" {
			meta.TurnID = turnID
		}
		if meta.StartedAtMs <= 0 {
			meta.StartedAtMs = nowMs
		}
	}
	return meta, hasMeta, fromOutliving, turnID, true
}

func applyACPToolUpdateMetadata(meta *inFlightACPTool, tc protocol.ToolCallUpdate, defaultCwd, deltaCmd, deltaCwd string) {
	if rawKind := strings.TrimSpace(tc.Kind); rawKind != "" {
		switch strings.ToLower(rawKind) {
		case "execute", "command", "bash", "shell":
			meta.ItemKind = "command"
			meta.StepKind = agentsvc.StepKindCommand
		case "edit", "write", "file_change":
			meta.ItemKind = "file_change"
			meta.StepKind = agentsvc.StepKindFileChange
		}
	}
	if title := strings.TrimSpace(tc.Title); title != "" {
		meta.ToolName = title
	}
	if _, own := agentsvc.BuiltInControlToolBaseName(meta.ToolName); own && len(tc.RawInput) > 0 && json.Valid(tc.RawInput) {
		meta.Query = string(tc.RawInput)
	}
	if deltaCmd != "" {
		meta.Command = deltaCmd
	}
	if deltaCwd != "" {
		meta.Cwd = deltaCwd
	}
	if meta.Cwd == "" {
		meta.Cwd = defaultCwd
	}
	if meta.StepKind == agentsvc.StepKindCommand && meta.Command == "" && meta.ToolName != "" {
		meta.Command = meta.ToolName
	}
}
