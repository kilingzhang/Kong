//go:build !ios && !android

package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCheckoutCacheHitMoveTamperAndFallback(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("APFS CoW checkout cache tests require darwin")
	}
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	cacheDir := filepath.Join(tmp, "cache")
	initTempGitRepo(t, repo, map[string]string{
		"README.md":   "hello world\n",
		"src/main.go": "package main\n",
	})

	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=Kong Test",
			"GIT_AUTHOR_EMAIL=test@kong.local",
			"GIT_COMMITTER_NAME=Kong Test",
			"GIT_COMMITTER_EMAIL=test@kong.local",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s in %s failed: %v\n%s", strings.Join(args, " "), dir, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	cache := NewCheckoutCache(cacheDir, defaultRunCommand)
	if cache == nil {
		t.Fatalf("NewCheckoutCache returned nil on darwin")
	}

	// Build initial cache entry from repo HEAD.
	ctx := context.Background()
	gen := cache.CurrentGeneration()
	if err := cache.BuildNow(ctx, repo, gen); err != nil {
		t.Fatalf("BuildNow: %v", err)
	}

	// Create branch & worktree from cache (exact tree hit).
	runGit(repo, "branch", "feat/hit", "HEAD")
	wtHit := filepath.Join(tmp, "wt-hit")
	used, err := cache.Create(ctx, CheckoutCacheCreateInput{
		RepoDir:         repo,
		WorktreePath:    wtHit,
		RefName:         "feat/hit",
		CheckoutWorkers: "0",
	})
	if err != nil {
		t.Fatalf("cache.Create (hit): %v", err)
	}
	if !used {
		t.Fatalf("expected APFS CoW cache hit for identical tree")
	}
	if status := runGit(wtHit, "status", "--porcelain"); status != "" {
		t.Fatalf("cached worktree should be clean, got: %q", status)
	}
	data, err := os.ReadFile(filepath.Join(wtHit, "README.md"))
	if err != nil || string(data) != "hello world\n" {
		t.Fatalf("unexpected cloned README.md: %q (%v)", string(data), err)
	}

	// Commit a change and create another worktree (incremental read-tree -m -u move from cached tree).
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "added.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", ".")
	runGit(repo, "commit", "-m", "second commit")
	runGit(repo, "branch", "feat/move", "HEAD")
	wtMove := filepath.Join(tmp, "wt-move")
	used, err = cache.Create(ctx, CheckoutCacheCreateInput{
		RepoDir:         repo,
		WorktreePath:    wtMove,
		RefName:         "feat/move",
		CheckoutWorkers: "0",
	})
	if err != nil {
		t.Fatalf("cache.Create (move): %v", err)
	}
	if !used {
		t.Fatalf("expected APFS CoW cache hit + incremental move")
	}
	if status := runGit(wtMove, "status", "--porcelain"); status != "" {
		t.Fatalf("moved worktree should be clean, got: %q", status)
	}
	if got, _ := os.ReadFile(filepath.Join(wtMove, "added.txt")); string(got) != "new\n" {
		t.Fatalf("added.txt missing or wrong: %q", string(got))
	}

	// Tamper with cached files directory -> cache rejects and discards entry, returning used=false.
	buckets, err := os.ReadDir(cacheDir)
	if err != nil || len(buckets) == 0 {
		t.Fatalf("expected cache bucket in %s", cacheDir)
	}
	bucketPath := filepath.Join(cacheDir, buckets[0].Name())
	entries, _ := os.ReadDir(bucketPath)
	if len(entries) == 0 {
		t.Fatalf("expected cache entry in %s", bucketPath)
	}
	entryFilesDir := filepath.Join(bucketPath, entries[0].Name(), "files")
	if err := os.WriteFile(filepath.Join(entryFilesDir, "tampered.txt"), []byte("bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "branch", "feat/tamper", "HEAD")
	wtTamper := filepath.Join(tmp, "wt-tamper")
	used, err = cache.Create(ctx, CheckoutCacheCreateInput{
		RepoDir:         repo,
		WorktreePath:    wtTamper,
		RefName:         "feat/tamper",
		CheckoutWorkers: "0",
	})
	if err != nil {
		t.Fatalf("cache.Create (tamper): %v", err)
	}
	if used {
		t.Fatalf("expected tampered cache entry to be rejected (used=false)")
	}
	if _, statErr := os.Stat(wtTamper); !os.IsNotExist(statErr) {
		t.Fatalf("partial worktree should be rolled back on cache rejection")
	}

	// Clear increments generation and wipes cache directory.
	genBefore := cache.CurrentGeneration()
	if err := cache.Clear(); err != nil {
		t.Fatalf("cache.Clear: %v", err)
	}
	if cache.CurrentGeneration() <= genBefore {
		t.Fatalf("Clear should bump generation")
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		remaining, _ := os.ReadDir(cacheDir)
		if len(remaining) != 0 {
			t.Fatalf("cacheDir should be empty after Clear, got %d entries", len(remaining))
		}
	}
}
