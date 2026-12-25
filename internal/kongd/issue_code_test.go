//go:build !ios && !android

package kongd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// work is a turn of a chat on the chats' computer that writes files of the
// project and says so as its agent would, and ends after then ran.
func (b *issueBench) work(sess agentproto.Session, folder string, files []string, then func()) {
	b.t.Helper()
	b.chat.engine.setHold(true)
	callInto(b.t, b.ctx, b.chat.rpc, "agent.turn.start", map[string]any{"session_id": sess.ID, "prompt": "Work", "skip_translation": true}, nil)
	eventually(b.t, "the agent to work", func() bool { return b.chat.agent.HasActiveTurn(sess.ID) })
	b.chat.engine.setHold(false)
	mount := b.session(b.t, sess.ID).MountRoot()
	b.chat.engine.mu.Lock()
	emit := b.chat.engine.emit
	b.chat.engine.mu.Unlock()
	emit(agentproto.SessionEvent{Type: "turn_started", TurnID: heldTurnID})
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(sess.ID+" wrote "+name+"\n"), 0o644); err != nil {
			b.t.Fatal(err)
		}
		id := "edit-" + name
		emit(agentproto.SessionEvent{Type: "item_completed", TurnID: heldTurnID, ItemID: id, Status: "completed", Item: &agentproto.TurnItem{
			ID: id, Kind: "file_change", Status: "completed", Changes: []agentproto.FileChangeMeta{{Path: filepath.Join(mount, name), Kind: "update"}},
		}})
	}
	if then != nil {
		then()
	}
	// An answer: without one Kong asks the agent to go on, in a turn of its own.
	emit(agentproto.SessionEvent{Type: "item_completed", TurnID: heldTurnID, ItemID: "answer", Status: "completed", Item: &agentproto.TurnItem{
		ID: "answer", Kind: "assistant", Status: "completed", Text: "Done.",
	}})
	b.chat.engine.endHeldTurn("completed")
	eventually(b.t, "the turn to end", func() bool { return !b.chat.agent.HasActiveTurn(sess.ID) })
}

// code is the task's links of a kind, as "id: files".
func (b *issueBench) code(id, kind string) []string {
	var out []string
	for _, l := range b.issue(b.project, id).Links {
		if l.Kind == kind {
			out = append(out, l.ID+": "+strings.Join(l.Files, " "))
		}
	}
	return out
}

func (b *issueBench) codeIs(what, id, kind string, want ...string) {
	b.t.Helper()
	slices.Sort(want)
	var got []string
	defer func() {
		if b.t.Failed() {
			b.t.Logf("%s: the task links %v; want %v", kind, got, want)
		}
	}()
	eventually(b.t, what, func() bool {
		got = b.code(id, kind)
		slices.Sort(got)
		return slices.Equal(got, want)
	})
}

func (b *issueBench) commit(folder, message string) string {
	b.t.Helper()
	runGitTest(b.t, folder, "add", "-A")
	runGitTest(b.t, folder, "commit", "-q", "-m", message)
	return strings.TrimSpace(runGitTest(b.t, folder, "rev-parse", "HEAD"))
}

// TestCodeFindsItsTask: the agent runs on one computer and the project is on
// another, which finds the commits of the chat's work for the task.
func TestCodeFindsItsTask(t *testing.T) {
	b := newIssueBench(t)
	is := b.make(b.project, "Fix the sign-in crash")
	bind := func(sess agentproto.Session) {
		t.Helper()
		callInto(t, b.ctx, b.chat.rpc, "agent.issue.bind", agentproto.IssueBindInput{SessionID: sess.ID, Issue: agentproto.IssueRef{Device: b.project.hostID, ID: is.ID}}, nil)
	}

	chat := b.create(t, b.ctx, nil)
	bind(chat)
	b.work(chat, b.repo, []string{"main.txt"}, nil)
	b.codeIs("the work that is not committed", is.ID, agentproto.ResourceWorktree, b.repo+": main.txt")
	eventually(t, "the chat to say that it changed files", func() bool { return b.session(t, chat.ID).ChangedFiles })

	// The user commits it, with a file of their own.
	if err := os.WriteFile(filepath.Join(b.repo, "own.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := b.commit(b.repo, "Fix it")
	b.project.agent.LookForCode()
	b.codeIs("the commit", is.ID, agentproto.ResourceCommit, first+": main.txt")
	b.codeIs("nothing to be left uncommitted", is.ID, agentproto.ResourceWorktree)
	for _, l := range b.issue(b.project, is.ID).Links {
		if l.Kind == agentproto.ResourceCommit && (!slices.Equal(l.Via, []string{b.chat.hostID + "/" + chat.ID}) || l.Title != "Fix it" || !strings.Contains(l.Why, `"Chat"`)) {
			t.Errorf("the link of the commit is %+v", l)
		}
	}

	// In its own worktree, what a command wrote counts too, and what the agent
	// commits there.
	own := b.create(t, b.ctx, map[string]any{"title": "Own", "workspace_strategy": map[string]any{
		"type": agentproto.WorkspaceStrategyWorktree, "base_ref": "main", "branch": "feature",
	}})
	b.waitSetup(t, own.ID, agentproto.WorktreeSetupPhaseDone)
	tree, err := filepath.EvalSymlinks(b.session(t, own.ID).WorktreePath)
	if err != nil {
		t.Fatal(err)
	}
	second := ""
	b.work(own, tree, nil, func() {
		if err := os.WriteFile(filepath.Join(tree, "made.txt"), []byte("by a command\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		second = b.commit(tree, "Make it")
		if err := os.WriteFile(filepath.Join(tree, "left.txt"), []byte("not yet\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	// The chat gets its task only now.
	bind(own)
	b.codeIs("the commit of the worktree", is.ID, agentproto.ResourceCommit, first+": main.txt", second+": made.txt")
	b.codeIs("the rest of the worktree", is.ID, agentproto.ResourceWorktree, tree+": left.txt")

	callInto(t, b.ctx, b.chat.rpc, "agent.issue.unbind", agentproto.IssueUnbindInput{SessionID: own.ID, Undo: true}, nil)
	b.codeIs("the undo", is.ID, agentproto.ResourceCommit, first+": main.txt")
	b.codeIs("the undo in the worktree", is.ID, agentproto.ResourceWorktree)
}
