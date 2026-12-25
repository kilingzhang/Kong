//go:build !ios && !android && !windows

package kongd

import (
	"path/filepath"
	"syscall"
	"testing"
)

// testPipe makes a file that waits for a writer when it is opened.
func testPipe(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
