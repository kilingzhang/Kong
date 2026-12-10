//go:build !ios && !android

package claude

import (
	"context"
	"fmt"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/settings"
	"github.com/kilingzhang/claude-sdk-go/transport"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"sync"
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
	case protocol.ScheduledTaskFireEvent:
		s.handleClaudeScheduledTaskFire(e)
	case protocol.APIRetryEvent:
		s.handleAPIRetryFrame(turnID, nativeID, e)
	}
}

func (s *Session) handleSystemInitFrame(sysInit protocol.SystemInitFrame) {
	var clearLedgerNativeID string
	s.mu.Lock()
	s.mcp.receivedInit = true
	s.mcp.openedNativeThread = true
	if strings.TrimSpace(sysInit.SessionID) != "" {
		s.nativeThreadID = strings.TrimSpace(sysInit.SessionID)
	}
	if ver := strings.TrimSpace(sysInit.ClaudeCodeVersion); ver != "" {
		s.procState.startedClaudeVersion = ver
	}
	if s.procState.resumedProcess && !protocol.ShouldRestoreModelLedgerOnResume(s.procState.startedClaudeVersion) {
		s.usage.modelLedger = make(protocol.ModelLedger)
		clearLedgerNativeID = s.nativeThreadID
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
	scopeKey := agentsvc.FirstNonEmptyString(s.nativeThreadID, s.sessionID)
	s.mu.Unlock()
	if s.driver != nil {
		for _, name := range connectedMCP {
			s.driver.clearMCPAuthAnnounced(instID, scopeKey, name)
		}
	}
	if clearLedgerNativeID != "" && s.driver != nil {
		s.driver.storeModelLedger(clearLedgerNativeID, nil)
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
		s.noteSubagentOwnedTaskLocked(id, t.ParentTaskID, false)
		if t.IsMonitor() {
			nextMonitors[id] = true
		}
		if t.IsWakeup() {
			nextWakeups[id] = true
		}
	}
	// A subagent-owned task that leaves the level had its notice delivered to that
	// subagent, so only a main-thread task leaving the level is wake evidence.
	endedRootTask := false
	for tid := range s.tasks.activeBgTasks {
		if _, stillRunning := nextBg[tid]; stillRunning || s.tasks.subagentOwnedTasks[tid] {
			continue
		}
		endedRootTask = true
	}
	for tid := range s.tasks.subagentOwnedTasks {
		if _, live := nextBg[tid]; !live {
			delete(s.tasks.subagentOwnedTasks, tid)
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
	} else if prevBgCount > 0 && s.turn.activeTurnID == "" && endedRootTask {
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
				LastTurnTotalTokens:   cb.PostTokens,
				ModelContextWindow:    ctxWin,
			},
		})
	}
	s.emitStep(agentsvc.StepEvent{TurnID: turnID, ItemID: itemID, Kind: agentsvc.StepKindCompaction})
}

func isChecklistClaudeTool(toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "todowrite", "taskcreate", "taskupdate", "tasklist":
		return true
	}
	return false
}

type claudeBashTailTarget struct {
	sessionID      string
	turnID         string
	toolUseID      string
	subagentTaskID string
}

// findClaudeBashTailTargetLocked locates an open command tool call in either the
// main session's inFlightTools or an active subagent's child transcript projector.
func (s *Session) findClaudeBashTailTargetLocked(toolUseID string) claudeBashTailTarget {
	tuID := strings.TrimSpace(toolUseID)
	if tuID == "" {
		return claudeBashTailTarget{}
	}
	if meta, ok := s.tasks.inFlightTools[tuID]; ok && meta.ItemKind == "command" && !isChecklistClaudeTool(meta.ToolName) {
		return claudeBashTailTarget{
			sessionID: s.sessionID,
			turnID:    s.turn.activeTurnID,
			toolUseID: tuID,
		}
	}
	for _, sub := range s.tasks.subagents {
		if sub == nil || agentproto.IsSubagentSettledStatus(sub.status) || sub.projector == nil {
			continue
		}
		childID := strings.TrimSpace(sub.childSessionID)
		if childID == "" || !sub.projector.openToolIDs[tuID] {
			continue
		}
		if idx, ok := sub.projector.itemIdx[tuID]; ok && idx >= 0 && idx < len(sub.projector.items) && sub.projector.items[idx].Kind == "command" {
			return claudeBashTailTarget{
				sessionID:      childID,
				turnID:         "sub-turn-" + sub.taskID,
				toolUseID:      tuID,
				subagentTaskID: sub.taskID,
			}
		}
	}
	return claudeBashTailTarget{}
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

	s.mu.Lock()
	prevBgCount := s.runningBackgroundTaskCountLocked()
	isMonitorCall := toolUseID != "" && s.tasks.monitorCallIDs[toolUseID]
	toolCmd := ""
	if meta, ok := s.tasks.inFlightTools[toolUseID]; ok {
		toolCmd = meta.Command
	}
	isMonitorTask := taskType == "monitor" || strings.Contains(taskType, "monitor") || isMonitorCall
	s.noteSubagentOwnedTaskLocked(taskID, ts.ParentTaskID, ts.OwnedBySubagent)
	isSleepTimerTask := ts.IsBackgrounded && (taskType == "local_bash" || taskType == "command" || taskType == "bash") &&
		protocol.IsSleepTimerCommand(agentsvc.FirstNonEmptyString(ts.Command, toolCmd, ts.Description))
	isWakeupTask := taskType == "schedule_wakeup" || strings.Contains(taskType, "wakeup") || isSleepTimerTask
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
	var tailTarget claudeBashTailTarget
	var subOutFile, procCfgDir, sessNativeForSub string
	if isSubagentTask {
		s.tasks.turnHasSubagents = true
		if effToolUseID != "" {
			if s.tasks.inFlightSubagents == nil {
				s.tasks.inFlightSubagents = make(map[string]string)
			}
			s.tasks.inFlightSubagents[taskID] = effToolUseID
			if s.tasks.toolUseToTaskID == nil {
				s.tasks.toolUseToTaskID = make(map[string]string)
			}
			s.tasks.toolUseToTaskID[effToolUseID] = taskID
		}
		subOutFile = strings.TrimSpace(ts.OutputFile)
		sessNativeForSub = agentsvc.FirstNonEmptyString(strings.TrimSpace(ts.SessionID), s.nativeThreadID, nativeID)
		procCfgDir = settings.ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), s.procState.procEnv)
	} else {
		if s.tasks.ignoredTaskIds == nil {
			s.tasks.ignoredTaskIds = make(map[string]bool)
		}
		s.tasks.ignoredTaskIds[taskID] = true
		tailTarget = s.findClaudeBashTailTargetLocked(effToolUseID)
		if effToolUseID != "" && (ts.IsBackgrounded || isMonitorTask || isWakeupTask || (tailTarget.toolUseID != "" && tailTarget.subagentTaskID == "")) {
			if s.tasks.toolUseToTaskID == nil {
				s.tasks.toolUseToTaskID = make(map[string]string)
			}
			s.tasks.toolUseToTaskID[effToolUseID] = taskID
		}
	}
	nextBgCount := s.runningBackgroundTaskCountLocked()
	s.mu.Unlock()

	if isSubagentTask {
		s.registerClaudeSubagentStart(turnID, nativeID, effToolUseID, isForkedSkill, ts)
		if effToolUseID != "" {
			s.replayPendingSubagentFrames(effToolUseID)
		}
		if isForkedSkill {
			txPath := subOutFile
			if txPath == "" {
				txPath = settings.LocateSubagentTranscriptPath(nil, procCfgDir, s.cwd, sessNativeForSub, taskID, "")
			}
			if txPath != "" {
				s.startForkedSkillTranscriptPoller(taskID, effToolUseID, txPath)
			}
		}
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
	if !isSubagentTask && isForegroundLocalBash && tailTarget.toolUseID != "" {
		s.startForegroundBashTaskTail(tailTarget, taskID, strings.TrimSpace(ts.SessionID))
	}
}

func (s *Session) startForegroundBashTaskTail(target claudeBashTailTarget, taskID, rawSessionID string) {
	s.mu.Lock()
	procEnv := s.procState.procEnv
	sessNative := agentsvc.FirstNonEmptyString(rawSessionID, s.nativeThreadID)
	if s.tasks.taskTails == nil {
		s.tasks.taskTails = make(map[string]*activeTaskTail)
	}
	if _, exists := s.tasks.taskTails[target.toolUseID]; exists {
		s.mu.Unlock()
		return
	}
	tailCtx, tailCancel := context.WithCancel(context.Background())
	stopCh := make(chan struct{})
	var stopOnce sync.Once
	tail := &activeTaskTail{cancel: tailCancel, done: make(chan struct{})}
	tail.stop = func() {
		tail.mu.Lock()
		tail.stopping = true
		tail.mu.Unlock()
		stopOnce.Do(func() {
			close(stopCh)
		})
	}
	s.tasks.taskTails[target.toolUseID] = tail
	if taskID != "" {
		s.tasks.taskTails["task:"+taskID] = tail
	}
	s.mu.Unlock()

	root := transport.TaskOutputRoot(procEnv, s.cwd)
	if root != "" && sessNative != "" {
		go func() {
			defer close(tail.done)
			transport.TailTaskOutputWithStop(tailCtx, stopCh, root, sessNative, taskID, func(chunk string) {
				tail.mu.Lock()
				draining := tail.stopping
				tail.mu.Unlock()
				s.mu.Lock()
				closed := s.closed || tailCtx.Err() != nil
				stillOpen := draining
				if !closed && !stillOpen {
					if target.subagentTaskID == "" {
						_, stillOpen = s.tasks.inFlightTools[target.toolUseID]
					} else if sub := s.tasks.subagents[target.subagentTaskID]; sub != nil && sub.projector != nil {
						stillOpen = sub.projector.openToolIDs[target.toolUseID]
					}
				}
				s.mu.Unlock()
				if closed || !stillOpen {
					return
				}
				ev := agentproto.SessionEvent{
					Type:     "command_output_delta",
					ThreadID: sessNative,
					TurnID:   target.turnID,
					ItemID:   target.toolUseID,
					Delta:    chunk,
				}
				if target.subagentTaskID == "" {
					ev.SessionID = s.sessionID
					s.emitEvent(ev)
				} else if s.driver != nil && s.driver.svc != nil {
					s.driver.svc.EmitSubagentSessionEvent(target.sessionID, ev)
				}
			})
		}()
	} else {
		tailCancel()
		close(tail.done)
	}
}

func (s *Session) handleTaskProgressFrame(turnID, nativeID string, tp protocol.TaskProgressFrame) {
	s.noteBgTaskActivity(tp.TaskID, time.Now())
	if tid := strings.TrimSpace(tp.TaskID); tid != "" {
		s.mu.Lock()
		ignored := s.tasks.ignoredTaskIds[tid]
		s.mu.Unlock()
		if ignored {
			return
		}
	}
	_, _ = s.onClaudeTaskProgressSubagent(tp, nativeID, turnID)
}

func (s *Session) handleTaskNotificationFrame(turnID, nativeID string, tn protocol.TaskNotificationFrame) {
	s.stopTaskTail(strings.TrimSpace(tn.ToolUseID))
	tid := strings.TrimSpace(tn.TaskID)
	if tid == "" {
		return
	}
	s.stopTaskTail("task:" + tid)
	s.stopAndDrainForkedSkillPoller(tid, strings.TrimSpace(tn.ToolUseID))

	notifInput := claudeTaskNotificationInput{
		TaskID:         tid,
		ToolUseID:      tn.ToolUseID,
		RawStatus:      tn.Status,
		Summary:        tn.Summary,
		OutputFile:     tn.OutputFile,
		NativeID:       nativeID,
		FallbackTurnID: turnID,
		Usage:          tn.Usage,
	}

	s.mu.Lock()
	holdForked := false
	if s.turn.activeTurnID != "" {
		if sub := s.tasks.subagents[tid]; sub != nil && sub.isForkedSkill && !agentproto.IsSubagentSettledStatus(sub.status) {
			if s.tasks.heldForkedSkillNotifications == nil {
				s.tasks.heldForkedSkillNotifications = make(map[string]heldForkedSkillNotification)
			}
			s.tasks.heldForkedSkillNotifications[tid] = heldForkedSkillNotification{input: notifInput}
			holdForked = true
		}
	}
	s.mu.Unlock()

	var effTurn string
	if holdForked {
		effTurn = turnID
	} else {
		effTurn = s.onClaudeTaskNotificationSubagent(notifInput)
	}
	s.mu.Lock()
	prevBgCount := s.runningBackgroundTaskCountLocked()
	_, wasActiveBg := s.tasks.activeBgTasks[tid]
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
	// Claude Code delivers a subagent-owned task's notice to that subagent, so the main
	// thread never replays it: the notice is not wake evidence (T3 Code #50390).
	subagentOwned := tn.OwnedBySubagent || s.tasks.subagentOwnedTasks[tid]
	delete(s.tasks.subagentOwnedTasks, tid)
	rootWake := !subagentOwned
	if rootWake && nextBgCount == 0 && !wasStopped && wasActiveBg && s.turn.activeTurnID != "" {
		if s.tasks.heldWakeNotifications == nil {
			s.tasks.heldWakeNotifications = make(map[string]bool)
		}
		s.tasks.heldWakeNotifications[tid] = true
	}
	if nextBgCount > 0 || wasStopped {
		s.clearPendingWakeupLocked()
	} else if rootWake && prevBgCount > 0 && s.turn.activeTurnID == "" {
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
	if s.turn.activeTurnID != "" {
		// Reset the 10m retry budget deadline on every api_retry attempt (#48013).
		s.stopRetryBudgetTimerLocked()
		expectedTurn := s.turn.activeTurnID
		gen := s.turn.retryBudgetGen
		capturedErr := agentsvc.FirstNonEmptyString(msg, "Claude API retry budget (10m) exhausted.")
		s.turn.retryBudgetTimer = time.AfterFunc(protocol.DefaultRetryBudgetTimeout, func() {
			s.mu.Lock()
			if s.turn.activeTurnID != expectedTurn || s.turn.retryBudgetGen != gen {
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
				s.closeProcessUnlessService(proc)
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
