//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/sched/room"
	"kong/internal/agentsvc/worktree"
)

// maxRoomDiffBytes bounds the patch agent.room.diff returns.
const maxRoomDiffBytes = 512 * 1024

// roomCopies gives room members their own copies through Kong's worktree
// engine (docs/specs/hive.md 4.5). It is plain Git: no model, and the
// person's branch changes only when they bring a room's work in.
type roomCopies struct{ svc *agentsvc.Service }

var _ room.Copies = roomCopies{}

// chat finds a chat that works on a project here, wherever it lives.
func (c roomCopies) chat(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	if sess, proj, ok := c.svc.LentSession(sessionID); ok {
		return sess, proj, true
	}
	return c.svc.FindSession(sessionID)
}

func (c roomCopies) Ready(ctx context.Context, projectID, from string) (string, error) {
	if c.svc.Worktrees() == nil {
		return "", errors.New("Kong's worktree engine is not running")
	}
	proj, ok := c.svc.FindProject(projectID)
	if !ok {
		return "", fmt.Errorf("no project %s", projectID)
	}
	dir := proj.RootPath
	if sess, _, ok := c.chat(from); ok && strings.TrimSpace(sess.WorktreePath) != "" {
		dir = sess.WorktreePath
	}
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("the project has no folder on this computer")
	}
	return dir, worktree.RoomGitReady(ctx, dir)
}

func (c roomCopies) Branch(ctx context.Context, dir, branch string) (string, error) {
	base, err := worktree.CurrentBase(ctx, dir)
	if err != nil {
		return "", err
	}
	return base, worktree.CreateRoomBranch(ctx, dir, branch, base)
}

func (c roomCopies) Give(ctx context.Context, projectID string, mem agentproto.RoomMember, branch, roomBranch string) error {
	mgr := c.svc.Worktrees()
	if mgr == nil {
		return errors.New("Kong's worktree engine is not running")
	}
	sess, proj, ok := c.chat(mem.SessionID)
	if !ok && mem.Computer != "" {
		// It has not worked here yet. The loan has to know its copy before
		// the chat asks for its folder.
		if _, err := c.svc.LendWorkspace(ctx, agentproto.AttachWorkspaceInput{
			SessionID: mem.SessionID, ChatHost: mem.Computer, ProjectID: projectID, Title: mem.Name,
		}); err != nil {
			return err
		}
		sess, proj, ok = c.chat(mem.SessionID)
	}
	if !ok {
		return fmt.Errorf("no session %s", mem.SessionID)
	}
	lease, err := mgr.Acquire(ctx, agentsvc.WorktreeAcquireOptions{
		ProjectID:         proj.ID,
		ProjectRoot:       proj.RootPath,
		SessionID:         sess.ID,
		MemberName:        mem.Name,
		Origin:            agentproto.WorktreeOriginRoom,
		Branch:            branch,
		BaseRef:           roomBranch,
		UseBranchHashPath: true,
	})
	if err != nil {
		return err
	}
	err = c.move(sess.ID, sess.WorktreePath, agentproto.SessionWorkspacePatch{WorktreePath: &lease.Path, WorktreeLeaseID: &lease.ID, Branch: &lease.Branch})
	if err != nil {
		_ = mgr.Release(context.Background(), lease.ID, true)
	}
	return err
}

// copyOf is a member's own copy and the branch it has checked out.
func (c roomCopies) copyOf(ctx context.Context, sessionID string) (string, string, error) {
	sess, _, ok := c.chat(sessionID)
	if !ok {
		return "", "", fmt.Errorf("no session %s", sessionID)
	}
	dir := strings.TrimSpace(sess.WorktreePath)
	if dir == "" {
		return "", "", errors.New("the member has no own copy")
	}
	// Kong releases clean worktrees when it stops; the copy comes back from
	// its branch.
	if _, err := c.svc.RestoreMissingWorktree(ctx, sessionID); err != nil {
		return "", "", err
	}
	branch, err := worktree.CurrentBase(ctx, dir)
	return dir, branch, err
}

func (c roomCopies) Refresh(ctx context.Context, sessionID, roomBranch string) error {
	dir, _, err := c.copyOf(ctx, sessionID)
	if err != nil {
		return err
	}
	return worktree.FastForward(ctx, dir, roomBranch)
}

func (c roomCopies) Finish(ctx context.Context, sessionID, roomBranch, message string) (room.Merge, error) {
	dir, branch, err := c.copyOf(ctx, sessionID)
	if err != nil {
		return room.Merge{}, err
	}
	if _, err := worktree.CommitAll(ctx, dir, "Work left uncommitted: "+message); err != nil {
		return room.Merge{}, err
	}
	res, err := worktree.MergeBranch(ctx, dir, roomBranch, branch, message)
	if err != nil || len(res.Conflicts) > 0 {
		return room.Merge{Conflicts: res.Conflicts}, err
	}
	if res.Commit != "" {
		// The copy moves up to the room's newest work for its next task.
		_ = worktree.FastForward(ctx, dir, roomBranch)
	}
	return room.Merge{Commit: res.Commit, Files: res.Files}, nil
}

func (c roomCopies) Back(ctx context.Context, sessionID, from, base, roomBranch string) error {
	if sess, _, ok := c.chat(sessionID); !ok || strings.TrimSpace(sess.WorktreePath) == "" {
		return nil
	}
	dir, _, err := c.copyOf(ctx, sessionID)
	if err != nil {
		return err
	}
	if all, err := worktree.AllOn(ctx, dir, roomBranch); err != nil || !all {
		return err
	}
	_, proj, ok := c.chat(sessionID)
	if !ok {
		return fmt.Errorf("no session %s", sessionID)
	}
	if from == "" {
		from = proj.RootPath
	}
	branch, err := worktree.CurrentBase(ctx, from)
	if err != nil {
		// Kong released a clean worktree meanwhile; it comes back from its
		// branch before the chat's next turn.
		branch = base
	}
	path, lease := "", ""
	if from != proj.RootPath {
		path = from
		for _, l := range c.svc.Worktrees().ListByProject(proj.ID) {
			if l.Path == from {
				lease = l.ID
			}
		}
	}
	return c.move(sessionID, dir, agentproto.SessionWorkspacePatch{WorktreePath: &path, WorktreeLeaseID: &lease, Branch: &branch})
}

// move puts a chat that works in the folder was in another one, and tells its
// agent.
func (c roomCopies) move(sessionID, was string, to agentproto.SessionWorkspacePatch) error {
	to.ExpectedWorktreePath = &was
	updated, _, err := c.svc.UpdateSessionWorkspace(sessionID, to)
	if err != nil {
		return err
	}
	if gw := c.svc.Gateway(); gw != nil {
		if u, ok := gw.(interface{ UpdateSessionSnapshot(*agentproto.Session) }); ok {
			u.UpdateSessionSnapshot(&updated)
		}
	}
	return nil
}

func (c roomCopies) Diff(ctx context.Context, projectID, base, branch string) (agentproto.RoomDiff, error) {
	proj, ok := c.svc.FindProject(projectID)
	if !ok {
		return agentproto.RoomDiff{}, fmt.Errorf("no project %s", projectID)
	}
	files, patch, cut, err := worktree.BranchDiff(ctx, proj.RootPath, base, branch, maxRoomDiffBytes)
	return agentproto.RoomDiff{Files: files, Patch: patch, Cut: cut}, err
}

func (c roomCopies) BringIn(ctx context.Context, projectID, base, branch, message string) (room.Merge, error) {
	proj, ok := c.svc.FindProject(projectID)
	if !ok {
		return room.Merge{}, fmt.Errorf("no project %s", projectID)
	}
	// The work goes into the checkout of the branch the room started from.
	dir := proj.RootPath
	if base != "" && !looksLikeCommit(base) {
		where, err := worktree.CheckoutOf(ctx, proj.RootPath, base)
		if err != nil {
			return room.Merge{}, err
		}
		if where == "" {
			return room.Merge{}, fmt.Errorf("no folder has %s checked out; check it out to bring the room's work in", base)
		}
		dir = where
	}
	if busy, ok := c.svc.HasActiveTurnInCheckout(dir); ok {
		return room.Merge{}, fmt.Errorf("%q is working in %s; bring the work in once it rests", busy.Title, dir)
	}
	res, err := worktree.MergeIntoCheckout(ctx, dir, branch, message)
	return room.Merge{Commit: res.Commit, Files: res.Files, Conflicts: res.Conflicts}, err
}

func looksLikeCommit(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}
