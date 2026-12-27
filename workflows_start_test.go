//go:build !ios && !android

package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/client/agentchat"
	"kong/locales"
)

// flowStartApp is the app on a computer with two projects, a chat in the first.
func flowStartApp(t *testing.T) (*app, *FakeGateway, *ui.Tester, locales.Messages, *flowHome) {
	t.Helper()
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	h := serveFlows(gw)
	serveFlowChats(a, gw, h)
	h.tell = func(s agentproto.FlowSummary) {
		raw, _ := json.Marshal(s)
		a.chatCtrl().HandleAgentServerEvent("agent_flow_changed", raw)
	}
	seedBotHost(a, gw, []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}, {ID: "proj-2", Name: "Website", RootPath: "/tmp/website"}},
		[]agentproto.Session{{
			ID: "sess-1", ProjectID: "proj-1", Title: "Fix the release script", Status: "idle", UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex},
			Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
		}}, testAssistant())
	settleTasks(tt)
	return a, gw, tt, tx, h
}

// TestTheBoxOfTheWorkflowPageKeepsItsText writes into the message box under the
// canvas: what is written stays there whatever project the box is turned to,
// is there after a restart, is no draft of a new chat, comes back when the start
// fails, and is gone once the run is there.
func TestTheBoxOfTheWorkflowPageKeepsItsText(t *testing.T) {
	a, _, tt, tx, h := flowStartApp(t)
	const block, words = "workflow-start", "Write the release notes"
	cc := a.chatCtrl()
	pane := func() string { return cc.State.EnsurePaneView(block).Draft }
	clickNamed(t, tt, ui.RoleTab, tx.FlowTitle())
	waitTasks(t, tt, "the message box", func() bool { return tt.HasText(tx.FlowBoxPlaceholderPage(tx.FlowWordDevelopment())) })
	cc.FocusFlowPage()
	settleTasks(tt)
	tt.Type(words)
	settleTasks(tt)

	// Another project, and another Workflow.
	(&workflowsUIHost{a: a}).StartIn(localServerID, "proj-2")
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.FlowWordWriting())
	settleTasks(tt)
	if pane() != words || !tt.HasText("Website") {
		t.Fatalf("in the other project the box has %q: %v", pane(), tt.Texts())
	}
	for _, id := range []string{"proj-1", "proj-2"} {
		if d, ok := cc.GetPersistedComposerDraft(agentchat.UnboundDraftKey(id)); ok {
			t.Errorf("a new chat of %s begins with %q", id, d.Draft)
		}
	}

	// The app starts again: only what it kept is left.
	cc.FlushComposerDraftsNow()
	delete(cc.State.Panes, block)
	delete(a.wsCtrl().EnsureLayout().Blocks, block)
	settleTasks(tt)
	if pane() != words {
		t.Fatalf("after a restart the box has %q", pane())
	}

	// The computer refuses the start: the words are back, and the box says why.
	h.mu.Lock()
	h.refuse = errors.New("the disk is full")
	h.mu.Unlock()
	clickNamed(t, tt, ui.RoleButton, tx.FlowStart())
	h.wait(t, "session.create")
	waitTasks(t, tt, "the reason", func() bool { return strings.Contains(strings.Join(tt.Texts(), "\n"), "the disk is full") })
	if pane() != words || !strings.HasPrefix(a.workflowsUI().Place(), "workflow\n") {
		t.Fatalf("after the refusal the box has %q at %q", pane(), a.workflowsUI().Place())
	}
	shotTasks(tt, "start-refused")

	h.mu.Lock()
	h.refuse = nil
	h.mu.Unlock()
	clickNamed(t, tt, ui.RoleButton, tx.FlowStart())
	if call := h.wait(t, "session.create"); !strings.Contains(call, `"template":"`+flow.BuiltInWriting+`"`) {
		t.Fatalf("the start sent %s", call)
	}
	waitTasks(t, tt, "the run", func() bool { return strings.HasPrefix(a.workflowsUI().Place(), "run\n") })
	if d, ok := cc.GetPersistedComposerDraft(agentchat.UnboundDraftKey(block)); ok || pane() != "" {
		t.Fatalf("after the start the box has %q and keeps %q", pane(), d.Draft)
	}
}

// TestANewChatStartsAWorkflow turns the message box of a new chat to a
// Workflow with its button, picks another one, and sends: the chat opens with
// the message and the line of its run, and is a chat of its project.
func TestANewChatStartsAWorkflow(t *testing.T) {
	a, _, tt, tx, h := flowStartApp(t)
	cc := a.chatCtrl()
	cc.AgentCreateSession("proj-2", "")
	settleTasks(tt)
	if !flowButtonShows(tt, tx.FlowTitle()) {
		t.Fatalf("a new chat has no button for a Workflow: %v", tt.Texts())
	}
	shotTasks(tt, "new-chat")
	clickNamed(t, tt, ui.RoleButton, tx.FlowTitle())
	waitTasks(t, tt, "the Workflow in the box", func() bool {
		return tt.HasText(tx.FlowBoxPlaceholder(tx.FlowWordDevelopment())) && tt.HasText(tx.FlowWordYouAgree()) && tt.HasText(tx.FlowWordMerge())
	})
	shotTasks(tt, "new-chat-workflow")

	// Escape puts it away, and the button brings it back.
	tt.Key(0, ui.KeyEscape)
	waitTasks(t, tt, "the box without it", func() bool { return !tt.HasText(tx.FlowWordYouAgree()) })
	clickNamed(t, tt, ui.RoleButton, tx.FlowTitle())
	waitTasks(t, tt, "the Workflow again", func() bool { return tt.HasText(tx.FlowWordYouAgree()) })
	clickNamed(t, tt, ui.RoleMenuButton, tx.FlowWordDevelopment())
	if err := tt.ChooseMenuItem(tx.FlowWordResearch()); err != nil {
		t.Fatalf("%v: %v", err, tt.Menu())
	}
	waitTasks(t, tt, "the other Workflow", func() bool {
		return tt.HasText(tx.FlowBoxPlaceholder(tx.FlowWordResearch())) && tt.HasText(tx.FlowWordQuestions())
	})
	tt.Type("Which phones sign in with a passkey")
	settleTasks(tt)
	tt.Key(0, ui.KeyEnter)
	call := h.wait(t, "session.create")
	for _, want := range []string{`"project_id":"proj-2"`, `"template":"` + flow.BuiltInResearch + `"`, `"prompt":"Which phones sign in with a passkey"`} {
		if !strings.Contains(call, want) {
			t.Fatalf("the start lacks %s: %s", want, call)
		}
	}
	line := tx.FlowTitle() + " " + tx.FlowWordResearch()
	waitTasks(t, tt, "the chat with its run", func() bool { return flowButtonShows(tt, line) && tt.HasText("Which phones sign in with a passkey") })
	wl := a.wsCtrl().EnsureLayout()
	if got := wl.Blocks[wl.ActiveWindow().FocusedBlockID].SessionID; got != "sess-new-1" || wl.Side() != "" {
		t.Fatalf("after the start the app shows chat %q on %q", got, wl.Side())
	}
	shotTasks(tt, "new-chat-started")

	// The next chat of the project begins without a Workflow.
	cc.AgentCreateSession("proj-2", "")
	settleTasks(tt)
	if tt.HasText(tx.FlowWordQuestions()) || !flowButtonShows(tt, tx.FlowTitle()) {
		t.Fatalf("the next chat begins with a Workflow: %v", tt.Texts())
	}
}

// TestAWorkflowIsSetOnAScheduleFromItsMenu opens a new scheduled task from the
// menu of a Workflow, with the Workflow and the project of the page in it.
func TestAWorkflowIsSetOnAScheduleFromItsMenu(t *testing.T) {
	a, gw, tt, tx, _ := flowStartApp(t)
	serveDependencies(gw)
	clickNamed(t, tt, ui.RoleTab, tx.FlowTitle())
	waitTasks(t, tt, "the message box", func() bool { return tt.HasText(tx.FlowBoxPlaceholderPage(tx.FlowWordDevelopment())) })
	(&workflowsUIHost{a: a}).StartIn(localServerID, "proj-2")
	clickNamed(t, tt, ui.RoleButton, tx.FlowWordReport())
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.FlowMore())
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleMenuItem, tx.FlowMenuSchedule())
	waitTasks(t, tt, "the editor", func() bool { return a.settings.SchedTasks.EditorUI.EditorOpen })
	settleTasks(tt)
	d := a.settings.SchedTasks.EditorUI.Draft
	if d.EditingID != "" || d.Flow == nil || d.Flow.Template != flow.BuiltInReport || !strings.HasSuffix(d.ProjectID, "proj-2") || !a.wsCtrl().EnsureLayout().InSchedules() {
		t.Fatalf("the editor has %+v on %q", d, a.wsCtrl().EnsureLayout().Side())
	}
	if !tt.HasText(tx.SchedTaskFlowHint()) {
		t.Fatalf("the editor shows no Workflow: %v", tt.Texts())
	}
	shotTasks(tt, "schedule-from-menu")
}
