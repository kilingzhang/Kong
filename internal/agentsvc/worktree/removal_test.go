//go:build !ios && !android

package worktree

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/agentsvc"
)

func TestReleasePreservesCheckoutOnGitFailure(t *testing.T) {
	path := t.TempDir()
	lease := agentsvc.WorktreeLease{ID: "lease", Path: path, ProjectRoot: t.TempDir()}
	gitError := errors.New("git removal refused")
	manager := &Manager{
		leases: map[string]agentsvc.WorktreeLease{lease.ID: lease},
		runCmd: func(context.Context, string, string, ...string) ([]byte, error) {
			return nil, gitError
		},
	}
	if err := manager.Release(context.Background(), lease.ID, true); !errors.Is(err, gitError) {
		t.Fatalf("release failure: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("checkout removed after Git failure: %v", err)
	}
	if _, ok := manager.Get(lease.ID); !ok {
		t.Fatal("lease forgotten after Git failure")
	}
}

func TestRemoveLinkedWorktreeUntrackedAndAnnexGuard(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	initTempGitRepo(t, repo, map[string]string{"README.md": "hi\n"})

	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	// Set status.showUntrackedFiles=no in repo config — RemoveLinkedWorktree MUST still refuse untracked files when force=false!
	runGit(repo, "config", "status.showUntrackedFiles", "no")

	wtPath := filepath.Join(tmp, "wt-dirty")
	runGit(repo, "worktree", "add", "-b", "feat/dirty", wtPath, "HEAD")
	if !IsLinkedWorktree(wtPath) {
		t.Fatalf("expected IsLinkedWorktree(%q)=true", wtPath)
	}
	if err := os.WriteFile(filepath.Join(wtPath, "untracked.txt"), []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if err := RemoveLinkedWorktree(ctx, repo, wtPath, false, defaultRunCommand); err == nil {
		t.Fatalf("expected non-force RemoveLinkedWorktree to refuse worktree with untracked file even when status.showUntrackedFiles=no")
	}
	if _, err := os.Stat(filepath.Join(wtPath, "untracked.txt")); err != nil {
		t.Fatalf("untracked file should still exist after refused remove: %v", err)
	}

	// Simulate git-annex replacing `.git` file with a symlink to adminDir:
	// Non-force removal fails (dirty), and MUST restore the symlink `.git`.
	adminDir, err := gitDirOfWorktree(wtPath)
	if err != nil {
		t.Fatalf("gitDirOfWorktree: %v", err)
	}
	gitFile := filepath.Join(wtPath, ".git")
	if err := os.Remove(gitFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(adminDir, gitFile); err != nil {
		t.Fatal(err)
	}
	if !IsLinkedWorktree(wtPath) {
		t.Fatalf("expected annexed symlink worktree to be detected as linked worktree")
	}
	if err := RemoveLinkedWorktree(ctx, repo, wtPath, false, defaultRunCommand); err == nil {
		t.Fatalf("expected dirty annexed worktree removal to fail when force=false")
	}
	fi, err := os.Lstat(gitFile)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected .git symlink to be restored when annexed worktree is kept, got mode=%v err=%v", fi, err)
	}

	// Force removal succeeds even on annexed dirty worktree.
	if err := RemoveLinkedWorktree(ctx, repo, wtPath, true, defaultRunCommand); err != nil {
		t.Fatalf("force RemoveLinkedWorktree on annexed worktree failed: %v", err)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be deleted after force remove", wtPath)
	}
}

func TestAcquireWithProgressLockSubmodulesAndBaseConfig(t *testing.T) {
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	repo := filepath.Join(tmp, "my-app")
	initTempGitRepo(t, repo, map[string]string{
		"README.md": "hello\n",
		"a.go":      "package a\n",
	})

	mgr, err := NewManager(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	var claimedPath string
	var checkoutSawCall bool
	ctx := context.Background()
	lease, err := mgr.AcquireWithProgress(ctx, agentsvc.WorktreeAcquireOptions{
		ProjectID:         "proj-1",
		ProjectRoot:       repo,
		SessionID:         "sess-1",
		Origin:            agentproto.WorktreeOriginSession,
		Branch:            "feat/progress-test",
		BaseRef:           "main",
		UseBranchHashPath: true,
	}, &AcquireProgress{
		OnWorktreeClaimed: func(p string) {
			claimedPath = p
		},
		OnCheckoutPercent: func(pct int) {
			checkoutSawCall = true
		},
	})
	if err != nil {
		t.Fatalf("AcquireWithProgress: %v", err)
	}
	if claimedPath == "" || claimedPath != lease.Path {
		t.Fatalf("OnWorktreeClaimed=%q, want %q", claimedPath, lease.Path)
	}
	_ = checkoutSawCall

	// Verify lock was released after creation.
	adminDir, err := gitDirOfWorktree(lease.Path)
	if err != nil {
		t.Fatalf("gitDirOfWorktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(adminDir, "locked")); !os.IsNotExist(err) {
		t.Fatalf("worktree should be unlocked after AcquireWithProgress finishes")
	}

	// Verify branch.<name>.kong-base git config was recorded.
	baseCfg, err := defaultRunCommand(ctx, repo, "git", "config", "--get", "branch.feat/progress-test.kong-base")
	if err != nil || strings.TrimSpace(string(baseCfg)) != "main" {
		t.Fatalf("branch.feat/progress-test.kong-base: got (%q, %v), want main", strings.TrimSpace(string(baseCfg)), err)
	}

	// Second worktree should work cleanly (and utilize CoW cache when available on darwin).
	lease2, err := mgr.AcquireWithProgress(ctx, agentsvc.WorktreeAcquireOptions{
		ProjectID:         "proj-1",
		ProjectRoot:       repo,
		SessionID:         "sess-2",
		Origin:            agentproto.WorktreeOriginSession,
		Branch:            "feat/second-wt",
		BaseRef:           "main",
		UseBranchHashPath: true,
	}, nil)
	if err != nil {
		t.Fatalf("second AcquireWithProgress: %v", err)
	}
	if lease2.Origin != agentproto.WorktreeOriginSession {
		t.Fatalf("lease2.Origin=%q, want session", lease2.Origin)
	}

	// Release uses safe removal.
	if err := mgr.Release(ctx, lease.ID, false); err != nil {
		t.Fatalf("Release lease 1: %v", err)
	}
	if err := mgr.Release(ctx, lease2.ID, false); err != nil {
		t.Fatalf("Release lease 2: %v", err)
	}
}
