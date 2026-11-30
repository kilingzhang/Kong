//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWorktreeCleanupActualOccupants(t *testing.T) {
	for _, kind := range []string{"subdirectory project", "lease-only", "hidden child", "archived hidden child"} {
		t.Run(kind, func(t *testing.T) {
			root, linked := checkoutTestRepo(t)
			service := newCheckoutTestService(t)
			owner, project := checkoutTestSession(t, service, root)
			owner = checkoutTestWorkspace(t, service, owner.ID, linked)
			manager := &checkoutTestManager{leases: map[string]WorktreeLease{"lease": {ID: "lease", ProjectID: project.ID, Path: linked}}}
			service.SetWorktrees(manager)
			subdirectory := filepath.Join(linked, "src")
			if err := os.MkdirAll(subdirectory, 0o755); err != nil {
				t.Fatal(err)
			}
			other, _ := checkoutTestSession(t, service, subdirectory)
			if kind == "lease-only" {
				other, _ = checkoutTestSession(t, service, root)
				leaseID := "lease"
				if _, _, err := service.UpdateSessionWorkspace(other.ID, agentproto.SessionWorkspacePatch{WorktreeLeaseID: &leaseID}); err != nil {
					t.Fatal(err)
				}
			}
			now := int64(1)
			if _, _, err := service.store.UpdateSession(owner.ID, func(session *agentproto.Session) { session.ArchivedAt = &now; session.Status = "archived" }); err != nil {
				t.Fatal(err)
			}
			if kind == "hidden child" || kind == "archived hidden child" {
				if _, _, err := service.store.UpdateSession(other.ID, func(session *agentproto.Session) {
					session.Lineage = agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: "another-owner"}
					if kind == "archived hidden child" {
						session.ArchivedAt = &now
						session.Status = "archived"
					}
				}); err != nil {
					t.Fatal(err)
				}
			}
			cleanup := NewWorktreeCleanupService(service)
			if ids := cleanup.OccupantSessionIDs(linked, true); !slices.Contains(ids, other.ID) {
				t.Fatalf("missing actual occupant %s in %v", other.ID, ids)
			}
			report := cleanup.OnSessionArchived(context.Background(), owner)
			if kind == "archived hidden child" {
				if len(manager.releases) != 1 || len(report.Removed) != 1 {
					t.Fatalf("archived occupant must not block archive cleanup: %+v", report)
				}
				manager.releases = nil
			} else if len(report.Kept) != 1 || len(manager.releases) != 0 {
				t.Fatalf("archive cleanup ignored occupant: %+v", report)
			}
			if _, _, err := service.store.DeleteSession(owner.ID); err != nil {
				t.Fatal(err)
			}
			report = cleanup.OnSessionDeleted(context.Background(), owner)
			if len(report.Kept) != 1 || len(manager.releases) != 0 {
				t.Fatalf("delete cleanup ignored occupant: %+v", report)
			}
			for _, session := range agentproto.CloneSessions(service.store.sessions) {
				if _, _, err := service.store.DeleteSession(session.ID); err != nil {
					t.Fatal(err)
				}
			}
			report = cleanup.OnSessionDeleted(context.Background(), owner)
			if len(report.Removed) != 1 || len(manager.releases) != 1 {
				t.Fatalf("removed children must not block cleanup: %+v", report)
			}
		})
	}
}

func TestWorktreeRemovalBusyAndIdle(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(map[bool]string{false: "normal", true: "force"}[force], func(t *testing.T) {
			root, linked := checkoutTestRepo(t)
			service := newCheckoutTestService(t)
			session, _ := checkoutTestSession(t, service, root)
			checkoutTestWorkspace(t, service, session.ID, linked)
			if _, err := service.SetSessionStatusForTest(session.ID, "running"); err != nil {
				t.Fatal(err)
			}
			cleanup := NewWorktreeCleanupService(service)
			if err := cleanup.RemoveWorktree(context.Background(), linked, root, force); err == nil {
				t.Fatal("busy worktree removal succeeded")
			}
			if _, err := os.Stat(linked); err != nil {
				t.Fatal(err)
			}
			if _, err := service.SetSessionStatusForTest(session.ID, "idle"); err != nil {
				t.Fatal(err)
			}
			if err := cleanup.RemoveWorktree(context.Background(), linked, root, force); err != nil {
				t.Fatalf("idle clean removal: %v", err)
			}
			if _, err := os.Stat(linked); !os.IsNotExist(err) {
				t.Fatalf("removed worktree still exists: %v", err)
			}
		})
	}
}

func TestWorktreeRemovalDirtyAndGitFailure(t *testing.T) {
	root, linked := checkoutTestRepo(t)
	service := newCheckoutTestService(t)
	cleanup := NewWorktreeCleanupService(service)
	if err := os.WriteFile(filepath.Join(linked, "notes.txt"), []byte("local changes"), 0o644); err != nil {
		t.Fatal(err)
	}
	checkoutTestGit(t, linked, "config", "status.showUntrackedFiles", "no")
	if err := cleanup.RemoveWorktree(context.Background(), linked, root, false); err == nil {
		t.Fatal("non-force removal ignored untracked files")
	}
	if err := cleanup.RemoveWorktree(context.Background(), linked, root, true); err != nil {
		t.Fatalf("force removal of legitimate dirty worktree: %v", err)
	}
	ordinary := t.TempDir()
	if err := cleanup.RemoveWorktree(context.Background(), ordinary, root, true); err == nil {
		t.Fatal("Git failure was reported as successful removal")
	}
	if _, err := os.Stat(ordinary); err != nil {
		t.Fatalf("non-worktree directory was removed: %v", err)
	}
}

func TestWorktreeRemovalManagerGuardAndFailure(t *testing.T) {
	root, linked := checkoutTestRepo(t)
	service := newCheckoutTestService(t)
	session, project := checkoutTestSession(t, service, root)
	lease := WorktreeLease{ID: "lease", ProjectID: project.ID, Path: linked}
	manager := &checkoutTestManager{leases: map[string]WorktreeLease{lease.ID: lease}, err: errors.New("release refused")}
	service.SetWorktrees(manager)
	if _, _, err := service.UpdateSessionWorkspace(session.ID, agentproto.SessionWorkspacePatch{WorktreeLeaseID: &lease.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetSessionStatusForTest(session.ID, "running"); err != nil {
		t.Fatal(err)
	}
	cleanup := NewWorktreeCleanupService(service)
	if err := cleanup.RemoveWorktree(context.Background(), linked, root, true); err == nil || len(manager.releases) != 0 {
		t.Fatalf("busy guard did not precede manager release: %v, %v", err, manager.releases)
	}
	if _, err := service.SetSessionStatusForTest(session.ID, "idle"); err != nil {
		t.Fatal(err)
	}
	if err := cleanup.RemoveWorktree(context.Background(), linked, root, true); !errors.Is(err, manager.err) {
		t.Fatalf("manager failure was not preserved: %v", err)
	}
	if _, err := os.Stat(linked); err != nil {
		t.Fatalf("release failure fell through to deletion: %v", err)
	}
}
