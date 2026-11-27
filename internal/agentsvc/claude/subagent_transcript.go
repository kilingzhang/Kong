//go:build !ios && !android

package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const claudeSubagentPruneLimit = 256

var claudeProjectSlugUnsafeRE = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

type taskStartedFramePayload struct {
	TaskID         string `json:"task_id"`
	ToolUseID      string `json:"tool_use_id"`
	SessionID      string `json:"session_id"`
	TaskType       string `json:"task_type"`
	Description    string `json:"description"`
	Prompt         string `json:"prompt"`
	SubagentType   string `json:"subagent_type"`
	WorkflowName   string `json:"workflow_name,omitempty"`
	RunID          string `json:"run_id,omitempty"`
	SpawnDepth     *int   `json:"spawn_depth,omitempty"`
	IsBackgrounded bool   `json:"is_backgrounded"`
	OutputFile     string `json:"output_file"`
}

type taskProgressFramePayload struct {
	TaskID           string                `json:"task_id"`
	ToolUseID        string                `json:"tool_use_id"`
	Description      string                `json:"description"`
	WorkflowProgress []WorkflowProgressEntry `json:"workflow_progress,omitempty"`
	Usage            *claudeTaskUsageFrame `json:"usage,omitempty"`
}

type claudeTaskNotificationInput struct {
	TaskID         string
	ToolUseID      string
	RawStatus      string
	Summary        string
	OutputFile     string
	NativeID       string
	FallbackTurnID string
	Usage          *claudeTaskUsageFrame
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
	runHandles         *agentsvc.SubagentWorkflowRunHandles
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
	workflow           *agentsvc.SubagentWorkflowMeta
	members            map[int]*claudeWorkflowMemberState
	projector          *claudeTranscriptProjector
}

func detectForkedSkillToolUseID(taskType, toolUseID, description string, spawnDepth *int) (string, bool) {
	if strings.TrimSpace(toolUseID) != "" {
		return strings.TrimSpace(toolUseID), strings.HasPrefix(strings.TrimSpace(toolUseID), "forked-command-")
	}
	if taskType != "local_agent" {
		return "", false
	}
	if spawnDepth != nil && *spawnDepth > 1 {
		return "", false
	}
	desc := strings.TrimSpace(description)
	if len(desc) > 1 && strings.HasPrefix(desc, "/") {
		return "forked-command-" + desc[1:], true
	}
	return "", false
}

// ReadClaudeSubagentModelFromTranscript reads the first non-synthetic assistant model recorded
// inside a Claude subagent transcript JSONL file (#39729).
func ReadClaudeSubagentModelFromTranscript(transcriptPath string) string {
	model, _ := readClaudeSubagentTranscriptMeta(transcriptPath)
	return model
}

func readClaudeSubagentTranscriptMeta(transcriptPath string) (model, lastAssistantText string) {
	p := strings.TrimSpace(transcriptPath)
	if p == "" {
		return "", ""
	}
	f, err := os.Open(p)
	if err != nil {
		return "", ""
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var lastMsgID string
	for sc.Scan() {
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 || raw[0] != '{' {
			continue
		}
		var rec struct {
			Type    string `json:"type"`
			IsMeta  bool   `json:"isMeta,omitempty"`
			Message *struct {
				ID      string          `json:"id,omitempty"`
				Model   string          `json:"model,omitempty"`
				Content json.RawMessage `json:"content,omitempty"`
			} `json:"message,omitempty"`
		}
		if json.Unmarshal(raw, &rec) != nil || rec.IsMeta || rec.Type != "assistant" || rec.Message == nil {
			continue
		}
		m := strings.TrimSpace(rec.Message.Model)
		if strings.EqualFold(m, "<synthetic>") {
			continue
		}
		if model == "" && m != "" {
			model = m
		}
		txt := extractClaudeTranscriptAssistantText(rec.Message.Content)
		if txt != "" {
			msgID := strings.TrimSpace(rec.Message.ID)
			if msgID != "" && msgID == lastMsgID && lastAssistantText != "" {
				lastAssistantText += "\n" + txt
			} else {
				lastAssistantText = txt
			}
			lastMsgID = msgID
		}
	}
	return model, lastAssistantText
}

func extractClaudeTranscriptAssistantText(rawContent json.RawMessage) string {
	trimmed := bytes.TrimSpace(rawContent)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return strings.TrimSpace(s)
		}
		return ""
	}
	if trimmed[0] == '[' {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &blocks) == nil {
			var parts []string
			for _, b := range blocks {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					parts = append(parts, strings.TrimSpace(b.Text))
				}
			}
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

func locateClaudeSubagentTranscriptPath(procEnv []string, fallbackCfgDir, cwd, nativeSessionID, taskID, outputFile string) string {
	if out := strings.TrimSpace(outputFile); out != "" && strings.HasSuffix(strings.ToLower(out), ".jsonl") {
		if info, err := os.Stat(out); err == nil && !info.IsDir() {
			return out
		}
	}
	tid := strings.TrimSpace(taskID)
	sid := strings.TrimSpace(nativeSessionID)
	if tid == "" || sid == "" {
		return ""
	}
	cfgDir := ResolveConfigDir(fallbackCfgDir, procEnv)
	if strings.TrimSpace(cfgDir) == "" {
		return ""
	}
	fileName := "agent-" + tid + ".jsonl"
	if strings.TrimSpace(cwd) != "" {
		slug := claudeProjectSlugUnsafeRE.ReplaceAllString(cwd, "-")
		cand := filepath.Join(cfgDir, "projects", slug, sid, "subagents", fileName)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	projectsDir := filepath.Join(cfgDir, "projects")
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		cand := filepath.Join(projectsDir, entry.Name(), sid, "subagents", fileName)
		if info, stErr := os.Stat(cand); stErr == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func normalizeClaudeTaskNotificationStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "completed", "done":
		return agentsvc.SubagentStatusCompleted
	case "failed", "error":
		return agentsvc.SubagentStatusFailed
	case "stopped", "cancelled", "canceled", "interrupted":
		return agentsvc.SubagentStatusInterrupted
	default:
		return agentsvc.SubagentStatusCompleted
	}
}

func formatClaudeWorkflowTitle(workflowName, rawTitle, role string, wf *agentsvc.SubagentWorkflowMeta) string {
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

func cloneClaudeSubagentSnapshot(sub *claudeSubagentRecord, overrideStatus string) (turnID, nativeID string, item *agentsvc.TurnItem) {
	if sub == nil {
		return "", "", nil
	}
	status := firstNonEmptyString(overrideStatus, sub.status, agentsvc.SubagentStatusRunning)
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
	} else if sub.workflow != nil && sub.workflow.DurationMs > 0 && agentsvc.IsSubagentSettledStatus(status) {
		durMs = sub.workflow.DurationMs
	}
	meta := agentsvc.SubagentStateMeta{
		SessionID:       sub.childSessionID,
		SubagentID:      "claude:" + sub.taskID,
		TaskType:        sub.taskType,
		Role:            sub.role,
		Title:           title,
		Origin:          agentsvc.SubagentOriginProviderNative,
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
	it := &agentsvc.TurnItem{
		ID:            "subagent:" + sub.taskID,
		Kind:          "subagent",
		Status:        status,
		StartedAtMs:   sub.startedAtMs,
		CompletedAtMs: sub.completedAtMs,
		DurationMs:    durMs,
		Text:          summaryText,
		Subagents:     []agentsvc.SubagentStateMeta{meta},
	}
	return sub.launchTurnID, sub.nativeSessionID, it
}

func (s *Session) emitClaudeSubagentSnapshot(turnID, nativeID string, item *agentsvc.TurnItem) {
	if item == nil {
		return
	}
	if strings.TrimSpace(nativeID) == "" {
		s.mu.Lock()
		nativeID = s.nativeThreadID
		s.mu.Unlock()
	}
	s.emitEvent(agentsvc.SessionEvent{
		Type:       "subagent_updated",
		SessionID:  s.sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		ItemID:     item.ID,
		Status:     item.Status,
		DurationMs: item.DurationMs,
		Text:       item.Text,
		Item:       item,
	})
}

func (s *Session) upsertClaudeSubagentChildSession(taskID, launchTurnID, nativeID string, meta agentsvc.SubagentStateMeta, allowReopen bool) string {
	if s.driver == nil || s.driver.svc == nil || s.sessionID == "" || taskID == "" {
		return meta.SessionID
	}
	if strings.TrimSpace(nativeID) == "" {
		s.mu.Lock()
		nativeID = s.nativeThreadID
		s.mu.Unlock()
	}
	childSess, _, _, err := s.driver.svc.UpsertSubagentSession(agentsvc.UpsertSubagentSessionOptions{
		ParentSessionID: s.sessionID,
		ParentThreadID:  nativeID,
		ParentTurnID:    launchTurnID,
		SubagentID:      meta.SubagentID,
		TaskType:        meta.TaskType,
		Role:            meta.Role,
		Title:           meta.Title,
		Origin:          agentsvc.SubagentOriginProviderNative,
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
	if err == nil && childSess.ID != "" {
		s.mu.Lock()
		if cur := s.tasks.subagents[taskID]; cur != nil && cur.childSessionID == "" {
			cur.childSessionID = childSess.ID
		}
		s.mu.Unlock()
		return childSess.ID
	}
	return meta.SessionID
}

func (s *Session) syncClaudeSubagentChildSessionTranscript(taskID, childSessionID string, changed []agentsvc.TurnItem, status string, startedAtMs, completedAtMs int64, reset bool) {
	if s.driver == nil || s.driver.svc == nil || childSessionID == "" {
		return
	}
	s.mu.Lock()
	sub := s.tasks.subagents[taskID]
	if sub == nil || sub.projector == nil {
		s.mu.Unlock()
		return
	}
	turnID := "sub-turn-" + taskID
	settled := agentsvc.IsSubagentSettledStatus(status)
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
		if sub != nil && agentsvc.IsSubagentSettledStatus(sub.status) {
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
