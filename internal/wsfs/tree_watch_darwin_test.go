//go:build darwin && !ios

package wsfs

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// silence keeps the reports of the system from a lease until resume.
func silence(t *testing.T, lw *leaseWatcher, _ string) (resume func()) {
	t.Helper()
	tree := lw.member.tree
	tree.mu.Lock()
	delete(tree.members, lw)
	tree.mu.Unlock()
	return func() {
		tree.mu.Lock()
		tree.members[lw] = lw.member
		tree.mu.Unlock()
	}
}

// openHandles counts the handles this process holds. The tests that use it do
// not run beside others.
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

func watchersOf(t *testing.T, root string, n int) []*leaseWatcher {
	t.Helper()
	var all []*leaseWatcher
	shared := newSharedWatches()
	for i := range n {
		lw, err := newLeaseWatcher(fmt.Sprintf("att-%d", i), root, shared)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, lw)
	}
	return all
}

// A handle for every file of a project, once for each session, used to take all
// that Kong may have. It could not start a program or open a file any more.
func TestWatchingLeavesHandlesForEverythingElse(t *testing.T) {
	root := t.TempDir()
	manyFiles(t, root, 40, 50)
	// The system's library and Go keep a few handles from the first time on.
	for _, lw := range watchersOf(t, root, 1) {
		lw.close(false)
	}
	time.Sleep(100 * time.Millisecond)
	before := openHandles(t)
	all := watchersOf(t, root, 5)
	if held := openHandles(t) - before; held > 5*20 {
		t.Errorf("five sessions hold %d handles for 2000 files", held)
	}
	for _, lw := range all {
		if !lw.watches("d039") {
			t.Error("a session does not know a folder of the project")
		}
		lw.close(false)
	}
	deadline := time.Now().Add(5 * time.Second)
	for openHandles(t) > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if left := openHandles(t) - before; left > 0 {
		t.Errorf("%d handles are still open after every watcher was closed", left)
	}
}

func TestSessionsShareOneWatchOfAProject(t *testing.T) {
	root := t.TempDir()
	manyFiles(t, root, 3, 2)
	all := watchersOf(t, root, 2)
	tree := all[0].member.tree
	if all[1].member.tree != tree {
		t.Error("two sessions in one folder have a watch each")
	}
	ch, unsub := all[1].subscribe()
	defer unsub()
	all[0].close(false)
	writeAt(t, root, "d001/new", "x")
	waitReported(t, ch, "d001/new", "after the other session left")
	all[1].close(false)
	if all[0].shared.trees.byRoot[tree.root] != nil {
		t.Error("the watch stays after the last session left")
	}
}

// Files in use may take a part of the handles, over all sessions together. The
// one used longest ago makes room.
func TestFilesInUseShareABoundedNumberOfHandles(t *testing.T) {
	root := t.TempDir()
	manyFiles(t, root, 1, 40)
	shared := newSharedWatches()
	shared.files.limit = 10
	store, _, auth, ch := newWatchedLeaseWithin(t, root, shared)
	for f := range 40 {
		if _, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: auth, Path: fmt.Sprintf("d000/f%03d", f)}, false); err != nil {
			t.Fatal(err)
		}
	}
	if used := shared.files.used.Load(); used != 10 {
		t.Errorf("%d handles are in use, want the 10 allowed", used)
	}
	writeAt(t, root, "d000/f000", "changed")
	waitReported(t, ch, "d000/f000", "a file that made room")
	store.CloseAll()
	if used := shared.files.used.Load(); used != 0 {
		t.Errorf("%d handles are counted after the lease ended", used)
	}
	if most := int64(openFileLimit()); newSharedWatches().files.limit <= 0 || newSharedWatches().files.limit > most/4 {
		t.Errorf("single files may take %d of %d handles", newSharedWatches().files.limit, most)
	}
}

// The system reports a file once it is closed. A log that a program keeps open
// has to reach a runner that reads it all the same.
func TestALogThatStaysOpenIsReported(t *testing.T) {
	for _, folder := range []string{"logs", "target"} {
		t.Run(folder, func(t *testing.T) {
			root := t.TempDir()
			rel := folder + "/server.log"
			writeAt(t, root, rel, "started\n")
			store, _, auth, ch := newWatchedLease(t, root)
			log, err := os.OpenFile(filepath.Join(root, rel), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			if _, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: auth, Path: rel}, false); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				drain(ch)
				if _, err := log.WriteString("a request\n"); err != nil {
					t.Fatal(err)
				}
				waitReported(t, ch, rel, "a line in an open log")
			}
		})
	}
}

// What a command changed last has to be in the answer that says it is done. The
// next thing the agent does may be to read it.
func TestACommandNamesWhatItChangedLast(t *testing.T) {
	root := t.TempDir()
	manyFiles(t, root, 4, 10)
	_, lease, _, _ := newWatchedLease(t, root)
	for round := range 40 {
		var want []string
		changed, _, err := lease.CaptureChangesDuring(func() error {
			for i := range 1 + round*5 {
				rel := fmt.Sprintf("d%03d/r%d-%d", i%4, round, i)
				want = append(want, rel)
				writeAt(t, root, rel, "x")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, rel := range want {
			if !slices.Contains(changed, rel) {
				t.Fatalf("round %d: %s is missing among %d changed paths", round, rel, len(changed))
			}
		}
	}
}

// When the system lost count, the runner starts over. Below a folder that is not
// watched that is no news.
func TestReportsTheSystemDroppedResetTheRunner(t *testing.T) {
	root := t.TempDir()
	writeAt(t, root, "src/a", "x")
	writeAt(t, root, "node_modules/a", "x")
	_, lease, _, ch := newWatchedLease(t, root)
	tree := lease.watcher.member.tree
	resets := func() (n int) {
		for wait := time.After(300 * time.Millisecond); ; {
			select {
			case ev := <-ch:
				if ev.Reset {
					n++
				}
			case <-wait:
				return n
			}
		}
	}
	tree.reported(tree.root+"/node_modules/a", fseMustScanSubDirs)
	tree.reported(tree.root+"/node_modules", fseMustScanSubDirs)
	if n := resets(); n != 0 {
		t.Errorf("%d resets for a folder that is not watched", n)
	}
	for _, flags := range []uint32{fseMustScanSubDirs, fseMustScanSubDirs | fseKernelDropped} {
		tree.reported(tree.root+"/src", flags)
		if n := resets(); n != 1 {
			t.Errorf("%d resets for flags %#x, want one", n, flags)
		}
	}
}

// A project that cannot be watched as a whole still works, file by file.
func TestAProjectWithoutAWatchFollowsTheFilesInUse(t *testing.T) {
	root := t.TempDir()
	writeAt(t, root, "src/a", "x")
	lw := &leaseWatcher{rootPath: root}
	if err := lw.watchFolder(root); err == nil {
		t.Error("a folder counts as watched without a watch of the project")
	}
	lw.leaveTree()
	lw.catchUp()
}

// The name a project was opened by need not be how the system writes it.
func TestReportsComeUnderTheNameOfTheProject(t *testing.T) {
	root := t.TempDir()
	writeAt(t, root, "Project/src/a", "x")
	other := filepath.Join(root, "pROJECT")
	if _, err := os.Stat(other); err != nil {
		t.Skip("this disk tells upper and lower case apart")
	}
	_, _, _, ch := newWatchedLease(t, other)
	writeAt(t, root, "Project/src/b", "x")
	waitReported(t, ch, "src/b", "a project opened in another case")
}
