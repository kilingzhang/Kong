package agentproto

import (
	"slices"
	"strings"

	"kong/internal/kongproto"
)

// EphemeralProjectPrefix begins the ID of a project that exists only in memory,
// for the copy of a session on the computer that runs its agent.
const EphemeralProjectPrefix = "proj-ephemeral-"

// IsEphemeralProjectID reports whether projectID is such a project.
func IsEphemeralProjectID(projectID string) bool {
	return strings.HasPrefix(strings.TrimSpace(projectID), EphemeralProjectPrefix)
}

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

// TargetServerID returns the device the session was created to run its agent
// on, or "" when the computer that holds the session runs it.
func (s Session) TargetServerID() string {
	serverID := strings.TrimSpace(s.UserSelection.ServerID)
	if strings.EqualFold(serverID, "local") || strings.EqualFold(serverID, "self") {
		return ""
	}
	return serverID
}

// UsesRunnersOwnCopy reports whether the agent works on the copy of the project
// that the computer it runs on already has, instead of on the project itself.
func (s Session) UsesRunnersOwnCopy() bool {
	mode := s.UserSelection.WorkspaceAttachMode
	if s.AttachedWorkspace != nil && s.AttachedWorkspace.Mode != "" {
		mode = s.AttachedWorkspace.Mode
	}
	return mode == kongproto.WorkspaceAttachModeRemoteNative
}

// IsRunnerCopy reports whether the session only runs the agent of a session on
// another computer. People see that one, so no list shows the copy. It also
// holds for what the copy itself started, such as a subagent.
func (s Session) IsRunnerCopy() bool {
	return IsEphemeralProjectID(s.ProjectID)
}

// withoutRunnerCopies leaves out the sessions that only run an agent for
// another computer, and their projects.
func withoutRunnerCopies(snap IndexSnapshot) IndexSnapshot {
	if !slices.ContainsFunc(snap.Projects, func(p Project) bool { return IsEphemeralProjectID(p.ID) }) {
		return snap
	}
	snap.Projects = slices.DeleteFunc(slices.Clone(snap.Projects), func(p Project) bool { return IsEphemeralProjectID(p.ID) })
	snap.Sessions = slices.DeleteFunc(slices.Clone(snap.Sessions), Session.IsRunnerCopy)
	snap.ArchivedSessions = slices.DeleteFunc(slices.Clone(snap.ArchivedSessions), Session.IsRunnerCopy)
	return snap
}

// HasAttachedWorkspace reports whether this session is bound to a host workspace attachment lease.
func (s Session) HasAttachedWorkspace() bool {
	return s.AttachedWorkspace != nil && s.AttachedWorkspace.Attachment != nil
}

// RunsForWorkspaceHost reports whether this session is the agent runner's
// copy of a session whose project is on another computer. The workspace
// host's own session holds the same lease and is not one.
func (s Session) RunsForWorkspaceHost() bool {
	return s.IsEphemeral() && s.HasAttachedWorkspace()
}
