//go:build !ios && !android

package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"kong/internal/agentsvc"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Match T3 Code #41085: any `claude-<family>-<major>[-<minor>]` where major > 5 or (major == 5 && minor >= 1).
var claudeProgressThinkingModelRE = regexp.MustCompile(`(?i)claude-[a-z]+-(\d+)(?:[.-](\d{1,2}))?(?:\D|$)`)

// claudeWritesUpdatesAsThinking matches T3 Code #41085: Claude 5.1+ emits pre-tool progress lines
// as a second `thinking` block immediately preceding `tool_use`.
func claudeWritesUpdatesAsThinking(model string) bool {
	m := claudeProgressThinkingModelRE.FindStringSubmatch(strings.TrimSpace(model))
	if len(m) < 2 {
		return false
	}
	major, _ := strconv.Atoi(m[1])
	minor := 0
	if len(m) >= 3 && m[2] != "" {
		minor, _ = strconv.Atoi(m[2])
	}
	return major > 5 || (major == 5 && minor >= 1)
}

type claudeAssistantContentBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Text      string          `json:"text,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
}

func (s *Session) handleSubagentAssistantFrame(parentID, msgUUID, model string, content []claudeAssistantContentBlock) {
	s.mu.Lock()
	turnID := s.turn.activeTurnID
	nativeID := s.nativeThreadID
	s.tasks.turnHasSubagents = true
	s.mu.Unlock()
	if _, handled := s.onClaudeSubagentAssistantFrame(parentID, msgUUID, model, content, turnID); handled {
		return
	}
	var subLines []string
	var rawTexts []string
	for _, blk := range content {
		switch blk.Type {
		case "tool_use":
			if strings.TrimSpace(blk.Name) != "" {
				subLines = append(subLines, fmt.Sprintf("  ▸ %s", strings.TrimSpace(blk.Name)))
			}
		case "text":
			if t := strings.TrimSpace(blk.Text); t != "" {
				rawTexts = append(rawTexts, t)
				subLines = append(subLines, "  "+truncateUTF8Runes(t, 200))
			}
		}
	}
	effTurn := turnID
	if len(subLines) > 0 {
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "command_output_delta",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    effTurn,
			ItemID:    parentID,
			Delta:     strings.Join(subLines, "\n") + "\n",
		})
	}
}

func (s *Session) prepareAssistantStepUsageLocked(msgID, model string, u *claudeStreamMessageUsageFrame) (*claudeStreamMessageUsage, bool, string) {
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
	curInTok, _, _ := extractClaudeContextTokens(curCopy.Iterations, curCopy.InputTokens, curCopy.CacheCreationInputTokens, curCopy.CacheReadInputTokens, curCopy.OutputTokens)
	snapInTok, _, _ := extractClaudeContextTokens(snapUsage.Iterations, snapUsage.InputTokens, snapUsage.CacheCreationInputTokens, snapUsage.CacheReadInputTokens, snapUsage.OutputTokens)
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

type claudeAssistantFrame struct {
	UUID               string `json:"uuid,omitempty"`
	ParentToolUseID    string `json:"parent_tool_use_id,omitempty"`
	LocalCommandSource string `json:"local_command_source,omitempty"`
	LocalCommand       string `json:"local_command,omitempty"`
	Error              string `json:"error,omitempty"`
	Message            struct {
		ID      string                         `json:"id,omitempty"`
		Model   string                         `json:"model,omitempty"`
		Usage   *claudeStreamMessageUsageFrame `json:"usage,omitempty"`
		Content []claudeAssistantContentBlock  `json:"content"`
	} `json:"message"`
	ToolUseResult  json.RawMessage `json:"tool_use_result,omitempty"`
	ToolResultMeta json.RawMessage `json:"tool_result_meta,omitempty"`
	APIErrorParams *struct {
		RateLimitInfo json.RawMessage `json:"rate_limit_info,omitempty"`
	} `json:"api_error_params,omitempty"`
}

type claudeAssistantFrameState struct {
	turnID                  string
	nativeID                string
	hadStreamedThinking     bool
	hadStreamedText         bool
	writesUpdatesAsThinking bool
	streamedBlocks          map[int]*claudeStreamBlockState
}

func (s *Session) handleAssistantFrame(line []byte) {
	var frame claudeAssistantFrame
	if json.Unmarshal(line, &frame) != nil {
		return
	}
	prep, ok := s.prepareClaudeAssistantFrame(frame)
	if !ok {
		return
	}

	for blkIdx, blk := range frame.Message.Content {
		blockWasStreamed := false
		if sb := prep.streamedBlocks[blkIdx]; sb != nil && sb.streamed {
			blockWasStreamed = true
		}
		switch blk.Type {
		case "thinking":
			s.mu.Lock()
			s.stream.lastThinkingCount++
			s.stream.lastThinkingText = blk.Thinking
			s.stream.lastThinkingPromoted = false
			count := s.stream.lastThinkingCount
			s.mu.Unlock()
			nextIsToolUse := blkIdx+1 < len(frame.Message.Content) && frame.Message.Content[blkIdx+1].Type == "tool_use"
			// Match T3 Code #41085: on Claude 5.1+, promote a 2nd+ thinking block immediately preceding
			// a tool_use as visible commentary progress even when it already streamed as thinking.
			if prep.writesUpdatesAsThinking && count >= 2 && nextIsToolUse && strings.TrimSpace(blk.Thinking) != "" {
				s.mu.Lock()
				s.stream.lastThinkingPromoted = true
				s.mu.Unlock()
				s.emitPromotedClaudeThinking(prep.nativeID, prep.turnID, blk.Thinking)
				continue
			}
			if !blockWasStreamed && !prep.hadStreamedThinking && blk.Thinking != "" {
				s.streamTextChunk(prep.nativeID, prep.turnID, "thought", "reasoning_text_delta", blk.Thinking)
			}
			s.mu.Lock()
			s.stream.streamedThinking = false
			s.mu.Unlock()

		case "text":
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
			if isClaudeToolResultBlockType(blk.Type) {
				id := strings.TrimSpace(blk.ToolUseID)
				if id == "" {
					id = strings.TrimSpace(blk.ID)
				}
				isErr := blk.IsError || isClaudeToolResultContentError(blk.Content)
				s.emitToolResult(prep.nativeID, prep.turnID, id, blk.Content, isErr, frame.ToolUseResult, frame.ToolResultMeta)
			}
		}
	}
	// Clear per-message streamed block indices after consuming the full assistant frame so a
	// subsequent non-streamed step in the same turn is never masked by an earlier step's indices.
	s.mu.Lock()
	s.stream.streamBlocks = nil
	s.stream.streamedThinking = false
	s.stream.streamedText = false
	s.mu.Unlock()
}

func (s *Session) prepareClaudeAssistantFrame(frame claudeAssistantFrame) (claudeAssistantFrameState, bool) {
	if frame.APIErrorParams != nil && len(frame.APIErrorParams.RateLimitInfo) > 0 {
		wrapped, _ := json.Marshal(map[string]json.RawMessage{"rate_limit_info": frame.APIErrorParams.RateLimitInfo})
		s.handleRateLimitEvent(wrapped)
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

	// Route subagent assistant frames to the parent tool card's output delta instead of leaking
	// onto the root conversation timeline (matching T3 Code ClaudeAdapterV2:12237-12287).
	if parentID := strings.TrimSpace(frame.ParentToolUseID); parentID != "" {
		s.handleSubagentAssistantFrame(parentID, frame.UUID, frame.Message.Model, frame.Message.Content)
		return claudeAssistantFrameState{}, false
	}

	// Suppress synthetic `/compact` local command echo frames (matching T3 Code ClaudeAdapterV2).
	if strings.EqualFold(strings.TrimSpace(frame.LocalCommand), "compact") ||
		strings.EqualFold(strings.TrimSpace(frame.LocalCommandSource), "compact") {
		return claudeAssistantFrameState{}, false
	}
	isSynthetic := strings.EqualFold(strings.TrimSpace(frame.Message.Model), "<synthetic>")

	s.mu.Lock()
	if frame.UUID != "" {
		if s.stream.seenAssistantUUIDs == nil {
			s.stream.seenAssistantUUIDs = make(map[string]struct{})
		}
		if _, dup := s.stream.seenAssistantUUIDs[frame.UUID]; dup {
			s.mu.Unlock()
			return claudeAssistantFrameState{}, false
		}
		s.stream.seenAssistantUUIDs[frame.UUID] = struct{}{}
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
	// Preserve streamBlocks across multi-frame assistant messages sharing the same message.id;
	// only reset per-message thinking tracking when message.id changes.
	if msgID != "" && msgID != s.stream.lastThinkingMsgID {
		s.stream.lastThinkingMsgID = msgID
		s.stream.lastThinkingCount = 0
		s.stream.lastThinkingText = ""
		s.stream.lastThinkingPromoted = false
	}
	prep := claudeAssistantFrameState{
		turnID:              turnID,
		nativeID:            nativeID,
		hadStreamedThinking: s.stream.streamedThinking,
		hadStreamedText:     s.stream.streamedText,
		streamedBlocks:      s.stream.streamBlocks,
	}
	effModel := frame.Message.Model
	if effModel == "" {
		effModel = s.model
	}
	prep.writesUpdatesAsThinking = claudeWritesUpdatesAsThinking(effModel)
	var callUsage *claudeStreamMessageUsage
	var callNewStep bool
	var callStatus string
	if !isSynthetic {
		callUsage, callNewStep, callStatus = s.prepareAssistantStepUsageLocked(msgID, frame.Message.Model, frame.Message.Usage)
	}
	s.mu.Unlock()

	if callUsage != nil {
		s.recordClaudeStepUsage(nativeID, turnID, *callUsage, callNewStep, callStatus)
	}
	return prep, true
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
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    itemID,
		Status:    "completed",
		Item: &agentsvc.TurnItem{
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

func (s *Session) handleClaudeAssistantToolUseBlock(nativeID, turnID string, writesUpdatesAsThinking bool, blk claudeAssistantContentBlock) {
	// Cross-frame Claude 5.1+ promotion: Claude SDK often sends one content block per assistant
	// frame, so check if the immediately preceding thinking block of this message was 2nd+!
	if writesUpdatesAsThinking {
		s.mu.Lock()
		promoteText := ""
		if s.stream.lastThinkingCount >= 2 && !s.stream.lastThinkingPromoted && strings.TrimSpace(s.stream.lastThinkingText) != "" {
			promoteText = s.stream.lastThinkingText
			s.stream.lastThinkingPromoted = true
		}
		s.mu.Unlock()
		if promoteText != "" {
			s.emitPromotedClaudeThinking(nativeID, turnID, promoteText)
		}
	}
	s.flushOpenStreamItem(nativeID, turnID)
	itemKind := "mcp_tool"
	stepKind := agentsvc.StepKindToolCall
	cmdStr := ""
	queryStr := ""
	toolCwd := s.cwd
	var changes []agentsvc.FileChangeMeta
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
		changes = extractFileChangesFromClaudeTool(blk.Name, blk.Input)
	case "websearch", "webfetch":
		itemKind = "web_search"
		var inObj struct {
			Query string `json:"query"`
			URL   string `json:"url"`
		}
		if json.Unmarshal(blk.Input, &inObj) == nil {
			queryStr = strings.TrimSpace(inObj.Query)
			if queryStr == "" {
				queryStr = strings.TrimSpace(inObj.URL)
			}
		}
	case "todowrite":
		if md := extractTodosMarkdown(blk.Input); md != "" {
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "item_completed",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				ItemID:    blk.ID + "-plan",
				Status:    "completed",
				Item: &agentsvc.TurnItem{
					ID:     blk.ID + "-plan",
					Kind:   "plan",
					Text:   md,
					Status: "completed",
				},
			})
		}
	}

	if strings.EqualFold(strings.TrimSpace(blk.Name), "Agent") {
		s.recordPendingClaudeSubagentLaunch(turnID, blk)
		return
	}

	nowMs := time.Now().UnixMilli()
	if strings.TrimSpace(blk.ID) != "" {
		s.mu.Lock()
		if s.tasks.inFlightTools == nil {
			s.tasks.inFlightTools = make(map[string]inFlightClaudeTool)
		}
		s.tasks.inFlightTools[blk.ID] = inFlightClaudeTool{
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

	// Suppress separate mcp_tool card for TaskCreate/TaskUpdate/TaskList; they update the cumulative
	// task checklist card upon successful tool_result (matching T3 Code ClaudeAdapterV2:5778-5889).
	lowerTool := strings.ToLower(strings.TrimSpace(blk.Name))
	if lowerTool == "taskcreate" || lowerTool == "taskupdate" || lowerTool == "tasklist" {
		return
	}

	item := &agentsvc.TurnItem{
		ID:          blk.ID,
		Kind:        itemKind,
		ToolName:    blk.Name,
		Command:     cmdStr,
		Query:       queryStr,
		Cwd:         toolCwd,
		Changes:     changes,
		Status:      "running",
		StartedAtMs: nowMs,
	}
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "item_started",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    blk.ID,
		Status:    "running",
		Item:      item,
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

func (s *Session) handleUserFrame(line []byte) {
	var frame struct {
		ParentToolUseID string `json:"parent_tool_use_id,omitempty"`
		Message         struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		ToolUseResult  json.RawMessage `json:"tool_use_result,omitempty"`
		ToolResultMeta json.RawMessage `json:"tool_result_meta,omitempty"`
	}
	if json.Unmarshal(line, &frame) != nil || len(frame.Message.Content) == 0 {
		return
	}
	if parentID := strings.TrimSpace(frame.ParentToolUseID); parentID != "" {
		s.onClaudeSubagentUserToolResultFrame(parentID, frame.Message.Content, frame.ToolUseResult, frame.ToolResultMeta)
		return
	}
	trimmed := bytes.TrimSpace(frame.Message.Content)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return
	}

	var blocks []struct {
		Type      string          `json:"type"`
		ToolUseID string          `json:"tool_use_id"`
		Content   json.RawMessage `json:"content"`
		IsError   bool            `json:"is_error"`
	}
	if json.Unmarshal(trimmed, &blocks) != nil {
		return
	}

	s.mu.Lock()
	turnID := s.turn.activeTurnID
	nativeID := s.nativeThreadID
	s.stream.streamedThinking = false
	s.stream.streamedText = false
	s.mu.Unlock()

	for _, blk := range blocks {
		if !isClaudeToolResultBlockType(blk.Type) {
			continue
		}
		isErr := blk.IsError || isClaudeToolResultContentError(blk.Content)
		s.emitToolResult(nativeID, turnID, strings.TrimSpace(blk.ToolUseID), blk.Content, isErr, frame.ToolUseResult, frame.ToolResultMeta)
	}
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
		meta = inFlightClaudeTool{
			ItemKind: "mcp_tool",
			StepKind: agentsvc.StepKindToolCall,
			Cwd:      s.cwd,
		}
	}
	if meta.Cwd == "" {
		meta.Cwd = s.cwd
	}

	// Cumulative TaskCreate / TaskUpdate / TaskList handling (matching T3 Code ClaudeAdapterV2:5778-5889):
	// update cumulative task list ONLY on successful tool_result and emit one unified checklist plan item.
	lowerTool := strings.ToLower(strings.TrimSpace(meta.ToolName))
	if lowerTool == "taskcreate" || lowerTool == "taskupdate" || lowerTool == "tasklist" {
		if !isError {
			if md := s.applyClaudeTaskListResult(lowerTool, meta.RawInput, rawContent, rawToolUseResult); md != "" {
				s.emitEvent(agentsvc.SessionEvent{
					Type:      "item_completed",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    turnID,
					ItemID:    "claude-task-list",
					Status:    "completed",
					Item: &agentsvc.TurnItem{
						ID:     "claude-task-list",
						Kind:   "plan",
						Text:   md,
						Status: "completed",
					},
				})
			}
		}
		return
	}

	if handles := ParseWorkflowRunHandles(rawToolUseResult); handles != nil {
		s.onClaudeWorkflowRunHandles(toolUseID, handles)
	}
	if knownSubagent, pendingSubagent := s.isClaudeSubagentToolUse(toolUseID); knownSubagent {
		if ClaudeToolResultSettlesSubagent(isError, rawToolUseResult, rawContent) {
			s.onClaudeSubagentToolResultSettle(toolUseID, isError, rawToolUseResult, rawContent)
		}
		return
	} else if pendingSubagent {
		s.mu.Lock()
		delete(s.tasks.pendingSubagentLaunches, toolUseID)
		s.mu.Unlock()
		if !isError && !ClaudeToolResultSettlesSubagent(false, rawToolUseResult, rawContent) {
			return
		}
	}

	// Attach unified diff hunks from `tool_use_result.structuredPatch` and compute line stats when absent.
	if patchDiff := ExtractStructuredPatchDiff(rawToolUseResult); patchDiff != "" && len(meta.Changes) > 0 {
		adds, dels := countUnifiedDiffLines(patchDiff)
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

	contentText := extractClaudeToolContent(rawContent)
	stdoutText, stderrText, explicitExit := parseClaudeToolUseResult(rawToolUseResult)

	output := contentText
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

	// CRITICAL: evaluate non_execution_kind BEFORE synthesizing exitCode=1 so user-interrupted
	// commands render as `interrupted` rather than red `failed` + `Exit 1`!
	nonExecKind := strings.ToLower(ParseToolResultNonExecutionKind(rawToolResultMeta))
	isInterrupted := nonExecKind == "user-rejected" || nonExecKind == "interrupted"

	exitCode := explicitExit
	if meta.StepKind == agentsvc.StepKindCommand && exitCode == nil && !isInterrupted {
		code := int32(0)
		if isError {
			code = 1
		}
		exitCode = &code
	}

	failed := !isInterrupted && (isError || (exitCode != nil && *exitCode != 0))
	status := "completed"
	if isInterrupted {
		status = "interrupted"
		exitCode = nil
	} else if failed {
		status = "failed"
	}

	stderrTail := stderrText
	if stderrTail == "" && failed {
		stderrTail = output
	}
	stderrTail = agentsvc.CapUTF8BytesTail(stderrTail, agentsvc.MaxHandoffCommandTailBytes)

	nowMs := time.Now().UnixMilli()
	var durMs int64
	if meta.StartedAtMs > 0 && nowMs > meta.StartedAtMs {
		durMs = nowMs - meta.StartedAtMs
	}
	item := &agentsvc.TurnItem{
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
	s.emitEvent(agentsvc.SessionEvent{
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

func extractClaudeToolContent(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s
		}
	}
	if trimmed[0] == '[' {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &parts) == nil {
			var lines []string
			for _, p := range parts {
				if p.Text != "" {
					lines = append(lines, p.Text)
				}
			}
			return strings.Join(lines, "\n")
		}
	}
	return string(trimmed)
}

func parseClaudeToolUseResult(raw json.RawMessage) (stdout, stderr string, exitCode *int32) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", "", nil
	}
	var obj struct {
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
		ExitCode *int32 `json:"exitCode"`
		ExitSnk  *int32 `json:"exit_code"`
	}
	if json.Unmarshal(trimmed, &obj) != nil {
		return "", "", nil
	}
	ec := obj.ExitCode
	if ec == nil {
		ec = obj.ExitSnk
	}
	return obj.Stdout, obj.Stderr, ec
}

func (s *Session) handleResultFrame(line []byte) {
	s.finalizeResultFrame(line, false)
}

func countUnifiedDiffLines(diff string) (additions, deletions int) {
	for _, ln := range strings.Split(diff, "\n") {
		if strings.HasPrefix(ln, "+++") || strings.HasPrefix(ln, "---") || strings.HasPrefix(ln, "@@") {
			continue
		}
		if strings.HasPrefix(ln, "+") {
			additions++
		} else if strings.HasPrefix(ln, "-") {
			deletions++
		}
	}
	return additions, deletions
}

func (s *Session) applyClaudeTaskListResult(toolLower string, rawInput, rawContent, rawToolUseResult json.RawMessage) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks.taskList == nil {
		s.tasks.taskList = make(map[string]*claudeTaskItem)
	}
	upsert := func(id, subject, status string) {
		id = strings.TrimSpace(id)
		subject = strings.TrimSpace(subject)
		status = strings.ToLower(strings.TrimSpace(status))
		if id == "" {
			id = fmt.Sprintf("%d", len(s.tasks.taskListOrder)+1)
		}
		if status == "deleted" {
			delete(s.tasks.taskList, id)
			return
		}
		item, exists := s.tasks.taskList[id]
		if !exists {
			item = &claudeTaskItem{ID: id}
			s.tasks.taskList[id] = item
			s.tasks.taskListOrder = append(s.tasks.taskListOrder, id)
		}
		if subject != "" {
			item.Subject = subject
		}
		if status != "" {
			item.Status = status
		} else if item.Status == "" {
			item.Status = "pending"
		}
	}

	switch toolLower {
	case "taskcreate":
		var in struct {
			Subject string `json:"subject"`
			Status  string `json:"status"`
		}
		_ = json.Unmarshal(rawInput, &in)
		var res struct {
			Task *struct {
				ID      string `json:"id"`
				Subject string `json:"subject"`
				Status  string `json:"status"`
			} `json:"task"`
		}
		_ = json.Unmarshal(rawToolUseResult, &res)
		id := ""
		subj := in.Subject
		st := in.Status
		if res.Task != nil {
			id = res.Task.ID
			if res.Task.Subject != "" {
				subj = res.Task.Subject
			}
			if res.Task.Status != "" {
				st = res.Task.Status
			}
		}
		if strings.TrimSpace(subj) != "" {
			upsert(id, subj, st)
		}
	case "taskupdate":
		var in struct {
			TaskID  string `json:"taskId"`
			Subject string `json:"subject"`
			Status  string `json:"status"`
		}
		if json.Unmarshal(rawInput, &in) == nil && strings.TrimSpace(in.TaskID) != "" {
			upsert(in.TaskID, in.Subject, in.Status)
		}
	case "tasklist":
		var res struct {
			Tasks []struct {
				ID      string `json:"id"`
				Subject string `json:"subject"`
				Status  string `json:"status"`
			} `json:"tasks"`
		}
		if json.Unmarshal(rawToolUseResult, &res) == nil && len(res.Tasks) > 0 {
			for _, t := range res.Tasks {
				upsert(t.ID, t.Subject, t.Status)
			}
		}
	}
	_ = rawContent

	var b strings.Builder
	for _, id := range s.tasks.taskListOrder {
		item := s.tasks.taskList[id]
		if item == nil {
			continue
		}
		lbl := strings.TrimSpace(item.Subject)
		if lbl == "" {
			lbl = "Task #" + item.ID
		}
		mark := "[ ]"
		switch item.Status {
		case "completed", "done":
			mark = "[x]"
		case "in_progress":
			mark = "[-]"
		}
		b.WriteString("- ")
		b.WriteString(mark)
		b.WriteByte(' ')
		b.WriteString(lbl)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}
