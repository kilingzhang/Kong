//go:build !ios && !android

package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/ui/kit"
)

// said has a chat change a Workflow as its agent would: the Workflow is kept as
// its next version, and the chat stands beside it from there.
func (h *flowHome) said(t *testing.T, a *app, session string, tpl agentproto.FlowTemplate, news map[string]string) agentproto.FlowTemplate {
	t.Helper()
	h.mu.Lock()
	tpl.By, tpl.News = &agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: session}, news
	tpl = h.keep(tpl)
	h.mu.Unlock()
	snap := a.chatCtrl().State.Index
	snap.Sessions = slices.Clone(snap.Sessions)
	i := slices.IndexFunc(snap.Sessions, func(s agentproto.Session) bool { return s.ID == session })
	if i < 0 {
		t.Fatalf("no chat %q", session)
	}
	snap.Sessions[i].Talk = agentproto.FlowTalk{About: agentproto.FlowTalkWorkflow, ID: tpl.ID}
	snap.Sessions[i].Status = "idle"
	snap.Revision++
	a.gwMgr().RecordLocalAgentIndex(snap)
	a.chatCtrl().HandleAgentServerEvent("agent_flow_shelf_changed", []byte("{}"))
	return tpl
}

// talkBeside is the chat beside the canvas: its session and its message box.
func talkBeside(a *app) (session, box string, shows bool) {
	blk, shows := a.wsCtrl().WorkflowTalk()
	if blk == nil {
		return "", "", false
	}
	return blk.SessionID, a.chatCtrl().State.EnsurePaneView(blk.ID).Draft, shows
}

// TestAWorkflowIsMadeInWords makes one from a sentence, has it changed in the
// chat beside the canvas, and takes the change back (docs/specs/workflows.md
// 4.8).
func TestAWorkflowIsMadeInWords(t *testing.T) {
	a, _, tt, tx, h := flowStartApp(t)
	tt.Resize(1680, 860)
	settleTasks(tt)
	place := func() string { return a.workflowsUI().Place() }
	clickNamed(t, tt, ui.RoleTab, tx.FlowTitle())
	waitTasks(t, tt, "the chat beside the canvas", func() bool {
		_, _, shows := talkBeside(a)
		return shows && tt.HasText(tx.FlowTalkChange())
	})
	shotTasks(tt, "talk-workflow")
	was := place()

	// A new one begins with what the user says.
	clickNamed(t, tt, ui.RoleButton, tx.FlowNew())
	waitTasks(t, tt, "the empty canvas", func() bool {
		return place() == "new\n"+localServerID && tt.HasText(tx.FlowMakeTitle()) && tt.HasText(tx.FlowTalkMake())
	})
	shotTasks(tt, "talk-new")
	clickNamed(t, tt, ui.RoleButton, tx.FlowMakeNotes())
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.FlowMakeMail())
	settleTasks(tt)
	if _, box, _ := talkBeside(a); box != tx.FlowMakeMail() {
		t.Fatalf("the message box has %q", box)
	}
	shotTasks(tt, "talk-new-words")
	tt.Key(0, ui.KeyEnter)
	call := h.wait(t, "session.create")
	if !strings.Contains(call, `"flow_talk":{"about":"new"`) || strings.Contains(call, "workspace_strategy") {
		t.Fatalf("the chat was made with %s", call)
	}
	waitTasks(t, tt, "the word that it is being drawn", func() bool { return tt.HasText(tx.FlowMakeBusy()) })
	shotTasks(tt, "talk-new-busy")
	chat, _, _ := talkBeside(a)

	// Its agent keeps it, and the page has it.
	small := flow.BuiltIn()[slices.IndexFunc(flow.BuiltIn(), func(t agentproto.FlowTemplate) bool { return t.ID == flow.BuiltInSmallFix })]
	first := h.said(t, a, chat, agentproto.FlowTemplate{Name: "Reply to mail", About: "Read, draft, and ask", Drawing: small.Drawing.Clone()}, nil)
	made := "workflow\n" + localServerID + "\n" + first.ID
	waitTasks(t, tt, "the new Workflow", func() bool { return place() == made && flowFieldHolds(tt, "Reply to mail") })
	if now, _, _ := talkBeside(a); now != chat || !tt.HasText(tx.FlowTalkChange()) {
		t.Fatalf("beside the new Workflow stands the chat %q", now)
	}
	shotTasks(tt, "talk-made")

	// It changes it, and the change can be taken back at a press.
	next := first
	next.Changed = "A second pair of eyes looks before it goes on"
	next.Drawing = first.Drawing.Clone()
	next.Drawing.Nodes = append(next.Drawing.Nodes, agentproto.FlowNode{ID: "eyes", Kind: agentproto.FlowNodeReview, Name: "Second look", Work: "Read it as the one who gets it."})
	next.Drawing.Wires = append(next.Drawing.Wires,
		agentproto.FlowWire{ID: "to-eyes", From: "build", Exit: agentproto.FlowExitOK, To: "eyes"}, agentproto.FlowWire{ID: "from-eyes", From: "eyes", Exit: agentproto.FlowExitNo, To: "build"})
	h.said(t, a, chat, next, map[string]string{"eyes": agentproto.FlowFitAdded})
	waitTasks(t, tt, "the news", func() bool { return tt.HasText(next.Changed) })
	shotTasks(tt, "talk-news")
	clickNamed(t, tt, ui.RoleButton, tx.FlowUndo())
	if got := h.wait(t, "flow.template.save"); strings.Contains(got, `"id":"eyes"`) || !strings.Contains(got, `"id":"`+first.ID+`"`) {
		t.Fatalf("the change was taken back with %s", got)
	}
	waitTasks(t, tt, "the news gone", func() bool { return !tt.HasText(next.Changed) })

	// Another Workflow has another chat, whose words wait there.
	clickNamed(t, tt, ui.RoleButton, tx.FlowWordWriting())
	waitTasks(t, tt, "another chat", func() bool { now, _, _ := talkBeside(a); return now == "" })
	clickNamed(t, tt, ui.RoleTextField, tx.FlowTalkChange())
	tt.Type("Shorter, please")
	settleTasks(tt)
	a.workflowsUI().Show(made)
	waitTasks(t, tt, "the first chat", func() bool { now, box, _ := talkBeside(a); return now == chat && box == "" })
	a.workflowsUI().Show(was)
	waitTasks(t, tt, "a third one", func() bool { now, box, _ := talkBeside(a); return now == "" && box == "" })
	clickNamed(t, tt, ui.RoleButton, tx.FlowWordWriting())
	waitTasks(t, tt, "the words that waited", func() bool { _, box, _ := talkBeside(a); return box == "Shorter, please" })
}

// TestTheChatOfARunStandsBesideIt shows a run that a chat started: its own chat
// stands beside the canvas. One the user shuts stays shut until they want it.
func TestTheChatOfARunStandsBesideIt(t *testing.T) {
	a, _, tt, tx, h := flowStartApp(t)
	tt.Resize(1680, 860)
	h.mu.Lock()
	run, err := h.begin(agentproto.FlowBegin{Change: "one", Template: flow.BuiltInDevelopment, ProjectID: "proj-1", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: "sess-1"}, Wanted: "Sign in with a passkey"})
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	h.finish(t, run.ID, "Two items.")
	clickNamed(t, tt, ui.RoleTab, tx.FlowTitle())
	waitTasks(t, tt, "the chat of the run", func() bool { now, _, shows := talkBeside(a); return shows && now == "sess-1" })
	h.mu.Lock()
	err = h.act(agentproto.FlowAct{Flow: run.ID, Do: agentproto.FlowDoAnswer, Exit: agentproto.FlowExitOK})
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	h.tell(h.state(run.ID).FlowSummary)
	waitTasks(t, tt, "what to write", func() bool { return tt.HasText(tx.FlowTalkChange()) })
	shotTasks(tt, "talk-run")
	if flowButtonShows(tt, tx.FlowTalk()) {
		t.Fatal("a button leads to a chat that is in sight")
	}

	ws := a.wsCtrl()
	blk, _ := ws.WorkflowTalk()
	if !a.chatCtrl().Host.CloseRightPanelSubBlock(blk.ID) || !a.prefs.Workflows.TalkShut {
		t.Fatal("the chat that was shut is not remembered as shut")
	}
	settleTasks(tt)
	a.workflowsUI().ShowWorkflow(localServerID, flow.BuiltInWriting)
	settleTasks(tt)
	if now, _ := ws.WorkflowTalk(); now != nil {
		t.Fatal("the chat came back by itself")
	}
	shotTasks(tt, "talk-shut")
	clickNamed(t, tt, ui.RoleButton, tx.FlowTalk())
	waitTasks(t, tt, "the chat", func() bool { _, _, shows := talkBeside(a); return shows && tt.HasText(tx.FlowTalkChange()) })
	if a.prefs.Workflows.TalkShut {
		t.Fatal("the chat the user asked for counts as shut")
	}
	if got := ws.EnsureLayout().Side(); got != kit.WindowKindWorkflows {
		t.Fatalf("the app is on %q", got)
	}
}

// TestPhoneMakesAWorkflowInWords does it on a phone: the chat is a screen, with
// the sentences to begin with under its message box and the way to the Workflow
// over it once that is there. Drawing it by hand is a press away.
func TestPhoneMakesAWorkflowInWords(t *testing.T) {
	a, tt, tx, h := flowPhoneApp(t)
	ws := a.wsCtrl()
	page := func() {
		t.Helper()
		a.workflowsUI().Show("")
		a.showSide(kit.WindowKindWorkflows)
		waitTasks(t, tt, "the page", func() bool { return flowButtonShows(tt, tx.FlowListFlows()) })
		clickNamed(t, tt, ui.RoleButton, tx.FlowListFlows())
		waitTasks(t, tt, "the Workflows", func() bool { return flowButtonShows(tt, tx.FlowNew()) })
	}
	page()
	clickNamed(t, tt, ui.RoleButton, tx.FlowNew())
	waitTasks(t, tt, "the chat", func() bool { return !ws.NavA.PhoneOnSessionList && flowButtonShows(tt, tx.FlowMakeMail()) })
	shotTasks(tt, "phone-talk-new")
	clickNamed(t, tt, ui.RoleButton, tx.FlowMakeTests())
	waitTasks(t, tt, "the words", func() bool {
		return focusedPane(a).Draft == tx.FlowMakeTests() && !flowButtonShows(tt, tx.FlowMakeMail())
	})
	shotTasks(tt, "phone-talk-words")
	clickNamed(t, tt, ui.RoleButton, tx.AgentSend())
	if call := h.wait(t, "session.create"); !strings.Contains(call, `"flow_talk":{"about":"new"`) {
		t.Fatalf("the chat was made with %s", call)
	}
	waitTasks(t, tt, "the chat", func() bool {
		return a.wsCtrl().EnsureLayout().Blocks[ws.EnsureLayout().ActiveWindow().FocusedBlockID].SessionID != ""
	})
	small := flow.BuiltIn()[slices.IndexFunc(flow.BuiltIn(), func(t agentproto.FlowTemplate) bool { return t.ID == flow.BuiltInSmallFix })]
	made := h.said(t, a, "sess-new-1", agentproto.FlowTemplate{Name: "Mend the tests", About: "One by one, until all pass", Drawing: small.Drawing.Clone()}, nil)
	way := tx.FlowTitle() + " " + made.Name + " " + tx.FlowTalkOpen()
	waitTasks(t, tt, "the way to the Workflow", func() bool { return flowButtonShows(tt, way) })
	if !focusedPane(a).CompFocus.ComposerFocused {
		t.Error("the keyboard went as the chat began")
	}
	shotTasks(tt, "phone-talk-made")

	made.Changed, made.Drawing = "Asks before it merges", made.Drawing.Clone()
	h.said(t, a, "sess-new-1", made, map[string]string{"accept": agentproto.FlowFitChanged})
	waitTasks(t, tt, "the news in the chat", func() bool { return tt.HasText(made.Changed) })
	clickNamed(t, tt, ui.RoleButton, way)
	waitTasks(t, tt, "the Workflow", func() bool {
		return ws.EnsureLayout().InWorkflows() && tt.HasText(tx.FlowNewsChanged()) && flowButtonShows(tt, tx.FlowUndo())
	})
	shotTasks(tt, "phone-talk-news")
	// Its chat is a press away.
	clickNamed(t, tt, ui.RoleButton, tx.FlowTalk())
	waitTasks(t, tt, "the chat again", func() bool { return ws.EnsureLayout().Side() == "" && flowButtonShows(tt, way) })

	page()
	clickNamed(t, tt, ui.RoleButton, tx.FlowNew())
	waitTasks(t, tt, "another chat", func() bool { return flowButtonShows(tt, tx.FlowMakeByHand()) })
	clickNamed(t, tt, ui.RoleButton, tx.FlowMakeByHand())
	if got := h.wait(t, "flow.template.save"); !strings.HasSuffix(got, `"changed":"Made the Workflow."}`) {
		t.Fatalf("the Workflow was made with %s", got)
	}
	waitTasks(t, tt, "the Workflow to draw", func() bool {
		return ws.EnsureLayout().InWorkflows() && !ws.NavA.PhoneOnSessionList && flowFieldHolds(tt, tx.FlowWordNewWorkflow())
	})
	shotTasks(tt, "phone-talk-by-hand")
}
