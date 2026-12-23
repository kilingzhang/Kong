package agentproto

import (
	"strings"

	"kong/internal/kongproto"
)

// AttachedWorkspaceState is the project's folder as another computer lends it
// to a session here.
type AttachedWorkspaceState struct {
	Attachment *kongproto.WorkspaceAttachment `json:"attachment,omitempty"`
	// MountRoot is where the folder is mounted on this computer.
	MountRoot string `json:"mount_root,omitempty"`
	// Git tells whether the project is a Git repository.
	Git bool `json:"git,omitempty"`
}

// Clone returns a deep copy of AttachedWorkspaceState.
func (a *AttachedWorkspaceState) Clone() *AttachedWorkspaceState {
	if a == nil {
		return nil
	}
	out := *a
	out.Attachment = a.Attachment.Clone()
	return &out
}

// MountRoot is where the folder of a borrowed project is on this computer. It
// is empty for a project this computer holds.
func (s Session) MountRoot() string {
	if s.AttachedWorkspace == nil {
		return ""
	}
	return s.AttachedWorkspace.MountRoot
}

// ToWire returns a cloned WorkspaceAttachment lease payload when present.
func (a *AttachedWorkspaceState) ToWire() *kongproto.WorkspaceAttachment {
	if a == nil || a.Attachment == nil {
		return nil
	}
	return a.Attachment.Clone()
}

// NamedComputer is the computer that a choice names, or "" when it names none
// or the one that reads it.
func NamedComputer(serverID string) string {
	serverID = strings.TrimSpace(serverID)
	if strings.EqualFold(serverID, "local") || strings.EqualFold(serverID, "self") {
		return ""
	}
	return serverID
}
