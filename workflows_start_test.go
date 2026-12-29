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
	chat "kong/internal/ui/chat"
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

// TestAWorkflowOfThePageStartsInAChat presses Start on the page: a new chat
// opens with that Workflow on. A start that the computer refuses leaves the
// words and the Workflow in the message box, with the reason.
func TestAWorkflowOfThePageStartsInAChat(t *testing.T) {
	a, _, tt, tx, h := flowStartApp(t)
	const words = "Write the release notes"
	wl := a.wsCtrl().EnsureLayout
	pane := func() *chat.PaneView {
		return a.chatCtrl().State.EnsurePaneView(wl().ActiveWindow().FocusedBlockID)
	}
	clickNamed(t, tt, ui.RoleTab, tx.FlowTitle())
	waitTasks(t, tt, "the Workflows", func() bool { return tt.HasText(tx.FlowWordWriting()) })
	clickNamed(t, tt, ui.RoleButton, tx.FlowWordWriting())
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.FlowStart())
	waitTasks(t, tt, "the message box", func() bool { return wl().Side() == "" && tt.HasText(tx.FlowBoxPlaceholder(tx.FlowWordWriting())) })
	tt.Type(words)
	settleTasks(tt)
	shotTasks(tt, "start-from-page")

	h.mu.Lock()
	h.refuse = errors.New("the disk is full")
	h.mu.Unlock()
	clickNamed(t, tt, ui.RoleButton, tx.FlowStart())
	h.wait(t, "session.create")
	waitTasks(t, tt, "the reason", func() bool { return strings.Contains(strings.Join(tt.Texts(), "\n"), "the disk is full") })
	if pv := pane(); pv.Draft != words || !pv.Flow.On || pv.Flow.Pick.ID != flow.BuiltInWriting {
		t.Fatalf("after the refusal the box has %q with %+v", pv.Draft, pv.Flow)
	}
	shotTasks(tt, "start-refused")

	h.mu.Lock()
	h.refuse = nil
	h.mu.Unlock()
	clickNamed(t, tt, ui.RoleButton, tx.FlowStart())
	if call := h.wait(t, "session.create"); !strings.Contains(call, `"template":"`+flow.BuiltInWriting+`"`) {
		t.Fatalf("the start sent %s", call)
	}
	waitTasks(t, tt, "the chat with its run", func() bool { return flowButtonShows(tt, tx.FlowTitle()+" "+tx.FlowWordWriting()) })

	// An ordinary new chat begins without a Workflow, also after one that was
	// opened for a Workflow and left.
	clickNamed(t, tt, ui.RoleTab, tx.FlowTitle())
	waitTasks(t, tt, "the page again", func() bool { return wl().InWorkflows() && flowButtonShows(tt, tx.FlowListStart()) })
	clickNamed(t, tt, ui.RoleButton, tx.FlowListStart())
	waitTasks(t, tt, "the Workflow on", func() bool { return wl().Side() == "" && pane().Flow.On })
	a.chatCtrl().AgentCreateSession("proj-1", "")
	settleTasks(tt)
	if pane().Flow.On || !flowButtonShows(tt, tx.FlowTitle()) {
		t.Fatalf("an ordinary new chat begins with a Workflow: %v", tt.Texts())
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
	clickNamed(t, tt, ui.RolePopUpButton, tx.FlowWordDevelopment())
	clickNamed(t, tt, ui.RoleButton, tx.FlowWordResearch())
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
