//go:build !ios && !android

package claude

import (
	"bytes"
	"encoding/json"
	"kong/internal/agentsvc"
	"sort"
	"strconv"
	"strings"
)

type claudeTaskUsageFrame struct {
	TotalTokens int64 `json:"total_tokens"`
	ToolUses    int   `json:"tool_uses"`
	DurationMs  int64 `json:"duration_ms"`
}

// ParseWorkflowRunHandles extracts runId, transcriptDir, and scriptPath from
// Claude's local_workflow launch ACK tool_use_result payload.
func ParseWorkflowRunHandles(raw json.RawMessage) *agentsvc.SubagentWorkflowRunHandles {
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
	if json.Unmarshal(trimmed, &payload) != nil {
		return nil
	}
	if strings.TrimSpace(payload.TaskType) != "local_workflow" {
		return nil
	}
	h := &agentsvc.SubagentWorkflowRunHandles{
		RunID:         strings.TrimSpace(payload.RunID),
		TranscriptDir: strings.TrimSpace(payload.TranscriptDir),
		ScriptPath:    strings.TrimSpace(payload.ScriptPath),
	}
	if h.RunID == "" && h.TranscriptDir == "" && h.ScriptPath == "" {
		return nil
	}
	return h
}

// IsClaudeSubagentAsyncLaunchAck reports whether a tool_result only confirms
// async background launch rather than final subagent completion.
func IsClaudeSubagentAsyncLaunchAck(rawToolUseResult, rawContent json.RawMessage) bool {
	trimmed := bytes.TrimSpace(rawToolUseResult)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var obj struct {
			IsAsync bool   `json:"isAsync"`
			Status  string `json:"status"`
		}
		if json.Unmarshal(trimmed, &obj) == nil {
			if obj.IsAsync || strings.TrimSpace(obj.Status) == "async_launched" {
				return true
			}
		}
	}
	txt := strings.TrimSpace(extractClaudeToolContent(rawContent))
	return strings.HasPrefix(txt, "Async agent launched successfully.")
}

// ClaudeToolResultSettlesSubagent reports whether an Agent tool_result contains
// a synchronous final answer or error rather than an async launch handle.
func ClaudeToolResultSettlesSubagent(isError bool, rawToolUseResult, rawContent json.RawMessage) bool {
	if isError {
		return true
	}
	if ParseWorkflowRunHandles(rawToolUseResult) != nil {
		return false
	}
	return !IsClaudeSubagentAsyncLaunchAck(rawToolUseResult, rawContent)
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

func workflowMemberStatusToSubagentStatus(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "queued":
		return agentsvc.SubagentStatusSpawning
	case "completed":
		return agentsvc.SubagentStatusCompleted
	case "failed":
		return agentsvc.SubagentStatusFailed
	case "cancelled":
		return agentsvc.SubagentStatusInterrupted
	default:
		return agentsvc.SubagentStatusRunning
	}
}

func findOrAssignWorkflowAgentIdx(agentsByIdx map[int]agentsvc.SubagentWorkflowAgent, maxAgentIdx *int, e WorkflowProgressEntry) int {
	if e.Index != nil && *e.Index >= 0 {
		return *e.Index
	}
	aid := strings.TrimSpace(e.AgentID)
	eid := strings.TrimSpace(e.ID)
	lbl := strings.TrimSpace(e.Label)
	for idx, existing := range agentsByIdx {
		if aid != "" && existing.AgentID == aid {
			return idx
		}
		if eid != "" && existing.AgentID == eid {
			return idx
		}
		if lbl != "" && existing.Label == lbl {
			return idx
		}
	}
	*maxAgentIdx++
	return *maxAgentIdx
}

func findOrAssignWorkflowPhaseIdx(phasesByIdx map[int]agentsvc.SubagentWorkflowPhase, maxPhaseIdx *int, e WorkflowProgressEntry) int {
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

func mergeWorkflowAgentEntry(agentsByIdx map[int]agentsvc.SubagentWorkflowAgent, maxAgentIdx *int, e WorkflowProgressEntry) {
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
	next := agentsvc.SubagentWorkflowAgent{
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
	if !restarted {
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
	}
	agentsByIdx[idx] = merged
}

// MergeStructuredWorkflowProgress merges incoming workflow_progress frames,
// optional workflow name, filesystem handles, and aggregate task usage into a
// canonical sorted SubagentWorkflowMeta while guarding against attempt/state regressions.
func MergeStructuredWorkflowProgress(
	prev *agentsvc.SubagentWorkflowMeta,
	name string,
	runHandles *agentsvc.SubagentWorkflowRunHandles,
	entries []WorkflowProgressEntry,
	usage *claudeTaskUsageFrame,
) *agentsvc.SubagentWorkflowMeta {
	cleanName := strings.TrimSpace(name)
	if prev == nil && cleanName == "" && runHandles == nil && len(entries) == 0 && usage == nil {
		return nil
	}
	out := &agentsvc.SubagentWorkflowMeta{}
	if prev != nil {
		out = prev.Clone()
	}
	if cleanName != "" && out.Name == "" {
		out.Name = cleanName
	}
	if runHandles != nil {
		if out.RunHandles == nil {
			out.RunHandles = &agentsvc.SubagentWorkflowRunHandles{}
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

	phasesByIdx := make(map[int]agentsvc.SubagentWorkflowPhase, len(out.Phases))
	maxPhaseIdx := -1
	for _, p := range out.Phases {
		phasesByIdx[p.Index] = p
		if p.Index > maxPhaseIdx {
			maxPhaseIdx = p.Index
		}
	}
	agentsByIdx := make(map[int]agentsvc.SubagentWorkflowAgent, len(out.Agents))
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
			phasesByIdx[idx] = agentsvc.SubagentWorkflowPhase{Index: idx, Title: title}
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

	phases := make([]agentsvc.SubagentWorkflowPhase, 0, len(phasesByIdx))
	for _, p := range phasesByIdx {
		phases = append(phases, p)
	}
	sort.Slice(phases, func(i, j int) bool { return phases[i].Index < phases[j].Index })
	out.Phases = phases

	agents := make([]agentsvc.SubagentWorkflowAgent, 0, len(agentsByIdx))
	for _, ag := range agentsByIdx {
		agents = append(agents, ag)
	}
	sort.Slice(agents, func(i, j int) bool { return agents[i].Index < agents[j].Index })
	out.Agents = agents

	return out
}
