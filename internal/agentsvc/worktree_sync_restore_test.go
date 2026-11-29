//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func initTempRepoForSyncRestore(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")
	return dir
}

func TestMidSessionWorktreeRebindUsesHandoff(t *testing.T) {
	sw := NewProviderSwitchService()
	sess := agentproto.Session{
		ID:          "sess-1",
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		UserSelection: agentproto.ExecutionProfile{
			ID:                 agentproto.ProfileSlotInherit,
			Driver:             agentproto.DriverCodex,
			ProviderInstanceID: "codex:default",
			Model:              "gpt-5.4",
		},
	}
	live := LiveSessionSnapshot{
		Active:             true,
		Driver:             agentproto.DriverCodex,
		ProviderInstanceID: "codex:default",
		NativeThreadID:     "thr-1",
		Cwd:                "/tmp/repo-main",
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		Model:              "gpt-5.4",
	}
	dec := sw.Evaluate(sess, live, TargetTurnConfig{
		Profile:     sess.UserSelection,
		Cwd:         "/tmp/wt/repo-main/feat-1",
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if dec.Kind != TransitionCreateWithHandoff {
		t.Fatalf("mid-session cwd/worktree change must use TransitionCreateWithHandoff, got %q (%s)", dec.Kind, dec.Reason)
	}
}

func TestBranchSyncAndMissingWorktreeRestore(t *testing.T) {
	ctx := context.Background()
	stateDir := t.TempDir()
	repo := initTempRepoForSyncRestore(t)

	wtPath := filepath.Join(t.TempDir(), "wt-sync-me")
	addCmd := exec.Command("git", "worktree", "add", "-b", "feat/sync-me", wtPath, "main")
	addCmd.Dir = repo
	addCmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := addCmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}

	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("demo", repo)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess1, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:    proj.ID,
		Title:        "S1",
		WorktreePath: wtPath,
	})
	if err != nil {
		t.Fatalf("CreateSession s1: %v", err)
	}
	sess2, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:    proj.ID,
		Title:        "S2",
		WorktreePath: wtPath,
	})
	if err != nil {
		t.Fatalf("CreateSession s2: %v", err)
	}

	// 1. BranchSync updates all sessions sharing the worktree when HEAD changes externally.
	cmd := exec.Command("git", "checkout", "-b", "feat/renamed-externally")
	cmd.Dir = wtPath
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git checkout -b: %v\n%s", err, out)
	}

	syncer := NewWorktreeBranchSync(svc)
	changed := syncer.SyncWorktree(wtPath)
	if !changed {
		t.Fatalf("expected SyncWorktree to report branch change")
	}
	// Second sync with no HEAD change must be a no-op (dirty-check invariant).
	if syncer.SyncWorktree(wtPath) {
		t.Fatalf("expected second SyncWorktree with unchanged HEAD to return false")
	}

	s1After, _, _ := svc.FindSession(sess1.ID)
	s2After, _, _ := svc.FindSession(sess2.ID)
	if s1After.Branch != "feat/renamed-externally" || s2After.Branch != "feat/renamed-externally" {
		t.Fatalf("expected both shared sessions updated to feat/renamed-externally, got %q and %q", s1After.Branch, s2After.Branch)
	}

	// Pause/Resume smoke check (zero idle polling when paused)
	syncer.Pause()
	if !syncer.Paused() {
		t.Fatalf("expected syncer paused")
	}
	syncer.Resume()
	if syncer.Paused() {
		t.Fatalf("expected syncer resumed")
	}
	syncer.Stop()

	// 2. RestoreMissingWorktree recreates a deleted worktree at the exact path on local branch fallback.
	if err := os.RemoveAll(wtPath); err != nil {
		t.Fatalf("RemoveAll worktree: %v", err)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree directory deleted")
	}

	restored, err := svc.RestoreMissingWorktree(ctx, sess1.ID)
	if err != nil {
		t.Fatalf("RestoreMissingWorktree: %v", err)
	}
	if !restored.Restored || restored.Path != wtPath {
		t.Fatalf("expected Restored=true at %s, got %+v", wtPath, restored)
	}
	if _, err := os.Stat(filepath.Join(wtPath, "README.md")); err != nil {
		t.Fatalf("expected restored worktree files to exist: %v", err)
	}
	if br := currentGitBranchQuick(ctx, wtPath); br != "feat/renamed-externally" {
		t.Fatalf("expected restored branch feat/renamed-externally, got %q", br)
	}

	// 3. Leftover empty directory (without .git) + deleted local branch falls back to default branch.
	if err := os.RemoveAll(wtPath); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if err := os.MkdirAll(wtPath, 0o755); err != nil {
		t.Fatalf("MkdirAll empty leftover: %v", err)
	}
	prune := exec.Command("git", "worktree", "prune")
	prune.Dir = repo
	_ = prune.Run()
	delBr := exec.Command("git", "branch", "-D", "feat/renamed-externally")
	delBr.Dir = repo
	_ = delBr.Run()

	restored2, err := svc.RestoreMissingWorktree(ctx, sess1.ID)
	if err != nil {
		t.Fatalf("RestoreMissingWorktree fallback to default: %v", err)
	}
	if !restored2.Restored || restored2.FallbackUsed != "default" {
		t.Fatalf("expected fallback default restore, got %+v", restored2)
	}
	if _, err := os.Stat(filepath.Join(wtPath, ".git")); err != nil {
		t.Fatalf("expected .git file in restored worktree: %v", err)
	}
	_ = time.Second
}
