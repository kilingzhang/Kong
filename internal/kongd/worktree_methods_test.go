//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

func startWorktreeTestServer(t *testing.T) (*Server, Config) {
	t.Helper()
	stateDir, err := os.MkdirTemp("/tmp", "kwt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stateDir) })
	resolved, err := ResolveConfig(Config{
		StateDir:       stateDir,
		AllowAnonymous: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	doneCh := make(chan struct{})
	go func() {
		errCh <- srv.Run(ctx)
		close(doneCh)
	}()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		pCtx, pCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		st, pErr := ProbeStatus(pCtx, resolved.SocketPath)
		pCancel()
		if pErr == nil && st.Running {
			t.Cleanup(func() {
				cancel()
				select {
				case <-doneCh:
				case <-time.After(5 * time.Second):
				}
			})
			return srv, resolved
		}
		select {
		case runErr := <-errCh:
			cancel()
			t.Fatalf("server exited early: %v", runErr)
		default:
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancel()
	t.Fatal("worktree test server did not become ready")
	return nil, Config{}
}

func initTestGitRepo(t *testing.T) string {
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

func TestKongdWorktreeSetupAndSettingsRPCs(t *testing.T) {
	_, cfg := startWorktreeTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var (
		evMu          sync.Mutex
		setupEvents   []agentsvc.WorktreeSetupSnapshot
		settingsCount int
	)
	client, _, err := Connect(ctx, ClientOptions{
		Config:      cfg,
		ClientLabel: "worktree-test-client",
		OnEvent: func(ev SequencedEvent) {
			evMu.Lock()
			defer evMu.Unlock()
			switch ev.Type {
			case "worktree_setup_changed":
				var payload struct {
					SessionID string                          `json:"session_id"`
					Snapshot  *agentsvc.WorktreeSetupSnapshot `json:"snapshot"`
				}
				if json.Unmarshal(ev.Data, &payload) == nil && payload.Snapshot != nil {
					setupEvents = append(setupEvents, *payload.Snapshot)
				}
			case "worktree_settings_changed":
				settingsCount++
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close(ctx)

	// 1. worktree.settings.get returns defaults.
	var gotSettings agentsvc.WorktreeSettings
	if _, err := client.Call(ctx, "worktree.settings.get", nil, &gotSettings); err != nil {
		t.Fatalf("worktree.settings.get: %v", err)
	}
	if gotSettings.BranchNamingMode != agentsvc.BranchNamingSemantic {
		t.Fatalf("default BranchNamingMode=%q, want semantic", gotSettings.BranchNamingMode)
	}

	// 2. worktree.settings.update persists, returns updated settings, and broadcasts.
	gotSettings.BranchNamingMode = agentsvc.BranchNamingStatic
	gotSettings.BranchNamePrefix = "dev/"
	var updated agentsvc.WorktreeSettings
	if _, err := client.Call(ctx, "worktree.settings.update", map[string]any{
		"settings": gotSettings,
	}, &updated); err != nil {
		t.Fatalf("worktree.settings.update: %v", err)
	}
	if updated.BranchNamingMode != agentsvc.BranchNamingStatic || updated.BranchNamePrefix != "dev/" {
		t.Fatalf("unexpected updated settings: %+v", updated)
	}
	waitCond(t, 3*time.Second, "worktree_settings_changed broadcast", func() bool {
		evMu.Lock()
		defer evMu.Unlock()
		return settingsCount > 0
	})

	// 3. agent.worktree.setup.get returns null snapshot when no setup is active.
	var snapResp struct {
		Snapshot *agentsvc.WorktreeSetupSnapshot `json:"snapshot"`
	}
	if _, err := client.Call(ctx, "agent.worktree.setup.get", map[string]any{
		"session_id": "nonexistent",
	}, &snapResp); err != nil {
		t.Fatalf("agent.worktree.setup.get: %v", err)
	}
	if snapResp.Snapshot != nil {
		t.Fatalf("expected nil snapshot for nonexistent session, got %+v", snapResp.Snapshot)
	}

	// 4. agent.session.create with workspace_strategy=worktree creates session immediately and streams setup events.
	repoDir := initTestGitRepo(t)
	var addProjResp struct {
		Project agentsvc.Project `json:"project"`
	}
	if _, err := client.Call(ctx, "agent.project.add", map[string]any{
		"name":      "wt-demo",
		"root_path": repoDir,
	}, &addProjResp); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var createResp struct {
		Session       agentsvc.Session                `json:"session"`
		SetupSnapshot *agentsvc.WorktreeSetupSnapshot `json:"setup_snapshot"`
	}
	if _, err := client.Call(ctx, "agent.session.create", map[string]any{
		"project_id": addProjResp.Project.ID,
		"title":      "WT RPC Test",
		"attach":     true,
		"workspace_strategy": agentsvc.WorkspaceStrategy{
			Type:    agentsvc.WorkspaceStrategyWorktree,
			BaseRef: "main",
			Branch:  "feat/rpc-test",
		},
	}, &createResp); err != nil {
		t.Fatalf("agent.session.create with worktree strategy: %v", err)
	}
	if createResp.Session.ID == "" {
		t.Fatalf("expected non-empty session ID")
	}

	// Wait until setup finishes (no initial prompt -> finishes right after checkout).
	var doneWTPath string
	waitCond(t, 8*time.Second, "worktree setup done event", func() bool {
		evMu.Lock()
		defer evMu.Unlock()
		for _, snap := range setupEvents {
			if snap.SessionID == createResp.Session.ID && snap.Phase == agentsvc.WorktreeSetupPhaseDone {
				doneWTPath = snap.WorktreePath
				return true
			}
		}
		return false
	})

	// 5. agent.worktree.occupants & worktree.cleanup.run RPCs
	var occResp struct {
		SessionIDs []string `json:"session_ids"`
		Count      int      `json:"count"`
	}
	if _, err := client.Call(ctx, "agent.worktree.occupants", map[string]any{
		"worktree_path":     doneWTPath,
		"exclude_sidechats": true,
	}, &occResp); err != nil {
		t.Fatalf("agent.worktree.occupants: %v", err)
	}
	if occResp.Count != 1 {
		t.Fatalf("expected 1 occupant for %s, got %+v", doneWTPath, occResp)
	}

	var cleanReport agentsvc.WorktreeCleanupReport
	if _, err := client.Call(ctx, "worktree.cleanup.run", map[string]any{
		"dry_run": true,
	}, &cleanReport); err != nil {
		t.Fatalf("worktree.cleanup.run: %v", err)
	}
}

func TestSchedulingRuntimeReclaimSkipsSessionWorktrees(t *testing.T) {
	srv, _ := startWorktreeTestServer(t)
	ctx := context.Background()
	repo := initTestGitRepo(t)

	proj, _, err := srv.agent.AddProject("reclaim-safe", repo)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	// Acquire a session-origin worktree lease.
	lease, err := srv.agent.Worktrees().Acquire(ctx, agentsvc.WorktreeAcquireOptions{
		ProjectID:         proj.ID,
		ProjectRoot:       repo,
		SessionID:         "sess-archived-1",
		Origin:            agentsvc.WorktreeOriginSession,
		Branch:            "feat/keep-me",
		BaseRef:           "main",
		UseBranchHashPath: true,
	})
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	// Run ReclaimOrphans with an EMPTY activeLeaseIDs map (simulating archived session on restart).
	reclaimed, err := srv.agent.Worktrees().ReclaimOrphans(ctx, map[string]bool{})
	if err != nil {
		t.Fatalf("ReclaimOrphans: %v", err)
	}
	for _, id := range reclaimed {
		if id == lease.ID {
			t.Fatalf("ReclaimOrphans MUST NEVER reclaim Origin=session lease %s", lease.ID)
		}
	}
	if _, err := os.Stat(lease.Path); err != nil {
		t.Fatalf("expected Origin=session worktree preserved after startup ReclaimOrphans: %v", err)
	}
}
