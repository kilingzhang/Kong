//go:build !ios && !android

package wsfs

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// replaceAt writes a file the way Git does: beside it, and then in its place.
func replaceAt(t *testing.T, root, rel, data string) {
	t.Helper()
	writeAt(t, root, rel+".lock", data)
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.Rename(full+".lock", full); err != nil {
		t.Fatal(err)
	}
}

// waitView reads the reports until the runner knows a file of the view with that
// text, or that it is gone when want is empty.
func waitView(t *testing.T, store *LeaseStore, auth kongproto.WSFSAuth, ch <-chan kongproto.WSFSChangeEvent, rel, want string) {
	t.Helper()
	for {
		ev := nextWith(t, ch, rel)
		at := slices.IndexFunc(ev.Stats, func(s kongproto.WSFSChangedStat) bool { return s.Path == rel && !s.Folder })
		if at < 0 {
			t.Fatalf("the report does not say what %s is now: %+v", rel, ev)
		}
		told := ev.Stats[at].Stat
		out, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: auth, Path: rel}, false)
		switch {
		case want == "" && err != nil && told == nil:
			return
		case want != "" && err == nil && string(out.Data) == want && told != nil && told.Size == out.Stat.Size && told.ModTimeUnixMs == out.Stat.ModTimeUnixMs:
			return
		}
	}
}

func drain(ch <-chan kongproto.WSFSChangeEvent) {
	for range len(ch) {
		<-ch
	}
}

func noReport(t *testing.T, ch <-chan kongproto.WSFSChangeEvent, after string) {
	t.Helper()
	for deadline := time.After(300 * time.Millisecond); ; {
		select {
		case ev := <-ch:
			if len(ev.ChangedPaths) > 0 {
				t.Fatalf("%s was reported as a change of %v", after, ev.ChangedPaths)
			}
		case <-deadline:
			return
		}
	}
}

func TestGitViewIsReportedLikeTheRest(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeAt(t, root, "a.go", "a")
	writeAt(t, root, ".git/HEAD", "ref: refs/heads/main\n")
	writeAt(t, root, ".git/config", "[core]\n")
	writeAt(t, root, ".git/index", "1")
	store, lease, auth, ch := newWatchedLease(t, root)
	view := listed(t, store, auth, ".git")
	if !view.Reported || len(view.Entries) != 2 {
		t.Fatalf("the listing is not kept: %+v", view)
	}
	tree, err := store.Tree(kongproto.WSFSTreeInput{WSFSAuth: auth})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(tree.Folders, func(f kongproto.WSFSTreeFolder) bool { return f.Path == ".git" && len(f.Entries) == 2 }) {
		t.Errorf("the tree lacks the view: %+v", tree.Folders)
	}
	date := func() int64 {
		out, err := store.Stat(kongproto.WSFSStatInput{WSFSAuth: auth, Path: ".git"})
		if err != nil {
			t.Fatal(err)
		}
		return out.Stat.ModTimeUnixMs
	}
	before := date()

	// What the runner does not see is nothing to it.
	time.Sleep(20 * time.Millisecond)
	replaceAt(t, root, ".git/index", "2")
	writeAt(t, root, ".git/refs/heads/new", "x")
	noReport(t, ch, "a change of the index")
	if date() != before {
		t.Error("the folder has a new date although nothing in the view changed")
	}

	replaceAt(t, root, ".git/HEAD", "ref: refs/heads/new\n")
	waitView(t, store, auth, ch, ".git/HEAD", "ref: refs/heads/new\n")
	replaceAt(t, root, ".git/config", "[core]\n\tbare = false\n")
	waitView(t, store, auth, ch, ".git/config", "[core]\n\tbare = false\n")
	if date() == before {
		t.Error("the folder keeps its date although a file in the view changed")
	}

	// The next command of the agent finds the branch this one switched to.
	changed, _, _ := lease.CaptureChangesDuring(func() error {
		replaceAt(t, root, ".git/HEAD", "ref: refs/heads/main\n")
		return nil
	})
	if !slices.Contains(changed, ".git/HEAD") {
		t.Errorf("a command that switches the branch says it changed %v", changed)
	}

	// The comparison with the disk finds nothing to add.
	time.Sleep(100 * time.Millisecond)
	drain(ch)
	lease.watcher.checkTold()
	noReport(t, ch, "a comparison")
}

func TestGitViewOfAWorktree(t *testing.T) {
	t.Parallel()
	repo, root := t.TempDir(), t.TempDir()
	writeAt(t, repo, ".git/HEAD", "ref: refs/heads/main\n")
	writeAt(t, repo, ".git/config", "[core]\n")
	writeAt(t, repo, ".git/worktrees/two/HEAD", "ref: refs/heads/two\n")
	writeAt(t, repo, ".git/worktrees/two/commondir", "../..\n")
	writeAt(t, root, ".git", "gitdir: "+filepath.Join(repo, ".git", "worktrees", "two")+"\n")
	store, _, auth, ch := newWatchedLease(t, root)
	if view := listed(t, store, auth, ".git"); !view.Reported || len(view.Entries) != 2 {
		t.Fatalf("the listing is not kept: %+v", view)
	}
	replaceAt(t, repo, ".git/HEAD", "ref: refs/heads/other\n")
	noReport(t, ch, "the branch of the repository itself")
	replaceAt(t, repo, ".git/worktrees/two/HEAD", "ref: refs/heads/three\n")
	waitView(t, store, auth, ch, ".git/HEAD", "ref: refs/heads/three\n")
	replaceAt(t, repo, ".git/config", "[core]\n\tbare = false\n")
	waitView(t, store, auth, ch, ".git/config", "[core]\n\tbare = false\n")
}

func TestGitViewComesAndGoes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeAt(t, root, "a.go", "a")
	store, lease, auth, ch := newWatchedLease(t, root)
	if _, err := store.ReaddirPlus(kongproto.WSFSReaddirPlusInput{WSFSAuth: auth, Path: ".git"}); !os.IsNotExist(err) {
		t.Fatalf("a folder without a repository: %v", err)
	}
	for _, branch := range []string{"one", "two"} {
		writeAt(t, root, ".git/HEAD", "ref: refs/heads/"+branch+"\n")
		waitView(t, store, auth, ch, ".git/HEAD", "ref: refs/heads/"+branch+"\n")
		eventuallyReported(t, store, auth)
		drain(ch)
		// The watch is on the folder that is there now.
		replaceAt(t, root, ".git/HEAD", "ref: refs/heads/"+branch+"-next\n")
		waitView(t, store, auth, ch, ".git/HEAD", "ref: refs/heads/"+branch+"-next\n")
		if err := os.RemoveAll(filepath.Join(root, ".git")); err != nil {
			t.Fatal(err)
		}
		waitView(t, store, auth, ch, ".git/HEAD", "")
		if _, err := store.Stat(kongproto.WSFSStatInput{WSFSAuth: auth, Path: ".git"}); !os.IsNotExist(err) {
			t.Fatalf("the repository is still there: %v", err)
		}
		for deadline := time.Now().Add(5 * time.Second); lease.watcher.git.complete(); {
			if time.Now().After(deadline) {
				t.Fatal("the view of a repository that is gone counts as watched")
			}
			time.Sleep(5 * time.Millisecond)
		}
		drain(ch)
	}
}

func eventuallyReported(t *testing.T, store *LeaseStore, auth kongproto.WSFSAuth) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !listed(t, store, auth, ".git").Reported; {
		if time.Now().After(deadline) {
			t.Fatal("nobody promises to report on the new repository")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestGitViewIsComparedWithTheDisk(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeAt(t, root, ".git/HEAD", "ref: refs/heads/main\n")
	writeAt(t, root, ".git/config", "[core]\n")
	store, lease, auth, ch := newWatchedLease(t, root)
	if !listed(t, store, auth, ".").Reported || !listed(t, store, auth, ".git").Reported {
		t.Fatal("the folder is not watched")
	}
	// The system stops reporting on the folder without a word.
	if err := lease.watcher.git.watcher.Remove(filepath.Join(lease.RootPath, ".git")); err != nil {
		t.Fatal(err)
	}
	replaceAt(t, root, ".git/HEAD", "ref: refs/heads/new\n")
	noReport(t, ch, "a change that nobody noticed")
	lease.watcher.checkTold()
	waitView(t, store, auth, ch, ".git/HEAD", "ref: refs/heads/new\n")
	// The watch works again as well.
	replaceAt(t, root, ".git/HEAD", "ref: refs/heads/newer\n")
	waitView(t, store, auth, ch, ".git/HEAD", "ref: refs/heads/newer\n")
}
