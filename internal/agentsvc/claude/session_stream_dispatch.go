//go:build !ios && !android

package claude

import (
	"context"
	"errors"
	claudeSDK "github.com/kilingzhang/claude-sdk-go/claude"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/settings"
	"kong/internal/agentproto"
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
		if tail.stop != nil {
			tail.stop()
		} else if tail.cancel != nil {
			tail.cancel()
		}
		if tail.done != nil {
			select {
			case <-tail.done:
			case <-time.After(1 * time.Second):
			}
		}
		if tail.cancel != nil {
			tail.cancel()
		}
	}
}

func abortDetachedTaskTails(tails []*activeTaskTail) {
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
	s.turn.retryBudgetGen++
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
	s.turn.unansweredTimer = time.AfterFunc(protocol.DefaultRetryBudgetTimeout, func() {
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
			intrCtx, cancel := context.WithTimeout(context.Background(), protocol.DefaultInterruptGrace)
			_ = proc.Interrupt(intrCtx)
			cancel()
			s.closeProcessUnlessService(proc)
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
	return proc.RenameSessionWithSource(ctlCtx, clean, "host")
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
	nativeID := s.nativeThreadID
	var wasWakeupPending bool
	if doneCh != nil {
		s.turn.userInterrupted = true
	} else {
		wasWakeupPending = s.clearPendingWakeupLocked()
	}
	s.mu.Unlock()

	if doneCh == nil {
		err := s.stopAllBackgroundTasks(ctx)
		if wasWakeupPending && s.RunningBackgroundTaskCount() == 0 {
			s.emitEvent(agentproto.SessionEvent{
				Type:                    "background_tasks_changed",
				SessionID:               s.sessionID,
				ThreadID:                nativeID,
				BackgroundTaskCount:     0,
				BackgroundWakeupPending: false,
			})
		}
		return err
	}

	if proc == nil || !proc.Alive() {
		return nil
	}

	intrCtx, cancel := context.WithTimeout(ctx, s.driver.interruptWait)
	defer cancel()
	intrErr := proc.Interrupt(intrCtx)

	if doneCh != nil {
		select {
		case <-doneCh:
			return intrErr
		case <-time.After(s.driver.interruptWait):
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

// ForkSession branches an existing native Claude session using `--resume <sourceID> --fork-session`.
func (s *Session) ForkSession(ctx context.Context, opts agentsvc.ProviderForkOptions) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	srcID := agentsvc.FirstNonEmptyString(strings.TrimSpace(opts.SourceNativeThreadID), s.nativeThreadID)
	cwd := agentsvc.FirstNonEmptyString(strings.TrimSpace(opts.Cwd), s.cwd)
	model := agentsvc.FirstNonEmptyString(strings.TrimSpace(opts.Model), s.model)
	effort := agentsvc.FirstNonEmptyString(strings.TrimSpace(opts.Effort), s.effort)
	mode := agentsvc.FirstNonEmptyString(strings.TrimSpace(opts.RuntimeMode), s.runtimeMode)
	s.mu.Unlock()

	if srcID == "" {
		return "", errors.New("claude forkSession requires a source native session ID")
	}

	cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
	parsedExtra := settings.ParseLaunchArgs(cfg.LaunchArgs, cwd)
	routedModel := s.driver.routeModelIDForSession(ctx, s.providerInstanceID, cwd, parsedExtra.SettingsMap, model)
	spec := buildClaudeLaunchSpec(settings.LaunchParams{
		ExecutablePath:        s.driver.executablePath(),
		Cwd:                   cwd,
		Env:                   s.driver.envForSession(s.providerInstanceID, cwd, map[string]string{"MCP_CONNECTION_NONBLOCKING": "0"}, s.extraEnv),
		Model:                 routedModel,
		Effort:                effort,
		CustomModels:          cfg.CustomModels,
		RuntimeMode:           mode,
		ResumeNativeSessionID: srcID,
		ResumeSessionAt:       strings.TrimSpace(opts.LastTurnID),
		ForkSession:           true,
	})
	return claudeSDK.ForkSessionWithSpec(ctx, spec, claudeSDK.SpecSessionOptions{
		RequestPrefix:  "kong-ctl-",
		StartTimeout:   s.driver.bootTimeout,
		ProcessFactory: s.driver.factory,
	})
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
	s.stopBgWatchdogLocked()
	s.stopRetryBudgetTimerLocked()
	s.clearPendingWakeupLocked()
	pollers := s.detachAllForkedSkillPollersLocked()
	tails := s.detachAllTaskTailsLocked()
	proc := s.proc
	s.proc = nil
	s.mu.Unlock()

	s.setServicePinned(false)
	stopForkedSkillPollers(pollers)
	abortDetachedTaskTails(tails)

	s.driver.mu.Lock()
	delete(s.driver.sessions, s)
	s.driver.mu.Unlock()

	if proc != nil {
		return proc.Close()
	}
	return nil
}

func (s *Session) handleSDKEvent(ev protocol.Event) {
	if ev == nil {
		return
	}
	meta := ev.Meta()
	s.trackClaudeStreamMeta(meta)

	if lc, ok := ev.(protocol.CommandLifecycleEvent); ok {
		s.handleClaudeCommandLifecycle(strings.TrimSpace(lc.CommandUUID), strings.ToLower(strings.TrimSpace(lc.State)))
		return
	}

	if strings.TrimSpace(meta.ParentToolUseID) == "" &&
		(meta.Type == "stream_event" || meta.Type == "assistant" || meta.Type == "result" || meta.Type == "control_request") {
		s.mu.Lock()
		s.stopUnansweredTimerLocked()
		s.mu.Unlock()
	}

	switch typed := ev.(type) {
	case protocol.ConversationResetEvent:
		s.handleConversationReset()
	case protocol.KeepAliveEvent:
		s.noteClaudeKeepAlive(typed)
	case protocol.RateLimitEvent:
		s.handleRateLimitEvent(typed)
	case protocol.PromptSuggestionEvent:
		s.handleClaudePromptSuggestion(typed)
	case protocol.StreamEvent:
		s.handleStreamEvent(typed)
	case protocol.AssistantEvent:
		s.handleAssistantFrame(typed)
	case protocol.UserEvent:
		s.handleUserFrame(typed)
	case protocol.ResultEvent:
		s.finalizeResultFrame(&typed.Frame, false)
	case protocol.SessionCronCarryEvent:
		s.handleClaudeSessionCronCarry(typed.Tasks)
	case protocol.SystemInitEvent,
		protocol.SystemStatusEvent,
		protocol.SystemTitleChangedEvent,
		protocol.BackgroundTasksChangedEvent,
		protocol.SystemInformationalEvent,
		protocol.SystemUIPanesEvent,
		protocol.CompactBoundaryEvent,
		protocol.TaskStartedEvent,
		protocol.TaskProgressEvent,
		protocol.TaskNotificationEvent,
		protocol.APIRetryEvent:
		s.handleSystemEvent(typed)
	}
}

// noteClaudeKeepAlive treats a liveness heartbeat as proof that Claude Code is still
// working on the active request, so a long wait must not trip the unanswered timer.
// A heartbeat from a nested stream says nothing about the top-level request.
func (s *Session) noteClaudeKeepAlive(ev protocol.KeepAliveEvent) {
	if strings.TrimSpace(ev.MetaData.ParentToolUseID) != "" {
		return
	}
	s.mu.Lock()
	s.stopUnansweredTimerLocked()
	s.mu.Unlock()
}

func (s *Session) trackClaudeStreamMeta(meta protocol.FrameMeta) {
	if sid := strings.TrimSpace(meta.SessionID); sid != "" {
		s.mu.Lock()
		if s.nativeThreadID == "" || meta.Type == "system" {
			s.nativeThreadID = sid
		}
		s.mu.Unlock()
	}
	if meta.UUID != "" {
		s.mu.Lock()
		s.stream.lastMsgUUID = meta.UUID
		if (meta.Type == "user" || meta.Type == "assistant") && strings.TrimSpace(meta.ParentToolUseID) == "" {
			if s.stream.emittedMessageUUIDs == nil {
				s.stream.emittedMessageUUIDs = make(map[string]struct{})
			}
			s.stream.emittedMessageUUIDs[meta.UUID] = struct{}{}
			if id := s.turn.activeTurnID; meta.Type == "assistant" && id != "" {
				if s.stream.anchorTurnID != id {
					s.stream.anchorTurnID, s.stream.anchorPrompt = id, ""
				}
				s.stream.anchorEnd = meta.UUID
			}
		}
		s.mu.Unlock()
	}
	if meta.Type == "user" && meta.UUID != "" {
		s.mu.Lock()
		if meta.UUID == s.turn.activePromptUUID && s.turn.promptEchoMode == "" {
			s.turn.promptEchoMode = "early"
		}
		s.mu.Unlock()
	}
	if meta.UserMessageUUID != "" || len(meta.UserMessageUUIDs) > 0 {
		s.mu.Lock()
		if s.turn.promptEchoMode == "" {
			if meta.Type == "result" {
				s.turn.promptEchoMode = "result_only"
			} else {
				s.turn.promptEchoMode = "acknowledged"
			}
		}
		s.mu.Unlock()
	}
	if meta.UserMessageUUID != "" {
		s.acknowledgeSteerUUIDs(meta.UserMessageUUID)
	}
	if len(meta.UserMessageUUIDs) > 0 {
		s.acknowledgeSteerUUIDs(meta.UserMessageUUIDs...)
	}
}

func (s *Session) handleClaudeCommandLifecycle(cmdUUID, state string) {
	switch state {
	case "queued":
		s.mu.Lock()
		if s.turn.promptEchoMode == "" {
			s.turn.promptEchoMode = "acknowledged"
		}
		s.mu.Unlock()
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
		if held != nil {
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
			s.emitEvent(agentproto.SessionEvent{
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
		var releaseHeld *protocol.ResultFrame
		if s.turn.heldResult != nil && len(s.turn.pendingSteers) == 0 {
			releaseHeld = s.turn.heldResult
			s.turn.heldResult = nil
		}
		s.mu.Unlock()
		if rejectedSteer != nil && s.driver.onUnreadSteer != nil {
			s.driver.onUnreadSteer(s.sessionID, rejectedSteer.req)
		}
		if releaseHeld != nil {
			s.finalizeResultFrame(releaseHeld, true)
		}
	}
}

func (s *Session) handleClaudePromptSuggestion(ev protocol.PromptSuggestionEvent) {
	txt := ev.EffectiveText()
	if txt == "" {
		return
	}
	if s.driver != nil && s.driver.shouldSuppressAttachmentPromptSuggestion(s.sessionID, txt) {
		return
	}
	s.mu.Lock()
	turnID := agentsvc.FirstNonEmptyString(s.turn.activeTurnID, s.turn.lastTurnID)
	nativeID := s.nativeThreadID
	s.mu.Unlock()
	s.emitEvent(agentproto.SessionEvent{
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
	s.usage.turnStepCum = agentproto.TokenUsageSnapshot{}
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
	agentsvc.EmitTokenUsage(s.emitEvent, s.emitStep, agentsvc.TokenUsageEmitInput{
		SessionID: s.sessionID,
		NativeID:  nativeID,
		TurnID:    turnID,
		Status:    agentsvc.TokenUsageStatusStepSync,
		Usage: &agentproto.TokenUsageSnapshot{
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

func (s *Session) absorbHeldResultSegment(res *protocol.ResultFrame) {
	if res == nil {
		return
	}
	curLedger, reportedWindows := protocol.ParseModelLedger(res.ModelUsage)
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
	ledgerDelta := protocol.ComputeLedgerDelta(s.usage.modelLedger, curLedger)
	if curLedger != nil {
		s.usage.modelLedger = curLedger
		if s.driver != nil {
			s.driver.storeModelLedger(s.nativeThreadID, curLedger)
		}
	}
	if ledgerDelta != nil && s.usage.steeredLedgerValid {
		s.usage.steeredLedgerUsage.InputTokens += ledgerDelta.InputTokens
		s.usage.steeredLedgerUsage.OutputTokens += ledgerDelta.OutputTokens
	} else {
		s.usage.steeredLedgerValid = false
	}
	if res.Usage != nil {
		var inRaw, outRaw int64
		if res.Usage.InputTokens != nil {
			inRaw = *res.Usage.InputTokens
		}
		if res.Usage.OutputTokens != nil {
			outRaw = *res.Usage.OutputTokens
		}
		inSeg := inRaw + res.Usage.CacheCreationInputTokens + res.Usage.CacheReadInputTokens
		s.usage.steeredSegmentUsage.InputTokens += inSeg
		s.usage.steeredSegmentUsage.CachedTokens += res.Usage.CacheReadInputTokens
		s.usage.steeredSegmentUsage.OutputTokens += outRaw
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
