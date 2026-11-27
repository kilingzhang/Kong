//go:build !ios && !android

package acp

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentsvc"
	"slices"
	"strings"
	"time"
)

// StartTurn sends an ACP `session/prompt` request and streams updates via OnEvent/OnStep.
func (s *Session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if !s.alive || s.client == nil {
		s.mu.Unlock()
		return "", errors.New("acp session closed")
	}
	if s.activeTurnID != "" {
		s.mu.Unlock()
		return "", errors.New("acp session already has an active turn")
	}
	curModel := s.model
	curEffort := s.effort
	curTier := s.serviceTier
	s.mu.Unlock()

	wantModel := strings.TrimSpace(req.Model)
	wantEffort := strings.TrimSpace(req.Effort)
	wantTier := strings.TrimSpace(req.ServiceTier)
	needModel := wantModel != "" && wantModel != curModel
	needEffort := wantEffort != "" && wantEffort != curEffort
	needTier := wantTier != "" && wantTier != curTier
	if needModel || needEffort || needTier {
		applyModel, applyEffort, applyTier := "", "", ""
		if needModel {
			applyModel = wantModel
		}
		if needEffort {
			applyEffort = wantEffort
		}
		if needTier {
			applyTier = wantTier
		}
		if err := s.SwitchModelInSession(ctx, applyModel, applyEffort, applyTier); err != nil {
			return "", err
		}
	}

	s.mu.Lock()
	if !s.alive || s.client == nil {
		s.mu.Unlock()
		return "", errors.New("acp session closed")
	}
	if s.activeTurnID != "" {
		s.mu.Unlock()
		return "", errors.New("acp session already has an active turn")
	}
	turnID := strings.TrimSpace(req.TurnIDHint)
	if turnID == "" {
		turnID = agentsvc.NewProviderTurnID("acp-turn")
	}
	nativeID := s.nativeThreadID
	client := s.client
	turnCtx, turnCancel := context.WithCancel(context.Background())
	turnDone := make(chan struct{})
	s.stopIdleTimerLocked()
	s.activeTurnID = turnID
	s.activeTurnCancel = turnCancel
	s.activeTurnDone = turnDone
	s.stream.Reset()
	s.inFlightTools = make(map[string]inFlightACPTool)
	s.turnHasUsageUpdate = false
	s.turnUsageUpdateSnap = agentsvc.TokenUsageSnapshot{}
	promptTrim := strings.ToLower(strings.TrimSpace(req.Prompt))
	s.turnSawCompaction = promptTrim == "/compact" || strings.HasPrefix(promptTrim, "/compact ")
	devInstr := strings.TrimSpace(req.DeveloperInstr)
	if devInstr == "" {
		devInstr = s.defaultDeveloperInstr
	}
	includeDevInstr := ""
	if devInstr != "" && !strings.HasPrefix(strings.TrimLeft(req.Prompt, " \t\r\n"), "/") && devInstr != s.deliveredDeveloperInstr {
		includeDevInstr = devInstr
		s.deliveredDeveloperInstr = devInstr
	}
	s.mu.Unlock()

	s.emitEvent(agentsvc.SessionEvent{
		Type:      "turn_started",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    "running",
	})

	caps := acpPromptCaps{
		Image:           client.initRes.AgentCapabilities.PromptCapabilities.Image,
		Audio:           client.initRes.AgentCapabilities.PromptCapabilities.Audio,
		EmbeddedContext: client.initRes.AgentCapabilities.PromptCapabilities.EmbeddedContext,
	}
	blocks := buildACPPromptBlocks(req, includeDevInstr, caps)
	sentCh := make(chan error, 1)

	go func() {
		defer func() {
			turnCancel()
			s.mu.Lock()
			if s.activeTurnID == turnID {
				s.activeTurnID = ""
				s.activeTurnCancel = nil
				s.activeTurnDone = nil
				s.inFlightTools = nil
			}
			s.mu.Unlock()
			close(turnDone)
			s.armIdleTimer()
		}()

		var res promptResult
		sent := false
		err := client.callWithSentHook(turnCtx, "session/prompt", map[string]any{
			"sessionId": nativeID,
			"prompt":    blocks,
		}, &res, func() {
			sent = true
			sentCh <- nil
		})
		if !sent {
			sentCh <- err
		}

		// Ensure all session/update notifications queued before session/prompt returned
		// have been delivered to OnEvent before closing the open item and completing the turn.
		client.DrainNotifications()

		// Close any open streaming thought/assistant item before emitting turn_completed.
		s.flushOpenStreamItem(nativeID, turnID)

		s.finalizeTurnResult(nativeID, turnID, res, err)
	}()

	select {
	case sendErr := <-sentCh:
		if sendErr != nil {
			return "", sendErr
		}
		return turnID, nil
	case <-ctx.Done():
		_ = s.InterruptTurn(context.Background(), turnID)
		return "", ctx.Err()
	}
}

func (s *Session) finalizeTurnResult(nativeID, turnID string, res promptResult, err error) {
	if res.Usage != nil && (res.Usage.InputTokens > 0 || res.Usage.OutputTokens > 0 || res.Usage.CachedReadTokens > 0 || res.Usage.TotalTokens > 0) {
		s.recordPromptUsage(nativeID, turnID, res.Usage)
		s.mu.Lock()
		s.turnHasUsageUpdate = false
		s.turnUsageUpdateSnap = agentsvc.TokenUsageSnapshot{}
		s.mu.Unlock()
	} else {
		s.mu.Lock()
		if s.turnHasUsageUpdate {
			s.cumUsage.TotalTokens += s.turnUsageUpdateSnap.TotalTokens
			s.cumUsage.InputTokens += s.turnUsageUpdateSnap.InputTokens
			s.cumUsage.CachedInputTokens += s.turnUsageUpdateSnap.CachedInputTokens
			s.cumUsage.OutputTokens += s.turnUsageUpdateSnap.OutputTokens
			s.cumUsage.ReasoningOutputTokens += s.turnUsageUpdateSnap.ReasoningOutputTokens
			s.turnHasUsageUpdate = false
			s.turnUsageUpdateSnap = agentsvc.TokenUsageSnapshot{}
		}
		if s.turnSawCompaction {
			s.lastUsedTokens = 0
			s.turnSawCompaction = false
		}
		s.mu.Unlock()
	}

	status := "completed"
	errText := ""
	if err != nil {
		if errors.Is(err, context.Canceled) {
			status = "interrupted"
		} else {
			status = "failed"
			errText = err.Error()
		}
	} else if strings.EqualFold(strings.TrimSpace(res.StopReason), "cancelled") {
		status = "interrupted"
	}
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "turn_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    status,
		Error:     errText,
	})
}

// SteerTurn interrupts an in-flight turn (if any) via `session/cancel` and starts the steered prompt.
func (s *Session) SteerTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	s.mu.Lock()
	hasActive := s.activeTurnID != ""
	activeID := s.activeTurnID
	doneCh := s.activeTurnDone
	s.mu.Unlock()

	if !hasActive {
		turnID, err := s.StartTurn(ctx, req)
		return turnID, false, err
	}
	_ = s.InterruptTurn(ctx, activeID)
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-ctx.Done():
			return "", false, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	turnID, err := s.StartTurn(ctx, req)
	return turnID, err == nil, err
}

// InterruptTurn sends an ACP `session/cancel` notification and cancels the active turn context.
func (s *Session) InterruptTurn(_ context.Context, _ string) error {
	s.mu.Lock()
	client := s.client
	nativeID := s.nativeThreadID
	cancel := s.activeTurnCancel
	s.mu.Unlock()

	var notifyErr error
	if client != nil && nativeID != "" {
		notifyErr = client.Notify("session/cancel", map[string]any{"sessionId": nativeID})
	}
	if cancel != nil {
		cancel()
	}
	return notifyErr
}

// ForkSession invokes ACP `session/fork`, returning agentsvc.ErrUnsupportedCapability if unsupported
// or when the backend did not negotiate sessionCapabilities.fork.
func (s *Session) ForkSession(ctx context.Context, opts agentsvc.ProviderForkOptions) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if !s.alive || s.client == nil {
		s.mu.Unlock()
		return "", errors.New("acp session closed")
	}
	client := s.client
	if !client.SupportsFork() {
		s.mu.Unlock()
		return "", agentsvc.ErrUnsupportedCapability
	}
	// Match T3 Code AcpAdapterV2.forkThread: standard ACP session/fork only forks the current session head.
	if strings.TrimSpace(opts.LastTurnID) != "" {
		s.mu.Unlock()
		return "", agentsvc.ErrUnsupportedCapability
	}
	srcID := strings.TrimSpace(opts.SourceNativeThreadID)
	if srcID == "" {
		srcID = s.nativeThreadID
	}
	cwd := strings.TrimSpace(opts.Cwd)
	if cwd == "" {
		cwd = s.cwd
	}
	servers := s.currentMCPServersLocked()
	s.mu.Unlock()

	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	var res sessionResult
	err := client.Call(rpcCtx, "session/fork", map[string]any{
		"sessionId":  srcID,
		"cwd":        cwd,
		"mcpServers": servers,
	}, &res)
	if err != nil {
		if isMethodNotFound(err) {
			return "", agentsvc.ErrUnsupportedCapability
		}
		return "", err
	}
	return strings.TrimSpace(res.SessionID), nil
}

// Close closes the ACP session and terminates its subprocess group cleanly.
func (s *Session) Close() error {
	s.mu.Lock()
	if !s.alive {
		s.mu.Unlock()
		return nil
	}
	s.alive = false
	s.stopIdleTimerLocked()
	client := s.client
	nativeID := s.nativeThreadID
	cancel := s.activeTurnCancel
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if client != nil && nativeID != "" && client.Alive() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = client.Call(closeCtx, "session/close", map[string]any{"sessionId": nativeID}, nil)
		closeCancel()
	}

	s.driver.mu.Lock()
	delete(s.driver.sessions, s)
	s.driver.mu.Unlock()

	if client != nil {
		return client.Close()
	}
	return nil
}

func (s *Session) handleDisconnected(_ error) {
	s.mu.Lock()
	s.alive = false
	s.stopIdleTimerLocked()
	cancel := s.activeTurnCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Session) handleElicitationRequest(ctx context.Context, req elicitationRequest) (any, error) {
	if s.onApproval == nil {
		return map[string]any{"action": "decline"}, nil
	}
	s.mu.Lock()
	turnID := s.activeTurnID
	s.mu.Unlock()

	qID := strings.TrimSpace(req.ElicitationID)
	if qID == "" {
		qID = "elicitation-1"
	}
	promptMsg := strings.TrimSpace(req.Message)
	if u := strings.TrimSpace(req.URL); u != "" {
		if promptMsg != "" {
			promptMsg = promptMsg + "\n" + u
		} else {
			promptMsg = u
		}
	}
	if promptMsg == "" {
		promptMsg = "Additional input requested"
	}

	questions := buildElicitationQuestions(qID, promptMsg, req.RequestedSchema)
	argsRaw, _ := json.Marshal(map[string]any{"questions": questions})

	dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
		RequestID:   qID,
		TurnID:      turnID,
		ItemID:      qID,
		Kind:        agentsvc.PendingRequestUserInput,
		ToolName:    "Elicitation",
		Cwd:         s.cwd,
		Arguments:   argsRaw,
		IsUserInput: true,
	})
	if err != nil {
		return map[string]any{"action": "cancel"}, nil
	}
	action := strings.ToLower(strings.TrimSpace(dec.Action))
	switch action {
	case "decline", "deny", "reject":
		return map[string]any{"action": "decline"}, nil
	case "cancel":
		return map[string]any{"action": "cancel"}, nil
	}
	content := make(map[string]any, len(dec.Answers))
	for k, vals := range dec.Answers {
		if len(vals) == 1 {
			content[k] = vals[0]
		} else if len(vals) > 1 {
			content[k] = vals
		}
	}
	return map[string]any{
		"action":  "accept",
		"content": content,
	}, nil
}

func buildElicitationQuestions(defaultID, message string, schemaRaw json.RawMessage) []map[string]any {
	var schema struct {
		Properties map[string]struct {
			Title       string   `json:"title"`
			Description string   `json:"description"`
			Enum        []string `json:"enum"`
		} `json:"properties"`
	}
	if len(schemaRaw) > 0 && json.Unmarshal(schemaRaw, &schema) == nil && len(schema.Properties) > 0 {
		keys := make([]string, 0, len(schema.Properties))
		for k := range schema.Properties {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		out := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			prop := schema.Properties[k]
			header := strings.TrimSpace(prop.Title)
			if header == "" {
				header = k
			}
			qText := strings.TrimSpace(prop.Description)
			if qText == "" {
				qText = message
			}
			opts := make([]map[string]string, 0, len(prop.Enum))
			for _, v := range prop.Enum {
				opts = append(opts, map[string]string{"label": v})
			}
			out = append(out, map[string]any{
				"id":       k,
				"header":   header,
				"question": qText,
				"options":  opts,
			})
		}
		return out
	}
	return []map[string]any{{
		"id":       defaultID,
		"header":   "Input",
		"question": message,
		"options":  []map[string]string{},
	}}
}

func (s *Session) handlePermissionRequest(ctx context.Context, req permissionRequest) (any, error) {
	toolName := strings.TrimSpace(req.ToolCall.Title)
	if toolName == "" {
		toolName = strings.TrimSpace(req.ToolCall.Kind)
	}
	isUserInput := strings.EqualFold(toolName, "AskUserQuestion") || strings.EqualFold(req.ToolCall.Kind, "user_input")

	kind := agentsvc.PendingRequestCommandExecution
	switch strings.ToLower(strings.TrimSpace(req.ToolCall.Kind)) {
	case "edit", "write", "file_change":
		kind = agentsvc.PendingRequestFileChange
	case "user_input":
		kind = agentsvc.PendingRequestUserInput
	}
	if isUserInput {
		kind = agentsvc.PendingRequestUserInput
	}

	if s.onApproval != nil {
		s.mu.Lock()
		turnID := s.activeTurnID
		s.mu.Unlock()

		dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
			RequestID:   req.ToolCall.ToolCallID,
			TurnID:      turnID,
			ItemID:      req.ToolCall.ToolCallID,
			Kind:        kind,
			ToolName:    toolName,
			Cwd:         s.cwd,
			Arguments:   req.ToolCall.RawInput,
			IsUserInput: isUserInput,
		})
		if err != nil {
			return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
		}
		return mapDecisionToACPPermission(dec, req.Options), nil
	}

	if s.runtimeMode == agentsvc.RuntimeModeFullAccess && !isUserInput {
		if optID := pickACPOptionByKind(req.Options, "allow_always", "allow_once"); optID != "" {
			return map[string]any{
				"outcome": map[string]any{
					"outcome":  "selected",
					"optionId": optID,
				},
			}, nil
		}
	}
	return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
}

func mapDecisionToACPPermission(dec agentsvc.RequestDecision, options []permissionOption) map[string]any {
	action := strings.ToLower(strings.TrimSpace(dec.Action))
	wrap := func(outcome map[string]any) map[string]any {
		res := map[string]any{"outcome": outcome}
		if len(dec.Answers) > 0 {
			res["_meta"] = map[string]any{"answers": dec.Answers}
		}
		return res
	}
	switch action {
	case "allow", "accept", "approve", "allow_once", "answered":
		if optID := pickACPOptionByKind(options, "allow_once", "allow_always"); optID != "" {
			return wrap(map[string]any{"outcome": "selected", "optionId": optID})
		}
		if len(dec.Answers) > 0 && len(options) > 0 && strings.TrimSpace(options[0].OptionID) != "" {
			return wrap(map[string]any{"outcome": "selected", "optionId": strings.TrimSpace(options[0].OptionID)})
		}
	case "allow_session", "accept_session", "allow_always":
		if optID := pickACPOptionByKind(options, "allow_always", "allow_once"); optID != "" {
			return wrap(map[string]any{"outcome": "selected", "optionId": optID})
		}
	case "deny", "decline", "reject":
		if optID := pickACPOptionByKind(options, "reject_once", "reject_always"); optID != "" {
			return wrap(map[string]any{"outcome": "selected", "optionId": optID})
		}
	}
	return wrap(map[string]any{"outcome": "cancelled"})
}

func pickACPOptionByKind(options []permissionOption, kinds ...string) string {
	for _, want := range kinds {
		for _, opt := range options {
			if strings.EqualFold(strings.TrimSpace(opt.Kind), want) && strings.TrimSpace(opt.OptionID) != "" {
				return opt.OptionID
			}
		}
	}
	return ""
}

func (s *Session) handleSessionUpdate(notif sessionNotification) {
	var head struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if json.Unmarshal(notif.Update, &head) != nil {
		return
	}

	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	s.mu.Unlock()

	switch head.SessionUpdate {
	case "agent_thought_chunk":
		var chunk struct {
			Content struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(notif.Update, &chunk) != nil || chunk.Content.Text == "" {
			return
		}
		s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", chunk.Content.Text)

	case "agent_message_chunk":
		var chunk struct {
			Content struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(notif.Update, &chunk) != nil || chunk.Content.Text == "" {
			return
		}
		s.streamTextChunk(nativeID, turnID, "assistant", "agent_delta", chunk.Content.Text)

	case "tool_call", "tool_call_update":
		s.handleSessionToolCallUpdate(notif, turnID, nativeID)

	case "usage_update":
		s.handleSessionUsageUpdate(notif, turnID, nativeID)

	case "config_option_update":
		var upd struct {
			ConfigOptions []configOption `json:"configOptions"`
		}
		if json.Unmarshal(notif.Update, &upd) == nil && len(upd.ConfigOptions) > 0 {
			s.mu.Lock()
			s.applyConfigOptionsLocked(upd.ConfigOptions)
			s.mu.Unlock()
		}

	case "current_mode_update":
		var upd struct {
			CurrentModeID string `json:"currentModeId"`
			ModeID        string `json:"modeId"`
		}
		if json.Unmarshal(notif.Update, &upd) == nil {
			mode := strings.TrimSpace(upd.CurrentModeID)
			if mode == "" {
				mode = strings.TrimSpace(upd.ModeID)
			}
			if mode != "" {
				s.mu.Lock()
				s.currentMode = mode
				s.mu.Unlock()
			}
		}

	case "available_commands_update":
		var upd struct {
			AvailableCommands []struct {
				Name string `json:"name"`
			} `json:"availableCommands"`
		}
		if json.Unmarshal(notif.Update, &upd) == nil {
			cmds := make([]string, 0, len(upd.AvailableCommands))
			seen := make(map[string]bool, len(upd.AvailableCommands))
			for _, cmd := range upd.AvailableCommands {
				name := strings.TrimPrefix(strings.TrimSpace(cmd.Name), "/")
				if name == "" || seen[name] {
					continue
				}
				seen[name] = true
				cmds = append(cmds, "/"+name)
			}
			s.driver.mu.Lock()
			s.driver.discoveredCommands[s.providerInstanceID] = cmds
			s.driver.discoveredCommands["acp:"+s.backend] = cmds
			s.driver.mu.Unlock()
		}

	case "plan":
		s.handleSessionPlanUpdate(notif, turnID, nativeID)
	}
}
