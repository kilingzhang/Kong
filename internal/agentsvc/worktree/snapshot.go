//go:build !ios && !android

package worktree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Snapshots (docs/specs/workflows.md 9). A Workflow run keeps its folder as
// it is around each node, files that are not committed and new files
// included, so a node can start over from how it began and nothing that
// drops is lost. A snapshot is a commit no branch points at: taking one
// changes neither the folder, nor its index, nor a branch.

// snapshotRefs is where named snapshots are kept from Git's cleaning.
const snapshotRefs = "refs/kong/flows/"

// treeNow writes dir as it is now as a tree, ignored files left out. It works
// on a copy of the index, so what the person has staged stays as it is.
func treeNow(ctx context.Context, dir string) (string, error) {
	out, err := mustGit(ctx, dir, nil, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", err
	}
	index := strings.TrimSpace(out)
	if !filepath.IsAbs(index) {
		index = filepath.Join(dir, index)
	}
	tmp, err := os.MkdirTemp("", "kong-snapshot-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	scratch := filepath.Join(tmp, "index")
	if err := copyFile(index, scratch); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	env := []string{"GIT_INDEX_FILE=" + scratch}
	if _, err := mustGit(ctx, dir, env, "add", "--all"); err != nil {
		return "", err
	}
	out, err = mustGit(ctx, dir, env, "write-tree")
	return strings.TrimSpace(out), err
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Snapshot keeps dir as it is now and returns the commit that holds it. The
// commit sits on top of what dir has checked out. With a name it is kept
// under that name until DropSnapshots; without one Git may clean it away
// after some weeks.
func Snapshot(ctx context.Context, dir, name, message string) (string, error) {
	ref := ""
	if name = strings.Trim(name, "/"); name != "" {
		ref = snapshotRefs + name
		if _, err := mustGit(ctx, dir, nil, "check-ref-format", ref); err != nil {
			return "", err
		}
	}
	tree, err := treeNow(ctx, dir)
	if err != nil {
		return "", err
	}
	args := []string{"-c", "commit.gpgsign=false", "commit-tree", tree, "-m", message}
	if head, err := revParse(ctx, dir, "HEAD"); err == nil {
		args = append(args, "-p", head)
	}
	out, err := mustGit(ctx, dir, kongIdentity(ctx, dir), args...)
	if err != nil {
		return "", err
	}
	commit := strings.TrimSpace(out)
	if ref != "" {
		if _, err := mustGit(ctx, dir, nil, "update-ref", ref, commit); err != nil {
			return "", err
		}
	}
	return commit, nil
}

// RestoreSnapshot puts dir back to how a snapshot holds it: the branch it has
// checked out stands where it stood then, and what was not committed then is
// not committed again. Everything dir holds now and the snapshot does not is
// dropped, so whoever calls this takes a snapshot first. Ignored files stay.
func RestoreSnapshot(ctx context.Context, dir, snapshot string) error {
	commit, err := revParse(ctx, dir, snapshot)
	if err != nil {
		return fmt.Errorf("the snapshot is gone: %w", err)
	}
	below, err := revParse(ctx, dir, commit+"^")
	if err != nil {
		return errors.New("the snapshot was taken before the first commit")
	}
	// New files are made known first, so the reset takes them away too.
	if _, err := mustGit(ctx, dir, nil, "add", "--all"); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"reset", "--quiet", "--hard", commit},
		{"reset", "--quiet", "--soft", below},
		{"reset", "--quiet"},
	} {
		if _, err := mustGit(ctx, dir, nil, args...); err != nil {
			return err
		}
	}
	return nil
}

// Change is a file that differs: how many lines came and went, none for one
// that has no lines, and whether it was not there before.
type Change struct {
	Path           string
	Added, Removed int
	New            bool
}

// ChangedSince lists the files of dir that differ from a commit or a branch, by
// their paths, files that are not committed and new files included.
func ChangedSince(ctx context.Context, dir, since string) ([]Change, error) {
	if strings.TrimSpace(since) == "" {
		return nil, errors.New("nothing to compare with")
	}
	tree, err := treeNow(ctx, dir)
	if err != nil {
		return nil, err
	}
	out, err := mustGit(ctx, dir, nil, "diff", "--raw", "--numstat", "--no-renames", "-z", since, tree)
	if err != nil {
		return nil, err
	}
	// First ":100644 100644 old new M" and a path for each file, then "added
	// removed path" with tabs, and "-" for the lines of a binary file.
	added := map[string]bool{}
	var files []Change
	parts := strings.Split(out, "\x00")
	for i := 0; i < len(parts); i++ {
		if strings.HasPrefix(parts[i], ":") && i+1 < len(parts) {
			added[parts[i+1]] = strings.HasSuffix(parts[i], " A")
			i++
			continue
		}
		f := strings.SplitN(parts[i], "\t", 3)
		if len(f) != 3 {
			continue
		}
		plus, _ := strconv.Atoi(f[0])
		minus, _ := strconv.Atoi(f[1])
		files = append(files, Change{Path: f[2], Added: plus, Removed: minus, New: added[f[2]]})
	}
	slices.SortFunc(files, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	return files, nil
}

// DropSnapshots forgets the named snapshots under a prefix. The commits go
// when Git next cleans up, unless a branch holds them.
func DropSnapshots(ctx context.Context, dir, prefix string) error {
	prefix = strings.Trim(prefix, "/")
	if prefix == "" {
		return errors.New("no snapshots named")
	}
	out, err := mustGit(ctx, dir, nil, "for-each-ref", "--format=%(refname)", snapshotRefs+prefix+"/")
	if err != nil {
		return err
	}
	for _, ref := range nonEmptyLines(out) {
		if _, err := mustGit(ctx, dir, nil, "update-ref", "-d", ref); err != nil {
			return err
		}
	}
	return nil
}
