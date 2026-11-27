//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentsvc"
	"strings"
	"time"
)

func (s *Session) detachAllTaskTailsLocked() []*activeTaskTail {
	if len(s.tasks.taskTails) == 0 {
		return nil
	}
	seen := make(map[*activeTaskTail]bool, len(s.tasks.taskTails))
	var out []*activeTaskTail
	for id, tail := range s.tasks.taskTails {
		delete(s.tasks.taskTails, id)
		if tail != nil && !seen[tail] {
			seen[tail] = true
			out = append(out, tail)
		}
	}
	return out
}

func drainDetachedTaskTails(tails []*activeTaskTail) {
	for _, tail := range tails {
		if tail == nil {
			continue
		}
		if tail.cancel != nil {
			tail.cancel()
		}
		if tail.done != nil {
			select {
			case <-tail.done:
			case <-time.After(1 * time.Second):
			}
		}
	}
}

func (s *Session) stopTaskTail(key string) {
	if key == "" {
		return
	}
	s.mu.Lock()
	tail := s.tasks.taskTails[key]
	if tail != nil {
		for k, v := range s.tasks.taskTails {
			if v == tail {
				delete(s.tasks.taskTails, k)
			}
		}
	}
	s.mu.Unlock()
	if tail != nil {
		drainDetachedTaskTails([]*activeTaskTail{tail})
	}
}

func (s *Session) stopRetryBudgetTimerLocked() {
	if s.turn.retryBudgetTimer != nil {
		s.turn.retryBudgetTimer.Stop()
		s.turn.retryBudgetTimer = nil
	}
}

func (s *Session) stopUnansweredTimerLocked() {
	if s.turn.unansweredTimer != nil {
		s.turn.unansweredTimer.Stop()
		s.turn.unansweredTimer = nil
	}
}

func (s *Session) armUnansweredTimerLocked(expectedTurn string) {
	if expectedTurn == "" || s.turn.unansweredTimer != nil {
		return
	}
	s.turn.unansweredTimer = time.AfterFunc(DefaultRetryBudgetTimeout, func() {
		s.mu.Lock()
		if s.turn.activeTurnID != expectedTurn {
			s.mu.Unlock()
			return
		}
		s.turn.unansweredTimer = nil
		s.turn.retryBudgetErr = "Claude did not respond to the request within 10 minutes."
		proc := s.proc
		s.mu.Unlock()
		if proc != nil {
			intrCtx, cancel := context.WithTimeout(context.Background(), DefaultInterruptGrace)
			_, _ = proc.sendControlRequest(intrCtx, map[string]any{"subtype": ControlSubtypeInterrupt})
			cancel()
			_ = proc.Close()
		}
	})
}

// RenameSession sends a `rename_session` control frame to synchronize Kong's thread title with Claude Code.
func (s *Session) RenameSession(ctx context.Context, title string) error {
	clean := strings.TrimSpace(title)
	if clean == "" {
		return nil
	}
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctlCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype": ControlSubtypeRenameSession,
		"title":   clean,
		"source":  "host",
	})
	return err
}

// InterruptTurn sends a `control_request` interrupt frame to Claude; if the turn does not
// settle within the interrupt grace period, tears down the entire dedicated process group tree.
func (s *Session) InterruptTurn(ctx context.Context, _ string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	proc := s.proc
	doneCh := s.turn.activeTurnDone
	s.turn.userInterrupted = true
	s.mu.Unlock()

	if proc == nil || !proc.Alive() {
		return nil
	}

	intrCtx, cancel := context.WithTimeout(ctx, s.driver.interruptWait)
	defer cancel()
	_, intrErr := proc.sendControlRequest(intrCtx, map[string]any{
		"subtype": ControlSubtypeInterrupt,
	})

	if doneCh != nil {
		select {
		case <-doneCh:
			return intrErr
		case <-time.After(s.driver.interruptWait):
			// Full process-group teardown when interrupt does not settle gracefully.
			_ = proc.Close()
		case <-ctx.Done():
			_ = proc.Close()
			return ctx.Err()
		}
	} else if intrErr != nil {
		_ = proc.Close()
	}
	return intrErr
}

// ForkSession branches an existing native Claude session using `--resume <sourceID> --fork-session`
// (plus `--resume-session-at` when LastTurnID is specified) and returns the new native session ID.
func (s *Session) ForkSession(ctx context.Context, opts agentsvc.ProviderForkOptions) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	srcID := strings.TrimSpace(opts.SourceNativeThreadID)
	if srcID == "" {
		srcID = s.nativeThreadID
	}
	cwd := strings.TrimSpace(opts.Cwd)
	if cwd == "" {
		cwd = s.cwd
	}
	model := strings.TrimSpace(opts.Model)
	if model == "" {
		model = s.model
	}
	effort := strings.TrimSpace(opts.Effort)
	if effort == "" {
		effort = s.effort
	}
	mode := strings.TrimSpace(opts.RuntimeMode)
	if mode == "" {
		mode = s.runtimeMode
	}
	s.mu.Unlock()

	if srcID == "" {
		return "", errors.New("claude forkSession requires a source native session ID")
	}

	cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
	parsedExtra := parseClaudeLaunchArgs(cfg.LaunchArgs, cwd)
	routedModel := s.driver.routeModelIDForSession(ctx, s.providerInstanceID, cwd, parsedExtra.settingsMap, model)
	spec := BuildLaunchSpec(LaunchParams{
		ExecutablePath:        s.driver.executablePath(),
		Cwd:                   cwd,
		Env:                   s.driver.envForSession(s.providerInstanceID, cwd, map[string]string{"MCP_CONNECTION_NONBLOCKING": "0"}),
		Model:                 routedModel,
		Effort:                effort,
		CustomModels:          cfg.CustomModels,
		RuntimeMode:           mode,
		ResumeNativeSessionID: srcID,
		ResumeSessionAt:       strings.TrimSpace(opts.LastTurnID),
		ForkSession:           true,
	})

	forkedIDCh := make(chan string, 1)
	proc, err := startLiveProcess(ctx, s.driver.factory, spec, func(line []byte) {
		var frame struct {
			Type      string `json:"type"`
			Subtype   string `json:"subtype"`
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(line, &frame) == nil && frame.SessionID != "" {
			select {
			case forkedIDCh <- strings.TrimSpace(frame.SessionID):
			default:
			}
		}
	}, nil)
	if err != nil {
		return "", err
	}
	defer proc.Close()

	initCtx, cancel := context.WithTimeout(ctx, s.driver.bootTimeout)
	defer cancel()
	resp, err := proc.sendControlRequest(initCtx, map[string]any{
		"subtype": ControlSubtypeInitialize,
	})
	if err != nil {
		return "", fmt.Errorf("claude forkSession initialize failed: %w", err)
	}
	var initParsed struct {
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(resp, &initParsed) == nil && strings.TrimSpace(initParsed.SessionID) != "" {
		return strings.TrimSpace(initParsed.SessionID), nil
	}
	select {
	case sid := <-forkedIDCh:
		return sid, nil
	case <-time.After(2 * time.Second):
		return "", errors.New("claude forkSession did not emit forked session_id")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// Close permanently closes the session, cancels the idle timer, and tears down the full process group.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.stopIdleTimerLocked()
	s.stopRetryBudgetTimerLocked()
	tails := s.detachAllTaskTailsLocked()
	proc := s.proc
	s.proc = nil
	s.mu.Unlock()

	drainDetachedTaskTails(tails)

	s.driver.mu.Lock()
	delete(s.driver.sessions, s)
	s.driver.mu.Unlock()

	if proc != nil {
		return proc.Close()
	}
	return nil
}

type claudeStreamLineHead struct {
	Type             string   `json:"type"`
	Subtype          string   `json:"subtype,omitempty"`
	State            string   `json:"state,omitempty"`
	SessionID        string   `json:"session_id,omitempty"`
	UUID             string   `json:"uuid,omitempty"`
	ParentToolUseID  string   `json:"parent_tool_use_id,omitempty"`
	CommandUUID      string   `json:"command_uuid,omitempty"`
	UserMessageUUID  string   `json:"user_message_uuid,omitempty"`
	UserMessageUUIDs []string `json:"user_message_uuids,omitempty"`
}

func (s *Session) handleStreamLine(line []byte) {
	var head claudeStreamLineHead
	if json.Unmarshal(line, &head) != nil {
		return
	}

	s.trackClaudeStreamLineHead(head)

	// Match T3 Code ClaudeAdapterV2: only command_lifecycle state="started" acknowledges a steer;
	// cancelled/discarded/refused removes that steer, refunds its PDF budget, and releases heldResult
	// ONLY when no other steers remain pending. Also detects completed-without-started for activePromptUUID.
	if head.Type == "command_lifecycle" {
		s.handleClaudeCommandLifecycle(strings.TrimSpace(head.CommandUUID), strings.ToLower(strings.TrimSpace(head.State)))
		return
	}

	// Cancel unanswered watchdog on first substantive root frame.
	if strings.TrimSpace(head.ParentToolUseID) == "" &&
		(head.Type == "stream_event" || head.Type == "assistant" || head.Type == "result" || head.Type == "control_request") {
		s.mu.Lock()
		s.stopUnansweredTimerLocked()
		s.mu.Unlock()
	}

	switch head.Type {
	case "control_request":
		var env controlRequestEnvelope
		if json.Unmarshal(line, &env) == nil {
			go s.handleInboundControlRequest(env)
		}

	case "control_cancel_request":
		s.handleClaudeControlCancelRequest(line)

	case "conversation_reset":
		s.handleConversationReset()

	case "system":
		s.handleSystemFrame(head.Subtype, line)

	case "rate_limit_event":
		s.handleRateLimitEvent(line)

	case "prompt_suggestion":
		s.handleClaudePromptSuggestion(line)

	case "stream_event":
		s.handleStreamEvent(line)

	case "assistant":
		s.handleAssistantFrame(line)

	case "user":
		s.handleUserFrame(line)

	case "result":
		s.handleResultFrame(line)
	}
}

func (s *Session) trackClaudeStreamLineHead(head claudeStreamLineHead) {
	if sid := strings.TrimSpace(head.SessionID); sid != "" {
		s.mu.Lock()
		if s.nativeThreadID == "" || head.Type == "system" {
			s.nativeThreadID = sid
		}
		s.mu.Unlock()
	}
	if head.UUID != "" {
		s.mu.Lock()
		s.stream.lastMsgUUID = head.UUID
		if (head.Type == "user" || head.Type == "assistant") && strings.TrimSpace(head.ParentToolUseID) == "" {
			if s.stream.emittedMessageUUIDs == nil {
				s.stream.emittedMessageUUIDs = make(map[string]struct{})
			}
			s.stream.emittedMessageUUIDs[head.UUID] = struct{}{}
		}
		s.mu.Unlock()
	}
	// Track prompt echo mode & mark steered prompts as read when Claude echoes their UUID.
	if head.Type == "user" && head.UUID != "" {
		s.mu.Lock()
		if head.UUID == s.turn.activePromptUUID && s.turn.promptEchoMode == "" {
			s.turn.promptEchoMode = "early"
		}
		s.mu.Unlock()
	}
	if head.UserMessageUUID != "" || len(head.UserMessageUUIDs) > 0 {
		s.mu.Lock()
		if s.turn.promptEchoMode == "" {
			if head.Type == "result" {
				s.turn.promptEchoMode = "result_only"
			} else {
				s.turn.promptEchoMode = "acknowledged"
			}
		}
		s.mu.Unlock()
	}
	if head.UserMessageUUID != "" {
		s.acknowledgeSteerUUIDs(head.UserMessageUUID)
	}
	if len(head.UserMessageUUIDs) > 0 {
		s.acknowledgeSteerUUIDs(head.UserMessageUUIDs...)
	}
}

func (s *Session) handleClaudeCommandLifecycle(cmdUUID, state string) {
	switch state {
	case "started":
		s.mu.Lock()
		if s.turn.promptEchoMode == "" {
			s.turn.promptEchoMode = "acknowledged"
		}
		isPrompt := cmdUUID != "" && cmdUUID == s.turn.activePromptUUID
		if isPrompt {
			s.turn.promptStartedSeen = true
			s.armUnansweredTimerLocked(s.turn.activeTurnID)
		}
		held := s.turn.heldResult
		s.turn.heldResult = nil
		s.mu.Unlock()
		if cmdUUID != "" && !isPrompt {
			s.acknowledgeSteerUUIDs(cmdUUID)
		}
		if len(held) > 0 {
			s.absorbHeldResultSegment(held)
		}
	case "completed":
		s.mu.Lock()
		isUnstartedPrompt := cmdUUID != "" && cmdUUID == s.turn.activePromptUUID && !s.turn.promptStartedSeen && s.turn.activeTurnID != ""
		turnID := s.turn.activeTurnID
		nativeID := s.nativeThreadID
		doneCh := s.turn.activeTurnDone
		if isUnstartedPrompt {
			s.turn.activeTurnID = ""
			s.turn.activeTurnDone = nil
			s.turn.activePromptUUID = ""
			s.turn.steersClosed = true
			s.stopRetryBudgetTimerLocked()
			s.stopUnansweredTimerLocked()
		}
		s.mu.Unlock()
		if isUnstartedPrompt {
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "turn_completed",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				Status:    "failed",
				Error:     "Claude acknowledged the message but never started a turn for it.",
			})
			if doneCh != nil {
				close(doneCh)
			}
			s.armIdleTimer()
		}
	case "cancelled", "discarded", "refused":
		s.mu.Lock()
		budget := s.usage.attachmentBudget
		var rejectedSteer *pendingClaudeSteer
		if cmdUUID != "" {
			if budget != nil {
				budget.Refund(cmdUUID)
			}
			kept := s.turn.pendingSteers[:0]
			for _, st := range s.turn.pendingSteers {
				if st.uuid == cmdUUID {
					cp := st
					rejectedSteer = &cp
				} else {
					kept = append(kept, st)
				}
			}
			s.turn.pendingSteers = kept
		}
		var releaseHeld []byte
		if len(s.turn.heldResult) > 0 && len(s.turn.pendingSteers) == 0 {
			releaseHeld = s.turn.heldResult
			s.turn.heldResult = nil
		}
		s.mu.Unlock()
		if rejectedSteer != nil && s.driver.onUnreadSteer != nil {
			s.driver.onUnreadSteer(s.sessionID, rejectedSteer.req)
		}
		if len(releaseHeld) > 0 {
			s.finalizeResultFrame(releaseHeld, true)
		}
	}
}

func (s *Session) handleClaudeControlCancelRequest(line []byte) {
	var cancelReq struct {
		RequestID string `json:"request_id"`
	}
	if json.Unmarshal(line, &cancelReq) == nil && strings.TrimSpace(cancelReq.RequestID) != "" {
		reqID := strings.TrimSpace(cancelReq.RequestID)
		s.mu.Lock()
		cancelFn := s.turn.pendingCancelMap[reqID]
		delete(s.turn.pendingCancelMap, reqID)
		s.mu.Unlock()
		if cancelFn != nil {
			cancelFn()
		}
		if s.driver.onControlCancelRequest != nil {
			s.driver.onControlCancelRequest(s.sessionID, reqID)
		}
	}
}

func (s *Session) handleClaudePromptSuggestion(line []byte) {
	var ps struct {
		Suggestion string `json:"suggestion"`
		Text       string `json:"text"`
	}
	if json.Unmarshal(line, &ps) != nil {
		return
	}
	txt := strings.TrimSpace(ps.Suggestion)
	if txt == "" {
		txt = strings.TrimSpace(ps.Text)
	}
	if txt == "" {
		return
	}
	s.mu.Lock()
	turnID := s.turn.activeTurnID
	if turnID == "" {
		turnID = s.turn.lastTurnID
	}
	nativeID := s.nativeThreadID
	s.mu.Unlock()
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "prompt_suggestion",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Text:      txt,
	})
}

func (s *Session) handleConversationReset() {
	s.mu.Lock()
	turnID := s.turn.activeTurnID
	nativeID := s.nativeThreadID
	s.usage.curMsgID = ""
	s.usage.curMsgStepCounted = false
	s.usage.curMsgUsage = nil
	s.usage.lastStepUsage = nil
	s.usage.turnStepCum = agentsvc.TokenUsageSnapshot{}
	s.usage.compactionTokens = 0
	s.usage.hasCompactionTokens = true
	s.usage.stepStartedAt = time.Time{}
	s.usage.stepMeasured = false
	s.usage.turnMeasuredSteps = 0
	if s.usage.attachmentBudget != nil {
		s.usage.attachmentBudget.OnFullCompaction()
	}
	cum := s.usage.cumUsage
	ctxWin := s.resolveContextWindowLocked(nil)
	s.mu.Unlock()
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "token_usage_updated",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    agentsvc.TokenUsageStatusStepSync,
		TokenUsage: &agentsvc.TokenUsageSnapshot{
			TotalTokens:           cum.TotalTokens,
			InputTokens:           cum.InputTokens,
			CachedInputTokens:     cum.CachedInputTokens,
			OutputTokens:          cum.OutputTokens,
			ReasoningOutputTokens: cum.ReasoningOutputTokens,
			LastInputTokens:       0,
			LastTurnTotalTokens:   0,
			ModelContextWindow:    ctxWin,
		},
	})
}

func (s *Session) absorbHeldResultSegment(held []byte) {
	var res struct {
		Result     string          `json:"result"`
		ModelUsage json.RawMessage `json:"modelUsage,omitempty"`
		Usage      *struct {
			InputTokens              int64 `json:"input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			OutputTokensDetails      *struct {
				ThinkingTokens int64 `json:"thinking_tokens"`
			} `json:"output_tokens_details,omitempty"`
		} `json:"usage"`
	}
	if json.Unmarshal(held, &res) != nil {
		return
	}
	curLedger, reportedWindows := ParseModelLedger(res.ModelUsage)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(reportedWindows) > 0 {
		if s.usage.contextWindows == nil {
			s.usage.contextWindows = make(map[string]int64, len(reportedWindows))
		}
		for m, cw := range reportedWindows {
			s.usage.contextWindows[m] = cw
		}
	}
	ledgerDelta := ComputeLedgerDelta(s.usage.modelLedger, curLedger)
	if curLedger != nil {
		s.usage.modelLedger = curLedger
	}
	if ledgerDelta != nil && s.usage.steeredLedgerValid {
		s.usage.steeredLedgerUsage.InputTokens += ledgerDelta.InputTokens
		s.usage.steeredLedgerUsage.OutputTokens += ledgerDelta.OutputTokens
	} else {
		s.usage.steeredLedgerValid = false
	}
	if res.Usage != nil {
		inSeg := res.Usage.InputTokens + res.Usage.CacheCreationInputTokens + res.Usage.CacheReadInputTokens
		s.usage.steeredSegmentUsage.InputTokens += inSeg
		s.usage.steeredSegmentUsage.CachedTokens += res.Usage.CacheReadInputTokens
		s.usage.steeredSegmentUsage.OutputTokens += res.Usage.OutputTokens
		if res.Usage.OutputTokensDetails != nil && res.Usage.OutputTokensDetails.ThinkingTokens > 0 {
			s.usage.steeredSegmentUsage.ReasoningTokens += res.Usage.OutputTokensDetails.ThinkingTokens
		}
	}
	if txt := strings.TrimSpace(res.Result); txt != "" {
		if s.usage.steeredFallbackText != "" {
			s.usage.steeredFallbackText += "\n\n" + txt
		} else {
			s.usage.steeredFallbackText = txt
		}
	}
}
