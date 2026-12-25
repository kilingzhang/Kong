//go:build !ios && !android

package gitfacts

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type scratch struct {
	t   *testing.T
	dir string
}

func newScratch(t *testing.T) scratch {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := scratch{t, dir}
	s.git("init", "--quiet", "--initial-branch=main")
	return s
}

func (s scratch) git(args ...string) string {
	s.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", s.dir, "-c", "user.name=a", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (s scratch) write(path, text string) {
	s.t.Helper()
	full := filepath.Join(s.dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s scratch) commit(message string) string {
	s.git("add", "-A")
	s.git("commit", "--quiet", "-m", message)
	return s.git("rev-parse", "HEAD")
}

func TestOpen(t *testing.T) {
	if _, err := Open(t.Context(), t.TempDir()); !errors.Is(err, ErrNoRepo) {
		t.Errorf("a plain folder: %v", err)
	}
	s := newScratch(t)
	s.write("a.txt", "1")
	s.commit("one")
	s.git("remote", "add", "origin", "git@github.com:acme/app.git")
	other := filepath.Join(filepath.Dir(s.dir), filepath.Base(s.dir)+"-wt")
	s.git("worktree", "add", "--quiet", "-b", "fix", other)
	t.Cleanup(func() { _ = os.RemoveAll(other) })
	main, err := Open(t.Context(), s.dir)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := Open(t.Context(), other)
	if err != nil || wt.Store != main.Store || wt.Root == main.Root || !strings.Contains(wt.Remotes, "acme/app") {
		t.Errorf("main %+v, worktree %+v, %v", main, wt, err)
	}
	for _, top := range []string{main.Root, wt.Root} {
		if store, ok := StoreOf(top); !ok || store != main.Store {
			t.Errorf("the store of %s is %s, %v", top, store, ok)
		}
	}
	if _, ok := StoreOf(t.TempDir()); ok {
		t.Error("a plain folder has a store")
	}
}

// What a file is called in a commit is what Now called it before, also through
// a line ending filter, an amend, and a squash.
func TestSameVersions(t *testing.T) {
	s := newScratch(t)
	s.write(".gitattributes", "*.txt text\n")
	s.write("gone.txt", "x")
	s.commit("start")
	s.write("dir/a.txt", "one\r\ntwo\r\n")
	s.write("b.txt", "b")
	if err := os.Remove(filepath.Join(s.dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	paths := []string{"dir/a.txt", "b.txt", "gone.txt"}
	now, err := Now(t.Context(), s.dir, paths)
	if err != nil {
		t.Fatal(err)
	}
	if open, err := Uncommitted(t.Context(), s.dir, append(paths, ".gitattributes")); err != nil || len(open) != 3 {
		t.Errorf("not committed: %v, %v", open, err)
	}
	made := s.commit("work\n\nmore words")
	same := func(commit string) {
		t.Helper()
		c, err := Show(t.Context(), s.dir, commit)
		got := c.Files
		if err != nil || len(got) != len(now) {
			t.Fatalf("the commit has %v, %v", got, err)
		}
		for _, f := range now {
			if !slices.Contains(got, f) {
				t.Errorf("%+v is not in %v", f, got)
			}
		}
	}
	same(made)
	s.git("commit", "--quiet", "--amend", "-m", "reworded")
	amended := s.git("rev-parse", "HEAD")
	same(amended)
	if open, err := Uncommitted(t.Context(), s.dir, paths); err != nil || len(open) != 0 {
		t.Errorf("all is committed, and %v, %v", open, err)
	}
}

func (s scratch) moves(since int64) []Move {
	s.t.Helper()
	all, err := Moves(filepath.Join(s.dir, ".git"), since)
	if err != nil {
		s.t.Fatal(err)
	}
	return all
}

func (s scratch) commits(since int64) (ids []string, made map[string]bool) {
	s.t.Helper()
	moves := s.moves(since)
	all, err := Commits(s.t.Context(), filepath.Join(s.dir, ".git"), moves)
	if err != nil {
		s.t.Fatal(err)
	}
	made = map[string]bool{}
	for _, m := range moves {
		made[m.New] = made[m.New] || m.Made()
	}
	for _, c := range all {
		ids = append(ids, c.ID)
	}
	return ids, made
}

// nextSecond waits until Git writes another time, and returns it.
func nextSecond() int64 {
	now := time.Now()
	next := now.Truncate(time.Second).Add(time.Second)
	time.Sleep(next.Sub(now) + 10*time.Millisecond)
	return next.UnixMilli()
}

// What the logs tell: which commits are new, which of them were made here, and
// what was pushed.
func TestMoves(t *testing.T) {
	s := newScratch(t)
	if got := s.moves(0); len(got) != 0 {
		t.Errorf("a new repository moved: %+v", got)
	}
	s.write("a", "1")
	first := s.commit("one")
	if ids, made := s.commits(0); !slices.Equal(ids, []string{first}) || !made[first] {
		t.Errorf("after the first commit: %v, %v", ids, made)
	}
	hub := filepath.Join(t.TempDir(), "hub.git")
	s.git("init", "--quiet", "--bare", "--initial-branch=main", hub)
	s.git("remote", "add", "origin", hub)
	s.git("push", "--quiet", "-u", "origin", "main")
	s.git("remote", "set-head", "origin", "main")

	mate := scratch{t, filepath.Join(t.TempDir(), "mate")}
	s.git("clone", "--quiet", hub, mate.dir)
	mate.write("theirs", "1")
	theirs := mate.commit("theirs")
	mate.git("push", "--quiet")

	since := nextSecond()
	s.git("pull", "--quiet", "--ff-only")
	if ids, made := s.commits(since); !slices.Equal(ids, []string{theirs}) || made[theirs] {
		t.Errorf("after a pull: %v, made here %v", ids, made)
	}

	since = nextSecond()
	s.git("checkout", "--quiet", "-b", "fix/token")
	if ids, _ := s.commits(since); len(ids) != 0 {
		t.Errorf("a new branch brings %v", ids)
	}
	s.write("b", "1")
	mine := s.commit("mine\n\nfor T-3")
	s.git("push", "--quiet", "origin", "fix/token")
	moves := s.moves(since)
	at := slices.IndexFunc(moves, func(m Move) bool { b, ok := m.Pushed(); return ok && b == "fix/token" })
	if at < 0 || moves[at].New != mine {
		t.Fatalf("the push is not in %+v", moves)
	}
	store := filepath.Join(s.dir, ".git")
	if only, err := OnlyOn(t.Context(), store, moves[at].Ref, mine); err != nil || !slices.Equal(only, []string{mine}) {
		t.Errorf("the branch alone holds %v, %v", only, err)
	}
	if only, err := OnlyOn(t.Context(), store, "refs/remotes/origin/main", theirs); err != nil || len(only) != 0 {
		t.Errorf("the main branch alone holds %v, %v", only, err)
	}
	all, err := Commits(t.Context(), store, moves)
	if err != nil || len(all) != 1 || all[0].Subject != "mine" || all[0].Message != "mine\n\nfor T-3" || len(all[0].Files) != 1 || all[0].Files[0].Path != "b" || all[0].Files[0].Blob == "" {
		t.Errorf("the commit reads as %+v, %v", all, err)
	}

	// An amended commit takes the place of the one before it.
	s.git("commit", "--quiet", "--amend", "-m", "mine, reworded")
	amended := s.git("rev-parse", "HEAD")
	if gone, err := Dropped(t.Context(), store, []string{mine, amended, theirs, strings.Repeat("ab", 20)}); err != nil || len(gone) != 0 {
		t.Errorf("a commit the remote still has is dropped: %v, %v", gone, err)
	}
	s.git("push", "--quiet", "--force", "origin", "fix/token")
	if gone, err := Dropped(t.Context(), store, []string{mine, amended, theirs}); err != nil || len(gone) != 1 || !gone[mine] {
		t.Errorf("dropped are %v, %v", gone, err)
	}

	// The commits of another working folder, also without a branch.
	since = nextSecond()
	wt := scratch{t, filepath.Join(t.TempDir(), "wt")}
	s.git("worktree", "add", "--quiet", "--detach", wt.dir)
	wt.write("c", "1")
	there := wt.commit("in a worktree")
	if ids, made := s.commits(since); !slices.Equal(ids, []string{there}) || !made[there] {
		t.Errorf("from a worktree: %v, %v", ids, made)
	}
	for _, m := range s.moves(since) {
		if want, _ := filepath.EvalSymlinks(wt.dir); m.New == there && m.Folder(store) != want {
			t.Errorf("the commit was made in %s, want %s", m.Folder(store), want)
		}
	}
	if gone, err := Dropped(t.Context(), store, []string{there}); err != nil || len(gone) != 0 {
		t.Errorf("what a worktree has checked out is dropped: %v, %v", gone, err)
	}

	// A rebase makes its commits anew.
	since = nextSecond()
	mate.write("theirs", "2")
	mate.commit("theirs again")
	mate.git("push", "--quiet")
	s.git("fetch", "--quiet")
	s.git("rebase", "--quiet", "origin/main")
	rebased := s.git("rev-parse", "HEAD")
	ids, made := s.commits(since)
	if len(ids) != 2 || ids[1] != rebased || !made[rebased] || made[ids[0]] {
		t.Errorf("after a rebase onto %v: %v, made here %v", rebased, ids, made)
	}
}

func TestRead(t *testing.T) {
	s := newScratch(t)
	s.write("a", "1")
	id := s.commit("one")
	s.git("branch", "fix/token")
	if c, err := Read(t.Context(), s.dir, id[:8]); err != nil || c.ID != id || c.Subject != "one" {
		t.Errorf("read = %+v, %v", c, err)
	}
	for _, rev := range []string{"deadbeef", "--all", ""} {
		if c, err := Read(t.Context(), s.dir, rev); err == nil && rev != "" {
			t.Errorf("%q reads as %+v", rev, c)
		}
	}
	if !HasBranch(t.Context(), s.dir, "fix/token") || HasBranch(t.Context(), s.dir, "fix") || HasBranch(t.Context(), s.dir, "--all") {
		t.Error("branches are not told apart")
	}
}

func TestOffers(t *testing.T) {
	s := newScratch(t)
	s.write("auth/refresh.go", "1")
	s.write("docs/refresh notes.md", "1")
	first := s.commit("fix(auth): one refresh at a time")
	s.git("checkout", "--quiet", "-b", "other")
	s.write("b", "1")
	second := s.commit("Add b")
	s.git("checkout", "--quiet", "-")
	s.write("auth/refresh.go", "2")
	s.write("new.txt", "1")
	ids := func(words ...string) (out []string) {
		all, err := Recent(t.Context(), s.dir, words, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range all {
			out = append(out, c.ID)
		}
		return out
	}
	if got := ids(); len(got) != 2 || !slices.Contains(got, first) || !slices.Contains(got, second) {
		t.Errorf("recent = %v", got)
	}
	if got := ids("ONE", "auth"); len(got) != 1 || got[0] != first {
		t.Errorf("by words = %v", got)
	}
	if got := ids(second[:7]); len(got) != 1 || got[0] != second {
		t.Errorf("by hash = %v", got)
	}
	files := func(words ...string) []string {
		all, err := FilesNamed(t.Context(), s.dir, words, 10)
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	if got := files(); !slices.Equal(got, []string{"new.txt", "auth/refresh.go"}) {
		t.Errorf("changed files = %q", got)
	}
	if got := files("auth"); !slices.Equal(got, []string{"auth/refresh.go"}) {
		t.Errorf("files in auth = %q", got)
	}
	if got := files("refresh"); len(got) != 2 {
		t.Errorf("files named refresh = %q", got)
	}
}
