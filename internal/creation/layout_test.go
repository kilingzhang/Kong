package creation

import (
	"kong/internal/workshopslot"
	"path/filepath"
	"testing"
)

func TestRootDirUsesCreation(t *testing.T) {
	stateDir := t.TempDir()
	want := filepath.Join(stateDir, "creation")
	if got := workshopslot.RootDir(stateDir); got != want {
		t.Fatalf("RootDir = %q, want %q", got, want)
	}
	if got := workshopslot.RepoDir(stateDir); got != filepath.Join(want, "repo") {
		t.Fatalf("RepoDir = %q, want %q", got, filepath.Join(want, "repo"))
	}
}
