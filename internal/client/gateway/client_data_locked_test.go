package gateway

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClientFilesLocked(t *testing.T) {
	dir := t.TempDir()
	if clientFilesLocked(dir) {
		t.Fatal("a new installation has no files, so none is locked")
	}
	path := filepath.Join(dir, BootstrapGatewaysFileName)
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if clientFilesLocked(dir) {
		t.Fatal("a readable file is not locked")
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("this user reads files without permission")
	}
	if !clientFilesLocked(dir) {
		t.Fatal("a file that is there and cannot be read is locked")
	}
}
