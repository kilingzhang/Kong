//go:build !ios && !android

package gitfacts

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// What happened in a repository since some time is in the logs Git keeps of
// what each name pointed to. They tell a commit made on this computer from one
// that was pulled, and they know of a push. Reading them starts no program.

const (
	// maxCommits is how many commits one look takes in, the latest first.
	maxCommits = 500
	// maxLogRead is how much of the end of a log is read.
	maxLogRead = 1 << 20

	headRef    = "HEAD"
	remoteRefs = "refs/remotes/"
)

// Move is one line of such a log: what a name pointed to, and points to since.
type Move struct {
	Ref string
	// Worktree names the working folder whose HEAD moved, and is empty for the
	// first one of the repository.
	Worktree string
	Old, New string
	AtMs     int64
	How      string
}

// Folder is the working folder whose HEAD moved, or "" when it is gone.
func (m Move) Folder(store string) string {
	if m.Worktree == "" {
		return strings.TrimSuffix(store, string(filepath.Separator)+".git")
	}
	link, err := os.ReadFile(filepath.Join(store, "worktrees", m.Worktree, "gitdir"))
	if err != nil {
		return ""
	}
	return resolved(filepath.Dir(from(filepath.Join(store, "worktrees", m.Worktree), string(link))))
}

// madeHow begins the lines of commits that were made here.
var madeHow = []string{"commit", "cherry-pick", "revert", "am:", "am ("}

// rebasedHow are the steps of a rebase that make a commit.
var rebasedHow = []string{"(pick)", "(reword)", "(edit)", "(squash)", "(fixup)", "(continue)"}

// Made reports whether the commit it moved to was made on this computer.
func (m Move) Made() bool {
	if m.Ref != headRef {
		return false
	}
	if strings.HasPrefix(m.How, "rebase") {
		return slices.ContainsFunc(rebasedHow, func(step string) bool { return strings.Contains(m.How, step) })
	}
	return slices.ContainsFunc(madeHow, func(how string) bool { return strings.HasPrefix(m.How, how) })
}

// Pushed is the branch that was pushed from this computer, if one was.
func (m Move) Pushed() (branch string, ok bool) {
	branch = BranchOf(m.Ref)
	return branch, strings.HasPrefix(m.Ref, remoteRefs) && branch != "" && m.How == "update by push"
}

// created reports whether the name is new, and so says nothing of what is new
// in the repository.
func (m Move) created() bool { return !named(m.Old) && !m.Made() }

// named reports whether an ID in a log is one, and not the zeros for nothing.
func named(id string) bool { return strings.Trim(id, "0") != "" }

// logs lists the files Git writes the moves in, HEAD of every working folder
// first.
func logs(store string) []Move {
	out := []Move{{Ref: headRef}}
	if trees, err := os.ReadDir(filepath.Join(store, "worktrees")); err == nil {
		for _, t := range trees {
			out = append(out, Move{Ref: headRef, Worktree: t.Name()})
		}
	}
	root := filepath.Join(store, "logs")
	_ = filepath.WalkDir(filepath.Join(root, "refs", "remotes"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if rel, err := filepath.Rel(root, path); err == nil {
			out = append(out, Move{Ref: filepath.ToSlash(rel)})
		}
		return nil
	})
	return out
}

func (m Move) logFile(store string) string {
	if m.Worktree != "" {
		return filepath.Join(store, "worktrees", m.Worktree, "logs", headRef)
	}
	return filepath.Join(store, "logs", filepath.FromSlash(m.Ref))
}

// Moves lists the moves since a time, of HEAD in every working folder and of
// what is known of the remotes, the earliest first of each. store is the folder
// all working folders share.
func Moves(store string, sinceMs int64) ([]Move, error) {
	var out []Move
	for _, l := range logs(store) {
		path := l.logFile(store)
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) || err == nil && info.ModTime().UnixMilli()+1000 < sinceMs {
			continue
		}
		if err != nil {
			return nil, err
		}
		lines, err := lastLines(path, info.Size())
		if err != nil {
			return nil, err
		}
		for line := range bytes.Lines(lines) {
			if m, ok := parseMove(l, string(line)); ok && m.AtMs+999 >= sinceMs {
				out = append(out, m)
			}
		}
	}
	return out, nil
}

func lastLines(path string, size int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cut := size > maxLogRead
	if cut {
		if _, err := f.Seek(-maxLogRead, io.SeekEnd); err != nil {
			return nil, err
		}
	}
	all, err := io.ReadAll(f)
	if cut {
		_, all, _ = bytes.Cut(all, []byte("\n"))
	}
	return all, err
}

// parseMove reads "old new Name <mail> 1766540000 +0900\tcommit: words".
func parseMove(m Move, line string) (Move, bool) {
	head, how, _ := strings.Cut(strings.TrimRight(line, "\r\n"), "\t")
	f := strings.Fields(head)
	if len(f) < 4 {
		return m, false
	}
	at, err := strconv.ParseInt(f[len(f)-2], 10, 64)
	if err != nil {
		return m, false
	}
	m.Old, m.New, m.AtMs, m.How = f[0], f[1], at*1000, how
	return m, true
}

// Commits lists the commits that these moves brought into the repository and
// that are still in it, with what they changed, the earliest first.
func Commits(ctx context.Context, store string, moves []Move) ([]Commit, error) {
	var known, tips []string
	first := map[string]bool{}
	for _, m := range moves {
		if m.created() {
			if m.Ref == headRef { // a new working folder begins with old work
				known = append(known, m.New)
			}
			continue
		}
		if log := m.logFile(""); !first[log] {
			first[log] = true
			if named(m.Old) {
				known = append(known, m.Old)
			}
		}
		if named(m.New) && !slices.Contains(tips, m.New) {
			tips = append(tips, m.New)
		}
	}
	// A commit that was amended since is no news.
	dropped, err := Dropped(ctx, store, tips)
	if err != nil {
		return nil, err
	}
	tips = slices.DeleteFunc(tips, func(id string) bool { return dropped[id] })
	if len(tips) == 0 {
		return nil, nil
	}
	ask := strings.Join(tips, "\n") + "\n"
	for _, id := range known {
		ask += "^" + id + "\n"
	}
	return listed(ctx, store, ask, "--stdin", "--ignore-missing", "--topo-order", "--reverse", "--max-count="+strconv.Itoa(maxCommits))
}

// Show reads one commit with what it changed.
func Show(ctx context.Context, store, id string) (Commit, error) {
	all, err := listed(ctx, store, "", "--max-count=1", id, "--")
	if err != nil {
		return Commit{}, err
	}
	if len(all) != 1 {
		return Commit{}, errors.New("no commit " + id)
	}
	return all[0], nil
}

func listed(ctx context.Context, store, stdin string, which ...string) ([]Commit, error) {
	args := append([]string{"log", "--raw", "-z", "--no-abbrev", "--no-renames", "--format=%x01%H%x00%ct%x00%P%x00%s%x00%B%x00"}, which...)
	out, err := run(ctx, store, stdin, args...)
	if err != nil {
		return nil, err
	}
	var all []Commit
	for part := range strings.SplitSeq(out, "\x01") {
		f := strings.SplitN(part, "\x00", 6)
		if len(f) < 5 {
			continue
		}
		c, ok := parseCommit(strings.Join(f[:4], "\x00"))
		if !ok {
			continue
		}
		c.Message = strings.TrimSpace(f[4])
		if len(f) == 6 {
			c.Files = parseFiles(strings.Split(strings.TrimLeft(f[5], "\x00\n"), "\x00"))
		}
		all = append(all, c)
	}
	return all, nil
}

// Dropped finds the commits among ids that nothing in the repository holds any
// more, as after an amend or a rebase.
func Dropped(ctx context.Context, store string, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	args := append([]string{"rev-list", "--ignore-missing", "--max-count=5000"}, ids...)
	args = append(args, "--not", "--branches", "--remotes", "--tags")
	args = append(args, heads(store)...)
	listed, err := run(ctx, store, "", args...)
	if err != nil {
		return nil, err
	}
	for id := range strings.Lines(listed) {
		if id = strings.TrimSpace(id); slices.Contains(ids, id) {
			out[id] = true
		}
	}
	return out, nil
}

// heads are the commits checked out without a branch.
func heads(store string) []string {
	files := []string{filepath.Join(store, headRef)}
	if trees, err := os.ReadDir(filepath.Join(store, "worktrees")); err == nil {
		for _, t := range trees {
			files = append(files, filepath.Join(store, "worktrees", t.Name(), headRef))
		}
	}
	var out []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if id := strings.TrimSpace(string(b)); err == nil && len(id) >= 40 && !strings.HasPrefix(id, "ref:") {
			out = append(out, id)
		}
	}
	return out
}

// OnlyOn lists the commits that a pushed branch holds and no other branch of
// its remotes does. ref is the name of the branch there, as in a Move.
func OnlyOn(ctx context.Context, store, ref, id string) ([]string, error) {
	if to, err := run(ctx, store, "", "symbolic-ref", "--quiet", remoteOf(ref)+"/HEAD"); err == nil && strings.TrimSpace(to) == ref {
		return nil, nil // the main branch holds everybody's work
	}
	out, err := run(ctx, store, "", "rev-list", "--max-count="+strconv.Itoa(maxCommits), id, "--not", "--exclude="+strings.TrimPrefix(ref, remoteRefs), "--remotes")
	return strings.Fields(out), err
}

// Holding lists the names of the remotes' branches that hold a commit.
func Holding(ctx context.Context, store, commit string) ([]string, error) {
	out, err := run(ctx, store, "", "for-each-ref", "--format=%(refname)", "--contains="+commit, remoteRefs)
	return strings.Fields(out), err
}

// BranchOf is the branch that a name of a remote's branch stands for.
func BranchOf(ref string) string {
	_, branch, _ := strings.Cut(strings.TrimPrefix(ref, remoteRefs), "/")
	return branch
}

func remoteOf(ref string) string {
	remote, _, _ := strings.Cut(strings.TrimPrefix(ref, remoteRefs), "/")
	return remoteRefs + remote
}
