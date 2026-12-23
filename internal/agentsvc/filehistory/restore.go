//go:build !ios && !android

package filehistory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// ConflictError names a file that cannot be taken back without losing
// something else.
type ConflictError struct{ Path string }

func (e *ConflictError) Error() string {
	return fmt.Sprintf("%s was changed again since, so no files were restored", e.Path)
}

func (w *Worktree) conflict(path string) error { return &ConflictError{Path: w.abs(path)} }

// Head is the commit the project has checked out in the worktree.
func (w *Worktree) Head(ctx context.Context) string {
	out, err := w.project(ctx, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// StillOn reports whether the worktree continues from commit head. It does not
// after a switch to another branch.
func (w *Worktree) StillOn(ctx context.Context, head string) bool {
	if head == "" {
		return w.Head(ctx) == ""
	}
	res, err := runGit(ctx, w.root, nil, "", "merge-base", "--is-ancestor", head, "HEAD")
	return err == nil && res.code == 0
}

// Reverse works out the tree now without what a turn changed between before
// and after. Later changes in other places stay. It writes no files.
func (w *Worktree) Reverse(ctx context.Context, now, before, after string) (string, error) {
	changed, err := w.changes(ctx, before, after)
	if err != nil || len(changed) == 0 {
		return now, err
	}
	for _, c := range changed {
		if c.gitlink() {
			return "", w.conflict(c.path) // the files of a nested repository are not recorded
		}
	}
	if path, err := w.wasIgnored(ctx, before, changed); err != nil {
		return "", err
	} else if path != "" {
		return "", w.conflict(path)
	}
	if now == after {
		return before, nil
	}
	// Commits let every Git since 2.38 find the common version itself.
	commit := func(tree string, parents ...string) (string, error) {
		args := []string{"commit-tree", "-m", "kong", tree}
		for _, p := range parents {
			args = append(args, "-p", p)
		}
		out, err := w.git(ctx, args...)
		return strings.TrimSpace(out), err
	}
	base, err := commit(after)
	if err != nil {
		return "", err
	}
	ours, err := commit(now, base)
	if err != nil {
		return "", err
	}
	theirs, err := commit(before, base)
	if err != nil {
		return "", err
	}
	res, err := runGit(ctx, w.root, w.storeEnv(w.index), "", "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", ours, theirs)
	if err != nil {
		return "", err
	}
	out := strings.Split(res.stdout, "\x00")
	switch {
	case res.code == 0:
		return strings.TrimSpace(out[0]), nil
	case res.code == 1 && len(out) > 1 && out[1] != "":
		return "", w.conflict(out[1])
	}
	return "", fmt.Errorf("git merge-tree: %s", strings.TrimSpace(res.stderr))
}

// wasIgnored finds a file that looks new only because the turn changed the
// ignore rules. It was there before, so taking the turn back must not delete it.
func (w *Worktree) wasIgnored(ctx context.Context, before string, changed []rawChange) (string, error) {
	isRules := func(c rawChange) bool { return path.Base(c.path) == ".gitignore" }
	if !slices.ContainsFunc(changed, isRules) {
		return "", nil
	}
	var added strings.Builder
	for _, c := range changed {
		if c.kind == "A" && !isRules(c) {
			added.WriteString("./" + c.path + "\x00") // never read as a pattern
		}
	}
	if added.Len() == 0 {
		return "", nil
	}
	out, err := w.git(ctx, "ls-tree", "-r", "-z", "--name-only", before)
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "kong-rules-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	for name := range strings.SplitSeq(out, "\x00") {
		if path.Base(name) != ".gitignore" {
			continue
		}
		text, err := w.git(ctx, "cat-file", "blob", before+":"+name)
		if err != nil {
			return "", err
		}
		file := filepath.Join(tmp, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			return "", err
		}
	}
	env := append(w.storeEnv(filepath.Join(tmp, ".index")), "GIT_WORK_TREE="+tmp, "GIT_LITERAL_PATHSPECS=0")
	res, err := runGit(ctx, tmp, env, added.String(), "check-ignore", "--no-index", "--stdin", "-z")
	if err != nil || res.code > 1 {
		return "", errors.Join(err, errors.New(strings.TrimSpace(res.stderr)))
	}
	first, _, _ := strings.Cut(res.stdout, "\x00")
	return strings.TrimPrefix(first, "./"), nil
}

// Write changes the worktree from the tree from, which must be the newest
// snapshot, to the tree to. It checks everything before it writes a file.
func (w *Worktree) Write(ctx context.Context, from, to string) error {
	changed, err := w.changes(ctx, from, to)
	if err != nil || len(changed) == 0 {
		return err
	}
	if err := w.Keep(ctx, to); err != nil {
		return err
	}
	gone := map[string]bool{}
	for _, c := range changed {
		if c.kind == "D" {
			gone[c.path] = true
		}
	}
	for _, c := range changed {
		if c.gitlink() {
			return w.conflict(c.path)
		}
		if c.kind == "A" {
			if at := w.blocked(c.path, gone); at != "" {
				return w.conflict(at)
			}
		}
	}
	_, err = w.git(ctx, "read-tree", "-m", "-u", from, to)
	return err
}

// blocked finds something in the place of a file that has to come back. The
// snapshot does not hold it, so it is an ignored file.
func (w *Worktree) blocked(file string, gone map[string]bool) string {
	for dir := path.Dir(file); dir != "."; dir = path.Dir(dir) {
		if st, err := os.Lstat(w.abs(dir)); err == nil && !st.IsDir() && !gone[dir] {
			return dir
		}
	}
	st, err := os.Lstat(w.abs(file))
	if err != nil {
		return ""
	}
	if !st.IsDir() {
		return file
	}
	// A folder may stand here if all that is in it goes away.
	found := ""
	_ = filepath.WalkDir(w.abs(file), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(w.root, p)
		if err == nil && !gone[filepath.ToSlash(rel)] {
			found = filepath.ToSlash(rel)
			return filepath.SkipAll
		}
		return err
	})
	return found
}

// Settle brings the files that differ between from and to into the state want,
// one of the two, after a write was cut short. A file that is neither was
// edited since and stays as it is.
func (w *Worktree) Settle(ctx context.Context, from, to, want string) error {
	now, err := w.Snapshot(ctx)
	if err != nil || now == want {
		return err
	}
	other := from
	if want == from {
		other = to
	}
	todo, err := w.changes(ctx, other, want)
	if err != nil {
		return err
	}
	edited, err := w.changes(ctx, other, now)
	if err != nil {
		return err
	}
	index := w.index + ".settle"
	defer os.Remove(index)
	env := w.storeEnv(index)
	if _, err := mustGit(ctx, w.root, env, "", "read-tree", now); err != nil {
		return err
	}
	var lines strings.Builder
	for _, c := range todo {
		if slices.ContainsFunc(edited, func(e rawChange) bool { return e.path == c.path }) {
			continue
		}
		mode, blob := "0", strings.Repeat("0", len(want))
		if c.kind != "D" {
			if blob, err = w.git(ctx, "rev-parse", want+":"+c.path); err != nil {
				return err
			}
			mode, blob = c.newMode, strings.TrimSpace(blob)
		}
		fmt.Fprintf(&lines, "%s %s\t%s\x00", mode, blob, c.path)
	}
	if lines.Len() == 0 {
		return nil
	}
	if _, err := mustGit(ctx, w.root, env, lines.String(), "update-index", "-z", "--index-info"); err != nil {
		return err
	}
	target, err := mustGit(ctx, w.root, env, "", "write-tree")
	if err != nil {
		return err
	}
	return w.Write(ctx, now, strings.TrimSpace(target))
}
