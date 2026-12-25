//go:build !ios && !android

// Package gitfacts reads from a repository what tasks need to know of it: its
// remotes, its commits, and which version of which file is in each of them
// (docs/specs/tasks.md 3.4). It changes nothing there.
package gitfacts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"kong/internal/daemonctl"
)

// ErrNoRepo is returned for a folder that is in no repository.
var ErrNoRepo = errors.New("the folder is in no Git repository")

func run(ctx context.Context, dir, stdin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	daemonctl.HideCmdWindow(cmd)
	// Variables of whoever started Kong would name another repository.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(strings.ToUpper(kv), "GIT_") })
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0")
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &said
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if strings.Contains(said.String(), "not a git repository") {
			return "", ErrNoRepo
		}
		return "", fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(said.String()+" "+err.Error()))
	}
	return out.String(), nil
}

// Repo is a repository as one of its working folders shows it.
type Repo struct {
	// Root is the top of the working folder.
	Root string
	// Store is the folder all working folders of the repository share.
	Store string
	// Remotes is what `git remote -v` prints. It may hold credentials.
	Remotes string
}

// Open finds the repository a folder is in.
func Open(ctx context.Context, dir string) (Repo, error) {
	out, err := run(ctx, dir, "", "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	if err != nil {
		return Repo{}, err
	}
	root, store, ok := strings.Cut(strings.TrimRight(out, "\r\n"), "\n")
	if !ok {
		return Repo{}, ErrNoRepo
	}
	remotes, err := RemotesOf(ctx, dir)
	return Repo{Root: resolved(filepath.FromSlash(strings.TrimSpace(root))), Store: resolved(filepath.FromSlash(strings.TrimSpace(store))), Remotes: remotes}, err
}

// StoreOf finds the folder all working folders of a repository share, from the
// top of one of them, without starting Git.
func StoreOf(top string) (string, bool) {
	dotGit := filepath.Join(top, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", false
	}
	if info.IsDir() {
		return resolved(dotGit), true
	}
	said, err := os.ReadFile(dotGit)
	own, ok := strings.CutPrefix(strings.TrimSpace(string(said)), "gitdir:")
	if err != nil || !ok {
		return "", false
	}
	own = from(top, own)
	shared, err := os.ReadFile(filepath.Join(own, "commondir"))
	if err != nil {
		return resolved(own), true // a submodule
	}
	return resolved(from(own, string(shared))), true
}

func from(dir, path string) string {
	if path = filepath.FromSlash(strings.TrimSpace(path)); filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

func resolved(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}

// RemotesOf is what `git remote -v` prints. It may hold credentials.
func RemotesOf(ctx context.Context, dir string) (string, error) {
	return run(ctx, dir, "", "remote", "-v")
}

// Commit is one commit.
type Commit struct {
	ID      string
	Subject string
	AtMs    int64
	Parents int
	// Message is all it says, and Files what it changed, as Commits gives them.
	// What a merge changed is in the commits it joins.
	Message string
	Files   []File
}

const commitFormat = "--format=%H%x00%ct%x00%P%x00%s"

func parseCommit(line string) (Commit, bool) {
	f := strings.SplitN(strings.TrimRight(line, "\r\n"), "\x00", 4)
	if len(f) != 4 {
		return Commit{}, false
	}
	at, _ := strconv.ParseInt(f[1], 10, 64)
	return Commit{ID: f[0], AtMs: at * 1000, Parents: len(strings.Fields(f[2])), Subject: f[3]}, true
}

// Read finds a commit by its hash, or by any other name it has.
func Read(ctx context.Context, dir, rev string) (Commit, error) {
	out, err := run(ctx, dir, "", "log", "-1", commitFormat, "--end-of-options", rev, "--")
	if err != nil {
		return Commit{}, err
	}
	c, ok := parseCommit(out)
	if !ok {
		return Commit{}, fmt.Errorf("no commit %s", rev)
	}
	return c, nil
}

// recentLook is how many commits Recent looks through.
const recentLook = 1000

// Recent lists the last commits of all branches whose hash or first line has
// every one of the words, the newest first.
func Recent(ctx context.Context, dir string, words []string, limit int) ([]Commit, error) {
	out, err := run(ctx, dir, "", "log", "-n", strconv.Itoa(recentLook), commitFormat, "--branches", "HEAD", "--")
	if err != nil {
		return nil, err
	}
	var all []Commit
	for line := range strings.Lines(out) {
		if c, ok := parseCommit(line); ok && len(all) < limit && hasWords(c.ID[:min(len(c.ID), 12)]+" "+c.Subject, words) {
			all = append(all, c)
		}
	}
	return all, nil
}

// FilesNamed lists the files of a working folder, from its top, whose path has
// every one of the words. Without words they are the ones changed since the last
// commit.
func FilesNamed(ctx context.Context, root string, words []string, limit int) ([]string, error) {
	which := []string{"ls-files", "-z", "--others", "--exclude-standard", "--cached"}
	if len(words) == 0 {
		which[4] = "--modified"
	}
	out, err := run(ctx, root, "", which...)
	if err != nil {
		return nil, err
	}
	var byName, byPath []string
	seen := map[string]bool{}
	for path := range strings.SplitSeq(out, "\x00") {
		if path == "" || seen[path] || !hasWords(path, words) {
			continue
		}
		seen[path] = true
		if name := path[strings.LastIndex(path, "/")+1:]; hasWords(name, words) {
			byName = append(byName, path)
		} else {
			byPath = append(byPath, path)
		}
	}
	all := append(byName, byPath...)
	return all[:min(limit, len(all))], nil
}

func hasWords(text string, words []string) bool {
	text = strings.ToLower(text)
	return !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, strings.ToLower(w)) })
}

// HasBranch reports whether a branch of this name is in the repository, or was
// fetched into it.
func HasBranch(ctx context.Context, dir, name string) bool {
	if name == "" || strings.HasPrefix(name, "-") {
		return false
	}
	out, err := run(ctx, dir, "", "for-each-ref", "--format=%(refname)", "refs/heads/"+name, "refs/remotes/*/"+name)
	if err != nil {
		return false
	}
	// A name also lists the branches below it, as fix does fix/token.
	for ref := range strings.Lines(out) {
		ref = strings.TrimSpace(ref)
		if _, remote, ok := strings.Cut(strings.TrimPrefix(ref, "refs/remotes/"), "/"); ref == "refs/heads/"+name || ok && strings.HasPrefix(ref, "refs/remotes/") && remote == name {
			return true
		}
	}
	return false
}

// File is a version of a file: its path from the top of the repository, and the
// ID of its content. A deleted file has no content.
type File struct {
	Path string
	Blob string
}

// parseFiles reads pairs of ":100644 100644 old new M" and a path.
func parseFiles(parts []string) []File {
	var all []File
	for i := 0; i+1 < len(parts); i += 2 {
		f := strings.Fields(parts[i])
		if len(f) != 5 {
			break
		}
		blob := f[3]
		if strings.Trim(blob, "0") == "" {
			blob = ""
		}
		all = append(all, File{Path: parts[i+1], Blob: blob})
	}
	return all
}

// Now reads files of a working folder as they are, by their paths from its top.
// The IDs are those a commit would give them.
func Now(ctx context.Context, root string, paths []string) ([]File, error) {
	var there, out []File
	var names strings.Builder
	for _, p := range paths {
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p)))
		switch {
		case errors.Is(err, os.ErrNotExist):
			out = append(out, File{Path: p})
		case err == nil && info.Mode().IsRegular() && !strings.ContainsAny(p, "\n\""):
			there = append(there, File{Path: p})
			names.WriteString(p + "\n")
		}
	}
	if len(there) == 0 {
		return out, nil
	}
	ids, err := run(ctx, root, names.String(), "hash-object", "--stdin-paths")
	if err != nil {
		return nil, err
	}
	lines := strings.Fields(ids)
	if len(lines) != len(there) {
		return nil, fmt.Errorf("git hash-object named %d of %d files", len(lines), len(there))
	}
	for i := range there {
		there[i].Blob = lines[i]
	}
	return append(out, there...), nil
}

// Uncommitted reads which of these files differ from the commit that is checked
// out, by their paths from the top of the working folder.
func Uncommitted(ctx context.Context, root string, paths []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(paths) == 0 {
		return out, nil
	}
	listed, err := run(ctx, root, strings.Join(paths, "\x00"), "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--pathspec-from-file=-", "--pathspec-file-nul")
	if err != nil {
		// An older Git takes no list there.
		listed, err = run(ctx, root, "", "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	}
	if err != nil {
		return nil, err
	}
	for entry := range strings.SplitSeq(listed, "\x00") {
		if len(entry) > 3 && slices.Contains(paths, entry[3:]) {
			out[entry[3:]] = true
		}
	}
	return out, nil
}
