//go:build !ios && !android

package kongd

import (
	"context"
	"kong/internal/agentproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/kongrpc"
)

func runGitTest(t *testing.T, dir string, args ...string) string {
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
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestGitBranchesWorktreeMetadata(t *testing.T) {
	ctx := context.Background()
	repo := initTestGitRepo(t)
	wtDir := filepath.Join(t.TempDir(), "wt-feat")
	runGitTest(t, repo, "worktree", "add", "-b", "feat/wt-meta", wtDir, "main")

	out, err := GitBranches(ctx, repo)
	if err != nil {
		t.Fatalf("GitBranches: %v", err)
	}
	if !out.IsRepo {
		t.Fatalf("expected IsRepo=true")
	}
	var sawMain, sawFeat bool
	for _, b := range out.Branches {
		if b.Name == "main" && !b.Remote {
			sawMain = true
			if !b.IsDefault {
				t.Fatalf("expected main to have IsDefault=true")
			}
			if b.WorktreePath == "" {
				t.Fatalf("expected main to report WorktreePath")
			}
		}
		if b.Name == "feat/wt-meta" && !b.Remote {
			sawFeat = true
			if b.WorktreePath == "" {
				t.Fatalf("expected feat/wt-meta to report WorktreePath")
			}
		}
	}
	if !sawMain || !sawFeat {
		t.Fatalf("expected both main and feat/wt-meta in branches: %+v", out.Branches)
	}
}

func TestSharedCheckoutGuardBlocksBusyCheckout(t *testing.T) {
	srv, cfg := startWorktreeTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	repo := initTestGitRepo(t)
	runGitTest(t, repo, "branch", "other-branch")
	subDir := filepath.Join(repo, "packages", "web")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	proj, _, err := srv.agent.AddProject("monorepo", subDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Busy Session",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	// Mark session running to simulate an active turn in the nested monorepo checkout.
	if _, err := srv.agent.SetSessionStatusForTest(sess.ID, "running"); err != nil {
		t.Fatalf("SetSessionStatusForTest: %v", err)
	}

	client, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "guard-test"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close(ctx)

	// Attempting fs.git_checkout on the repo root must be blocked (409 conflict) because
	// a session inside the nested subdir of the same checkout is actively running.
	var coOut kongrpc.FSGitCheckoutOutput
	_, err = client.Call(ctx, "fs.git_checkout", kongrpc.FSGitCheckoutInput{
		Path:   repo,
		Branch: "other-branch",
	}, &coOut)
	if err == nil {
		t.Fatalf("expected fs.git_checkout to be blocked while session turn is running")
	}

	// Once session returns to idle, checkout succeeds.
	if _, err := srv.agent.SetSessionStatusForTest(sess.ID, "idle"); err != nil {
		t.Fatalf("SetSessionStatusForTest idle: %v", err)
	}
	if _, err := client.Call(ctx, "fs.git_checkout", kongrpc.FSGitCheckoutInput{
		Path:   repo,
		Branch: "other-branch",
	}, &coOut); err != nil {
		t.Fatalf("expected fs.git_checkout to succeed when idle, got: %v", err)
	}
	if coOut.Branch != "other-branch" {
		t.Fatalf("expected checked out branch other-branch, got %q", coOut.Branch)
	}
}

func TestCheckoutPRWorktree(t *testing.T) {
	srv, cfg := startWorktreeTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Create a bare "origin" repo with refs/pull/42/head so PR checkout works 100% offline.
	bare := filepath.Join(t.TempDir(), "origin.git")
	runGitTest(t, filepath.Dir(bare), "init", "--bare", bare)
	repo := initTestGitRepo(t)
	runGitTest(t, repo, "remote", "add", "origin", bare)
	runGitTest(t, repo, "push", "-u", "origin", "main")

	// Create a PR commit and push it to refs/pull/42/head on origin.
	runGitTest(t, repo, "checkout", "-b", "tmp-pr")
	if err := os.WriteFile(filepath.Join(repo, "pr.txt"), []byte("pr 42\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, repo, "add", "pr.txt")
	runGitTest(t, repo, "commit", "-m", "pr 42 commit")
	runGitTest(t, repo, "push", "origin", "HEAD:refs/pull/42/head")
	runGitTest(t, repo, "checkout", "main")
	runGitTest(t, repo, "branch", "-D", "tmp-pr")

	proj, _, err := srv.agent.AddProject("pr-demo", repo)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	client, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "pr-test"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close(ctx)

	var out kongrpc.FSGitCheckoutPROutput
	if _, err := client.Call(ctx, "fs.git.checkout_pr", kongrpc.FSGitCheckoutPRInput{
		Path:           repo,
		PRRef:          "https://github.com/acme/demo/pull/42",
		CreateWorktree: true,
		ProjectID:      proj.ID,
	}, &out); err != nil {
		t.Fatalf("fs.git.checkout_pr: %v", err)
	}
	if out.PRNumber != 42 || out.Branch != "pr/42" || out.WorktreePath == "" {
		t.Fatalf("unexpected checkout_pr output: %+v", out)
	}
	if _, err := os.Stat(filepath.Join(out.WorktreePath, "pr.txt")); err != nil {
		t.Fatalf("expected pr.txt in PR worktree: %v", err)
	}

	// Calling checkout_pr a second time reuses the existing worktree!
	var out2 kongrpc.FSGitCheckoutPROutput
	if _, err := client.Call(ctx, "fs.git.checkout_pr", kongrpc.FSGitCheckoutPRInput{
		Path:           repo,
		PRRef:          "#42",
		CreateWorktree: true,
		ProjectID:      proj.ID,
	}, &out2); err != nil {
		t.Fatalf("second fs.git.checkout_pr: %v", err)
	}
	wantWT, _ := filepath.EvalSymlinks(out.WorktreePath)
	gotWT, _ := filepath.EvalSymlinks(out2.WorktreePath)
	if !out2.Reused || gotWT != wantWT {
		t.Fatalf("expected second checkout_pr to reuse %s, got %+v", wantWT, out2)
	}
}
