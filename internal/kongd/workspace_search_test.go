//go:build !ios && !android

package kongd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"kong/internal/kongproto"
)

func searchTree(t *testing.T, git bool, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, text := range files {
		name := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if git {
		if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
			t.Fatalf("git init: %v %s", err, out)
		}
	}
	return dir
}

func matchedPaths(matches []kongproto.WorkspaceSearchMatch) []string {
	var out []string
	for _, m := range matches {
		out = append(out, m.Path)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// A computer without rg read the builds of a project as well, 39 GB beside
// 10 MB of sources, and an agent waited 11 seconds for each search.
func TestSearchWithoutRgLeavesOutWhatGitIgnores(t *testing.T) {
	dir := searchTree(t, true, map[string]string{
		".gitignore": "Build/\n", "src/a.txt": "one\nneedle here\n", "src/sub/b.cpp": "needle", "Build/log.txt": "needle",
	})
	ctx := context.Background()
	found, truncated, _, err := searchContentWithoutRg(ctx, hostSearchRequest{baseDir: dir, query: "needle", maxResults: 10})
	if err != nil || truncated {
		t.Fatalf("truncated=%v err=%v", truncated, err)
	}
	if got := matchedPaths(found); !slices.Equal(got, []string{"src/a.txt", "src/sub/b.cpp"}) {
		t.Fatalf("found %v", got)
	}
	if found[0].Line != 2 || found[0].Column != 1 {
		t.Fatalf("first match = %+v", found[0])
	}
	files, _, _, _ := searchFilesWithoutFd(ctx, dir, "", "LOG", "", 10)
	if len(files) != 0 {
		t.Fatalf("an ignored file was listed: %+v", files)
	}

	// Whoever searches in the ignored folder itself wants what is there.
	found, _, _, _ = searchContentWithoutRg(ctx, hostSearchRequest{baseDir: filepath.Join(dir, "Build"), query: "needle", maxResults: 10})
	if got := matchedPaths(found); !slices.Equal(got, []string{"log.txt"}) {
		t.Fatalf("in the ignored folder: %v", got)
	}
}

func TestSearchWithoutRgOutsideARepository(t *testing.T) {
	dir := searchTree(t, false, map[string]string{"a.txt": "needle\nneedle\nneedle", "b/c.bin": "needle\x00"})
	found, truncated, _, err := searchContentWithoutRg(context.Background(), hostSearchRequest{baseDir: dir, query: "needle", maxResults: 2})
	if err != nil || !truncated || len(found) != 2 {
		t.Fatalf("found %+v truncated=%v err=%v", found, truncated, err)
	}
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, _, err := searchContentWithoutRg(ended, hostSearchRequest{baseDir: dir, query: "needle", maxResults: 2}); err == nil {
		t.Fatal("a search nobody waits for any more went on")
	}
}

func TestSearchDoesNotFollowALinkOutOfTheFolder(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("needle"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := searchTree(t, true, map[string]string{"a.txt": "nothing"})
	if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err != nil {
		t.Skip("no links here")
	}
	found, _, _, _ := searchContentWithoutRg(context.Background(), hostSearchRequest{baseDir: dir, query: "needle", maxResults: 5})
	if len(found) != 0 {
		t.Fatalf("found %+v", found)
	}
}

func TestSearchedLineShowsThePartAroundTheMatch(t *testing.T) {
	line := strings.Repeat("字", 1000) + "needle" + strings.Repeat("字", 1000)
	got := searchedLine(line, strings.Index(line, "needle"))
	if !strings.Contains(got, "needle") || len(got) > maxSearchedLine+16 || !strings.HasPrefix(got, "…字") || !strings.HasSuffix(got, "字…") {
		t.Fatalf("shown: %q", got)
	}
	if got := searchedLine("short\r\n", 0); got != "short" {
		t.Fatalf("shown: %q", got)
	}
}

func TestSearchGlob(t *testing.T) {
	for _, c := range []struct {
		glob, rel string
		want      bool
	}{
		{"*.cpp", "a/b/c.cpp", true},
		{"*.cpp", "c.h", false},
		{"*.{cpp,h}", "a/c.h", true},
		{"**/*.cpp", "a/b/c.cpp", true},
		{"**/*.cpp", "c.cpp", true},
		{"src/**", "src/a/b.txt", true},
		{"src/*.go", "src/a/b.go", false},
		{"/src/*.go", "src/b.go", true},
		{"!*.md", "docs/a.md", false},
		{"!*.md", "docs/a.txt", true},
		{"[!a]?.txt", "b1.txt", true},
		{"[!a]?.txt", "a1.txt", false},
		{"图*.png", "x/图片.png", true},
	} {
		wanted, err := searchGlob(c.glob)
		if err != nil {
			t.Fatal(err)
		}
		if got := wanted(c.rel); got != c.want {
			t.Errorf("%s on %s = %v", c.glob, c.rel, got)
		}
	}
	if _, err := searchGlob("{a"); err == nil {
		t.Error("a broken glob matched something")
	}
}
