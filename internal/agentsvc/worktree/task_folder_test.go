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

func initTaskFolderGitRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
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
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("repo "+filepath.Base(dir)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")
}

func TestTaskFolderMultiRepoPlanCreateRenameRestoreRemove(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()
	projectRoot := filepath.Join(ws, "workspace")
	repoA := filepath.Join(projectRoot, "api")
	repoB := filepath.Join(projectRoot, "web")
	subDir := filepath.Join(repoA, "submod")
	initTaskFolderGitRepo(t, repoA)
	initTaskFolderGitRepo(t, repoB)

	// Simulate a git submodule inside repoA (.git file pointing to ../.git/modules/submod) — must be excluded by discovery!
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, ".git"), []byte("gitdir: ../.git/modules/submod\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	discovered, err := DiscoverNonSubmoduleRepos(projectRoot)
	if err != nil {
		t.Fatalf("DiscoverNonSubmoduleRepos: %v", err)
	}
	if len(discovered) != 2 {
		t.Fatalf("expected exactly 2 non-submodule repos (api, web), got %v", discovered)
	}

	wtBase := filepath.Join(t.TempDir(), "worktrees")
	tfm := NewTaskFolderManager()

	// 1. Plan mirrors directory structure under TaskFolderRoot with common ancestor AnchorRoot.
	plan, err := tfm.Plan(TaskFolderPlanOptions{
		WorktreesDir: wtBase,
		ProjectName:  "workspace",
		ProjectRoot:  projectRoot,
		Branch:       "feat/multi-repo",
		Repositories: []string{repoA, repoB},
	})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(plan.Repositories) != 2 {
		t.Fatalf("expected 2 planned repos, got %+v", plan)
	}
	if !strings.HasPrefix(plan.ProjectPath, plan.TaskFolderRoot) {
		t.Fatalf("expected ProjectPath %s inside TaskFolderRoot %s", plan.ProjectPath, plan.TaskFolderRoot)
	}

	// 2. Create concurrently (max concurrency 4) on same branch.
	res, err := tfm.Create(ctx, TaskFolderCreateOptions{
		Plan:    plan,
		Branch:  "feat/multi-repo",
		BaseRef: "main",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if len(res.Worktrees) != 2 {
		t.Fatalf("expected 2 created worktrees, got %+v", res)
	}
	for _, wt := range res.Worktrees {
		if _, err := os.Stat(filepath.Join(wt.TargetWorktree, "README.md")); err != nil {
			t.Fatalf("expected README.md in %s: %v", wt.TargetWorktree, err)
		}
	}

	// 3. Find discovers both worktrees inside TaskFolderRoot.
	found, err := tfm.Find(plan.TaskFolderRoot)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if len(found) != 2 {
		t.Fatalf("expected Find to return 2 repos, got %+v", found)
	}

	// 4. Atomic multi-repo RenameBranch renames both repos cleanly.
	if err := tfm.RenameBranch(ctx, plan.TaskFolderRoot, "feat/multi-repo", "feat/multi-renamed"); err != nil {
		t.Fatalf("RenameBranch: %v", err)
	}
	foundAfter, err := tfm.Find(plan.TaskFolderRoot)
	if err != nil {
		t.Fatalf("Find after rename: %v", err)
	}
	for _, st := range foundAfter {
		if st.Branch != "feat/multi-renamed" {
			t.Fatalf("expected branch feat/multi-renamed for %s, got %q", st.Path, st.Branch)
		}
	}

	// 5. AddRepository mirrors a third repo into the existing TaskFolderRoot.
	repoC := filepath.Join(projectRoot, "shared")
	initTaskFolderGitRepo(t, repoC)
	added, err := tfm.AddRepository(ctx, plan.TaskFolderRoot, plan.AnchorRoot, repoC, "feat/multi-renamed", "main")
	if err != nil {
		t.Fatalf("AddRepository: %v", err)
	}
	if _, err := os.Stat(filepath.Join(added.TargetWorktree, "README.md")); err != nil {
		t.Fatalf("expected README.md in added repo worktree: %v", err)
	}

	// 6. Restore recreates a deleted worktree inside TaskFolderRoot.
	if err := os.RemoveAll(res.Worktrees[0].TargetWorktree); err != nil {
		t.Fatal(err)
	}
	restoredCount, err := tfm.Restore(ctx, plan, "feat/multi-renamed")
	if err != nil || restoredCount != 1 {
		t.Fatalf("expected Restore to recreate 1 missing worktree, got count=%d err=%v", restoredCount, err)
	}
	if _, err := os.Stat(filepath.Join(res.Worktrees[0].TargetWorktree, "README.md")); err != nil {
		t.Fatalf("expected restored worktree file: %v", err)
	}

	// 7. Remove deletes all linked worktrees and removes TaskFolderRoot.
	if err := tfm.Remove(ctx, plan.TaskFolderRoot, false); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(plan.TaskFolderRoot); !os.IsNotExist(err) {
		t.Fatalf("expected TaskFolderRoot removed")
	}
}

func TestTaskFolderCustomLayoutCommandValidation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell layout test")
	}
	ctx := context.Background()
	ws := t.TempDir()
	projectRoot := filepath.Join(ws, "mono")
	repoA := filepath.Join(projectRoot, "svc-a")
	initTaskFolderGitRepo(t, repoA)

	tfm := NewTaskFolderManager()
	plan, err := tfm.Plan(TaskFolderPlanOptions{
		WorktreesDir: filepath.Join(t.TempDir(), "worktrees"),
		ProjectName:  "mono",
		ProjectRoot:  projectRoot,
		Branch:       "feat/custom-layout",
		Repositories: []string{repoA},
	})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}

	// 1. Custom layout script that creates a plain directory instead of a linked git worktree MUST be rejected by adoption check!
	_, err = tfm.Create(ctx, TaskFolderCreateOptions{
		Plan:          plan,
		Branch:        "feat/custom-layout",
		BaseRef:       "main",
		LayoutCommand: `mkdir -p "$KONG_WORKTREE_PROJECT_PATH/svc-a"`,
	})
	if err == nil {
		t.Fatalf("expected adoption check to reject non-linked-worktree directory")
	}

	// 2. Valid custom layout script using KONG_WORKTREE_* env vars passes adoption validation!
	validCmd := `mkdir -p "$KONG_WORKTREE_PROJECT_PATH" && git -C "$KONG_WORKTREE_REPOSITORIES" worktree add -b "$KONG_WORKTREE_BRANCH" "$KONG_WORKTREE_PROJECT_PATH/svc-a" "$KONG_WORKTREE_BASE"`
	res, err := tfm.Create(ctx, TaskFolderCreateOptions{
		Plan:          plan,
		Branch:        "feat/custom-layout",
		BaseRef:       "main",
		LayoutCommand: validCmd,
	})
	if err != nil {
		t.Fatalf("expected valid custom layout command to succeed, got: %v", err)
	}
	if len(res.Worktrees) != 1 {
		t.Fatalf("expected 1 adopted worktree, got %+v", res)
	}
	_ = tfm.Remove(ctx, plan.TaskFolderRoot, true)
}
