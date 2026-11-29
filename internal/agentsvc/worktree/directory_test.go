//go:build !ios && !android

package worktree

import (
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/kongdb"
)

func TestResolveAndValidateManagedWorktreePath(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	defaultDir := filepath.Join(tmp, "state", "worktrees")
	customDir := filepath.Join(tmp, "custom-wt")
	prevDir := filepath.Join(tmp, "old-wt")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(defaultDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(prevDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Empty setting falls back to defaultDir.
	if got, ok := ResolveWorktreesDirectory("", defaultDir, home); !ok || got != filepath.Clean(defaultDir) {
		t.Fatalf("empty setting: got (%q, %v), want (%q, true)", got, ok, defaultDir)
	}
	// Tilde expansion works.
	if got, ok := ResolveWorktreesDirectory("~/my-wt", defaultDir, home); !ok || got != filepath.Join(home, "my-wt") {
		t.Fatalf("tilde setting: got (%q, %v), want (%q, true)", got, ok, filepath.Join(home, "my-wt"))
	}
	// Relative path rejected.
	if _, ok := ResolveWorktreesDirectory("relative/wt", defaultDir, home); ok {
		t.Fatalf("relative path should be rejected")
	}
	// Filesystem root rejected.
	if _, ok := ResolveWorktreesDirectory(string(filepath.Separator), defaultDir, home); ok {
		t.Fatalf("filesystem root should be rejected")
	}

	settings := agentproto.WorktreeSettings{
		WorktreesDirectory:           customDir,
		PreviousWorktreesDirectories: []string{prevDir},
	}

	// Valid 2-level paths under default, active custom, and previous managed roots.
	for _, valid := range []string{
		filepath.Join(defaultDir, "repo-a", "feat-login-0123456789abcdef"),
		filepath.Join(customDir, "repo-a", "fix-bug-0123456789abcdef"),
		filepath.Join(prevDir, "repo-b", "old-branch-0123456789abcdef"),
	} {
		if !IsManagedWorktreePath(valid, settings, defaultDir, home) {
			t.Errorf("expected managed path %q to be accepted", valid)
		}
	}

	// Invalid depths (1-level, 3-level), non-normalized, relative, or outside roots.
	for _, invalid := range []string{
		filepath.Join(defaultDir, "repo-a"),
		filepath.Join(defaultDir, "repo-a", "wt", "nested"),
		defaultDir + string(filepath.Separator) + "repo-a" + string(filepath.Separator) + ".." + string(filepath.Separator) + "repo-a" + string(filepath.Separator) + "wt",
		"repo-a/wt",
		filepath.Join(tmp, "unmanaged", "repo-a", "wt"),
	} {
		if IsManagedWorktreePath(invalid, settings, defaultDir, home) {
			t.Errorf("expected path %q to be rejected", invalid)
		}
	}

	// Symlink escape inside managed root pointing outside must be rejected.
	outside := filepath.Join(tmp, "outside-secret")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(customDir, "escape-repo")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatal(err)
	}
	if IsManagedWorktreePath(filepath.Join(escapeLink, "wt1"), settings, defaultDir, home) {
		t.Fatalf("symlink escaping managed root must be rejected")
	}
}

func TestAllocateWorktreePathCollisionAndOriginCompat(t *testing.T) {
	tmp := t.TempDir()
	parentDir := filepath.Join(tmp, "worktrees")
	repoRoot := filepath.Join(tmp, "my-repo")
	gitCommonDir := filepath.Join(repoRoot, ".git")
	if err := os.MkdirAll(gitCommonDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Branch with slashes and multibyte UTF-8 characters must stay <= 23 UTF-8 bytes in prefix + valid UTF-8.
	branch := "feat/中文分支名字非常长-extra/sub"
	first, err := AllocateWorktreePath(parentDir, repoRoot, gitCommonDir, branch)
	if err != nil {
		t.Fatalf("AllocateWorktreePath first: %v", err)
	}
	base := filepath.Base(first)
	parts := strings.Split(base, "-")
	hashPart := parts[len(parts)-1]
	if len(hashPart) != 16 {
		t.Fatalf("expected 16-char hash suffix, got %q in %q", hashPart, base)
	}
	prefixPart := strings.TrimSuffix(base, "-"+hashPart)
	if len(prefixPart) > 23 {
		t.Fatalf("prefix %q exceeded 23 UTF-8 bytes (%d)", prefixPart, len(prefixPart))
	}
	if strings.Contains(prefixPart, "/") {
		t.Fatalf("prefix %q must not contain slash", prefixPart)
	}

	// Collision increments suffix -2, -3.
	if err := os.MkdirAll(first, 0o755); err != nil {
		t.Fatal(err)
	}
	second, err := AllocateWorktreePath(parentDir, repoRoot, gitCommonDir, branch)
	if err != nil {
		t.Fatalf("AllocateWorktreePath second: %v", err)
	}
	if second != first+"-2" {
		t.Fatalf("second path: got %q, want %q", second, first+"-2")
	}
	if err := os.MkdirAll(second, 0o755); err != nil {
		t.Fatal(err)
	}
	third, err := AllocateWorktreePath(parentDir, repoRoot, gitCommonDir, branch)
	if err != nil {
		t.Fatalf("AllocateWorktreePath third: %v", err)
	}
	if third != first+"-3" {
		t.Fatalf("third path: got %q, want %q", third, first+"-3")
	}

	// Persisted worktree_leases row without "origin" field loads cleanly from kong.db.
	stateDir := filepath.Join(tmp, "sqlite-state")
	db, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceWorktreeLeases([]kongdb.WorktreeLeaseRow{{
		ID:          "wt-old-1",
		ProjectID:   "proj-1",
		DataJSON:    `{"id":"wt-old-1","project_id":"proj-1","project_root":"/tmp/r","path":"/tmp/wt","branch":"kong/wt/old","created_at":123}`,
		UpdatedAtMs: 123,
	}}); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()
	mgr, err := NewManager(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("NewManager with kong.db lease row: %v", err)
	}
	lease, ok := mgr.Get("wt-old-1")
	if !ok {
		t.Fatalf("lease not loaded from kong.db")
	}
	if lease.Origin != "" {
		t.Fatalf("lease origin: got %q, want empty", lease.Origin)
	}
}
