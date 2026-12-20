//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// AttachedWorkspaceHooks integrates Host A wsfs lease minting and Runner B
// virtual filesystem mount/unmount lifecycle without importing kongd.
type AttachedWorkspaceHooks struct {
	AttachLease func(ctx context.Context, sessionID, runtimeMode, workRoot, repoName string, extraRoots []kongproto.ExtraRoot) (*kongproto.WorkspaceAttachment, error)
	Mount       func(ctx context.Context, att kongproto.WorkspaceAttachment) (mountRoot string, err error)
	// TurnEnded tells the lease of sessionID that its turn is over. A session
	// without a lease is ignored.
	TurnEnded func(sessionID string)
	// Unmount lets go of the mount a closed session worked on.
	Unmount func(sessionID string)
	// Release removes a mount no session uses.
	Release func(attachmentID string)
}

// SetAttachedWorkspaceHooks installs the workspace attachment lease and mount callbacks.
func (s *Service) SetAttachedWorkspaceHooks(h AttachedWorkspaceHooks) {
	if s == nil {
		return
	}
	s.hooks.hookMu.Lock()
	s.hooks.attachedHooks = h
	s.hooks.hookMu.Unlock()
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

func (s *Service) createEphemeralAttachedSession(ctx context.Context, opts agentproto.CreateSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	if opts.AttachedWorkspace == nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, fmt.Errorf("attached_workspace is required")
	}
	h := s.attachedHooks()
	if h.Mount == nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, fmt.Errorf("%s: virtual workspace mounter is unavailable on this device", kongproto.ErrCodeMountUnavailable)
	}
	mountRoot, err := h.Mount(ctx, *opts.AttachedWorkspace)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	sess, snap, err := s.store.CreateEphemeralAttachedSession(opts, mountRoot)
	if err != nil {
		if h.Release != nil {
			h.Release(opts.AttachedWorkspace.AttachmentID)
		}
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return sess, snap, nil
}

func isRemoteTargetServerID(serverID string) bool {
	sid := strings.TrimSpace(serverID)
	return sid != "" && !strings.EqualFold(sid, "local") && !strings.EqualFold(sid, "self")
}

func attachedStateFromCreateOpts(opts agentproto.CreateSessionOptions) *agentproto.AttachedWorkspaceState {
	if opts.AttachedWorkspace != nil {
		return &agentproto.AttachedWorkspaceState{
			Mode:       kongproto.WorkspaceAttachModeAttach,
			Ephemeral:  true,
			Attachment: opts.AttachedWorkspace.Clone(),
		}
	}
	mode := strings.TrimSpace(opts.WorkspaceAttachMode)
	if mode == "" && opts.UserSelection != nil {
		mode = strings.TrimSpace(opts.UserSelection.WorkspaceAttachMode)
	}
	serverID := ""
	if opts.UserSelection != nil {
		serverID = opts.UserSelection.ServerID
	}
	if mode == "" && isRemoteTargetServerID(serverID) {
		mode = kongproto.WorkspaceAttachModeAttach
	}
	if mode == kongproto.WorkspaceAttachModeAttach {
		return &agentproto.AttachedWorkspaceState{
			Mode: kongproto.WorkspaceAttachModeAttach,
		}
	}
	if mode == kongproto.WorkspaceAttachModeRemoteNative {
		return &agentproto.AttachedWorkspaceState{
			Mode: kongproto.WorkspaceAttachModeRemoteNative,
		}
	}
	return nil
}

// AttachedSessionChecker is implemented by the driver that runs sessions on
// other computers.
type AttachedSessionChecker interface {
	// AttachedSessionReady reports whether serverID still has the session and
	// works on the workspace of att, as a member of the same room.
	AttachedSessionReady(ctx context.Context, serverID, nativeThreadID string, att kongproto.WorkspaceAttachment) (bool, error)
}

// attachSessionWorkspace shares the project with the computer that runs the
// turn, and returns the session with its lease.
//
// The turn fails when the project cannot be shared: the agent must never end up
// in a folder of its own. A remote session that no longer works on the shared
// project is forgotten, so the turn opens a new one that is told what came
// before.
func (s *Service) attachSessionWorkspace(ctx context.Context, sess agentproto.Session, proj agentproto.Project, cwd string, profile agentproto.ExecutionProfile, runtimeMode string) (agentproto.Session, error) {
	if !isRemoteTargetServerID(profile.ServerID) {
		return sess, nil
	}
	mode := strings.TrimSpace(profile.WorkspaceAttachMode)
	if sess.AttachedWorkspace != nil && sess.AttachedWorkspace.Mode != "" {
		mode = sess.AttachedWorkspace.Mode
	}
	if mode == kongproto.WorkspaceAttachModeRemoteNative {
		return sess, nil
	}
	h := s.attachedHooks()
	if h.AttachLease == nil {
		return sess, fmt.Errorf("%s: this computer cannot share its projects", kongproto.ErrCodeMountUnavailable)
	}
	att, err := h.AttachLease(ctx, sess.ID, runtimeMode, cwd, firstNonEmptyString(strings.TrimSpace(proj.Name), filepath.Base(cwd)), proj.ExtraRoots)
	if err != nil {
		return sess, fmt.Errorf("share the project with the other computer: %w", err)
	}
	if sess.Schedulers.Room != nil {
		att.Room = sess.Schedulers.Room.RoomID
	}
	lost, err := s.lostAttachedThread(ctx, sess, profile, *att)
	if err != nil {
		return sess, err
	}
	if lost != "" {
		s.closeLiveProviderSession(sess.ID)
	}
	updated, _, _, err := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.AttachedWorkspace = &agentproto.AttachedWorkspaceState{
			Mode:       kongproto.WorkspaceAttachModeAttach,
			Attachment: att,
		}
		if lost != "" {
			st.ForgetProviderThread(lost)
		}
		return true
	})
	if err != nil {
		return sess, err
	}
	return updated, nil
}

// lostAttachedThread returns the remote session profile would go on with when
// that session cannot work on the workspace of att any more: its computer
// restarted, this one did and the lease is a new one, or the session joined or
// left a room since, so the remote session offers the wrong room tools.
func (s *Service) lostAttachedThread(ctx context.Context, sess agentproto.Session, profile agentproto.ExecutionProfile, att kongproto.WorkspaceAttachment) (string, error) {
	profile = agentproto.NormalizeExecutionProfile(profile)
	thread, ok := sess.NativeThreadIDForInstance(profile.Driver, profile.ProviderInstanceID, profile.ServerID)
	if !ok {
		return "", nil
	}
	drv, ok := s.DriverForProfile(profile)
	if !ok {
		return "", nil
	}
	checker, ok := drv.(AttachedSessionChecker)
	if !ok {
		return "", nil
	}
	ready, err := checker.AttachedSessionReady(ctx, profile.ServerID, thread.NativeThreadID, att)
	if err != nil || ready {
		return "", err
	}
	return thread.NativeThreadID, nil
}

func (s *Service) attachedTurnEnded(sessionID string) {
	if h := s.attachedHooks(); h.TurnEnded != nil && !s.HasActiveTurn(sessionID) {
		h.TurnEnded(sessionID)
	}
}

func (s *Service) cleanupAttachedWorkspaceSession(sessionID string) {
	if h := s.attachedHooks(); h.Unmount != nil {
		h.Unmount(sessionID)
	}
	s.removeAttachedMedia(sessionID)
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

// AttachedWorkspaceInstructions builds persistent tool-routing instructions injected
// for Runner B sessions operating on a virtually attached remote workspace.
func AttachedWorkspaceInstructions(sess agentproto.Session, _ agentproto.Project) string {
	if !sess.HasAttachedWorkspace() || sess.AttachedWorkspace == nil || sess.AttachedWorkspace.Attachment == nil {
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
