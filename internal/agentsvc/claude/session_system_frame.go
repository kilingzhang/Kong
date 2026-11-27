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

func (s *Session) handleSystemFrame(subtype string, line []byte) {
	s.mu.Lock()
	turnID := s.turn.activeTurnID
	nativeID := s.nativeThreadID
	s.mu.Unlock()

	switch subtype {
	case "init":
		s.handleSystemInitFrame(line)
	case "status":
		s.handleSystemStatusFrame(turnID, nativeID, line)
	case "conversation_reset":
		s.handleConversationReset()
	case "session_title_changed":
		s.handleSystemTitleChangedFrame(line)
	case "background_tasks_changed":
		s.handleBackgroundTasksChangedFrame(turnID, nativeID, line)
	case "informational", "model_refusal_fallback":
		s.handleSystemInformationalFrame(turnID, nativeID, line)
	case "ui_panes":
		s.handleSystemUIPanesFrame(turnID, nativeID, line)
	case "compact_boundary":
		s.handleCompactBoundaryFrame(turnID, nativeID, line)
	case "task_started":
		s.handleTaskStartedFrame(turnID, nativeID, line)
	case "task_progress":
		s.handleTaskProgressFrame(turnID, nativeID, line)
	case "task_notification":
		s.handleTaskNotificationFrame(turnID, nativeID, line)
	case "api_retry":
		s.handleAPIRetryFrame(turnID, nativeID, line)
	}
}

func (s *Session) handleSystemInitFrame(line []byte) {
	var sysInit struct {
		SessionID      string          `json:"session_id"`
		Model          string          `json:"model"`
		PermissionMode string          `json:"permissionMode"`
		Capabilities   map[string]bool `json:"capabilities"`
		MCPServers     []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Scope  string `json:"scope"`
		} `json:"mcp_servers"`
	}
	if json.Unmarshal(line, &sysInit) != nil {
		return
	}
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
		if isClaudeExternalAuthCandidate(srv.Name, srv.Scope) {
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
	scopeKey := s.nativeThreadID
	if scopeKey == "" {
		scopeKey = s.sessionID
	}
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

func (s *Session) handleSystemStatusFrame(turnID, nativeID string, line []byte) {
	var st struct {
		Status         *string `json:"status"`
		CompactResult  *string `json:"compact_result"`
		CompactError   string  `json:"compact_error"`
		PermissionMode string  `json:"permissionMode"`
	}
	if json.Unmarshal(line, &st) != nil {
		return
	}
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
		nowMs := time.Now().UnixMilli()
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "item_started",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    itemID,
			Status:    "running",
			Item: &agentsvc.TurnItem{
				ID:          itemID,
				Kind:        "compaction",
				Status:      "running",
				StartedAtMs: nowMs,
			},
		})
		return
	}
	// Match T3 Code ClaudeAdapterV2:11468-11469: only finalize compaction on explicit compact_result
	// OR status==null when permissionMode is NOT set (prevents permissionMode status frames from
	// spuriously failing an active compaction!).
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
			finalStatus := resolveCompactionFinalStatus(compactRes, wasUserInterrupted, errTxt)
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "item_completed",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				ItemID:    itemID,
				Status:    finalStatus,
				Error:     errTxt,
				Item: &agentsvc.TurnItem{
					ID:     itemID,
					Kind:   "compaction",
					Text:   errTxt,
					Status: finalStatus,
				},
			})
		}
	}
}

func resolveCompactionFinalStatus(compactRes string, wasUserInterrupted bool, errTxt string) string {
	if compactRes == "failed" {
		if wasUserInterrupted {
			return "interrupted"
		}
		return "failed"
	}
	if compactRes != "success" {
		if wasUserInterrupted || errTxt == "" {
			return "interrupted"
		}
		return "failed"
	}
	return "completed"
}

func (s *Session) handleSystemTitleChangedFrame(line []byte) {
	var tc struct {
		Title string `json:"title"`
	}
	if json.Unmarshal(line, &tc) == nil && strings.TrimSpace(tc.Title) != "" {
		if s.driver.onSessionTitleChanged != nil {
			s.driver.onSessionTitleChanged(s.sessionID, strings.TrimSpace(tc.Title))
		}
	}
}

func (s *Session) handleBackgroundTasksChangedFrame(turnID, nativeID string, line []byte) {
	var btc struct {
		Tasks []struct {
			TaskID      string `json:"task_id"`
			ID          string `json:"id"`
			TaskType    string `json:"task_type"`
			Type        string `json:"type"`
			Description string `json:"description"`
			Command     string `json:"command"`
		} `json:"tasks"`
	}
	if json.Unmarshal(line, &btc) != nil {
		return
	}
	s.mu.Lock()
	prevBgCount := s.runningBackgroundTaskCountLocked()
	nextBg := make(map[string]string, len(btc.Tasks))
	nextMonitors := make(map[string]bool)
	nextWakeups := make(map[string]bool)
	for _, t := range btc.Tasks {
		id := strings.TrimSpace(t.TaskID)
		if id == "" {
			id = strings.TrimSpace(t.ID)
		}
		if id == "" {
			continue
		}
		desc := strings.TrimSpace(t.Description)
		if desc == "" {
			desc = strings.TrimSpace(t.Command)
		}
		nextBg[id] = desc
		tt := strings.ToLower(strings.TrimSpace(t.TaskType))
		if tt == "" {
			tt = strings.ToLower(strings.TrimSpace(t.Type))
		}
		if strings.Contains(tt, "monitor") {
			nextMonitors[id] = true
		}
		if strings.Contains(tt, "wakeup") || strings.Contains(tt, "schedule") {
			nextWakeups[id] = true
		}
	}
	s.tasks.activeBgTasks = nextBg
	s.tasks.monitorTasks = nextMonitors
	s.tasks.scheduledWakeups = nextWakeups
	nextBgCount := s.runningBackgroundTaskCountLocked()
	s.mu.Unlock()
	if nextBgCount != prevBgCount {
		s.emitEvent(agentsvc.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			TurnID:              turnID,
			BackgroundTaskCount: nextBgCount,
		})
	}
}

func (s *Session) handleSystemInformationalFrame(turnID, nativeID string, line []byte) {
	var info struct {
		Message             string `json:"message"`
		Text                string `json:"text"`
		PreventContinuation bool   `json:"prevent_continuation"`
	}
	if json.Unmarshal(line, &info) != nil {
		return
	}
	msg := strings.TrimSpace(info.Message)
	if msg == "" {
		msg = strings.TrimSpace(info.Text)
	}
	// Suppress passive `Stop says:` hook messages unless prevent_continuation is true (T3 Code:11613-11661).
	if msg != "" && (info.PreventContinuation || !strings.HasPrefix(msg, "Stop says:")) {
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "warning",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			Text:      msg,
		})
	}
}

func (s *Session) handleSystemUIPanesFrame(turnID, nativeID string, line []byte) {
	var panes struct {
		FocusRequestedID string `json:"focus_requested_id"`
	}
	if json.Unmarshal(line, &panes) == nil && strings.TrimSpace(panes.FocusRequestedID) != "" {
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "warning",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			Text:      "Claude requested an interactive terminal UI pane that is not supported in headless mode.",
		})
	}
}

func (s *Session) handleCompactBoundaryFrame(turnID, nativeID string, line []byte) {
	var cb struct {
		CompactMetadata *struct {
			PreTokens         int64           `json:"pre_tokens"`
			PostTokens        int64           `json:"post_tokens"`
			PreservedSegment  json.RawMessage `json:"preserved_segment,omitempty"`
			PreservedMessages json.RawMessage `json:"preserved_messages,omitempty"`
		} `json:"compact_metadata"`
	}
	_ = json.Unmarshal(line, &cb)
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
	isPartial := cb.CompactMetadata != nil && (len(bytes.TrimSpace(cb.CompactMetadata.PreservedSegment)) > 0 || len(bytes.TrimSpace(cb.CompactMetadata.PreservedMessages)) > 0)
	if !isPartial && s.usage.attachmentBudget != nil {
		s.usage.attachmentBudget.OnFullCompaction()
	}
	if cb.CompactMetadata != nil && cb.CompactMetadata.PostTokens > 0 {
		s.usage.compactionTokens = cb.CompactMetadata.PostTokens
		s.usage.hasCompactionTokens = true
	}
	cum := s.usage.cumUsage
	ctxWin := s.resolveContextWindowLocked(nil)
	s.mu.Unlock()
	item := &agentsvc.TurnItem{
		ID:     itemID,
		Kind:   "compaction",
		Status: "completed",
	}
	if cb.CompactMetadata != nil {
		item.CompactedFromTokens = cb.CompactMetadata.PreTokens
		item.CompactedToTokens = cb.CompactMetadata.PostTokens
	}
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    itemID,
		Status:    "completed",
		Item:      item,
	})
	if cb.CompactMetadata != nil && cb.CompactMetadata.PostTokens > 0 {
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
				LastTurnTotalTokens:   cb.CompactMetadata.PostTokens,
				ModelContextWindow:    ctxWin,
			},
		})
	}
	s.emitStep(agentsvc.StepEvent{
		TurnID: turnID,
		ItemID: itemID,
		Kind:   agentsvc.StepKindCompaction,
	})
}

func (s *Session) handleTaskStartedFrame(turnID, nativeID string, line []byte) {
	var ts taskStartedFramePayload
	if json.Unmarshal(line, &ts) != nil {
		return
	}
	taskID := strings.TrimSpace(ts.TaskID)
	toolUseID := strings.TrimSpace(ts.ToolUseID)
	taskType := strings.ToLower(strings.TrimSpace(ts.TaskType))
	if taskID == "" {
		return
	}
	effToolUseID, isForkedSkill := detectForkedSkillToolUseID(taskType, toolUseID, ts.Description, ts.SpawnDepth)
	isSubagentTask := taskType == "local_agent" || taskType == "subagent" || taskType == "agent" || taskType == "local_workflow"
	isMonitorTask := taskType == "monitor" || strings.Contains(taskType, "monitor")
	isWakeupTask := taskType == "schedule_wakeup" || strings.Contains(taskType, "wakeup")

	s.mu.Lock()
	prevBgCount := s.runningBackgroundTaskCountLocked()
	// CRITICAL: Only record genuinely backgrounded tasks (or monitors/wakeups) in activeBgTasks so
	// foreground `local_bash` commands NEVER leak permanently when they finish via tool_result without task_notification!
	if ts.IsBackgrounded || isMonitorTask || isWakeupTask {
		if s.tasks.activeBgTasks == nil {
			s.tasks.activeBgTasks = make(map[string]string)
		}
		s.tasks.activeBgTasks[taskID] = strings.TrimSpace(ts.Description)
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
		s.emitEvent(agentsvc.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			TurnID:              turnID,
			BackgroundTaskCount: nextBgCount,
		})
	}
	isForegroundLocalBash := taskType == "local_bash" && !ts.IsBackgrounded
	if isSubagentTask || !isForegroundLocalBash || effToolUseID == "" {
		return
	}
	s.startForegroundBashTaskTail(turnID, taskID, effToolUseID, strings.TrimSpace(ts.SessionID))
}

func (s *Session) startForegroundBashTaskTail(turnID, taskID, toolUseID, rawSessionID string) {
	s.mu.Lock()
	procEnv := s.procState.procEnv
	sessNative := rawSessionID
	if sessNative == "" {
		sessNative = s.nativeThreadID
	}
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

	root := TaskOutputRoot(procEnv, s.cwd)
	if root != "" && sessNative != "" {
		go func() {
			defer close(tail.done)
			TailTaskOutput(tailCtx, root, sessNative, taskID, func(chunk string) {
				s.emitEvent(agentsvc.SessionEvent{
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

func (s *Session) handleTaskProgressFrame(turnID, nativeID string, line []byte) {
	var tp struct {
		TaskID           string                  `json:"task_id"`
		ToolUseID        string                  `json:"tool_use_id"`
		Description      string                  `json:"description"`
		WorkflowProgress []WorkflowProgressEntry `json:"workflow_progress"`
	}
	if json.Unmarshal(line, &tp) != nil {
		return
	}
	effTurn := s.onClaudeTaskProgressSubagent(tp.TaskID, tp.ToolUseID, tp.Description, turnID)
	itemID := strings.TrimSpace(tp.ToolUseID)
	if itemID == "" {
		itemID = strings.TrimSpace(tp.TaskID)
	}
	if itemID != "" && len(tp.WorkflowProgress) > 0 {
		s.mu.Lock()
		if s.tasks.workflowStates == nil {
			s.tasks.workflowStates = make(map[string]*WorkflowProgressState)
		}
		st := s.tasks.workflowStates[itemID]
		if st == nil {
			st = &WorkflowProgressState{}
			s.tasks.workflowStates[itemID] = st
		}
		delta := MergeWorkflowProgress(st, tp.WorkflowProgress)
		s.mu.Unlock()
		if delta != "" {
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "command_output_delta",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    effTurn,
				ItemID:    itemID,
				Delta:     delta,
			})
		}
	} else if itemID != "" && strings.TrimSpace(tp.Description) != "" {
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "command_output_delta",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    effTurn,
			ItemID:    itemID,
			Delta:     strings.TrimSpace(tp.Description) + "\n",
		})
	}
}

func (s *Session) handleTaskNotificationFrame(turnID, nativeID string, line []byte) {
	var tn struct {
		TaskID     string `json:"task_id"`
		ToolUseID  string `json:"tool_use_id"`
		Status     string `json:"status"`
		Summary    string `json:"summary"`
		OutputFile string `json:"output_file"`
	}
	if json.Unmarshal(line, &tn) != nil {
		return
	}
	s.stopTaskTail(strings.TrimSpace(tn.ToolUseID))
	tid := strings.TrimSpace(tn.TaskID)
	if tid == "" {
		return
	}
	s.stopTaskTail("task:" + tid)
	effTurn := s.onClaudeTaskNotificationSubagent(tid, tn.ToolUseID, tn.Status, tn.Summary, tn.OutputFile, nativeID, turnID)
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
	waiter := s.tasks.stopTaskWaiters[tid]
	delete(s.tasks.stopTaskWaiters, tid)
	nextBgCount := s.runningBackgroundTaskCountLocked()
	s.mu.Unlock()
	if waiter != nil {
		close(waiter)
	}
	if nextBgCount != prevBgCount {
		s.emitEvent(agentsvc.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			TurnID:              effTurn,
			BackgroundTaskCount: nextBgCount,
		})
	}
}

func (s *Session) handleAPIRetryFrame(turnID, nativeID string, line []byte) {
	var ar struct {
		Error        string `json:"error"`
		Message      string `json:"message"`
		Attempt      int    `json:"attempt"`
		MaxAttempts  int    `json:"max_attempts"`
		MaxRetries   int    `json:"max_retries"`
		RetryDelayMs int64  `json:"retry_delay_ms"`
	}
	if json.Unmarshal(line, &ar) != nil {
		return
	}
	msg := strings.TrimSpace(ar.Message)
	if msg == "" {
		msg = strings.TrimSpace(ar.Error)
	}
	maxAtt := ar.MaxAttempts
	if maxAtt == 0 {
		maxAtt = ar.MaxRetries
	}
	s.mu.Lock()
	if s.turn.activeTurnID != "" && s.turn.retryBudgetTimer == nil {
		expectedTurn := s.turn.activeTurnID
		capturedErr := msg
		if capturedErr == "" {
			capturedErr = "Claude API retry budget (10m) exhausted."
		}
		s.turn.retryBudgetTimer = time.AfterFunc(DefaultRetryBudgetTimeout, func() {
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
				intrCtx, cancel := context.WithTimeout(context.Background(), DefaultInterruptGrace)
				_, _ = proc.sendControlRequest(intrCtx, map[string]any{"subtype": ControlSubtypeInterrupt})
				cancel()
				_ = proc.Close()
			}
		})
	}
	s.mu.Unlock()
	if msg != "" {
		s.emitEvent(agentsvc.SessionEvent{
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

func (s *Session) handleInboundControlRequest(env controlRequestEnvelope) {
	s.mu.Lock()
	proc := s.proc
	turnID := s.turn.activeTurnID
	s.mu.Unlock()
	if proc == nil {
		return
	}

	var reqHead struct {
		Subtype string `json:"subtype"`
	}
	if json.Unmarshal(env.Request, &reqHead) != nil {
		_ = proc.sendControlResponse(env.RequestID, nil, "invalid control_request payload")
		return
	}

	reqCtx, reqCancel := context.WithCancel(proc.reqCtx)
	if env.RequestID != "" {
		s.mu.Lock()
		if s.turn.pendingCancelMap == nil {
			s.turn.pendingCancelMap = make(map[string]context.CancelFunc)
		}
		s.turn.pendingCancelMap[env.RequestID] = reqCancel
		s.mu.Unlock()
		defer func() {
			reqCancel()
			s.mu.Lock()
			delete(s.turn.pendingCancelMap, env.RequestID)
			s.mu.Unlock()
		}()
	} else {
		defer reqCancel()
	}

	switch reqHead.Subtype {
	case ControlSubtypeCanUseTool:
		var payload canUseToolPayload
		if err := json.Unmarshal(env.Request, &payload); err != nil {
			_ = proc.sendControlResponse(env.RequestID, nil, err.Error())
			return
		}
		resp := s.evaluateCanUseTool(reqCtx, turnID, payload)
		_ = proc.sendControlResponse(env.RequestID, resp, "")

	case ControlSubtypeMCPElicitation, "mcp_elicitation":
		resp := s.evaluateMCPElicitation(reqCtx, turnID, env.RequestID, env.Request)
		_ = proc.sendControlResponse(env.RequestID, resp, "")

	case ControlSubtypeUserDialog, "user_dialog":
		resp, errMsg := s.evaluateUserDialog(reqCtx, turnID, env.RequestID, env.Request)
		_ = proc.sendControlResponse(env.RequestID, resp, errMsg)

	default:
		// Hook / Stop / unknown control callbacks default to continue cleanly.
		_ = proc.sendControlResponse(env.RequestID, map[string]any{"continue": true}, "")
	}
}

func formatCommaInt64(n int64) string {
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		return s
	}
	var out strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		out.WriteString(s[:rem])
		if len(s) > rem {
			out.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			out.WriteByte(',')
		}
		out.WriteString(s[i : i+3])
	}
	return out.String()
}

func formatSessionAgeMinutes(mins int) string {
	if mins >= 60 {
		h := mins / 60
		m := mins % 60
		if m > 0 {
			return fmt.Sprintf("%dh %dm", h, m)
		}
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dm", mins)
}
