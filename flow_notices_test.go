package main

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/ui/kit"
)

// TestANoticeLeadsToTheRunThatNeedsTheUser: a run that a schedule started asks
// the user. The app its computer picked says what it is about, a press opens the
// run, and the notice goes once the run goes on. The system's notification and
// the phone's alert lead there too, also before the run is here.
func TestANoticeLeadsToTheRunThatNeedsTheUser(t *testing.T) {
	a, _, tt, tx, h := flowStartApp(t)
	f, err := h.begin(agentproto.FlowBegin{
		Change: "nightly", Template: flow.BuiltInDevelopment, Wanted: "The line height on the phone is 1.6.", ProjectID: "proj-1",
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerSchedule, ID: "stask-1", Title: "手机上的行距"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.finish(t, f.ID, "Two items.")
	settleTasks(tt)
	send := func(n agentproto.FlowNotice) {
		raw, _ := json.Marshal(n)
		a.chatCtrl().HandleAgentServerEvent("agent_flow_notice", raw)
		settleTasks(tt)
	}
	words := tx.FlowNotice(false, "行距改成 1.6，和电脑一致")
	notice := agentproto.FlowNotice{Flow: f.ID, Title: "手机上的行距", Says: "行距改成 1.6，和电脑一致"}

	// Another app was picked: this one stays quiet.
	notice.ClientIDs = []string{"somebody-else"}
	if send(notice); tt.HasText(words) {
		t.Fatal("an app that was not picked shows the notice")
	}
	notice.ClientIDs = []string{a.bots().ClientID()}
	send(notice)
	if !tt.HasText(words) || !tt.HasText("手机上的行距") {
		t.Fatalf("the notice is missing: %v", tt.Texts())
	}
	shotTasks(tt, "flow-notice")
	if got := a.runInFront(); got != "" {
		t.Fatalf("beside a chat, the run in front is %q", got)
	}
	clickNamed(t, tt, ui.RoleButton, tx.FlowNoticeOpen())
	shows := func() bool { return a.wsCtrl().EnsureLayout().InWorkflows() && a.runInFront() == f.ID }
	waitTasks(t, tt, "the run", shows)
	if tt.HasText(words) {
		t.Fatal("the notice stays over the run it led to")
	}
	a.subsystems.botNotices.reportedRun = a.runInFront()
	if front := a.chatInFront(); front.Subject != agentproto.Subject(agentproto.SubjectFlow, f.ID) {
		t.Fatalf("the computers are told that %+v is in front", front)
	}

	// The answer given elsewhere takes it back.
	a.showSide(kit.WindowKindTasks)
	send(notice)
	if !tt.HasText(words) {
		t.Fatal("the next question is not told")
	}
	send(agentproto.FlowNotice{Flow: f.ID, Clear: true})
	if tt.HasText(words) {
		t.Fatal("the notice stays after the answer")
	}

	// The phone's alert, and the system's notification, which leads the same
	// way once it has the main window.
	a.handleOpenURL(flowLinkPrefix + f.ID)
	waitTasks(t, tt, "the run from the phone's alert", shows)
	if run, bot := flowAlertLink("flow_1a2b"), flowAlertLink("bot_1"); run != "kong://flow/flow_1a2b" || bot != "" {
		t.Fatalf("the alert of a run leads to %q, that of a bot to %q", run, bot)
	}
	a.showSide(kit.WindowKindTasks)
	a.openRunWhenHere("flow_later")
	settleTasks(tt)
	if a.wsCtrl().EnsureLayout().InWorkflows() || a.subsystems.botNotices.openRun != "flow_later" {
		t.Fatal("a run that is not here yet is not waited for")
	}
}
