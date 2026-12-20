//go:build !ios && !android

package agentsvc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// A worktree Kong released when it stopped comes back before Kong wakes its
// session, as it does before a person's turn: a room member keeps its copy
// across a restart.
func TestWakingASessionBringsBackItsReleasedWorktree(t *testing.T) {
	root, _ := checkoutTestRepo(t)
	copyPath := filepath.Join(t.TempDir(), "copy")
	checkoutTestGit(t, root, "worktree", "add", "-b", "kong/room-1-m1", copyPath, "HEAD")
	service := newCheckoutTestService(t)
	session, _ := checkoutTestSession(t, service, root)
	branch := "kong/room-1-m1"
	if _, _, err := service.UpdateSessionWorkspace(session.ID, agentproto.SessionWorkspacePatch{WorktreePath: &copyPath, Branch: &branch}); err != nil {
		t.Fatal(err)
	}
	checkoutTestGit(t, root, "worktree", "remove", copyPath)

	// What the turn itself does is not this test's concern.
	_ = service.WakeSession(context.Background(), session.ID, "Go on with the room", nil, nil)

	if _, err := os.Stat(filepath.Join(copyPath, ".git")); err != nil {
		t.Fatalf("the worktree is back before the turn: %v", err)
	}
	head, err := os.ReadFile(filepath.Join(root, ".git", "worktrees", "copy", "HEAD"))
	if err != nil || !strings.Contains(string(head), "refs/heads/kong/room-1-m1") {
		t.Fatalf("it is back on its own branch: %q %v", head, err)
	}
}
