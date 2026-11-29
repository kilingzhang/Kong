//go:build !ios && !android

package kongd

import (
	"context"
	"kong/internal/kongrpc"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func setupTempGitRepoWithRemote(t *testing.T) (repoDir, bareDir string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	root := t.TempDir()
	bareDir = filepath.Join(root, "remote.git")
	repoDir = filepath.Join(root, "repo")
	runTestGit(t, root, "init", "--bare", bareDir)
	runTestGit(t, root, "init", "-b", "main", repoDir)
	runTestGit(t, repoDir, "config", "user.name", "Test User")
	runTestGit(t, repoDir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("line 1\nline 2\nline 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repoDir, "add", "README.md")
	runTestGit(t, repoDir, "commit", "-m", "initial commit")
	runTestGit(t, repoDir, "remote", "add", "origin", bareDir)
	runTestGit(t, repoDir, "push", "-u", "origin", "main")
	return repoDir, bareDir
}

func TestGitSummaryBranchesCheckoutDiffAndActions(t *testing.T) {
	ctx := context.Background()

	// Non-git directory returns IsRepo=false without error.
	nonRepo := t.TempDir()
	nonSum, err := GitSummary(ctx, nonRepo, "HEAD")
	if err != nil || nonSum.IsRepo {
		t.Fatalf("expected IsRepo=false for non-repo, got sum=%+v err=%v", nonSum, err)
	}

	repoDir, bareDir := setupTempGitRepoWithRemote(t)

	// Modify tracked file and add an untracked file.
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("line 1\nline 2 edited\nline 3\nline 4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "notes.txt"), []byte("alpha\nbeta\ngamma\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sum, err := GitSummary(ctx, repoDir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if !sum.IsRepo || sum.Branch != "main" || !sum.HasRemote || sum.ChangedFiles != 2 {
		t.Fatalf("unexpected summary: %+v", sum)
	}
	if sum.TotalAdditions != 5 || sum.TotalDeletions != 1 {
		t.Fatalf("expected +5 -1 total diff stats, got +%d -%d (files=%+v)", sum.TotalAdditions, sum.TotalDeletions, sum.Files)
	}

	// Untracked file unified diff synthesis.
	uDiff, err := GitDiff(ctx, kongrpc.FSGitDiffInput{
		Path:             repoDir,
		File:             "notes.txt",
		BaseRef:          "HEAD",
		IncludeUntracked: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(uDiff.Diff, "+++ b/notes.txt") || !strings.Contains(uDiff.Diff, "+alpha") {
		t.Fatalf("unexpected untracked diff:\n%s", uDiff.Diff)
	}

	// Generate deterministic commit message, commit & push to bare remote.
	genOut, err := GitAction(ctx, kongrpc.FSGitActionInput{Path: repoDir, Action: "generate_message"}, nil)
	if err != nil || strings.TrimSpace(genOut.GeneratedMessage) == "" {
		t.Fatalf("expected generated commit message, got out=%+v err=%v", genOut, err)
	}
	pushOut, err := GitAction(ctx, kongrpc.FSGitActionInput{
		Path:     repoDir,
		Action:   "commit_push",
		Message:  "feat: add notes and update readme",
		StageAll: true,
	}, nil)
	if err != nil || pushOut.CommitSHA == "" {
		t.Fatalf("commit_push failed: out=%+v err=%v", pushOut, err)
	}

	// Remote bare repo received the commit.
	remoteLog := runTestGit(t, bareDir, "log", "-1", "--format=%s", "main")
	if remoteLog != "feat: add notes and update readme" {
		t.Fatalf("expected remote commit message, got %q", remoteLog)
	}

	// Clean summary after commit_push.
	cleanSum, err := GitSummary(ctx, repoDir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if cleanSum.ChangedFiles != 0 || cleanSum.Ahead != 0 {
		t.Fatalf("expected clean summary after commit_push, got %+v", cleanSum)
	}

	// Create branch, edit on branch, verify base comparison against main, then switch back.
	coOut, err := GitCheckout(ctx, kongrpc.FSGitCheckoutInput{Path: repoDir, Branch: "feat/demo", Create: true})
	if err != nil || coOut.Branch != "feat/demo" {
		t.Fatalf("checkout create failed: out=%+v err=%v", coOut, err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "feature.go"), []byte("package main\nfunc demo() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := GitAction(ctx, kongrpc.FSGitActionInput{
		Path:     repoDir,
		Action:   "commit",
		Message:  "feat: add demo",
		StageAll: true,
	}, nil); err != nil {
		t.Fatal(err)
	}

	baseSum, err := GitSummary(ctx, repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	if baseSum.EffectiveBase != "main" || baseSum.ChangedFiles != 1 || baseSum.TotalAdditions != 2 {
		t.Fatalf("unexpected branch-vs-main summary: %+v", baseSum)
	}

	brList, err := GitBranches(ctx, repoDir)
	if err != nil || brList.Current != "feat/demo" || len(brList.Branches) < 2 {
		t.Fatalf("unexpected branches output: %+v err=%v", brList, err)
	}

	if _, err := GitCheckout(ctx, kongrpc.FSGitCheckoutInput{Path: repoDir, Branch: "main"}); err != nil {
		t.Fatalf("checkout back to main failed: %v", err)
	}
}

func TestGitAndProjectScriptsRPCRoundTrip(t *testing.T) {
	repoDir, _ := setupTempGitRepoWithRemote(t)
	if err := os.WriteFile(filepath.Join(repoDir, "rpc.txt"), []byte("hello rpc\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	resolved := startTestDaemon(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	client, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "git-rpc-test",
		AutoStart:   true,
	})
	if err != nil {
		t.Fatalf("connect daemon: %v", err)
	}
	defer client.Close(ctx)

	sum, err := client.FSGitSummary(ctx, kongrpc.FSGitSummaryInput{Path: repoDir, BaseRef: "HEAD"})
	if err != nil || !sum.IsRepo || sum.ChangedFiles != 1 || sum.TotalAdditions != 1 {
		t.Fatalf("FSGitSummary mismatch: sum=%+v err=%v", sum, err)
	}

	diff, err := client.FSGitDiff(ctx, kongrpc.FSGitDiffInput{Path: repoDir, File: "rpc.txt", BaseRef: "HEAD", IncludeUntracked: true})
	if err != nil || !strings.Contains(diff.Diff, "+hello rpc") {
		t.Fatalf("FSGitDiff mismatch: diff=%+v err=%v", diff, err)
	}

	branches, err := client.FSGitBranches(ctx, repoDir)
	if err != nil || !branches.IsRepo || branches.Current != "main" || len(branches.Branches) == 0 {
		t.Fatalf("FSGitBranches mismatch: branches=%+v err=%v", branches, err)
	}

	co, err := client.FSGitCheckout(ctx, kongrpc.FSGitCheckoutInput{Path: repoDir, Branch: "feat/rpc", Create: true})
	if err != nil || co.Branch != "feat/rpc" {
		t.Fatalf("FSGitCheckout mismatch: co=%+v err=%v", co, err)
	}

	act, err := client.FSGitAction(ctx, kongrpc.FSGitActionInput{
		Path:     repoDir,
		Action:   "commit_push",
		Message:  "feat: rpc test commit",
		StageAll: true,
	})
	if err != nil || act.CommitSHA == "" {
		t.Fatalf("FSGitAction commit_push failed: act=%+v err=%v", act, err)
	}

	prs, err := client.FSGitPullRequests(ctx, repoDir)
	if err != nil || !prs.IsRepo {
		t.Fatalf("FSGitPullRequests failed: prs=%+v err=%v", prs, err)
	}
}

func TestGitSelectiveFilesAutoMessageFeatureBranchAndFileScripts(t *testing.T) {
	ctx := context.Background()
	repoDir, _ := setupTempGitRepoWithRemote(t)

	// Write package.json and t3.json to verify zero-subprocess script discovery.
	if err := os.WriteFile(filepath.Join(repoDir, "package.json"), []byte(`{"scripts":{"dev":"vite","test":"vitest run","lint":"eslint ."}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "t3.json"), []byte(`{"scripts":[{"name":"Verify","command":"./script/test.sh","icon":"test"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "keep_unstaged.txt"), []byte("leave me modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sum, err := GitSummary(ctx, repoDir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.FileScripts) != 4 {
		t.Fatalf("expected 4 discovered file scripts (1 t3.json + 3 package.json), got %+v", sum.FileScripts)
	}
	if sum.FileScripts[0].Source != "t3.json" || sum.FileScripts[0].Name != "Verify" || sum.FileScripts[0].Icon != "test" {
		t.Fatalf("unexpected first discovered script: %+v", sum.FileScripts[0])
	}

	// Selective commit on a new feature branch with empty message (auto-generated).
	act, err := GitAction(ctx, kongrpc.FSGitActionInput{
		Path:          repoDir,
		Action:        "commit",
		Message:       "",
		Files:         []string{"package.json", "t3.json"},
		FeatureBranch: true,
	}, nil)
	if err != nil {
		t.Fatalf("selective feature-branch commit failed: %v", err)
	}
	if act.CommitSHA == "" || !strings.HasPrefix(act.Branch, "feat/") || strings.TrimSpace(act.GeneratedMessage) == "" {
		t.Fatalf("expected feat/* branch + generated message + sha, got %+v", act)
	}

	afterSum, err := GitSummary(ctx, repoDir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if afterSum.Branch != act.Branch {
		t.Fatalf("expected active branch %q, got %q", act.Branch, afterSum.Branch)
	}
	// Only keep_unstaged.txt should remain dirty!
	if afterSum.ChangedFiles != 1 || afterSum.Files[0].Path != "keep_unstaged.txt" {
		t.Fatalf("expected only keep_unstaged.txt left uncommitted, got %+v", afterSum.Files)
	}
}
