//go:build !ios && !android

package agentsvc

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDetectGitPushRepoHooks(t *testing.T) {
	t.Run("git hooks pre-push executable and no-verify bypass", func(t *testing.T) {
		dir := t.TempDir()
		hooksDir := filepath.Join(dir, ".git", "hooks")
		if err := os.MkdirAll(hooksDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("[core]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hookPath := filepath.Join(hooksDir, "pre-push")
		if err := os.WriteFile(hookPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if got := DetectGitPushRepoHooks(dir, "git push origin main"); !slices.Equal(got, []string{"pre-push"}) {
			t.Fatalf("got = %v, want [pre-push]", got)
		}
		if got := DetectGitPushRepoHooks(dir, "git push --no-verify origin main"); len(got) != 0 {
			t.Fatalf("--no-verify must bypass hook warning, got %v", got)
		}
		if got := DetectGitPushRepoHooks(dir, "git push --dry-run origin main"); len(got) != 0 {
			t.Fatalf("--dry-run must bypass hook warning, got %v", got)
		}
		if got := DetectGitPushRepoHooks(dir, "git status"); len(got) != 0 {
			t.Fatalf("non-push command must return empty, got %v", got)
		}
	})

	t.Run("custom hooksPath husky lefthook pre-commit and worktree", func(t *testing.T) {
		root := t.TempDir()
		gitCommon := filepath.Join(root, "main", ".git")
		if err := os.MkdirAll(filepath.Join(gitCommon, "worktrees", "wt1"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gitCommon, "config"), []byte("[core]\n\thooksPath = custom-hooks\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		wtDir := filepath.Join(root, "wt")
		if err := os.MkdirAll(filepath.Join(wtDir, "custom-hooks"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: "+filepath.Join(gitCommon, "worktrees", "wt1")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gitCommon, "worktrees", "wt1", "commondir"), []byte("../..\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wtDir, "custom-hooks", "pre-push"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(wtDir, ".husky"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wtDir, ".husky", "pre-push"), []byte("npm test\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wtDir, "lefthook.yml"), []byte("pre-push:\n  parallel: true\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wtDir, ".pre-commit-config.yaml"), []byte("repos:\n  - hooks:\n    - id: lint\n      stages: [pre-push]\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		subCwd := filepath.Join(wtDir, "nested", "pkg")
		if err := os.MkdirAll(subCwd, 0o755); err != nil {
			t.Fatal(err)
		}
		got := DetectGitPushRepoHooks(subCwd, "git push -u origin feat")
		want := []string{".husky/pre-push", "lefthook (pre-push)", "pre-commit (pre-push)", "pre-push"}
		if !slices.Equal(got, want) {
			t.Fatalf("got = %v, want %v", got, want)
		}
	})
}
