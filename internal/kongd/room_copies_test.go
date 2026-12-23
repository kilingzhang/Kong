//go:build !ios && !android

package kongd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/worktree"
)

// TestAHivesChatGoesBackToItsCheckout is docs/specs/hive.md 4.8 with a real
// repository: a chat leaves its copy when its hive ends, for the project's
// folder or the worktree it worked in before.
func TestAHivesChatGoesBackToItsCheckout(t *testing.T) {
	codexDrv := newScriptedMockDriver(agentproto.DriverCodex, func(_ context.Context, ps *scriptedMockSession, _ agentsvc.ProviderTurnRequest, turnID string) {
		ps.CompleteTurn(turnID, "completed", "PASS", "")
	})
	mgr, err := worktree.NewManager(worktree.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	srv, projID, dir := newTestSchedulingServer(t, codexDrv, nil, mgr)
	ctx := context.Background()
	git := func(in string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", in, "-c", "user.name=Tester", "-c", "user.email=tester@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(dir, "add", "--all")
	git(dir, "commit", "-q", "--no-verify", "-m", "start")
	if err := worktree.RoomGitReady(ctx, dir); err != nil {
		t.Skipf("git cannot merge without a checkout here: %v", err)
	}

	// hive opens one in the chat and ends it.
	hive := func(chat string, meanwhile ...func()) agentproto.Room {
		t.Helper()
		var out struct {
			Room agentproto.Room `json:"room"`
		}
		if apiErr := callRPCJSON(t, srv, "agent.room.open", map[string]any{
			"project_id": projID, "session_id": chat, "goal": "Fix it", "files": agentproto.RoomFilesOwn,
			"with": []map[string]any{{"agent": "codex"}},
		}, &out); apiErr != nil {
			t.Fatalf("agent.room.open: %v", apiErr)
		}
		sess, _, _ := srv.agent.FindSession(chat)
		if sess.WorktreePath == "" || sess.Branch != out.Room.Branch+"-m1" {
			t.Fatalf("the chat works in its own copy: %q on %q", sess.WorktreePath, sess.Branch)
		}
		for _, f := range meanwhile {
			f()
		}
		if apiErr := callRPCJSON(t, srv, "agent.room.end", map[string]any{"room_id": out.Room.ID}, nil); apiErr != nil {
			t.Fatalf("agent.room.end: %v", apiErr)
		}
		return out.Room
	}
	chat, _, err := srv.agent.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
		ProjectID: projID, Title: "Fix it", Engine: agentproto.EngineCodex, Model: "gpt-5.5", RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	hive(chat.ID)
	waitFor(t, 5*time.Second, "the chat to go back to the project's folder", func() bool {
		s, _, _ := srv.agent.FindSession(chat.ID)
		return s.WorktreePath == "" && s.WorktreeLeaseID == "" && s.Branch == "main"
	})

	lease, err := mgr.Acquire(ctx, agentsvc.WorktreeAcquireOptions{ProjectID: projID, ProjectRoot: dir, SessionID: chat.ID, Branch: "feature", BaseRef: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.agent.UpdateSessionWorkspace(chat.ID, agentproto.SessionWorkspacePatch{WorktreePath: &lease.Path, WorktreeLeaseID: &lease.ID, Branch: &lease.Branch}); err != nil {
		t.Fatal(err)
	}
	if room := hive(chat.ID); room.BaseBranch != "feature" {
		t.Fatalf("the hive starts from the chat's worktree, not from %q", room.BaseBranch)
	}
	inFeature := func(leaseID string) func() bool {
		return func() bool {
			s, _, _ := srv.agent.FindSession(chat.ID)
			return s.WorktreePath == lease.Path && s.WorktreeLeaseID == leaseID && s.Branch == "feature"
		}
	}
	waitFor(t, 5*time.Second, "the chat to go back to its worktree", inFeature(lease.ID))

	// Kong releases a clean worktree nobody works in when it restarts.
	hive(chat.ID, func() {
		if err := mgr.Release(ctx, lease.ID, false); err != nil {
			t.Fatal(err)
		}
	})
	waitFor(t, 5*time.Second, "the chat to go back to a worktree that was released", inFeature(""))
	if _, err := srv.agent.RestoreMissingWorktree(ctx, chat.ID); err != nil || git(lease.Path, "branch", "--show-current") != "feature" {
		t.Fatalf("the worktree comes back from its branch: %v", err)
	}
}
