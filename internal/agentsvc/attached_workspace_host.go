//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// AttachedWorkspaceHooks is what kongd does for a project whose folder one
// computer lends to a chat on another (docs/specs/chat-home.md 4).
type AttachedWorkspaceHooks struct {
	// TakeBack ends what the chat sessionID of another computer has from this
	// one, which unmounts it there.
	TakeBack func(sessionID string)
	// TurnEnded tells the computer that lends a session here its folder that
	// the turn is over. A session that borrows none is ignored.
	TurnEnded func(sessionID string)

	// MountPath returns where the folder that device lends to sessionID is
	// mounted here, also while it is not.
	MountPath func(device, sessionID, name string) string
	// Borrow asks device for the folder of a session here and mounts it. It
	// returns once the agent can work in it. Asking again keeps the mount.
	Borrow func(ctx context.Context, device string, in agentproto.AttachWorkspaceInput) (BorrowedFolder, error)
	// FolderThere tells that the folder device lends to a session here is
	// mounted, and that device was heard a moment ago.
	FolderThere func(device, sessionID string) bool
	// GiveBack takes the mount of a session here away.
	GiveBack func(sessionID string)
	// ProjectOn returns the project that device holds.
	ProjectOn func(ctx context.Context, device, projectID string) (agentproto.Project, error)
	// Checkout has device do something with a checkout of its project, and
	// NewWorktree has it make one.
	Checkout    func(ctx context.Context, device string, in agentproto.CheckoutInput) (agentproto.CheckoutOutput, error)
	NewWorktree func(ctx context.Context, device string, in agentproto.CreateWorktreeInput) (agentproto.CreateWorktreeOutput, error)
	// Files has device record or take back the files of a session here.
	Files func(ctx context.Context, device string, in agentproto.WorkspaceFilesInput) (agentproto.WorkspaceFilesOutput, error)
	// ProjectSetup asks the computer with the project of a session here what
	// the project sets up for an agent, and ProjectHook has it run a hook.
	ProjectSetup func(ctx context.Context, sessionID, engine string) (kongproto.ProjectSetup, error)
	ProjectHook  func(ctx context.Context, sessionID string, in kongproto.ProjectHookInput) (kongproto.ProjectHookOutput, error)
	// CheckLoan asks device what its chat sessionID does.
	CheckLoan func(ctx context.Context, device, sessionID string) (agentproto.LentStateInput, error)
}

// BorrowedFolder is a mounted folder of another computer.
type BorrowedFolder struct {
	agentproto.AttachWorkspaceOutput
	MountRoot string
}

// SetAttachedWorkspaceHooks installs what kongd does for lent folders.
func (s *Service) SetAttachedWorkspaceHooks(h AttachedWorkspaceHooks) {
	if s == nil {
		return
	}
	s.hooks.hookMu.Lock()
	s.hooks.attachedHooks = h
	s.hooks.hookMu.Unlock()
	s.store.setMountPath(h.MountPath)
	if h.Borrow != nil {
		s.resumeFolderWaits()
	}
}

func (s *Service) attachedHooks() AttachedWorkspaceHooks {
	if s == nil {
		return AttachedWorkspaceHooks{}
	}
	s.hooks.hookMu.RLock()
	h := s.hooks.attachedHooks
	s.hooks.hookMu.RUnlock()
	return h
}

// attachSessionWorkspace has the folder of a session that borrows its project
// ready for a turn in runtimeMode, which can be another mode than the session's.
func (s *Service) attachSessionWorkspace(ctx context.Context, sess agentproto.Session, runtimeMode string) (agentproto.Session, error) {
	if !sess.BorrowsProject() {
		return sess, nil
	}
	if att := sess.AttachedWorkspace; att != nil && att.Attachment != nil && att.Attachment.RuntimeMode == agentproto.NormalizeRuntimeMode(runtimeMode) {
		return sess, nil
	}
	sess, _, err := s.lendFolder(ctx, sess, runtimeMode)
	return sess, err
}

func (s *Service) attachedTurnEnded(sessionID string) {
	if h := s.attachedHooks(); h.TurnEnded != nil && !s.HasActiveTurn(sessionID) {
		h.TurnEnded(sessionID)
	}
}

// letGoOfFolder unmounts the folder of a session that is gone.
func (s *Service) letGoOfFolder(sessionID string) {
	s.forgetBorrowedProject(sessionID)
	s.forgetProjectFolder(sessionID)
	if h := s.attachedHooks(); h.GiveBack != nil {
		h.GiveBack(sessionID)
	}
}

// SetProjectExtraRoots updates a project's configured extra_roots and notifies subscribers.
func (s *Service) SetProjectExtraRoots(projectID string, extraRoots []kongproto.ExtraRoot) (agentproto.Project, agentproto.IndexSnapshot, error) {
	proj, snap, err := s.store.SetProjectExtraRoots(projectID, extraRoots)
	if err != nil {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return proj, s.withPendingCounts(snap), nil
}

// AttachedWorkspaceInstructions tells the agent of a session that borrows its
// project what runs on the computer with the project.
func AttachedWorkspaceInstructions(sess agentproto.Session) string {
	if sess.AttachedWorkspace == nil || sess.AttachedWorkspace.Attachment == nil {
		return ""
	}
	att := sess.AttachedWorkspace.Attachment
	var b strings.Builder
	b.WriteString("Remote Attached Workspace Environment:\n")
	b.WriteString("- Source code, Git repository, and toolchains remain on the Workspace Host (")
	b.WriteString(fmt.Sprintf("%s/%s, shell: %s", firstNonEmptyString(att.HostOS, "unknown"), firstNonEmptyString(att.HostArch, "unknown"), firstNonEmptyString(att.HostShell, "default")))
	b.WriteString(").\n")
	b.WriteString("- Files in your current directory are virtually mounted in-memory from the Workspace Host. Use standard file reads/edits for normal files.\n")
	b.WriteString("- NEVER run builds, tests, git commands, or full-repo grep locally on the mounted directory. ALWAYS execute builds, tests, and scripts via `workspace_exec`, repository searches via `workspace_search`, and Git actions via `workspace_git` so they run natively on the Workspace Host.\n")
	b.WriteString("- `service_*` and `device_*` calls automatically route back to the Workspace Host.\n")
	if len(att.ExtraRoots) > 0 {
		b.WriteString("- Authorized external host directories are projected read-only under `.kong-extra/<alias>` (also searchable via `workspace_search` root_alias):")
		for _, er := range att.ExtraRoots {
			roLabel := "read-only"
			if !er.ReadOnly {
				roLabel = "read-write"
			}
			b.WriteString(fmt.Sprintf(" %s (%s, %s)", er.Alias, er.Scope, roLabel))
		}
		b.WriteString(".\n")
	}
	return strings.TrimSpace(b.String())
}
