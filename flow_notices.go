package main

import (
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	shellui "kong/internal/ui/shell"
)

// The computer that keeps a run decides who hears that it needs the user, as
// that of a bot does for its messages (docs/specs/workflows.md 7.3). This app
// shows what it is sent, and a press leads to the run.

const (
	flowNoticePrefix = "flow-"
	// flowLinkPrefix begins the address of a run within Kong.
	flowLinkPrefix = "kong://flow/"
)

// flowAlertLink is what a tap on an alert opens that is gathered under id: a
// run, or nothing where id is not one's.
func flowAlertLink(id string) string {
	if !strings.HasPrefix(id, "flow_") {
		return ""
	}
	return flowLinkPrefix + id
}

// runInFront is the run that the page of Workflows shows, "" while the user
// looks at something else.
func (a *app) runInFront() string {
	ws := a.wsCtrl()
	wl := ws.EnsureLayout()
	if wl == nil || !wl.InWorkflows() || ws.UsesPhoneSessionRoot() && (ws.NavA.PhoneOnSessionList || !a.workflowsUI().Opened()) {
		return ""
	}
	id, ok := strings.CutPrefix(a.workflowsUI().Place(), "run\n")
	if !ok {
		return ""
	}
	return id
}

// showFlowNotice tells the user that a run needs them, or takes that back once
// it goes on.
func (a *app) showFlowNotice(n agentproto.FlowNotice) {
	id := flowNoticePrefix + n.Flow
	if n.Clear {
		a.shell().ClearActivityIfPresent(id)
		if a.winLifecycle.runtimeReady {
			removeNotification(flowNoticePrefix, n.Flow)
		}
		return
	}
	if !slices.Contains(n.ClientIDs, a.bots().ClientID()) {
		return
	}
	tx := a.msg()
	// A new question of the same run is told again.
	a.shell().ClearActivityIfPresent(id)
	a.shell().HandleActivity(shellui.ActivityEvent{
		ID: id, Message: true, Title: kit.FlowWord(tx, n.Title), Body: tx.FlowNotice(n.Paused, n.Says), Status: "blocked", KeepUntilCleared: true,
		ActionLabel: tx.FlowNoticeOpen(), OnAction: func() { a.openRun(n.Flow) },
	})
}

// askForRunAlerts asks once to let Kong alert this phone, when the user first
// sees a run there that nobody but Kong tells them about.
func (a *app) askForRunAlerts() {
	if slices.ContainsFunc(a.flows().Runs(), func(e *agentchat.FlowEntry) bool { return e.Unwatched() }) {
		a.askForPhoneAlerts()
	}
}

// openRunWhenHere shows a run whose notification was pressed, once its computer
// has sent it.
func (a *app) openRunWhenHere(id string) {
	a.subsystems.botNotices.openRun = id
	a.openNoticedRun()
	a.invalidateAllWindows()
}

func (a *app) openNoticedRun() {
	st := &a.subsystems.botNotices
	if st.openRun == "" {
		return
	}
	if e, ok := a.flows().Get(st.openRun); ok {
		st.openRun = ""
		a.openRun(e.ID)
	}
}

func (a *app) openRun(id string) {
	a.shell().ClearActivityIfPresent(flowNoticePrefix + id)
	(&settingsHost{a: a}).LeaveSettings()
	a.leads(func() {
		a.workflowsUI().ShowRun(id)
		a.showSide(kit.WindowKindWorkflows)
	})
}
