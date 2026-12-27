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

// leftByRun names the commit of what the nodes of a run left uncommitted in its
// folder, before other work is merged there or a copy is made of it.
const leftByRun = "Work of the Workflow run left uncommitted"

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

func (c roomCopies) Branch(ctx context.Context, projectID, dir, branch string) (string, error) {
	if err := c.keepRunsWork(ctx, projectID, dir); err != nil {
		return "", err
	}
	base, err := worktree.CurrentBase(ctx, dir)
	if err != nil {
		return "", err
	}
	return base, worktree.CreateRoomBranch(ctx, dir, branch, base)
}

// member finds the chat of a member, wherever it lives. One that has not
// worked here yet gets its loan of the project first.
func (c roomCopies) member(ctx context.Context, projectID string, mem agentproto.RoomMember) (agentproto.Session, agentproto.Project, error) {
	sess, proj, ok := c.chat(mem.SessionID)
	if !ok && mem.Computer != "" {
		// It has not worked here yet. The loan has to know its copy before
		// the chat asks for its folder.
		if _, err := c.svc.LendWorkspace(ctx, agentproto.AttachWorkspaceInput{
			SessionID: mem.SessionID, ChatHost: mem.Computer, ProjectID: projectID, Title: mem.Name,
		}); err != nil {
			return agentproto.Session{}, agentproto.Project{}, err
		}
		sess, proj, ok = c.chat(mem.SessionID)
	}
	if !ok {
		return agentproto.Session{}, agentproto.Project{}, fmt.Errorf("no session %s", mem.SessionID)
	}
	return sess, proj, nil
}

func (c roomCopies) Folder(projectID, from string) string {
	proj, found := c.svc.FindProject(projectID)
	sess, _, ok := c.chat(from)
	if dir := strings.TrimSpace(sess.WorktreePath); found && ok && dir != strings.TrimSpace(proj.RootPath) {
		return dir
	}
	return ""
}

func (c roomCopies) Share(ctx context.Context, projectID string, mem agentproto.RoomMember, dir string) error {
	sess, proj, err := c.member(ctx, projectID, mem)
	if err != nil || strings.TrimSpace(sess.WorktreePath) == dir {
		return err
	}
	return c.place(ctx, sess, proj, dir, "")
}

// place has a chat work in a checkout that is there. known is the branch it
// has when nothing can be asked there now.
func (c roomCopies) place(ctx context.Context, sess agentproto.Session, proj agentproto.Project, dir, known string) error {
	branch, err := worktree.CurrentBase(ctx, dir)
	if err != nil {
		branch = known
	}
	path, lease := "", ""
	if dir != proj.RootPath {
		path = dir
		if l := c.leaseOf(proj.ID, dir); l != nil {
			lease = l.ID
		}
	}
	return c.move(sess.ID, sess.WorktreePath, agentproto.SessionWorkspacePatch{WorktreePath: &path, WorktreeLeaseID: &lease, Branch: &branch})
}

// leaseOf is the worktree of a project at a path, when Kong made it.
func (c roomCopies) leaseOf(projectID, dir string) *agentsvc.WorktreeLease {
	if c.svc.Worktrees() == nil {
		return nil
	}
	for _, l := range c.svc.Worktrees().ListByProject(projectID) {
		if l.Path == dir {
			return &l
		}
	}
	return nil
}

// keepRunsWork commits what is not committed in dir when it is the folder of a
// Workflow run: that branch is Kong's own, so a hive that does a node of the
// run starts from all of it and finds it clean when its work comes in.
func (c roomCopies) keepRunsWork(ctx context.Context, projectID, dir string) error {
	if l := c.leaseOf(projectID, dir); l == nil || l.Origin != agentproto.WorktreeOriginFlow {
		return nil
	}
	_, err := worktree.CommitAll(ctx, dir, leftByRun)
	return err
}

func (c roomCopies) Give(ctx context.Context, projectID string, mem agentproto.RoomMember, branch, roomBranch string) error {
	mgr := c.svc.Worktrees()
	if mgr == nil {
		return errors.New("Kong's worktree engine is not running")
	}
	sess, proj, err := c.member(ctx, projectID, mem)
	if err != nil {
		return err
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
	sess, proj, ok := c.chat(sessionID)
	if !ok {
		return fmt.Errorf("no session %s", sessionID)
	}
	if from == "" {
		from = proj.RootPath
	}
	// Kong may have released a clean worktree meanwhile; it comes back from
	// its branch, base, before the chat's next turn.
	return c.place(ctx, sess, proj, from, base)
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
		return room.Merge{}, &room.BusyError{Chat: busy.Title, Dir: dir}
	}
	if err := c.keepRunsWork(ctx, projectID, dir); err != nil {
		return room.Merge{}, err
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
