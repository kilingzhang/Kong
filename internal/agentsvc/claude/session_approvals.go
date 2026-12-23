//go:build !ios && !android

package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strconv"
	"strings"
)

func (s *Session) evaluateUserDialog(ctx context.Context, turnID, requestID string, dlg protocol.UserDialogRequest) (map[string]any, error) {
	if kind := dlg.EffectiveKind(); kind != "" && kind != "resume_return" {
		return nil, fmt.Errorf("unsupported user dialog kind: %s", kind)
	}
	cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
	if cfg.IdleCompactionMode == agentproto.ClaudeIdleCompactionNever {
		return map[string]any{"behavior": "completed", "result": "continue"}, nil
	}
	if s.onApproval == nil {
		return map[string]any{"behavior": "cancelled"}, nil
	}
	argsRaw, _ := json.Marshal(map[string]any{
		"questions": []map[string]any{{
			"header":      "Compact stale session",
			"question":    dlg.FormatResumeReturnQuestion(),
			"choicesOnly": true,
			"options": []map[string]any{
				{"label": "Compact and continue", "description": "Summarize history first, then send your message"},
				{"label": agentsvc.KeepFullHistory, "description": "Continue without compacting this time"},
				{"label": "Don't ask again", "description": "Keep full history and skip future resume compaction prompts"},
			},
		}},
	})
	dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
		RequestID:      agentsvc.EngineDialogPrefix + requestID,
		TurnID:         turnID,
		ItemID:         agentsvc.EngineDialogPrefix + requestID,
		Kind:           agentproto.PendingRequestUserInput,
		ToolName:       "AskUserQuestion",
		Cwd:            s.cwd,
		Arguments:      argsRaw,
		IsUserInput:    true,
		BypassOverride: true,
	})
	if err != nil {
		return map[string]any{"behavior": "cancelled"}, nil
	}
	action := strings.ToLower(strings.TrimSpace(dec.Action))
	if action == "cancel" || action == "decline" || action == "deny" {
		return map[string]any{"behavior": "cancelled"}, nil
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
		return map[string]any{"behavior": "completed", "result": "compact"}, nil
	case strings.Contains(choice, "don't ask") || strings.Contains(choice, "never"):
		if s.driver.onResumeCompactionNever != nil {
			s.driver.onResumeCompactionNever(s.providerInstanceID)
		}
		return map[string]any{"behavior": "completed", "result": "never"}, nil
	default:
		return map[string]any{"behavior": "completed", "result": "continue"}, nil
	}
}

func (s *Session) evaluateMCPElicitation(ctx context.Context, turnID, requestID string, req protocol.MCPElicitationRequest) map[string]any {
	if s.onApproval == nil {
		return map[string]any{"action": "cancel"}
	}
	serverName := req.EffectiveServerName()
	schema := req.EffectiveSchema()
	message := req.EffectiveMessage()
	if mode := req.EffectiveMode(); mode != "" && mode != "form" {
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

	normPayload, _ := json.Marshal(map[string]any{
		"serverName":      serverName,
		"message":         message,
		"mode":            "form",
		"url":             strings.TrimSpace(req.URL),
		"requestedSchema": protocol.StripSchemaDefaults(schema),
	})
	dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
		RequestID:      "mcp-elicitation:" + requestID,
		TurnID:         turnID,
		ItemID:         "mcp-elicitation:" + requestID,
		Kind:           agentproto.PendingRequestMcpElicitation,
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
		content := protocol.BuildMCPElicitationFormContent(schema, dec.Answers)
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

func (s *Session) evaluateCanUseTool(ctx context.Context, turnID string, payload protocol.CanUseToolRequest) map[string]any {
	toolName := strings.TrimSpace(payload.ToolName)
	updatedInput := decodeUpdatedToolInput(payload.Input)
	if strings.EqualFold(toolName, "ExitPlanMode") {
		return s.handleExitPlanModeApproval(turnID, payload)
	}

	s.mu.Lock()
	activePerm := s.mcp.activePermissionMode
	s.mu.Unlock()
	safetyReason := payload.EffectiveDecisionReason()
	trimmedAsk := bytes.TrimSpace(payload.MatchedAskRule)
	hasMatchedAsk := len(trimmedAsk) > 0 && !bytes.Equal(trimmedAsk, []byte("null"))
	if strings.EqualFold(toolName, "Bash") &&
		activePerm == "bypassPermissions" &&
		!hasMatchedAsk &&
		protocol.IsDangerousRemovalDecisionReason(safetyReason) {
		return denyWithToolUseID(payload.ToolUseID, "Claude Code's removal safety check denied this command; the user did not reject it. The command did not run. Do not bypass the check by splitting the removal, putting it in a script, or using another tool or shell. If the warning below supplies a safe rewrite, use it and let the same check evaluate it. Otherwise continue the rest of the task without the removal and tell the user what you needed to delete and why. Warning: "+safetyReason)
	}

	if s.runsWithoutAsking(toolName, updatedInput, activePerm == "bypassPermissions") {
		return protocol.BuildPermissionResponse(toolName, payload.ToolUseID, updatedInput, nil, protocol.PermissionDecision{Action: "accept"})
	}

	isAskUser := strings.EqualFold(toolName, "AskUserQuestion")
	if s.onApproval == nil {
		if isAskUser {
			return map[string]any{"behavior": "deny", "message": "No interactive user input handler is attached for AskUserQuestion."}
		}
		if s.runtimeMode == agentproto.RuntimeModeFullAccess {
			return map[string]any{"behavior": "allow", "updatedInput": updatedInput}
		}
		return map[string]any{"behavior": "deny", "message": "No approval handler configured for restricted runtime mode."}
	}

	kind, commandStr := classifyApprovalTool(toolName, updatedInput)
	call, onProject := s.project.Call(toolName, updatedInput)
	if onProject {
		kind, commandStr = agentproto.PendingRequestCommandExecution, call.Command()
	}
	reason := agentsvc.FirstNonEmptyString(safetyReason, strings.TrimSpace(payload.Title), strings.TrimSpace(payload.Description))
	dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
		RequestID:      payload.ToolUseID,
		TurnID:         turnID,
		ItemID:         payload.ToolUseID,
		Kind:           kind,
		ToolName:       toolName,
		Command:        commandStr,
		Cwd:            s.cwd,
		Arguments:      payload.Input,
		IsUserInput:    isAskUser,
		BypassOverride: activePerm == "bypassPermissions" || activePerm == "auto" || hasMatchedAsk,
		DecisionReason: reason,
		// Claude would allow every command, as it knows them as one tool.
		SuppressAlwaysAllowRule: payload.AllowCoversSingleCall() || onProject,
		PushHooks:               agentsvc.DetectGitPushRepoHooks(s.cwd, commandStr),
	})
	if err != nil {
		return denyWithToolUseID(payload.ToolUseID, err.Error())
	}
	if isAskUser {
		applyAskUserAnswers(payload.Input, dec.Answers, updatedInput)
	}
	suggestions := payload.EffectiveSuggestions()
	decision := protocol.PermissionDecision{
		Action:     dec.Action,
		GrantScope: dec.GrantScope,
		Answers:    dec.Answers,
	}
	if payload.AutoModeUnchecked || onProject {
		// Auto mode did not safety-check this call, so an allow covers this call only and
		// must not carry a standing permission rule.
		decision = decision.SingleCall()
	}
	resp := protocol.BuildPermissionResponse(toolName, payload.ToolUseID, updatedInput, suggestions, decision)
	if activePerm != "bypassPermissions" {
		if _, hasUpd := resp["updatedPermissions"]; hasUpd {
			resp["updatedPermissions"] = protocol.ToSessionPermissionUpdatesFiltered(toolName, suggestions, true)
		}
	}
	return resp
}

func (s *Session) handleExitPlanModeApproval(turnID string, payload protocol.CanUseToolRequest) map[string]any {
	s.mu.Lock()
	nativeID := s.nativeThreadID
	s.mcp.activePermissionMode = "plan"
	s.mu.Unlock()
	if planMD := protocol.ParseExitPlanMode(payload.Input); planMD != "" {
		itemID := agentsvc.FirstNonEmptyString(strings.TrimSpace(payload.ToolUseID), turnID+"-plan")
		s.emitEvent(agentproto.SessionEvent{
			Type:      "item_completed",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    itemID,
			Status:    "completed",
			Item: &agentproto.TurnItem{
				ID:     itemID,
				Kind:   "plan",
				Source: "proposed",
				Text:   planMD,
				Status: "completed",
			},
		})
	}
	return denyWithToolUseID(payload.ToolUseID, "The client captured your proposed plan. Stop here and wait for the user's feedback or implementation request in a later turn.")
}

func decodeUpdatedToolInput(raw json.RawMessage) map[string]any {
	var updatedInput map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &updatedInput)
	}
	if updatedInput == nil {
		updatedInput = map[string]any{}
	}
	return updatedInput
}

func denyWithToolUseID(toolUseID, message string) map[string]any {
	resp := map[string]any{"behavior": "deny", "message": message}
	if toolUseID != "" {
		resp["toolUseID"] = toolUseID
	}
	return resp
}

func classifyApprovalTool(toolName string, updatedInput map[string]any) (agentproto.PendingRequestKind, string) {
	switch strings.ToLower(toolName) {
	case "askuserquestion":
		return agentproto.PendingRequestUserInput, ""
	case "edit", "write", "multiedit", "notebookedit":
		return agentproto.PendingRequestFileChange, ""
	case "bash":
		cmd, _ := updatedInput["command"].(string)
		return agentproto.PendingRequestCommandExecution, cmd
	default:
		if strings.HasPrefix(toolName, "mcp__") {
			return agentproto.PendingRequestDynamicToolCall, ""
		}
		return agentproto.PendingRequestCommandExecution, ""
	}
}

func applyAskUserAnswers(rawInput json.RawMessage, answers map[string][]string, updatedInput map[string]any) {
	parsedQs := protocol.ParseAskUserQuestions(rawInput)
	legacyMap := make(map[string]string, len(parsedQs))
	for idx, pq := range parsedQs {
		if pq.Question != "" {
			legacyMap["q-"+strconv.Itoa(idx+1)] = pq.Question
		}
	}
	flatAnswers := make(map[string]string, len(answers))
	for qKey, vals := range answers {
		targetKey := qKey
		if mapped, ok := legacyMap[qKey]; ok {
			targetKey = mapped
		}
		flatAnswers[targetKey] = strings.Join(vals, ", ")
	}
	updatedInput["answers"] = flatAnswers
}
