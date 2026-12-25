//go:build darwin && !ios

package wsfs

import (
	"os"
	"path/filepath"
	"testing"
)

// fsnotify can lose the watch of a folder that appears while something else
// happens beside it, and says nothing. What came into the folder is found all the
// same, and what comes later is reported.
func TestWSFSWatchesANewFolderASecondTime(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeAt(t, root, "a.go", "a")
	store, lease, auth, ch := newWatchedLease(t, root)
	if !listed(t, store, auth, ".").Reported {
		t.Fatal("the folder is not watched")
	}
	if err := os.Mkdir(filepath.Join(root, "new"), 0o755); err != nil {
		t.Fatal(err)
	}
	nextWith(t, ch, "new")
	if !listed(t, store, auth, "new").Reported {
		t.Fatal("the new folder is not watched")
	}
	if err := lease.watcher.watcher.Remove(lease.watcher.folderOnDisk("new")); err != nil {
		t.Fatal(err)
	}
	writeAt(t, root, "new/unnoticed.go", "b")
	nextWith(t, ch, "new/unnoticed.go")
	writeAt(t, root, "new/later.go", "c")
	nextWith(t, ch, "new/later.go")
}
