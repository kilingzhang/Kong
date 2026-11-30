//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// The provider can keep working after the stored turn has returned to idle.
// No model process or timer is needed to move between those states in a test.
type worktreeBackgroundDriver struct {
	*scriptedMockDriver
	sessionID string
	state     atomic.Pointer[agentsvc.SessionBackgroundSnapshot]
}

func registerWorktreeBackground(srv *Server, sessionID string) *worktreeBackgroundDriver {
	d := &worktreeBackgroundDriver{scriptedMockDriver: newScriptedMockDriver(agentproto.DriverCodex, nil), sessionID: sessionID}
	srv.agent.RegisterDriver(d)
	return d
}

func (d *worktreeBackgroundDriver) BackgroundStateForSession(id string, _ time.Time) agentsvc.SessionBackgroundSnapshot {
	if st := d.state.Load(); id == d.sessionID && st != nil {
		return *st
	}
	return agentsvc.SessionBackgroundSnapshot{}
}

func (d *worktreeBackgroundDriver) BackgroundStatesBySession() map[string]agentsvc.SessionBackgroundSnapshot {
	if st := d.state.Load(); st != nil {
		return map[string]agentsvc.SessionBackgroundSnapshot{d.sessionID: *st}
	}
	return nil
}

func (d *worktreeBackgroundDriver) HasBackgroundWorkForSession(id string, _ time.Time) bool {
	return id == d.sessionID && d.state.Load() != nil
}

func (d *worktreeBackgroundDriver) ActiveSessions(now time.Time) []string {
	if d.HasBackgroundWorkForSession(d.sessionID, now) {
		return []string{d.sessionID}
	}
	return nil
}

func (*worktreeBackgroundDriver) EnsurePendingWakeupQueueWatcher(string) {}

func checkWorktreeConflict(t *testing.T, method string, err error) {
	t.Helper()
	var apiErr *kongproto.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != kongproto.ErrCodeConflict || apiErr.Status != 409 {
		t.Errorf("%s: want busy conflict (409), got %v", method, err)
	}
}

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

	checkout := kongrpc.FSGitCheckoutInput{Path: repo, Branch: "other-branch"}
	_, err = client.Call(ctx, "fs.git_checkout", checkout, nil)
	checkWorktreeConflict(t, "branch switch during turn", err)

	if _, err := srv.agent.SetSessionStatusForTest(sess.ID, "idle"); err != nil {
		t.Fatal(err)
	}
	driver := registerWorktreeBackground(srv, sess.ID)
	wt := filepath.Join(t.TempDir(), "linked")
	runGitTest(t, repo, "worktree", "add", "-b", "linked", wt, "main")
	rebind := map[string]string{"session_id": sess.ID, "worktree_path": wt, "branch": "linked"}
	for _, tc := range []struct {
		name  string
		state agentsvc.SessionBackgroundSnapshot
	}{
		{"background task", agentsvc.SessionBackgroundSnapshot{Count: 1}},
		{"pending wakeup", agentsvc.SessionBackgroundSnapshot{WakeupPending: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			driver.state.Store(&tc.state)
			if indexed, ok := srv.findActiveSession(sess.ID); !ok || !indexed.HasActiveWork() {
				t.Fatalf("sidebar index does not show the session as busy")
			}
			_, err := client.Call(ctx, "fs.git_checkout", checkout, nil)
			checkWorktreeConflict(t, "branch switch", err)
			_, err = client.Call(ctx, "agent.worktree.rebind", rebind, nil)
			checkWorktreeConflict(t, "session rebind", err)
		})
	}
	if busy, ok := srv.agent.HasActiveTurnInCheckout(wt); ok {
		t.Errorf("a different checkout is blocked by %s", busy.ID)
	}

	driver.state.Store(nil)
	if indexed, ok := srv.findActiveSession(sess.ID); !ok || indexed.HasActiveWork() {
		t.Fatal("sidebar index does not show the session as idle after the wakeup cleared")
	}
	var coOut kongrpc.FSGitCheckoutOutput
	if _, err := client.Call(ctx, "fs.git_checkout", checkout, &coOut); err != nil || coOut.Branch != checkout.Branch {
		t.Fatalf("branch switch after wakeup cleared: branch=%q, err=%v", coOut.Branch, err)
	}
	if _, err := client.Call(ctx, "agent.worktree.rebind", rebind, nil); err != nil {
		t.Fatalf("rebind after wakeup cleared: %v", err)
	}
	if updated, _, ok := srv.agent.FindSession(sess.ID); !ok || updated.WorktreePath != wt {
		t.Errorf("session was not rebound to %s: %q", wt, updated.WorktreePath)
	}
}

// A plain commit leaves the checkout in place, while a feature-branch commit switches it.
// Only the branch switch has to wait for work that is still using the checkout.
func TestFeatureBranchCommitHonorsBusyCheckout(t *testing.T) {
	srv, cfg := startWorktreeTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	repo := initTestGitRepo(t)
	proj, _, err := srv.agent.AddProject("feature-commit", repo)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "Busy Session"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	driver := registerWorktreeBackground(srv, sess.ID)
	driver.state.Store(&agentsvc.SessionBackgroundSnapshot{WakeupPending: true})

	client, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "feature-branch-test"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close(ctx)

	if err := os.WriteFile(filepath.Join(repo, "plain.txt"), []byte("plain\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var plain kongrpc.FSGitActionOutput
	if _, err := client.Call(ctx, "fs.git_action", kongrpc.FSGitActionInput{
		Path: repo, Action: "commit", Message: "chore: plain commit", StageAll: true,
	}, &plain); err != nil || plain.CommitSHA == "" {
		t.Fatalf("plain commit should stay available while the checkout is busy: out=%+v err=%v", plain, err)
	}
	if branch := runGitTest(t, repo, "branch", "--show-current"); branch != "main" {
		t.Fatalf("plain commit changed the branch to %q", branch)
	}

	if err := os.WriteFile(filepath.Join(repo, "feature.txt"), []byte("feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = client.Call(ctx, "fs.git_action", kongrpc.FSGitActionInput{
		Path: repo, Action: "commit", Message: "feat: switch branch", StageAll: true, FeatureBranch: true,
	}, nil)
	checkWorktreeConflict(t, "feature-branch commit during background work", err)
	if branch := runGitTest(t, repo, "branch", "--show-current"); branch != "main" {
		t.Fatalf("blocked feature-branch commit still switched to %q", branch)
	}

	driver.state.Store(nil)
	var feature kongrpc.FSGitActionOutput
	if _, err := client.Call(ctx, "fs.git_action", kongrpc.FSGitActionInput{
		Path: repo, Action: "commit", Message: "feat: switch branch", StageAll: true, FeatureBranch: true,
	}, &feature); err != nil || feature.Branch == "" || feature.Branch == "main" {
		t.Fatalf("feature-branch commit after work cleared: out=%+v err=%v", feature, err)
	}
	if branch := runGitTest(t, repo, "branch", "--show-current"); branch != feature.Branch {
		t.Fatalf("expected checkout on %q, got %q", feature.Branch, branch)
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

	sess, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID})
	if err != nil {
		t.Fatal(err)
	}
	settings := srv.agent.WorktreeSettings()
	settings.WorktreesDirectory = t.TempDir()
	settings.Cleanup.WorktreeOnMerge = true
	if _, err := srv.agent.UpdateWorktreeSettings(settings); err != nil {
		t.Fatal(err)
	}
	driver := registerWorktreeBackground(srv, sess.ID)
	in := kongrpc.FSGitCheckoutPRInput{
		Path:           repo,
		PRRef:          "https://github.com/acme/demo/pull/42",
		CreateWorktree: true,
		ProjectID:      proj.ID,
		SessionID:      sess.ID,
	}
	// The destination does not exist yet. Only the source session can block the move.
	driver.state.Store(&agentsvc.SessionBackgroundSnapshot{WakeupPending: true})
	_, err = client.Call(ctx, "fs.git.checkout_pr", in, nil)
	checkWorktreeConflict(t, "move session to PR worktree", err)
	driver.state.Store(nil)
	var out kongrpc.FSGitCheckoutPROutput
	if _, err := client.Call(ctx, "fs.git.checkout_pr", in, &out); err != nil {
		t.Fatalf("fs.git.checkout_pr: %v", err)
	}
	if out.PRNumber != 42 || out.Branch != "pr/42" || out.WorktreePath == "" {
		t.Fatalf("unexpected checkout_pr output: %+v", out)
	}
	if _, err := os.Stat(filepath.Join(out.WorktreePath, "pr.txt")); err != nil {
		t.Fatalf("expected pr.txt in PR worktree: %v", err)
	}

	// A request without a session ID still has to protect the existing destination.
	in.SessionID, in.PRRef = "", "#42"
	driver.state.Store(&agentsvc.SessionBackgroundSnapshot{Count: 1})
	_, err = client.Call(ctx, "fs.git.checkout_pr", in, nil)
	checkWorktreeConflict(t, "reuse occupied PR worktree", err)
	driver.state.Store(nil)
	var out2 kongrpc.FSGitCheckoutPROutput
	if _, err := client.Call(ctx, "fs.git.checkout_pr", in, &out2); err != nil {
		t.Fatalf("second fs.git.checkout_pr: %v", err)
	}
	wantWT, _ := filepath.EvalSymlinks(out.WorktreePath)
	gotWT, _ := filepath.EvalSymlinks(out2.WorktreePath)
	if !out2.Reused || gotWT != wantWT {
		t.Fatalf("expected second checkout_pr to reuse %s, got %+v", wantWT, out2)
	}

	// CreateWorktree=false still reuses the existing PR worktree, so the busy guard
	// has to cover that worktree rather than the idle directory the caller passed in.
	direct := in
	direct.CreateWorktree = false
	driver.state.Store(&agentsvc.SessionBackgroundSnapshot{Count: 1})
	_, err = client.Call(ctx, "fs.git.checkout_pr", direct, nil)
	checkWorktreeConflict(t, "direct PR checkout over a busy worktree", err)
	driver.state.Store(nil)

	cleanup := agentsvc.NewWorktreeCleanupService(srv.agent)
	driver.state.Store(&agentsvc.SessionBackgroundSnapshot{WakeupPending: true})
	if report := cleanup.OnPRMerged(ctx, proj.ID, out.Branch); len(report.Kept) != 1 || report.Kept[0].Path != out.WorktreePath || len(report.Removed) != 0 {
		t.Fatalf("merge cleanup did not keep the busy worktree: %+v", report)
	}
	if _, err := os.Stat(filepath.Join(out.WorktreePath, "pr.txt")); err != nil {
		t.Fatalf("busy worktree lost its files: %v", err)
	}
	driver.state.Store(nil)
	if report := cleanup.OnPRMerged(ctx, proj.ID, out.Branch); len(report.Removed) != 1 || report.Removed[0].Path != out.WorktreePath {
		t.Fatalf("merge cleanup did not remove the idle worktree: %+v", report)
	}
	if _, err := os.Stat(out.WorktreePath); !os.IsNotExist(err) {
		t.Errorf("idle worktree still exists after merge cleanup: %v", err)
	}
}
