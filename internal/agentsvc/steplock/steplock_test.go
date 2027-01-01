//go:build !ios && !android

package steplock

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTheLockNamesRealFolders(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	work := filepath.Join(home, "work")
	for _, dir := range []string{"work", "go/pkg/mod", ".npm"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(work, link); err != nil {
		t.Skip(err)
	}
	l := New(home, link, work, "", "relative", filepath.Join(link, "later"))
	resolved, _ := filepath.EvalSymlinks(work)
	if want := []string{resolved, filepath.Join(resolved, "later")}; !slices.Equal(l.Folders, want) {
		t.Fatalf("folders %q, want %q", l.Folders, want)
	}
	// Only the caches that are there.
	if in := slices.DeleteFunc(slices.Clone(l.Caches), func(c string) bool { return !strings.HasPrefix(c, real(home)) }); len(in) != 2 {
		t.Fatalf("caches %q", l.Caches)
	}
}

func TestTheLockTellsKongsCommandLineOfNoKong(t *testing.T) {
	t.Parallel()
	env := New(t.TempDir(), t.TempDir()).Env()
	for _, name := range []string{"KONG_SERVER", "KONG_SERVER_SOCK", "KONG_STATE_DIR"} {
		if v, ok := env[name]; !ok || strings.Contains(v, "Application Support") {
			t.Errorf("%s = %q, %v", name, v, ok)
		}
	}
}
