//go:build !ios && !android

package pi

import (
	"cmp"
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"slices"
	"strings"
	"time"
)

type terminalPiTool struct {
	id   string
	meta inFlightPiTool
}

func (s *Session) finishActiveTurn(status, errText string) {
	s.recordTurnAnchor()
	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	doneCh := s.activeTurnDone
	alive := s.alive
	if turnID == "" {
		s.mu.Unlock()
		return
	}
	s.activeTurnID = ""
	s.activeTurnDone = nil
	s.activeAborted = false
	s.activeTurnErr = ""
	s.pendingEndTurnID = ""
	s.pendingEndStatus = ""
	s.pendingEndErr = ""
	s.pendingEndGen++
	var terminal []terminalPiTool
	if status == "completed" && alive && len(s.inFlightTools) > 0 {
		if s.outlivingTools == nil {
			s.outlivingTools = make(map[string]inFlightPiTool)
		}
		for id, meta := range s.inFlightTools {
			s.outlivingTools[id] = meta
		}
	} else {
		for id, meta := range s.inFlightTools {
			terminal = append(terminal, terminalPiTool{id: id, meta: meta})
		}
	}
	if !alive {
		for id, meta := range s.outlivingTools {
			terminal = append(terminal, terminalPiTool{id: id, meta: meta})
		}
		s.outlivingTools = nil
	}
	s.inFlightTools = nil
	s.mu.Unlock()

	s.emitTerminalPiTools(nativeID, turnID, terminal, status, errText, alive)

	streamStatus := "completed"
	if status != "completed" {
		streamStatus = "interrupted"
	}
	s.flushOpenStreamItemWithStatus(nativeID, turnID, streamStatus)
	s.emitEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    status,
		Error:     errText,
	})
	if doneCh != nil {
		close(doneCh)
	}
	s.armIdleTimer()
}

// failOutlivingTools emits terminal item events for tools that outlived their
// turn when the Pi process dies between turns, so the UI cannot keep showing
// them as running forever.
func (s *Session) failOutlivingTools(status, errText string) {
	s.mu.Lock()
	nativeID := s.nativeThreadID
	terminal := make([]terminalPiTool, 0, len(s.outlivingTools))
	for id, meta := range s.outlivingTools {
		terminal = append(terminal, terminalPiTool{id: id, meta: meta})
	}
	s.outlivingTools = nil
	s.mu.Unlock()
	if len(terminal) == 0 {
		return
	}
	s.emitTerminalPiTools(nativeID, "", terminal, status, errText, false)
}

func (s *Session) emitTerminalPiTools(nativeID, turnID string, terminal []terminalPiTool, status, errText string, alive bool) {
	slices.SortFunc(terminal, func(a, b terminalPiTool) int {
		if c := cmp.Compare(a.meta.StartedAtMs, b.meta.StartedAtMs); c != 0 {
			return c
		}
		return cmp.Compare(a.id, b.id)
	})
	nowMs := time.Now().UnixMilli()
	for _, entry := range terminal {
		id, meta := entry.id, entry.meta
		itemStatus := status
		if !alive {
			itemStatus = "failed"
		}
		if itemStatus == "" || itemStatus == "completed" {
			itemStatus = "interrupted"
		}
		output := errText
		if output == "" {
			output = "Pi stopped before the tool completed."
		}
		var exitCode *int32
		if meta.StepKind == agentsvc.StepKindCommand {
			code := int32(1)
			exitCode = &code
		}
		durationMs := max(int64(0), nowMs-meta.StartedAtMs)
		eventTurnID := meta.TurnID
		if strings.TrimSpace(eventTurnID) == "" {
			eventTurnID = turnID
		}
		s.emitEvent(agentproto.SessionEvent{
			Type:      "item_completed",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    eventTurnID,
			ItemID:    id,
			Item: &agentproto.TurnItem{
				ID:            id,
				Kind:          meta.ItemKind,
				ToolName:      meta.ToolName,
				Command:       meta.Command,
				Cwd:           meta.Cwd,
				Output:        output,
				ExitCode:      exitCode,
				Status:        itemStatus,
				StartedAtMs:   meta.StartedAtMs,
				CompletedAtMs: nowMs,
				DurationMs:    durationMs,
			},
		})
		s.emitStep(agentsvc.StepEvent{
			TurnID:      eventTurnID,
			Kind:        meta.StepKind,
			ToolName:    meta.ToolName,
			Command:     meta.Command,
			Cwd:         meta.Cwd,
			ExitCode:    exitCode,
			StderrTail:  agentsvc.CapUTF8BytesTail(output, agentsvc.MaxHandoffCommandTailBytes),
			StartedAtMs: meta.StartedAtMs,
			DurationMs:  durationMs,
		})
	}
}

func (s *Session) streamTextChunk(nativeID, turnID, itemKind, deltaType, text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	preClose, _, started, curID := s.stream.BeginOrAppend(&s.itemSeq, s.sessionID, nativeID, turnID, itemKind, text)
	s.mu.Unlock()

	agentsvc.EmitTextChunkEvents(s.emitEvent, agentsvc.TextChunkEventInput{
		SessionID: s.sessionID,
		NativeID:  nativeID,
		TurnID:    turnID,
		ItemKind:  itemKind,
		DeltaType: deltaType,
		Delta:     text,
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
	ev, _, ok := s.stream.Close(s.sessionID, nativeID, turnID, finalStatus)
	s.mu.Unlock()
	if ok {
		s.emitEvent(ev)
	}
}

func piToolClassification(toolName string) (itemKind string, stepKind agentsvc.StepKind) {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "bash", "shell", "exec", "command":
		return "command", agentsvc.StepKindCommand
	case "edit", "write", "patch", "apply_patch", "file_change":
		return "file_change", agentsvc.StepKindFileChange
	default:
		return "mcp_tool", agentsvc.StepKindToolCall
	}
}

func extractPiToolCommand(args json.RawMessage) string {
	if len(args) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return ""
	}
	for _, key := range []string{"command", "cmd", "script", "path", "file_path"} {
		if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func extractPiToolOutput(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var obj struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Text   string `json:"text"`
		Output string `json:"output"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		if len(obj.Content) > 0 {
			var parts []string
			for _, c := range obj.Content {
				if c.Text != "" {
					parts = append(parts, c.Text)
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "\n")
			}
		}
		if obj.Output != "" {
			return obj.Output
		}
		if obj.Text != "" {
			return obj.Text
		}
		if obj.Error != "" {
			return obj.Error
		}
	}
	return string(raw)
}

func (s *Session) handleRPCEvent(raw json.RawMessage) {
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return
	}

	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	aborted := s.activeAborted
	s.mu.Unlock()

	if head.Type == "extension_ui_request" {
		go s.handleExtensionUIRequest(raw, turnID)
		return
	}
	if turnID == "" && head.Type != "agent_start" && head.Type != "tool_execution_end" {
		return
	}

	switch head.Type {
	case "agent_start":
		s.mu.Lock()
		s.clearPendingEndLocked(false)
		s.mu.Unlock()

	case "turn_start":
		s.mu.Lock()
		s.turnStepUsageRecorded = false
		s.clearPendingEndLocked(false)
		s.mu.Unlock()

	case "auto_retry_start":
		s.mu.Lock()
		s.clearPendingEndLocked(true)
		s.mu.Unlock()

	case "auto_retry_end":
		s.handlePiAutoRetryEnd(raw, turnID, aborted)

	case "compaction_start":
		s.mu.Lock()
		s.clearPendingEndLocked(false)
		s.mu.Unlock()

	case "compaction_end":
		s.handlePiCompactionEnd(raw, turnID, aborted)

	case "message_end":
		s.recordPiMessageErrorState(raw)
		s.recordPiMessageUsage(raw, nativeID, turnID)

	case "turn_end":
		s.mu.Lock()
		recorded := s.turnStepUsageRecorded
		s.turnStepUsageRecorded = false
		s.mu.Unlock()
		if !recorded {
			s.recordPiMessageUsage(raw, nativeID, turnID)
		}

	case "message_update":
		var ev struct {
			AssistantMessageEvent *struct {
				Type  string          `json:"type"`
				Delta string          `json:"delta"`
				Error json.RawMessage `json:"error"`
			} `json:"assistantMessageEvent"`
		}
		if json.Unmarshal(raw, &ev) != nil || ev.AssistantMessageEvent == nil {
			return
		}
		switch ev.AssistantMessageEvent.Type {
		case "thinking_delta":
			s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", ev.AssistantMessageEvent.Delta)
		case "text_delta":
			s.streamTextChunk(nativeID, turnID, "assistant", "agent_delta", ev.AssistantMessageEvent.Delta)
		case "error":
			if msg := extractPiErrorMessage(ev.AssistantMessageEvent.Error); msg != "" {
				s.mu.Lock()
				s.activeTurnErr = msg
				s.mu.Unlock()
			}
		}

	case "tool_execution_start":
		s.handlePiToolExecutionStart(raw, nativeID, turnID)

	case "tool_execution_update":
		var ev struct {
			ToolCallID    string          `json:"toolCallId"`
			PartialResult json.RawMessage `json:"partialResult"`
		}
		if json.Unmarshal(raw, &ev) != nil || strings.TrimSpace(ev.ToolCallID) == "" {
			return
		}
		delta := extractPiToolOutput(ev.PartialResult)
		if delta == "" {
			return
		}
		s.emitEvent(agentproto.SessionEvent{
			Type:      "command_output_delta",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    strings.TrimSpace(ev.ToolCallID),
			Delta:     delta,
		})

	case "tool_execution_end":
		s.handlePiToolExecutionEnd(raw, nativeID, turnID)

	case "agent_end":
		s.handlePiAgentEnd(raw, turnID, aborted)

	case "agent_settled":
		s.handlePiAgentSettled(raw, aborted)
	}
}

func (s *Session) handlePiToolExecutionStart(raw json.RawMessage, nativeID, turnID string) {
	var ev struct {
		ToolCallID string          `json:"toolCallId"`
		ToolName   string          `json:"toolName"`
		Args       json.RawMessage `json:"args"`
	}
	if json.Unmarshal(raw, &ev) != nil || strings.TrimSpace(ev.ToolCallID) == "" {
		return
	}
	// Flush any open thought/assistant block before starting the tool card to preserve chronological order.
	s.flushOpenStreamItem(nativeID, turnID)

	callID := strings.TrimSpace(ev.ToolCallID)
	toolName := strings.TrimSpace(ev.ToolName)
	itemKind, stepKind := piToolClassification(toolName)
	cmd := extractPiToolCommand(ev.Args)
	if stepKind == agentsvc.StepKindCommand && cmd == "" {
		cmd = toolName
	}
	nowMs := time.Now().UnixMilli()
	meta := inFlightPiTool{
		TurnID:      turnID,
		ItemKind:    itemKind,
		StepKind:    stepKind,
		ToolName:    toolName,
		Command:     cmd,
		Cwd:         s.cwd,
		StartedAtMs: nowMs,
	}
	s.mu.Lock()
	if s.inFlightTools == nil {
		s.inFlightTools = make(map[string]inFlightPiTool)
	}
	delete(s.outlivingTools, callID)
	s.inFlightTools[callID] = meta
	s.mu.Unlock()

	s.emitEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    callID,
		Item: &agentproto.TurnItem{
			ID:          callID,
			Kind:        meta.ItemKind,
			ToolName:    meta.ToolName,
			Command:     meta.Command,
			Cwd:         meta.Cwd,
			Status:      "running",
			StartedAtMs: nowMs,
		},
	})
}

func (s *Session) handlePiToolExecutionEnd(raw json.RawMessage, nativeID, turnID string) {
	var ev struct {
		ToolCallID string          `json:"toolCallId"`
		ToolName   string          `json:"toolName"`
		Result     json.RawMessage `json:"result"`
		IsError    bool            `json:"isError"`
	}
	if json.Unmarshal(raw, &ev) != nil || strings.TrimSpace(ev.ToolCallID) == "" {
		return
	}
	callID := strings.TrimSpace(ev.ToolCallID)
	s.mu.Lock()
	meta, hasMeta := s.inFlightTools[callID]
	delete(s.inFlightTools, callID)
	if !hasMeta {
		meta, hasMeta = s.outlivingTools[callID]
	}
	delete(s.outlivingTools, callID)
	s.mu.Unlock()
	if !hasMeta {
		ik, sk := piToolClassification(ev.ToolName)
		meta = inFlightPiTool{
			ItemKind:    ik,
			StepKind:    sk,
			ToolName:    strings.TrimSpace(ev.ToolName),
			Cwd:         s.cwd,
			StartedAtMs: time.Now().UnixMilli(),
		}
	}
	if strings.TrimSpace(meta.TurnID) != "" {
		turnID = meta.TurnID
	}

	nowMs := time.Now().UnixMilli()
	durMs := max(int64(0), nowMs-meta.StartedAtMs)
	output := extractPiToolOutput(ev.Result)
	status := "completed"
	var exitCode *int32
	var stderrTail string
	if meta.StepKind == agentsvc.StepKindCommand {
		code := int32(0)
		if ev.IsError {
			code = 1
		}
		exitCode = &code
	}
	if ev.IsError {
		status = "failed"
		stderrTail = agentsvc.CapUTF8BytesTail(output, agentsvc.MaxHandoffCommandTailBytes)
	}

	s.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    callID,
		Item: &agentproto.TurnItem{
			ID:            callID,
			Kind:          meta.ItemKind,
			ToolName:      meta.ToolName,
			Command:       meta.Command,
			Cwd:           meta.Cwd,
			Output:        output,
			ExitCode:      exitCode,
			Status:        status,
			StartedAtMs:   meta.StartedAtMs,
			CompletedAtMs: nowMs,
			DurationMs:    durMs,
		},
	})
	s.emitStep(agentsvc.StepEvent{
		TurnID:      turnID,
		ItemID:      callID,
		Kind:        meta.StepKind,
		ToolName:    meta.ToolName,
		Command:     meta.Command,
		Cwd:         meta.Cwd,
		ExitCode:    exitCode,
		StderrTail:  stderrTail,
		Output:      output,
		StartedAtMs: meta.StartedAtMs,
		DurationMs:  durMs,
	})
}

func (s *Session) handleExtensionUIRequest(raw json.RawMessage, turnID string) {
	var req struct {
		ID          string   `json:"id"`
		Method      string   `json:"method"`
		Title       string   `json:"title"`
		Message     string   `json:"message"`
		Placeholder string   `json:"placeholder"`
		Prefill     string   `json:"prefill"`
		Options     []string `json:"options"`
	}
	if json.Unmarshal(raw, &req) != nil || strings.TrimSpace(req.ID) == "" {
		return
	}
	method := strings.ToLower(strings.TrimSpace(req.Method))
	// Fire-and-forget UI notifications do not expect an extension_ui_response.
	switch method {
	case "notify", "setstatus", "set_status", "setwidget", "set_widget", "settitle", "set_title", "set_editor_text", "seteditortext":
		return
	}

	s.mu.Lock()
	client := s.client
	alive := s.alive
	s.mu.Unlock()
	if !alive || client == nil {
		return
	}

	sendResp := func(fields map[string]any) {
		payload := map[string]any{
			"type": "extension_ui_response",
			"id":   req.ID,
		}
		for k, v := range fields {
			payload[k] = v
		}
		_ = client.SendRaw(payload)
	}

	if s.onApproval == nil {
		if method == "confirm" && s.runtimeMode == agentproto.RuntimeModeFullAccess {
			sendResp(map[string]any{"confirmed": true})
			return
		}
		sendResp(map[string]any{"cancelled": true})
		return
	}

	// Ensure non-empty header/question so Kong's interactive card never rejects blank titles (matching T3 Code Pi fix).
	header := strings.TrimSpace(req.Title)
	if header == "" {
		header = "Pi"
	}
	question := strings.TrimSpace(req.Message)
	if question == "" {
		question = strings.TrimSpace(req.Title)
	}
	if question == "" {
		question = strings.TrimSpace(req.Placeholder)
	}
	if question == "" {
		question = "Input requested by Pi extension"
	}

	opts := make([]map[string]string, 0, len(req.Options))
	if method == "confirm" && len(req.Options) == 0 {
		opts = append(opts, map[string]string{"label": "Confirm"}, map[string]string{"label": "Cancel"})
	} else {
		for _, o := range req.Options {
			if t := strings.TrimSpace(o); t != "" {
				opts = append(opts, map[string]string{"label": t})
			}
		}
	}

	argsRaw, _ := json.Marshal(map[string]any{
		"questions": []map[string]any{{
			"id":       req.ID,
			"header":   header,
			"question": question,
			"options":  opts,
			// Pi confirm dialogs only map to a boolean (`confirmed`); select dialogs accept arbitrary `value` strings.
			"choicesOnly": method == "confirm",
		}},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
		RequestID:   req.ID,
		TurnID:      turnID,
		ItemID:      req.ID,
		Kind:        agentproto.PendingRequestUserInput,
		ToolName:    "PiExtensionUI",
		Cwd:         s.cwd,
		Arguments:   argsRaw,
		IsUserInput: true,
	})
	if err != nil {
		sendResp(map[string]any{"cancelled": true})
		return
	}

	action := strings.ToLower(strings.TrimSpace(dec.Action))
	if action == "cancel" {
		sendResp(map[string]any{"cancelled": true})
		return
	}
	if method == "confirm" {
		if action == "deny" || action == "decline" || action == "reject" {
			sendResp(map[string]any{"confirmed": false})
			return
		}
		if ans := firstAnswerValue(dec.Answers, req.ID); strings.EqualFold(ans, "cancel") || strings.EqualFold(ans, "no") || strings.EqualFold(ans, "false") {
			sendResp(map[string]any{"confirmed": false})
			return
		}
		sendResp(map[string]any{"confirmed": true})
		return
	}

	if action == "deny" || action == "decline" || action == "reject" {
		sendResp(map[string]any{"cancelled": true})
		return
	}
	val := firstAnswerValue(dec.Answers, req.ID)
	if val == "" && method == "editor" {
		val = req.Prefill
	}
	sendResp(map[string]any{"value": val})
}

func firstAnswerValue(answers map[string][]string, preferredKey string) string {
	if len(answers) == 0 {
		return ""
	}
	if vals := answers[preferredKey]; len(vals) > 0 {
		return strings.TrimSpace(vals[0])
	}
	for _, vals := range answers {
		if len(vals) > 0 && strings.TrimSpace(vals[0]) != "" {
			return strings.TrimSpace(vals[0])
		}
	}
	return ""
}

func (s *Session) recordPiMessageUsage(raw json.RawMessage, nativeID, turnID string) {
	var ev struct {
		Message *struct {
			Role  string `json:"role"`
			Usage *struct {
				Input       int64 `json:"input"`
				Output      int64 `json:"output"`
				CacheRead   int64 `json:"cacheRead"`
				CacheWrite  int64 `json:"cacheWrite"`
				Reasoning   int64 `json:"reasoning"`
				TotalTokens int64 `json:"totalTokens"`
			} `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.Message == nil || ev.Message.Usage == nil {
		return
	}
	role := strings.ToLower(strings.TrimSpace(ev.Message.Role))
	if role != "" && role != "assistant" {
		return
	}
	u := ev.Message.Usage
	inTok, cachedTok, outTok, reasonTok, total := agentsvc.NormalizePromptUsage(agentsvc.RawPromptUsage{
		InputTokens:       u.Input,
		OutputTokens:      u.Output,
		CachedReadTokens:  u.CacheRead,
		CachedWriteTokens: u.CacheWrite,
		ThoughtTokens:     u.Reasoning,
		TotalTokens:       u.TotalTokens,
	})
	if total <= 0 {
		return
	}

	s.mu.Lock()
	s.turnStepUsageRecorded = true
	s.cumUsage.InputTokens += inTok
	s.cumUsage.CachedInputTokens += cachedTok
	s.cumUsage.OutputTokens += outTok
	s.cumUsage.ReasoningOutputTokens += reasonTok
	s.cumUsage.TotalTokens += total
	cum := s.cumUsage
	curModel := s.model
	s.mu.Unlock()

	var rawCtxWin int64
	if s.driver != nil {
		rawCtxWin = s.driver.lookupContextWindow(curModel)
	}
	snap := &agentproto.TokenUsageSnapshot{
		TotalTokens:               cum.TotalTokens,
		InputTokens:               cum.InputTokens,
		CachedInputTokens:         cum.CachedInputTokens,
		OutputTokens:              cum.OutputTokens,
		ReasoningOutputTokens:     cum.ReasoningOutputTokens,
		LastTurnTotalTokens:       total,
		LastInputTokens:           inTok,
		LastCachedInputTokens:     cachedTok,
		LastOutputTokens:          outTok,
		LastReasoningOutputTokens: reasonTok,
		ModelContextWindow:        agentsvc.ResolveContextWindowPtr(rawCtxWin),
	}
	agentsvc.EmitTokenUsage(s.emitEvent, s.emitStep, agentsvc.TokenUsageEmitInput{
		SessionID:   s.sessionID,
		NativeID:    nativeID,
		TurnID:      turnID,
		Usage:       snap,
		TokensDelta: total,
	})
}
