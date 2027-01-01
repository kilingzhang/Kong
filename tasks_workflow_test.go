//go:build !ios && !android

package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/ui/kit"
)

// TestATaskIsHandedToAWorkflow hands a task to a Workflow from its page,
// follows the run there, answers what it asks, and goes to its canvas and
// back (docs/specs/tasks.md 10.5).
func TestATaskIsHandedToAWorkflow(t *testing.T) {
	// The computer answers for its Workflows before the app first asks: the
	// tasks need the runs to say what they are doing.
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	flows := serveFlows(gw)
	tasks := serveTasks(t, a, gw, tt)
	serveFlowChats(a, gw, flows)
	hear := func(event string, v any) {
		t.Helper()
		raw, _ := json.Marshal(v)
		if !a.chatCtrl().HandleAgentServerEvent(event, raw) {
			t.Errorf("the app did not take %s", event)
		}
	}
	flows.tell = func(s agentproto.FlowSummary) { hear("agent_flow_changed", s) }
	settleTasks(tt)
	layout := a.wsCtrl().EnsureLayout
	const title = "The phone app closes after signing in"

	clickNamed(t, tt, ui.RoleTab, tx.IssuesTitle())
	settleTasks(tt)
	box, ok := tt.Find(title)
	if !ok {
		t.Fatalf("no task to press; texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
	// A task that no Workflow works on offers one.
	waitTasks(t, tt, "the offer", func() bool { return a.issuesUI().Shown() == "i1" && flowButtonShows(tt, tx.FlowHandOver()) })
	if tt.HasText(tx.IssueWorking()) {
		t.Fatalf("the task works before anything was started: %v", tt.Texts())
	}
	shotTasks(tt, "root-task-offer")

	// A press opens the message box of a chat of the task beside it, with the
	// task's name in it and the Workflow for development work on. Return starts.
	clickNamed(t, tt, ui.RoleButton, tx.FlowHandOver())
	waitTasks(t, tt, "the message box", func() bool {
		pv := a.chatCtrl().State.Panes[a.wsCtrl().DraftBesideTasks()]
		return pv != nil && pv.Flow.On && pv.Draft == title && flowButtonShows(tt, tx.FlowStart()) && tt.HasText(tx.FlowWordDevelopment())
	})
	shotTasks(tt, "root-task-hand-over")
	clickNamed(t, tt, ui.RoleButton, tx.FlowStart())
	began := flows.wait(t, "session.create")
	for _, want := range []string{
		`"issue":{"device":"` + taskTestDevice + `","id":"i1"`, `"template":"` + flow.BuiltInDevelopment + `"`, `"prompt":"` + title + `"`, `"project_id":"proj-1"`,
	} {
		if !strings.Contains(began, want) {
			t.Fatalf("the start lacks %s: %s", want, began)
		}
	}
	// The task shows the run, and so does its chat beside it.
	waitTasks(t, tt, "the run on the task", func() bool {
		return flowButtonShows(tt, tx.FlowPhoneCanvas()) && flowButtonShows(tt, tx.FlowWordPlan()) && flowButtonShows(tt, tx.FlowTitle()+" "+tx.FlowWordDevelopment())
	})
	if !layout().InTasks() || a.issuesUI().Shown() != "i1" || flowButtonShows(tt, tx.FlowHandOver()) {
		t.Fatalf("after the start the app is on %q with task %q", layout().Side(), a.issuesUI().Shown())
	}
	shotTasks(tt, "root-task-chat")
	id := ""
	for run := range flows.runs {
		id = run
	}

	// Its computer links the run to the task, as it does when a run begins.
	// The task is at work from what the app knows of the run, and the run
	// shows in its own part only.
	tasks.mu.Lock()
	err := tasks.add("i1", agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
		Resource: agentproto.Resource{Kind: agentproto.ResourceFlow, Device: taskTestDevice, ID: id}, Relation: agentproto.RelationWorksOn, From: agentproto.LinkFromRequest,
		ResourceSeen: agentproto.ResourceSeen{Title: "Development", State: agentproto.SeenIdle},
	}})
	now := tasks.view("i1").IssueSummary
	tasks.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	hear("agent_issue_changed", now)
	waitTasks(t, tt, "the task at work", func() bool { return tt.HasText(tx.IssueWorking()) })
	texts := strings.Join(tt.Texts(), "\n")
	links, activity := strings.Index(texts, "\n"+tx.IssueLinks()+"\n"), strings.Index(texts, "\n"+tx.IssueTimeline()+"\n")
	if links < 0 || activity < links || strings.Contains(texts[links:activity], tx.FlowWordDevelopment()) {
		t.Fatalf("the run is listed among the links: %v", tt.Texts())
	}
	if !tt.HasText(tx.IssueFlowBegan(tx.FlowWordDevelopment())) {
		t.Fatalf("the timeline does not tell that the task was handed over: %v", tt.Texts())
	}
	shotTasks(tt, "root-task-running")

	// The plan is written and the run asks. The task waits for the user, and
	// the answer is given where the task is.
	flows.finish(t, id, "Two items.")
	waitTasks(t, tt, "the question", func() bool { return flowButtonShows(tt, tx.FlowYesPlan()) && tt.HasText(tx.IssueWaiting()) })
	shotTasks(tt, "root-task-asks")
	clickNamed(t, tt, ui.RoleButton, tx.FlowYesPlan())
	if act := flows.wait(t, "flow.act"); !strings.Contains(act, `"do":"answer"`) || !strings.Contains(act, `"node":"agree"`) {
		t.Fatalf("the answer sent %s", act)
	}
	waitTasks(t, tt, "the work after the answer", func() bool { return !flowButtonShows(tt, tx.FlowYesPlan()) && tt.HasText(tx.IssueWorking()) })

	// The small map leads to the canvas of the run, and the way back to the
	// task.
	clickNamed(t, tt, ui.RoleButton, tx.FlowPhoneCanvas())
	waitTasks(t, tt, "the canvas", func() bool { return layout().InWorkflows() && tt.HasText(tx.FlowCanvas()) })
	if got := a.workflowsUI().Place(); got != "run\n"+id {
		t.Fatalf("the Workflow side shows %q", got)
	}
	if !a.chatCtrl().NavigateHistory(-1) {
		t.Fatal("there is no way back")
	}
	settleTasks(tt)
	if !layout().InTasks() || a.issuesUI().Shown() != "i1" {
		t.Fatalf("the way back leads to %q with task %q", layout().Side(), a.issuesUI().Shown())
	}
}

// TestPhoneTaskShowsItsWorkflow hands a task to a Workflow on the phone: the
// task's screen shows the run, and its map opens the run as a screen. Going
// back from there leads to the task, and from the task to the Tasks tab.
func TestPhoneTaskShowsItsWorkflow(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	flows := serveFlows(gw)
	serveTasks(t, a, gw, tt)
	serveFlowChats(a, gw, flows)
	flows.tell = func(s agentproto.FlowSummary) {
		raw, _ := json.Marshal(s)
		a.chatCtrl().HandleAgentServerEvent("agent_flow_changed", raw)
	}
	ws := a.wsCtrl()
	tt.Frame()
	clickNamed(t, tt, ui.RoleTab, tx.IssuesTitle())
	settleTasks(tt)
	box, ok := tt.Find("The phone app closes after signing in")
	if !ok {
		t.Fatalf("no task to press; texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
	waitTasks(t, tt, "the offer", func() bool { return a.issuesUI().Shown() == "i1" && flowButtonShows(tt, tx.FlowHandOver()) })
	shotTasks(tt, "phone-task-offer")
	clickNamed(t, tt, ui.RoleButton, tx.FlowHandOver())
	waitTasks(t, tt, "the message box", func() bool {
		pv := a.chatCtrl().State.Panes[ws.DraftBesideTasks()]
		return pv != nil && pv.Flow.On && pv.Draft != "" && flowButtonShows(tt, tx.FlowStart()) && tt.HasText(tx.FlowWordDevelopment())
	})
	shotTasks(tt, "phone-task-hand-over")
	clickNamed(t, tt, ui.RoleButton, tx.FlowStart())
	if began := flows.wait(t, "session.create"); !strings.Contains(began, `"id":"i1"`) {
		t.Fatalf("the start names no task: %s", began)
	}
	line := tx.FlowTitle() + " " + tx.FlowWordDevelopment()
	waitTasks(t, tt, "the run in its chat", func() bool { return flowButtonShows(tt, line) })
	shotTasks(tt, "phone-task-chat")
	// The way back leads to the task, which shows the run.
	clickNamed(t, tt, ui.RoleButton, tx.NavBack())
	waitTasks(t, tt, "the run on the task", func() bool {
		return flowButtonShows(tt, tx.FlowPhoneCanvas()) && flowButtonShows(tt, tx.FlowWordPlan())
	})
	shotTasks(tt, "phone-task-running")

	// The map opens the run as a screen of the Workflow page.
	clickNamed(t, tt, ui.RoleButton, tx.FlowPhoneCanvas())
	waitTasks(t, tt, "the run as a screen", func() bool { return ws.EnsureLayout().InWorkflows() && tt.HasText(tx.FlowPause()) })
	if ws.NavA.PhoneOnSessionList {
		t.Fatalf("the run does not show as a screen: %v", tt.Texts())
	}
	shotTasks(tt, "phone-task-run")
	const task = "The phone app closes after signing in"
	taskShows := func() bool {
		return !ws.NavA.PhoneOnSessionList && ws.EnsureLayout().InTasks() && a.issuesUI().Shown() == "i1" && flowButtonShows(tt, tx.FlowPhoneCanvas()) && flowButtonShows(tt, tx.FlowWordPlan())
	}
	clickNamed(t, tt, ui.RoleButton, tx.NavBack())
	waitTasks(t, tt, "the task behind the run", taskShows)

	// The run leads to its task too, which is where it was opened from: there
	// is one way back from there, not a longer one.
	clickNamed(t, tt, ui.RoleButton, tx.FlowPhoneCanvas())
	waitTasks(t, tt, "the run again", func() bool { return ws.EnsureLayout().InWorkflows() && tt.HasText(tx.FlowPause()) })
	// So does the chat of a node, which leads back to the run.
	clickNamed(t, tt, ui.RoleButton, tx.FlowWordPlan())
	settleTasks(tt)
	var open ui.Rect
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleButton && n.Name == tx.FlowOpenSession() {
			open = n.Bounds // the last one is among what can be done with the node
		}
	}
	tt.ClickAt(ui.Point{X: open.X + open.W/2, Y: open.Y + open.H/2})
	waitTasks(t, tt, "the chat of the node", func() bool { return !ws.NavA.PhoneOnSessionList && ws.EnsureLayout().Side() == "" })
	clickNamed(t, tt, ui.RoleButton, tx.NavBack())
	waitTasks(t, tt, "the run behind the chat", func() bool {
		return !ws.NavA.PhoneOnSessionList && ws.EnsureLayout().InWorkflows() && tt.HasText(tx.FlowPause())
	})
	clickNamed(t, tt, ui.RoleButton, tx.FlowOwnerOpenNamed("T-1 · Fake Gateway"))
	waitTasks(t, tt, "the task the run names", taskShows)
	if n := len(ws.PhoneShell.Way); n != 0 {
		t.Fatalf("%d screens lie under the task", n)
	}
	clickNamed(t, tt, ui.RoleButton, tx.NavBack())
	settleTasks(tt)
	if !ws.NavA.PhoneOnSessionList || ws.PhoneShell.Tab != kit.PhoneTabTasks || ws.PhoneShell.WorkflowsPage || !tt.HasText("New screenshots for the website") {
		t.Fatalf("back from the task the phone is on tab %v, Workflow page %v: %v", ws.PhoneShell.Tab, ws.PhoneShell.WorkflowsPage, tt.Texts())
	}

	// From the list of the runs the way back is that list, also after the task
	// of the run was looked at and left.
	clickNamed(t, tt, ui.RoleButton, tx.FlowTitle())
	waitTasks(t, tt, "the list of runs", func() bool { return tt.HasText(tx.FlowListWaiting()) || tt.HasText(tx.FlowListRunning()) })
	clickNamed(t, tt, ui.RoleButton, task)
	waitTasks(t, tt, "the run from the list", func() bool { return !ws.NavA.PhoneOnSessionList && ws.EnsureLayout().InWorkflows() })
	clickNamed(t, tt, ui.RoleButton, tx.FlowOwnerOpenNamed("T-1 · Fake Gateway"))
	waitTasks(t, tt, "the task of the run", taskShows)
	clickNamed(t, tt, ui.RoleButton, tx.NavBack())
	waitTasks(t, tt, "the run behind the task", func() bool { return !ws.NavA.PhoneOnSessionList && ws.EnsureLayout().InWorkflows() })
	clickNamed(t, tt, ui.RoleButton, tx.NavBack())
	settleTasks(tt)
	if !ws.NavA.PhoneOnSessionList || !ws.PhoneShell.WorkflowsPage {
		t.Fatalf("back from the run the phone is on tab %v, Workflow page %v: %v", ws.PhoneShell.Tab, ws.PhoneShell.WorkflowsPage, tt.Texts())
	}
}

// TestPhoneRunSwipesBackToItsTask has the run of a task come in over the task,
// as a task does over the list, and leave the same way: with the arrow, or
// under a finger that shows the task below.
func TestPhoneRunSwipesBackToItsTask(t *testing.T) {
	a, gw, still, tx := newMobileHomeTestApp(t)
	flows := serveFlows(gw)
	serveTasks(t, a, gw, still)
	still.Frame()
	begun, err := flows.begin(agentproto.FlowBegin{Template: flow.BuiltInDevelopment, Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: taskTestDevice, ID: "i1"}, Name: "The phone app closes after signing in"})
	if err != nil {
		t.Fatal(err)
	}
	a.flows().ForgetServers() // the window read the runs before there was one
	f, ws := newPhoneFinger(a, 844), a.wsCtrl()
	clickNamed(t, f.tt, ui.RoleTab, tx.IssuesTitle())
	settle := func() { settleTasks(f.tt); f.frames(40) }
	settle()
	const about = "It happens now and then."
	box, ok := f.tt.Find("The phone app closes after signing in")
	if !ok {
		t.Fatalf("no task to press; texts=%v", f.tt.Texts())
	}
	f.tt.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
	settle()
	run := tx.FlowOwnerOpenNamed("T-1 · Fake Gateway") // the way to its task, which only the run's screen has
	both := func() bool { return f.tt.HasText(about) && f.tt.HasText(run) }
	atRun := func() bool {
		return !ws.NavA.PhoneOnSessionList && ws.EnsureLayout().InWorkflows() && !f.tt.HasText(about)
	}
	atTask := func() bool {
		return !ws.NavA.PhoneOnSessionList && ws.EnsureLayout().InTasks() && !f.tt.HasText(run)
	}
	dir := os.Getenv("KONG_RENDER_DIR")
	for _, from := range pageSwipes {
		a.openRun(begun.ID)
		f.frames(7)
		if !both() {
			t.Fatalf("the run does not come in over the task: %v", f.tt.Texts())
		}
		savePhoneSnapshotPNG(t, dir, "slide-task-run", f.tt)
		settle()
		if !atRun() {
			t.Fatalf("the run does not show: %v", f.tt.Texts())
		}
		f.drag(from.x, from.y, 150, 4)
		if !both() {
			t.Fatalf("the finger shows no task under the run: %v", f.tt.Texts())
		}
		savePhoneSnapshotPNG(t, dir, "swipe-task-run", f.tt)
		f.tt.FingerCancel()
		f.frames(30)
		if !atRun() {
			t.Fatalf("a swipe the system took away left the run: %v", f.tt.Texts())
		}
		f.swipe(from.x, from.y, from.dx, 4)
		if !atTask() {
			t.Fatalf("a swipe from %s on the run should lead to its task: %v", from.name, f.tt.Texts())
		}

		a.openRun(begun.ID)
		settle()
		clickNamed(t, f.tt, ui.RoleButton, tx.NavBack())
		f.frames(4)
		if !both() {
			t.Fatalf("the run does not leave over the task: %v", f.tt.Texts())
		}
		savePhoneSnapshotPNG(t, dir, "slide-run-task", f.tt)
		settle()
		if !atTask() {
			t.Fatalf("back from the run the phone shows %v", f.tt.Texts())
		}
	}
	f.swipe(pageSwipes[0].x, pageSwipes[0].y, pageSwipes[0].dx, 4)
	if !ws.NavA.PhoneOnSessionList || ws.PhoneShell.Tab != kit.PhoneTabTasks {
		t.Fatalf("a swipe on the task should lead to the list: %v", f.tt.Texts())
	}
}
