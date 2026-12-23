//go:build !ios && !android

package filehistory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	t       *testing.T
	root    string
	project string
	store   *Store
	w       *Worktree
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, project: filepath.Join(base, "project"), root: filepath.Join(base, "tree")}
	if err := os.MkdirAll(f.project, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, f.project, "init", "-q", "-b", "main")
	for path, text := range map[string]string{
		"a.txt": "one\ntwo\nthree\nfour\nfive\nsix\nseven\n", "b.txt": "b\n", "dir/c.txt": "c\n", ".gitignore": "ignored/\n*.secret\n",
		"crlf.txt": "x\r\ny\r\n", ".gitattributes": "crlf.txt text eol=lf\n*.txt merge=union\n",
	} {
		f.writeIn(f.project, path, text)
	}
	git(t, f.project, "-c", "core.safecrlf=false", "add", "-A")
	git(t, f.project, "commit", "-qm", "first")
	git(t, f.project, "worktree", "add", "-q", "-b", "work", f.root)
	f.store = New(filepath.Join(base, "state"))
	if f.w, err = f.store.Open(t.Context(), f.root); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) writeIn(root, path, text string) {
	f.t.Helper()
	path = filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) write(path, text string) { f.t.Helper(); f.writeIn(f.root, path, text) }

func (f *fixture) remove(path string) {
	f.t.Helper()
	if err := os.RemoveAll(filepath.Join(f.root, path)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) snap() string {
	f.t.Helper()
	tree, err := f.w.Snapshot(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	return tree
}

// files is everything on disk except Git's own file.
func (f *fixture) files() map[string]string {
	f.t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(f.root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == ".git" {
			return err
		}
		rel, _ := filepath.Rel(f.root, p)
		if d.Type()&os.ModeSymlink != 0 {
			to, err := os.Readlink(p)
			out[rel] = "-> " + to
			return err
		}
		raw, err := os.ReadFile(p)
		st, _ := d.Info()
		out[rel] = string(raw)
		if st.Mode()&0o100 != 0 {
			out[rel] += " (executable)"
		}
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) same(want map[string]string) {
	f.t.Helper()
	got := f.files()
	for path, text := range want {
		if have, ok := got[path]; !ok || have != text {
			f.t.Errorf("%s = %q (exists %v), want %q", path, have, ok, text)
		}
	}
	for path := range got {
		if _, ok := want[path]; !ok {
			f.t.Errorf("%s should not exist", path)
		}
	}
}

func (f *fixture) takeBack(before, after string) error {
	f.t.Helper()
	now := f.snap()
	to, err := f.w.Reverse(f.t.Context(), now, before, after)
	if err != nil {
		return err
	}
	return f.w.Write(f.t.Context(), now, to)
}

func (f *fixture) conflict(err error, path string) {
	f.t.Helper()
	var c *ConflictError
	if !errors.As(err, &c) || c.Path != filepath.Join(f.root, path) {
		f.t.Fatalf("err = %v, want a conflict at %s", err, path)
	}
}

func TestEveryKindOfChangeComesBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write("ignored/keep", "ignored")
	want := f.files()
	status := git(t, f.root, "status", "--porcelain")
	before := f.snap()
	f.write("a.txt", "changed\n")
	f.write("crlf.txt", "x\ny\r\nz\n")
	f.write("new/deep/file.txt", "new\n")
	f.write("with space ü.txt", "new\n")
	f.remove("b.txt")
	f.remove("dir")
	f.write("dir", "a file where a folder was")
	if err := os.Chmod(filepath.Join(f.root, "a.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", filepath.Join(f.root, "link")); err != nil {
		t.Fatal(err)
	}
	after := f.snap()
	files, n, err := f.w.Diff(t.Context(), after, before)
	if err != nil || n != 8 || len(files) != 8 {
		t.Fatalf("diff = %+v, %d, %v", files, n, err)
	}
	if files[0].Path != filepath.Join(f.root, "a.txt") || files[0].Kind != "update" || files[0].Additions != 7 || !strings.Contains(files[0].Diff, "-changed") {
		t.Fatalf("first file = %+v", files[0])
	}
	if err := f.takeBack(before, after); err != nil {
		t.Fatal(err)
	}
	f.same(want)
	if _, err := os.Stat(filepath.Join(f.root, "new")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the empty folder stayed")
	}
	if got := git(t, f.root, "status", "--porcelain"); got != status {
		t.Fatalf("project status = %q, want %q", got, status)
	}
	if refs := git(t, f.project, "for-each-ref"); strings.Contains(refs, "kong") {
		t.Fatalf("the project's repository was changed: %s", refs)
	}
}

func TestOwnEditsStayAndOverlapsRestoreNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	before := f.snap()
	f.write("a.txt", "ONE\ntwo\nthree\nfour\nfive\nsix\nseven\n")
	f.write("made.txt", "made\n")
	after := f.snap()
	f.write("a.txt", "ONE\ntwo\nthree\nfour\nfive\nsix\nSEVEN\n")
	f.write("mine.txt", "mine\n")
	if err := f.takeBack(before, after); err != nil {
		t.Fatal(err)
	}
	got := f.files()
	if got["a.txt"] != "one\ntwo\nthree\nfour\nfive\nsix\nSEVEN\n" || got["mine.txt"] != "mine\n" || got["made.txt"] != "" {
		t.Fatalf("files = %q", got)
	}

	before = f.snap()
	f.write("a.txt", "agent\n")
	f.write("made.txt", "made\n")
	after = f.snap()
	f.write("a.txt", "mine\n")
	want := f.files()
	f.conflict(f.takeBack(before, after), "a.txt")
	f.same(want)

	// A file the turn made and the user then edited.
	f.write("a.txt", "agent\n")
	f.write("made.txt", "made and edited\n")
	f.conflict(f.takeBack(before, after), "made.txt")
}

func TestIgnoredFilesAreNeverTouched(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write("key.secret", "key")
	before := f.snap()
	f.write(".gitignore", "ignored/\n")
	f.write("made.txt", "made")
	after := f.snap()
	want := f.files()
	f.conflict(f.takeBack(before, after), "key.secret") // it was there before
	f.same(want)

	f = newFixture(t)
	before = f.snap()
	f.remove("b.txt")
	f.write(".gitignore", "ignored/\n*.secret\nb.txt\n")
	after = f.snap()
	f.write("b.txt", "ignored now")
	want = f.files()
	f.conflict(f.takeBack(before, after), "b.txt")
	f.same(want)

	// A tracked file that the ignore rules match is still recorded.
	f = newFixture(t)
	f.write("tracked.secret", "1")
	git(t, f.root, "add", "-f", "tracked.secret")
	want = f.files()
	before = f.snap()
	f.write("tracked.secret", "2")
	after = f.snap()
	if err := f.takeBack(before, after); err != nil {
		t.Fatal(err)
	}
	f.same(want)
}

func TestNestedRepositoryIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	before := f.snap()
	f.write("nested/x", "x")
	git(t, filepath.Join(f.root, "nested"), "init", "-q")
	git(t, filepath.Join(f.root, "nested"), "add", "-A")
	git(t, filepath.Join(f.root, "nested"), "commit", "-qm", "x")
	f.conflict(f.takeBack(before, f.snap()), "nested")
}

func TestStillOnFollowsCommitsNotBranchSwitches(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	head := f.w.Head(t.Context())
	git(t, f.root, "checkout", "-q", "-b", "feature")
	f.write("b.txt", "2")
	git(t, f.root, "commit", "-qam", "second")
	if !f.w.StillOn(t.Context(), head) {
		t.Fatal("a commit on a new branch counts as a switch")
	}
	head = f.w.Head(t.Context())
	git(t, f.root, "checkout", "-q", "work")
	if f.w.StillOn(t.Context(), head) {
		t.Fatal("a branch switch was missed")
	}
}

func TestSettleAfterACutShortWrite(t *testing.T) {
	t.Parallel()
	for _, want := range []string{"from", "to"} {
		t.Run(want, func(t *testing.T) {
			f := newFixture(t)
			f.w.lockWait = 200 * time.Millisecond
			to := f.snap()
			toFiles := f.files()
			f.write("a.txt", "agent\n")
			f.write("b.txt", "agent\n")
			f.write("made.txt", "made\n")
			from := f.snap()
			fromFiles := f.files()
			f.write("b.txt", "b\n") // the only file that was written back
			f.write("dir/c.txt", "mine")
			target, files := from, fromFiles
			if want == "to" {
				target, files = to, toFiles
			}
			files["dir/c.txt"] = "mine"
			// The stopped Git left its lock and a broken index.
			f.write("../lock", "")
			if err := os.Rename(filepath.Join(filepath.Dir(f.root), "lock"), f.w.index+".lock"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.w.index, []byte("broken"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := f.w.Settle(t.Context(), from, to, target); err != nil {
				t.Fatal(err)
			}
			f.same(files)
		})
	}
}

func TestWriteRefusesAnOldSnapshot(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	to := f.snap()
	f.write("a.txt", "agent\n")
	from := f.snap()
	f.write("a.txt", "mine, just now\n")
	want := f.files()
	if err := f.w.Write(t.Context(), from, to); err == nil {
		t.Fatal("a file that changed after the snapshot was overwritten")
	}
	f.same(want)
}

func TestWorktreesOfOneRepositoryStartTogether(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	errs := make(chan error)
	const n = 6
	for i := range n {
		root := fmt.Sprintf("%s-%d", f.root, i)
		git(t, f.project, "worktree", "add", "-q", "--detach", root)
		go func() {
			w, err := f.store.Open(t.Context(), root)
			if err == nil {
				_, err = w.Snapshot(t.Context())
			}
			errs <- err
		}()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}

func TestSweepDropsOldRecordsAndGoneWorktrees(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	now := time.Now()
	old, recent := f.snap(), ""
	f.write("a.txt", "2")
	recent = f.snap()
	err := f.w.Do(t.Context(), func(j *Journal) error {
		j.Last = recent
		j.Turns = []Turn{
			{ID: "1", SessionID: "s", TurnID: "t1", Before: old, StartedMs: now.Add(-31 * 24 * time.Hour).UnixMilli()},
			{ID: "2", SessionID: "s", TurnID: "t2", Before: recent, StartedMs: now.UnixMilli()},
			{ID: "3", SessionID: "deleted", TurnID: "t3", Before: recent, StartedMs: now.UnixMilli()},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	exists := func(id string) bool { return id == "s" }
	again := New(filepath.Dir(f.store.dir)) // as after a restart
	again.Sweep(t.Context(), now, exists)
	if err := f.w.Do(t.Context(), func(j *Journal) error {
		if len(j.Turns) != 2 || j.Turns[0].ID != "2" || j.Turns[1].Before != "" {
			t.Fatalf("turns = %+v", j.Turns)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	refs, err := f.w.git(context.Background(), "for-each-ref", "--format=%(refname)")
	if err != nil || strings.Contains(refs, old) || !strings.Contains(refs, recent) {
		t.Fatalf("refs = %s, %v", refs, err)
	}
	git(t, f.project, "worktree", "remove", "--force", f.root)
	again.Sweep(t.Context(), now, exists)
	if left, _ := os.ReadDir(f.store.dir); len(left) != 0 || len(again.All()) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func (f *fixture) packs() (packs, loose int) {
	f.t.Helper()
	found, _ := filepath.Glob(filepath.Join(f.w.store, "objects", "pack", "*.pack"))
	files, _ := filepath.Glob(filepath.Join(f.w.store, "objects", "??", "*"))
	return len(found), len(files)
}

func TestFirstSnapshotTakesFilesFromTheProject(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for i := range 100 {
		f.writeIn(f.project, fmt.Sprintf("many/%d.txt", i), fmt.Sprintf("file %d\n", i))
	}
	git(t, f.project, "add", "-A")
	git(t, f.project, "commit", "-qm", "many")
	git(t, f.root, "merge", "-q", "main")
	f.write("a.txt", "not committed\n")
	want := f.files()
	tree := f.snap()
	if packs, loose := f.packs(); packs != 1 || loose > 20 {
		t.Fatalf("%d packs and %d single files, want the project's files in one pack", packs, loose)
	}
	// Another worktree of the project finds them there.
	other := filepath.Join(filepath.Dir(f.root), "other")
	git(t, f.project, "worktree", "add", "-q", "-b", "other", other)
	w, err := f.store.Open(t.Context(), other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if packs, _ := f.packs(); packs != 1 {
		t.Fatalf("%d packs after a second worktree, want 1", packs)
	}
	// Nothing depends on the project's repository afterwards.
	if out, err := f.w.gitStore(t.Context(), "", "fsck", "--full", "--strict"); err != nil {
		t.Fatalf("fsck: %v %s", err, out)
	}
	f.remove("many")
	f.write("a.txt", "changed\n")
	if err := f.w.Write(t.Context(), f.snap(), tree); err != nil {
		t.Fatal(err)
	}
	f.same(want)
}

func TestFirstSnapshotKeepsConvertedFilesAsTheyAre(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.writeIn(f.project, ".gitattributes", "*.txt text eol=crlf\n")
	for i := range 100 {
		f.writeIn(f.project, fmt.Sprintf("many/%d.txt", i), fmt.Sprintf("file %d\r\nend\r\n", i))
	}
	git(t, f.project, "-c", "core.safecrlf=false", "add", "-A")
	git(t, f.project, "commit", "-qm", "many")
	git(t, f.root, "merge", "-q", "main")
	want := f.files()
	if want["many/7.txt"] != "file 7\r\nend\r\n" {
		t.Fatalf("checkout = %q", want["many/7.txt"])
	}
	tree := f.snap()
	if _, loose := f.packs(); loose > 20 {
		t.Fatalf("%d single files, want one pack", loose)
	}
	f.remove("many")
	if err := f.w.Write(t.Context(), f.snap(), tree); err != nil {
		t.Fatal(err)
	}
	f.same(want)
}
