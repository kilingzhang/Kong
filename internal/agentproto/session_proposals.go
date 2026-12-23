package agentproto

import (
	"kong/internal/kongproto"
	"strings"
)

const (
	// TurnItemKindSessionProposal renders an interactive proposed-session card inside the chat timeline.
	TurnItemKindSessionProposal = "session_proposal"
	// SessionEventSessionProposal notifies clients that a proposed session card was created or updated.
	SessionEventSessionProposal = "session_proposal_updated"

	SessionProposalPending   = "pending"
	SessionProposalStarted   = "started"
	SessionProposalDismissed = "dismissed"
)

// SessionProposalTurnItemID returns the canonical TurnItem.ID for a session proposal card.
func SessionProposalTurnItemID(proposalID string) string {
	id := strings.TrimSpace(proposalID)
	if id == "" {
		return ""
	}
	return "session-proposal:" + id
}

// SessionProposalMeta holds the persisted metadata and lifecycle state for a proposed session card.
type SessionProposalMeta struct {
	ProposalID         string                        `json:"proposal_id"`
	CallerSessionID    string                        `json:"caller_session_id,omitempty"`
	TurnID             string                        `json:"turn_id,omitempty"`
	ProjectID          string                        `json:"project_id,omitempty"`
	ProjectRoot        string                        `json:"project_root,omitempty"`
	Title              string                        `json:"title"`
	TLDR               string                        `json:"tldr,omitempty"`
	Prompt             string                        `json:"prompt,omitempty"`
	Context            string                        `json:"context,omitempty"` // "fresh" | "fork"
	SourceSessionID    string                        `json:"source_session_id,omitempty"`
	Background         string                        `json:"background,omitempty"`
	Agent              string                        `json:"agent,omitempty"`
	Model              string                        `json:"model,omitempty"`
	ReasoningEffort    string                        `json:"reasoning_effort,omitempty"`
	RuntimeMode        string                        `json:"runtime_mode,omitempty"`
	UseWorktree        bool                          `json:"use_worktree,omitempty"`
	SourceBranch       string                        `json:"source_branch,omitempty"`
	BranchName         string                        `json:"branch_name,omitempty"`
	ServerID           string                        `json:"server_id,omitempty"`
	DeviceRequirements *kongproto.DeviceRequirements `json:"device_requirements,omitempty"`
	WakeWhenDone       bool                          `json:"wake_when_done,omitempty"`
	Offer              bool                          `json:"offer,omitempty"`
	DismissReason      string                        `json:"dismiss_reason,omitempty"`
	Status             string                        `json:"status"` // "pending" | "started" | "dismissed"
	CreatedSessionID   string                        `json:"created_session_id,omitempty"`
	CreatedAtMs        int64                         `json:"created_at_ms,omitempty"`
	UpdatedAtMs        int64                         `json:"updated_at_ms,omitempty"`
}

// Clone returns a deep copy of m.
func (m *SessionProposalMeta) Clone() *SessionProposalMeta {
	if m == nil {
		return nil
	}
	cp := *m
	cp.DeviceRequirements = CloneDeviceRequirements(m.DeviceRequirements)
	return &cp
}
