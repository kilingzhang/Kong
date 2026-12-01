//go:build !ios && !android

package claude

import (
	"context"
	"fmt"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/transport"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"time"
)

func (s *Session) handleSystemEvent(ev protocol.Event) {
	s.mu.Lock()
	turnID := s.turn.activeTurnID
	nativeID := s.nativeThreadID
	s.mu.Unlock()

	switch e := ev.(type) {
	case protocol.SystemInitEvent:
		s.handleSystemInitFrame(e.Frame)
	case protocol.SystemStatusEvent:
		s.handleSystemStatusFrame(turnID, nativeID, e)
	case protocol.SystemTitleChangedEvent:
		if title := strings.TrimSpace(e.Title); title != "" && s.driver.onSessionTitleChanged != nil {
			s.driver.onSessionTitleChanged(s.sessionID, title)
		}
	case protocol.BackgroundTasksChangedEvent:
		s.handleBackgroundTasksChangedFrame(turnID, nativeID, e.Tasks)
	case protocol.SystemInformationalEvent:
		if e.ShouldEmitWarning() {
			s.emitEvent(agentproto.SessionEvent{
				Type:      "warning",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				Text:      e.EffectiveMessage(),
			})
		}
	case protocol.SystemUIPanesEvent:
		if strings.TrimSpace(e.FocusRequestedID) != "" {
			s.emitEvent(agentproto.SessionEvent{
				Type:      "warning",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				Text:      "Claude requested an interactive terminal UI pane that is not supported in headless mode.",
			})
		}
	case protocol.CompactBoundaryEvent:
		s.handleCompactBoundaryFrame(turnID, nativeID, e.CompactMetadata)
	case protocol.TaskStartedEvent:
		s.handleTaskStartedFrame(turnID, nativeID, e.Frame)
	case protocol.TaskProgressEvent:
		s.handleTaskProgressFrame(turnID, nativeID, e.Frame)
	case protocol.TaskNotificationEvent:
		s.handleTaskNotificationFrame(turnID, nativeID, e.Frame)
	case protocol.APIRetryEvent:
		s.handleAPIRetryFrame(turnID, nativeID, e)
	}
}

func (s *Session) handleSystemInitFrame(sysInit protocol.SystemInitFrame) {
	s.mu.Lock()
	s.mcp.receivedInit = true
	if strings.TrimSpace(sysInit.SessionID) != "" {
		s.nativeThreadID = strings.TrimSpace(sysInit.SessionID)
	}
	if s.model == "" && strings.TrimSpace(sysInit.Model) != "" {
		s.model = strings.TrimSpace(sysInit.Model)
	}
	if pm := strings.TrimSpace(sysInit.PermissionMode); pm != "" {
		s.mcp.openedPermissionMode = pm
		s.mcp.activePermissionMode = pm
	}
	if len(sysInit.Capabilities) > 0 {
		if s.mcp.mcpCapabilities == nil {
			s.mcp.mcpCapabilities = make(map[string]bool, len(sysInit.Capabilities))
		}
		for k, v := range sysInit.Capabilities {
			s.mcp.mcpCapabilities[k] = v
		}
	}
	var connectedMCP []string
	for _, srv := range sysInit.MCPServers {
		if protocol.IsExternalMCPAuthCandidate(srv.Name, srv.Scope) {
			st := strings.ToLower(strings.TrimSpace(srv.Status))
			if st == "connected" && strings.TrimSpace(srv.Name) != "" {
				connectedMCP = append(connectedMCP, strings.TrimSpace(srv.Name))
			}
			if st == "pending" || st == "needs-auth" {
				s.mcp.checkMCPSignIns = true
			}
		}
	}
	turnID := s.turn.activeTurnID
	instID := s.providerInstanceID
	scopeKey := firstNonEmptyString(s.nativeThreadID, s.sessionID)
	s.mu.Unlock()
	if s.driver != nil {
		for _, name := range connectedMCP {
			s.driver.clearMCPAuthAnnounced(instID, scopeKey, name)
		}
	}
	if turnID != "" {
		s.maybeAnnounceAutoFallback(turnID)
	}
}

func (s *Session) handleSystemStatusFrame(turnID, nativeID string, st protocol.SystemStatusEvent) {
	if strings.TrimSpace(st.PermissionMode) != "" {
		s.mu.Lock()
		s.mcp.activePermissionMode = strings.TrimSpace(st.PermissionMode)
		s.mu.Unlock()
	}
	normStatus := ""
	if st.Status != nil {
		normStatus = strings.ToLower(strings.TrimSpace(*st.Status))
	}
	compactRes := ""
	hasCompactRes := st.CompactResult != nil
	if st.CompactResult != nil {
		compactRes = strings.ToLower(strings.TrimSpace(*st.CompactResult))
	}
	if normStatus == "requesting" {
		if turnID == "" {
			turnID, nativeID = s.ensureAutonomousTurn()
		}
		s.mu.Lock()
		s.armUnansweredTimerLocked(s.turn.activeTurnID)
		if s.usage.stepStartedAt.IsZero() {
			s.usage.stepStartedAt = time.Now()
			s.usage.stepMeasured = false
		}
		s.mu.Unlock()
		return
	}
	if normStatus == "compacting" {
		s.mu.Lock()
		if s.stream.compactionItemID != "" {
			s.mu.Unlock()
			return
		}
		s.stream.itemSeq++
		itemID := fmt.Sprintf("%s-compaction-%d", turnID, s.stream.itemSeq)
		s.stream.compactionItemID = itemID
		if s.usage.attachmentBudget != nil {
			s.usage.attachmentBudget.BeginCompaction()
		}
		s.mu.Unlock()
		s.emitEvent(agentproto.SessionEvent{
			Type:      "item_started",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    itemID,
			Status:    "running",
			Item: &agentproto.TurnItem{
				ID:          itemID,
				Kind:        "compaction",
				Status:      "running",
				StartedAtMs: time.Now().UnixMilli(),
			},
		})
		return
	}
	if hasCompactRes || (normStatus == "" && strings.TrimSpace(st.PermissionMode) == "") {
		s.mu.Lock()
		itemID := s.stream.compactionItemID
		wasUserInterrupted := s.turn.userInterrupted
		if itemID != "" {
			s.stream.compactionItemID = ""
			if compactRes != "success" && s.usage.attachmentBudget != nil {
				s.usage.attachmentBudget.CancelCompaction()
			}
		}
		s.mu.Unlock()
		if itemID != "" {
			errTxt := strings.TrimSpace(st.CompactError)
			finalStatus := st.ResolveCompactionFinalStatus(wasUserInterrupted)
			s.emitEvent(agentproto.SessionEvent{
				Type:      "item_completed",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				ItemID:    itemID,
				Status:    finalStatus,
				Error:     errTxt,
				Item: &agentproto.TurnItem{
					ID:     itemID,
					Kind:   "compaction",
					Text:   errTxt,
					Status: finalStatus,
				},
			})
		}
	}
}

func (s *Session) handleBackgroundTasksChangedFrame(turnID, nativeID string, tasks []protocol.BackgroundTaskInfo) {
	s.mu.Lock()
	prevBgCount := s.runningBackgroundTaskCountLocked()
	nextBg := make(map[string]string, len(tasks))
	nextMonitors := make(map[string]bool)
	nextWakeups := make(map[string]bool)
	for _, t := range tasks {
		id := t.EffectiveID()
		if id == "" {
			continue
		}
		nextBg[id] = t.EffectiveDescription()
		if t.IsMonitor() {
			nextMonitors[id] = true
		}
		if t.IsWakeup() {
			nextWakeups[id] = true
		}
	}
	s.tasks.activeBgTasks = nextBg
	s.tasks.monitorTasks = nextMonitors
	s.tasks.scheduledWakeups = nextWakeups
	now := time.Now()
	for tid := range nextBg {
		s.recordBgTaskStartedLocked(tid, now)
	}
	s.pruneBgTaskTimestampsLocked()
	var closedWaiters []chan struct{}
	for tid, waiter := range s.tasks.stopTaskWaiters {
		if _, stillRunning := nextBg[tid]; !stillRunning {
			delete(s.tasks.stopTaskWaiters, tid)
			if waiter != nil {
				closedWaiters = append(closedWaiters, waiter)
			}
		}
	}
	nextBgCount := s.runningBackgroundTaskCountLocked()
	if nextBgCount > 0 || len(closedWaiters) > 0 {
		s.clearPendingWakeupLocked()
	} else if prevBgCount > 0 && s.turn.activeTurnID == "" {
		s.armPendingWakeupLocked()
	}
	if s.turn.activeTurnID == "" {
		s.rearmBgWatchdogLocked(now)
	}
	wakeupPending := nextBgCount == 0 && s.turn.activeTurnID == "" && s.hasPendingWakeupLocked(now)
	s.mu.Unlock()
	for _, waiter := range closedWaiters {
		close(waiter)
	}
	if nextBgCount != prevBgCount {
		s.emitEvent(agentproto.SessionEvent{
			Type:                    "background_tasks_changed",
			SessionID:               s.sessionID,
			ThreadID:                nativeID,
			TurnID:                  turnID,
			BackgroundTaskCount:     nextBgCount,
			BackgroundWakeupPending: wakeupPending,
		})
	}
}

func (s *Session) handleCompactBoundaryFrame(turnID, nativeID string, cb *protocol.CompactBoundaryMetadata) {
	s.mu.Lock()
	itemID := s.stream.compactionItemID
	if itemID == "" {
		s.stream.itemSeq++
		itemID = fmt.Sprintf("%s-compaction-%d", turnID, s.stream.itemSeq)
	}
	s.stream.compactionItemID = ""
	s.usage.curMsgID = ""
	s.usage.curMsgStepCounted = false
	s.usage.curMsgUsage = nil
	s.usage.lastStepUsage = nil
	s.usage.stepStartedAt = time.Time{}
	s.usage.stepMeasured = false
	if !cb.IsPartial() && s.usage.attachmentBudget != nil {
		s.usage.attachmentBudget.OnFullCompaction()
	}
	if cb != nil && cb.PostTokens > 0 {
		s.usage.compactionTokens = cb.PostTokens
		s.usage.hasCompactionTokens = true
	}
	cum := s.usage.cumUsage
	ctxWin := s.resolveContextWindowLocked(nil)
	s.mu.Unlock()

	item := &agentproto.TurnItem{ID: itemID, Kind: "compaction", Status: "completed"}
	if cb != nil {
		item.CompactedFromTokens = cb.PreTokens
		item.CompactedToTokens = cb.PostTokens
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    itemID,
		Status:    "completed",
		Item:      item,
	})
	if cb != nil && cb.PostTokens > 0 {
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
				LastTurnTotalTokens:   cb.PostTokens,
				ModelContextWindow:    ctxWin,
			},
		})
	}
	s.emitStep(agentsvc.StepEvent{TurnID: turnID, ItemID: itemID, Kind: agentsvc.StepKindCompaction})
}

func (s *Session) handleTaskStartedFrame(turnID, nativeID string, ts protocol.TaskStartedFrame) {
	taskID := strings.TrimSpace(ts.TaskID)
	if taskID == "" {
		return
	}
	toolUseID := strings.TrimSpace(ts.ToolUseID)
	taskType := strings.ToLower(strings.TrimSpace(ts.TaskType))
	effToolUseID, isForkedSkill := protocol.DetectForkedSkillToolUseID(taskType, toolUseID, ts.Description, ts.SpawnDepth)
	isSubagentTask := taskType == "local_agent" || taskType == "subagent" || taskType == "agent" || taskType == "local_workflow"
	isMonitorTask := taskType == "monitor" || strings.Contains(taskType, "monitor")
	isSleepTimerTask := ts.IsBackgrounded && (taskType == "local_bash" || taskType == "command" || taskType == "bash") && protocol.IsSleepTimerCommand(ts.Description)
	isWakeupTask := taskType == "schedule_wakeup" || strings.Contains(taskType, "wakeup") || isSleepTimerTask

	s.mu.Lock()
	prevBgCount := s.runningBackgroundTaskCountLocked()
	if ts.IsBackgrounded || isMonitorTask || isWakeupTask {
		if s.tasks.activeBgTasks == nil {
			s.tasks.activeBgTasks = make(map[string]string)
		}
		s.tasks.activeBgTasks[taskID] = strings.TrimSpace(ts.Description)
		s.recordBgTaskStartedLocked(taskID, time.Now())
		if isMonitorTask {
			if s.tasks.monitorTasks == nil {
				s.tasks.monitorTasks = make(map[string]bool)
			}
			s.tasks.monitorTasks[taskID] = true
		}
		if isWakeupTask {
			if s.tasks.scheduledWakeups == nil {
				s.tasks.scheduledWakeups = make(map[string]bool)
			}
			s.tasks.scheduledWakeups[taskID] = true
		}
		if s.turn.activeTurnID == "" {
			s.rearmBgWatchdogLocked(time.Now())
		}
	} else {
		if s.tasks.foregroundTasks == nil {
			s.tasks.foregroundTasks = make(map[string]bool)
		}
		s.tasks.foregroundTasks[taskID] = true
	}
	if isSubagentTask {
		s.tasks.turnHasSubagents = true
		if effToolUseID != "" {
			if s.tasks.inFlightSubagents == nil {
				s.tasks.inFlightSubagents = make(map[string]string)
			}
			s.tasks.inFlightSubagents[taskID] = effToolUseID
		}
	}
	if effToolUseID != "" {
		if s.tasks.toolUseToTaskID == nil {
			s.tasks.toolUseToTaskID = make(map[string]string)
		}
		s.tasks.toolUseToTaskID[effToolUseID] = taskID
	}
	nextBgCount := s.runningBackgroundTaskCountLocked()
	s.mu.Unlock()

	if isSubagentTask {
		s.registerClaudeSubagentStart(turnID, nativeID, effToolUseID, isForkedSkill, ts)
	}
	if nextBgCount != prevBgCount {
		s.emitEvent(agentproto.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			TurnID:              turnID,
			BackgroundTaskCount: nextBgCount,
		})
	}
	isForegroundLocalBash := taskType == "local_bash" && !ts.IsBackgrounded
	if !isSubagentTask && isForegroundLocalBash && effToolUseID != "" {
		s.startForegroundBashTaskTail(turnID, taskID, effToolUseID, strings.TrimSpace(ts.SessionID))
	}
}

func (s *Session) startForegroundBashTaskTail(turnID, taskID, toolUseID, rawSessionID string) {
	s.mu.Lock()
	procEnv := s.procState.procEnv
	sessNative := firstNonEmptyString(rawSessionID, s.nativeThreadID)
	if s.tasks.taskTails == nil {
		s.tasks.taskTails = make(map[string]*activeTaskTail)
	}
	if _, exists := s.tasks.taskTails[toolUseID]; exists {
		s.mu.Unlock()
		return
	}
	tailCtx, tailCancel := context.WithCancel(context.Background())
	tail := &activeTaskTail{cancel: tailCancel, done: make(chan struct{})}
	s.tasks.taskTails[toolUseID] = tail
	if taskID != "" {
		s.tasks.taskTails["task:"+taskID] = tail
	}
	s.mu.Unlock()

	root := transport.TaskOutputRoot(procEnv, s.cwd)
	if root != "" && sessNative != "" {
		go func() {
			defer close(tail.done)
			transport.TailTaskOutput(tailCtx, root, sessNative, taskID, func(chunk string) {
				s.emitEvent(agentproto.SessionEvent{
					Type:      "command_output_delta",
					SessionID: s.sessionID,
					ThreadID:  sessNative,
					TurnID:    turnID,
					ItemID:    toolUseID,
					Delta:     chunk,
				})
			})
		}()
	} else {
		tailCancel()
		close(tail.done)
	}
}

func (s *Session) handleTaskProgressFrame(turnID, nativeID string, tp protocol.TaskProgressFrame) {
	s.noteBgTaskActivity(tp.TaskID, time.Now())
	effTurn, handled := s.onClaudeTaskProgressSubagent(tp, nativeID, turnID)
	if handled {
		return
	}
	itemID := firstNonEmptyString(strings.TrimSpace(tp.ToolUseID), strings.TrimSpace(tp.TaskID))
	if itemID != "" && strings.TrimSpace(tp.Description) != "" {
		s.emitEvent(agentproto.SessionEvent{
			Type:      "command_output_delta",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    effTurn,
			ItemID:    itemID,
			Delta:     strings.TrimSpace(tp.Description) + "\n",
		})
	}
}

func (s *Session) handleTaskNotificationFrame(turnID, nativeID string, tn protocol.TaskNotificationFrame) {
	s.stopTaskTail(strings.TrimSpace(tn.ToolUseID))
	tid := strings.TrimSpace(tn.TaskID)
	if tid == "" {
		return
	}
	s.stopTaskTail("task:" + tid)
	effTurn := s.onClaudeTaskNotificationSubagent(claudeTaskNotificationInput{
		TaskID:         tid,
		ToolUseID:      tn.ToolUseID,
		RawStatus:      tn.Status,
		Summary:        tn.Summary,
		OutputFile:     tn.OutputFile,
		NativeID:       nativeID,
		FallbackTurnID: turnID,
		Usage:          tn.Usage,
	})
	s.mu.Lock()
	prevBgCount := s.runningBackgroundTaskCountLocked()
	delete(s.tasks.inFlightSubagents, tid)
	if toolID := strings.TrimSpace(tn.ToolUseID); toolID != "" {
		delete(s.tasks.toolUseToTaskID, toolID)
	}
	for tuID, mappedTaskID := range s.tasks.toolUseToTaskID {
		if mappedTaskID == tid {
			delete(s.tasks.toolUseToTaskID, tuID)
		}
	}
	delete(s.tasks.activeBgTasks, tid)
	delete(s.tasks.foregroundTasks, tid)
	delete(s.tasks.monitorTasks, tid)
	delete(s.tasks.scheduledWakeups, tid)
	s.pruneBgTaskTimestampsLocked()
	waiter := s.tasks.stopTaskWaiters[tid]
	delete(s.tasks.stopTaskWaiters, tid)
	nextBgCount := s.runningBackgroundTaskCountLocked()
	wasStopped := waiter != nil || protocol.IsStoppedTaskNotificationStatus(tn.Status)
	if nextBgCount > 0 || wasStopped {
		s.clearPendingWakeupLocked()
	} else if prevBgCount > 0 && s.turn.activeTurnID == "" {
		s.armPendingWakeupLocked()
	}
	if s.turn.activeTurnID == "" {
		s.rearmBgWatchdogLocked(time.Now())
	}
	wakeupPending := nextBgCount == 0 && s.turn.activeTurnID == "" && s.hasPendingWakeupLocked(time.Now())
	s.mu.Unlock()
	if waiter != nil {
		close(waiter)
	}
	if nextBgCount != prevBgCount {
		s.emitEvent(agentproto.SessionEvent{
			Type:                    "background_tasks_changed",
			SessionID:               s.sessionID,
			ThreadID:                nativeID,
			TurnID:                  effTurn,
			BackgroundTaskCount:     nextBgCount,
			BackgroundWakeupPending: wakeupPending,
		})
	}
}

func (s *Session) handleAPIRetryFrame(turnID, nativeID string, ar protocol.APIRetryEvent) {
	msg := ar.EffectiveMessage()
	maxAtt := ar.EffectiveMaxAttempts()
	s.mu.Lock()
	if s.turn.activeTurnID != "" && s.turn.retryBudgetTimer == nil {
		expectedTurn := s.turn.activeTurnID
		capturedErr := firstNonEmptyString(msg, "Claude API retry budget (10m) exhausted.")
		s.turn.retryBudgetTimer = time.AfterFunc(protocol.DefaultRetryBudgetTimeout, func() {
			s.mu.Lock()
			if s.turn.activeTurnID != expectedTurn {
				s.mu.Unlock()
				return
			}
			s.turn.retryBudgetErr = capturedErr
			proc := s.proc
			s.turn.retryBudgetTimer = nil
			s.mu.Unlock()
			if proc != nil {
				intrCtx, cancel := context.WithTimeout(context.Background(), protocol.DefaultInterruptGrace)
				_ = proc.Interrupt(intrCtx)
				cancel()
				_ = proc.Close()
			}
		})
	}
	s.mu.Unlock()
	if msg != "" {
		s.emitEvent(agentproto.SessionEvent{
			Type:             "error",
			SessionID:        s.sessionID,
			ThreadID:         nativeID,
			TurnID:           turnID,
			Error:            msg,
			WillRetry:        true,
			RetryAttempt:     ar.Attempt,
			RetryMaxAttempts: maxAtt,
			RetryDelayMs:     ar.RetryDelayMs,
		})
	}
}
