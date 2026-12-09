package protocol

import (
	"bytes"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// TaskUsage captures token, tool-call, and duration counters from task progress or notification frames.
type TaskUsage struct {
	TotalTokens int64 `json:"total_tokens"`
	ToolUses    int   `json:"tool_uses"`
	DurationMs  int64 `json:"duration_ms"`
}

// WorkflowRunHandles carries filesystem locations from a `local_workflow` launch ACK `tool_use_result`.
type WorkflowRunHandles struct {
	RunID         string `json:"run_id,omitempty"`
	TranscriptDir string `json:"transcript_dir,omitempty"`
	ScriptPath    string `json:"script_path,omitempty"`
}

// Clone returns a shallow copy of h, or nil when h is nil.
func (h *WorkflowRunHandles) Clone() *WorkflowRunHandles {
	if h == nil {
		return nil
	}
	cp := *h
	return &cp
}

// Equal reports whether two WorkflowRunHandles contain identical strings.
func (h *WorkflowRunHandles) Equal(other *WorkflowRunHandles) bool {
	if h == nil || other == nil {
		return h == other
	}
	return *h == *other
}

// ParseWorkflowRunHandles extracts runId, transcriptDir, and scriptPath from a
// `local_workflow` launch acknowledgment payload.
func ParseWorkflowRunHandles(raw json.RawMessage) *WorkflowRunHandles {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var payload struct {
		TaskType      string `json:"taskType"`
		RunID         string `json:"runId"`
		TranscriptDir string `json:"transcriptDir"`
		ScriptPath    string `json:"scriptPath"`
	}
	if json.Unmarshal(trimmed, &payload) != nil || strings.TrimSpace(payload.TaskType) != "local_workflow" {
		return nil
	}
	h := &WorkflowRunHandles{
		RunID:         strings.TrimSpace(payload.RunID),
		TranscriptDir: strings.TrimSpace(payload.TranscriptDir),
		ScriptPath:    strings.TrimSpace(payload.ScriptPath),
	}
	if h.RunID == "" && h.TranscriptDir == "" && h.ScriptPath == "" {
		return nil
	}
	return h
}

// IsSubagentAsyncLaunchAck reports whether an Agent tool_result acknowledges background launch
// rather than carrying a final synchronous response.
func IsSubagentAsyncLaunchAck(rawToolUseResult, rawContent json.RawMessage) bool {
	trimmed := bytes.TrimSpace(rawToolUseResult)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var obj struct {
			IsAsync        bool   `json:"isAsync"`
			Status         string `json:"status"`
			Success        bool   `json:"success"`
			Message        string `json:"message"`
			ResumedAgentID string `json:"resumedAgentId"`
		}
		if json.Unmarshal(trimmed, &obj) == nil {
			if obj.IsAsync || strings.TrimSpace(obj.Status) == "async_launched" {
				return true
			}
			if strings.TrimSpace(obj.ResumedAgentID) != "" ||
				(obj.Success && strings.HasPrefix(strings.TrimSpace(obj.Message), "Resuming agent ")) {
				return true
			}
		}
	}
	txt := strings.TrimSpace(ExtractToolContentText(rawContent))
	if strings.HasPrefix(txt, "Async agent launched successfully.") || strings.HasPrefix(txt, "Resuming agent ") {
		return true
	}
	if strings.HasPrefix(txt, "{") {
		var obj struct {
			Success        bool   `json:"success"`
			Message        string `json:"message"`
			ResumedAgentID string `json:"resumedAgentId"`
		}
		if json.Unmarshal([]byte(txt), &obj) == nil {
			return strings.TrimSpace(obj.ResumedAgentID) != "" ||
				(obj.Success && strings.HasPrefix(strings.TrimSpace(obj.Message), "Resuming agent "))
		}
	}
	return false
}

// ToolResultSettlesSubagent reports whether an Agent tool_result settles the subagent immediately.
func ToolResultSettlesSubagent(isError bool, rawToolUseResult, rawContent json.RawMessage) bool {
	if isError {
		return true
	}
	if ParseWorkflowRunHandles(rawToolUseResult) != nil {
		return false
	}
	return !IsSubagentAsyncLaunchAck(rawToolUseResult, rawContent)
}

// DetectForkedSkillToolUseID extracts or synthesizes `"forked-command-<skill>"` for top-level forked slash commands.
func DetectForkedSkillToolUseID(taskType, toolUseID, description string, spawnDepth *int) (string, bool) {
	if tid := strings.TrimSpace(toolUseID); tid != "" {
		return tid, strings.HasPrefix(tid, "forked-command-")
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

// NormalizeTaskNotificationStatus normalizes a task notification status into `"completed"`, `"failed"`, or `"interrupted"`.
func NormalizeTaskNotificationStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "completed", "done":
		return "completed"
	case "failed", "error":
		return "failed"
	case "stopped", "cancelled", "canceled", "interrupted":
		return "interrupted"
	default:
		return "completed"
	}
}

// IsStoppedTaskNotificationStatus reports whether a task notification status indicates explicit stop/cancel/interrupt.
func IsStoppedTaskNotificationStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "stopped", "cancelled", "canceled", "killed", "aborted", "interrupted":
		return true
	default:
		return false
	}
}

// WorkflowProgressEntry represents one item inside `system(subtype="task_progress").workflow_progress`.
type WorkflowProgressEntry struct {
	Type           string `json:"type"`
	ID             string `json:"id,omitempty"`
	AgentID        string `json:"agentId,omitempty"`
	Index          *int   `json:"index,omitempty"`
	PhaseIndex     *int   `json:"phaseIndex,omitempty"`
	Title          string `json:"title,omitempty"`
	Label          string `json:"label,omitempty"`
	State          string `json:"state,omitempty"`
	PhaseTitle     string `json:"phaseTitle,omitempty"`
	Model          string `json:"model,omitempty"`
	Attempt        int    `json:"attempt,omitempty"`
	ToolCalls      int    `json:"toolCalls,omitempty"`
	Tokens         int64  `json:"tokens,omitempty"`
	TotalTokens    int64  `json:"totalTokens,omitempty"`
	DurationMs     int64  `json:"durationMs,omitempty"`
	QueuedAt       *int64 `json:"queuedAt,omitempty"`
	StartedAt      *int64 `json:"startedAt,omitempty"`
	LastProgressAt *int64 `json:"lastProgressAt,omitempty"`
	CompletedAt    *int64 `json:"completedAt,omitempty"`
	PromptPreview  string `json:"promptPreview,omitempty"`
	ResultPreview  string `json:"resultPreview,omitempty"`
}

func (e WorkflowProgressEntry) effectiveTokens() int64 {
	if e.Tokens > 0 {
		return e.Tokens
	}
	return e.TotalTokens
}

// WorkflowPhase describes an ordered phase inside a structured `local_workflow` run.
type WorkflowPhase struct {
	Index int    `json:"index"`
	Title string `json:"title"`
}

// WorkflowAgent describes one worker member inside a structured `local_workflow` run.
type WorkflowAgent struct {
	Index          int    `json:"index"`
	Label          string `json:"label"`
	State          string `json:"state"`
	AgentID        string `json:"agent_id,omitempty"`
	ChildSessionID string `json:"child_session_id,omitempty"`
	PhaseIndex     *int   `json:"phase_index,omitempty"`
	PhaseTitle     string `json:"phase_title,omitempty"`
	Model          string `json:"model,omitempty"`
	Effort         string `json:"effort,omitempty"`
	Attempt        int    `json:"attempt,omitempty"`
	TotalTokens    int64  `json:"total_tokens,omitempty"`
	ToolCalls      int    `json:"tool_calls,omitempty"`
	DurationMs     int64  `json:"duration_ms,omitempty"`
	QueuedAtMs     int64  `json:"queued_at_ms,omitempty"`
	StartedAtMs    int64  `json:"started_at_ms,omitempty"`
	CompletedAtMs  int64  `json:"completed_at_ms,omitempty"`
	Prompt         string `json:"prompt,omitempty"`
	Result         string `json:"result,omitempty"`
}

// Clone returns a deep copy of a.
func (a WorkflowAgent) Clone() WorkflowAgent {
	cp := a
	if a.PhaseIndex != nil {
		v := *a.PhaseIndex
		cp.PhaseIndex = &v
	}
	return cp
}

// Equal reports whether a and b have identical state.
func (a WorkflowAgent) Equal(b WorkflowAgent) bool {
	samePhase := (a.PhaseIndex == nil && b.PhaseIndex == nil) ||
		(a.PhaseIndex != nil && b.PhaseIndex != nil && *a.PhaseIndex == *b.PhaseIndex)
	return a.Index == b.Index &&
		a.Label == b.Label &&
		a.State == b.State &&
		a.AgentID == b.AgentID &&
		a.ChildSessionID == b.ChildSessionID &&
		samePhase &&
		a.PhaseTitle == b.PhaseTitle &&
		a.Model == b.Model &&
		a.Effort == b.Effort &&
		a.Attempt == b.Attempt &&
		a.TotalTokens == b.TotalTokens &&
		a.ToolCalls == b.ToolCalls &&
		a.DurationMs == b.DurationMs &&
		a.QueuedAtMs == b.QueuedAtMs &&
		a.StartedAtMs == b.StartedAtMs &&
		a.CompletedAtMs == b.CompletedAtMs &&
		a.Prompt == b.Prompt &&
		a.Result == b.Result
}

// WorkflowState tracks ordered phases, agents, handles, and aggregate counters for a `local_workflow` task.
type WorkflowState struct {
	Name        string              `json:"name,omitempty"`
	RunHandles  *WorkflowRunHandles `json:"run_handles,omitempty"`
	Phases      []WorkflowPhase     `json:"phases,omitempty"`
	Agents      []WorkflowAgent     `json:"agents,omitempty"`
	TotalTokens int64               `json:"total_tokens,omitempty"`
	ToolCalls   int                 `json:"tool_calls,omitempty"`
	DurationMs  int64               `json:"duration_ms,omitempty"`
}

// Clone returns a deep copy of w, or nil when w is nil.
func (w *WorkflowState) Clone() *WorkflowState {
	if w == nil {
		return nil
	}
	cp := *w
	cp.RunHandles = w.RunHandles.Clone()
	if len(w.Phases) > 0 {
		cp.Phases = slices.Clone(w.Phases)
	}
	if len(w.Agents) > 0 {
		cp.Agents = make([]WorkflowAgent, len(w.Agents))
		for i, ag := range w.Agents {
			cp.Agents[i] = ag.Clone()
		}
	}
	return &cp
}

// Equal reports whether w and other represent identical workflow state.
func (w *WorkflowState) Equal(other *WorkflowState) bool {
	if w == nil || other == nil {
		return w == other
	}
	if w.Name != other.Name ||
		!w.RunHandles.Equal(other.RunHandles) ||
		w.TotalTokens != other.TotalTokens ||
		w.ToolCalls != other.ToolCalls ||
		w.DurationMs != other.DurationMs ||
		!slices.Equal(w.Phases, other.Phases) ||
		len(w.Agents) != len(other.Agents) {
		return false
	}
	for i := range w.Agents {
		if !w.Agents[i].Equal(other.Agents[i]) {
			return false
		}
	}
	return true
}

// WorkflowMemberStatusToSubagentStatus maps workflow member state to subagent status string.
func WorkflowMemberStatusToSubagentStatus(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "queued":
		return "spawning"
	case "completed":
		return "completed"
	case "failed":
		return "failed"
	case "cancelled":
		return "interrupted"
	default:
		return "running"
	}
}

// ResolveEffectiveWorkflowMemberStatus reconciles a workflow member's state when its coordinator has settled or been stopped.
func ResolveEffectiveWorkflowMemberStatus(coordStatus, memberState string, stopRequestedAtMs int64, prevStatus string) string {
	coordActive := coordStatus == "spawning" || coordStatus == "running" || coordStatus == "waiting"
	if (memberState == "queued" || memberState == "running") && !coordActive {
		switch coordStatus {
		case "failed":
			return "failed"
		case "interrupted":
			return "cancelled"
		default:
			return "completed"
		}
	}
	if memberState == "failed" && stopRequestedAtMs > 0 && prevStatus != "failed" {
		return "cancelled"
	}
	return memberState
}

func normalizeWorkflowMemberState(raw string, startedAt *int64) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "queued":
		return "queued"
	case "start":
		if startedAt == nil {
			return "queued"
		}
		return "running"
	case "", "running":
		return "running"
	case "done", "completed":
		return "completed"
	case "error", "failed":
		return "failed"
	case "cancelled", "canceled", "stopped":
		return "cancelled"
	default:
		return "running"
	}
}

func workflowMemberStateRank(st string) int {
	switch st {
	case "queued":
		return 1
	case "running":
		return 2
	case "completed", "failed", "cancelled":
		return 3
	default:
		return 0
	}
}

func findOrAssignWorkflowAgentIdx(agentsByIdx map[int]WorkflowAgent, maxAgentIdx *int, e WorkflowProgressEntry) int {
	if e.Index != nil && *e.Index >= 0 {
		return *e.Index
	}
	aid := strings.TrimSpace(e.AgentID)
	eid := strings.TrimSpace(e.ID)
	lbl := strings.TrimSpace(e.Label)
	for idx, existing := range agentsByIdx {
		if (aid != "" && existing.AgentID == aid) || (eid != "" && existing.AgentID == eid) || (lbl != "" && existing.Label == lbl) {
			return idx
		}
	}
	*maxAgentIdx++
	return *maxAgentIdx
}

func findOrAssignWorkflowPhaseIdx(phasesByIdx map[int]WorkflowPhase, maxPhaseIdx *int, e WorkflowProgressEntry) int {
	if e.Index != nil && *e.Index >= 0 {
		return *e.Index
	}
	title := strings.TrimSpace(e.Title)
	for idx, existing := range phasesByIdx {
		if existing.Title == title {
			return idx
		}
	}
	*maxPhaseIdx++
	return *maxPhaseIdx
}

func mergeWorkflowAgentEntry(agentsByIdx map[int]WorkflowAgent, maxAgentIdx *int, e WorkflowProgressEntry) {
	lbl := strings.TrimSpace(e.Label)
	if lbl == "" {
		lbl = strings.TrimSpace(e.AgentID)
	}
	if lbl == "" && e.Index != nil {
		lbl = "Agent " + strconv.Itoa(*e.Index+1)
	}
	if lbl == "" {
		return
	}
	idx := findOrAssignWorkflowAgentIdx(agentsByIdx, maxAgentIdx, e)
	nextState := normalizeWorkflowMemberState(e.State, e.StartedAt)
	next := WorkflowAgent{
		Index:       idx,
		Label:       lbl,
		State:       nextState,
		AgentID:     strings.TrimSpace(e.AgentID),
		PhaseTitle:  strings.TrimSpace(e.PhaseTitle),
		Model:       strings.TrimSpace(e.Model),
		Attempt:     max(1, e.Attempt),
		TotalTokens: e.effectiveTokens(),
		ToolCalls:   e.ToolCalls,
		DurationMs:  e.DurationMs,
		Prompt:      strings.TrimSpace(e.PromptPreview),
		Result:      strings.TrimSpace(e.ResultPreview),
	}
	if e.PhaseIndex != nil {
		v := *e.PhaseIndex
		next.PhaseIndex = &v
	}
	if e.QueuedAt != nil && *e.QueuedAt > 0 {
		next.QueuedAtMs = *e.QueuedAt
	}
	if e.StartedAt != nil && *e.StartedAt > 0 {
		next.StartedAtMs = *e.StartedAt
	}
	if nextState == "completed" || nextState == "failed" || nextState == "cancelled" {
		if e.CompletedAt != nil && *e.CompletedAt > 0 {
			next.CompletedAtMs = *e.CompletedAt
		} else if e.LastProgressAt != nil && *e.LastProgressAt > 0 {
			next.CompletedAtMs = *e.LastProgressAt
		}
	}
	prior, exists := agentsByIdx[idx]
	if !exists {
		agentsByIdx[idx] = next
		return
	}
	priorAttempt := max(1, prior.Attempt)
	if e.Attempt > 0 && e.Attempt < priorAttempt {
		return
	}
	restarted := e.Attempt > 0 && e.Attempt > priorAttempt
	if !restarted {
		curRank := workflowMemberStateRank(next.State)
		prevRank := workflowMemberStateRank(prior.State)
		if curRank < prevRank || (curRank == 3 && prevRank == 3 && next.State != prior.State) {
			return
		}
	}
	merged := mergePriorWorkflowAgentFields(next, prior, restarted)
	agentsByIdx[idx] = merged
}

func mergePriorWorkflowAgentFields(next, prior WorkflowAgent, restarted bool) WorkflowAgent {
	merged := next
	if prior.ChildSessionID != "" {
		merged.ChildSessionID = prior.ChildSessionID
	}
	if merged.PhaseIndex == nil && prior.PhaseIndex != nil {
		v := *prior.PhaseIndex
		merged.PhaseIndex = &v
	}
	if merged.PhaseTitle == "" {
		merged.PhaseTitle = prior.PhaseTitle
	}
	if restarted {
		return merged
	}
	if merged.AgentID == "" {
		merged.AgentID = prior.AgentID
	}
	if merged.Model == "" {
		merged.Model = prior.Model
	}
	if merged.Effort == "" {
		merged.Effort = prior.Effort
	}
	if merged.TotalTokens == 0 {
		merged.TotalTokens = prior.TotalTokens
	}
	if merged.ToolCalls == 0 {
		merged.ToolCalls = prior.ToolCalls
	}
	if merged.DurationMs == 0 {
		merged.DurationMs = prior.DurationMs
	}
	if merged.QueuedAtMs == 0 {
		merged.QueuedAtMs = prior.QueuedAtMs
	}
	if merged.StartedAtMs == 0 {
		merged.StartedAtMs = prior.StartedAtMs
	}
	if merged.CompletedAtMs == 0 {
		merged.CompletedAtMs = prior.CompletedAtMs
	}
	if merged.Prompt == "" {
		merged.Prompt = prior.Prompt
	}
	if merged.Result == "" {
		merged.Result = prior.Result
	}
	return merged
}

// MergeWorkflowProgress merges incoming `workflow_progress` frames, workflow name, handles, and usage
// into a sorted canonical WorkflowState while guarding against stale attempt/state regressions.
func MergeWorkflowProgress(
	prev *WorkflowState,
	name string,
	runHandles *WorkflowRunHandles,
	entries []WorkflowProgressEntry,
	usage *TaskUsage,
) *WorkflowState {
	cleanName := strings.TrimSpace(name)
	if prev == nil && cleanName == "" && runHandles == nil && len(entries) == 0 && usage == nil {
		return nil
	}
	out := &WorkflowState{}
	if prev != nil {
		out = prev.Clone()
	}
	if cleanName != "" && out.Name == "" {
		out.Name = cleanName
	}
	if runHandles != nil {
		if out.RunHandles == nil {
			out.RunHandles = &WorkflowRunHandles{}
		}
		if runHandles.RunID != "" {
			out.RunHandles.RunID = runHandles.RunID
		}
		if runHandles.TranscriptDir != "" {
			out.RunHandles.TranscriptDir = runHandles.TranscriptDir
		}
		if runHandles.ScriptPath != "" {
			out.RunHandles.ScriptPath = runHandles.ScriptPath
		}
	}

	phasesByIdx := make(map[int]WorkflowPhase, len(out.Phases))
	maxPhaseIdx := -1
	for _, p := range out.Phases {
		phasesByIdx[p.Index] = p
		if p.Index > maxPhaseIdx {
			maxPhaseIdx = p.Index
		}
	}
	agentsByIdx := make(map[int]WorkflowAgent, len(out.Agents))
	maxAgentIdx := -1
	for _, ag := range out.Agents {
		agentsByIdx[ag.Index] = ag
		if ag.Index > maxAgentIdx {
			maxAgentIdx = ag.Index
		}
	}

	for _, e := range entries {
		switch e.Type {
		case "workflow_phase":
			title := strings.TrimSpace(e.Title)
			if title == "" {
				continue
			}
			idx := findOrAssignWorkflowPhaseIdx(phasesByIdx, &maxPhaseIdx, e)
			phasesByIdx[idx] = WorkflowPhase{Index: idx, Title: title}
		case "workflow_agent":
			mergeWorkflowAgentEntry(agentsByIdx, &maxAgentIdx, e)
		}
	}

	if usage != nil {
		if usage.TotalTokens > 0 {
			out.TotalTokens = usage.TotalTokens
		}
		if usage.ToolUses > 0 {
			out.ToolCalls = usage.ToolUses
		}
		if usage.DurationMs > 0 {
			out.DurationMs = usage.DurationMs
		}
	}

	phases := make([]WorkflowPhase, 0, len(phasesByIdx))
	for _, p := range phasesByIdx {
		phases = append(phases, p)
	}
	sort.Slice(phases, func(i, j int) bool { return phases[i].Index < phases[j].Index })
	out.Phases = phases

	agents := make([]WorkflowAgent, 0, len(agentsByIdx))
	for _, ag := range agentsByIdx {
		agents = append(agents, ag)
	}
	sort.Slice(agents, func(i, j int) bool { return agents[i].Index < agents[j].Index })
	out.Agents = agents

	return out
}
