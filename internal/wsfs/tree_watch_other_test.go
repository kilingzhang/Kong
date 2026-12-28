//go:build !darwin && !ios && !android

package wsfs

import "testing"

// silence ends the reports on a folder without a word. The comparison that finds
// it out begins them again by itself.
func silence(t *testing.T, lw *leaseWatcher, folder string) (resume func()) {
	t.Helper()
	if err := lw.watcher.Remove(lw.folderOnDisk(folder)); err != nil {
		t.Fatal(err)
	}
	return func() {}
}
