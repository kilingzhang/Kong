//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/worktree"
)

// ownCopyRoom is how much of the disk has to be free for another copy.
const ownCopyRoom = 15 << 30

// ownCopies gives the work Bots take up themselves its copies of projects
// through Kong's worktree engine (docs/specs/bot-initiative.md, section 5).
type ownCopies struct {
	svc  *agentsvc.Service
	free func(dir string) uint64 // bytes, 0 when nobody knows
}

var _ agentsvc.OwnCopies = ownCopies{}

func (c ownCopies) Dir(workID string) (string, error) {
	mgr, ok := c.svc.Worktrees().(*worktree.Manager)
	if !ok || mgr == nil {
		return "", errors.New("Kong's worktree engine is not running")
	}
	home, _ := os.UserHomeDir()
	root, ok := worktree.ResolveWorktreesDirectory(mgr.WorktreeSettingsSnapshot().WorktreesDirectory, mgr.RootDir(), home)
	if !ok {
		root = mgr.RootDir()
	}
	return filepath.Join(root, filepath.Base(workID)), nil
}

func (c ownCopies) Make(ctx context.Context, workID string, p agentproto.Project, branch string) (agentproto.OwnWorkCopy, error) {
	dir, err := c.Dir(workID)
	if err != nil {
		return agentproto.OwnWorkCopy{}, err
	}
	if has, err := worktree.HasCommit(ctx, p.RootPath); err != nil || !has {
		return agentproto.OwnWorkCopy{}, errors.Join(err, fmt.Errorf("%s has no Git repository with a commit to begin from. Work on a copy of its files in your own folder", p.Name))
	}
	if free := c.free(filepath.Dir(dir)); free > 0 && free < ownCopyRoom {
		return agentproto.OwnWorkCopy{}, fmt.Errorf("only %d GB of the disk are free, and a copy of a project needs %d. End this with a draft of the change, and tell the user in a few words that the disk is too full for more", free>>30, ownCopyRoom>>30)
	}
	base, err := worktree.NewestMain(ctx, p.RootPath)
	if err != nil {
		return agentproto.OwnWorkCopy{}, err
	}
	if branch, err = worktree.FreeBranch(ctx, p.RootPath, branch); err != nil {
		return agentproto.OwnWorkCopy{}, err
	}
	return c.acquire(ctx, dir, p, agentproto.OwnWorkCopy{ProjectID: p.ID, Project: p.Name, Branch: branch, Base: base})
}

// acquire checks a branch out into the folder of a piece of work.
func (c ownCopies) acquire(ctx context.Context, dir string, p agentproto.Project, at agentproto.OwnWorkCopy) (agentproto.OwnWorkCopy, error) {
	lease, err := c.svc.Worktrees().Acquire(ctx, agentsvc.WorktreeAcquireOptions{
		ProjectID: p.ID, ProjectRoot: p.RootPath, MemberName: "bot", Origin: agentproto.WorktreeOriginOwnWork,
		Branch: at.Branch, BaseRef: at.Base, Path: filepath.Join(dir, filepath.Base(p.RootPath)),
	})
	if err != nil {
		return agentproto.OwnWorkCopy{}, err
	}
	at.Path, at.Lease = lease.Path, lease.ID
	return at, nil
}

func (c ownCopies) project(at agentproto.OwnWorkCopy) (agentproto.Project, error) {
	p, ok := c.svc.FindProject(at.ProjectID)
	if !ok || strings.TrimSpace(p.RootPath) == "" {
		return p, fmt.Errorf("the project %s is not on this computer any more", at.Project)
	}
	return p, nil
}

func (c ownCopies) Restore(ctx context.Context, workID string, at agentproto.OwnWorkCopy) (agentproto.OwnWorkCopy, error) {
	p, err := c.project(at)
	if err != nil {
		return at, err
	}
	if has, err := worktree.HasBranch(ctx, p.RootPath, at.Branch); err != nil || !has {
		return at, errors.Join(err, errors.New("the branch "+at.Branch+" is gone"))
	}
	if folder, err := worktree.CheckoutOf(ctx, p.RootPath, at.Branch); err != nil || folder != "" {
		return at, errors.Join(err, errors.New("the user works on "+at.Branch))
	}
	dir, err := c.Dir(workID)
	if err != nil {
		return at, err
	}
	return c.acquire(ctx, dir, p, at)
}

// check makes sure that Kong may use Git in a copy.
func (c ownCopies) check(ctx context.Context, at agentproto.OwnWorkCopy) error {
	p, err := c.project(at)
	if err != nil {
		return err
	}
	return worktree.CheckCopy(ctx, p.RootPath, at.Path)
}

func (c ownCopies) Open(ctx context.Context, at agentproto.OwnWorkCopy) ([]string, error) {
	if err := c.check(ctx, at); err != nil {
		return nil, err
	}
	return worktree.UncommittedFiles(ctx, at.Path)
}

func (c ownCopies) Commit(ctx context.Context, at agentproto.OwnWorkCopy, message string) ([]string, bool, error) {
	if err := c.check(ctx, at); err != nil {
		return nil, false, err
	}
	on, err := worktree.CurrentBase(ctx, at.Path)
	if err != nil {
		return nil, false, err
	}
	if on != at.Branch {
		return nil, false, fmt.Errorf("the copy is on %s and not on %s", on, at.Branch)
	}
	committed, err := worktree.CommitAll(ctx, at.Path, message)
	if err != nil {
		return nil, false, err
	}
	files, err := worktree.BranchFiles(ctx, at.Path, at.Base, at.Branch)
	return files, committed, err
}

func (c ownCopies) Drop(ctx context.Context, workID string, at agentproto.OwnWorkCopy) error {
	dir, err := c.Dir(workID)
	if err != nil {
		return err
	}
	mgr := c.svc.Worktrees()
	if _, ok := mgr.Get(at.Lease); ok {
		err = mgr.Release(ctx, at.Lease, true)
	}
	if rmErr := os.RemoveAll(dir); rmErr != nil {
		return rmErr
	}
	if err != nil { // Git did not know the folder any more: with it gone, it forgets it
		if err := mgr.Release(ctx, at.Lease, true); err != nil {
			return err
		}
	}
	p, err := c.project(at)
	if err != nil || at.Committed() {
		return nil // the project is gone, or its branch is the result
	}
	if has, err := worktree.HasBranch(ctx, p.RootPath, at.Branch); err != nil || !has {
		return err
	}
	return worktree.DropBranch(ctx, p.RootPath, at.Branch)
}

func (c ownCopies) Waits(ctx context.Context, at agentproto.OwnWorkCopy) (bool, error) {
	p, err := c.project(at)
	if err != nil {
		return false, nil // nothing of it is here any more
	}
	return worktree.BranchWaits(ctx, p.RootPath, at.Base, at.Branch)
}
