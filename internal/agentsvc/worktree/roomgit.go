//go:build !ios && !android

package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"kong/internal/childproc"
)

// Room copies (docs/specs/hive.md 4.5). A room works on a branch of its own,
// and each member in its own copy of it. Kong brings a member's finished work
// into the room branch with plain Git: it never asks a model, and it never
// changes the person's branch on its own.

// ErrRoomGitTooOld is returned when Git cannot merge without a checkout.
var ErrRoomGitTooOld = errors.New("own copies need Git 2.38 or newer")

// gitResult is what one Git command left.
type gitResult struct {
	stdout, stderr string
	code           int
}

// roomGit runs Git in dir. Kong's own commits are signed by nobody and run no
// hooks; when the repository names no author, Kong is the author.
func roomGit(ctx context.Context, dir string, env []string, args ...string) (gitResult, error) {
	cmd := childproc.Command(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	cmd.Env = append(cmd.Env, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	res := gitResult{stdout: stdout.String(), stderr: stderr.String()}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		res.code = exit.ExitCode()
		return res, nil
	}
	return res, err
}

// mustGit runs Git and fails unless it succeeds.
func mustGit(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	res, err := roomGit(ctx, dir, env, args...)
	if err != nil {
		return "", err
	}
	if res.code != 0 {
		msg := strings.TrimSpace(res.stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.stdout)
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return res.stdout, nil
}

var gitVersionRE = regexp.MustCompile(`(\d+)\.(\d+)`)

// RoomGitReady reports whether dir is inside a Git repository with at least
// one commit, whose Git can merge branches without a checkout.
func RoomGitReady(ctx context.Context, dir string) error {
	out, err := mustGit(ctx, dir, nil, "version")
	if err != nil {
		return err
	}
	m := gitVersionRE.FindStringSubmatch(out)
	if m == nil {
		return fmt.Errorf("unknown Git version %q", strings.TrimSpace(out))
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < 2 || (major == 2 && minor < 38) {
		return ErrRoomGitTooOld
	}
	if _, err := mustGit(ctx, dir, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		return errors.New("the repository has no commit yet")
	}
	return nil
}

// HasCommit reports whether dir is inside a Git repository with a commit to
// start a branch from. A computer without Git has none.
func HasCommit(ctx context.Context, dir string) (bool, error) {
	res, err := roomGit(ctx, dir, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if errors.Is(err, exec.ErrNotFound) {
		return false, nil
	}
	return err == nil && res.code == 0, err
}

// CurrentBase is what dir has checked out: its branch, or its commit when
// it is on no branch.
func CurrentBase(ctx context.Context, dir string) (string, error) {
	res, err := roomGit(ctx, dir, nil, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	if res.code == 0 {
		if name := strings.TrimSpace(res.stdout); name != "" {
			return name, nil
		}
	}
	out, err := mustGit(ctx, dir, nil, "rev-parse", "--verify", "HEAD^{commit}")
	return strings.TrimSpace(out), err
}

// CreateRoomBranch makes branch at the commit from names, in dir's
// repository. It refuses a branch that already exists.
func CreateRoomBranch(ctx context.Context, dir, branch, from string) error {
	if _, err := mustGit(ctx, dir, nil, "check-ref-format", "--branch", branch); err != nil {
		return err
	}
	_, err := mustGit(ctx, dir, nil, "branch", "--no-track", "--", branch, from)
	return err
}

// kongIdentity is Kong as the author of its commits, for a repository that
// names nobody.
func kongIdentity(ctx context.Context, dir string) []string {
	res, err := roomGit(ctx, dir, nil, "var", "GIT_COMMITTER_IDENT")
	if err == nil && res.code == 0 {
		return nil
	}
	return []string{
		"GIT_AUTHOR_NAME=Kong", "GIT_AUTHOR_EMAIL=kong@localhost",
		"GIT_COMMITTER_NAME=Kong", "GIT_COMMITTER_EMAIL=kong@localhost",
	}
}

// CommitAll commits everything dir has not committed yet, and reports
// whether there was anything.
func CommitAll(ctx context.Context, dir, message string) (bool, error) {
	if _, err := mustGit(ctx, dir, nil, "add", "--all"); err != nil {
		return false, err
	}
	res, err := roomGit(ctx, dir, nil, "diff", "--cached", "--quiet")
	if err != nil {
		return false, err
	}
	if res.code == 0 {
		return false, nil
	}
	_, err = mustGit(ctx, dir, kongIdentity(ctx, dir), "-c", "commit.gpgsign=false", "commit", "--no-verify", "--quiet", "-m", message)
	return err == nil, err
}

func revParse(ctx context.Context, dir, ref string) (string, error) {
	out, err := mustGit(ctx, dir, nil, "rev-parse", "--verify", ref+"^{commit}")
	return strings.TrimSpace(out), err
}

func isAncestor(ctx context.Context, dir, a, b string) (bool, error) {
	res, err := roomGit(ctx, dir, nil, "merge-base", "--is-ancestor", a, b)
	if err != nil {
		return false, err
	}
	switch res.code {
	case 0:
		return true, nil
	case 1:
		return false, nil
	}
	return false, fmt.Errorf("git merge-base: %s", strings.TrimSpace(res.stderr))
}

// RoomMerge is what merging one branch into another came to. A clean merge
// has its commit (empty when there was nothing new) and the files it
// changed; a merge that did not go through lists its conflicting files.
type RoomMerge struct {
	Commit    string
	Files     []string
	Conflicts []string
}

// MergeBranch merges source into target as one commit named message,
// without a checkout. Target moves only when the merge is clean and only if
// it has not moved meanwhile.
func MergeBranch(ctx context.Context, dir, target, source, message string) (RoomMerge, error) {
	tTip, err := revParse(ctx, dir, "refs/heads/"+target)
	if err != nil {
		return RoomMerge{}, err
	}
	sTip, err := revParse(ctx, dir, "refs/heads/"+source)
	if err != nil {
		return RoomMerge{}, err
	}
	if done, err := isAncestor(ctx, dir, sTip, tTip); err != nil || done {
		return RoomMerge{}, err
	}
	res, err := roomGit(ctx, dir, nil, "merge-tree", "--write-tree", "--name-only", "--no-messages", tTip, sTip)
	if err != nil {
		return RoomMerge{}, err
	}
	lines := nonEmptyLines(res.stdout)
	switch {
	case res.code == 1 && len(lines) > 1:
		return RoomMerge{Conflicts: uniqueSorted(lines[1:])}, nil
	case res.code != 0 || len(lines) == 0:
		return RoomMerge{}, fmt.Errorf("git merge-tree: %s", strings.TrimSpace(res.stderr))
	}
	out, err := mustGit(ctx, dir, kongIdentity(ctx, dir), "-c", "commit.gpgsign=false", "commit-tree", lines[0], "-p", tTip, "-p", sTip, "-m", message)
	if err != nil {
		return RoomMerge{}, err
	}
	commit := strings.TrimSpace(out)
	if _, err := mustGit(ctx, dir, nil, "update-ref", "-m", "kong room merge", "refs/heads/"+target, commit, tTip); err != nil {
		return RoomMerge{}, err
	}
	files, err := mustGit(ctx, dir, nil, "diff", "--name-only", "--no-renames", tTip, commit)
	if err != nil {
		return RoomMerge{}, err
	}
	return RoomMerge{Commit: commit, Files: uniqueSorted(nonEmptyLines(files))}, nil
}

// FastForward moves the branch dir has checked out up to ref, when ref
// already holds all of it. Changes dir has not committed stay as they are;
// Git refuses when ref would overwrite them.
func FastForward(ctx context.Context, dir, ref string) error {
	head, err := revParse(ctx, dir, "HEAD")
	if err != nil {
		return err
	}
	tip, err := revParse(ctx, dir, ref)
	if err != nil {
		return err
	}
	if head == tip {
		return nil
	}
	_, err = mustGit(ctx, dir, nil, "merge", "--ff-only", "--quiet", tip)
	return err
}

// BranchDiff is what branch changed since it left base: the files and the
// patch, cut at maxBytes.
func BranchDiff(ctx context.Context, dir, base, branch string, maxBytes int) ([]string, string, bool, error) {
	files, err := mustGit(ctx, dir, nil, "diff", "--name-only", base+"..."+branch)
	if err != nil {
		return nil, "", false, err
	}
	patch, err := mustGit(ctx, dir, nil, "diff", base+"..."+branch)
	if err != nil {
		return nil, "", false, err
	}
	cut := false
	if maxBytes > 0 && len(patch) > maxBytes {
		patch, cut = patch[:maxBytes], true
	}
	return uniqueSorted(nonEmptyLines(files)), patch, cut, nil
}

// MergeIntoCheckout merges branch into what dir has checked out, as one
// merge commit. A merge that does not go through is undone, and its
// conflicting files are reported.
func MergeIntoCheckout(ctx context.Context, dir, branch, message string) (RoomMerge, error) {
	before, err := revParse(ctx, dir, "HEAD")
	if err != nil {
		return RoomMerge{}, err
	}
	res, err := roomGit(ctx, dir, kongIdentity(ctx, dir), "merge", "--no-ff", "--no-edit", "-m", message, "refs/heads/"+branch)
	if err != nil {
		return RoomMerge{}, err
	}
	if res.code != 0 {
		unmerged, _ := mustGit(ctx, dir, nil, "diff", "--name-only", "--diff-filter=U")
		conflicts := uniqueSorted(nonEmptyLines(unmerged))
		if mh, _ := roomGit(ctx, dir, nil, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); mh.code == 0 {
			_, _ = roomGit(ctx, dir, nil, "merge", "--abort")
		}
		if len(conflicts) == 0 {
			msg := strings.TrimSpace(res.stderr)
			if msg == "" {
				msg = strings.TrimSpace(res.stdout)
			}
			return RoomMerge{}, fmt.Errorf("git merge: %s", msg)
		}
		return RoomMerge{Conflicts: conflicts}, nil
	}
	after, err := revParse(ctx, dir, "HEAD")
	if err != nil || after == before {
		return RoomMerge{}, err
	}
	files, err := mustGit(ctx, dir, nil, "diff", "--name-only", "--no-renames", before, after)
	if err != nil {
		return RoomMerge{}, err
	}
	return RoomMerge{Commit: after, Files: uniqueSorted(nonEmptyLines(files))}, nil
}

// HasBranch reports whether dir's repository has a branch.
func HasBranch(ctx context.Context, dir, branch string) (bool, error) {
	res, err := roomGit(ctx, dir, nil, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil && res.code == 0, err
}

// DropBranch deletes a branch that no folder has checked out.
func DropBranch(ctx context.Context, dir, branch string) error {
	_, err := mustGit(ctx, dir, nil, "branch", "-D", "--", branch)
	return err
}

// TakeBack undoes what merges brought into the branch dir has checked out, the
// last one first, as one commit named message. Merges the branch does not have
// are passed over. dir has nothing uncommitted; when what came later stands on
// one of them, dir is left as it was and the files are named.
func TakeBack(ctx context.Context, dir string, merges []string, message string) (conflicts []string, err error) {
	for _, merge := range merges {
		has, err := isAncestor(ctx, dir, merge, "HEAD")
		if err == nil && !has {
			continue
		}
		res, runErr := roomGit(ctx, dir, kongIdentity(ctx, dir), "revert", "--no-commit", "-m", "1", merge)
		if err = errors.Join(err, runErr); err == nil && res.code == 0 {
			continue
		}
		unmerged, _ := mustGit(ctx, dir, nil, "diff", "--name-only", "--diff-filter=U")
		conflicts = uniqueSorted(nonEmptyLines(unmerged))
		_, _ = roomGit(ctx, dir, nil, "reset", "--quiet", "--hard", "HEAD")
		if err == nil && len(conflicts) == 0 {
			err = fmt.Errorf("git revert: %s", strings.TrimSpace(res.stderr))
		}
		return conflicts, err
	}
	_, err = CommitAll(ctx, dir, message)
	return nil, err
}

// CheckoutOf is the folder that has branch checked out, in dir's
// repository; empty when none has.
func CheckoutOf(ctx context.Context, dir, branch string) (string, error) {
	out, err := mustGit(ctx, dir, nil, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	path := ""
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			path = strings.TrimPrefix(line, "worktree ")
		case strings.TrimSpace(line) == "branch refs/heads/"+branch:
			return path, nil
		}
	}
	return "", nil
}

// HasLocalChanges reports whether dir has changes it has not committed.
func HasLocalChanges(ctx context.Context, dir string) (bool, error) {
	out, err := mustGit(ctx, dir, nil, "status", "--porcelain", "--untracked-files=normal")
	return strings.TrimSpace(out) != "", err
}

// AllOn reports whether everything dir holds is on branch too: nothing is
// uncommitted there, and branch has its commit.
func AllOn(ctx context.Context, dir, branch string) (bool, error) {
	if changed, err := HasLocalChanges(ctx, dir); err != nil || changed {
		return false, err
	}
	return isAncestor(ctx, dir, "HEAD", branch)
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func uniqueSorted(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return out
}
