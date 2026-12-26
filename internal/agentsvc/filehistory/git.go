//go:build !ios && !android

package filehistory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/childproc"
	"kong/internal/pathfmt"
)

const (
	refRoot      = "refs/kong/"
	gitlinkMode  = "160000"
	maxDiffFiles = 200
	maxDiffLines = 1500 // of one file
	maxDiffTotal = 1 << 20
)

// attributes keep every file byte for byte, whatever the project's own
// .gitattributes ask for, and merge with Git's plain rules.
const attributes = "* -text !eol -filter -ident !working-tree-encoding !merge !diff\n"

type gitResult struct {
	stdout, stderr string
	code           int
}

// runGit runs Git without any of the caller's own Git variables.
func runGit(ctx context.Context, dir string, env []string, stdin string, args ...string) (gitResult, error) {
	cmd := childproc.Command(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(strings.ToUpper(kv), "GIT_") })
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0", "GIT_LITERAL_PATHSPECS=1")
	cmd.Env = append(cmd.Env, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	err := cmd.Run()
	res := gitResult{stdout: stdout.String(), stderr: stderr.String()}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		res.code = exit.ExitCode()
		return res, nil
	}
	return res, err
}

func mustGit(ctx context.Context, dir string, env []string, stdin string, args ...string) (string, error) {
	res, err := runGit(ctx, dir, env, stdin, args...)
	if err != nil {
		return "", err
	}
	if res.code != 0 {
		return "", fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(res.stderr))
	}
	return res.stdout, nil
}

// project runs Git on the project's own repository, which is only read.
func (w *Worktree) project(ctx context.Context, args ...string) (string, error) {
	return mustGit(ctx, w.root, nil, "", args...)
}

func (w *Worktree) storeEnv(index string) []string {
	id := []string{"GIT_AUTHOR_NAME=Kong", "GIT_AUTHOR_EMAIL=kong@localhost", "GIT_COMMITTER_NAME=Kong", "GIT_COMMITTER_EMAIL=kong@localhost"}
	return append(id, "GIT_DIR="+w.store, "GIT_WORK_TREE="+w.root, "GIT_INDEX_FILE="+index,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
}

func (w *Worktree) gitIn(ctx context.Context, stdin string, args ...string) (string, error) {
	return mustGit(ctx, w.root, w.storeEnv(w.index), stdin, args...)
}

func (w *Worktree) git(ctx context.Context, args ...string) (string, error) {
	return w.gitIn(ctx, "", args...)
}

// prepare makes the private store and copies the ignore rules that are not
// part of the worktree itself.
func (w *Worktree) prepare(ctx context.Context) error {
	w.making.Lock()
	defer w.making.Unlock()
	if _, err := os.Stat(filepath.Join(w.store, "HEAD")); err != nil {
		if err := os.MkdirAll(w.store, 0o700); err != nil {
			return err
		}
		if _, err := mustGit(ctx, w.store, []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}, "", "init", "--bare", "--quiet", "--template=", w.store); err != nil {
			return err
		}
	}
	excludes, err := runGit(ctx, w.root, nil, "", "config", "--type=path", "--get", "core.excludesFile")
	if err != nil {
		return err
	}
	conf := map[string]string{
		"core.bare": "false", "core.autocrlf": "false", "core.longpaths": "true", "core.looseCompression": "1",
		"core.excludesFile": strings.TrimRight(excludes.stdout, "\r\n"), "gc.auto": "20000", "gc.autoDetach": "false", "gc.pruneExpire": "1.day.ago",
		// A path is a file, nothing more: a guessed rename must not move a change.
		"merge.renames": "false", "merge.directoryRenames": "false",
	}
	if conf["core.excludesFile"] == "" {
		delete(conf, "core.excludesFile")
	}
	for _, key := range slices.Sorted(maps.Keys(conf)) {
		if _, err := w.git(ctx, "config", key, conf[key]); err != nil {
			return err
		}
	}
	return pathfmt.WriteFileAtomic(filepath.Join(w.store, "info", "attributes"), []byte(attributes), 0o600)
}

func (w *Worktree) syncExclude() error {
	want, err := os.ReadFile(filepath.Join(w.common, "info", "exclude"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	path := filepath.Join(w.store, "info", "exclude")
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, want) {
		return nil
	}
	return pathfmt.WriteFileAtomic(path, want, 0o600)
}

// Snapshot records every file of the worktree that Git does not ignore and
// returns the tree that holds them.
func (w *Worktree) Snapshot(ctx context.Context) (string, error) {
	if w.tooSlow {
		return "", errors.New("this worktree is too large to record")
	}
	tree, err := w.snapshot(ctx)
	if err != nil && ctx.Err() == nil {
		// A damaged index is only a cache; make a new one.
		_ = os.Remove(w.index)
		tree, err = w.snapshot(ctx)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		w.tooSlow = true // not again before every message
	}
	return tree, err
}

func (w *Worktree) snapshot(ctx context.Context) (string, error) {
	if !w.ready {
		if err := w.prepare(ctx); err != nil {
			return "", err
		}
		w.ready = true
	}
	if err := w.waitForLeftGit(ctx); err != nil {
		return "", err
	}
	if err := w.syncExclude(); err != nil {
		return "", err
	}
	add := []string{"add", "--all"}
	if w.Fresh() && !w.stocked(ctx) {
		// One pack instead of a file for each file: several times faster in a
		// large project, and far smaller.
		add = append([]string{"-c", "core.bigFileThreshold=1", "-c", "core.compression=1"}, add...)
	}
	if _, err := w.git(ctx, add...); err != nil {
		return "", err
	}
	// The project may track files its own ignore rules match.
	ignored, err := w.project(ctx, "ls-files", "-z", "--cached", "--ignored", "--exclude-standard")
	if err != nil {
		return "", err
	}
	var force strings.Builder
	for path := range strings.SplitSeq(ignored, "\x00") {
		if path == "" {
			continue
		}
		if st, err := os.Lstat(w.abs(path)); err == nil && !st.IsDir() {
			force.WriteString(path + "\x00")
		}
	}
	if force.Len() > 0 {
		if _, err := w.gitIn(ctx, force.String(), "add", "--force", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return "", err
		}
	}
	out, err := w.git(ctx, "write-tree")
	if err != nil {
		return "", err
	}
	tree := strings.TrimSpace(out)
	return tree, w.Keep(ctx, tree)
}

// Fresh reports whether the worktree has no snapshot yet, so that the next one
// has to read every file.
func (w *Worktree) Fresh() bool {
	_, err := os.Stat(w.index)
	return err != nil
}

const sampleFiles = 64

// stocked reports whether the store holds nearly all files of the worktree, so
// that a first snapshot only has to write the others. Another worktree may have
// brought them. If not, they are copied from the project's repository, which
// takes a fraction of the time that compressing every file again does. That
// does not help where the project converts files on checkout, such as line
// endings: the store keeps them as they are on disk.
func (w *Worktree) stocked(ctx context.Context) bool {
	w.making.Lock()
	defer w.making.Unlock()
	if w.holdsSample(ctx) {
		return true
	}
	if format, err := w.project(ctx, "rev-parse", "--show-object-format"); err != nil || strings.TrimSpace(format) != "sha1" {
		return false
	}
	// Without a commit, or with objects missing, the files are read instead.
	res, err := runGit(ctx, w.root, []string{"GIT_NO_LAZY_FETCH=1"}, "HEAD^{tree}\n",
		"pack-objects", "--revs", "--quiet", "--window=0", "--delta-base-offset", filepath.Join(w.store, "objects", "pack", "pack"))
	return err == nil && res.code == 0 && w.holdsSample(ctx)
}

// holdsSample looks for the content of some files, spread over the worktree.
func (w *Worktree) holdsSample(ctx context.Context) bool {
	out, err := w.project(ctx, "ls-files", "-z")
	if err != nil {
		return false
	}
	all := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	var paths []string
	for i := 0; i < len(all); i += max(1, len(all)/sampleFiles) {
		if st, err := os.Lstat(w.abs(all[i])); err == nil && st.Mode().IsRegular() && !strings.ContainsAny(all[i], "\r\n\"") {
			paths = append(paths, all[i])
		}
	}
	if len(paths) == 0 {
		return false
	}
	ids, err := w.gitIn(ctx, strings.Join(paths, "\n")+"\n", "hash-object", "--no-filters", "--stdin-paths")
	if err != nil {
		return false
	}
	found, err := w.gitIn(ctx, ids, "cat-file", "--batch-check")
	return err == nil && strings.Count(found, " missing\n") <= len(paths)/8
}

// waitForLeftGit lets a Git that a stopped server left behind finish, and
// clears its lock if it never will. Only one server uses this folder.
func (w *Worktree) waitForLeftGit(ctx context.Context) error {
	lock := w.index + ".lock"
	for wait := w.lockWait; wait > 0; wait -= 50 * time.Millisecond {
		if _, err := os.Stat(lock); err != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return os.Remove(lock)
}

// Keep stops Git from deleting a tree that no snapshot made.
func (w *Worktree) Keep(ctx context.Context, tree string) error {
	_, err := w.git(ctx, "update-ref", w.ref(tree), tree)
	return err
}

func (w *Worktree) ref(tree string) string { return refRoot + w.id + "/" + tree }

func (w *Worktree) abs(path string) string { return filepath.Join(w.root, filepath.FromSlash(path)) }

type rawChange struct {
	kind, oldMode, newMode, path string
	adds, dels                   int
}

func (c rawChange) gitlink() bool { return c.oldMode == gitlinkMode || c.newMode == gitlinkMode }

func (w *Worktree) changes(ctx context.Context, from, to string) ([]rawChange, error) {
	if from == to {
		return nil, nil
	}
	out, err := w.git(ctx, "diff-tree", "-r", "-z", "--no-renames", "--raw", "--numstat", from, to)
	if err != nil {
		return nil, err
	}
	var list []rawChange
	at := map[string]int{}
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		if meta, ok := strings.CutPrefix(fields[i], ":"); ok {
			f := strings.Fields(meta)
			if len(f) < 5 || i+1 >= len(fields) {
				return nil, fmt.Errorf("git diff-tree: unexpected output %q", fields[i])
			}
			i++
			at[fields[i]] = len(list)
			list = append(list, rawChange{kind: f[4][:1], oldMode: f[0], newMode: f[1], path: fields[i]})
			continue
		}
		if f := strings.SplitN(fields[i], "\t", 3); len(f) == 3 {
			if n, ok := at[f[2]]; ok {
				list[n].adds, _ = strconv.Atoi(f[0])
				list[n].dels, _ = strconv.Atoi(f[1])
			}
		}
	}
	return list, nil
}

// Changed lists the files that are not the same in two trees, by their paths in
// the worktree.
func (w *Worktree) Changed(ctx context.Context, from, to string) ([]string, error) {
	raw, err := w.changes(ctx, from, to)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range raw {
		if !c.gitlink() {
			out = append(out, c.path)
		}
	}
	return out, nil
}

// Diff lists what writing the tree to over the tree from changes, with the
// text of the changes as long as it stays small.
func (w *Worktree) Diff(ctx context.Context, from, to string) (files []agentproto.FileChangeMeta, count int, err error) {
	raw, err := w.changes(ctx, from, to)
	if err != nil || len(raw) == 0 {
		return nil, 0, err
	}
	count, raw = len(raw), raw[:min(len(raw), maxDiffFiles)]
	var small []string
	for _, c := range raw {
		f := agentproto.FileChangeMeta{Path: w.abs(c.path), Kind: "update", Additions: c.adds, Deletions: c.dels}
		switch c.kind {
		case "A":
			f.Kind = "add"
		case "D":
			f.Kind = "delete"
		}
		if n := c.adds + c.dels; n > 0 && n <= maxDiffLines && c.kind != "T" {
			small = append(small, c.path)
		}
		files = append(files, f)
	}
	if len(small) == 0 {
		return files, count, nil
	}
	text, err := w.git(ctx, append([]string{"diff-tree", "-r", "-p", "--no-renames", from, to, "--"}, small...)...)
	if err != nil {
		return nil, 0, err
	}
	// Both lists are in the same order, and no line inside a diff starts this way.
	diffs := strings.Split("\n"+text, "\ndiff --git ")[1:]
	if len(diffs) != len(small) || len(text) > maxDiffTotal {
		return files, count, nil
	}
	for i, path := range small {
		n := slices.IndexFunc(raw, func(c rawChange) bool { return c.path == path })
		files[n].Diff = "diff --git " + diffs[i]
	}
	return files, count, nil
}
