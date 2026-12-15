//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

type checkoutTestManager struct {
	leases   map[string]WorktreeLease
	releases []string
	err      error
}

func (manager *checkoutTestManager) SampleStatuses(context.Context, string) (map[string]WorktreeStatus, error) {
	return nil, nil
}

func (manager *checkoutTestManager) ReclaimOrphans(context.Context, map[string]bool) ([]string, error) {
	return nil, nil
}

func (manager *checkoutTestManager) Acquire(context.Context, WorktreeAcquireOptions) (WorktreeLease, error) {
	return manager.leases["lease"], manager.err
}

func (manager *checkoutTestManager) WorktreeSettingsSnapshot() agentproto.WorktreeSettings {
	return agentproto.DefaultWorktreeSettings()
}

func (manager *checkoutTestManager) UpdateWorktreeSettingsSnapshot(settings agentproto.WorktreeSettings) (agentproto.WorktreeSettings, error) {
	return settings, nil
}

func (manager *checkoutTestManager) Get(leaseID string) (WorktreeLease, bool) {
	lease, ok := manager.leases[leaseID]
	return lease, ok
}

func (manager *checkoutTestManager) ListByProject(projectID string) []WorktreeLease {
	var leases []WorktreeLease
	for _, lease := range manager.leases {
		if lease.ProjectID == projectID {
			leases = append(leases, lease)
		}
	}
	return leases
}

func (manager *checkoutTestManager) Release(_ context.Context, leaseID string, _ bool) error {
	manager.releases = append(manager.releases, leaseID)
	return manager.err
}

func (manager *checkoutTestManager) ResolveWorktreeSettingsForProject(string) agentproto.ResolvedWorktreeSettings {
	return agentproto.ResolvedWorktreeSettings{Cleanup: agentproto.WorktreeCleanupRules{WorktreeOnDelete: true}}
}

func newCheckoutTestService(t *testing.T) *Service {
	t.Helper()
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(name, "")
	}
	service, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	service.SetAttachedWorkspaceHooks(AttachedWorkspaceHooks{
		AttachLease: func(_ context.Context, sessionID, runtimeMode, _, _ string, _ []kongproto.ExtraRoot) (*kongproto.WorkspaceAttachment, error) {
			return &kongproto.WorkspaceAttachment{AttachmentID: "att-" + sessionID, SessionID: sessionID, RuntimeMode: runtimeMode}, nil
		},
	})
	return service
}

func checkoutTestGit(t *testing.T, directory string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false"}, args...)...)
	command.Dir = directory
	command.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func checkoutTestRepo(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	checkoutTestGit(t, root, "init", "--initial-branch=main")
	checkoutTestGit(t, root, "-c", "user.name=Offline Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "Initial")
	linked := filepath.Join(t.TempDir(), "linked")
	checkoutTestGit(t, root, "worktree", "add", "--detach", linked, "HEAD")
	return root, linked
}

func checkoutTestSession(t *testing.T, service *Service, root string) (agentproto.Session, agentproto.Project) {
	t.Helper()
	project, _, _, err := service.store.AddProject("", root)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := service.store.CreateSession(project.ID, "", "fake-model", "medium")
	if err != nil {
		t.Fatal(err)
	}
	return session, project
}

func checkoutTestWorkspace(t *testing.T, service *Service, sessionID, path string) agentproto.Session {
	t.Helper()
	session, _, err := service.UpdateSessionWorkspace(sessionID, agentproto.SessionWorkspacePatch{WorktreePath: &path})
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func checkoutTestBusy(t *testing.T, service *Service, root string, want bool) {
	t.Helper()
	if occupant, busy := service.HasActiveTurnInCheckout(root); busy != want {
		t.Fatalf("checkout %s busy=%v, want %v (occupant %s)", root, busy, want, occupant.ID)
	}
}

func TestCheckoutOwnershipLeaseOnly(t *testing.T) {
	root, linked := checkoutTestRepo(t)
	for _, origin := range []string{"scheduled", "swarm"} {
		t.Run(origin, func(t *testing.T) {
			service := newCheckoutTestService(t)
			session, project := checkoutTestSession(t, service, root)
			lease := WorktreeLease{ID: "lease", ProjectID: project.ID, Path: linked, Origin: origin}
			service.SetWorktrees(&checkoutTestManager{leases: map[string]WorktreeLease{lease.ID: lease}})
			if _, _, err := service.UpdateSessionWorkspace(session.ID, agentproto.SessionWorkspacePatch{WorktreeLeaseID: &lease.ID}); err != nil {
				t.Fatal(err)
			}
			if _, err := service.SetSessionStatusForTest(session.ID, "running"); err != nil {
				t.Fatal(err)
			}
			checkoutTestBusy(t, service, linked, true)
			checkoutTestBusy(t, service, root, false)
		})
	}
}

func TestCheckoutOwnershipActiveHandoff(t *testing.T) {
	root, linked := checkoutTestRepo(t)
	service := newCheckoutTestService(t)
	session, project := checkoutTestSession(t, service, root)
	service.SetWorktrees(&checkoutTestManager{leases: map[string]WorktreeLease{"lease": {ID: "lease", ProjectID: project.ID, Path: linked}}})
	provider := &fakeUnifiedSession{driver: &fakeUnifiedDriver{driverName: agentproto.DriverCodex}, cfg: ProviderSessionConfig{Cwd: root}, alive: true}
	service.providers.providerSessions[session.ID] = &managedProviderSession{ps: provider, cwd: root}
	if _, err := service.SetSessionStatusForTest(session.ID, "running"); err != nil {
		t.Fatal(err)
	}
	result, err := service.HandleWorktreeHandoffMCP(context.Background(), session.ID, json.RawMessage(`{"branch":"offline-handoff","run_setup_script":false}`))
	if err != nil {
		t.Fatal(err)
	}
	var handoff WorktreeMCPHandoffResult
	if err := json.Unmarshal(result, &handoff); err != nil || handoff.ContinuationScheduled {
		t.Fatalf("handoff without continuation: %s, %v", result, err)
	}
	checkoutTestBusy(t, service, root, true)
	checkoutTestBusy(t, service, linked, false)
	if _, err := service.SetSessionStatusForTest(session.ID, "idle"); err != nil {
		t.Fatal(err)
	}
	checkoutTestBusy(t, service, root, false)
	other, _ := checkoutTestSession(t, service, root)
	if _, err := service.SetSessionStatusForTest(other.ID, "running"); err != nil {
		t.Fatal(err)
	}
	checkoutTestBusy(t, service, root, true)
	if ids := NewWorktreeCleanupService(service).OccupantSessionIDs(linked, true); !slices.Contains(ids, session.ID) {
		t.Fatalf("completed handoff has no destination occupant: %v", ids)
	}
}

func TestCheckoutOwnershipNestedIndependent(t *testing.T) {
	root, linked := checkoutTestRepo(t)
	nested := filepath.Join(linked, "independent")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	checkoutTestGit(t, nested, "init", "--initial-branch=main")
	service := newCheckoutTestService(t)
	session, _ := checkoutTestSession(t, service, nested)
	if _, err := service.SetSessionStatusForTest(session.ID, "running"); err != nil {
		t.Fatal(err)
	}
	checkoutTestBusy(t, service, nested, true)
	checkoutTestBusy(t, service, linked, false)
	checkoutTestBusy(t, service, root, false)
	checkoutTestWorkspace(t, service, session.ID, linked)
	checkoutTestBusy(t, service, linked, true)
	checkoutTestBusy(t, service, nested, false)
}

func TestWorkspaceUpdateLeaseCoherence(t *testing.T) {
	root, linked := checkoutTestRepo(t)
	for _, test := range []struct {
		name         string
		initialPath  string
		destination  string
		newLease     *string
		wantLease    string
		wantTaskRoot string
	}{
		{name: "same explicit checkout", initialPath: linked, destination: linked, wantLease: "lease", wantTaskRoot: "task"},
		{name: "same lease-only checkout", destination: linked, wantLease: "lease", wantTaskRoot: "task"},
		{name: "rebind", initialPath: linked, destination: root},
		{name: "lease-only rebind", destination: root},
		{name: "clear path", initialPath: linked},
		{name: "new lease", initialPath: linked, destination: root, newLease: new(string), wantLease: "replacement"},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := newCheckoutTestService(t)
			session, project := checkoutTestSession(t, service, root)
			manager := &checkoutTestManager{leases: map[string]WorktreeLease{"lease": {ID: "lease", ProjectID: project.ID, Path: linked}}}
			service.SetWorktrees(manager)
			leaseID, taskRoot := "lease", "task"
			if _, _, err := service.UpdateSessionWorkspace(session.ID, agentproto.SessionWorkspacePatch{WorktreePath: &test.initialPath, WorktreeLeaseID: &leaseID, TaskFolderRoot: &taskRoot}); err != nil {
				t.Fatal(err)
			}
			if test.newLease != nil {
				*test.newLease = "replacement"
				manager.leases[*test.newLease] = WorktreeLease{ID: *test.newLease, Path: root}
			}
			updated, _, err := service.UpdateSessionWorkspace(session.ID, agentproto.SessionWorkspacePatch{WorktreePath: &test.destination, WorktreeLeaseID: test.newLease})
			if err != nil {
				t.Fatal(err)
			}
			if updated.WorktreeLeaseID != test.wantLease || updated.TaskFolderRoot != test.wantTaskRoot {
				t.Fatalf("workspace coherence: lease=%q task=%q", updated.WorktreeLeaseID, updated.TaskFolderRoot)
			}
			if len(manager.releases) != 0 {
				t.Fatalf("rebind released shared checkout: %v", manager.releases)
			}
			branch := "new-branch"
			if _, _, err := service.UpdateSessionWorkspace(session.ID, agentproto.SessionWorkspacePatch{Branch: &branch}); err != nil {
				t.Fatal(err)
			}
			stale := "stale"
			if _, _, err := service.UpdateSessionWorkspace(session.ID, agentproto.SessionWorkspacePatch{WorktreePath: &linked, ExpectedWorktreePath: &stale}); !errors.Is(err, ErrWorkspaceConflict) {
				t.Fatalf("stale rebind: %v", err)
			}
			stored, _, ok := service.store.FindSession(session.ID)
			if !ok || stored.WorktreeLeaseID != test.wantLease || stored.Branch != branch {
				t.Fatalf("stored workspace changed unexpectedly: %+v", stored)
			}
		})
	}
}

func TestWorkspaceRebindNextTurnCwd(t *testing.T) {
	root, linked := checkoutTestRepo(t)
	service := newCheckoutTestService(t)
	driver := &fakeUnifiedDriver{driverName: agentproto.DriverCodex}
	service.RegisterDriver(driver)
	session, project := checkoutTestSession(t, service, root)
	lease := WorktreeLease{ID: "lease", ProjectID: project.ID, Path: linked}
	service.SetWorktrees(&checkoutTestManager{leases: map[string]WorktreeLease{lease.ID: lease}})
	if _, _, err := service.UpdateSessionWorkspace(session.ID, agentproto.SessionWorkspacePatch{WorktreePath: &linked, WorktreeLeaseID: &lease.ID}); err != nil {
		t.Fatal(err)
	}
	start := func(want string) {
		t.Helper()
		if _, _, err := service.StartTurnWithOptions(context.Background(), session.ID, "offline turn", agentproto.TurnOptions{}); err != nil {
			t.Fatal(err)
		}
		service.providers.providerMu.Lock()
		provider := service.providers.providerSessions[session.ID]
		service.providers.providerMu.Unlock()
		if provider == nil || normalizeWorktreePathKey(provider.ps.Cwd()) != normalizeWorktreePathKey(want) {
			t.Fatalf("next turn did not use checkout %s", want)
		}
		waitForSessionIdle(t, service, session.ID)
	}
	start(linked)
	checkoutTestWorkspace(t, service, session.ID, root)
	start(root)
}
