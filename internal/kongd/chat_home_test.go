package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
)

// These tests cover chats that live on the computer of their agent while their
// project is on another one (docs/specs/chat-home.md).

func TestAChatLivesWithItsAgent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)

	sess := p.create(t, ctx, nil)
	if sess.ProjectHost != p.project.hostID || sess.MountRoot() == "" {
		t.Fatalf("created session = %+v", sess)
	}
	p.send(t, ctx, sess.ID, "first message")

	if att := p.session(t, sess.ID).AttachedWorkspace.Attachment; att == nil || att.CapabilityToken != "" {
		t.Fatalf("the chat's record of the loan = %+v, want one without the token", att)
	}

	// The project's computer has no copy of the chat, only the loan.
	if _, _, ok := p.project.agent.FindSessionAny(sess.ID); ok {
		t.Fatal("the project's computer keeps a copy of the chat")
	}
	if loan, ok := p.loan(sess.ID); !ok || loan.ProjectID != p.projectID || loan.Branch != "main" {
		t.Fatalf("loan = %+v, %v", loan, ok)
	}

	// The agent worked in the mounted folder, and commands run in the real one.
	p.chat.engine.mu.Lock()
	cwds := append([]string(nil), p.chat.engine.cwds...)
	p.chat.engine.mu.Unlock()
	if len(cwds) != 1 || cwds[0] != sess.MountRoot() {
		t.Fatalf("the agent worked in %v, want %q", cwds, sess.MountRoot())
	}
	if out := p.exec(t, ctx, sess.ID, "cat main.txt"); !strings.Contains(out, "project") {
		t.Fatalf("workspace_exec = %s", out)
	}

	// The lists of the chat's computer name the project of the other one.
	index := p.chat.agent.Index()
	if len(index.Projects) != 0 || len(index.ProjectRefs) != 1 || index.ProjectRefs[0].RootPath != p.repo {
		t.Fatalf("projects = %+v, references = %+v", index.Projects, index.ProjectRefs)
	}

	// With the project's computer off the chat still opens, and a new message
	// is refused with the reason.
	p.project.stop()
	eventually(t, "the project's computer to be gone", func() bool { return !p.chat.sees(p.project) })
	var opened json.RawMessage
	callInto(t, ctx, p.chat.rpc, "agent.session.attach", map[string]any{"session_id": sess.ID, "hydrate": true}, &opened)
	if !strings.Contains(string(opened), "first message") {
		t.Fatalf("the chat opened without its messages: %s", opened)
	}
	_, err := p.chat.rpc.CallRaw(ctx, "agent.turn.start", map[string]any{"session_id": sess.ID, "prompt": "second", "skip_translation": true})
	if err == nil || !strings.Contains(err.Error(), "which is offline") {
		t.Fatalf("a message without the project's computer: %v", err)
	}
	if got := p.session(t, sess.ID); got.Status == "running" || got.MountRoot() != sess.MountRoot() {
		t.Fatalf("session after the refused message = %+v", got)
	}
}

func TestAChatOutlivesRestartsOfBothComputers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, nil)
	p.send(t, ctx, sess.ID, "first")
	thread := p.session(t, sess.ID).ActiveNativeThreadID()

	// The project's computer restarts while the folder is mounted. The mount
	// stays, and the next command gets a new lease by itself.
	p.restart(t, ctx, &p.project)
	if out := p.exec(t, ctx, sess.ID, "cat main.txt"); !strings.Contains(out, "project") {
		t.Fatalf("workspace_exec after the restart = %s", out)
	}
	p.send(t, ctx, sess.ID, "second")
	if got := p.session(t, sess.ID).ActiveNativeThreadID(); got != thread {
		t.Fatalf("the agent went on in %q, want %q", got, thread)
	}
	if loan, ok := p.loan(sess.ID); !ok || loan.ProjectID != p.projectID {
		t.Fatalf("the loan after the restart = %+v, %v", loan, ok)
	}

	// The chat's computer restarts: the chat, its folder's path and the
	// agent's own session are what they were.
	p.restart(t, ctx, &p.chat)
	got, proj, ok := p.chat.agent.FindSession(sess.ID)
	if !ok || got.ProjectHost != p.project.hostID || proj.RootPath != sess.MountRoot() {
		t.Fatalf("after its own restart the chat is %+v in %+v (%v)", got, proj, ok)
	}
	p.send(t, ctx, sess.ID, "third")
	if got := p.session(t, sess.ID).ActiveNativeThreadID(); got != thread {
		t.Fatalf("after its own restart the agent went on in %q, want %q", got, thread)
	}
}

func TestSettlingAChatGivesTheFolderBack(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, nil)
	p.send(t, ctx, sess.ID, "first")
	if !p.mounted(sess.ID) {
		t.Fatal("the folder is not mounted after a turn")
	}

	p.settle(t, ctx, sess.ID)
	eventually(t, "the folder to be given back", func() bool {
		_, leased := p.project.transports.wsfs.store.LookupBySession(sess.ID)
		loan, ok := p.loan(sess.ID)
		return !p.mounted(sess.ID) && !leased && ok && loan.SettledAt != nil
	})

	p.send(t, ctx, sess.ID, "again")
	if got := p.session(t, sess.ID); got.MountRoot() != sess.MountRoot() || !p.mounted(sess.ID) {
		t.Fatalf("the folder came back at %q, want %q", got.MountRoot(), sess.MountRoot())
	}

	callInto(t, ctx, p.chat.rpc, "agent.session.delete", map[string]any{"session_id": sess.ID}, nil)
	eventually(t, "the loan to end", func() bool {
		_, ok := p.loan(sess.ID)
		return !ok && !p.mounted(sess.ID)
	})
	if refs := p.chat.agent.Index().ProjectRefs; len(refs) != 0 {
		t.Fatalf("references without a chat: %+v", refs)
	}
}

func TestAWorktreeOfAChatElsewhereIsNotCleanedUpUnasked(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(parent, "wt")
	runGitTest(t, p.repo, "worktree", "add", "-q", "-b", "side", worktree)

	sess := p.create(t, ctx, map[string]any{"workspace_strategy": map[string]any{
		"type": agentproto.WorkspaceStrategyExistingWorktree, "worktree_path": worktree, "branch": "side",
	}})
	p.send(t, ctx, sess.ID, "first")
	if out := p.exec(t, ctx, sess.ID, "git branch --show-current"); !strings.Contains(out, "side") {
		t.Fatalf("the chat works on %s", out)
	}

	settledDays := 0
	clean := func() agentproto.WorktreeCleanupReport {
		return agentsvc.NewWorktreeCleanupService(p.project.agent).RunNow(ctx, agentproto.WorktreeCleanupRunOptions{
			AllowRoots:    []string{parent},
			OverrideRules: &agentproto.WorktreeCleanupRules{WorktreeSettledAfterDays: &settledDays},
		})
	}
	exists := func() bool {
		_, err := os.Stat(worktree)
		return err == nil
	}

	// The rule applies to the settled chat, but its computer is off and cannot
	// say whether the chat still needs the worktree.
	p.settle(t, ctx, sess.ID)
	eventually(t, "the project's computer to hear that the chat is settled", func() bool {
		loan, ok := p.loan(sess.ID)
		return ok && loan.SettledAt != nil
	})
	p.chat.stop()
	eventually(t, "the chat's computer to be gone", func() bool { return !p.project.sees(p.chat) })
	if report := clean(); !exists() || len(report.Removed) != 0 || len(report.Kept) != 1 || report.Kept[0].Reason != "chat_computer_unreachable" {
		t.Fatalf("with the chat's computer off: %+v, worktree exists: %v", report, exists())
	}

	// Once it is back and agrees, the worktree goes and the chat is told.
	p.chat = startHomeServer(t, ctx, p.chat.dir, p.chat.mounts)
	p.linkUp(t, ctx)
	if report := clean(); exists() || len(report.Removed) != 1 {
		t.Fatalf("with a settled chat: %+v, worktree exists: %v", report, exists())
	}
	eventually(t, "the chat to hear that its worktree is gone", func() bool {
		return p.session(t, sess.ID).WorktreePath == ""
	})
}

// The project's computer makes the worktree, runs the setup script and renames
// the branch, and the chat's computer shows how far it is.
func TestAWorktreeIsMadeOnTheProjectsComputer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	p.setupScript(t, ctx, "echo ready to work && echo made > setup.txt")

	sess := p.create(t, ctx, map[string]any{"workspace_strategy": map[string]any{
		"type": agentproto.WorkspaceStrategyWorktree, "base_ref": "main", "branch": "feature",
	}})
	setup := p.waitSetup(t, sess.ID, agentproto.WorktreeSetupPhaseDone)
	at := p.session(t, sess.ID)
	if at.WorktreePath == "" || at.WorktreePath != setup.WorktreePath || at.Branch != "feature" || at.WorktreeLeaseID == "" {
		t.Fatalf("session = %q %q %q, setup = %+v", at.WorktreePath, at.Branch, at.WorktreeLeaseID, setup)
	}
	if _, err := os.Stat(filepath.Join(at.WorktreePath, "setup.txt")); err != nil {
		t.Fatalf("the setup script did not run in the worktree: %v", err)
	}
	said := ""
	for _, stage := range setup.Stages {
		if stage.ID == agentproto.WorktreeSetupStageSetupScript {
			said = strings.Join(stage.Tail, "\n")
		}
	}
	if !strings.Contains(said, "ready to work") {
		t.Fatalf("the chat shows %q as the script's output", said)
	}
	if loan, ok := p.loan(sess.ID); !ok || loan.WorktreePath != at.WorktreePath || loan.WorktreeLeaseID != at.WorktreeLeaseID {
		t.Fatalf("loan = %+v, %v", loan, ok)
	}

	p.send(t, ctx, sess.ID, "first")
	if out := p.exec(t, ctx, sess.ID, "git branch --show-current && cat setup.txt"); !strings.Contains(out, "feature") || !strings.Contains(out, "made") {
		t.Fatalf("the chat works on %s", out)
	}

	// Working in the project's own folder again keeps the same mount.
	callInto(t, ctx, p.chat.rpc, "agent.worktree.rebind", map[string]any{"session_id": sess.ID, "worktree_path": p.repo}, nil)
	p.send(t, ctx, sess.ID, "second")
	if out := p.exec(t, ctx, sess.ID, "git branch --show-current"); !strings.Contains(out, "main") {
		t.Fatalf("after moving back the chat works on %s", out)
	}
	if again := p.session(t, sess.ID); again.MountRoot() != sess.MountRoot() {
		t.Fatalf("the mount moved from %q to %q", sess.MountRoot(), again.MountRoot())
	}
}

// An agent moves its chat into a new worktree with the same tool as anywhere,
// and stays in the folder it knows.
func TestAChatElsewhereMovesIntoAWorktree(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, nil)
	p.chat.engine.setHold(true)
	callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{"session_id": sess.ID, "prompt": "first", "skip_translation": true}, nil)

	out, err := p.tool(t, ctx, sess.ID, ctrlmcp.ToolWorktreeHandoff, map[string]any{"branch": "side"})
	if err != nil {
		t.Fatalf("worktree_handoff: %v", err)
	}
	p.chat.engine.endHeldTurn("completed")
	p.chat.engine.setHold(false)
	eventually(t, "the chat to work in the worktree", func() bool { return p.session(t, sess.ID).WorktreePath != "" && !p.chat.agent.HasActiveTurn(sess.ID) })
	at := p.session(t, sess.ID)
	if !strings.Contains(out, "what you see in "+at.MountRoot()) || at.Branch != "side" {
		t.Fatalf("on branch %q, and the agent was told %s", at.Branch, out)
	}
	p.send(t, ctx, sess.ID, "second")
	if out := p.exec(t, ctx, sess.ID, "git branch --show-current"); !strings.Contains(out, "side") {
		t.Fatalf("the chat works on %s", out)
	}
	if at.MountRoot() != sess.MountRoot() {
		t.Fatalf("the mount moved from %q to %q", sess.MountRoot(), at.MountRoot())
	}

	// The name that Kong finds for a branch later is given on the project's
	// computer.
	renamed, err := p.project.agent.CheckoutFor(ctx, agentproto.CheckoutInput{
		Do:   agentproto.CheckoutRename,
		Chat: agentproto.AttachWorkspaceInput{SessionID: sess.ID, ChatHost: p.chat.hostID, ProjectID: p.projectID, WorktreePath: at.WorktreePath, WorktreeLeaseID: at.WorktreeLeaseID},
		Path: at.WorktreePath, LeaseID: at.WorktreeLeaseID, Branch: "side", NewBranch: "better", ExactName: true,
	})
	if err != nil || renamed.Branch != "better" {
		t.Fatalf("rename = %+v, %v", renamed, err)
	}
	if out := p.exec(t, ctx, sess.ID, "git branch --show-current"); !strings.Contains(out, "better") {
		t.Fatalf("after the rename the chat works on %s", out)
	}
}

// A fork and a side chat are chats of the same computer, each with its own
// folder. They work also when the chat they come from gave its folder back.
func TestForksAndSideChatsOfAChatElsewhere(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, nil)
	p.send(t, ctx, sess.ID, "first")
	p.settle(t, ctx, sess.ID)
	eventually(t, "the folder to be given back", func() bool { return !p.mounted(sess.ID) })

	for method, params := range map[string]map[string]any{
		"agent.session.fork":    {"session_id": sess.ID},
		"agent.sidechat.create": {"parent_session_id": sess.ID, "title": "Aside"},
	} {
		var made struct {
			Session agentproto.Session `json:"session"`
		}
		callInto(t, ctx, p.chat.rpc, method, params, &made)
		got := made.Session
		if got.ProjectHost != p.project.hostID || got.MountRoot() == "" || got.MountRoot() == sess.MountRoot() {
			t.Fatalf("%s made %+v", method, got)
		}
		p.send(t, ctx, got.ID, "go on")
		if out := p.exec(t, ctx, got.ID, "cat main.txt"); !strings.Contains(out, "project") {
			t.Fatalf("%s works on %s", method, out)
		}
		if _, ok := p.loan(got.ID); !ok {
			t.Fatalf("the project's computer does not know of the chat that %s made", method)
		}
	}
	eventually(t, "the first chat's folder to stay given back", func() bool { return !p.mounted(sess.ID) })
}

// A turn goes on while the computer that has its files is away. The agent hears
// which one it is, and works with the files again once that computer is back.
func TestATurnGoesOnWhileTheProjectsComputerIsAway(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, nil)
	p.chat.engine.setHold(true)
	callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{"session_id": sess.ID, "prompt": "first", "skip_translation": true}, nil)
	if out := p.exec(t, ctx, sess.ID, "cat main.txt"); !strings.Contains(out, "project") {
		t.Fatalf("before: %s", out)
	}

	p.project.stop()
	eventually(t, "a command to fail", func() bool {
		_, err := p.tool(t, ctx, sess.ID, ctrlmcp.ToolWorkspaceExec, map[string]any{"command": "cat main.txt"})
		return err != nil && strings.Contains(err.Error(), "does not answer right now")
	})
	if !p.chat.agent.HasActiveTurn(sess.ID) {
		t.Fatal("the turn was stopped")
	}

	p.project = startHomeServer(t, ctx, p.project.dir, p.project.mounts, p.project.before...)
	p.linkUp(t, ctx)
	eventually(t, "the files to come back", func() bool {
		out, err := p.tool(t, ctx, sess.ID, ctrlmcp.ToolWorkspaceExec, map[string]any{"command": "cat main.txt"})
		return err == nil && strings.Contains(out, "project")
	})
	if !p.chat.agent.HasActiveTurn(sess.ID) {
		t.Fatal("the turn was stopped when the computer came back")
	}
	p.chat.engine.setHold(false)
	p.chat.engine.endHeldTurn("completed")
	eventually(t, "the turn to end", func() bool { return !p.chat.agent.HasActiveTurn(sess.ID) })
	if got := p.session(t, sess.ID); got.Status == "error" || got.LastError != "" {
		t.Fatalf("after the turn the chat is %q: %q", got.Status, got.LastError)
	}
}

func TestACancelledWorktreeLeavesNothingOnTheProjectsComputer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	p.setupScript(t, ctx, "echo working && sleep 60")

	sess := p.create(t, ctx, map[string]any{"workspace_strategy": map[string]any{
		"type": agentproto.WorkspaceStrategyWorktree, "base_ref": "main", "branch": "feature",
	}})
	var worktree string
	eventually(t, "the setup script to run", func() bool {
		snap := p.chat.agent.WorktreeSetupSnapshot(sess.ID)
		if snap != nil {
			worktree = snap.WorktreePath
		}
		return snap != nil && snap.SetupScript != nil
	})
	if _, err := os.Stat(worktree); err != nil {
		t.Fatal(err)
	}
	var res agentproto.CancelWorktreeSetupResult
	callInto(t, ctx, p.chat.rpc, "agent.worktree.setup.cancel", map[string]any{"session_id": sess.ID}, &res)
	if !res.Cancelled || !res.DeletedSession {
		t.Fatalf("cancel = %+v", res)
	}
	if _, err := os.Stat(worktree); !os.IsNotExist(err) {
		t.Fatalf("the worktree is still there: %v", err)
	}
	if out := runGitTest(t, p.repo, "branch", "--list", "feature"); strings.TrimSpace(out) != "" {
		t.Fatalf("the branch is still there: %s", out)
	}
	eventually(t, "the project's computer to forget the chat", func() bool {
		_, ok := p.loan(sess.ID)
		return !ok
	})
}

// A service belongs to the folder, so it runs on the project's computer. The
// chat shows how many run, and archiving it stops them there.
func TestAServiceOfAChatRunsWithTheProject(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, nil)
	p.send(t, ctx, sess.ID, "first")

	out, err := p.tool(t, ctx, sess.ID, ctrlmcp.ToolServiceStart, map[string]any{"name": "web", "command": "sleep 300"})
	if err != nil {
		t.Fatalf("service_start: %v", err)
	}
	if running := p.project.agent.ListSessionServices(sess.ID); len(running) != 1 || running[0].Name != "web" {
		t.Fatalf("services on the project's computer = %+v, the agent was told %s", running, out)
	}
	if here := p.chat.agent.ListSessionServices(sess.ID); len(here) != 0 {
		t.Fatalf("the service runs on the chat's computer: %+v", here)
	}
	eventually(t, "the chat to show its service", func() bool { return p.session(t, sess.ID).ActiveServiceCount == 1 })
	if out, err := p.tool(t, ctx, sess.ID, ctrlmcp.ToolServiceList, nil); err != nil || !strings.Contains(out, "web") {
		t.Fatalf("service_list = %s, %v", out, err)
	}

	// The folder is lent for the folder's tools, not for the chat's.
	if ctrlmcp.LentFolderTool(ctrlmcp.ToolRenderHTML) || ctrlmcp.LentFolderTool("room_say") {
		t.Fatal("tools of the chat run on the project's computer")
	}

	callInto(t, ctx, p.chat.rpc, "agent.session.archive", map[string]any{"session_id": sess.ID}, nil)
	eventually(t, "the service to stop", func() bool { return runningOf(p.project.agent.ListSessionServices(sess.ID)) == 0 })
}

// What happened to a chat while the project's computer was off reaches it when
// it is back.
func TestAChatNamesTheProjectsOwnFiles(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, map[string]any{"runtime_mode": agentproto.RuntimeModeReadOnly})
	real, mounted := filepath.Join(p.repo, "main.txt"), filepath.Join(sess.MountRoot(), "main.txt")
	onlyReal := func(where, text string) {
		t.Helper()
		if !strings.Contains(text, real) || strings.Contains(text, sess.MountRoot()) {
			t.Fatalf("%s does not name the project's own file %q: %s", where, real, text)
		}
	}

	// The agent gets the paths it can open.
	p.chat.engine.setHold(true)
	callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{"session_id": sess.ID, "prompt": "read " + real, "skip_translation": true}, nil)
	p.chat.engine.mu.Lock()
	sent, emit, ask := p.chat.engine.turns[0].Prompt, p.chat.engine.emit, p.chat.engine.ask
	p.chat.engine.mu.Unlock()
	if !strings.Contains(sent, "read "+mounted) || strings.Contains(sent, real) {
		t.Fatalf("the agent got %q, want %q", sent, mounted)
	}

	// It names them in its reply, which arrives in pieces.
	item := func(kind, id, text string) *agentproto.TurnItem {
		return &agentproto.TurnItem{ID: id, Kind: kind, Text: text, Status: "completed"}
	}
	emit(agentproto.SessionEvent{Type: "item_completed", TurnID: heldTurnID, Item: item("user", "u", sent)})
	reply := "It is in `" + mounted + "`."
	for piece := range slices.Chunk([]byte(reply), 7) {
		emit(agentproto.SessionEvent{Type: "agent_delta", TurnID: heldTurnID, ItemID: "a", Delta: string(piece)})
	}
	eventually(t, "the reply to arrive", func() bool { return strings.Contains(p.opened(t, ctx, sess.ID), "`"+real+"`.") })
	onlyReal("the running chat", p.opened(t, ctx, sess.ID))

	// So does what it asks, and it gets the answer with its own paths.
	answer := make(chan agentproto.RequestDecision, 1)
	go func() {
		dec, _ := ask(ctx, agentsvc.ApprovalRequest{
			RequestID: "ask-1", TurnID: heldTurnID, ToolName: "AskUserQuestion", IsUserInput: true,
			Arguments: json.RawMessage(`{"questions":[{"id":"q","header":"File","question":"Change ` + mounted + `?","options":[{"label":"Yes"}]}]}`),
		})
		answer <- dec
	}()
	var question agentproto.PendingRequest
	eventually(t, "the question to be shown", func() bool {
		reqs := p.chat.agent.PendingRequests(sess.ID)
		if len(reqs) == 1 {
			question = reqs[0]
		}
		return len(reqs) == 1
	})
	text, _ := json.Marshal(question)
	onlyReal("the question", string(text))
	callInto(t, ctx, p.chat.rpc, "agent.request.respond", map[string]any{
		"session_id": sess.ID, "request_id": question.ID, "decision": agentproto.RequestDecision{Action: "accept", Answers: map[string][]string{"q": {real}}, SkipTranslation: true},
	}, nil)
	if dec := <-answer; len(dec.Answers["q"]) != 1 || dec.Answers["q"][0] != mounted {
		t.Fatalf("the agent got the answer %+v, want %q", dec, mounted)
	}

	// Kong's tools give the agent the paths of its mount.
	if out, err := p.tool(t, ctx, sess.ID, ctrlmcp.ToolWorktreeStatus, nil); err != nil || strings.Contains(out, p.repo) || !strings.Contains(out, sess.MountRoot()) {
		t.Fatalf("worktree_status = %s, %v", out, err)
	}

	// What is kept names the project's files too.
	items := []agentproto.TurnItem{*item("user", "u", sent), *item("assistant", "a", reply)}
	emit(agentproto.SessionEvent{Type: "item_completed", TurnID: heldTurnID, Item: &items[1]})
	emit(agentproto.SessionEvent{Type: "turn_completed", TurnID: heldTurnID, Status: "completed", TurnItems: items})
	eventually(t, "the turn to settle", func() bool { return !p.chat.agent.HasActiveTurn(sess.ID) })
	onlyReal("the finished chat", p.opened(t, ctx, sess.ID))
	p.restart(t, ctx, &p.chat)
	onlyReal("the chat after a restart", p.opened(t, ctx, sess.ID))
}

func TestTheProjectsComputerHearsWhatItMissed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	kept, deleted := p.create(t, ctx, nil), p.create(t, ctx, nil)
	p.send(t, ctx, kept.ID, "first")
	p.send(t, ctx, deleted.ID, "first")

	p.project.stop()
	eventually(t, "the project's computer to be gone", func() bool { return !p.chat.sees(p.project) })
	callInto(t, ctx, p.chat.rpc, "agent.session.archive", map[string]any{"session_id": kept.ID}, nil)
	callInto(t, ctx, p.chat.rpc, "agent.session.delete", map[string]any{"session_id": deleted.ID}, nil)

	p.project = startHomeServer(t, ctx, p.project.dir, p.project.mounts)
	if _, ok := p.loan(deleted.ID); !ok {
		t.Fatal("the project's computer forgot the chat before it was told")
	}
	p.linkUp(t, ctx)
	eventually(t, "the news to arrive", func() bool {
		loan, ok := p.loan(kept.ID)
		_, stillThere := p.loan(deleted.ID)
		return ok && loan.ArchivedAt != nil && !stillThere
	})
}

// Removing a computer only disconnects it. The chat, its loan and the news for
// the other computer wait on both, and work again once it is added back.
func TestAComputerIsRemovedAndAddedBack(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	for _, removed := range []**homeServer{&p.project, &p.chat} {
		sess := p.create(t, ctx, nil)
		p.send(t, ctx, sess.ID, "first")
		p.send(t, ctx, sess.ID, "second")
		thread := p.session(t, sess.ID).ActiveNativeThreadID()

		other := p.chat
		if *removed == p.chat {
			other = p.project
		}
		callInto(t, ctx, other.rpc, kongproto.DevicesRemoveMethod, kongproto.DevicesRemoveInput{Device: (*removed).selfDeviceKey()}, nil)
		eventually(t, "both computers to part", func() bool { return !p.chat.sees(p.project) && !p.project.sees(p.chat) })
		if text := p.opened(t, ctx, sess.ID); !strings.Contains(text, "first") || !strings.Contains(text, "second") {
			t.Fatalf("the chat cannot be read: %s", text)
		}
		if _, ok := p.loan(sess.ID); !ok {
			t.Fatal("the project's computer forgot the chat")
		}
		p.settle(t, ctx, sess.ID)

		makeTestDevices(t, p.project.Server, p.chat.Server)
		p.linkUp(t, ctx)
		eventually(t, "the news to arrive", func() bool {
			loan, ok := p.loan(sess.ID)
			return ok && loan.SettledAt != nil
		})
		p.send(t, ctx, sess.ID, "third")
		if got := p.session(t, sess.ID); got.ActiveNativeThreadID() != thread || got.Status == "error" {
			t.Fatalf("the agent went on in %q (%s), want %q", got.ActiveNativeThreadID(), got.LastError, thread)
		}
		if out := p.exec(t, ctx, sess.ID, "cat main.txt"); !strings.Contains(out, "project") {
			t.Fatalf("a command after the return = %s", out)
		}
	}
}

// Removing a project archives its chats on every computer, also on one that
// was off then.
func TestRemovingAProjectArchivesItsChatsElsewhere(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, nil)
	p.send(t, ctx, sess.ID, "first")

	p.chat.stop()
	eventually(t, "the chat's computer to be gone", func() bool { return !p.project.sees(p.chat) })
	callInto(t, ctx, p.project.rpc, "agent.project.remove", map[string]any{"project_id": p.projectID}, nil)

	p.chat = startHomeServer(t, ctx, p.chat.dir, p.chat.mounts)
	p.linkUp(t, ctx)
	eventually(t, "the chat to be archived", func() bool {
		at, _, ok := p.chat.agent.FindSessionAny(sess.ID)
		return ok && at.ArchivedAt != nil
	})
}

// What the user can have the agent do besides turns works as in a chat on one
// computer.
func TestTheControlsOfAChatElsewhere(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, nil)
	p.send(t, ctx, sess.ID, "first")
	p.settle(t, ctx, sess.ID)
	eventually(t, "the folder to be given back", func() bool { return !p.mounted(sess.ID) })

	compacted := false
	p.chat.engine.onCompact = func(at agentproto.Session, proj agentproto.Project) {
		compacted = p.mounted(sess.ID) && proj.RootPath == at.MountRoot()
	}
	callInto(t, ctx, p.chat.rpc, "agent.session.compact", map[string]any{"session_id": sess.ID}, nil)
	if !compacted {
		t.Fatal("the agent sums the chat up without the project's folder")
	}
	eventually(t, "the folder to be given back again", func() bool { return !p.mounted(sess.ID) })

	p.chat.engine.onStopTask = func(sessionID, taskID string) error {
		if sessionID != sess.ID || taskID != "task-1" {
			return fmt.Errorf("stopped %s of %s", taskID, sessionID)
		}
		return nil
	}
	callInto(t, ctx, p.chat.rpc, "provider.task.stop", map[string]any{"session_id": sess.ID, "task_id": "task-1"}, nil)
}

// A rollback takes the files back in the worktree on the project's computer,
// and its undo returns them.
func TestFilesOfAChatElsewhereGoBack(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, map[string]any{"workspace_strategy": map[string]any{
		"type": agentproto.WorkspaceStrategyWorktree, "base_ref": "main", "branch": "feature",
	}})
	p.waitSetup(t, sess.ID, agentproto.WorktreeSetupPhaseDone)
	file := filepath.Join(p.session(t, sess.ID).WorktreePath, "main.txt")
	holds := func(when, want string) {
		t.Helper()
		if got, err := os.ReadFile(file); err != nil || string(got) != want {
			t.Fatalf("%s the file holds %q, %v", when, got, err)
		}
	}

	p.chat.engine.setHold(true)
	callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{"session_id": sess.ID, "prompt": "change it", "skip_translation": true}, nil)
	p.chat.engine.mu.Lock()
	emit := p.chat.engine.emit
	p.chat.engine.mu.Unlock()
	if err := os.WriteFile(file, []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	items := []agentproto.TurnItem{{ID: "u", Kind: "user", Text: "change it", Status: "completed"}, {ID: "a", Kind: "assistant", Text: "Done.", Status: "completed"}}
	emit(agentproto.SessionEvent{Type: "turn_completed", TurnID: heldTurnID, Status: "completed", TurnItems: items})
	eventually(t, "the turn to settle", func() bool { return !p.chat.agent.HasActiveTurn(sess.ID) })

	var preview agentproto.RollbackPreview
	callInto(t, ctx, p.chat.rpc, "agent.session.rollback.preview", map[string]any{"session_id": sess.ID}, &preview)
	if preview.Files.Token == "" || preview.Files.Count != 1 || !strings.HasSuffix(preview.Files.Changes[0].Path, file) {
		t.Fatalf("preview = %+v", preview)
	}
	callInto(t, ctx, p.chat.rpc, "agent.session.rollback.apply", map[string]any{"session_id": sess.ID, "before_turn_id": heldTurnID, "files": preview.Files.Token}, nil)
	holds("after the rollback", "project\n")
	if rb := p.session(t, sess.ID).Rollback; rb == nil || rb.Files != 1 {
		t.Fatalf("mark = %+v", rb)
	}

	// It can still be undone after both computers restarted.
	p.restart(t, ctx, &p.project)
	p.restart(t, ctx, &p.chat)
	callInto(t, ctx, p.chat.rpc, "agent.session.rollback.undo", map[string]any{"session_id": sess.ID}, nil)
	holds("after the undo", "changed\n")

	p.project.stop()
	eventually(t, "the link to end", func() bool { return !p.chat.sees(p.project) })
	callInto(t, ctx, p.chat.rpc, "agent.session.rollback.preview", map[string]any{"session_id": sess.ID}, &preview)
	if preview.Files.Reason != agentproto.RollbackFilesOffline {
		t.Fatalf("without the project's computer: %+v", preview.Files)
	}
}
