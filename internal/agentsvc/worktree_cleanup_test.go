//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testArchiveCleanupMgr struct {
	*fakeLaunchWorktreeMgr
	cfg agentproto.WorktreeSettings
}

func (m *testArchiveCleanupMgr) WorktreeSettingsSnapshot() agentproto.WorktreeSettings { return m.cfg }
func (m *testArchiveCleanupMgr) UpdateWorktreeSettingsSnapshot(next agentproto.WorktreeSettings) (agentproto.WorktreeSettings, error) {
	m.cfg = next
	return m.cfg, nil
}
func (m *testArchiveCleanupMgr) ResolveWorktreeSettingsForProject(string) agentproto.ResolvedWorktreeSettings {
	return agentproto.ResolvedWorktreeSettings{
		WorktreesDirectory:          m.cfg.WorktreesDirectory,
		FastCheckout:                m.cfg.FastCheckout,
		NewWorktreesStartFromOrigin: m.cfg.NewWorktreesStartFromOrigin,
		WorktreeSubmodules:          m.cfg.WorktreeSubmodules,
		BranchNamingMode:            m.cfg.BranchNamingMode,
		BranchNamePrefix:            m.cfg.BranchNamePrefix,
		BranchNameInstructions:      m.cfg.BranchNameInstructions,
		Cleanup:                     m.cfg.Cleanup,
	}
}
func (m *testArchiveCleanupMgr) IsManagedWorktreePath(p string) bool {
	return m.cfg.WorktreesDirectory != "" && strings.HasPrefix(filepath.Clean(p), filepath.Clean(m.cfg.WorktreesDirectory)+string(filepath.Separator))
}

func initTempRepoForCleanup(t *testing.T) string {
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
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".gitignore", "tracked.txt")
	run("commit", "-m", "initial")
	return dir
}

func createTempWorktreeForCleanup(t *testing.T, repo, wtDir, branch string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(wtDir), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "worktree", "add", "-b", branch, wtDir, "main")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add %s: %v\n%s", branch, err, out)
	}
}

func TestWorktreeCleanupRulesAndKeepWhenTiers(t *testing.T) {
	ctx := context.Background()
	repo := initTempRepoForCleanup(t)

	// 1. Verify exact 3-tier worktreeKeepWhen semantics:
	//    - ignored .env file: kept by any-local-files, removable by uncommitted-changes and tracked-changes.
	wtIgnored := filepath.Join(t.TempDir(), "wt-ignored")
	createTempWorktreeForCleanup(t, repo, wtIgnored, "feat/ignored")
	if err := os.WriteFile(filepath.Join(wtIgnored, ".env"), []byte("SECRET=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if keep, _ := ShouldKeepWorktreeForDirtyRule(ctx, wtIgnored, agentproto.WorktreeKeepAnyLocalFiles); !keep {
		t.Fatalf("expected any-local-files to KEEP worktree with ignored .env")
	}
	if keep, _ := ShouldKeepWorktreeForDirtyRule(ctx, wtIgnored, agentproto.WorktreeKeepUncommittedChanges); keep {
		t.Fatalf("expected uncommitted-changes to ALLOW deleting worktree with only ignored .env")
	}
	if keep, _ := ShouldKeepWorktreeForDirtyRule(ctx, wtIgnored, agentproto.WorktreeKeepTrackedChanges); keep {
		t.Fatalf("expected tracked-changes to ALLOW deleting worktree with only ignored .env")
	}

	//    - untracked note.txt: kept by any-local-files and uncommitted-changes, removable by tracked-changes.
	wtUntracked := filepath.Join(t.TempDir(), "wt-untracked")
	createTempWorktreeForCleanup(t, repo, wtUntracked, "feat/untracked")
	if err := os.WriteFile(filepath.Join(wtUntracked, "note.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if keep, _ := ShouldKeepWorktreeForDirtyRule(ctx, wtUntracked, agentproto.WorktreeKeepAnyLocalFiles); !keep {
		t.Fatalf("expected any-local-files to KEEP worktree with untracked file")
	}
	if keep, _ := ShouldKeepWorktreeForDirtyRule(ctx, wtUntracked, agentproto.WorktreeKeepUncommittedChanges); !keep {
		t.Fatalf("expected uncommitted-changes to KEEP worktree with untracked file")
	}
	if keep, _ := ShouldKeepWorktreeForDirtyRule(ctx, wtUntracked, agentproto.WorktreeKeepTrackedChanges); keep {
		t.Fatalf("expected tracked-changes to ALLOW deleting worktree with only untracked file")
	}

	//    - tracked modification: kept by ALL 3 tiers.
	wtTracked := filepath.Join(t.TempDir(), "wt-tracked")
	createTempWorktreeForCleanup(t, repo, wtTracked, "feat/tracked")
	if err := os.WriteFile(filepath.Join(wtTracked, "tracked.txt"), []byte("modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tier := range []string{agentproto.WorktreeKeepAnyLocalFiles, agentproto.WorktreeKeepUncommittedChanges, agentproto.WorktreeKeepTrackedChanges} {
		if keep, _ := ShouldKeepWorktreeForDirtyRule(ctx, wtTracked, tier); !keep {
			t.Fatalf("expected tier %q to KEEP worktree with modified tracked file", tier)
		}
	}
}

func TestAutoArchivePreservesLastSettledAtAndArchiveNeverDeletesWorktree(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	stateDir := t.TempDir()
	repo := initTempRepoForCleanup(t)

	svc, err := New(Options{
		StateDir: stateDir,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("demo", repo)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	wtPath := filepath.Join(stateDir, "worktrees", "demo", "feat-archive")
	createTempWorktreeForCleanup(t, repo, wtPath, "feat/archive")

	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:    proj.ID,
		Title:        "Settled WT",
		WorktreePath: wtPath,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Mark session settled at T0.
	if _, _, err := svc.store.SetSessionSettled(sess.ID, true); err != nil {
		t.Fatalf("SetSessionSettled: %v", err)
	}
	sSettled, _, _ := svc.FindSession(sess.ID)
	if sSettled.SettledAt == nil || sSettled.LastSettledAt == nil || *sSettled.LastSettledAt != now.UnixMilli() {
		t.Fatalf("expected SettledAt and LastSettledAt=%d, got %v / %v", now.UnixMilli(), sSettled.SettledAt, sSettled.LastSettledAt)
	}

	// Advance clock by 2 days and archive the session.
	now = now.Add(48 * time.Hour)
	if _, err := svc.ArchiveSession(ctx, sess.ID); err != nil {
		t.Fatalf("ArchiveSession: %v", err)
	}
	sArch, _, ok := svc.FindSessionAny(sess.ID)
	if !ok {
		t.Fatalf("expected archived session found")
	}
	if sArch.SettledAt != nil {
		t.Fatalf("expected SettledAt cleared on archive")
	}
	if sArch.LastSettledAt == nil || *sArch.LastSettledAt != time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("expected LastSettledAt preserved across ArchiveSession, got %v", sArch.LastSettledAt)
	}
	// Archiving MUST NEVER remove the worktree.
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("archiving must never delete worktree: %v", err)
	}

	// Advance clock by 10 days total; WorktreeCleanupService with worktreeSettledAfterDays=7 should remove it!
	now = time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	days7 := 7
	cleaner := NewWorktreeCleanupService(svc)
	report := cleaner.RunWithRules(ctx, agentproto.WorktreeCleanupRunOptions{
		OverrideRules: &agentproto.WorktreeCleanupRules{
			WorktreeSettledAfterDays: &days7,
			WorktreeKeepWhen:         agentproto.WorktreeKeepUncommittedChanges,
		},
		AllowRoots: []string{filepath.Join(stateDir, "worktrees")},
	})
	if len(report.Removed) != 1 || report.Removed[0].Reason != "settled_after_days" {
		t.Fatalf("expected 1 worktree removed for settled_after_days, got %+v", report)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree directory removed after settled_after_days cleanup")
	}
}

func TestWorktreeOnArchiveCleanupRespectsSettingAndDirtyProtection(t *testing.T) {
	ctx := context.Background()
	stateDir := t.TempDir()
	repo := initTempRepoForCleanup(t)

	mgr := &testArchiveCleanupMgr{
		fakeLaunchWorktreeMgr: newFakeLaunchWorktreeMgr(),
		cfg:                   agentproto.DefaultWorktreeSettings(),
	}
	svc, err := New(Options{StateDir: stateDir, Worktrees: mgr})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	// Enable WorktreeOnDelete (archive/delete auto-cleanup)
	cfg := agentproto.DefaultWorktreeSettings()
	cfg.WorktreesDirectory = filepath.Join(stateDir, "worktrees")
	cfg.Cleanup.WorktreeOnDelete = true
	if _, err := svc.UpdateWorktreeSettings(cfg); err != nil {
		t.Fatalf("UpdateWorktreeSettings: %v", err)
	}

	proj, _, err := svc.AddProject("demo", repo)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}

	// 1. Clean worktree with 2 active sessions: archiving 1st keeps worktree; archiving 2nd removes it!
	wtClean := filepath.Join(stateDir, "worktrees", "demo", "feat-clean-arch")
	createTempWorktreeForCleanup(t, repo, wtClean, "feat/clean-arch")
	s1, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "S1", WorktreePath: wtClean})
	if err != nil {
		t.Fatal(err)
	}
	s2, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "S2", WorktreePath: wtClean})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ArchiveSession(ctx, s1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wtClean); err != nil {
		t.Fatalf("worktree must stay while another active session still uses it: %v", err)
	}
	if _, err := svc.ArchiveSession(ctx, s2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wtClean); !os.IsNotExist(err) {
		t.Fatalf("expected clean worktree removed once last active session was archived")
	}

	// 2. Dirty worktree with untracked file: archiving last session MUST keep it under uncommitted-changes!
	wtDirty := filepath.Join(stateDir, "worktrees", "demo", "feat-dirty-arch")
	createTempWorktreeForCleanup(t, repo, wtDirty, "feat/dirty-arch")
	if err := os.WriteFile(filepath.Join(wtDirty, "wip.txt"), []byte("unsaved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s3, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "S3", WorktreePath: wtDirty})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ArchiveSession(ctx, s3.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wtDirty); err != nil {
		t.Fatalf("dirty worktree must NOT be deleted on archive: %v", err)
	}
}
