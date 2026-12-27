//go:build !ios && !android

package workflows

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// taskOwner is a task of the sample project as what a run belongs to.
var taskOwner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: "hostid:" + devRemote, ID: "T-128", Title: "手机端登录后闪退"}

// showOwner draws what a task shows of its Workflow, in a column as wide as
// the task's, with the dialogs of Workflows over it.
func showOwner(t *testing.T, a *fakeApp, w, h int, change func(*OwnerArgs)) *screen {
	t.Helper()
	ctl := newPage(a)
	s := &screen{t: t, app: a, ctl: ctl, w: w, h: h}
	s.Tester = ui.NewTesterWith(func(c *ui.Context) {
		th := c.Theme()
		p := kit.Colors(th.Dark)
		args := Args{Theme: th, Palette: p, Tx: tx, W: float32(s.w), H: float32(s.h)}
		ui.Box(c.Key("root")).Fill().Background(p.Canvas).Children(func() {
			ui.Scroll(c.Key("scroll")).Absolute().Fill().Children(func() {
				col := min(float32(s.w)-32, 700)
				ui.Column(c.Key("col")).Width(col).Margin(0, 0, 0, (float32(s.w)-col)/2).Padding(24, 0, 40, 0).Shrink(0).Children(func() {
					ui.Text(c, taskOwner.Title).FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).TextColor(p.Text)
					o := OwnerArgs{Args: args, Place: "page", Owner: taskOwner, Wanted: taskOwner.Title, ServerID: devRemote, ProjectID: "p-kong", Compact: s.w < 600}
					if change != nil {
						change(&o)
					}
					ctl.RenderOwner(c, o)
				})
			})
			ctl.RenderDialogs(c, args)
		})
	}, w, h, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: !a.moves}})
	s.settle()
	return s
}

// nodeLines are the names of the nodes the part lists, from the top.
func (s *screen) nodeLines() string {
	var names []string
	for _, n := range s.ctl.parts {
		for _, o := range n.inOrder() {
			if !o.small() {
				names = append(names, say(tx, o.Name))
			}
		}
	}
	type line struct {
		name string
		y    float32
	}
	var lines []line
	for _, node := range s.AccessAll() {
		if node.Role == ui.RoleButton && node.Bounds.W > 0 && strings.Contains(" "+strings.Join(names, " ")+" ", " "+node.Name+" ") {
			lines = append(lines, line{node.Name, node.Bounds.Y})
		}
	}
	var out []string
	for i, l := range lines {
		if i > 0 && l.y < lines[i-1].y {
			s.t.Fatalf("%s stands over %s", l.name, lines[i-1].name)
		}
		out = append(out, l.name)
	}
	return strings.Join(out, " ")
}

// taskRun is the one run of the sample task.
func (s *screen) taskRun() string {
	s.t.Helper()
	runs := s.app.store.Of(taskOwner.Kind, taskOwner.ID)
	if len(runs) != 1 {
		s.t.Fatalf("the task has %d runs", len(runs))
	}
	return runs[0].ID
}

func TestATaskIsHandedToAWorkflowFromItsPage(t *testing.T) {
	a := newFakeApp()
	s := showOwner(t, a, 1000, 900, nil)

	// A task that no Workflow works on offers one, and nothing else.
	if texts := strings.Join(s.Texts(), "|"); !strings.Contains(texts, tx.FlowHandOver()) || strings.Contains(texts, tx.FlowPhoneCanvas()) {
		t.Fatalf("texts=%q", s.Texts())
	}
	s.shot("task-offer")

	// The sheet starts with what the task is called, in its project, with the
	// Workflow for development work; another one can be picked.
	s.press(tx.FlowHandOver())
	s.shot("task-hand-over")
	st := &s.ctl.begin
	if !st.open || st.wanted != taskOwner.Title || st.server != devRemote || st.project != "p-kong" || st.tpl.ID != flow.BuiltInDevelopment {
		t.Fatalf("the sheet has %q on %s in %s with %s, open=%v", st.wanted, st.server, st.project, st.tpl.ID, st.open)
	}
	a.pick(t, "flows-workflow", tx.FlowWordSmallFix())
	s.settle()
	if st.tpl.ID != flow.BuiltInSmallFix {
		t.Fatalf("the sheet has %s after another was picked", st.tpl.ID)
	}
	a.pick(t, "flows-workflow", tx.FlowWordDevelopment())
	s.settle()

	// The run belongs to the task and is called after its Workflow. The task
	// shows it: the app stays where it is.
	a.takeCalls()
	s.press(tx.FlowStart())
	call := s.sent()
	for _, want := range []string{`"owner":{"kind":"task","device":"hostid:dev-remote","id":"T-128","title":"手机端登录后闪退"}`, `"template":"builtin:development"`, `"wanted":"手机端登录后闪退"`, `"project_id":"p-kong"`} {
		if !strings.Contains(call, want) {
			t.Errorf("the start lacks %s: %s", want, call)
		}
	}
	if strings.Contains(call, `"name"`) {
		t.Errorf("the run of a task has a name of its own: %s", call)
	}
	if a.sides != 0 || s.ctl.at.run != "" || s.ctl.begin.open {
		t.Fatalf("after the start the app turned %d times, shows %q, sheet open=%v", a.sides, s.ctl.at.run, s.ctl.begin.open)
	}
	id := s.taskRun()
	s.settle()

	// The run shows as its small map and its nodes in the order of the work,
	// without the Start and the End. Handing over is not offered beside it.
	if got, want := s.nodeLines(), "方案 你同意 实现 检查 看界面 审查 你验收 合并"; got != want {
		t.Fatalf("the nodes are %q, want %q", got, want)
	}
	if texts := strings.Join(s.Texts(), "|"); strings.Contains(texts, tx.FlowHandOver()) || !strings.Contains(texts, tx.FlowWordDevelopment()) {
		t.Fatalf("texts=%q", s.Texts())
	}
	s.shot("task-running")

	// The plan is written and the run asks: the answers stand under the node.
	a.homes[devRemote].scripts[id] = play("build").asking("agree", "accept")
	a.moved(id)
	s.settle()
	s.shot("task-asks")
	a.takeCalls()
	s.press(tx.FlowExitAgree())
	if call := s.sent(); !strings.Contains(call, `"do":"answer"`) || !strings.Contains(call, `"node":"agree"`) || !strings.Contains(call, `"exit":"ok"`) {
		t.Fatalf("the answer sent %s", call)
	}
	s.settle()
	if e, _ := a.store.Get(id); e.State != agentproto.FlowRunning {
		t.Fatalf("after the answer the run is %s", e.State)
	}

	// Pausing and going on are in the head of the part.
	s.press(tx.FlowPause())
	if call := s.sent(); !strings.Contains(call, `"do":"pause"`) {
		t.Fatalf("pause sent %s", call)
	}
	s.settle()
	s.press(tx.FlowResume())
	if call := s.sent(); !strings.Contains(call, `"do":"resume"`) {
		t.Fatalf("resume sent %s", call)
	}

	// A press on a node shows it on the canvas of the Workflow side.
	s.press("实现")
	if a.sides != 1 || s.ctl.at.run != id || s.ctl.board == nil || s.ctl.board.sel != "build" {
		t.Fatalf("the app turned %d times and shows %q", a.sides, s.ctl.at.run)
	}
	// So does the small map, with no node picked.
	s.press(tx.FlowPhoneCanvas())
	if a.sides != 2 || s.ctl.board.sel != "" {
		t.Fatalf("the app turned %d times, picked %q", a.sides, s.ctl.board.sel)
	}

	// The work is done and the user is asked to accept it. "Change it" asks
	// where the work goes back to, which the canvas does.
	a.homes[devRemote].scripts[id] = play().asking("accept")
	a.moved(id)
	s.settle()
	a.takeCalls()
	s.press(tx.FlowExitChange())
	if calls := a.takeCalls(); len(calls) != 0 || a.sides != 3 || s.ctl.back != "accept" || !s.ctl.board.full {
		t.Fatalf("change it sent %v, turned %d times, asks at %q", calls, a.sides, s.ctl.back)
	}

	// Ending the run is in the menu of the part. A run that is over is a line,
	// and the task can be handed over again.
	a.pick(t, "flow-part:page:T-128", tx.FlowEnd())
	if call := s.sent(); !strings.Contains(call, `"do":"end"`) {
		t.Fatalf("end sent %s", call)
	}
	s.settle()
	texts := strings.Join(s.Texts(), "|")
	if !strings.Contains(texts, tx.FlowHandOver()) || !strings.Contains(texts, tx.FlowRunStopped()) || strings.Contains(texts, tx.FlowPhoneCanvas()) {
		t.Fatalf("texts=%q", s.Texts())
	}
	s.shot("task-over")
	s.press(tx.FlowWordDevelopment())
	if a.sides != 4 || s.ctl.at.run != id {
		t.Fatalf("the run that is over opened %d times as %q", a.sides, s.ctl.at.run)
	}

	// A task that cannot be changed shows its runs and offers nothing.
	fixed := showOwner(t, a, 1000, 900, func(o *OwnerArgs) { o.Fixed = true })
	if texts := strings.Join(fixed.Texts(), "|"); strings.Contains(texts, tx.FlowHandOver()) || !strings.Contains(texts, tx.FlowRunStopped()) {
		t.Fatalf("texts=%q", fixed.Texts())
	}
	// One without runs shows nothing at all.
	b := newFakeApp()
	if texts := showOwner(t, b, 1000, 900, func(o *OwnerArgs) { o.Fixed = true }).Texts(); strings.Contains(strings.Join(texts, "|"), tx.FlowTitle()) {
		t.Fatalf("texts=%q", texts)
	}
}

// What a node of a task's run was told elsewhere is asked on the canvas: the
// card that sends the work back opens there once the canvas has its room.
func TestChangeItFromATaskAsksOnTheCanvas(t *testing.T) {
	a := newFakeApp()
	a.homes[devRemote].start("run-1", agentproto.FlowStart{Owner: taskOwner, Name: "Development", Wanted: taskOwner.Title, Template: flow.BuiltInDevelopment, Version: 1,
		Drawing: flow.BuiltIn()[0].Drawing.Clone(), Project: kongProject, Folder: "/work/kong-wf", Worktree: true, Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex}},
		play().asking("accept"))
	s := showPage(t, a, 1280, 800)
	s.ctl.showRun("run-1", "accept")
	s.ctl.board.full, s.ctl.back = true, "accept"
	s.settle()
	s.settle()
	if b := s.ctl.board; b == nil || b.card == nil || b.card.from != "accept" || s.ctl.back != "" {
		t.Fatalf("the canvas does not ask where the work goes back to: back=%q", s.ctl.back)
	}
	s.shot("task-change-it")
}

// On a phone the lines are as high as a finger needs and say less.
func TestTheWorkflowPartOnAPhone(t *testing.T) {
	a := newFakeApp()
	a.homes[devRemote].start("run-1", agentproto.FlowStart{Owner: taskOwner, Name: "Development", Wanted: taskOwner.Title, Template: flow.BuiltInDevelopment, Version: 1,
		Drawing: flow.BuiltIn()[0].Drawing.Clone(), Project: kongProject, Folder: "/work/kong-wf", Worktree: true, Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex}},
		play("build").asking("agree"))
	s := showOwner(t, a, phoneW, phoneH, nil)
	s.settle()
	if got, want := s.nodeLines(), "方案 你同意 实现 检查 看界面 审查 你验收 合并"; got != want {
		t.Fatalf("the nodes are %q, want %q", got, want)
	}
	for _, node := range s.AccessAll() {
		if node.Role == ui.RoleButton && node.Bounds.W > 0 && node.Bounds.X+node.Bounds.W > phoneW {
			t.Errorf("%q reaches to %v, the screen is %v wide", node.Name, node.Bounds.X+node.Bounds.W, phoneW)
		}
	}
	s.shot("task-phone")
}

// chatOwner is a chat of the sample project as what a run belongs to.
var chatOwner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: "s-chat", Title: "登录后闪退"}

// A chat shows the Workflow it started as one line over its message box:
// nothing while no run is under way, the Workflow and where it stands while
// one is, its map and nodes when the line is opened, and the answers of a
// node that asks also while it is shut. The run lives where the chat does.
func TestAChatShowsItsWorkflowAsALineOverItsMessageBox(t *testing.T) {
	a := newFakeApp()
	line := OwnerArgs{Place: "chat:b1", Owner: chatOwner, ServerID: devRemote, Fixed: true, Compact: true, Fold: true}
	s := showOwner(t, a, 760, 700, func(o *OwnerArgs) { line.Args = o.Args; *o = line })
	fold := tx.FlowTitle() + " " + tx.FlowWordDevelopment()
	if s.offered(fold) || s.offered(tx.FlowHandOver()) {
		t.Fatalf("a chat with no run shows %q", s.Texts())
	}

	// A message starts the run, and the app stays in the chat.
	at := agentchat.FlowPlace{ServerID: devRemote, ProjectID: "p-kong"}
	offer, _ := s.ctl.FlowOffer(tx, at, agentchat.FlowPick{})
	in, ready := s.ctl.FlowBegin(tx, at, offer.FlowPick)
	if !ready || in.Template != flow.BuiltInDevelopment || in.Drawing != nil {
		t.Fatalf("the message asks for %+v, ready %v", in, ready)
	}
	home := a.homes[devRemote]
	in.Change, in.Owner, in.Wanted, in.ProjectID = "c1", chatOwner, "修复登录后的闪退", at.ProjectID
	id, err := home.begin(in)
	if err != nil {
		t.Fatal(err)
	}
	s.ctl.FlowBegan(at, offer.FlowPick, home.view(id), false)
	s.settle()
	if runs := a.store.Of(chatOwner.Kind, chatOwner.ID); len(runs) != 1 || runs[0].ID != id || a.sides != 0 || !s.ctl.HasFlows(chatOwner.ID) {
		t.Fatalf("the chat has %d runs, the app turned %d times", len(runs), a.sides)
	}

	// The line names the Workflow and where the run stands. Its map and its
	// nodes stay out of the way until it is opened.
	if !s.offered(fold) || s.offered(tx.FlowPhoneCanvas()) || s.nodeLines() != "" {
		t.Fatalf("the line shows %q", s.Texts())
	}
	s.has(tx.FlowWordPlan())
	s.shot("chat-line")
	s.press(fold)
	s.settle()
	if got, want := s.nodeLines(), "方案 你同意 实现 检查 看界面 审查 你验收 合并"; got != want || !s.offered(tx.FlowPhoneCanvas()) {
		t.Fatalf("opened, the nodes are %q, want %q", got, want)
	}
	s.shot("chat-line-open")
	s.press(fold)
	s.settle()
	if s.offered(tx.FlowPhoneCanvas()) {
		t.Fatalf("shut again, the line shows %q", s.Texts())
	}

	// The run asks: the node and its answers show though the line is shut.
	a.homes[devRemote].scripts[id] = play("build").asking("agree", "accept")
	a.moved(id)
	s.settle()
	if got := s.nodeLines(); got != "你同意" {
		t.Fatalf("a shut line of a run that asks lists %q", got)
	}
	s.shot("chat-line-asks")
	a.takeCalls()
	s.press(tx.FlowExitAgree())
	if call := s.sent(); !strings.Contains(call, `"do":"answer"`) || !strings.Contains(call, `"node":"agree"`) {
		t.Fatalf("the answer sent %s", call)
	}
	s.settle()
	if got := s.nodeLines(); got != "" {
		t.Fatalf("after the answer the shut line lists %q", got)
	}

	// Pause, going on, the canvas, and the end are on the line.
	s.press(tx.FlowPause())
	if call := s.sent(); !strings.Contains(call, `"do":"pause"`) {
		t.Fatalf("pause sent %s", call)
	}
	s.settle()
	s.has(tx.FlowRunPaused())
	s.press(tx.FlowResume())
	s.sent()
	s.settle()
	a.pick(t, "flow-part:chat:b1:s-chat", tx.FlowPhoneCanvas())
	if a.sides != 1 || s.ctl.at.run != id {
		t.Fatalf("the canvas of the menu turned the app %d times to %q", a.sides, s.ctl.at.run)
	}
	a.pick(t, "flow-part:chat:b1:s-chat", tx.FlowEnd())
	if call := s.sent(); !strings.Contains(call, `"do":"end"`) {
		t.Fatalf("end sent %s", call)
	}
	s.settle()
	// A run that is over leaves the line.
	if s.offered(fold) {
		t.Fatalf("after the end the chat shows %q", s.Texts())
	}
}

// On a phone the line of a chat keeps to the screen: shut it shows the node
// that asks with its answers, opened the map and the nodes.
func TestTheLineOfAChatOnAPhone(t *testing.T) {
	a := newFakeApp()
	a.homes[devRemote].start("run-1", agentproto.FlowStart{Owner: chatOwner, Name: "Development", Wanted: "Fix the crash", Template: flow.BuiltInDevelopment, Version: 1,
		Drawing: flow.BuiltIn()[0].Drawing.Clone(), Project: kongProject, Folder: "/work/kong-wf", Worktree: true, Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex}},
		play().asking("agree"))
	line := OwnerArgs{Place: "chat:b1", Owner: chatOwner, ServerID: devRemote, ProjectID: "p-kong", From: chatOwner.ID, Fixed: true, Compact: true, Fold: true}
	s := showOwner(t, a, phoneW, phoneH, func(o *OwnerArgs) { line.Args = o.Args; *o = line })
	s.settle()
	within := func(when string) {
		t.Helper()
		for _, node := range s.AccessAll() {
			if node.Role == ui.RoleButton && node.Bounds.W > 0 && node.Bounds.X+node.Bounds.W > phoneW {
				t.Errorf("%s, %q reaches to %v, the screen is %v wide", when, node.Name, node.Bounds.X+node.Bounds.W, phoneW)
			}
		}
	}
	if got := s.nodeLines(); got != "你同意" {
		t.Fatalf("the shut line lists %q", got)
	}
	s.has(tx.FlowExitAgree())
	within("shut")
	s.shot("chat-phone-asks")
	s.press(tx.FlowTitle() + " " + tx.FlowWordDevelopment())
	s.settle()
	if got, want := s.nodeLines(), "方案 你同意 实现 检查 看界面 审查 你验收 合并"; got != want || !s.offered(tx.FlowPhoneCanvas()) {
		t.Fatalf("opened, the nodes are %q, want %q", got, want)
	}
	within("opened")
	s.shot("chat-phone-open")

	// An answer that sends the work back is given on the canvas, where both
	// ends of the way show: nothing is sent from the chat.
	a.takeCalls()
	s.press(tx.FlowExitChange())
	if calls := a.takeCalls(); len(calls) != 0 || a.sides != 1 || s.ctl.back != "agree" {
		t.Fatalf("change it sent %v, turned %d times, asks at %q", calls, a.sides, s.ctl.back)
	}
}
