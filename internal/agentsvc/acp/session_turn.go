//go:build !ios && !android

package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"sort"
	"strings"
	"time"

	acpSDK "github.com/kilingzhang/acp-sdk-go/acp"
	"github.com/kilingzhang/acp-sdk-go/protocol"
	"kong/internal/agentsvc"
)

// StartTurn sends an ACP `session/prompt` request and streams updates via OnEvent/OnStep.
func (s *Session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	var baseInstructions string
	if s.driver.svc != nil {
		if sess, proj, ok := s.driver.svc.FindSessionByID(s.sessionID); ok {
			if err := s.driver.svc.CheckCreationPolicy(sess, proj); err != nil {
				return "", err
			}
			baseInstructions = s.driver.svc.SessionBaseInstructions(sess, proj)
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if req.ForceModel && strings.TrimSpace(req.Model) == "" {
		resolved, resolveErr := agentsvc.ResolveDefaultModelForProvider(ctx, s.driver, s.providerInstanceID, s.cwd)
		if resolveErr != nil {
			return "", resolveErr
		}
		req.Model = resolved
	}
	s.mu.Lock()
	if !s.alive || s.client == nil {
		s.mu.Unlock()
		return "", errors.New("acp session closed")
	}
	if s.activeTurnID != "" {
		s.mu.Unlock()
		return "", fmt.Errorf("acp session already has an active turn: %w", agentsvc.ErrTurnInProgress)
	}
	if s.startingTurn {
		s.mu.Unlock()
		return "", fmt.Errorf("acp session already has an active turn: %w", agentsvc.ErrTurnInProgress)
	}
	s.startingTurn = true
	s.stopIdleTimerLocked()
	curModel, curEffort, curTier := s.model, s.effort, s.serviceTier
	s.mu.Unlock()
	started := false
	defer func() {
		if started {
			return
		}
		s.mu.Lock()
		s.startingTurn = false
		s.mu.Unlock()
		s.armIdleTimer()
	}()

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
		return "", fmt.Errorf("acp session already has an active turn: %w", agentsvc.ErrTurnInProgress)
	}
	turnID := strings.TrimSpace(req.TurnIDHint)
	if turnID == "" {
		turnID = agentsvc.NewProviderTurnID("acp-turn")
	}
	nativeID := s.nativeThreadID
	client := s.client
	turnCtx, turnCancel := context.WithCancel(context.Background())
	turnDone := make(chan struct{})
	s.activeTurnID = turnID
	s.startingTurn = false
	started = true
	s.activeTurnCancel = turnCancel
	s.activeTurnDone = turnDone
	s.stream.Reset()
	s.inFlightTools = make(map[string]inFlightACPTool)
	s.turnUsage.reported = false
	s.turnUsage.snap = agentproto.TokenUsageSnapshot{}
	promptTrim := strings.ToLower(strings.TrimSpace(req.Prompt))
	s.turnSawCompaction = promptTrim == "/compact" || strings.HasPrefix(promptTrim, "/compact ")
	devInstr := strings.TrimSpace(req.DeveloperInstr)
	if devInstr == "" {
		devInstr = s.defaultDeveloperInstr
	}
	devInstr = agentsvc.PrependUniqueInstructionBlocks(devInstr, baseInstructions)
	prevDelivered := s.deliveredDeveloperInstr
	includeDevInstr := ""
	if devInstr != "" && !strings.HasPrefix(strings.TrimLeft(req.Prompt, " \t\r\n"), "/") && devInstr != s.deliveredDeveloperInstr {
		includeDevInstr = devInstr
		s.deliveredDeveloperInstr = devInstr
	}
	s.mu.Unlock()

	s.emitEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    "running",
	})

	blocks := buildACPPromptBlocks(req, includeDevInstr, client.PromptCapabilities())
	sentCh := make(chan error, 1)

	go func() {
		defer func() {
			turnCancel()
			close(turnDone)
			s.armIdleTimer()
		}()

		sent := false
		res, err := client.Prompt(turnCtx, nativeID, blocks, func() {
			sent = true
			sentCh <- nil
		})
		if !sent {
			// The prompt never reached the engine, so these
			// instructions were not delivered either; retry
			// them on the next turn.
			if includeDevInstr != "" {
				s.mu.Lock()
				if s.deliveredDeveloperInstr == includeDevInstr {
					s.deliveredDeveloperInstr = prevDelivered
				}
				s.mu.Unlock()
			}
			sentCh <- err
		}

		s.recordTurnAnchor(client, nativeID, turnID)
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

func (s *Session) finalizeTurnResult(nativeID, turnID string, res protocol.PromptResult, err error) {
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

	itemStatus := "completed"
	if status != "completed" {
		itemStatus = status
	}
	s.flushOpenStreamItemWithStatus(nativeID, turnID, itemStatus)
	if status != "completed" {
		s.closeUnfinishedInFlightTools(nativeID, turnID, status)
	} else {
		s.preserveOutlivingBackgroundTools(turnID)
	}

	if res.Usage != nil && (res.Usage.InputTokens > 0 || res.Usage.OutputTokens > 0 || res.Usage.CachedReadTokens > 0 || res.Usage.TotalTokens > 0) {
		s.recordPromptUsage(nativeID, turnID, res.Usage)
		s.mu.Lock()
		s.turnUsage.reported = false
		s.turnUsage.snap = agentproto.TokenUsageSnapshot{}
		s.mu.Unlock()
	} else {
		s.mu.Lock()
		if s.turnUsage.reported {
			s.cumUsage.TotalTokens += s.turnUsage.snap.TotalTokens
			s.cumUsage.InputTokens += s.turnUsage.snap.InputTokens
			s.cumUsage.CachedInputTokens += s.turnUsage.snap.CachedInputTokens
			s.cumUsage.OutputTokens += s.turnUsage.snap.OutputTokens
			s.cumUsage.ReasoningOutputTokens += s.turnUsage.snap.ReasoningOutputTokens
			s.turnUsage.reported = false
			s.turnUsage.snap = agentproto.TokenUsageSnapshot{}
		}
		if s.turnSawCompaction {
			s.lastUsedTokens = 0
			s.turnSawCompaction = false
		}
		s.mu.Unlock()
	}

	// Free the turn before announcing it: a queued message can be dispatched
	// the moment turn_completed arrives.
	s.mu.Lock()
	if s.activeTurnID == turnID {
		s.lastTurnID = turnID
		s.activeTurnID = ""
		s.activeTurnCancel = nil
		s.activeTurnDone = nil
		s.inFlightTools = nil
	}
	s.mu.Unlock()

	s.emitEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    status,
		Error:     errText,
	})
}

type unfinishedACPToolEntry struct {
	id   string
	meta inFlightACPTool
}

func (s *Session) emitTerminalACPTools(nativeID, defaultTurnID, finalStatus string, entries []unfinishedACPToolEntry) {
	nowMs := time.Now().UnixMilli()
	for _, entry := range entries {
		var durMs int64
		if entry.meta.StartedAtMs > 0 && nowMs > entry.meta.StartedAtMs {
			durMs = nowMs - entry.meta.StartedAtMs
		}
		tid := strings.TrimSpace(entry.meta.TurnID)
		if tid == "" {
			tid = defaultTurnID
		}
		item := &agentproto.TurnItem{
			ID:            entry.id,
			Kind:          entry.meta.ItemKind,
			ToolName:      entry.meta.ToolName,
			Command:       entry.meta.Command,
			Cwd:           entry.meta.Cwd,
			Status:        finalStatus,
			StartedAtMs:   entry.meta.StartedAtMs,
			CompletedAtMs: nowMs,
			DurationMs:    durMs,
		}
		s.emitEvent(agentproto.SessionEvent{
			Type:       "item_completed",
			SessionID:  s.sessionID,
			ThreadID:   nativeID,
			TurnID:     tid,
			ItemID:     entry.id,
			Status:     finalStatus,
			DurationMs: durMs,
			Item:       item,
		})
	}
}

func (s *Session) closeUnfinishedInFlightTools(nativeID, turnID, finalStatus string) {
	s.mu.Lock()
	if len(s.inFlightTools) == 0 {
		s.mu.Unlock()
		return
	}
	unfinished := make([]unfinishedACPToolEntry, 0, len(s.inFlightTools))
	for id, meta := range s.inFlightTools {
		unfinished = append(unfinished, unfinishedACPToolEntry{id: id, meta: meta})
	}
	s.inFlightTools = nil
	s.mu.Unlock()

	sort.Slice(unfinished, func(i, j int) bool {
		if unfinished[i].meta.StartedAtMs != unfinished[j].meta.StartedAtMs {
			return unfinished[i].meta.StartedAtMs < unfinished[j].meta.StartedAtMs
		}
		return unfinished[i].id < unfinished[j].id
	})
	s.emitTerminalACPTools(nativeID, turnID, finalStatus, unfinished)
}

func (s *Session) preserveOutlivingBackgroundTools(turnID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.inFlightTools) == 0 {
		return
	}
	if s.bg.outlivingBgTools == nil {
		s.bg.outlivingBgTools = make(map[string]inFlightACPTool)
	}
	for id, meta := range s.inFlightTools {
		if meta.TurnID == "" {
			meta.TurnID = turnID
		}
		s.bg.outlivingBgTools[id] = meta
		lowerName := strings.ToLower(strings.TrimSpace(meta.ToolName))
		if strings.Contains(lowerName, "agent") || meta.ItemKind == "subagent" {
			if s.bg.carryoverSubagents == nil {
				s.bg.carryoverSubagents = make(map[string]struct{})
			}
			s.bg.carryoverSubagents[id] = struct{}{}
		}
	}
	s.inFlightTools = nil
}

func (s *Session) hasTrackedBackgroundTool(toolCallID string) bool {
	if strings.TrimSpace(toolCallID) == "" {
		return false
	}
	s.mu.Lock()
	_, ok := s.bg.outlivingBgTools[toolCallID]
	s.mu.Unlock()
	return ok
}

func (s *Session) clearTerminatedBackgroundWork(nativeID, finalStatus string) {
	s.mu.Lock()
	if len(s.bg.outlivingBgTools) == 0 && len(s.bg.carryoverSubagents) == 0 {
		s.mu.Unlock()
		return
	}
	entries := make([]unfinishedACPToolEntry, 0, len(s.bg.outlivingBgTools))
	for id, meta := range s.bg.outlivingBgTools {
		entries = append(entries, unfinishedACPToolEntry{id: id, meta: meta})
	}
	s.bg.outlivingBgTools = nil
	s.bg.carryoverSubagents = nil
	lastTurnID := s.lastTurnID
	s.mu.Unlock()

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].meta.StartedAtMs != entries[j].meta.StartedAtMs {
			return entries[i].meta.StartedAtMs < entries[j].meta.StartedAtMs
		}
		return entries[i].id < entries[j].id
	})
	s.emitTerminalACPTools(nativeID, lastTurnID, finalStatus, entries)
}

func (s *Session) clearSettledBackgroundWork(client *acpSDK.Client, nativeID string) error {
	var cancelErr error
	if client != nil && nativeID != "" {
		cancelErr = client.Cancel(nativeID)
	}
	s.clearTerminatedBackgroundWork(nativeID, "interrupted")
	return cancelErr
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

// InterruptTurn sends an ACP `session/cancel` notification; if the session has no active turn
// or cancel returns an error, it falls back to canceling the active context.
func (s *Session) InterruptTurn(_ context.Context, _ string) error {
	s.mu.Lock()
	client := s.client
	nativeID := s.nativeThreadID
	cancel := s.activeTurnCancel
	activeTurn := s.activeTurnID != ""
	hasBg := len(s.bg.outlivingBgTools) > 0 || len(s.bg.carryoverSubagents) > 0
	s.mu.Unlock()

	if !activeTurn && hasBg {
		err := s.clearSettledBackgroundWork(client, nativeID)
		if cancel != nil {
			cancel()
		}
		return err
	}
	var notifyErr error
	if client != nil && nativeID != "" {
		notifyErr = client.Cancel(nativeID)
	}
	if cancel != nil {
		cancel()
	}
	return notifyErr
}

// ForkSession invokes ACP `session/fork` for the current session head.
func (s *Session) ForkSession(ctx context.Context, opts agentsvc.ProviderForkOptions) (string, error) {
	if s.driver.svc != nil {
		if sess, proj, ok := s.driver.svc.FindSessionByID(s.sessionID); ok {
			if err := s.driver.svc.CheckCreationPolicy(sess, proj); err != nil {
				return "", err
			}
		}
	}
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

	res, err := client.ForkSession(ctx, srcID, cwd, servers)
	if err != nil {
		if protocol.IsMethodNotFound(err) {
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

	s.setServicePinned(false)
	if cancel != nil {
		cancel()
	}
	s.clearTerminatedBackgroundWork(nativeID, "interrupted")

	s.driver.mu.Lock()
	delete(s.driver.sessions, s)
	s.driver.mu.Unlock()

	if client == nil {
		return nil
	}
	closeDone := make(chan error, 1)
	go func() {
		if nativeID != "" && client.Alive() {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = client.CloseSession(closeCtx, nativeID)
			closeCancel()
		}
		closeDone <- client.Close()
	}()
	select {
	case err := <-closeDone:
		return err
	case <-time.After(acpForceKillAfter):
		return errors.New("acp session close timed out after forceKillAfter")
	}
}

func (s *Session) handleDisconnected(gen uint64, discErr error) {
	s.mu.Lock()
	if gen != s.clientGen {
		s.mu.Unlock()
		return
	}
	s.alive = false
	s.stopIdleTimerLocked()
	nativeID := s.nativeThreadID
	cancel := s.activeTurnCancel
	s.mu.Unlock()
	s.setServicePinned(false)
	if cancel != nil {
		cancel()
	}
	bgStatus := "interrupted"
	if discErr != nil {
		bgStatus = "failed"
	}
	s.clearTerminatedBackgroundWork(nativeID, bgStatus)
}

func (s *Session) handleElicitationRequest(ctx context.Context, req protocol.ElicitationRequest) (any, error) {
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

	questions := protocol.BuildElicitationQuestions(qID, promptMsg, req.RequestedSchema)
	argsRaw, _ := json.Marshal(map[string]any{"questions": questions})

	dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
		RequestID:   qID,
		TurnID:      turnID,
		ItemID:      qID,
		Kind:        agentproto.PendingRequestUserInput,
		ToolName:    "Elicitation",
		Cwd:         s.cwd,
		Arguments:   argsRaw,
		IsUserInput: true,
	})
	if err != nil {
		return map[string]any{"action": "cancel"}, nil
	}
	return protocol.BuildElicitationResponseWithSchema(dec.Action, dec.Answers, req.RequestedSchema), nil
}

func (s *Session) handlePermissionRequest(ctx context.Context, req protocol.PermissionRequest) (any, error) {
	toolName := strings.TrimSpace(req.ToolCall.Title)
	if toolName == "" {
		toolName = strings.TrimSpace(req.ToolCall.Kind)
	}
	isUserInput := strings.EqualFold(toolName, "AskUserQuestion") || strings.EqualFold(req.ToolCall.Kind, "user_input")

	kind := agentproto.PendingRequestCommandExecution
	switch strings.ToLower(strings.TrimSpace(req.ToolCall.Kind)) {
	case "edit", "write", "file_change":
		kind = agentproto.PendingRequestFileChange
	case "user_input":
		kind = agentproto.PendingRequestUserInput
	}
	if isUserInput {
		kind = agentproto.PendingRequestUserInput
	}

	if s.onApproval != nil {
		s.mu.Lock()
		turnID := s.activeTurnID
		s.mu.Unlock()

		args := req.ToolCall.RawInput
		if isUserInput {
			args = synthesizeACPUserInputArgs(req, toolName)
		}
		grant := ""
		if !isUserInput {
			grant = sessionGrantKey(req.ToolCall, s.cwd)
		}
		dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
			RequestID:               req.ToolCall.ToolCallID,
			TurnID:                  turnID,
			ItemID:                  req.ToolCall.ToolCallID,
			Kind:                    kind,
			ToolName:                toolName,
			Cwd:                     s.cwd,
			Arguments:               args,
			IsUserInput:             isUserInput,
			SessionGrantKey:         grant,
			SuppressAlwaysAllowRule: grant == "",
		})
		if err != nil {
			return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
		}
		return protocol.BuildPermissionOutcome(protocol.PermissionDecision{
			Action:  dec.Action,
			Answers: dec.Answers,
		}, req.Options), nil
	}

	if s.runtimeMode == agentproto.RuntimeModeFullAccess && !isUserInput {
		if optID := protocol.PickOptionByKind(req.Options, "allow_once", "allow_always"); optID != "" {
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

func (s *Session) handleSessionUpdate(ev protocol.SessionUpdateEvent) {
	s.mu.Lock()
	turnID := s.activeTurnID
	lastTurnID := s.lastTurnID
	nativeID := s.nativeThreadID
	s.mu.Unlock()

	switch u := ev.(type) {
	case protocol.ThoughtChunkUpdate:
		// Ignore late post-turn updates and session/load history replays (#40629, #40328).
		if turnID != "" && u.Text != "" {
			s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", u.Text)
		}
	case protocol.MessageChunkUpdate:
		if turnID != "" && u.Text != "" {
			s.streamTextChunk(nativeID, turnID, "assistant", "agent_delta", u.Text)
		}
	case protocol.ToolCallUpdate:
		if turnID != "" || s.hasTrackedBackgroundTool(u.ToolCallID) {
			s.handleSessionToolCallUpdate(u, turnID, nativeID)
		}
	case protocol.UsageUpdate:
		// Persist context usage even when reported after a turn ends (e.g. Kimi, #40220).
		s.handleSessionUsageUpdate(u, turnID, lastTurnID, nativeID)
	case protocol.ConfigOptionUpdate:
		if len(u.ConfigOptions) > 0 {
			s.mu.Lock()
			s.applyConfigOptionsLocked(u.ConfigOptions)
			s.mu.Unlock()
		}
	case protocol.CurrentModeUpdate:
		if mode := strings.TrimSpace(u.ModeID); mode != "" {
			s.mu.Lock()
			s.currentMode = mode
			s.mu.Unlock()
		}
	case protocol.AvailableCommandsUpdate:
		s.driver.noteCommands(s.providerInstanceID, s.backend, u.Commands)
	case protocol.PlanUpdate:
		if turnID != "" {
			s.handleSessionPlanUpdate(u, turnID, nativeID)
		}
	}
}

func synthesizeACPUserInputArgs(req protocol.PermissionRequest, toolName string) json.RawMessage {
	if len(req.ToolCall.RawInput) > 0 {
		var existing struct {
			Questions []json.RawMessage `json:"questions"`
		}
		if json.Unmarshal(req.ToolCall.RawInput, &existing) == nil && len(existing.Questions) > 0 {
			return req.ToolCall.RawInput
		}
	}
	type optJSON struct {
		Label string `json:"label"`
	}
	var nonRejectOpts []optJSON
	for _, opt := range req.Options {
		kind := strings.ToLower(strings.TrimSpace(opt.Kind))
		if kind == "reject_once" || kind == "reject_always" {
			continue
		}
		lbl := strings.TrimSpace(opt.Name)
		if lbl == "" {
			lbl = strings.TrimSpace(opt.OptionID)
		}
		if lbl != "" {
			nonRejectOpts = append(nonRejectOpts, optJSON{Label: lbl})
		}
	}
	if len(nonRejectOpts) <= 1 {
		nonRejectOpts = nil
	}
	qID := strings.TrimSpace(req.ToolCall.ToolCallID)
	if qID == "" {
		qID = "answer"
	}
	qText := strings.TrimSpace(toolName)
	if qText == "" || strings.EqualFold(qText, "user_input") || strings.EqualFold(qText, "AskUserQuestion") {
		qText = "Please enter your answer"
	}
	raw, _ := json.Marshal(map[string]any{
		"questions": []map[string]any{{
			"id":       qID,
			"header":   "Question",
			"question": qText,
			"options":  nonRejectOpts,
		}},
	})
	return raw
}
