//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// This is the side of the computer a chat lives on when its project is on
// another one (docs/specs/chat-home.md 4). It takes the project's folder before
// a turn, keeps it while there is work, and gives it back when the chat is
// settled, archived or deleted.

// turnStopProjectAway is the reason kind of a turn that was stopped because
// the project's computer stayed away.
const turnStopProjectAway = "project_away"

// projectFolderWait is how long a turn waits for the project's computer to
// lend the folder and for the mount.
const projectFolderWait = 45 * time.Second

// ensureProjectReference makes sure this computer knows the project that
// device holds, so that a session can be created in it.
func (s *Service) ensureProjectReference(ctx context.Context, device, projectID string) (agentproto.Project, error) {
	h := s.attachedHooks()
	if h.Borrow == nil || h.MountPath == nil || h.ProjectOn == nil {
		return agentproto.Project{}, fmt.Errorf("%s: this computer cannot open folders of other computers", kongproto.ErrCodeMountUnavailable)
	}
	proj, err := h.ProjectOn(ctx, device, projectID)
	if err != nil {
		return agentproto.Project{}, err
	}
	if !proj.IsElsewhere() {
		return agentproto.Project{}, ErrProjectNotFound
	}
	if _, _, err := s.store.PutProjectReference(proj); err != nil {
		return agentproto.Project{}, err
	}
	return proj, nil
}

// takeProjectFolder asks the project's computer for the folder of sess and
// waits until it is mounted, so that the agent can work in it. It is called
// before every turn; a folder that is mounted already is kept.
func (s *Service) takeProjectFolder(ctx context.Context, sess agentproto.Session, runtimeMode string) (agentproto.Session, agentproto.Project, error) {
	h := s.attachedHooks()
	if h.Borrow == nil {
		return sess, agentproto.Project{}, fmt.Errorf("%s: this computer cannot open folders of other computers", kongproto.ErrCodeMountUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, projectFolderWait)
	defer cancel()
	got, err := h.Borrow(ctx, sess.ProjectHost, s.loanRequest(sess, runtimeMode))
	if err != nil {
		return sess, agentproto.Project{}, err
	}
	ref := agentproto.NewProjectReference(got.Project, sess.ProjectHost, got.Attachment.HostOS)
	if _, changed, err := s.store.PutProjectReference(ref); err == nil && changed {
		s.notifyIndexChanged(s.store.Snapshot())
	}
	att := got.Attachment
	att.CapabilityToken = "" // Only the mount needs it, and it has it.
	s.setMountPaths(sess.ID, got.MountRoot, got.Checkout, att.ExtraRoots)
	updated, snap, changed, err := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.AttachedWorkspace = &agentproto.AttachedWorkspaceState{MountRoot: got.MountRoot, Attachment: &att, Git: got.Git}
		st.Branch = got.Branch
		st.ActiveServiceCount = got.Services
		return true
	})
	if err != nil {
		return sess, agentproto.Project{}, err
	}
	if changed && (updated.Branch != sess.Branch || updated.ActiveServiceCount != sess.ActiveServiceCount) {
		s.notifyIndexChanged(snap)
	}
	return updated, projectSeenBy(&updated, ref), nil
}

// checkProjectFolder reports a project whose folder is gone. A folder on
// another computer is checked when it is taken.
func checkProjectFolder(proj agentproto.Project) error {
	if proj.IsElsewhere() {
		return nil
	}
	if _, err := os.Stat(proj.RootPath); err != nil {
		return fmt.Errorf("project directory unavailable: %w", err)
	}
	return nil
}

// withProjectFolder has the folder of sess mounted while do runs, for work of
// its agent outside a turn.
func (s *Service) withProjectFolder(ctx context.Context, sess agentproto.Session, proj agentproto.Project, do func(agentproto.Session, agentproto.Project) error) error {
	if err := checkProjectFolder(proj); err != nil {
		return err
	}
	if !borrowsItself(sess) {
		return do(sess, proj)
	}
	sess, proj, err := s.takeProjectFolder(ctx, sess, sess.RuntimeModeFor(""))
	if err != nil {
		return err
	}
	defer s.giveBackSettled([]agentproto.Session{sess})
	if err := s.ensureBorrowedProject(ctx, sess); err != nil {
		return err
	}
	return do(sess, proj)
}

func (s *Service) loanRequest(sess agentproto.Session, runtimeMode string) agentproto.AttachWorkspaceInput {
	return agentproto.AttachWorkspaceInput{
		SessionID:       sess.ID,
		ProjectID:       sess.ProjectID,
		Title:           sess.Title,
		RuntimeMode:     runtimeMode,
		RepoName:        lastPathElement(sess.MountRoot()),
		WorktreePath:    sess.WorktreePath,
		WorktreeLeaseID: sess.WorktreeLeaseID,
		Branch:          sess.Branch,
		ToldAtMs:        s.currentTime().UnixMilli(),
	}
}

// LoanRequest is what this computer asks the project's computer for when the
// folder of a session has to be lent again, for example after that computer
// restarted.
func (s *Service) LoanRequest(sessionID string) (agentproto.AttachWorkspaceInput, bool) {
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok || sess.ProjectHost == "" || sess.ArchivedAt != nil {
		return agentproto.AttachWorkspaceInput{}, false
	}
	mode := sess.RuntimeModeFor("")
	if att := sess.AttachedWorkspace; att != nil && att.Attachment != nil && att.Attachment.RuntimeMode != "" {
		mode = att.Attachment.RuntimeMode
	}
	return s.loanRequest(sess, mode), true
}

// borrowsItself reports whether sess took the folder it works in. A child that
// runs inside its parent's agent uses the parent's.
func borrowsItself(sess agentproto.Session) bool {
	return sess.ProjectHost != "" && sess.ProviderSubagent == nil
}

// giveBackSettled gives the folders of settled sessions back. The next message
// takes them again, at the same path. A session that still has something to do
// keeps its folder until that is over.
func (s *Service) giveBackSettled(sessions []agentproto.Session) {
	for _, sess := range sessions {
		if sess.SettledAt == nil || !borrowsItself(sess) || s.sessionNeedsFolder(sess.ID) {
			continue
		}
		s.closeLiveProviderSession(sess.ID)
		s.giveBackProjectFolder(sess)
		s.tellProjectHost(sess, false)
	}
}

func (s *Service) sessionNeedsFolder(sessionID string) bool {
	return s.hasActiveOrStartingTurn(sessionID) || s.hasQueuedTurns(sessionID) || s.hasBackgroundWorkForSession(sessionID, time.Now())
}

func (s *Service) giveBackProjectFolder(sess agentproto.Session) {
	s.forgetBorrowedProject(sess.ID)
	if h := s.attachedHooks(); h.GiveBack != nil && borrowsItself(sess) {
		h.GiveBack(sess.ID)
	}
}

// tellProjectHost tells the project's computer what became of a session here.
// It arrives also when that computer is off now.
func (s *Service) tellProjectHost(sess agentproto.Session, removeWorktree bool) {
	if !borrowsItself(sess) {
		return
	}
	state := s.LoanState(sess.ID)
	state.RemoveWorktree = removeWorktree && state.State == agentproto.LentWorkspaceDeleted
	if err := s.sendPeerNote(sess.ProjectHost, agentproto.PeerNoteLoanState, state); err != nil {
		s.diagEvent("lent_workspace", "note_failed", map[string]any{"session_id": sess.ID, "error": err.Error()})
	}
}

// LoanState is what the project's computer has to know about a session here.
func (s *Service) LoanState(sessionID string) agentproto.LentStateInput {
	out := agentproto.LentStateInput{SessionID: sessionID, State: agentproto.LentWorkspaceDeleted, ToldAtMs: s.currentTime().UnixMilli()}
	out.SinceMs = out.ToldAtMs
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok || !borrowsItself(sess) {
		return out
	}
	out.Title = sess.Title
	out.Working = s.sessionNeedsFolder(sess.ID)
	switch {
	case sess.ArchivedAt != nil:
		out.State, out.SinceMs = agentproto.LentWorkspaceArchived, *sess.ArchivedAt
	case sess.SettledAt != nil:
		out.State, out.SinceMs = agentproto.LentWorkspaceSettled, *sess.SettledAt
	default:
		out.State = agentproto.LentWorkspaceInUse
	}
	return out
}

// ProjectHostAway stops the turn of a session here whose project is on a
// computer that has not answered for as long as it lends a folder. device is
// that computer's name.
func (s *Service) ProjectHostAway(sessionID, device string) {
	turnID := s.activeTurn(sessionID)
	if turnID == "" {
		return
	}
	s.diagEvent("lent_workspace", "host_away", map[string]any{"session_id": sessionID, "turn_id": turnID})
	s.stopTurnBecause(sessionID, turnID, turnStopProjectAway,
		fmt.Sprintf("Stopped because %s has not answered for %d minutes. The project's files are on that computer.", device, int(lentHeardFor.Minutes())), nil)
}

// ProjectFolderWithdrawn is called when the project's computer does not lend
// the folder of a session here any more. The chat stays, and its next message
// asks again.
func (s *Service) ProjectFolderWithdrawn(sessionID, device string) {
	if turnID := s.activeTurn(sessionID); turnID != "" {
		s.stopTurnBecause(sessionID, turnID, turnStopProjectAway,
			fmt.Sprintf("Stopped because %s does not share the project's folder any more.", device), nil)
	}
	s.closeLiveProviderSession(sessionID)
}

// applyLoanChanged takes in what the project's computer says about the
// checkout of a chat here.
func (s *Service) applyLoanChanged(_ context.Context, from string, in agentproto.LoanChanged) error {
	_, snap, changed, err := s.store.UpdateSessionAny(in.SessionID, true, func(st *agentproto.Session) bool {
		if st.ProjectHost != from ||
			st.WorktreePath == in.WorktreePath && st.WorktreeLeaseID == in.WorktreeLeaseID && st.Branch == in.Branch && st.ActiveServiceCount == in.Services {
			return false
		}
		if st.WorktreePath != in.WorktreePath {
			st.TaskFolderRoot = ""
		}
		st.WorktreePath, st.WorktreeLeaseID = in.WorktreePath, in.WorktreeLeaseID
		st.Branch, st.ActiveServiceCount = in.Branch, in.Services
		return true
	})
	if errors.Is(err, ErrSessionNotFound) {
		return nil
	}
	if err == nil && changed {
		s.notifyIndexChanged(snap)
	}
	return err
}

// applyProjectRemoved archives the chats here that work on a project another
// computer removed, as removing it does there.
func (s *Service) applyProjectRemoved(ctx context.Context, from string, in agentproto.ProjectRemoved) error {
	changed := false
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.ProjectID != in.ProjectID || sess.ProjectHost != from || sess.ArchivedAt != nil || strings.TrimSpace(sess.Lineage.ParentSessionID) != "" {
			continue
		}
		if _, err := s.archiveSession(ctx, sess.ID, false); err != nil && !errors.Is(err, ErrSessionNotFound) {
			return err
		}
		changed = true
	}
	if changed {
		s.notifyIndexChanged(s.store.Snapshot())
	}
	return nil
}
