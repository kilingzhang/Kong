//go:build !ios && !android

package kongd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func searchedNames(f *fileSearch) (map[string]bool, bool) {
	found, truncated := f.run(context.Background())
	rels := make(map[string]bool)
	for _, c := range found {
		rels[c.rel] = true
	}
	return rels, truncated
}

func writeSearched(t *testing.T, root string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A folder early in the alphabet that holds more than one search looks at used
// to hide everything after it.
func TestSearchLooksNearTheTopFirst(t *testing.T) {
	root := t.TempDir()
	for i := range 60 {
		writeSearched(t, root, fmt.Sprintf("aaa/deep/%02d/file.txt", i))
	}
	writeSearched(t, root, "pictures/wanted.png")
	rels, truncated := searchedNames(&fileSearch{root: root, query: "wanted", limit: 20})
	if !rels["pictures/wanted.png"] || !truncated {
		t.Fatalf("found %v, truncated %v", rels, truncated)
	}
}

func TestSearchFindsDeepProjectFilesPastTheLimit(t *testing.T) {
	root := t.TempDir()
	writeSearched(t, root, "a/b/c/d/e/wanted.go", "a/b/.secret/wanted.go", "node_modules/x/wanted.js", "Build/wanted.log", "gone/wanted.go", ".gitignore")
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("Build/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	rels, _ := searchedNames(&fileSearch{root: root, query: "wanted", limit: 1})
	if !rels["a/b/c/d/e/wanted.go"] {
		t.Fatalf("deep project file not found: %v", rels)
	}
	if rels["a/b/.secret/wanted.go"] || rels["node_modules/x/wanted.js"] {
		t.Fatalf("found what is left out: %v", rels)
	}
	// What the project ignores is found by reading the folders.
	if rels, truncated := searchedNames(&fileSearch{root: root, query: "wanted", limit: 1000}); !rels["Build/wanted.log"] || truncated {
		t.Fatalf("ignored file not found: %v, truncated %v", rels, truncated)
	}
	// Folders are results too.
	if rels, _ := searchedNames(&fileSearch{root: root, query: "gone", limit: 1}); !rels["gone"] {
		t.Fatalf("folder not found: %v", rels)
	}
	search := &fileSearch{root: root}
	if err := os.RemoveAll(filepath.Join(root, "gone")); err != nil {
		t.Fatal(err)
	}
	if _, ok := search.entry(fsSearchCandidate{name: "wanted.go", rel: "gone/wanted.go"}); ok {
		t.Fatal("a deleted file is a result")
	}
}
