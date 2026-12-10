//go:build !ios && !android

package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"time"
)

func toAgentFileChanges(changes []protocol.FileEditChange) []agentproto.FileChangeMeta {
	if len(changes) == 0 {
		return nil
	}
	out := make([]agentproto.FileChangeMeta, len(changes))
	for i, c := range changes {
		out[i] = agentproto.FileChangeMeta{
			Path:      c.Path,
			Kind:      c.Kind,
			Additions: c.Additions,
			Deletions: c.Deletions,
			Diff:      c.Diff,
		}
	}
	return out
}

func (s *Session) handleSubagentAssistantFrame(parentID, msgUUID, model string, content []protocol.ContentBlock) {
	s.mu.Lock()
	turnID := s.turn.activeTurnID
	s.tasks.turnHasSubagents = true
	s.mu.Unlock()
	if _, handled := s.onClaudeSubagentAssistantFrame(parentID, msgUUID, model, content, turnID); handled {
		return
	}
	// Subagent frames can arrive ahead of task_started; buffer them per parent_tool_use_id
	// and replay into the child transcript once task_started registers the subagent.
	s.mu.Lock()
	s.bufferPendingSubagentFrameLocked(parentID, pendingSubagentFrame{
		kind:    "assistant",
		msgUUID: msgUUID,
		model:   model,
		content: append([]protocol.ContentBlock(nil), content...),
		turnID:  turnID,
	})
	_, isPendingSub := s.tasks.pendingSubagentLaunches[parentID]
	isPendingSub = isPendingSub || strings.HasPrefix(parentID, "forked-command-")
	nativeID := s.nativeThreadID
	s.mu.Unlock()
	if !isPendingSub {
		for _, blk := range content {
			if blk.Type == "text" && blk.Text != "" {
				s.emitEvent(agentproto.SessionEvent{
					Type:      "command_output_delta",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    turnID,
					ItemID:    parentID,
					Delta:     blk.Text,
				})
			}
		}
	}
}

type claudeAssistantFrameState struct {
	turnID                  string
	nativeID                string
	hadStreamedThinking     bool
	hadStreamedText         bool
	writesUpdatesAsThinking bool
	streamedBlocks          map[int]*claudeStreamBlockState
}

func (s *Session) handleAssistantFrame(frame protocol.AssistantEvent) {
	prep, ok := s.prepareClaudeAssistantFrame(frame)
	if !ok {
		return
	}

	for blkIdx, blk := range frame.Message.Content {
		blockWasStreamed := prep.streamedBlocks[blkIdx] != nil && prep.streamedBlocks[blkIdx].streamed
		switch blk.Type {
		case "thinking":
			s.handleAssistantThinkingBlock(prep, frame.Message.Content, blkIdx, blk.Thinking, blockWasStreamed)
		case "text":
			s.flushDeferredClaudeThinking(prep.nativeID, prep.turnID)
			if strings.TrimSpace(blk.Text) != "" {
				s.mu.Lock()
				s.stream.emittedAssistantText = true
				s.mu.Unlock()
			}
			if !blockWasStreamed && !prep.hadStreamedText && blk.Text != "" {
				s.streamTextChunk(prep.nativeID, prep.turnID, "assistant", "agent_delta", blk.Text)
			}
			s.mu.Lock()
			s.stream.streamedText = false
			s.mu.Unlock()
		case "tool_use":
			s.handleClaudeAssistantToolUseBlock(prep.nativeID, prep.turnID, prep.writesUpdatesAsThinking, blk)
		default:
			if protocol.IsToolResultBlockType(blk.Type) {
				id := agentsvc.FirstNonEmptyString(strings.TrimSpace(blk.ToolUseID), strings.TrimSpace(blk.ID))
				isErr := blk.IsError || protocol.IsToolResultContentError(blk.Content)
				s.emitToolResult(prep.nativeID, prep.turnID, id, blk.Content, isErr, frame.ToolUseResult, frame.ToolResultMeta)
			}
		}
	}

	s.mu.Lock()
	s.stream.streamBlocks = nil
	s.stream.streamedThinking = false
	s.stream.streamedText = false
	s.mu.Unlock()
}

func (s *Session) handleAssistantThinkingBlock(prep claudeAssistantFrameState, blocks []protocol.ContentBlock, blkIdx int, thinking string, blockWasStreamed bool) {
	s.mu.Lock()
	s.stream.lastThinkingCount++
	s.stream.lastThinkingText = thinking
	s.stream.lastThinkingPromoted = false
	count := s.stream.lastThinkingCount
	s.mu.Unlock()
	nextIsToolUse := blkIdx+1 < len(blocks) && blocks[blkIdx+1].Type == "tool_use"
	if prep.writesUpdatesAsThinking && count >= 2 && strings.TrimSpace(thinking) != "" {
		if nextIsToolUse {
			s.mu.Lock()
			alreadyPromoted := strings.TrimSpace(s.stream.streamPromotedThinking) != "" &&
				strings.TrimSpace(s.stream.streamPromotedThinking) == strings.TrimSpace(thinking)
			s.stream.streamPromotedThinking = ""
			s.stream.lastThinkingPromoted = true
			s.stream.deferredThinkingText = ""
			s.stream.streamedThinking = false
			s.mu.Unlock()
			if !alreadyPromoted {
				s.emitPromotedClaudeThinking(prep.nativeID, prep.turnID, thinking)
			}
			return
		}
		if !blockWasStreamed {
			s.mu.Lock()
			s.stream.deferredThinkingText = thinking
			s.stream.streamedThinking = false
			s.mu.Unlock()
			return
		}
	}
	if !blockWasStreamed && !prep.hadStreamedThinking && thinking != "" {
		s.streamTextChunk(prep.nativeID, prep.turnID, "thought", "reasoning_text_delta", thinking)
	}
	s.mu.Lock()
	s.stream.streamedThinking = false
	s.mu.Unlock()
}

func (s *Session) prepareClaudeAssistantFrame(frame protocol.AssistantEvent) (claudeAssistantFrameState, bool) {
	if frame.APIErrorParams != nil && len(frame.APIErrorParams.RateLimitInfo) > 0 {
		s.handleAssistantRateLimitJSON(frame.APIErrorParams.RateLimitInfo)
	} else if strings.EqualFold(strings.TrimSpace(frame.Error), "rate_limit") {
		s.mu.Lock()
		if s.turn.rejectedRateLimits == nil {
			s.turn.rejectedRateLimits = make(map[string]int64)
		}
		if _, ok := s.turn.rejectedRateLimits["rate_limit"]; !ok {
			s.turn.rejectedRateLimits["rate_limit"] = 0
		}
		s.mu.Unlock()
	}

	if parentID := strings.TrimSpace(frame.MetaData.ParentToolUseID); parentID != "" {
		s.handleSubagentAssistantFrame(parentID, frame.MetaData.UUID, frame.Message.Model, frame.Message.Content)
		return claudeAssistantFrameState{}, false
	}
	s.releaseAndSettleHeldForkedSkills()
	if strings.EqualFold(strings.TrimSpace(frame.LocalCommand), "compact") ||
		strings.EqualFold(strings.TrimSpace(frame.LocalCommandSource), "compact") {
		return claudeAssistantFrameState{}, false
	}
	isSynthetic := strings.EqualFold(strings.TrimSpace(frame.Message.Model), "<synthetic>")
	uuid := frame.MetaData.UUID

	s.mu.Lock()
	if uuid != "" {
		if s.stream.seenAssistantUUIDs == nil {
			s.stream.seenAssistantUUIDs = make(map[string]struct{})
		}
		if _, dup := s.stream.seenAssistantUUIDs[uuid]; dup {
			s.mu.Unlock()
			return claudeAssistantFrameState{}, false
		}
		s.stream.seenAssistantUUIDs[uuid] = struct{}{}
	}
	if !isSynthetic && len(frame.Message.Content) > 0 && s.turn.activeTurnID == "" {
		s.mu.Unlock()
		s.ensureAutonomousTurn()
		s.mu.Lock()
		if uuid != "" {
			if s.stream.seenAssistantUUIDs == nil {
				s.stream.seenAssistantUUIDs = make(map[string]struct{})
			}
			s.stream.seenAssistantUUIDs[uuid] = struct{}{}
		}
	}
	if !isSynthetic {
		s.stopRetryBudgetTimerLocked()
		if m := strings.TrimSpace(frame.Message.Model); m != "" {
			if s.tasks.turnRootModels == nil {
				s.tasks.turnRootModels = make(map[string]bool)
			}
			s.tasks.turnRootModels[m] = true
		}
	}
	turnID := s.turn.activeTurnID
	nativeID := s.nativeThreadID
	msgID := strings.TrimSpace(frame.Message.ID)
	var prevDeferredThinking string
	if msgID != "" && msgID != s.stream.lastThinkingMsgID {
		prevDeferredThinking = s.stream.deferredThinkingText
		s.stream.deferredThinkingText = ""
		s.stream.lastThinkingMsgID = msgID
		s.stream.lastThinkingCount = 0
		s.stream.lastThinkingText = ""
		s.stream.lastThinkingPromoted = false
	}
	effModel := agentsvc.FirstNonEmptyString(frame.Message.Model, s.model)
	prep := claudeAssistantFrameState{
		turnID:                  turnID,
		nativeID:                nativeID,
		hadStreamedThinking:     s.stream.streamedThinking,
		hadStreamedText:         s.stream.streamedText,
		writesUpdatesAsThinking: protocol.WritesUpdatesAsThinking(effModel),
		streamedBlocks:          s.stream.streamBlocks,
	}
	var callUsage *claudeStreamMessageUsage
	var callNewStep bool
	var callStatus string
	if !isSynthetic {
		callUsage, callNewStep, callStatus = s.prepareAssistantStepUsageLocked(msgID, frame.Message.Model, frame.Message.Usage)
	}
	s.mu.Unlock()

	if strings.TrimSpace(prevDeferredThinking) != "" {
		s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", prevDeferredThinking)
		s.flushOpenStreamItem(nativeID, turnID)
	}
	if callUsage != nil {
		s.recordClaudeStepUsage(nativeID, turnID, *callUsage, callNewStep, callStatus)
	}
	return prep, true
}

func (s *Session) flushDeferredClaudeThinking(nativeID, turnID string) {
	s.mu.Lock()
	txt := s.stream.deferredThinkingText
	s.stream.deferredThinkingText = ""
	s.mu.Unlock()
	if strings.TrimSpace(txt) == "" {
		return
	}
	s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", txt)
	s.flushOpenStreamItem(nativeID, turnID)
}

func (s *Session) emitPromotedClaudeThinking(nativeID, turnID, txt string) {
	clean := strings.TrimSpace(txt)
	if clean == "" {
		return
	}
	s.flushOpenStreamItem(nativeID, turnID)
	s.mu.Lock()
	s.stream.itemSeq++
	itemID := fmt.Sprintf("%s-progress-%d", turnID, s.stream.itemSeq)
	s.mu.Unlock()
	nowMs := time.Now().UnixMilli()
	s.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    itemID,
		Status:    "completed",
		Item: &agentproto.TurnItem{
			ID:            itemID,
			Kind:          "assistant",
			Phase:         "commentary",
			Text:          clean,
			Status:        "completed",
			StartedAtMs:   nowMs,
			CompletedAtMs: nowMs,
		},
	})
}

func (s *Session) handleClaudeAssistantToolUseBlock(nativeID, turnID string, writesUpdatesAsThinking bool, blk protocol.ContentBlock) {
	if writesUpdatesAsThinking {
		s.mu.Lock()
		promoteText := ""
		if s.stream.lastThinkingCount >= 2 && !s.stream.lastThinkingPromoted && strings.TrimSpace(s.stream.lastThinkingText) != "" {
			if strings.TrimSpace(s.stream.streamPromotedThinking) != strings.TrimSpace(s.stream.lastThinkingText) {
				promoteText = s.stream.lastThinkingText
			}
			s.stream.streamPromotedThinking = ""
			s.stream.lastThinkingPromoted = true
			s.stream.deferredThinkingText = ""
		}
		s.mu.Unlock()
		if promoteText != "" {
			s.emitPromotedClaudeThinking(nativeID, turnID, promoteText)
		}
	}
	s.flushOpenStreamItem(nativeID, turnID)
	itemKind, stepKind, cmdStr, queryStr, toolCwd, changes := s.classifyToolUseBlock(nativeID, turnID, blk)

	if strings.EqualFold(strings.TrimSpace(blk.Name), "Agent") {
		s.recordPendingClaudeSubagentLaunch(turnID, blk)
		return
	}

	nowMs := time.Now().UnixMilli()
	if toolID := strings.TrimSpace(blk.ID); toolID != "" {
		s.mu.Lock()
		if strings.EqualFold(strings.TrimSpace(blk.Name), "Monitor") {
			if s.tasks.monitorCallIDs == nil {
				s.tasks.monitorCallIDs = make(map[string]bool)
			}
			s.tasks.monitorCallIDs[toolID] = true
		}
		if s.tasks.inFlightTools == nil {
			s.tasks.inFlightTools = make(map[string]inFlightClaudeTool)
		}
		s.tasks.inFlightTools[toolID] = inFlightClaudeTool{
			ItemKind:    itemKind,
			StepKind:    stepKind,
			ToolName:    blk.Name,
			Command:     cmdStr,
			Cwd:         toolCwd,
			Changes:     changes,
			StartedAtMs: nowMs,
			RawInput:    append(json.RawMessage(nil), blk.Input...),
		}
		s.mu.Unlock()
	}

	if isChecklistClaudeTool(blk.Name) {
		return
	}

	s.emitEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    blk.ID,
		Status:    "running",
		Item: &agentproto.TurnItem{
			ID:          blk.ID,
			Kind:        itemKind,
			ToolName:    blk.Name,
			Command:     cmdStr,
			Query:       queryStr,
			Cwd:         toolCwd,
			Changes:     changes,
			Status:      "running",
			StartedAtMs: nowMs,
		},
	})
	s.emitStep(agentsvc.StepEvent{
		TurnID:   turnID,
		ItemID:   blk.ID,
		Kind:     stepKind,
		ToolName: blk.Name,
		Command:  cmdStr,
		Cwd:      toolCwd,
		Changes:  changes,
	})
}

func (s *Session) classifyToolUseBlock(nativeID, turnID string, blk protocol.ContentBlock) (itemKind string, stepKind agentsvc.StepKind, cmdStr, queryStr, toolCwd string, changes []agentproto.FileChangeMeta) {
	itemKind = "mcp_tool"
	stepKind = agentsvc.StepKindToolCall
	toolCwd = s.cwd
	switch strings.ToLower(blk.Name) {
	case "bash":
		itemKind = "command"
		stepKind = agentsvc.StepKindCommand
		var inObj struct {
			Command string `json:"command"`
			Cwd     string `json:"cwd"`
		}
		if json.Unmarshal(blk.Input, &inObj) == nil {
			cmdStr = inObj.Command
			if strings.TrimSpace(inObj.Cwd) != "" {
				toolCwd = strings.TrimSpace(inObj.Cwd)
			}
		}
	case "edit", "write", "multiedit", "notebookedit":
		itemKind = "file_change"
		stepKind = agentsvc.StepKindFileChange
		changes = toAgentFileChanges(protocol.ExtractToolFileChanges(blk.Name, blk.Input))
	case "websearch", "webfetch":
		itemKind = "web_search"
		var inObj struct {
			Query string `json:"query"`
			URL   string `json:"url"`
		}
		if json.Unmarshal(blk.Input, &inObj) == nil {
			queryStr = agentsvc.FirstNonEmptyString(strings.TrimSpace(inObj.Query), strings.TrimSpace(inObj.URL))
		}
	case "todowrite":
		if md := protocol.ExtractTodosMarkdown(blk.Input); md != "" {
			s.emitEvent(agentproto.SessionEvent{
				Type:      "item_completed",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				ItemID:    blk.ID + "-plan",
				Status:    "completed",
				Item: &agentproto.TurnItem{
					ID:     blk.ID + "-plan",
					Kind:   "plan",
					Source: "checklist",
					Text:   md,
					Status: "completed",
				},
			})
		}
	}
	return itemKind, stepKind, cmdStr, queryStr, toolCwd, changes
}

func (s *Session) handleUserFrame(frame protocol.UserEvent) {
	if len(frame.Message.Content) == 0 {
		return
	}
	if parentID := strings.TrimSpace(frame.MetaData.ParentToolUseID); parentID != "" {
		if !s.onClaudeSubagentUserToolResultFrame(parentID, frame.Message.Content, frame.ToolUseResult, frame.ToolResultMeta) {
			s.mu.Lock()
			s.bufferPendingSubagentFrameLocked(parentID, pendingSubagentFrame{
				kind:              "user",
				rawContent:        append(json.RawMessage(nil), frame.Message.Content...),
				rawToolUseResult:  append(json.RawMessage(nil), frame.ToolUseResult...),
				rawToolResultMeta: append(json.RawMessage(nil), frame.ToolResultMeta...),
			})
			s.mu.Unlock()
		}
		return
	}
	s.releaseAndSettleHeldForkedSkills()

	if frame.IsSynthetic {
		if fb := extractClaudeStopHookFeedback(frame.Message.Content); fb != "" {
			s.mu.Lock()
			turnID := s.turn.activeTurnID
			nativeID := s.nativeThreadID
			s.stream.itemSeq++
			notifID := fmt.Sprintf("%s-stop-hook-%d", agentsvc.FirstNonEmptyString(turnID, "claude"), s.stream.itemSeq)
			if u := strings.TrimSpace(frame.MetaData.UUID); u != "" {
				notifID = u
			}
			s.mu.Unlock()
			s.flushOpenStreamItem(nativeID, turnID)
			nowMs := time.Now().UnixMilli()
			s.emitEvent(agentproto.SessionEvent{
				Type:      "item_completed",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				ItemID:    notifID,
				Status:    "completed",
				Text:      fb,
				Item: &agentproto.TurnItem{
					ID:            notifID,
					Kind:          agentproto.TurnItemKindNotification,
					Source:        "system",
					Query:         "Stop hook asked Claude to continue",
					Text:          fb,
					Status:        "completed",
					StartedAtMs:   nowMs,
					CompletedAtMs: nowMs,
				},
			})
			return
		}
	}

	blocks, ok := frame.DecodeToolResults()
	if !ok {
		return
	}

	s.mu.Lock()
	turnID := s.turn.activeTurnID
	nativeID := s.nativeThreadID
	s.stream.streamedThinking = false
	s.stream.streamedText = false
	if len(blocks) > 0 {
		s.tasks.heldWakeNotifications = nil
	}
	s.mu.Unlock()

	for _, blk := range blocks {
		if !protocol.IsToolResultBlockType(blk.Type) {
			continue
		}
		isErr := blk.IsError || protocol.IsToolResultContentError(blk.Content)
		s.emitToolResult(nativeID, turnID, strings.TrimSpace(blk.ToolUseID), blk.Content, isErr, frame.ToolUseResult, frame.ToolResultMeta)
	}
}

func extractClaudeStopHookFeedback(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	var text string
	if trimmed[0] == '"' {
		if json.Unmarshal(trimmed, &text) != nil {
			return ""
		}
	} else if trimmed[0] == '[' {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &parts) != nil {
			return ""
		}
		var b strings.Builder
		for _, p := range parts {
			if p.Type == "text" {
				b.WriteString(p.Text)
			}
		}
		text = b.String()
	}
	const prefix = "Stop hook feedback:\n"
	if !strings.HasPrefix(text, prefix) {
		return ""
	}
	return strings.TrimSpace(text[len(prefix):])
}

func (s *Session) emitToolResult(nativeID, turnID, toolUseID string, rawContent json.RawMessage, isError bool, rawToolUseResult, rawToolResultMeta json.RawMessage) {
	if toolUseID == "" {
		return
	}
	s.stopTaskTail(toolUseID)
	s.flushOpenStreamItem(nativeID, turnID)

	s.mu.Lock()
	meta, hasMeta := s.tasks.inFlightTools[toolUseID]
	delete(s.tasks.inFlightTools, toolUseID)
	if len(s.tasks.inFlightTools) == 0 {
		s.usage.stepStartedAt = time.Now()
		s.usage.stepMeasured = false
	}
	s.mu.Unlock()

	if !hasMeta {
		meta = inFlightClaudeTool{ItemKind: "mcp_tool", StepKind: agentsvc.StepKindToolCall, Cwd: s.cwd}
	} else if meta.Cwd == "" {
		meta.Cwd = s.cwd
	}

	lowerTool := strings.ToLower(strings.TrimSpace(meta.ToolName))
	s.handleClaudeCronToolResult(meta.ToolName, meta.RawInput, rawToolUseResult, rawContent, isError)
	if lowerTool == "todowrite" {
		return
	}
	if lowerTool == "taskcreate" || lowerTool == "taskupdate" || lowerTool == "tasklist" {
		if !isError {
			s.emitTaskChecklistUpdate(nativeID, turnID, lowerTool, meta.RawInput, rawToolUseResult)
		}
		return
	}

	if handles := protocol.ParseWorkflowRunHandles(rawToolUseResult); handles != nil {
		s.onClaudeWorkflowRunHandles(toolUseID, handles)
	}
	if knownSubagent, pendingSubagent := s.isClaudeSubagentToolUse(toolUseID); knownSubagent {
		if protocol.ToolResultSettlesSubagent(isError, rawToolUseResult, rawContent) {
			s.onClaudeSubagentToolResultSettle(toolUseID, isError, rawToolUseResult, rawContent)
		}
		return
	} else if pendingSubagent {
		s.mu.Lock()
		delete(s.tasks.pendingSubagentLaunches, toolUseID)
		s.mu.Unlock()
		if !isError && !protocol.ToolResultSettlesSubagent(false, rawToolUseResult, rawContent) {
			return
		}
	}

	item, status, stderrTail, output, exitCode, durMs := s.buildToolResultItem(toolUseID, meta, rawContent, isError, rawToolUseResult, rawToolResultMeta)
	s.emitEvent(agentproto.SessionEvent{
		Type:       "item_completed",
		SessionID:  s.sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		ItemID:     toolUseID,
		Status:     status,
		DurationMs: durMs,
		Item:       item,
	})
	s.emitStep(agentsvc.StepEvent{
		TurnID:     turnID,
		ItemID:     toolUseID,
		Kind:       meta.StepKind,
		ToolName:   meta.ToolName,
		Command:    meta.Command,
		Cwd:        meta.Cwd,
		Changes:    meta.Changes,
		ExitCode:   exitCode,
		StderrTail: stderrTail,
		Output:     output,
	})
}

func (s *Session) emitTaskChecklistUpdate(nativeID, turnID, lowerTool string, rawInput, rawToolUseResult json.RawMessage) {
	s.mu.Lock()
	md := s.tasks.taskChecklist.Apply(lowerTool, rawInput, rawToolUseResult)
	s.mu.Unlock()
	if md == "" {
		return
	}
	planID := agentsvc.FirstNonEmptyString(strings.TrimSpace(turnID), "claude") + "-task-list"
	s.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    planID,
		Status:    "completed",
		Item: &agentproto.TurnItem{
			ID:     planID,
			Kind:   "plan",
			Source: "checklist",
			Text:   md,
			Status: "completed",
		},
	})
}

func (s *Session) buildToolResultItem(
	toolUseID string,
	meta inFlightClaudeTool,
	rawContent json.RawMessage,
	isError bool,
	rawToolUseResult, rawToolResultMeta json.RawMessage,
) (item *agentproto.TurnItem, status, stderrTail, output string, exitCode *int32, durMs int64) {
	if patchDiff := protocol.ExtractStructuredPatchDiff(rawToolUseResult); patchDiff != "" && len(meta.Changes) > 0 {
		adds, dels := protocol.CountUnifiedDiffLines(patchDiff)
		for i := range meta.Changes {
			if meta.Changes[i].Diff == "" {
				meta.Changes[i].Diff = patchDiff
				if meta.Changes[i].Additions == 0 && adds > 0 {
					meta.Changes[i].Additions = adds
				}
				if meta.Changes[i].Deletions == 0 && dels > 0 {
					meta.Changes[i].Deletions = dels
				}
			}
		}
	}

	contentText := protocol.ExtractToolContentText(rawContent)
	stdoutText, stderrText, explicitExit := protocol.ParseToolUseResultIO(rawToolUseResult)
	output = contentText
	if output == "" {
		switch {
		case stdoutText != "" && stderrText != "":
			output = stdoutText + "\n" + stderrText
		case stdoutText != "":
			output = stdoutText
		case stderrText != "":
			output = stderrText
		}
	}

	nonExecKind := strings.ToLower(protocol.ParseToolResultNonExecutionKind(rawToolResultMeta))
	isInterrupted := nonExecKind == "user-rejected" || nonExecKind == "interrupted"

	exitCode = explicitExit
	if meta.StepKind == agentsvc.StepKindCommand && exitCode == nil && !isInterrupted {
		code := int32(0)
		if isError {
			code = 1
		}
		exitCode = &code
	}

	failed := !isInterrupted && (isError || (exitCode != nil && *exitCode != 0))
	status = "completed"
	if isInterrupted {
		status = "interrupted"
		exitCode = nil
	} else if failed {
		status = "failed"
	}

	stderrTail = stderrText
	if stderrTail == "" && failed {
		stderrTail = output
	}
	stderrTail = agentsvc.CapUTF8BytesTail(stderrTail, agentsvc.MaxHandoffCommandTailBytes)

	nowMs := time.Now().UnixMilli()
	if meta.StartedAtMs > 0 && nowMs > meta.StartedAtMs {
		durMs = nowMs - meta.StartedAtMs
	}
	item = &agentproto.TurnItem{
		ID:            toolUseID,
		Kind:          meta.ItemKind,
		ToolName:      meta.ToolName,
		Command:       meta.Command,
		Cwd:           meta.Cwd,
		Changes:       meta.Changes,
		Output:        output,
		ExitCode:      exitCode,
		Status:        status,
		StartedAtMs:   meta.StartedAtMs,
		CompletedAtMs: nowMs,
		DurationMs:    durMs,
	}
	return item, status, stderrTail, output, exitCode, durMs
}
