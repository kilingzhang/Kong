//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeLaunchWorktreeMgr struct {
	mu           sync.Mutex
	leases       map[string]WorktreeLease
	acquireDelay time.Duration
	released     []string
}

func newFakeLaunchWorktreeMgr() *fakeLaunchWorktreeMgr {
	return &fakeLaunchWorktreeMgr{leases: make(map[string]WorktreeLease)}
}

func (f *fakeLaunchWorktreeMgr) Acquire(ctx context.Context, opts WorktreeAcquireOptions) (WorktreeLease, error) {
	if f.acquireDelay > 0 {
		select {
		case <-time.After(f.acquireDelay):
		case <-ctx.Done():
			return WorktreeLease{}, ctx.Err()
		}
	}
	wtPath := filepath.Join(opts.ProjectRoot, "..", "wt-"+strings.ReplaceAll(opts.Branch, "/", "-"))
	if err := os.MkdirAll(wtPath, 0o755); err != nil {
		return WorktreeLease{}, err
	}
	// Create an actual git worktree when repo is a git repo so branch rename works.
	cmd := exec.CommandContext(ctx, "git", "worktree", "add", "-b", opts.Branch, wtPath, "HEAD")
	cmd.Dir = opts.ProjectRoot
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	_ = os.RemoveAll(wtPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return WorktreeLease{}, errors.New(string(out))
	}
	lease := WorktreeLease{
		ID:          "lease-" + opts.Branch,
		ProjectID:   opts.ProjectID,
		ProjectRoot: opts.ProjectRoot,
		SessionID:   opts.SessionID,
		Origin:      opts.Origin,
		Path:        wtPath,
		Branch:      opts.Branch,
		BaseRef:     opts.BaseRef,
		CreatedAt:   time.Now().UnixMilli(),
	}
	f.mu.Lock()
	f.leases[lease.ID] = lease
	f.mu.Unlock()
	return lease, nil
}

func (f *fakeLaunchWorktreeMgr) Get(id string) (WorktreeLease, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.leases[id]
	return l, ok
}

func (f *fakeLaunchWorktreeMgr) ListByProject(projectID string) []WorktreeLease { return nil }
func (f *fakeLaunchWorktreeMgr) SampleStatuses(ctx context.Context, projectID string) (map[string]WorktreeStatus, error) {
	return nil, nil
}
func (f *fakeLaunchWorktreeMgr) Release(ctx context.Context, leaseID string, force bool) error {
	f.mu.Lock()
	l, ok := f.leases[leaseID]
	delete(f.leases, leaseID)
	f.released = append(f.released, leaseID)
	f.mu.Unlock()
	if ok {
		cmd := exec.CommandContext(ctx, "git", "worktree", "remove", "--force", l.Path)
		cmd.Dir = l.ProjectRoot
		_ = cmd.Run()
		_ = os.RemoveAll(l.Path)
	}
	return nil
}
func (f *fakeLaunchWorktreeMgr) ReclaimOrphans(ctx context.Context, active map[string]bool) ([]string, error) {
	return nil, nil
}

func initLaunchTestRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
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
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "init")
}

func TestAsyncWorktreeLaunchCancelWorkLocallyAndRetry(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	initLaunchTestRepo(t, repo)

	wtMgr := newFakeLaunchWorktreeMgr()
	var dispatchedMu sync.Mutex
	var dispatched []struct {
		sessionID string
		prompt    string
		wtPath    string
	}

	svc, err := New(Options{
		StateDir:  filepath.Join(tmp, "state"),
		Worktrees: wtMgr,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	svc.wt.worktreeTurnDispatcher = func(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) error {
		sess, _, _ := svc.FindSession(sessionID)
		dispatchedMu.Lock()
		dispatched = append(dispatched, struct {
			sessionID string
			prompt    string
			wtPath    string
		}{sessionID: sessionID, prompt: prompt, wtPath: sess.WorktreePath})
		dispatchedMu.Unlock()
		return nil
	}
	svc.wt.worktreeBranchGenerator = func(ctx context.Context, sys, user string) (string, error) {
		return "feat/async-launch-test", nil
	}

	proj, _, err := svc.AddProject("repo", repo)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}

	// 1. Happy path: async worktree launch renames temporary branch and dispatches turn.
	sess, _, err := svc.LaunchSessionWithWorkspace(context.Background(), agentproto.LaunchSessionWithWorkspaceOptions{
		Create: agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     "Async test",
		},
		Strategy: agentproto.WorkspaceStrategy{
			Type:    agentproto.WorkspaceStrategyWorktree,
			BaseRef: "main",
		},
		InitialPrompt: "Build async launch flow",
	})
	if err != nil {
		t.Fatalf("LaunchSessionWithWorkspace: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := svc.WorktreeSetupSnapshot(sess.ID)
		if snap != nil && snap.Phase == agentproto.WorktreeSetupPhaseDone {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	finalSess, _, ok := svc.FindSession(sess.ID)
	if !ok {
		t.Fatalf("session disappeared")
	}
	if finalSess.WorktreePath == "" {
		t.Fatalf("expected session to have WorktreePath bound")
	}
	if finalSess.Branch != "feat/async-launch-test" {
		t.Fatalf("expected renamed branch feat/async-launch-test, got %q", finalSess.Branch)
	}
	dispatchedMu.Lock()
	if len(dispatched) != 1 || dispatched[0].wtPath != finalSess.WorktreePath {
		t.Fatalf("expected 1 dispatched turn in worktree, got %+v", dispatched)
	}
	dispatchedMu.Unlock()

	// 2. Work locally mid-setup: cancels slow worktree acquire and rebinds SAME session_id to local.
	wtMgr.acquireDelay = 500 * time.Millisecond
	sess2, _, err := svc.LaunchSessionWithWorkspace(context.Background(), agentproto.LaunchSessionWithWorkspaceOptions{
		Create: agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     "Work locally test",
		},
		Strategy: agentproto.WorkspaceStrategy{
			Type:    agentproto.WorkspaceStrategyWorktree,
			BaseRef: "main",
		},
		InitialPrompt: "Switch to local quickly",
	})
	if err != nil {
		t.Fatalf("LaunchSessionWithWorkspace 2: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if err := svc.SwitchSetupToLocal(context.Background(), sess2.ID); err != nil {
		t.Fatalf("SwitchSetupToLocal: %v", err)
	}
	s2, _, ok := svc.FindSession(sess2.ID)
	if !ok {
		t.Fatalf("same session_id must remain after SwitchSetupToLocal")
	}
	if s2.WorktreePath != "" || s2.WorktreeLeaseID != "" {
		t.Fatalf("session should be rebound to local, got wt=%q lease=%q", s2.WorktreePath, s2.WorktreeLeaseID)
	}
	dispatchedMu.Lock()
	if len(dispatched) != 2 || dispatched[1].sessionID != sess2.ID || dispatched[1].wtPath != "" {
		t.Fatalf("expected local dispatch on same session_id, got %+v", dispatched)
	}
	dispatchedMu.Unlock()

	// 3. Cancel mid-setup deletes empty session and returns prompt for draft restoration.
	sess3, _, err := svc.LaunchSessionWithWorkspace(context.Background(), agentproto.LaunchSessionWithWorkspaceOptions{
		Create: agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     "Cancel test",
		},
		Strategy: agentproto.WorkspaceStrategy{
			Type:    agentproto.WorkspaceStrategyWorktree,
			BaseRef: "main",
		},
		InitialPrompt: "Restore my draft please",
	})
	if err != nil {
		t.Fatalf("LaunchSessionWithWorkspace 3: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	cancelRes, err := svc.CancelWorktreeSetup(context.Background(), sess3.ID)
	if err != nil || !cancelRes.Cancelled {
		t.Fatalf("CancelWorktreeSetup: got (%+v, %v)", cancelRes, err)
	}
	if cancelRes.RestoredPrompt != "Restore my draft please" {
		t.Fatalf("expected restored prompt, got %q", cancelRes.RestoredPrompt)
	}
	if _, _, stillThere := svc.FindSession(sess3.ID); stillThere {
		t.Fatalf("empty canceled session should be deleted")
	}

	// 4. Sync setup script failure keeps worktree and supports ContinueAfterSetupFailure.
	wtMgr.acquireDelay = 0
	var failOnce atomic.Bool
	failOnce.Store(true)
	failingPTY := &fakeFailingSetupPTY{exitCode: 1}
	svc.SetWorktreeSetupPTY(failingPTY)
	if _, _, err := svc.SetProjectScripts(proj.ID, []agentproto.ProjectScript{{
		ID:                  "setup-1",
		Name:                "Setup Deps",
		Command:             "exit 1",
		RunOnWorktreeCreate: true,
		Async:               false,
	}}); err != nil {
		t.Fatalf("SetProjectScripts: %v", err)
	}

	sess4, _, err := svc.LaunchSessionWithWorkspace(context.Background(), agentproto.LaunchSessionWithWorkspaceOptions{
		Create: agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     "Setup fail test",
		},
		Strategy: agentproto.WorkspaceStrategy{
			Type:    agentproto.WorkspaceStrategyWorktree,
			BaseRef: "main",
			Branch:  "feat/setup-fail",
		},
		InitialPrompt: "Run after setup failure",
	})
	if err != nil {
		t.Fatalf("LaunchSessionWithWorkspace 4: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := svc.WorktreeSetupSnapshot(sess4.ID)
		if snap != nil && snap.Phase == agentproto.WorktreeSetupPhaseFailed {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if snap := svc.WorktreeSetupSnapshot(sess4.ID); snap == nil || snap.Phase != agentproto.WorktreeSetupPhaseFailed {
		t.Fatalf("expected failed setup snapshot, got %+v", snap)
	}
	if err := svc.ContinueAfterSetupFailure(context.Background(), sess4.ID); err != nil {
		t.Fatalf("ContinueAfterSetupFailure: %v", err)
	}
	dispatchedMu.Lock()
	if len(dispatched) != 3 || dispatched[2].sessionID != sess4.ID {
		t.Fatalf("expected turn dispatched after ContinueAfterSetupFailure, got %+v", dispatched)
	}
	dispatchedMu.Unlock()
}

type fakeFailingSetupPTY struct {
	exitCode int
	onOut    func([]byte)
}

func (f *fakeFailingSetupPTY) CreateAndBind(id, sessionID, cwd, title string, env map[string]string, onOutput func([]byte)) error {
	f.onOut = onOutput
	return nil
}

func (f *fakeFailingSetupPTY) Write(id string, data []byte) error {
	if f.onOut != nil {
		go func() {
			token := extractTestSentinelToken(string(data))
			f.onOut([]byte("setup failed detail\r\n"))
			time.Sleep(10 * time.Millisecond)
			f.onOut([]byte(setupCompletionSentinelPrefix + "_" + token + ":1\r\n"))
		}()
	}
	return nil
}

func (f *fakeFailingSetupPTY) Close(id string) {}
