//go:build darwin && !ios

package wsfs

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// openHandles counts the handles this process holds. The tests that use it do not
// run beside others.
func openHandles(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func manyFiles(t *testing.T, root string, folders, files int) {
	t.Helper()
	for d := range folders {
		for f := range files {
			writeAt(t, root, fmt.Sprintf("d%03d/f%03d", d, f), "x")
		}
	}
}

func budgetOf(folders, files int64) *watchBudget {
	b := &watchBudget{}
	b.folders.limit, b.files.limit = folders, files
	return b
}

// Every session that shares a folder watches it by itself, and each file takes a
// handle. Together they once took all that Kong may have, and it could not start
// a program or open a file any more.
func TestWatchingLeavesHandlesForEverythingElse(t *testing.T) {
	root := t.TempDir()
	manyFiles(t, root, 40, 50)
	budget := budgetOf(3000, 100)
	// Go opens a handle of its own the first time, and keeps it.
	first, err := newLeaseWatcher("att-first", t.TempDir(), nil, budget)
	if err != nil {
		t.Fatal(err)
	}
	first.close(false)
	time.Sleep(100 * time.Millisecond)
	before := openHandles(t)
	var all []*leaseWatcher
	for i := range 5 {
		lw, err := newLeaseWatcher(fmt.Sprintf("att-%d", i), root, nil, budget)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, lw)
	}
	held := openHandles(t) - before
	// Each watcher also has a few handles of its own, for its queues.
	if held > 3000+5*20 {
		t.Errorf("%d handles are held, more than the 3000 allowed", held)
	}
	if held < 2000 {
		t.Errorf("only %d handles are held, so the first session is not watched as a whole", held)
	}
	for _, lw := range all {
		lw.close(false)
	}
	if used := budget.folders.used.Load(); used != 0 {
		t.Errorf("%d handles are still counted after every watcher was closed", used)
	}
	// fsnotify closes its queue a moment after the watcher.
	deadline := time.Now().Add(5 * time.Second)
	for openHandles(t) > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if left := openHandles(t) - before; left > 0 {
		t.Errorf("%d handles are still open after every watcher was closed", left)
	}
}

func TestProcessWatchBudgetKeepsAQuarterFree(t *testing.T) {
	most := int64(openFileLimit())
	b := newProcessWatchBudget()
	if b.folders.limit <= 0 || b.files.limit <= 0 || b.folders.limit+b.files.limit > most*3/4 {
		t.Fatalf("folders may take %d and files %d of %d handles", b.folders.limit, b.files.limit, most)
	}
}

// A folder that grows past the budget is given up. The runner starts over, and a
// file it uses there is still followed.
func TestWSFSGivesUpAFolderThatGrowsTooLarge(t *testing.T) {
	root := t.TempDir()
	writeAt(t, root, "out/first", "x")
	writeAt(t, root, "src/a.go", "x")
	store, lease, auth, ch := newWatchedLeaseWithin(t, root, budgetOf(40, 10))
	if !listed(t, store, auth, "out").Reported {
		t.Fatal("the folder is not watched to begin with")
	}
	for i := range 60 {
		writeAt(t, root, fmt.Sprintf("out/f%02d", i), "x")
	}
	deadline := time.After(5 * time.Second)
	for reset := false; !reset; {
		select {
		case ev := <-ch:
			reset = ev.Reset
		case <-deadline:
			t.Fatal("the runner is not told to start over")
		}
	}
	if listed(t, store, auth, "out").Reported {
		t.Error("reports are promised for a folder that is not watched")
	}
	if used := lease.watcher.budget.folders.used.Load(); used > 40 {
		t.Errorf("%d handles are counted, more than the 40 allowed", used)
	}
	if _, err := store.Stat(kongproto.WSFSStatInput{WSFSAuth: auth, Path: "out/f59"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "out", "f59"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitReported(t, ch, "out/f59", "a file in use in a folder that was given up")
	writeAt(t, root, "src/a.go", "changed")
	waitReported(t, ch, "src/a.go", "a file in a folder that is still watched")
}

// Files that come and go must not use up the budget.
func TestWSFSCountsAFileThatWentAwayNoLonger(t *testing.T) {
	root := t.TempDir()
	writeAt(t, root, "a", "x")
	store, lease, auth, ch := newWatchedLeaseWithin(t, root, budgetOf(20, 10))
	for i := range 50 {
		name := fmt.Sprintf("tmp%02d", i)
		writeAt(t, root, name, "x")
		waitReported(t, ch, name, "created")
		if err := os.Remove(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
		waitReported(t, ch, name, "removed")
	}
	if !listed(t, store, auth, ".").Reported {
		t.Errorf("the folder is not watched any more, %d handles are counted", lease.watcher.budget.folders.used.Load())
	}
}
