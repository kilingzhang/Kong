//go:build !ios && !android

package claude

import (
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentproto"
	"sort"
	"strings"
)

const claudeSubagentPruneLimit = 256

type claudeTaskNotificationInput struct {
	TaskID         string
	ToolUseID      string
	RawStatus      string
	Summary        string
	OutputFile     string
	NativeID       string
	FallbackTurnID string
	Usage          *protocol.TaskUsage
}

type pendingClaudeSubagentLaunch struct {
	toolUseID          string
	launchTurnID       string
	description        string
	prompt             string
	subagentType       string
	model              string
	effort             string
	startedAtMs        int64
	suppressedToolCard bool
	runHandles         *agentproto.SubagentWorkflowRunHandles
}

type claudeSubagentRecord struct {
	taskID             string
	toolUseID          string
	launchTurnID       string
	nativeSessionID    string
	taskType           string
	workflowName       string
	childSessionID     string
	title              string
	role               string
	model              string
	effort             string
	status             string
	prompt             string
	progress           string
	result             string
	lastAssistantText  string
	lastMessageID      string
	outputFile         string
	startedAtMs        int64
	completedAtMs      int64
	stopRequestedAtMs  int64
	isForkedSkill      bool
	isBackgrounded     bool
	transcriptFinished bool
	workflow           *agentproto.SubagentWorkflowMeta
	members            map[int]*claudeWorkflowMemberState
	projector          *claudeTranscriptProjector
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func formatClaudeWorkflowTitle(workflowName, rawTitle, role string, wf *agentproto.SubagentWorkflowMeta) string {
	wfMetaName := ""
	if wf != nil {
		wfMetaName = wf.Name
	}
	base := strings.TrimSpace(firstNonEmptyString(workflowName, wfMetaName, rawTitle, role))
	if base == "" {
		return "Workflow"
	}
	if strings.HasPrefix(base, "Workflow · ") {
		return base
	}
	return "Workflow · " + base
}

func cloneClaudeSubagentSnapshot(sub *claudeSubagentRecord, overrideStatus string) (turnID, nativeID string, item *agentproto.TurnItem) {
	if sub == nil {
		return "", "", nil
	}
	status := firstNonEmptyString(overrideStatus, sub.status, agentproto.SubagentStatusRunning)
	summaryText := firstNonEmptyString(sub.result, sub.progress)
	title := strings.TrimSpace(sub.title)
	if sub.taskType == "local_workflow" {
		title = formatClaudeWorkflowTitle(sub.workflowName, title, sub.role, sub.workflow)
	} else if title == "" {
		title = strings.TrimSpace(sub.role)
	}
	var durMs int64
	if sub.completedAtMs > 0 && sub.startedAtMs > 0 && sub.completedAtMs > sub.startedAtMs {
		durMs = sub.completedAtMs - sub.startedAtMs
	} else if sub.workflow != nil && sub.workflow.DurationMs > 0 && agentproto.IsSubagentSettledStatus(status) {
		durMs = sub.workflow.DurationMs
	}
	meta := agentproto.SubagentStateMeta{
		SessionID:       sub.childSessionID,
		SubagentID:      "claude:" + sub.taskID,
		TaskType:        sub.taskType,
		Role:            sub.role,
		Title:           title,
		Origin:          agentproto.SubagentOriginProviderNative,
		Model:           sub.model,
		ReasoningEffort: sub.effort,
		Status:          status,
		Message:         sub.prompt,
		Result:          sub.result,
		Progress:        sub.progress,
		StartedAtMs:     sub.startedAtMs,
		CompletedAtMs:   sub.completedAtMs,
		Workflow:        sub.workflow.Clone(),
	}
	it := &agentproto.TurnItem{
		ID:            "subagent:" + sub.taskID,
		Kind:          "subagent",
		Status:        status,
		StartedAtMs:   sub.startedAtMs,
		CompletedAtMs: sub.completedAtMs,
		DurationMs:    durMs,
		Text:          summaryText,
		Subagents:     []agentproto.SubagentStateMeta{meta},
	}
	return sub.launchTurnID, sub.nativeSessionID, it
}

func (s *Session) emitClaudeSubagentSnapshot(turnID, nativeID string, item *agentproto.TurnItem) {
	if item == nil {
		return
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:       "subagent_updated",
		SessionID:  s.sessionID,
		ThreadID:   firstNonEmptyString(nativeID, s.NativeThreadID()),
		TurnID:     turnID,
		ItemID:     item.ID,
		Status:     item.Status,
		DurationMs: item.DurationMs,
		Text:       item.Text,
		Item:       item,
	})
}

func (s *Session) upsertClaudeSubagentChildSession(taskID, launchTurnID, nativeID string, meta agentproto.SubagentStateMeta, allowReopen bool) string {
	if s.driver == nil || s.driver.svc == nil || s.sessionID == "" || strings.TrimSpace(taskID) == "" {
		return meta.SessionID
	}
	childSess, _, _, err := s.driver.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: s.sessionID,
		ParentThreadID:  firstNonEmptyString(nativeID, s.NativeThreadID()),
		ParentTurnID:    launchTurnID,
		SubagentID:      meta.SubagentID,
		TaskType:        meta.TaskType,
		Role:            meta.Role,
		Title:           meta.Title,
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          meta.Status,
		Model:           meta.Model,
		ReasoningEffort: meta.ReasoningEffort,
		Prompt:          meta.Message,
		Result:          meta.Result,
		StartedAtMs:     meta.StartedAtMs,
		CompletedAtMs:   meta.CompletedAtMs,
		Workflow:        meta.Workflow.Clone(),
		AllowReopen:     allowReopen,
	})
	if err != nil || childSess.ID == "" {
		return meta.SessionID
	}
	s.mu.Lock()
	if cur := s.tasks.subagents[taskID]; cur != nil && cur.childSessionID == "" {
		cur.childSessionID = childSess.ID
	}
	s.mu.Unlock()
	return childSess.ID
}

func (s *Session) syncClaudeSubagentChildSessionTranscript(taskID, childSessionID string, changed []agentproto.TurnItem, status string, startedAtMs, completedAtMs int64, reset bool) {
	if s.driver == nil || s.driver.svc == nil || strings.TrimSpace(childSessionID) == "" {
		return
	}
	s.mu.Lock()
	sub := s.tasks.subagents[taskID]
	if sub == nil || sub.projector == nil {
		s.mu.Unlock()
		return
	}
	turnID := "sub-turn-" + taskID
	settled := agentproto.IsSubagentSettledStatus(status)
	turnStatus := "inProgress"
	if settled {
		turnStatus = status
	}
	turns := sub.projector.buildHydrateTurns(turnID, turnStatus, startedAtMs, completedAtMs)
	s.mu.Unlock()

	liveEvents := buildChildTranscriptEvents(turnID, changed, settled, status, reset)
	s.driver.svc.SyncSubagentChildTranscript(childSessionID, turns, liveEvents)
}

func (s *Session) resolveClaudeSubagentTurnLocked(taskID, toolUseID, fallbackTurnID string) (*claudeSubagentRecord, string) {
	tid := strings.TrimSpace(taskID)
	if tid == "" && strings.TrimSpace(toolUseID) != "" {
		tid = s.tasks.toolUseToTaskID[strings.TrimSpace(toolUseID)]
	}
	if tid != "" {
		if sub := s.tasks.subagents[tid]; sub != nil {
			return sub, firstNonEmptyString(sub.launchTurnID, fallbackTurnID)
		}
	}
	if tuID := strings.TrimSpace(toolUseID); tuID != "" {
		if sub := s.tasks.recentForkParents[tuID]; sub != nil {
			return sub, firstNonEmptyString(sub.launchTurnID, fallbackTurnID)
		}
		for _, sub := range s.tasks.subagents {
			if sub != nil && sub.toolUseID == tuID {
				return sub, firstNonEmptyString(sub.launchTurnID, fallbackTurnID)
			}
		}
	}
	return nil, fallbackTurnID
}

func (s *Session) pruneSettledSubagentsLocked() {
	if len(s.tasks.subagents) <= claudeSubagentPruneLimit {
		return
	}
	type settledRec struct {
		taskID        string
		completedAtMs int64
	}
	var settled []settledRec
	for tid, sub := range s.tasks.subagents {
		if sub != nil && agentproto.IsSubagentSettledStatus(sub.status) {
			settled = append(settled, settledRec{taskID: tid, completedAtMs: sub.completedAtMs})
		}
	}
	if len(settled) == 0 {
		return
	}
	sort.Slice(settled, func(i, j int) bool { return settled[i].completedAtMs < settled[j].completedAtMs })
	excess := len(s.tasks.subagents) - claudeSubagentPruneLimit
	for i := 0; i < len(settled) && i < excess; i++ {
		tid := settled[i].taskID
		if sub := s.tasks.subagents[tid]; sub != nil && sub.toolUseID != "" && s.tasks.toolUseToTaskID[sub.toolUseID] == tid {
			delete(s.tasks.toolUseToTaskID, sub.toolUseID)
		}
		delete(s.tasks.subagents, tid)
	}
}
