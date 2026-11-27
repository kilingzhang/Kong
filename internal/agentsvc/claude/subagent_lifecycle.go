//go:build !ios && !android

package claude

import (
	"encoding/json"
	"kong/internal/agentsvc"
	"strings"
	"time"
)

func (s *Session) recordPendingClaudeSubagentLaunch(turnID string, blk claudeAssistantContentBlock) {
	id := strings.TrimSpace(blk.ID)
	if id == "" {
		return
	}
	var inObj struct {
		Description     string `json:"description"`
		Prompt          string `json:"prompt"`
		SubagentType    string `json:"subagent_type"`
		Name            string `json:"name"`
		Model           string `json:"model"`
		Effort          string `json:"effort"`
		ReasoningEffort string `json:"reasoning_effort"`
	}
	_ = json.Unmarshal(blk.Input, &inObj)
	s.mu.Lock()
	if s.tasks.pendingSubagentLaunches == nil {
		s.tasks.pendingSubagentLaunches = make(map[string]pendingClaudeSubagentLaunch)
	}
	s.tasks.pendingSubagentLaunches[id] = pendingClaudeSubagentLaunch{
		toolUseID:          id,
		launchTurnID:       turnID,
		description:        firstNonEmptyString(strings.TrimSpace(inObj.Description), strings.TrimSpace(inObj.Name)),
		prompt:             strings.TrimSpace(inObj.Prompt),
		subagentType:       strings.TrimSpace(inObj.SubagentType),
		model:              strings.TrimSpace(inObj.Model),
		effort:             firstNonEmptyString(strings.TrimSpace(inObj.ReasoningEffort), strings.TrimSpace(inObj.Effort)),
		startedAtMs:        time.Now().UnixMilli(),
		suppressedToolCard: true,
	}
	s.mu.Unlock()
}

func (s *Session) registerClaudeSubagentStart(turnID, nativeID, effToolUseID string, isForked bool, ts taskStartedFramePayload) {
	taskID := strings.TrimSpace(ts.TaskID)
	if taskID == "" {
		return
	}
	taskType := strings.ToLower(strings.TrimSpace(ts.TaskType))
	nowMs := time.Now().UnixMilli()

	s.mu.Lock()
	var pending pendingClaudeSubagentLaunch
	if effToolUseID != "" {
		if p, ok := s.tasks.pendingSubagentLaunches[effToolUseID]; ok {
			pending = p
			delete(s.tasks.pendingSubagentLaunches, effToolUseID)
		}
	}
	if s.tasks.subagents == nil {
		s.tasks.subagents = make(map[string]*claudeSubagentRecord)
	}
	launchTurn := firstNonEmptyString(pending.launchTurnID, turnID)
	title := firstNonEmptyString(strings.TrimSpace(ts.Description), pending.description)
	role := firstNonEmptyString(strings.TrimSpace(ts.SubagentType), pending.subagentType)
	prompt := firstNonEmptyString(strings.TrimSpace(ts.Prompt), pending.prompt)
	wfName := strings.TrimSpace(ts.WorkflowName)
	if wfName == "" && taskType == "local_workflow" {
		wfName = strings.TrimSpace(ts.Description)
	}
	startedAtMs := pending.startedAtMs
	if startedAtMs <= 0 {
		startedAtMs = nowMs
	}

	sub := s.tasks.subagents[taskID]
	reopen := sub != nil && agentsvc.IsSubagentSettledStatus(sub.status)
	if sub == nil {
		sub = &claudeSubagentRecord{
			taskID:          taskID,
			toolUseID:       effToolUseID,
			launchTurnID:    launchTurn,
			nativeSessionID: firstNonEmptyString(strings.TrimSpace(ts.SessionID), nativeID),
			taskType:        taskType,
			workflowName:    wfName,
			title:           title,
			role:            role,
			model:           pending.model,
			effort:          pending.effort,
			status:          agentsvc.SubagentStatusRunning,
			prompt:          prompt,
			outputFile:      strings.TrimSpace(ts.OutputFile),
			startedAtMs:     startedAtMs,
			isForkedSkill:   isForked,
			isBackgrounded:  ts.IsBackgrounded,
			projector:       newClaudeTranscriptProjector(),
		}
		s.tasks.subagents[taskID] = sub
	} else {
		if sub.launchTurnID == "" || reopen {
			sub.launchTurnID = launchTurn
		}
		if effToolUseID != "" {
			sub.toolUseID = effToolUseID
		}
		if taskType != "" {
			sub.taskType = taskType
		}
		if wfName != "" && sub.workflowName == "" {
			sub.workflowName = wfName
		}
		if isForked {
			sub.isForkedSkill = true
		}
		if ts.IsBackgrounded {
			sub.isBackgrounded = true
		}
		if title != "" && (sub.title == "" || reopen) {
			sub.title = title
		}
		if role != "" && sub.role == "" {
			sub.role = role
		}
		if prompt != "" && (sub.prompt == "" || reopen) {
			sub.prompt = prompt
		}
		if pending.model != "" && sub.model == "" {
			sub.model = pending.model
		}
		if pending.effort != "" && sub.effort == "" {
			sub.effort = pending.effort
		}
		if out := strings.TrimSpace(ts.OutputFile); out != "" {
			sub.outputFile = out
		}
		sub.status = agentsvc.SubagentStatusRunning
		sub.completedAtMs = 0
		sub.stopRequestedAtMs = 0
		sub.transcriptFinished = false
		if reopen || sub.projector == nil {
			sub.projector = newClaudeTranscriptProjector()
			sub.result = ""
			sub.progress = ""
		}
	}
	if sub.taskType == "local_workflow" {
		sub.workflow = MergeStructuredWorkflowProgress(sub.workflow, sub.workflowName, pending.runHandles, nil, nil)
	}
	var initItems []agentsvc.TurnItem
	if openText := firstNonEmptyString(sub.prompt, sub.title); openText != "" {
		openID := "sub-prompt-" + taskID
		source := ""
		if sub.taskType == "local_workflow" {
			openID = "wf-script-" + taskID
			source = "workflow_script"
		}
		if it, added := sub.projector.ensureOpeningItem(openID, openText, source, sub.startedAtMs); added {
			initItems = append(initItems, it)
		}
	}
	snapTurn, snapNative, snapItem := cloneClaudeSubagentSnapshot(sub, agentsvc.SubagentStatusRunning)
	hasWorkflowAgents := sub.workflow != nil && len(sub.workflow.Agents) > 0
	s.mu.Unlock()

	if snapItem != nil && len(snapItem.Subagents) > 0 {
		childID := s.upsertClaudeSubagentChildSession(taskID, snapTurn, snapNative, snapItem.Subagents[0], reopen)
		if childID != "" {
			s.syncClaudeSubagentChildSessionTranscript(taskID, childID, initItems, agentsvc.SubagentStatusRunning, startedAtMs, 0, reopen)
		}
		if hasWorkflowAgents {
			s.projectClaudeWorkflowMembers(taskID)
		}
		s.mu.Lock()
		if cur := s.tasks.subagents[taskID]; cur != nil {
			snapTurn, snapNative, snapItem = cloneClaudeSubagentSnapshot(cur, agentsvc.SubagentStatusRunning)
		}
		s.mu.Unlock()
		if childID != "" && snapItem != nil && len(snapItem.Subagents) > 0 {
			_ = s.upsertClaudeSubagentChildSession(taskID, snapTurn, snapNative, snapItem.Subagents[0], false)
		}
	}
	s.emitClaudeSubagentSnapshot(snapTurn, snapNative, snapItem)
}

func (s *Session) onClaudeSubagentAssistantFrame(parentID, msgUUID, msgModel string, content []claudeAssistantContentBlock, fallbackTurnID string) (string, bool) {
	pid := strings.TrimSpace(parentID)
	if pid == "" {
		return fallbackTurnID, false
	}
	cleanModel := strings.TrimSpace(msgModel)
	if strings.EqualFold(cleanModel, "<synthetic>") {
		cleanModel = ""
	}
	var texts []string
	for _, blk := range content {
		if blk.Type == "text" && strings.TrimSpace(blk.Text) != "" {
			texts = append(texts, strings.TrimSpace(blk.Text))
		}
	}
	joinedText := strings.TrimSpace(strings.Join(texts, "\n"))
	rawContent, _ := json.Marshal(content)

	s.mu.Lock()
	sub, effTurn := s.resolveClaudeSubagentTurnLocked("", pid, fallbackTurnID)
	if sub == nil {
		s.mu.Unlock()
		return effTurn, false
	}
	if sub.projector == nil {
		sub.projector = newClaudeTranscriptProjector()
	}
	metaChanged := false
	if cleanModel != "" && sub.model == "" {
		sub.model = cleanModel
		metaChanged = true
	}
	if joinedText != "" {
		sub.lastAssistantText = joinedText
		if sub.completedAtMs > 0 {
			sub.result = joinedText
		}
		metaChanged = true
	}
	entry := claudeTranscriptEntry{
		Type:      "assistant",
		UUID:      strings.TrimSpace(msgUUID),
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Message: &struct {
			ID         string          `json:"id,omitempty"`
			Model      string          `json:"model,omitempty"`
			Effort     string          `json:"effort,omitempty"`
			Speed      string          `json:"speed,omitempty"`
			StopReason string          `json:"stop_reason,omitempty"`
			Content    json.RawMessage `json:"content,omitempty"`
		}{
			Model:   cleanModel,
			Content: rawContent,
		},
	}
	changedItems := sub.projector.applyEntry(entry, sub.stopRequestedAtMs)
	if sub.projector.effort != "" && sub.effort == "" {
		sub.effort = sub.projector.effort
		metaChanged = true
	}
	status := firstNonEmptyString(sub.status, agentsvc.SubagentStatusRunning)
	childID := sub.childSessionID
	startedAtMs := sub.startedAtMs
	completedAtMs := sub.completedAtMs
	taskID := sub.taskID
	var snapTurn, snapNative string
	var snapItem *agentsvc.TurnItem
	if metaChanged {
		snapTurn, snapNative, snapItem = cloneClaudeSubagentSnapshot(sub, status)
	}
	s.mu.Unlock()

	if childID != "" && len(changedItems) > 0 {
		s.syncClaudeSubagentChildSessionTranscript(taskID, childID, changedItems, status, startedAtMs, completedAtMs, false)
	}
	if snapItem != nil {
		if len(snapItem.Subagents) > 0 {
			_ = s.upsertClaudeSubagentChildSession(taskID, snapTurn, snapNative, snapItem.Subagents[0], false)
		}
		s.emitClaudeSubagentSnapshot(snapTurn, snapNative, snapItem)
	}
	return effTurn, true
}

func (s *Session) onClaudeSubagentUserToolResultFrame(parentID string, rawContent, rawToolUseResult, rawToolResultMeta json.RawMessage) {
	pid := strings.TrimSpace(parentID)
	if pid == "" {
		return
	}
	s.mu.Lock()
	sub, _ := s.resolveClaudeSubagentTurnLocked("", pid, "")
	if sub == nil {
		s.mu.Unlock()
		return
	}
	if sub.projector == nil {
		sub.projector = newClaudeTranscriptProjector()
	}
	entry := claudeTranscriptEntry{
		Type:      "user",
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Message: &struct {
			ID         string          `json:"id,omitempty"`
			Model      string          `json:"model,omitempty"`
			Effort     string          `json:"effort,omitempty"`
			Speed      string          `json:"speed,omitempty"`
			StopReason string          `json:"stop_reason,omitempty"`
			Content    json.RawMessage `json:"content,omitempty"`
		}{
			Content: rawContent,
		},
		ToolUseResult:  rawToolUseResult,
		ToolResultMeta: rawToolResultMeta,
	}
	changedItems := sub.projector.applyEntry(entry, sub.stopRequestedAtMs)
	taskID := sub.taskID
	childID := sub.childSessionID
	status := firstNonEmptyString(sub.status, agentsvc.SubagentStatusRunning)
	startedAtMs := sub.startedAtMs
	completedAtMs := sub.completedAtMs
	s.mu.Unlock()

	if childID != "" && len(changedItems) > 0 {
		s.syncClaudeSubagentChildSessionTranscript(taskID, childID, changedItems, status, startedAtMs, completedAtMs, false)
	}
}

func (s *Session) onClaudeTaskProgressSubagent(tp taskProgressFramePayload, nativeID, fallbackTurnID string) (string, bool) {
	tid := strings.TrimSpace(tp.TaskID)
	tuID := strings.TrimSpace(tp.ToolUseID)
	cleanDesc := strings.TrimSpace(tp.Description)
	hasWorkflow := len(tp.WorkflowProgress) > 0

	s.mu.Lock()
	sub, effTurn := s.resolveClaudeSubagentTurnLocked(tid, tuID, fallbackTurnID)
	if sub != nil && agentsvc.IsSubagentSettledStatus(sub.status) {
		s.mu.Unlock()
		return effTurn, true
	}
	createdLazy := false
	if sub == nil && tid != "" && hasWorkflow {
		if s.tasks.subagents == nil {
			s.tasks.subagents = make(map[string]*claudeSubagentRecord)
		}
		if s.tasks.toolUseToTaskID == nil {
			s.tasks.toolUseToTaskID = make(map[string]string)
		}
		if tuID != "" {
			s.tasks.toolUseToTaskID[tuID] = tid
		}
		sub = &claudeSubagentRecord{
			taskID:          tid,
			toolUseID:       tuID,
			launchTurnID:    fallbackTurnID,
			nativeSessionID: firstNonEmptyString(nativeID, s.nativeThreadID),
			taskType:        "local_workflow",
			status:          agentsvc.SubagentStatusRunning,
			startedAtMs:     time.Now().UnixMilli(),
			projector:       newClaudeTranscriptProjector(),
		}
		s.tasks.subagents[tid] = sub
		effTurn = fallbackTurnID
		createdLazy = true
	}
	if sub == nil {
		s.mu.Unlock()
		return effTurn, false
	}

	changed := createdLazy
	if cleanDesc != "" && sub.progress != cleanDesc {
		sub.progress = cleanDesc
		changed = true
	}
	if hasWorkflow || (tp.Usage != nil && sub.taskType == "local_workflow") {
		if hasWorkflow && sub.taskType == "" {
			sub.taskType = "local_workflow"
		}
		nextWF := MergeStructuredWorkflowProgress(sub.workflow, sub.workflowName, nil, tp.WorkflowProgress, tp.Usage)
		if !nextWF.Equal(sub.workflow) {
			sub.workflow = nextWF
			changed = true
		}
	}
	if !changed {
		s.mu.Unlock()
		return effTurn, true
	}
	snapTurn, snapNative, snapItem := cloneClaudeSubagentSnapshot(sub, agentsvc.SubagentStatusRunning)
	needCoordinatorCreate := sub.childSessionID == ""
	hasMembers := sub.workflow != nil && len(sub.workflow.Agents) > 0
	realTaskID := sub.taskID
	s.mu.Unlock()

	if snapItem != nil && len(snapItem.Subagents) > 0 && needCoordinatorCreate {
		_ = s.upsertClaudeSubagentChildSession(realTaskID, snapTurn, snapNative, snapItem.Subagents[0], false)
	}
	if hasMembers {
		s.projectClaudeWorkflowMembers(realTaskID)
	}
	s.mu.Lock()
	if cur := s.tasks.subagents[realTaskID]; cur != nil {
		snapTurn, snapNative, snapItem = cloneClaudeSubagentSnapshot(cur, agentsvc.SubagentStatusRunning)
	}
	s.mu.Unlock()
	if snapItem != nil && len(snapItem.Subagents) > 0 {
		_ = s.upsertClaudeSubagentChildSession(realTaskID, snapTurn, snapNative, snapItem.Subagents[0], false)
		s.emitClaudeSubagentSnapshot(snapTurn, snapNative, snapItem)
	}
	return effTurn, true
}

func (s *Session) onClaudeWorkflowRunHandles(toolUseID string, handles *agentsvc.SubagentWorkflowRunHandles) {
	if handles == nil || strings.TrimSpace(toolUseID) == "" {
		return
	}
	tuID := strings.TrimSpace(toolUseID)
	s.mu.Lock()
	sub, _ := s.resolveClaudeSubagentTurnLocked("", tuID, "")
	if sub == nil {
		if pending, ok := s.tasks.pendingSubagentLaunches[tuID]; ok {
			pending.runHandles = handles.Clone()
			s.tasks.pendingSubagentLaunches[tuID] = pending
		}
		s.mu.Unlock()
		return
	}
	sub.taskType = "local_workflow"
	sub.workflow = MergeStructuredWorkflowProgress(sub.workflow, sub.workflowName, handles, nil, nil)
	snapTurn, snapNative, snapItem := cloneClaudeSubagentSnapshot(sub, firstNonEmptyString(sub.status, agentsvc.SubagentStatusRunning))
	realTaskID := sub.taskID
	hasMembers := sub.workflow != nil && len(sub.workflow.Agents) > 0
	s.mu.Unlock()

	if hasMembers {
		s.projectClaudeWorkflowMembers(realTaskID)
		s.mu.Lock()
		if cur := s.tasks.subagents[realTaskID]; cur != nil {
			snapTurn, snapNative, snapItem = cloneClaudeSubagentSnapshot(cur, firstNonEmptyString(cur.status, agentsvc.SubagentStatusRunning))
		}
		s.mu.Unlock()
	}
	if snapItem != nil && len(snapItem.Subagents) > 0 {
		_ = s.upsertClaudeSubagentChildSession(realTaskID, snapTurn, snapNative, snapItem.Subagents[0], false)
		s.emitClaudeSubagentSnapshot(snapTurn, snapNative, snapItem)
	}
}

func (s *Session) settleAndSyncClaudeSubagentRecord(in claudeTaskNotificationInput) string {
	tid := strings.TrimSpace(in.TaskID)
	s.mu.Lock()
	sub := s.tasks.subagents[tid]
	if sub == nil {
		s.mu.Unlock()
		return in.FallbackTurnID
	}
	effTurn := firstNonEmptyString(sub.launchTurnID, in.FallbackTurnID)
	procEnv := s.procState.procEnv
	fallbackCfgDir := ""
	if s.driver != nil {
		fallbackCfgDir = s.driver.configDirForInstance(s.providerInstanceID)
	}
	cwd := s.cwd
	sessNative := firstNonEmptyString(sub.nativeSessionID, in.NativeID, s.nativeThreadID)
	subOutFile := firstNonEmptyString(in.OutputFile, sub.outputFile)
	subIsForked := sub.isForkedSkill
	subIsWorkflow := sub.taskType == "local_workflow"
	subModel := sub.model
	subLastReply := sub.lastAssistantText
	needTranscriptProject := !subIsWorkflow && !sub.transcriptFinished
	s.mu.Unlock()

	var txModel, txReply, txPath string
	if !subIsWorkflow && (needTranscriptProject || subModel == "" || (subIsForked && subLastReply == "")) {
		txPath = locateClaudeSubagentTranscriptPath(procEnv, fallbackCfgDir, cwd, sessNative, tid, subOutFile)
		if txPath != "" {
			txModel, txReply = readClaudeSubagentTranscriptMeta(txPath)
		}
	}

	nowMs := time.Now().UnixMilli()
	normStatus := normalizeClaudeTaskNotificationStatus(in.RawStatus)
	cleanSummary := strings.TrimSpace(in.Summary)

	s.mu.Lock()
	sub = s.tasks.subagents[tid]
	if sub == nil {
		s.mu.Unlock()
		return effTurn
	}
	wasSettled := agentsvc.IsSubagentSettledStatus(sub.status)
	switch {
	case wasSettled && sub.status == agentsvc.SubagentStatusInterrupted:
		normStatus = agentsvc.SubagentStatusInterrupted
	case normStatus == agentsvc.SubagentStatusFailed && sub.stopRequestedAtMs > 0 && sub.status != agentsvc.SubagentStatusFailed:
		normStatus = agentsvc.SubagentStatusInterrupted
	case wasSettled:
		normStatus = sub.status
	}
	if sub.model == "" && txModel != "" {
		sub.model = txModel
	}
	if sub.lastAssistantText == "" && txReply != "" {
		sub.lastAssistantText = txReply
	}
	if sub.isForkedSkill {
		if reply := firstNonEmptyString(sub.lastAssistantText, txReply); reply != "" {
			sub.result = reply
		} else if cleanSummary != "" && cleanSummary != strings.TrimSpace(sub.title) {
			sub.result = cleanSummary
		} else if !wasSettled {
			sub.result = ""
		}
	} else if !wasSettled || cleanSummary != "" || sub.result == "" {
		sub.result = firstNonEmptyString(cleanSummary, sub.result, sub.lastAssistantText, txReply)
	}
	sub.status = normStatus
	if sub.completedAtMs <= 0 {
		sub.completedAtMs = nowMs
	}
	completedAtMs := sub.completedAtMs
	if sub.taskType == "local_workflow" || (sub.workflow != nil && in.Usage != nil) {
		sub.workflow = MergeStructuredWorkflowProgress(sub.workflow, sub.workflowName, nil, nil, in.Usage)
	}
	if sub.projector == nil {
		sub.projector = newClaudeTranscriptProjector()
	}
	var changedItems []agentsvc.TurnItem
	if txPath != "" && !sub.transcriptFinished {
		changedItems = append(changedItems, projectClaudeTranscriptFileInto(txPath, sub.projector)...)
		sub.transcriptFinished = true
		if sub.projector.model != "" && sub.model == "" {
			sub.model = sub.projector.model
		}
		if sub.projector.effort != "" && sub.effort == "" {
			sub.effort = sub.projector.effort
		}
	}
	toolEndStatus := "interrupted"
	if normStatus == agentsvc.SubagentStatusFailed {
		toolEndStatus = "failed"
	}
	changedItems = append(changedItems, sub.projector.settleOpenTools(completedAtMs, toolEndStatus)...)
	if !subIsWorkflow && sub.result != "" {
		if fbIt, fbAdded := sub.projector.ensureFallbackResult("sub-result-"+tid, sub.result, completedAtMs); fbAdded {
			changedItems = append(changedItems, fbIt)
		}
	}
	if sub.isForkedSkill && strings.HasPrefix(sub.toolUseID, "forked-command-") {
		if s.tasks.recentForkParents == nil {
			s.tasks.recentForkParents = make(map[string]*claudeSubagentRecord)
		}
		s.tasks.recentForkParents[sub.toolUseID] = sub
	}
	hasWorkflow := sub.workflow != nil
	startedAtMs := sub.startedAtMs
	childID := sub.childSessionID
	s.pruneSettledSubagentsLocked()
	s.mu.Unlock()

	if hasWorkflow {
		s.projectClaudeWorkflowMembers(tid)
	}
	s.mu.Lock()
	var snapTurn, snapNative string
	var snapItem *agentsvc.TurnItem
	if cur := s.tasks.subagents[tid]; cur != nil {
		childID = cur.childSessionID
		snapTurn, snapNative, snapItem = cloneClaudeSubagentSnapshot(cur, normStatus)
	} else {
		snapTurn, snapNative, snapItem = cloneClaudeSubagentSnapshot(sub, normStatus)
	}
	s.mu.Unlock()

	if snapItem != nil && len(snapItem.Subagents) > 0 {
		newChildID := s.upsertClaudeSubagentChildSession(tid, snapTurn, snapNative, snapItem.Subagents[0], false)
		if newChildID != "" {
			childID = newChildID
		}
	}
	if childID != "" {
		s.syncClaudeSubagentChildSessionTranscript(tid, childID, changedItems, normStatus, startedAtMs, completedAtMs, false)
	}
	s.emitClaudeSubagentSnapshot(snapTurn, snapNative, snapItem)
	return effTurn
}

func (s *Session) onClaudeTaskNotificationSubagent(in claudeTaskNotificationInput) string {
	tid := strings.TrimSpace(in.TaskID)
	s.mu.Lock()
	sub, effTurn := s.resolveClaudeSubagentTurnLocked(tid, in.ToolUseID, in.FallbackTurnID)
	if sub == nil {
		s.mu.Unlock()
		return effTurn
	}
	in.TaskID = sub.taskID
	in.FallbackTurnID = effTurn
	s.mu.Unlock()
	return s.settleAndSyncClaudeSubagentRecord(in)
}

func (s *Session) isClaudeSubagentToolUse(toolUseID string) (knownSubagent, pendingOnly bool) {
	tuID := strings.TrimSpace(toolUseID)
	if tuID == "" {
		return false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if tid := strings.TrimSpace(s.tasks.toolUseToTaskID[tuID]); tid != "" {
		if s.tasks.subagents[tid] != nil || s.tasks.inFlightSubagents[tid] != "" {
			return true, false
		}
	}
	if s.tasks.recentForkParents[tuID] != nil {
		return true, false
	}
	for _, sub := range s.tasks.subagents {
		if sub != nil && sub.toolUseID == tuID {
			return true, false
		}
	}
	if _, ok := s.tasks.pendingSubagentLaunches[tuID]; ok {
		return false, true
	}
	return false, false
}

func (s *Session) onClaudeSubagentToolResultSettle(toolUseID string, isError bool, rawToolUseResult, rawContent json.RawMessage) {
	tuID := strings.TrimSpace(toolUseID)
	if tuID == "" {
		return
	}
	s.mu.Lock()
	delete(s.tasks.pendingSubagentLaunches, tuID)
	sub, effTurn := s.resolveClaudeSubagentTurnLocked("", tuID, "")
	if sub == nil {
		s.mu.Unlock()
		return
	}
	alreadySettled := agentsvc.IsSubagentSettledStatus(sub.status)
	resolvedID := sub.taskID
	s.mu.Unlock()
	if alreadySettled {
		return
	}
	status := "completed"
	if isError {
		status = "failed"
	}
	summary := firstNonEmptyString(strings.TrimSpace(extractClaudeToolContent(rawContent)), func() string {
		so, se, _ := parseClaudeToolUseResult(rawToolUseResult)
		return firstNonEmptyString(so, se)
	}())
	s.settleAndSyncClaudeSubagentRecord(claudeTaskNotificationInput{
		TaskID:         resolvedID,
		ToolUseID:      tuID,
		RawStatus:      status,
		Summary:        summary,
		FallbackTurnID: effTurn,
	})
	s.mu.Lock()
	delete(s.tasks.inFlightSubagents, resolvedID)
	delete(s.tasks.toolUseToTaskID, tuID)
	delete(s.tasks.foregroundTasks, resolvedID)
	delete(s.tasks.activeBgTasks, resolvedID)
	s.mu.Unlock()
}

func (s *Session) finalizeRunningSubagentsOnExit(nativeID string, graceful bool) {
	s.mu.Lock()
	var activeIDs []string
	for tid, sub := range s.tasks.subagents {
		if sub != nil && !agentsvc.IsSubagentSettledStatus(sub.status) {
			activeIDs = append(activeIDs, tid)
		}
	}
	s.mu.Unlock()
	if len(activeIDs) == 0 {
		return
	}
	status := "failed"
	if graceful {
		status = "stopped"
	}
	for _, tid := range activeIDs {
		s.onClaudeTaskNotificationSubagent(claudeTaskNotificationInput{
			TaskID:    tid,
			RawStatus: status,
			NativeID:  nativeID,
		})
	}
}

func (s *Session) reconcileTurnSubagentMetaLocked() {
	s.tasks.recentForkParents = nil
	s.pruneSettledSubagentsLocked()
}
