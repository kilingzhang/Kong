//go:build !ios && !android

package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"

	"pgregory.net/rapid"
)

type fakeRemoveCall struct {
	path  string
	force bool
}

// fakeGitRunner stands in for git. It answers the status probe from a table, and performs
// "worktree remove" the way git would: refusing locked or dirty trees, deleting otherwise.
type fakeGitRunner struct {
	mu         sync.Mutex
	dirty      map[string]bool
	statusErr  map[string]bool
	locked     map[string]bool
	removeErr  map[string]bool
	removes    []fakeRemoveCall
	prunes     []string
	unexpected []string
}

func newFakeGitRunner() *fakeGitRunner {
	return &fakeGitRunner{
		dirty:     make(map[string]bool),
		statusErr: make(map[string]bool),
		locked:    make(map[string]bool),
		removeErr: make(map[string]bool),
	}
}

func (f *fakeGitRunner) run(_ context.Context, dir, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	joined := strings.Join(args, " ")
	switch {
	case name == "git" && slices.Contains(args, "status"):
		if f.statusErr[dir] {
			return nil, errors.New("fatal: not a git repository")
		}
		if f.dirty[dir] {
			return []byte("?? scratch.txt\x00"), nil
		}
		return nil, nil
	case name == "git" && strings.Contains(joined, "worktree unlock"):
		delete(f.locked, args[len(args)-1])
		return nil, nil
	case name == "git" && strings.Contains(joined, "worktree remove"):
		target := args[len(args)-1]
		force := slices.Contains(args, "--force")
		f.removes = append(f.removes, fakeRemoveCall{path: target, force: force})
		switch {
		case f.locked[target]:
			return nil, errors.New("fatal: cannot remove a locked working tree")
		case f.dirty[target] && !force:
			return nil, errors.New("fatal: contains modified or untracked files, use --force to delete it")
		case f.removeErr[target]:
			return nil, errors.New("fatal: failed to delete")
		}
		return nil, os.RemoveAll(target)
	case name == "git" && strings.Contains(joined, "worktree prune"):
		f.prunes = append(f.prunes, dir)
		return nil, nil
	}
	f.unexpected = append(f.unexpected, name+" "+joined)
	return nil, errors.New("unexpected command")
}

// makeFakeLinkedWorktree lays out the on-disk shape of a linked worktree without running git:
// <wt>/.git is a gitfile pointing at <main>/.git/worktrees/<name>, which carries commondir and
// the back pointer. lockReason, when set, is written to the admin "locked" file.
func makeFakeLinkedWorktree(t propFataler, mainRepo, wtPath, lockReason string) {
	admin := filepath.Join(mainRepo, ".git", "worktrees", filepath.Base(wtPath))
	for _, dir := range []string{admin, wtPath} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	files := map[string]string{
		filepath.Join(admin, "commondir"): "../..\n",
		filepath.Join(admin, "gitdir"):    filepath.Join(wtPath, ".git") + "\n",
		filepath.Join(admin, "HEAD"):      "ref: refs/heads/topic\n",
		filepath.Join(wtPath, ".git"):     "gitdir: " + admin + "\n",
		filepath.Join(wtPath, "keep.txt"): "user work in " + filepath.Base(wtPath) + "\n",
	}
	if lockReason != "" {
		files[filepath.Join(admin, "locked")] = lockReason + "\n"
	}
	for name, body := range files {
		if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
}

// propSnapshotTree records every path below root with its type and content.
func propSnapshotTree(t propFataler, root string) map[string]string {
	out := make(map[string]string)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, _ := os.Readlink(p)
			out[p] = "symlink:" + target
		case d.IsDir():
			out[p] = "dir"
		default:
			raw, _ := os.ReadFile(p)
			out[p] = "file:" + string(raw)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return out
}

func pathWithin(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))
}

const (
	reclaimKindLinked    = "linked"
	reclaimKindContainer = "container"
	reclaimKindMainRepo  = "mainrepo"
	reclaimKindSymlink   = "symlink"
	reclaimKindFile      = "file"
)

type reclaimEntry struct {
	path       string
	kind       string
	dirty      bool
	statusErr  bool
	createLock bool
	userLock   bool
	removeErr  bool
	leaseIDs   []string
	rooted     bool // at least one lease records the main repository
}

type reclaimWorld struct {
	iter    string
	root    string
	git     *fakeGitRunner
	manager *Manager
	entries []*reclaimEntry
	ghosts  []string
	active  map[string]bool
	live    map[string]bool // leases a session, a user-owned origin or the caller still holds
}

func (w *reclaimWorld) protected(e *reclaimEntry) bool {
	for _, id := range e.leaseIDs {
		if w.live[id] {
			return true
		}
	}
	return len(e.leaseIDs) == 0 && w.active[filepath.Base(e.path)]
}

// mayRemove is the model: only a linked worktree that no live owner references may go, and only
// when it is provably clean or is the leftover of a crashed creation.
func (w *reclaimWorld) mayRemove(e *reclaimEntry) bool {
	if e.kind != reclaimKindLinked || w.protected(e) {
		return false
	}
	return e.createLock || (!e.dirty && !e.statusErr)
}

func (w *reclaimWorld) addLease(rt *rapid.T, e *reclaimEntry, id, mainRepo string) {
	origin := rapid.SampledFrom([]string{
		"", agentproto.WorktreeOriginSwarm, agentproto.WorktreeOriginScheduled,
		agentproto.WorktreeOriginSession, agentproto.WorktreeOriginCreation,
	}).Draw(rt, "origin-"+id)
	projectRoot := mainRepo
	if rapid.IntRange(0, 5).Draw(rt, "rootless-"+id) == 0 {
		projectRoot = ""
	}
	w.manager.leases[id] = agentsvc.WorktreeLease{
		ID: id, ProjectID: "p0", ProjectRoot: projectRoot, Origin: origin, Path: e.path, Branch: "kong/wt/" + id,
	}
	e.leaseIDs = append(e.leaseIDs, id)
	e.rooted = e.rooted || projectRoot != ""
	if rapid.IntRange(0, 2).Draw(rt, "active-"+id) == 0 {
		w.active[id] = true
	}
	if w.active[id] || origin == agentproto.WorktreeOriginSession || origin == agentproto.WorktreeOriginCreation {
		w.live[id] = true
	}
}

func (w *reclaimWorld) addEntry(rt *rapid.T, dir string, n int) {
	name := fmt.Sprintf("wt-%d", n)
	e := &reclaimEntry{path: filepath.Join(dir, name)}
	e.kind = rapid.SampledFrom([]string{
		reclaimKindLinked, reclaimKindLinked, reclaimKindLinked,
		reclaimKindContainer, reclaimKindMainRepo, reclaimKindSymlink, reclaimKindFile,
	}).Draw(rt, "kind-"+name)
	mainRepo := filepath.Join(w.iter, "main", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		rt.Fatalf("mkdir: %v", err)
	}
	switch e.kind {
	case reclaimKindLinked:
		lock := rapid.SampledFrom([]string{"", "", "", "kong-create-0badc0de", "held by the user"}).Draw(rt, "lock-"+name)
		e.createLock = strings.HasPrefix(lock, "kong-create-")
		e.userLock = lock != "" && !e.createLock
		e.dirty = rapid.Bool().Draw(rt, "dirty-"+name)
		e.statusErr = rapid.IntRange(0, 4).Draw(rt, "statusErr-"+name) == 0
		e.removeErr = rapid.IntRange(0, 5).Draw(rt, "removeErr-"+name) == 0
		makeFakeLinkedWorktree(rt, mainRepo, e.path, lock)
		w.git.dirty[e.path] = e.dirty
		w.git.statusErr[e.path] = e.statusErr
		w.git.removeErr[e.path] = e.removeErr
		w.git.locked[e.path] = lock != ""
	case reclaimKindContainer:
		// A multi-repository task folder: a plain directory holding user files and a nested worktree.
		makeFakeLinkedWorktree(rt, mainRepo, filepath.Join(e.path, "nested"), "")
		_ = os.WriteFile(filepath.Join(e.path, "keep.txt"), []byte("container\n"), 0o644)
	case reclaimKindMainRepo:
		_ = os.MkdirAll(filepath.Join(e.path, ".git"), 0o755)
		_ = os.WriteFile(filepath.Join(e.path, "keep.txt"), []byte("main checkout\n"), 0o644)
	case reclaimKindSymlink:
		target := filepath.Join(w.iter, "ext", name)
		_ = os.MkdirAll(target, 0o755)
		_ = os.WriteFile(filepath.Join(target, "keep.txt"), []byte("sibling module\n"), 0o644)
		if err := os.Symlink(target, e.path); err != nil {
			rt.Fatalf("symlink: %v", err)
		}
	case reclaimKindFile:
		_ = os.WriteFile(e.path, []byte("stray file\n"), 0o644)
	}
	w.entries = append(w.entries, e)

	tracked := rapid.IntRange(0, 2).Draw(rt, "tracked-"+name) > 0
	if e.kind == reclaimKindSymlink || e.kind == reclaimKindFile {
		tracked = false
	}
	if tracked {
		w.addLease(rt, e, name, mainRepo)
		if rapid.IntRange(0, 3).Draw(rt, "alias-"+name) == 0 {
			w.addLease(rt, e, "alias-"+name, mainRepo)
		}
	} else if rapid.IntRange(0, 3).Draw(rt, "activeName-"+name) == 0 {
		w.active[name] = true
	}
}

func buildReclaimWorld(rt *rapid.T, iter string) *reclaimWorld {
	w := &reclaimWorld{
		iter:   iter,
		root:   filepath.Join(iter, "state", "worktrees"),
		git:    newFakeGitRunner(),
		active: make(map[string]bool),
		live:   make(map[string]bool),
	}
	w.manager = &Manager{
		stateDir: filepath.Join(iter, "state"),
		rootDir:  w.root,
		runCmd:   w.git.run,
		nowFn:    func() time.Time { return time.Unix(1_700_000_000, 0) },
		leases:   make(map[string]agentsvc.WorktreeLease),
		cache:    make(map[string]cachedSample),
		inflight: make(map[string]*inflightSample),
	}
	if err := os.MkdirAll(w.root, 0o755); err != nil {
		rt.Fatalf("mkdir: %v", err)
	}
	n := 0
	for p := 0; p < rapid.IntRange(1, 2).Draw(rt, "projects"); p++ {
		projDir := filepath.Join(w.root, fmt.Sprintf("p%d", p))
		for i := 0; i < rapid.IntRange(0, 4).Draw(rt, "entries"); i++ {
			w.addEntry(rt, projDir, n)
			n++
		}
	}
	// Leased worktrees in a custom directory outside the manager root.
	for i := 0; i < rapid.IntRange(0, 2).Draw(rt, "custom"); i++ {
		w.addEntry(rt, filepath.Join(iter, "custom", "repo"), n)
		last := w.entries[len(w.entries)-1]
		if len(last.leaseIDs) == 0 && last.kind != reclaimKindSymlink && last.kind != reclaimKindFile {
			delete(w.active, filepath.Base(last.path))
			w.addLease(rt, last, filepath.Base(last.path), filepath.Join(iter, "main", filepath.Base(last.path)))
		}
		n++
	}
	// Leases whose worktree directory no longer exists.
	for i := 0; i < rapid.IntRange(0, 2).Draw(rt, "ghosts"); i++ {
		ghost := &reclaimEntry{path: filepath.Join(w.root, "p0", fmt.Sprintf("ghost-%d", i)), kind: "missing"}
		w.addLease(rt, ghost, fmt.Sprintf("ghost-%d", i), filepath.Join(iter, "main", "ghost"))
		w.ghosts = append(w.ghosts, fmt.Sprintf("ghost-%d", i))
	}
	return w
}

func (w *reclaimWorld) checkRun(rt *rapid.T, before map[string]string, reclaimed []string) {
	if len(w.git.unexpected) > 0 {
		rt.Fatalf("unexpected commands: %v", w.git.unexpected)
	}
	byPath := make(map[string]*reclaimEntry)
	var removable []string
	for _, e := range w.entries {
		byPath[e.path] = e
		if w.mayRemove(e) {
			removable = append(removable, e.path)
		}
	}
	for _, call := range w.git.removes {
		e := byPath[call.path]
		if e == nil || !w.mayRemove(e) {
			rt.Fatalf("removal requested for protected or unknown path %q (entry=%+v)", call.path, e)
		}
		if call.force && !e.createLock {
			rt.Fatalf("forced removal of %q, which is not a crashed creation", call.path)
		}
	}
	after := propSnapshotTree(rt, w.iter)
	for p, was := range before {
		if slices.ContainsFunc(removable, func(dir string) bool { return pathWithin(p, dir) }) {
			continue
		}
		if now, ok := after[p]; !ok || now != was {
			rt.Fatalf("path %q changed from %q to %q (present=%v)", p, was, now, ok)
		}
	}
	for _, id := range reclaimed {
		if w.live[id] || w.active[id] {
			rt.Fatalf("live lease %q was reclaimed", id)
		}
	}
	for id := range w.live {
		if _, ok := w.manager.leases[id]; !ok {
			rt.Fatalf("live lease %q was dropped", id)
		}
	}
}

func assertSameTree(rt *rapid.T, before, after map[string]string, what string) {
	if len(before) != len(after) {
		rt.Fatalf("%s changed the tree: %d paths, then %d", what, len(before), len(after))
	}
	for p, was := range before {
		if after[p] != was {
			rt.Fatalf("%s changed %q", what, p)
		}
	}
}

// TestProp_ReclaimOrphansNeverRemovesLiveWorktree drives ReclaimOrphans over generated layouts of
// worktrees, task-folder containers, main checkouts, sibling-module symlinks and stray files with
// arbitrary lease tables, and checks it against a small model: nothing a live session, a
// user-owned origin or an unsaved edit depends on is ever requested for removal or changed on
// disk, removable orphans do get removed, and a second sweep changes nothing.
func TestProp_ReclaimOrphansNeverRemovesLiveWorktree(t *testing.T) {
	base := propRealTempDir(t)
	rapid.Check(t, func(rt *rapid.T) {
		iter := propIterDir(rt, base)
		defer os.RemoveAll(iter)
		w := buildReclaimWorld(rt, iter)

		before := propSnapshotTree(rt, iter)
		reclaimed, err := w.manager.ReclaimOrphans(context.Background(), w.active)
		if err != nil {
			rt.Fatalf("ReclaimOrphans: %v", err)
		}
		w.checkRun(rt, before, reclaimed)

		// Progress: an orphan that git agrees to delete is gone after one sweep, and a stale
		// lease whose directory vanished is forgotten.
		for _, e := range w.entries {
			if !w.mayRemove(e) || e.userLock || e.removeErr {
				continue
			}
			untracked := len(e.leaseIDs) == 0 && pathWithin(e.path, w.root)
			if _, statErr := os.Lstat(e.path); (untracked || e.rooted) && statErr == nil {
				rt.Fatalf("removable orphan %q survived the sweep", e.path)
			}
		}
		for _, id := range w.ghosts {
			if _, tracked := w.manager.leases[id]; tracked != w.live[id] {
				rt.Fatalf("lease %q for a vanished directory: tracked=%v live=%v", id, tracked, w.live[id])
			}
		}

		// Idempotence: sweeping again leaves the disk untouched. The only thing a second sweep may
		// still forget is a duplicate stale lease whose directory the first sweep already removed.
		afterFirst := propSnapshotTree(rt, iter)
		stalePaths := make(map[string]string)
		for id, lease := range w.manager.leases {
			stalePaths[id] = lease.Path
		}
		w.git.removes = nil
		again, err := w.manager.ReclaimOrphans(context.Background(), w.active)
		if err != nil {
			rt.Fatalf("second ReclaimOrphans: %v", err)
		}
		for _, id := range again {
			if _, present := afterFirst[stalePaths[id]]; present || stalePaths[id] == "" {
				rt.Fatalf("second sweep reclaimed %q although %q was still on disk", id, stalePaths[id])
			}
		}
		w.checkRun(rt, afterFirst, again)
		assertSameTree(rt, afterFirst, propSnapshotTree(rt, iter), "second sweep")
	})
}

// TestReclaimOrphansKeepsWorktreeSharedWithLiveLease is the shrunk regression for a counterexample
// found by the property above: a stale lease pointing at the same directory as a live lease used
// to get that directory removed.
func TestReclaimOrphansKeepsWorktreeSharedWithLiveLease(t *testing.T) {
	iter := propRealTempDir(t)
	git := newFakeGitRunner()
	wt := filepath.Join(iter, "custom", "repo", "topic-0123456789abcdef")
	mainRepo := filepath.Join(iter, "main")
	makeFakeLinkedWorktree(t, mainRepo, wt, "")
	m := &Manager{
		rootDir: filepath.Join(iter, "state", "worktrees"),
		runCmd:  git.run,
		nowFn:   time.Now,
		leases: map[string]agentsvc.WorktreeLease{
			"wt-live":  {ID: "wt-live", ProjectID: "p0", ProjectRoot: mainRepo, Path: wt, Origin: agentproto.WorktreeOriginSwarm},
			"wt-stale": {ID: "wt-stale", ProjectID: "p0", ProjectRoot: mainRepo, Path: wt, Origin: agentproto.WorktreeOriginSwarm},
		},
		cache:    make(map[string]cachedSample),
		inflight: make(map[string]*inflightSample),
	}
	if _, err := m.ReclaimOrphans(context.Background(), map[string]bool{"wt-live": true}); err != nil {
		t.Fatal(err)
	}
	if len(git.removes) != 0 {
		t.Fatalf("removal requested for a worktree a live lease still uses: %+v", git.removes)
	}
	if _, err := os.Stat(filepath.Join(wt, "keep.txt")); err != nil {
		t.Fatalf("live worktree content is gone: %v", err)
	}
	if _, ok := m.leases["wt-live"]; !ok {
		t.Fatal("live lease was dropped")
	}
}

// TestProp_ReleaseIsAtomicOnFailure: whenever Release reports an error the lease is still tracked
// and the worktree directory is byte-for-byte untouched; only a successful release forgets the
// lease. Dirty or unreadable worktrees are never handed to git without force.
func TestProp_ReleaseIsAtomicOnFailure(t *testing.T) {
	base := propRealTempDir(t)
	rapid.Check(t, func(rt *rapid.T) {
		iter := propIterDir(rt, base)
		defer os.RemoveAll(iter)
		git := newFakeGitRunner()
		wt := filepath.Join(iter, "state", "worktrees", "p0", "wt-a")
		mainRepo := filepath.Join(iter, "main")
		exists := rapid.IntRange(0, 4).Draw(rt, "exists") > 0
		dirty := rapid.Bool().Draw(rt, "dirty")
		statusErr := rapid.IntRange(0, 3).Draw(rt, "statusErr") == 0
		removeErr := rapid.IntRange(0, 2).Draw(rt, "removeErr") == 0
		locked := rapid.IntRange(0, 3).Draw(rt, "locked") == 0
		force := rapid.Bool().Draw(rt, "force")
		if exists {
			makeFakeLinkedWorktree(rt, mainRepo, wt, "")
		}
		git.dirty[wt], git.statusErr[wt], git.removeErr[wt], git.locked[wt] = dirty, statusErr, removeErr, locked
		m := &Manager{
			rootDir: filepath.Join(iter, "state", "worktrees"),
			runCmd:  git.run,
			nowFn:   time.Now,
			leases: map[string]agentsvc.WorktreeLease{
				"wt-a": {ID: "wt-a", ProjectID: "p0", ProjectRoot: mainRepo, Path: wt},
			},
			cache:    make(map[string]cachedSample),
			inflight: make(map[string]*inflightSample),
		}
		before := propSnapshotTree(rt, iter)

		if err := m.Release(context.Background(), "wt-missing", force); !errors.Is(err, ErrLeaseNotFound) {
			rt.Fatalf("unknown lease: %v", err)
		}
		err := m.Release(context.Background(), " wt-a ", force)
		_, tracked := m.leases["wt-a"]
		after := propSnapshotTree(rt, iter)

		wantErr := exists && ((!force && (statusErr || dirty)) || locked || removeErr)
		if (err != nil) != wantErr {
			rt.Fatalf("Release err=%v, model expects failure=%v", err, wantErr)
		}
		if len(git.unexpected) > 0 {
			rt.Fatalf("unexpected commands: %v", git.unexpected)
		}
		if err != nil {
			if !tracked {
				rt.Fatalf("failed release dropped the lease: %v", err)
			}
			if len(after) != len(before) {
				rt.Fatalf("failed release changed the tree (%d -> %d paths): %v", len(before), len(after), err)
			}
			for p, was := range before {
				if after[p] != was {
					rt.Fatalf("failed release changed %q: %v", p, err)
				}
			}
			if !force && (statusErr || dirty) && len(git.removes) != 0 {
				rt.Fatalf("dirty or unreadable worktree was handed to git: %+v", git.removes)
			}
			if !force && dirty && !statusErr && !errors.Is(err, ErrWorktreeDirty) {
				rt.Fatalf("dirty worktree reported %v, want ErrWorktreeDirty", err)
			}
			return
		}
		if tracked {
			rt.Fatal("successful release kept the lease")
		}
		if _, statErr := os.Lstat(wt); !os.IsNotExist(statErr) {
			rt.Fatalf("successful release left %q behind", wt)
		}
		for _, call := range git.removes {
			if call.path != wt || call.force != force {
				rt.Fatalf("unexpected removal request %+v (force=%v)", call, force)
			}
		}
	})
}

// TestTaskFolderEmptyRootNeverTouchesWorkingDirectory is the regression for a counterexample found
// while checking task-folder path safety: a blank task folder root used to be cleaned to "." and
// so resolved to the process working directory.
func TestTaskFolderEmptyRootNeverTouchesWorkingDirectory(t *testing.T) {
	base := propRealTempDir(t)
	cwd := filepath.Join(base, "cwd")
	makeFakeLinkedWorktree(t, filepath.Join(base, "main"), filepath.Join(cwd, "checkout"), "")
	t.Chdir(cwd)
	before := propSnapshotTree(t, base)
	mgr := NewTaskFolderManager()
	for _, root := range []string{"", " ", "\t\n"} {
		found, err := mgr.Find(root)
		if err != nil || len(found) != 0 {
			t.Fatalf("Find(%q) = %+v, %v; a blank root must match nothing", root, found, err)
		}
		if err := mgr.Remove(context.Background(), root, true); err != nil {
			t.Fatalf("Remove(%q) = %v", root, err)
		}
		if err := mgr.RenameBranch(context.Background(), root, "topic", "renamed"); err != nil {
			t.Fatalf("RenameBranch(%q) = %v", root, err)
		}
	}
	after := propSnapshotTree(t, base)
	if len(after) != len(before) {
		t.Fatalf("blank root changed the working directory: %d paths, then %d", len(before), len(after))
	}
	for p, was := range before {
		if after[p] != was {
			t.Fatalf("blank root changed %q", p)
		}
	}
}

// ancestorsAreDirs reports whether every existing ancestor of p below root is a directory.
func ancestorsAreDirs(root, p string) bool {
	for cur := filepath.Dir(p); pathWithin(cur, root) && cur != root; cur = filepath.Dir(cur) {
		if fi, err := os.Lstat(cur); err == nil && !fi.IsDir() {
			return false
		}
	}
	return true
}

// TestProp_TaskFolderFindOnlyReportsWorktreesInsideRoot: for any nesting of plain directories,
// worktrees, node_modules and .git directories, Find returns exactly the outermost linked
// worktrees below the root, each inside the root, sorted and without duplicates.
func TestProp_TaskFolderFindOnlyReportsWorktreesInsideRoot(t *testing.T) {
	base := propRealTempDir(t)
	seg := rapid.SampledFrom([]string{"a", "b", "node_modules", ".git", "pkg"})
	rapid.Check(t, func(rt *rapid.T) {
		iter := propIterDir(rt, base)
		defer os.RemoveAll(iter)
		root := filepath.Join(iter, "task")
		if err := os.MkdirAll(root, 0o755); err != nil {
			rt.Fatalf("mkdir: %v", err)
		}
		// A decoy worktree next to the root must never be reported.
		makeFakeLinkedWorktree(rt, filepath.Join(iter, "main", "decoy"), filepath.Join(iter, "task-decoy"), "")
		var linked []string
		for i, rel := range rapid.SliceOfN(rapid.SliceOfN(seg, 1, 3), 0, 5).Draw(rt, "dirs") {
			p := filepath.Join(append([]string{root}, rel...)...)
			if _, err := os.Lstat(p); err == nil || !ancestorsAreDirs(root, p) {
				continue
			}
			if rapid.Bool().Draw(rt, fmt.Sprintf("linked-%d", i)) {
				makeFakeLinkedWorktree(rt, filepath.Join(iter, "main", fmt.Sprintf("m%d", i)), p, "")
				linked = append(linked, p)
			} else if err := os.MkdirAll(p, 0o755); err != nil {
				continue
			}
		}
		// Model: a worktree is reported unless one of its ancestors below root is skipped
		// (.git, node_modules) or is itself a reported worktree.
		var want []string
		for _, p := range linked {
			hidden := false
			for cur := filepath.Dir(p); pathWithin(cur, root) && cur != root; cur = filepath.Dir(cur) {
				name := filepath.Base(cur)
				if name == ".git" || name == "node_modules" || slices.Contains(linked, cur) {
					hidden = true
				}
			}
			if name := filepath.Base(p); name == ".git" || name == "node_modules" {
				hidden = true
			}
			if !hidden {
				want = append(want, p)
			}
		}
		slices.Sort(want)
		found, err := NewTaskFolderManager().Find(root)
		if err != nil {
			rt.Fatalf("Find: %v", err)
		}
		got := make([]string, 0, len(found))
		for _, st := range found {
			if !pathWithin(st.Path, root) {
				rt.Fatalf("Find reported %q outside root %q", st.Path, root)
			}
			got = append(got, st.Path)
		}
		if !slices.Equal(got, want) {
			rt.Fatalf("Find = %v, model = %v", got, want)
		}
	})
}

// TestProp_TaskFolderBlankRootTouchesNothing: a blank task folder root names no folder.
// filepath.Clean("") is ".", so treating it as a path would walk, and Remove would delete,
// worktrees under the daemon's working directory.
func TestProp_TaskFolderBlankRootTouchesNothing(t *testing.T) {
	cwd := propRealTempDir(t)
	decoy := filepath.Join(cwd, "decoy")
	makeFakeLinkedWorktree(t, filepath.Join(cwd, "main"), decoy, "")
	t.Chdir(cwd)
	m := NewTaskFolderManager()
	rapid.Check(t, func(rt *rapid.T) {
		root := rapid.StringOf(rapid.SampledFrom([]rune{' ', '\t', '\n', '\r'})).Draw(rt, "root")
		repos, err := m.Find(root)
		if err != nil || len(repos) != 0 {
			rt.Fatalf("Find(%q) = %v, %v; want nothing", root, repos, err)
		}
		if err := m.Remove(context.Background(), root, true); err != nil {
			rt.Fatalf("Remove(%q) = %v; want nil", root, err)
		}
		if _, err := os.Stat(decoy); err != nil {
			rt.Fatalf("Remove(%q) touched the working directory: %v", root, err)
		}
	})
}
