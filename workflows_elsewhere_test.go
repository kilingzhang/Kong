//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	chat "kong/internal/ui/chat"
)

// TestAWorkflowOfAProjectElsewhereStartsThere presses Start on a Workflow that
// a project on another computer keeps: the message box opens in that project,
// and its project can be changed with the Workflow and the words kept.
func TestAWorkflowOfAProjectElsewhereStartsThere(t *testing.T) {
	a, gw, tt, tx, h := flowStartApp(t)
	const away, name, words = "build-box", "Import the tables", "Import the tables of May"
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{{ID: away, HostID: "hostid:" + away, Label: away}}
	a.gw.Nodes[away] = &meshNodeState{ServerConnState: serverConnState{Record: a.gw.Hosts[0], Connected: true}}
	a.gw.Mu.Unlock()
	own := agentproto.FlowTemplate{ID: "wf_away", Home: away, Project: &agentproto.IssueProject{ID: "p-lab", Name: "Lab"}, Name: name, Version: 1, Drawing: flow.BuiltIn()[0].Drawing}
	gw.HandleNode(away, "agent.flow.shelf", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.FlowShelfOutput{Templates: append([]agentproto.FlowTemplate{own}, flow.BuiltIn()...)}, nil
	})
	gw.HandleNode(away, "agent.flow.template.get", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.FlowTemplateOutput{Template: own}, nil
	})
	a.gwMgr().RecordServerAgentIndex(away, agentproto.IndexSnapshot{Projects: []agentproto.Project{
		{ID: "p-lab", Name: "Lab", RootPath: "/srv/lab"}, {ID: "p-tools", Name: "Tools", RootPath: "/srv/tools"},
	}})
	for _, id := range []string{"proj-2", qualifyServerEntityID(away, "p-tools")} {
		a.prefs.Composer.NoteProjectUsed(id, time.Now().Add(-time.Hour))
	}
	settleTasks(tt)

	cc, wl := a.chatCtrl(), a.wsCtrl().EnsureLayout
	pane := func() (*chat.PaneView, string) {
		blk := wl().Blocks[wl().ActiveWindow().FocusedBlockID]
		proj, _ := cc.AgentPaneProject(blk)
		return cc.State.EnsurePaneView(blk.ID), proj.ID
	}
	clickNamed(t, tt, ui.RoleTab, tx.FlowTitle())
	waitTasks(t, tt, "the Workflow of the other computer", func() bool { return tt.HasText(name) })
	clickNamed(t, tt, ui.RoleButton, name)
	settleTasks(tt)
	shotTasks(tt, "elsewhere-page")
	clickNamed(t, tt, ui.RoleButton, tx.FlowStart())
	waitTasks(t, tt, "the message box", func() bool { return wl().Side() == "" && tt.HasText(tx.FlowBoxPlaceholder(name)) })
	if _, in := pane(); in != qualifyServerEntityID(away, "p-lab") {
		t.Fatalf("the start goes to %q", in)
	}
	tt.Type(words)
	settleTasks(tt)
	shotTasks(tt, "elsewhere-start")

	for _, to := range []struct{ from, row, id string }{
		{away + " › Lab", "Tools", qualifyServerEntityID(away, "p-tools")},
		{away + " › Tools", "Website", "proj-2"},
	} {
		clickNamed(t, tt, ui.RolePopUpButton, to.from)
		settleTasks(tt)
		shotTasks(tt, "elsewhere-pick-"+to.row)
		clickNamed(t, tt, ui.RoleListItem, to.row)
		settleTasks(tt)
		pv, in := pane()
		if in != to.id || !pv.Flow.On || pv.Flow.Pick.ID != own.ID || pv.Draft != words || !tt.HasText(name) {
			t.Fatalf("after picking %s the box is in %q with %+v and %q: %v", to.row, in, pv.Flow, pv.Draft, strings.Join(tt.Texts(), " | "))
		}
		shotTasks(tt, "elsewhere-in-"+to.row)
	}
	// The picker has it too, as the one that is on.
	clickNamed(t, tt, ui.RolePopUpButton, name)
	settleTasks(tt)
	shotTasks(tt, "elsewhere-picker")
	if n := strings.Count(strings.Join(tt.Texts(), "\n"), name); n < 2 || !strings.Contains(strings.Join(tt.Texts(), "\n"), "Lab · "+away) {
		t.Fatalf("the picker lacks the Workflow of the other project: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	settleTasks(tt)

	// It is what runs in the project the chat was turned to.
	if !tt.HasText(tx.FlowCarryFrom(away)) {
		t.Fatalf("the box does not say that the Workflow comes along: %v", tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, tx.FlowStart())
	call := h.wait(t, "session.create")
	for _, want := range []string{`"project_id":"proj-2"`, `"template":"` + own.ID + `"`, `"template_home":"hostid:` + away + `"`, `"drawing":{`, `"prompt":"` + words + `"`} {
		if !strings.Contains(call, want) {
			t.Fatalf("the start lacks %s: %s", want, call)
		}
	}
	waitTasks(t, tt, "the chat with its run", func() bool { return tt.HasText(words) && func() bool { pv, _ := pane(); return !pv.Flow.On }() })
	shotTasks(tt, "elsewhere-started")
}

// TestAWorkflowStaysWithItsChat leaves a new chat that has a Workflow on: the
// chat that shows next has none, and the new chat still has it, with its words.
func TestAWorkflowStaysWithItsChat(t *testing.T) {
	a, _, tt, tx, _ := flowStartApp(t)
	const words = "Compare the two clients"
	cc, wl := a.chatCtrl(), a.wsCtrl().EnsureLayout
	pane := func() *chat.PaneView { return cc.State.EnsurePaneView(wl().ActiveWindow().FocusedBlockID) }
	(&workflowsUIHost{a: a}).StartRun(localServerID, "proj-2", agentchat.FlowPick{ServerID: localServerID, ID: flow.BuiltInResearch})
	settleTasks(tt)
	tt.Type(words)
	settleTasks(tt)

	cc.BindActivePaneToSession("sess-1")
	settleTasks(tt)
	if pv := pane(); pv.Flow.On || tt.HasText(tx.FlowBoxPlaceholder(tx.FlowWordResearch())) {
		t.Fatalf("a chat has the Workflow of the new one: %+v, %v", pv.Flow, tt.Texts())
	}
	cc.NavigateHistory(-1)
	settleTasks(tt)
	if pv := pane(); !pv.Flow.On || pv.Flow.Pick.ID != flow.BuiltInResearch || pv.Draft != words {
		t.Fatalf("the new chat came back with %q and %+v", pv.Draft, pv.Flow)
	}

	// The same for a chat that goes on, whose next message hands its work over.
	cc.BindActivePaneToSession("sess-1")
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.FlowTitle())
	waitTasks(t, tt, "the Workflow in the chat", func() bool { return pane().Flow.On })
	cc.AgentCreateSession("proj-1", "")
	settleTasks(tt)
	if pane().Flow.On {
		t.Fatal("a new chat has the Workflow of the chat before it")
	}
	cc.BindActivePaneToSession("sess-1")
	settleTasks(tt)
	if !pane().Flow.On {
		t.Fatal("the chat lost its Workflow")
	}
}
