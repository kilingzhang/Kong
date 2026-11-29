//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func initTempRepoForMCP(t *testing.T) string {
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
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "app.go")
	run("commit", "-m", "initial")
	return dir
}

type stubMCPWorktreeMgr struct {
	mu       sync.Mutex
	acquired []WorktreeLease
	released []string
}

func (m *stubMCPWorktreeMgr) Acquire(ctx context.Context, opts WorktreeAcquireOptions) (WorktreeLease, error) {
	wtDir := filepath.Join(filepath.Dir(opts.ProjectRoot), "wt-"+filepath.Base(opts.Branch))
	cmd := exec.CommandContext(ctx, "git", "worktree", "add", "-b", opts.Branch, wtDir, "HEAD")
	cmd.Dir = opts.ProjectRoot
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		return WorktreeLease{}, os.ErrInvalid
	} else {
		_ = out
	}
	lease := WorktreeLease{
		ID:          "lease-" + opts.SessionID,
		ProjectID:   opts.ProjectID,
		ProjectRoot: opts.ProjectRoot,
		SessionID:   opts.SessionID,
		Origin:      opts.Origin,
		Branch:      opts.Branch,
		Path:        wtDir,
	}
	m.mu.Lock()
	m.acquired = append(m.acquired, lease)
	m.mu.Unlock()
	return lease, nil
}

func (m *stubMCPWorktreeMgr) Get(leaseID string) (WorktreeLease, bool) { return WorktreeLease{}, false }
func (m *stubMCPWorktreeMgr) ListByProject(projectID string) []WorktreeLease {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]WorktreeLease(nil), m.acquired...)
}
func (m *stubMCPWorktreeMgr) SampleStatuses(ctx context.Context, projectID string) (map[string]WorktreeStatus, error) {
	return nil, nil
}
func (m *stubMCPWorktreeMgr) Release(ctx context.Context, leaseID string, force bool) error {
	m.mu.Lock()
	m.released = append(m.released, leaseID)
	m.mu.Unlock()
	return nil
}
func (m *stubMCPWorktreeMgr) ReclaimOrphans(ctx context.Context, activeLeaseIDs map[string]bool) ([]string, error) {
	return nil, nil
}

func TestWorktreeMcpDefaultExposurePolicy(t *testing.T) {
	stateDir := t.TempDir()
	gitRepo := initTempRepoForMCP(t)
	nonGitDir := t.TempDir()

	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	gitProj, _, err := svc.AddProject("git-proj", gitRepo)
	if err != nil {
		t.Fatalf("AddProject git: %v", err)
	}
	nonGitProj, _, err := svc.AddProject("plain-proj", nonGitDir)
	if err != nil {
		t.Fatalf("AddProject plain: %v", err)
	}

	localGitSess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: gitProj.ID, Title: "Local Git"})
	inWtSess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: gitProj.ID, Title: "In WT", WorktreePath: "/tmp/some-wt"})
	nonGitSess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: nonGitProj.ID, Title: "Non Git"})
	sidechatSess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: gitProj.ID,
		Title:     "Sidechat",
		Lineage:   &agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: localGitSess.ID},
	})

	if !svc.IsSessionEligibleForWorktreeMCP(&localGitSess) {
		t.Fatalf("expected ordinary local Git session NOT in worktree to be eligible for worktree MCP tools")
	}
	if svc.IsSessionEligibleForWorktreeMCP(&inWtSess) {
		t.Fatalf("expected already-in-worktree session NOT to expose worktree MCP tools")
	}
	if svc.IsSessionEligibleForWorktreeMCP(&nonGitSess) {
		t.Fatalf("expected non-Git session NOT to expose worktree MCP tools")
	}
	if svc.IsSessionEligibleForWorktreeMCP(&sidechatSess) {
		t.Fatalf("expected sidechat session NOT to expose worktree MCP tools")
	}
}

func TestWorktreeMcpStatusAndHandoffFlow(t *testing.T) {
	ctx := context.Background()
	stateDir := t.TempDir()
	repo := initTempRepoForMCP(t)
	wtMgr := &stubMCPWorktreeMgr{}

	svc, err := New(Options{
		StateDir:  stateDir,
		Worktrees: wtMgr,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	contCh := make(chan string, 1)
	svc.wt.worktreeTurnDispatcher = func(_ context.Context, sessionID, prompt string, _ agentproto.TurnOptions) error {
		contCh <- sessionID + "::" + prompt
		return nil
	}

	proj, _, err := svc.AddProject("demo", repo)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "Handoff Demo"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// 1. kong_worktree_status reports local Git checkout eligible for handoff.
	rawSt, err := svc.HandleWorktreeStatusMCP(ctx, sess.ID, nil)
	if err != nil {
		t.Fatalf("HandleWorktreeStatusMCP: %v", err)
	}
	var st WorktreeMCPStatusResult
	if err := json.Unmarshal(rawSt, &st); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if st.InWorktree || !st.IsGitRepo || !st.CanHandoff {
		t.Fatalf("unexpected initial worktree status: %+v", st)
	}

	// 2. kong_worktree_handoff creates worktree, atomically rebinds session, and dispatches continuation_prompt.
	args, _ := json.Marshal(WorktreeMCPHandoffArgs{
		Branch:             "feat/mcp-handoff",
		ContinuationPrompt: "Continue fixing tests in the isolated worktree",
	})
	rawHo, err := svc.HandleWorktreeHandoffMCP(ctx, sess.ID, args)
	if err != nil {
		t.Fatalf("HandleWorktreeHandoffMCP: %v", err)
	}
	var ho WorktreeMCPHandoffResult
	if err := json.Unmarshal(rawHo, &ho); err != nil {
		t.Fatalf("unmarshal handoff: %v", err)
	}
	if !ho.OK || ho.WorktreePath == "" || ho.Branch != "feat/mcp-handoff" || !ho.ContinuationScheduled {
		t.Fatalf("unexpected handoff result: %+v", ho)
	}

	// Wait for continuation prompt dispatch.
	select {
	case got := <-contCh:
		want := sess.ID + "::Continue fixing tests in the isolated worktree"
		if got != want {
			t.Fatalf("continuation=%q, want %q", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for continuation prompt dispatch")
	}

	// 3. Session is now bound to worktree and NO LONGER eligible for a second handoff.
	updated, _, _ := svc.FindSession(sess.ID)
	if updated.WorktreePath != ho.WorktreePath || updated.Branch != "feat/mcp-handoff" {
		t.Fatalf("session not rebound: %+v", updated)
	}
	if svc.IsSessionEligibleForWorktreeMCP(&updated) {
		t.Fatalf("expected session to hide worktree MCP tools after handoff")
	}
	if _, err := svc.HandleWorktreeHandoffMCP(ctx, sess.ID, args); err == nil {
		t.Fatalf("expected second handoff on already-in-worktree session to fail")
	}
}
