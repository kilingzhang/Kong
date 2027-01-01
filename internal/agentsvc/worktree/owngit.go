//go:build !ios && !android

package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Copies for the work Bots take up themselves (docs/specs/bot-initiative.md,
// section 5): a branch from the newest commit of a project's main branch.

// fetchLimit is how long a project's remote may take to say what is new.
const fetchLimit = 20 * time.Second

// NewestMain is the main branch of dir's repository where it is newest: the
// remote's when that has all the local one has and more, the local one
// otherwise. A repository without a main branch gives what is checked out.
func NewestMain(ctx context.Context, dir string) (string, error) {
	name := ""
	if res, err := roomGit(ctx, dir, nil, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err != nil {
		return "", err
	} else if res.code == 0 {
		name = strings.TrimPrefix(strings.TrimSpace(res.stdout), "origin/")
	}
	has := func(ref string) bool {
		res, err := roomGit(ctx, dir, nil, "show-ref", "--verify", "--quiet", ref)
		return err == nil && res.code == 0
	}
	local, remote := func() string { return "refs/heads/" + name }, func() string { return "refs/remotes/origin/" + name }
	for _, candidate := range []string{"main", "master"} {
		if name != "" && (has(local()) || has(remote())) {
			break
		}
		name = candidate
	}
	if !has(local()) && !has(remote()) {
		return CurrentBase(ctx, dir)
	}
	fetchCtx, cancel := context.WithTimeout(ctx, fetchLimit)
	defer cancel()
	// Without the network the copy begins from what is here.
	_, _ = roomGit(fetchCtx, dir, nil, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "origin", name)
	switch {
	case !has(remote()):
		return name, nil
	case !has(local()):
		return "origin/" + name, nil
	}
	behind, err := isAncestor(ctx, dir, local(), remote())
	if err != nil {
		return "", err
	}
	same, err := isAncestor(ctx, dir, remote(), local())
	if err != nil {
		return "", err
	}
	if behind && !same {
		return "origin/" + name, nil
	}
	return name, nil
}

// FreeBranch is branch, or branch with a number when there is one of that name.
func FreeBranch(ctx context.Context, dir, branch string) (string, error) {
	if _, err := mustGit(ctx, dir, nil, "check-ref-format", "--branch", branch); err != nil {
		return "", err
	}
	for n := 1; n <= 99; n++ {
		name := branch
		if n > 1 {
			name += "-" + strconv.Itoa(n)
		}
		if has, err := HasBranch(ctx, dir, name); err != nil || !has {
			return name, err
		}
	}
	return "", errors.New("there are 99 branches named " + branch)
}

// CheckCopy makes sure that the copy at path still belongs to the repository
// of root. Whoever works in a copy can write in it, also the file that says
// where its repository is. Git runs what the settings of a repository name, so
// Kong uses Git in a copy only while that file points where it did.
func CheckCopy(ctx context.Context, root, path string) error {
	out, err := mustGit(ctx, root, nil, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	pointer := filepath.Join(path, ".git")
	changed := fmt.Errorf("%s does not belong to %s any more", path, root)
	if st, err := os.Lstat(pointer); err != nil || !st.Mode().IsRegular() {
		return changed
	}
	raw, err := os.ReadFile(pointer)
	if err != nil {
		return err
	}
	to, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir: ")
	if !ok || filepath.Dir(canonicalPath(to)) != filepath.Join(canonicalPath(strings.TrimSpace(out)), "worktrees") {
		return changed
	}
	return nil
}

// UncommittedFiles are the files of dir that are changed and not committed.
func UncommittedFiles(ctx context.Context, dir string) ([]string, error) {
	out, err := mustGit(ctx, dir, nil, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=all")
	if err != nil {
		return nil, err
	}
	return parseGitStatusPorcelainZ([]byte(out)), nil
}

// BranchFiles are the files that branch changed since it left base.
func BranchFiles(ctx context.Context, dir, base, branch string) ([]string, error) {
	out, err := mustGit(ctx, dir, nil, "diff", "--name-only", base+"..."+branch)
	return uniqueSorted(nonEmptyLines(out)), err
}

// BranchWaits reports whether branch is there with commits that base does not
// have.
func BranchWaits(ctx context.Context, dir, base, branch string) (bool, error) {
	if has, err := HasBranch(ctx, dir, branch); err != nil || !has {
		return false, err
	}
	res, err := roomGit(ctx, dir, nil, "rev-parse", "--verify", "--quiet", base+"^{commit}")
	if errors.Is(err, exec.ErrNotFound) || err == nil && res.code != 0 {
		return true, nil
	}
	on, err := isAncestor(ctx, dir, "refs/heads/"+branch, base)
	return !on, err
}
