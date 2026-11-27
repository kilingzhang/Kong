//go:build !ios && !android

package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentsvc"
	"strconv"
	"strings"
	"time"
)

// evaluateUserDialog handles Claude Code's `request_user_dialog` (`resume_return`) stale-session
// compaction dialog (matching T3 Code ClaudeAdapterV2 onUserDialog + claudeCompaction.ts).
func (s *Session) evaluateUserDialog(ctx context.Context, turnID, requestID string, raw json.RawMessage) (map[string]any, string) {
	var dlg struct {
		DialogKind  string `json:"dialog_kind"`
		DialogKindC string `json:"dialogKind"`
		DialogType  string `json:"dialog_type"`
		Kind        string `json:"kind"`
		TokenCount  int64  `json:"token_count"`
		IdleMinutes int    `json:"idle_minutes"`
		Message     string `json:"message"`
		Payload     *struct {
			SessionAgeMinutes int   `json:"sessionAgeMinutes"`
			EstimatedTokens   int64 `json:"estimatedTokens"`
		} `json:"payload"`
	}
	_ = json.Unmarshal(raw, &dlg)
	kind := strings.ToLower(strings.TrimSpace(dlg.DialogKind))
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(dlg.DialogKindC))
	}
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(dlg.DialogType))
	}
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(dlg.Kind))
	}
	if kind != "" && kind != "resume_return" {
		return nil, fmt.Sprintf("unsupported user dialog kind: %s", kind)
	}
	cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
	if cfg.IdleCompactionMode == agentsvc.ClaudeIdleCompactionNever {
		return map[string]any{
			"behavior": "completed",
			"result":   "continue",
		}, ""
	}
	if s.onApproval == nil {
		return map[string]any{"behavior": "cancelled"}, ""
	}
	ageMins := dlg.IdleMinutes
	estTokens := dlg.TokenCount
	if dlg.Payload != nil {
		if dlg.Payload.SessionAgeMinutes > 0 {
			ageMins = dlg.Payload.SessionAgeMinutes
		}
		if dlg.Payload.EstimatedTokens > 0 {
			estTokens = dlg.Payload.EstimatedTokens
		}
	}
	questionText := strings.TrimSpace(dlg.Message)
	if questionText == "" {
		if estTokens > 0 && ageMins > 0 {
			questionText = fmt.Sprintf("This session has been idle for %s with ~%s tokens in context. Compact it before continuing?", formatSessionAgeMinutes(ageMins), formatCommaInt64(estTokens))
		} else {
			questionText = "This session's prompt cache has expired. Compact conversation history before continuing?"
		}
	}
	argsRaw, _ := json.Marshal(map[string]any{
		"questions": []map[string]any{{
			"header":   "Compact stale session",
			"question": questionText,
			"options": []map[string]any{
				{"label": "Compact and continue", "description": "Summarize history first, then send your message"},
				{"label": "Keep full history", "description": "Continue without compacting this time"},
				{"label": "Don't ask again", "description": "Keep full history and skip future resume compaction prompts"},
			},
		}},
	})
	dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
		RequestID:      "user-dialog:" + requestID,
		TurnID:         turnID,
		ItemID:         "user-dialog:" + requestID,
		Kind:           agentsvc.PendingRequestUserInput,
		ToolName:       "AskUserQuestion",
		Cwd:            s.cwd,
		Arguments:      argsRaw,
		IsUserInput:    true,
		BypassOverride: true,
	})
	if err != nil {
		return map[string]any{"behavior": "cancelled"}, ""
	}
	action := strings.ToLower(strings.TrimSpace(dec.Action))
	if action == "cancel" || action == "decline" || action == "deny" {
		return map[string]any{"behavior": "cancelled"}, ""
	}
	choice := ""
	for _, vals := range dec.Answers {
		if len(vals) > 0 && strings.TrimSpace(vals[0]) != "" {
			choice = strings.ToLower(strings.TrimSpace(vals[0]))
			break
		}
	}
	switch {
	case strings.Contains(choice, "compact"):
		return map[string]any{"behavior": "completed", "result": "compact"}, ""
	case strings.Contains(choice, "don't ask") || strings.Contains(choice, "never"):
		if s.driver.onResumeCompactionNever != nil {
			s.driver.onResumeCompactionNever(s.providerInstanceID)
		}
		return map[string]any{"behavior": "completed", "result": "never"}, ""
	default:
		return map[string]any{"behavior": "completed", "result": "continue"}, ""
	}
}

// stripSchemaDefaults removes `"default"` ONLY from each property schema under `schema["properties"]`,
// never deleting a legitimate form property literally named `"default"` (T3 Code ClaudeAdapterV2:4778-4794).
func stripSchemaDefaults(schema map[string]any) map[string]any {
	if schema == nil {
		return nil
	}
	out := make(map[string]any, len(schema))
	for k, v := range schema {
		if k == "properties" {
			if props, ok := v.(map[string]any); ok {
				cleanProps := make(map[string]any, len(props))
				for propName, propVal := range props {
					if propMap, okMap := propVal.(map[string]any); okMap {
						cp := make(map[string]any, len(propMap))
						for pk, pv := range propMap {
							if pk == "default" {
								continue
							}
							cp[pk] = pv
						}
						cleanProps[propName] = cp
					} else {
						cleanProps[propName] = propVal
					}
				}
				out[k] = cleanProps
				continue
			}
		}
		out[k] = v
	}
	return out
}

func buildMCPElicitationFormContent(schema map[string]any, answers map[string][]string) map[string]any {
	content := make(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	for fieldName, vals := range answers {
		if len(vals) == 0 {
			continue
		}
		rawVal := strings.TrimSpace(vals[0])
		propSchema, _ := props[fieldName].(map[string]any)
		fieldType, _ := propSchema["type"].(string)
		switch strings.ToLower(strings.TrimSpace(fieldType)) {
		case "boolean":
			content[fieldName] = strings.EqualFold(rawVal, "true") || rawVal == "1" || strings.EqualFold(rawVal, "yes")
		case "integer":
			if n, err := strconv.ParseInt(rawVal, 10, 64); err == nil {
				content[fieldName] = n
			}
		case "number":
			if f, err := strconv.ParseFloat(rawVal, 64); err == nil {
				content[fieldName] = f
			}
		case "array":
			content[fieldName] = vals
		default:
			content[fieldName] = rawVal
		}
	}
	return content
}

func (s *Session) evaluateMCPElicitation(ctx context.Context, turnID, requestID string, raw json.RawMessage) map[string]any {
	var req struct {
		ServerName         string         `json:"serverName"`
		MCPServerName      string         `json:"mcp_server_name"`
		DisplayName        string         `json:"display_name"`
		Title              string         `json:"title"`
		Description        string         `json:"description"`
		Message            string         `json:"message"`
		Mode               string         `json:"mode"`
		URL                string         `json:"url"`
		RequestedSchema    map[string]any `json:"requestedSchema"`
		RequestedSchemaSnk map[string]any `json:"requested_schema"`
	}
	if json.Unmarshal(raw, &req) != nil || s.onApproval == nil {
		return map[string]any{"action": "cancel"}
	}
	serverName := strings.TrimSpace(req.MCPServerName)
	if serverName == "" {
		serverName = strings.TrimSpace(req.ServerName)
	}
	if serverName == "" {
		serverName = strings.TrimSpace(req.DisplayName)
	}
	schema := req.RequestedSchemaSnk
	if len(schema) == 0 {
		schema = req.RequestedSchema
	}
	message := strings.TrimSpace(req.Message)
	if message == "" {
		message = strings.TrimSpace(req.Description)
	}
	if message == "" {
		message = strings.TrimSpace(req.Title)
	}
	// Match T3 Code onElicitationEffect: cancel unrenderable `url` mode elicitations.
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "" && mode != "form" {
		return map[string]any{"action": "cancel"}
	}
	grantKey := serverName + "\x00" + message
	s.mu.Lock()
	if cached, ok := s.mcp.mcpElicitationGrants[grantKey]; ok {
		s.mu.Unlock()
		resp := map[string]any{"action": "accept"}
		if len(cached) > 0 {
			resp["content"] = cached
		}
		return resp
	}
	s.mu.Unlock()

	cleanSchema := stripSchemaDefaults(schema)
	normPayload, _ := json.Marshal(map[string]any{
		"serverName":      serverName,
		"message":         message,
		"mode":            "form",
		"url":             strings.TrimSpace(req.URL),
		"requestedSchema": cleanSchema,
	})

	dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
		RequestID:      "mcp-elicitation:" + requestID,
		TurnID:         turnID,
		ItemID:         "mcp-elicitation:" + requestID,
		Kind:           agentsvc.PendingRequestMcpElicitation,
		ToolName:       serverName,
		Command:        message,
		DecisionReason: message,
		Cwd:            s.cwd,
		Arguments:      normPayload,
		BypassOverride: true,
	})
	if err != nil {
		return map[string]any{"action": "cancel"}
	}
	action := strings.ToLower(strings.TrimSpace(dec.Action))
	scope := strings.ToLower(strings.TrimSpace(dec.GrantScope))
	switch action {
	case "accept", "allow", "approve", "acceptforsession", "accept_for_session":
		content := buildMCPElicitationFormContent(schema, dec.Answers)
		if action == "acceptforsession" || action == "accept_for_session" || scope == "session" {
			s.mu.Lock()
			if s.mcp.mcpElicitationGrants == nil {
				s.mcp.mcpElicitationGrants = make(map[string]map[string]any)
			}
			s.mcp.mcpElicitationGrants[grantKey] = content
			s.mu.Unlock()
		}
		resp := map[string]any{"action": "accept"}
		if len(content) > 0 {
			resp["content"] = content
		}
		return resp
	case "decline", "deny", "reject":
		return map[string]any{"action": "decline"}
	default:
		return map[string]any{"action": "cancel"}
	}
}

func (s *Session) evaluateCanUseTool(ctx context.Context, turnID string, payload canUseToolPayload) map[string]any {
	toolName := strings.TrimSpace(payload.ToolName)
	isAskUser := strings.EqualFold(toolName, "AskUserQuestion")

	var updatedInput map[string]any
	if len(payload.Input) > 0 {
		_ = json.Unmarshal(payload.Input, &updatedInput)
	}
	if updatedInput == nil {
		updatedInput = map[string]any{}
	}

	// Align with T3 Code: capture proposed plan on ExitPlanMode, emit plan item, and deny so
	// Claude stops and waits for user approval instead of silently switching out of plan mode.
	if strings.EqualFold(toolName, "ExitPlanMode") {
		s.mu.Lock()
		nativeID := s.nativeThreadID
		s.mcp.activePermissionMode = "plan"
		s.mu.Unlock()
		if planMD := ParseExitPlanMode(payload.Input); planMD != "" {
			itemID := strings.TrimSpace(payload.ToolUseID)
			if itemID == "" {
				itemID = turnID + "-plan"
			}
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "item_completed",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				ItemID:    itemID,
				Status:    "completed",
				Item: &agentsvc.TurnItem{
					ID:     itemID,
					Kind:   "plan",
					Text:   planMD,
					Status: "completed",
				},
			})
		}
		resp := map[string]any{
			"behavior": "deny",
			"message":  "The client captured your proposed plan. Stop here and wait for the user's feedback or implementation request in a later turn.",
		}
		if payload.ToolUseID != "" {
			resp["toolUseID"] = payload.ToolUseID
		}
		return resp
	}

	// Align with T3 Code: block Claude Code's dangerous-removal warnings in bypassPermissions mode
	// unless an explicit user ask-rule matched.
	s.mu.Lock()
	activePerm := s.mcp.activePermissionMode
	s.mu.Unlock()
	safetyReason := payload.effectiveDecisionReason()
	hasMatchedAsk := len(bytes.TrimSpace(payload.MatchedAskRule)) > 0 && !bytes.Equal(bytes.TrimSpace(payload.MatchedAskRule), []byte("null"))
	if strings.EqualFold(toolName, "Bash") &&
		activePerm == "bypassPermissions" &&
		!hasMatchedAsk &&
		IsDangerousRemovalDecisionReason(safetyReason) {
		resp := map[string]any{
			"behavior": "deny",
			"message":  "Claude Code's removal safety check denied this command; the user did not reject it. The command did not run. Do not bypass the check by splitting the removal, putting it in a script, or using another tool or shell. If the warning below supplies a safe rewrite, use it and let the same check evaluate it. Otherwise continue the rest of the task without the removal and tell the user what you needed to delete and why. Warning: " + safetyReason,
		}
		if payload.ToolUseID != "" {
			resp["toolUseID"] = payload.ToolUseID
		}
		return resp
	}

	kind := agentsvc.PendingRequestCommandExecution
	commandStr := ""
	switch strings.ToLower(toolName) {
	case "askuserquestion":
		kind = agentsvc.PendingRequestUserInput
	case "edit", "write", "multiedit", "notebookedit":
		kind = agentsvc.PendingRequestFileChange
	case "bash":
		kind = agentsvc.PendingRequestCommandExecution
		if cmd, ok := updatedInput["command"].(string); ok {
			commandStr = cmd
		}
	default:
		if strings.HasPrefix(toolName, "mcp__") {
			kind = agentsvc.PendingRequestDynamicToolCall
		}
	}

	// `can_use_tool` is installed in ALL modes (including full-access/bypassPermissions) so
	// AskUserQuestion, explicit user `ask` rules, CLI safety checks, and HookChain soft-gates
	// ALWAYS surface through OnApproval (matching T3 Code requiresClaudeApproval).
	if s.onApproval != nil {
		reason := safetyReason
		if reason == "" {
			if t := strings.TrimSpace(payload.Title); t != "" {
				reason = t
			} else if d := strings.TrimSpace(payload.Description); d != "" {
				reason = d
			}
		}
		req := agentsvc.ApprovalRequest{
			RequestID:               payload.ToolUseID,
			TurnID:                  turnID,
			ItemID:                  payload.ToolUseID,
			Kind:                    kind,
			ToolName:                toolName,
			Command:                 commandStr,
			Cwd:                     s.cwd,
			Arguments:               payload.Input,
			IsUserInput:             isAskUser,
			BypassOverride:          activePerm == "bypassPermissions" || activePerm == "auto" || hasMatchedAsk,
			DecisionReason:          reason,
			SuppressAlwaysAllowRule: payload.SuppressAlwaysAllowRule,
		}
		dec, err := s.onApproval(ctx, req)
		if err != nil {
			resp := map[string]any{
				"behavior": "deny",
				"message":  err.Error(),
			}
			if payload.ToolUseID != "" {
				resp["toolUseID"] = payload.ToolUseID
			}
			return resp
		}
		if isAskUser {
			// Map answers onto exact Claude question text keys (also tolerating legacy "q-N" IDs).
			// Always populate `answers` (even `{}`) on allow (matching T3 Code ClaudeAdapterV2:12881-12893).
			parsedQs := ParseAskUserQuestions(payload.Input)
			legacyMap := make(map[string]string, len(parsedQs))
			for idx, pq := range parsedQs {
				if pq.Question != "" {
					legacyMap["q-"+strconv.Itoa(idx+1)] = pq.Question
				}
			}
			flatAnswers := make(map[string]string, len(dec.Answers))
			for qKey, vals := range dec.Answers {
				targetKey := qKey
				if mapped, ok := legacyMap[qKey]; ok {
					targetKey = mapped
				}
				flatAnswers[targetKey] = strings.Join(vals, ", ")
			}
			updatedInput["answers"] = flatAnswers
		}
		// Strip setMode permission suggestions when not in full-access bypass mode to avoid silent mode escalation.
		stripSetMode := activePerm != "bypassPermissions"
		resp := BuildPermissionResponse(toolName, payload.ToolUseID, updatedInput, payload.effectiveSuggestions(), dec)
		if stripSetMode {
			if _, hasUpd := resp["updatedPermissions"]; hasUpd {
				resp["updatedPermissions"] = toSessionPermissionUpdatesFiltered(toolName, payload.effectiveSuggestions(), true)
			}
		}
		return resp
	}

	if isAskUser {
		return map[string]any{
			"behavior": "deny",
			"message":  "No interactive user input handler is attached for AskUserQuestion.",
		}
	}
	if s.runtimeMode == agentsvc.RuntimeModeFullAccess {
		return map[string]any{
			"behavior":     "allow",
			"updatedInput": updatedInput,
		}
	}
	return map[string]any{
		"behavior": "deny",
		"message":  "No approval handler configured for restricted runtime mode.",
	}
}

type claudeStreamMessageUsageFrame struct {
	InputTokens              int64                  `json:"input_tokens"`
	CacheCreationInputTokens int64                  `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64                  `json:"cache_read_input_tokens"`
	OutputTokens             int64                  `json:"output_tokens"`
	Iterations               []claudeUsageIteration `json:"iterations,omitempty"`
	CacheCreation            *struct {
		Ephemeral1hInputTokens int64 `json:"ephemeral_1h_input_tokens"`
		Ephemeral5mInputTokens int64 `json:"ephemeral_5m_input_tokens"`
	} `json:"cache_creation,omitempty"`
	OutputTokensDetails *struct {
		ThinkingTokens int64 `json:"thinking_tokens"`
	} `json:"output_tokens_details,omitempty"`
}

type claudeStreamMessageFrame struct {
	ID    string                         `json:"id,omitempty"`
	Model string                         `json:"model"`
	Usage *claudeStreamMessageUsageFrame `json:"usage"`
}

type claudeStreamDeltaUsageFrame struct {
	InputTokens              *int64                 `json:"input_tokens,omitempty"`
	CacheCreationInputTokens *int64                 `json:"cache_creation_input_tokens,omitempty"`
	CacheReadInputTokens     *int64                 `json:"cache_read_input_tokens,omitempty"`
	OutputTokens             int64                  `json:"output_tokens"`
	Iterations               []claudeUsageIteration `json:"iterations,omitempty"`
	OutputTokensDetails      *struct {
		ThinkingTokens int64 `json:"thinking_tokens"`
	} `json:"output_tokens_details,omitempty"`
}

func claudeStreamUsageFromFrame(model string, u *claudeStreamMessageUsageFrame) claudeStreamMessageUsage {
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

func (s *Session) handleStreamEvent(line []byte) {
	var frame struct {
		ParentToolUseID string `json:"parent_tool_use_id,omitempty"`
		Event           struct {
			Type         string `json:"type"`
			Index        int    `json:"index"`
			ContentBlock *struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
			} `json:"content_block,omitempty"`
			Message *claudeStreamMessageFrame    `json:"message"`
			Usage   *claudeStreamDeltaUsageFrame `json:"usage,omitempty"`
			Delta   struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
			} `json:"delta"`
		} `json:"event"`
	}
	if json.Unmarshal(line, &frame) != nil {
		return
	}
	// Ignore subagent stream events on the root text timeline (matching T3 Code).
	if strings.TrimSpace(frame.ParentToolUseID) != "" {
		return
	}

	s.mu.Lock()
	turnID := s.turn.activeTurnID
	nativeID := s.nativeThreadID
	if s.stream.streamBlocks == nil {
		s.stream.streamBlocks = make(map[int]*claudeStreamBlockState)
	}
	s.mu.Unlock()

	switch frame.Event.Type {
	case "message_start":
		s.handleStreamMessageStart(nativeID, turnID, frame.Event.Message)

	case "message_delta":
		s.handleStreamMessageDelta(nativeID, turnID, frame.Event.Usage)

	case "content_block_start":
		if frame.Event.ContentBlock != nil {
			cb := frame.Event.ContentBlock
			st := &claudeStreamBlockState{blockType: cb.Type}
			s.mu.Lock()
			s.stream.streamBlocks[frame.Event.Index] = st
			s.mu.Unlock()
			switch cb.Type {
			case "thinking":
				if cb.Thinking != "" {
					s.mu.Lock()
					s.stream.streamedThinking = true
					st.streamed = true
					st.text = cb.Thinking
					s.mu.Unlock()
					s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", cb.Thinking)
				}
			case "text":
				if cb.Text != "" {
					s.mu.Lock()
					s.stream.streamedText = true
					st.streamed = true
					st.text = cb.Text
					s.mu.Unlock()
					s.streamTextChunk(nativeID, turnID, "assistant", "agent_delta", cb.Text)
				}
			}
		}

	case "content_block_stop":
		s.flushOpenStreamItem(nativeID, turnID)

	case "content_block_delta":
		switch frame.Event.Delta.Type {
		case "thinking_delta":
			if frame.Event.Delta.Thinking != "" {
				s.mu.Lock()
				s.stream.streamedThinking = true
				if st := s.stream.streamBlocks[frame.Event.Index]; st != nil {
					st.streamed = true
					st.text += frame.Event.Delta.Thinking
				} else {
					s.stream.streamBlocks[frame.Event.Index] = &claudeStreamBlockState{blockType: "thinking", streamed: true, text: frame.Event.Delta.Thinking}
				}
				s.mu.Unlock()
				s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", frame.Event.Delta.Thinking)
			}
		case "text_delta":
			if frame.Event.Delta.Text != "" {
				s.mu.Lock()
				s.stream.streamedText = true
				if st := s.stream.streamBlocks[frame.Event.Index]; st != nil {
					st.streamed = true
					st.text += frame.Event.Delta.Text
				} else {
					s.stream.streamBlocks[frame.Event.Index] = &claudeStreamBlockState{blockType: "text", streamed: true, text: frame.Event.Delta.Text}
				}
				s.mu.Unlock()
				s.streamTextChunk(nativeID, turnID, "assistant", "agent_delta", frame.Event.Delta.Text)
			}
		}
	}
}

func (s *Session) handleStreamMessageStart(nativeID, turnID string, msg *claudeStreamMessageFrame) {
	var msgID, msgModel string
	if msg != nil {
		msgID = strings.TrimSpace(msg.ID)
		msgModel = strings.TrimSpace(msg.Model)
	}
	isSynthetic := strings.EqualFold(msgModel, "<synthetic>")
	s.mu.Lock()
	s.stopRetryBudgetTimerLocked()
	s.stream.streamBlocks = make(map[int]*claudeStreamBlockState)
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

func (s *Session) handleStreamMessageDelta(nativeID, turnID string, u *claudeStreamDeltaUsageFrame) {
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
	inTok, cachedTok, outTok := extractClaudeContextTokens(u.Iterations, u.InputTokens, u.CacheCreationInputTokens, u.CacheReadInputTokens, u.OutputTokens)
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
	stepSnap := &agentsvc.TokenUsageSnapshot{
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

	emitSnap := &agentsvc.TokenUsageSnapshot{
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
	s.emitEvent(agentsvc.SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  s.sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		Status:     stepStatus,
		DurationMs: stepDurationMs,
		TokenUsage: emitSnap,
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
	lookupReported := func(key string) int64 {
		if key == "" {
			return 0
		}
		return reportedWindows[key]
	}
	for _, key := range []string{s.model, s.procState.startedWithModel} {
		if w := lookupReported(key); w > 0 {
			v := w
			return &v
		}
	}
	wantCanon := agentsvc.ResolveClaudeReportedModelSlug(s.model)
	var reportedMatched int64
	for k, w := range reportedWindows {
		if w <= 0 {
			continue
		}
		if wantCanon != "" && agentsvc.ResolveClaudeReportedModelSlug(k) == wantCanon && w > reportedMatched {
			reportedMatched = w
		}
	}
	if reportedMatched > 0 {
		return &reportedMatched
	}

	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(s.model)), "[1m]") {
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
		if key != "" {
			if w := s.usage.contextWindows[key]; w > 0 {
				v := w
				return &v
			}
		}
	}
	var cachedMatched int64
	for k, w := range s.usage.contextWindows {
		if w <= 0 {
			continue
		}
		if wantCanon != "" && agentsvc.ResolveClaudeReportedModelSlug(k) == wantCanon && w > cachedMatched {
			cachedMatched = w
		}
	}
	if cachedMatched > 0 {
		return &cachedMatched
	}

	if w := agentsvc.ResolveClaudeEffectiveContextTokens(s.model, s.contextWindow); w > 0 {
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
