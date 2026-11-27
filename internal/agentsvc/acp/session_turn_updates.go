//go:build !ios && !android

package acp

import (
	"encoding/json"
	"kong/internal/agentsvc"
	"strings"
	"time"
)

func (s *Session) handleSessionToolCallUpdate(notif sessionNotification, turnID, nativeID string) {
	var tc struct {
		ToolCallID string          `json:"toolCallId"`
		Title      string          `json:"title"`
		Kind       string          `json:"kind"`
		Status     string          `json:"status"`
		RawInput   json.RawMessage `json:"rawInput"`
		RawOutput  json.RawMessage `json:"rawOutput"`
	}
	if json.Unmarshal(notif.Update, &tc) != nil || strings.TrimSpace(tc.ToolCallID) == "" {
		return
	}
	s.flushOpenStreamItem(nativeID, turnID)
	toolCallID := strings.TrimSpace(tc.ToolCallID)
	status := strings.ToLower(strings.TrimSpace(tc.Status))
	isTerminal := status == "completed" || status == "failed" || status == "error"

	deltaCmd, deltaCwd := parseACPToolRawInput(tc.RawInput)
	s.mu.Lock()
	if s.inFlightTools == nil {
		s.inFlightTools = make(map[string]inFlightACPTool)
	}
	nowMs := time.Now().UnixMilli()
	meta, hasMeta := s.inFlightTools[toolCallID]
	if !hasMeta {
		meta = inFlightACPTool{
			ItemKind:    "mcp_tool",
			StepKind:    agentsvc.StepKindToolCall,
			Cwd:         s.cwd,
			StartedAtMs: nowMs,
		}
	} else if meta.StartedAtMs <= 0 {
		meta.StartedAtMs = nowMs
	}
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
	if deltaCmd != "" {
		meta.Command = deltaCmd
	}
	if deltaCwd != "" {
		meta.Cwd = deltaCwd
	}
	if meta.Cwd == "" {
		meta.Cwd = s.cwd
	}
	if meta.StepKind == agentsvc.StepKindCommand && meta.Command == "" && meta.ToolName != "" {
		meta.Command = meta.ToolName
	}

	alreadyStarted := meta.Started
	if isTerminal {
		delete(s.inFlightTools, toolCallID)
		if status == "completed" && (strings.HasPrefix(toolCallID, "acp-compaction:") || strings.EqualFold(strings.TrimSpace(tc.Kind), "compaction")) {
			s.turnSawCompaction = true
			s.lastUsedTokens = 0
		}
	} else {
		meta.Started = true
		s.inFlightTools[toolCallID] = meta
	}
	s.mu.Unlock()

	output, stderrText, explicitExit := parseACPToolRawOutput(tc.RawOutput)
	var exitCode *int32
	var stderrTail string
	evType := "item_started"
	if isTerminal {
		evType = "item_completed"
		exitCode = explicitExit
		if meta.StepKind == agentsvc.StepKindCommand && exitCode == nil {
			code := int32(0)
			if status == "failed" || status == "error" {
				code = 1
			}
			exitCode = &code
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
	item := &agentsvc.TurnItem{
		ID:            toolCallID,
		Kind:          meta.ItemKind,
		ToolName:      meta.ToolName,
		Command:       meta.Command,
		Cwd:           meta.Cwd,
		Output:        output,
		ExitCode:      exitCode,
		Status:        status,
		StartedAtMs:   meta.StartedAtMs,
		CompletedAtMs: completedAtMs,
		DurationMs:    durMs,
	}
	s.emitEvent(agentsvc.SessionEvent{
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

func (s *Session) handleSessionUsageUpdate(notif sessionNotification, turnID, nativeID string) {
	var u struct {
		Used              int64 `json:"used"`
		Size              int64 `json:"size"`
		UsedTokens        int64 `json:"usedTokens"`
		TotalTokens       int64 `json:"totalTokens"`
		InputTokens       int64 `json:"inputTokens"`
		OutTokens         int64 `json:"outputTokens"`
		CachedReadTokens  int64 `json:"cachedReadTokens"`
		CachedWriteTokens int64 `json:"cachedWriteTokens"`
		ThoughtTokens     int64 `json:"thoughtTokens"`
	}
	if json.Unmarshal(notif.Update, &u) != nil {
		return
	}
	used := u.Used
	if used <= 0 {
		used = u.UsedTokens
	}
	if used <= 0 {
		used = u.TotalTokens
	}
	hasBreakdown := u.InputTokens > 0 || u.OutTokens > 0 || u.CachedReadTokens > 0 || u.CachedWriteTokens > 0 || u.ThoughtTokens > 0
	var inTok, cachedTok, outTok, reasonTok int64
	if hasBreakdown {
		inTok, cachedTok, outTok, reasonTok, _ = normalizeACPPromptUsage(&promptUsage{
			InputTokens:       u.InputTokens,
			OutputTokens:      u.OutTokens,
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
	var ctxWin *int64
	if s.lastContextWindow > 0 {
		w := s.lastContextWindow
		ctxWin = &w
	}
	s.turnHasUsageUpdate = true
	s.turnSawCompaction = false
	s.turnUsageUpdateSnap.TotalTokens = max(s.turnUsageUpdateSnap.TotalTokens, used)
	if hasBreakdown {
		s.turnUsageUpdateSnap.InputTokens = max(s.turnUsageUpdateSnap.InputTokens, inTok)
		s.turnUsageUpdateSnap.CachedInputTokens = max(s.turnUsageUpdateSnap.CachedInputTokens, cachedTok)
		s.turnUsageUpdateSnap.OutputTokens = max(s.turnUsageUpdateSnap.OutputTokens, outTok)
		s.turnUsageUpdateSnap.ReasoningOutputTokens = max(s.turnUsageUpdateSnap.ReasoningOutputTokens, reasonTok)
	}
	cum := agentsvc.TokenUsageSnapshot{
		TotalTokens:           s.cumUsage.TotalTokens + s.turnUsageUpdateSnap.TotalTokens,
		InputTokens:           s.cumUsage.InputTokens + s.turnUsageUpdateSnap.InputTokens,
		CachedInputTokens:     s.cumUsage.CachedInputTokens + s.turnUsageUpdateSnap.CachedInputTokens,
		OutputTokens:          s.cumUsage.OutputTokens + s.turnUsageUpdateSnap.OutputTokens,
		ReasoningOutputTokens: s.cumUsage.ReasoningOutputTokens + s.turnUsageUpdateSnap.ReasoningOutputTokens,
	}
	s.mu.Unlock()

	snap := &agentsvc.TokenUsageSnapshot{
		TotalTokens:           cum.TotalTokens,
		InputTokens:           cum.InputTokens,
		CachedInputTokens:     cum.CachedInputTokens,
		OutputTokens:          cum.OutputTokens,
		ReasoningOutputTokens: cum.ReasoningOutputTokens,
		LastTurnTotalTokens:   used,
		ModelContextWindow:    ctxWin,
	}
	if hasBreakdown {
		snap.LastInputTokens = inTok
		snap.LastCachedInputTokens = cachedTok
		snap.LastOutputTokens = outTok
		snap.LastReasoningOutputTokens = reasonTok
	}
	s.emitEvent(agentsvc.SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  s.sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		TokenUsage: snap,
	})
	if used > 0 {
		s.emitStep(agentsvc.StepEvent{
			TurnID:      turnID,
			Kind:        agentsvc.StepKindTokenUsage,
			TokensDelta: used,
			TotalTokens: cum.TotalTokens,
		})
	}
}

func (s *Session) handleSessionPlanUpdate(notif sessionNotification, turnID, nativeID string) {
	var upd struct {
		Entries []struct {
			Content  string `json:"content"`
			Status   string `json:"status"`
			Priority string `json:"priority"`
		} `json:"entries"`
	}
	if json.Unmarshal(notif.Update, &upd) != nil || len(upd.Entries) == 0 {
		return
	}
	s.flushOpenStreamItem(nativeID, turnID)
	var lines []string
	for _, e := range upd.Entries {
		text := strings.TrimSpace(e.Content)
		if text == "" {
			continue
		}
		mark := "[ ]"
		switch strings.ToLower(strings.TrimSpace(e.Status)) {
		case "completed", "done":
			mark = "[x]"
		case "in_progress", "running":
			mark = "[-]"
		}
		lines = append(lines, "- "+mark+" "+text)
	}
	if len(lines) == 0 {
		return
	}
	planID := "acp-plan-" + turnID
	if turnID == "" {
		planID = "acp-plan"
	}
	nowMs := time.Now().UnixMilli()
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    planID,
		Item: &agentsvc.TurnItem{
			ID:            planID,
			Kind:          "plan",
			Text:          strings.Join(lines, "\n"),
			Status:        "completed",
			StartedAtMs:   nowMs,
			CompletedAtMs: nowMs,
		},
	})
}
