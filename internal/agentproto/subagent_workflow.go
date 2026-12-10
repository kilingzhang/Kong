package agentproto

import (
	"slices"
	"strings"
)

// SubagentWorkflowRunHandles stores filesystem locations reported by Claude's
// local_workflow launch ACK for reading incremental member transcripts.
type SubagentWorkflowRunHandles struct {
	RunID         string `json:"run_id,omitempty"`
	TranscriptDir string `json:"transcript_dir,omitempty"`
	ScriptPath    string `json:"script_path,omitempty"`
}

// Clone returns a deep copy of h, or nil when h is nil.
func (h *SubagentWorkflowRunHandles) Clone() *SubagentWorkflowRunHandles {
	if h == nil {
		return nil
	}
	cp := *h
	return &cp
}

// Equal reports whether h and other carry identical handle fields.
func (h *SubagentWorkflowRunHandles) Equal(other *SubagentWorkflowRunHandles) bool {
	if h == nil || other == nil {
		return h == other
	}
	return *h == *other
}

// SubagentWorkflowPhase describes one ordered phase inside a local_workflow run.
type SubagentWorkflowPhase struct {
	Index int    `json:"index"`
	Title string `json:"title"`
}

// SubagentWorkflowAgent describes one member agent inside a local_workflow run.
type SubagentWorkflowAgent struct {
	Index          int    `json:"index"`
	Label          string `json:"label"`
	State          string `json:"state"` // "queued" | "running" | "completed" | "failed" | "cancelled"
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
func (a SubagentWorkflowAgent) Clone() SubagentWorkflowAgent {
	cp := a
	if a.PhaseIndex != nil {
		v := *a.PhaseIndex
		cp.PhaseIndex = &v
	}
	return cp
}

// Equal reports whether a and b have identical workflow member state.
func (a SubagentWorkflowAgent) Equal(b SubagentWorkflowAgent) bool {
	return a.Index == b.Index &&
		a.Label == b.Label &&
		a.State == b.State &&
		a.AgentID == b.AgentID &&
		a.ChildSessionID == b.ChildSessionID &&
		equalIntPtr(a.PhaseIndex, b.PhaseIndex) &&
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

func equalIntPtr(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// SubagentWorkflowMeta holds structured phase, member, and telemetry state for
// a Claude local_workflow coordinator subagent.
type SubagentWorkflowMeta struct {
	Name        string                      `json:"name,omitempty"`
	RunHandles  *SubagentWorkflowRunHandles `json:"run_handles,omitempty"`
	Phases      []SubagentWorkflowPhase     `json:"phases,omitempty"`
	Agents      []SubagentWorkflowAgent     `json:"agents,omitempty"`
	TotalTokens int64                       `json:"total_tokens,omitempty"`
	ToolCalls   int                         `json:"tool_calls,omitempty"`
	DurationMs  int64                       `json:"duration_ms,omitempty"`
}

// Clone returns a deep copy of w, or nil when w is nil.
func (w *SubagentWorkflowMeta) Clone() *SubagentWorkflowMeta {
	if w == nil {
		return nil
	}
	cp := *w
	cp.RunHandles = w.RunHandles.Clone()
	if len(w.Phases) > 0 {
		cp.Phases = slices.Clone(w.Phases)
	}
	if len(w.Agents) > 0 {
		cp.Agents = make([]SubagentWorkflowAgent, len(w.Agents))
		for i, ag := range w.Agents {
			cp.Agents[i] = ag.Clone()
		}
	}
	return &cp
}

// Equal reports whether w and other represent identical structured workflow state.
func (w *SubagentWorkflowMeta) Equal(other *SubagentWorkflowMeta) bool {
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

// ProjectForWire returns a compact wire copy of w with filesystem RunHandles
// stripped and per-member prompts/results bounded for index broadcasts.
func (w *SubagentWorkflowMeta) ProjectForWire(settled bool) *SubagentWorkflowMeta {
	if w == nil {
		return nil
	}
	cp := w.Clone()
	cp.RunHandles = nil
	for i := range cp.Agents {
		if settled {
			cp.Agents[i].Prompt = ""
			cp.Agents[i].Result = PreviewMarkdownSourceWithBudget(cp.Agents[i].Result, wireSettledSubagentResultMaxRunes)
		} else {
			cp.Agents[i].Prompt = PreviewMarkdownSourceWithBudget(cp.Agents[i].Prompt, wireSubagentPromptMaxRunes)
			cp.Agents[i].Result = PreviewMarkdownSourceWithBudget(cp.Agents[i].Result, wireSubagentResultMaxRunes)
		}
	}
	return cp
}

// IsWorkflowMemberSettled reports whether state represents a terminal workflow member state.
func IsWorkflowMemberSettled(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "completed", "failed", "cancelled":
		return true
	default:
		return false
	}
}
