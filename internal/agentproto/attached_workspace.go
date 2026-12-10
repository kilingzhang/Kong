package agentproto

import "kong/internal/kongproto"

// AttachedWorkspaceState holds remote attached workspace metadata on a Session.
type AttachedWorkspaceState struct {
	Mode       string                         `json:"mode,omitempty"` // "" | "attach" | "remote_native"
	Ephemeral  bool                           `json:"ephemeral,omitempty"`
	Attachment *kongproto.WorkspaceAttachment `json:"attachment,omitempty"`
}

// Clone returns a deep copy of AttachedWorkspaceState.
func (a *AttachedWorkspaceState) Clone() *AttachedWorkspaceState {
	if a == nil {
		return nil
	}
	return &AttachedWorkspaceState{
		Mode:       a.Mode,
		Ephemeral:  a.Ephemeral,
		Attachment: a.Attachment.Clone(),
	}
}

// ToWire returns a cloned WorkspaceAttachment lease payload when present.
func (a *AttachedWorkspaceState) ToWire() *kongproto.WorkspaceAttachment {
	if a == nil || a.Attachment == nil {
		return nil
	}
	return a.Attachment.Clone()
}

// IsEphemeral reports whether this session requires zero-persistence cleanup on runners.
func (s Session) IsEphemeral() bool {
	return s.AttachedWorkspace != nil && s.AttachedWorkspace.Ephemeral
}

// HasAttachedWorkspace reports whether this session is bound to a host workspace attachment lease.
func (s Session) HasAttachedWorkspace() bool {
	return s.AttachedWorkspace != nil && s.AttachedWorkspace.Attachment != nil
}
