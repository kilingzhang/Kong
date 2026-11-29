//go:build !ios && !android

package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"time"
)

// InterruptTurn sends Pi's `abort` RPC command to stop the active generation/tool execution.
func (s *Session) InterruptTurn(ctx context.Context, _ string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	client := s.client
	alive := s.alive
	s.activeAborted = true
	s.mu.Unlock()

	if !alive || client == nil {
		return nil
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := client.Call(rpcCtx, "abort", nil)
	return err
}

// Compact triggers native Pi RPC context compaction (`{"type":"compact"}`)
// and refreshes bare context occupancy from `get_session_stats` when available.
func (s *Session) Compact(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	alive := s.alive
	client := s.client
	s.mu.Unlock()
	if !alive || client == nil {
		return errors.New("pi session is not alive")
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if _, err := client.Call(rpcCtx, "compact", nil); err != nil {
		return err
	}

	statsCtx, statsCancel := context.WithTimeout(ctx, 2*time.Second)
	defer statsCancel()
	resp, statsErr := client.Call(statsCtx, "get_session_stats", nil)
	if statsErr == nil && resp.Success && len(resp.Data) > 0 {
		var stats struct {
			ContextUsage *struct {
				Tokens        *int64 `json:"tokens"`
				ContextWindow int64  `json:"contextWindow"`
			} `json:"contextUsage"`
		}
		if json.Unmarshal(resp.Data, &stats) == nil && stats.ContextUsage != nil && stats.ContextUsage.Tokens != nil && *stats.ContextUsage.Tokens >= 0 {
			s.mu.Lock()
			cum := s.cumUsage
			curModel := s.model
			nativeID := s.nativeThreadID
			turnID := s.activeTurnID
			s.mu.Unlock()
			var ctxWin *int64
			if stats.ContextUsage.ContextWindow > 0 {
				w := stats.ContextUsage.ContextWindow
				ctxWin = &w
			} else if s.driver != nil {
				if w := s.driver.lookupContextWindow(curModel); w > 0 {
					w2 := w
					ctxWin = &w2
				}
			}
			s.emitEvent(agentproto.SessionEvent{
				Type:      "token_usage_updated",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				Status:    agentsvc.TokenUsageStatusStepSync,
				TokenUsage: &agentproto.TokenUsageSnapshot{
					TotalTokens:           cum.TotalTokens,
					InputTokens:           cum.InputTokens,
					CachedInputTokens:     cum.CachedInputTokens,
					OutputTokens:          cum.OutputTokens,
					ReasoningOutputTokens: cum.ReasoningOutputTokens,
					LastTurnTotalTokens:   *stats.ContextUsage.Tokens,
					ModelContextWindow:    ctxWin,
				},
			})
		}
	}
	return nil
}

func (s *Session) stopIdleTimerLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
}

func (s *Session) armIdleTimer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopIdleTimerLocked()
	if !s.alive || s.activeTurnID != "" || s.client == nil || s.driver == nil || s.driver.idleTimeout <= 0 {
		return
	}
	s.idleTimer = time.AfterFunc(s.driver.idleTimeout, s.onIdleTimeout)
}

func (s *Session) onIdleTimeout() {
	s.mu.Lock()
	if !s.alive || s.activeTurnID != "" || s.client == nil {
		s.idleTimer = nil
		s.mu.Unlock()
		return
	}
	guard := s.delegatedTaskWillWake
	s.mu.Unlock()

	// Match T3 Code ProviderSessionManager's delegatedTaskWillWake guard.
	if guard != nil && guard() {
		s.armIdleTimer()
		return
	}
	_ = s.Close()
}

// ForkSession returns ErrUnsupportedCapability so Kong falls back to portable history handoff.
func (s *Session) ForkSession(_ context.Context, _ agentsvc.ProviderForkOptions) (string, error) {
	return "", agentsvc.ErrUnsupportedCapability
}

// Close terminates the underlying `pi --mode rpc` subprocess.
func (s *Session) Close() error {
	s.mu.Lock()
	wasAlive := s.alive
	s.alive = false
	s.stopIdleTimerLocked()
	client := s.client
	s.mu.Unlock()

	if s.driver != nil {
		s.driver.mu.Lock()
		delete(s.driver.sessions, s)
		s.driver.mu.Unlock()
	}
	if !wasAlive || client == nil {
		return nil
	}
	return client.Close()
}

func (s *Session) handleDisconnected(err error) {
	s.mu.Lock()
	s.alive = false
	s.stopIdleTimerLocked()
	activeID := s.activeTurnID
	aborted := s.activeAborted
	s.mu.Unlock()
	if activeID != "" {
		status := "failed"
		errText := "pi process exited unexpectedly"
		if aborted {
			status = "interrupted"
			errText = ""
		} else if err != nil {
			errText = err.Error()
		}
		s.finishActiveTurn(status, errText)
	}
}

func (s *Session) finishActiveTurn(status, errText string) {
	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	doneCh := s.activeTurnDone
	if turnID == "" {
		s.mu.Unlock()
		return
	}
	s.activeTurnID = ""
	s.activeTurnDone = nil
	s.activeAborted = false
	s.activeTurnErr = ""
	s.inFlightTools = nil
	s.mu.Unlock()

	s.flushOpenStreamItem(nativeID, turnID)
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

func (s *Session) streamTextChunk(nativeID, turnID, itemKind, deltaType, text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	if s.openStreamKind != "" && s.openStreamKind != itemKind {
		prevKind := s.openStreamKind
		prevID := s.openStreamID
		prevText := s.openStreamText.String()
		prevStart := s.openStreamStart
		s.openStreamKind = ""
		s.openStreamID = ""
		s.openStreamText.Reset()
		s.openStreamStart = 0
		s.mu.Unlock()

		nowMs := time.Now().UnixMilli()
		s.emitEvent(agentproto.SessionEvent{
			Type:      "item_completed",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    prevID,
			Item: &agentproto.TurnItem{
				ID:            prevID,
				Kind:          prevKind,
				Text:          prevText,
				Status:        "completed",
				StartedAtMs:   prevStart,
				CompletedAtMs: nowMs,
				DurationMs:    max(int64(0), nowMs-prevStart),
			},
		})
		s.mu.Lock()
	}
	startedNew := false
	if s.openStreamKind == "" {
		s.openStreamKind = itemKind
		s.openStreamID = fmt.Sprintf("pi-%s-%d", itemKind, s.itemSeq.Add(1))
		s.openStreamStart = time.Now().UnixMilli()
		s.openStreamText.Reset()
		startedNew = true
	}
	itemID := s.openStreamID
	startMs := s.openStreamStart
	s.openStreamText.WriteString(text)
	s.mu.Unlock()

	if startedNew {
		s.emitEvent(agentproto.SessionEvent{
			Type:      "item_started",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    itemID,
			Item: &agentproto.TurnItem{
				ID:          itemID,
				Kind:        itemKind,
				Status:      "inProgress",
				StartedAtMs: startMs,
			},
		})
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      deltaType,
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    itemID,
		Delta:     text,
	})
}

func (s *Session) flushOpenStreamItem(nativeID, turnID string) {
	s.mu.Lock()
	if s.openStreamKind == "" {
		s.mu.Unlock()
		return
	}
	kind := s.openStreamKind
	itemID := s.openStreamID
	text := s.openStreamText.String()
	startMs := s.openStreamStart
	s.openStreamKind = ""
	s.openStreamID = ""
	s.openStreamText.Reset()
	s.openStreamStart = 0
	s.mu.Unlock()

	nowMs := time.Now().UnixMilli()
	s.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    itemID,
		Item: &agentproto.TurnItem{
			ID:            itemID,
			Kind:          kind,
			Text:          text,
			Status:        "completed",
			StartedAtMs:   startMs,
			CompletedAtMs: nowMs,
			DurationMs:    max(int64(0), nowMs-startMs),
		},
	})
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
	if turnID == "" && head.Type != "agent_start" {
		return
	}

	switch head.Type {
	case "turn_start":
		s.mu.Lock()
		s.turnStepUsageRecorded = false
		s.mu.Unlock()

	case "message_end":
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
				Type  string `json:"type"`
				Delta string `json:"delta"`
				Error string `json:"error"`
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
			if msg := strings.TrimSpace(ev.AssistantMessageEvent.Error); msg != "" {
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
			Type:      "command_delta",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    strings.TrimSpace(ev.ToolCallID),
			Delta:     delta,
		})

	case "tool_execution_end":
		s.handlePiToolExecutionEnd(raw, nativeID, turnID)

	case "agent_end":
		var ev struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &ev)
		s.mu.Lock()
		turnErr := strings.TrimSpace(s.activeTurnErr)
		s.mu.Unlock()
		if turnErr == "" {
			turnErr = strings.TrimSpace(ev.Error)
		}
		status := "completed"
		if aborted {
			status = "interrupted"
			turnErr = ""
		} else if turnErr != "" {
			status = "failed"
		}
		s.finishActiveTurn(status, turnErr)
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
	inTok := max(u.Input, 0) + max(u.CacheRead, 0) + max(u.CacheWrite, 0)
	cachedTok := max(u.CacheRead, 0)
	outTok := max(u.Output, 0)
	reasonTok := min(max(u.Reasoning, 0), outTok)
	total := u.TotalTokens
	if total <= 0 {
		total = inTok + outTok
	}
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

	var ctxWin *int64
	if s.driver != nil {
		if w := s.driver.lookupContextWindow(curModel); w > 0 {
			cw := w
			ctxWin = &cw
		}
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
		ModelContextWindow:        ctxWin,
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  s.sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		TokenUsage: snap,
	})
	s.emitStep(agentsvc.StepEvent{
		TurnID:      turnID,
		Kind:        agentsvc.StepKindTokenUsage,
		TokensDelta: total,
		TotalTokens: cum.TotalTokens,
	})
}
