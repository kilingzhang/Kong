//go:build !ios && !android

package workflows

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// taskOwner is a task of the sample project as what a run belongs to.
var taskOwner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: "hostid:" + devRemote, ID: "T-128", Title: "手机端登录后闪退"}

// showOwner draws what a task shows of its Workflow, in a column as wide as
// the task's, with the dialogs of Workflows over it.
func showOwner(t *testing.T, a *fakeApp, w, h int, change func(*OwnerArgs)) *screen {
	t.Helper()
	ctl := newPage(a)
	s := &screen{t: t, app: a, ctl: ctl, w: w, h: h}
	s.draw(a.mouse(), func(th *ui.Theme, p kit.Palette) {
		args := s.args(th, p)
		ui.Box().Key("root").Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.Canvas)).Children(func() {
			ui.ScrollView().Key("scroll").Style(style.Position(style.Absolute), style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				col := live.Of(func() float32 { return min(float32(s.w)-32, 700) })
				side := func() style.Attr { return style.Margin(0, 0, 0, (float32(s.w)-col())/2) }
				ui.Column().Key("col").Style(style.Width(col), live.Style(side), style.Padding(24, 0, 40, 0), style.NoShrink(true)).Children(func() {
					ui.Text(taskOwner.Title).Style(style.FontSize(kit.FontTitle), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text))
					o := OwnerArgs{Args: args, Place: "page", Owner: taskOwner, Fixed: live.Just(false), Compact: live.Of(func() bool { return s.w < 600 })}
					o.W = col
					if change != nil {
						change(&o)
					}
					ctl.RenderOwner(o)
				})
			})
			ctl.RenderDialogs(args)
		})
	})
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

	// A press opens the message box of a chat of the task. A run that a chat of
	// the task starts is the task's, which shows it: the app stays where it is.
	s.press(tx.FlowHandOver())
	if !slices.Equal(a.tasks, []string{taskOwner.ID}) || a.sides != 0 {
		t.Fatalf("handing it over opened chats for %q, and turned the app %d times", a.tasks, a.sides)
	}
	at := agentchat.FlowPlace{ServerID: devRemote, ProjectID: "p-kong"}
	in, _ := s.ctl.FlowBegin(tx, at, agentchat.FlowPick{})
	in.Change, in.Wanted, in.ProjectID = "c1", taskOwner.Title, at.ProjectID
	in.Owner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: "s1", Task: agentproto.IssueRef{Device: taskOwner.Device, ID: taskOwner.ID}}
	begun, err := a.homes[devRemote].begin(in)
	if err != nil {
		t.Fatal(err)
	}
	s.ctl.FlowBegan(at, agentchat.FlowPick{ID: in.Template}, a.homes[devRemote].view(begun))
	s.settle()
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
	s.press(tx.FlowYesPlan())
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

	// The work is done and the user is asked to accept it, all of it here.
	a.homes[devRemote].scripts[id] = play().asking("accept")
	a.moved(id)
	s.settle()
	s.has(tx.FlowAsksResult(), leaveShown["build"].Short, tx.FlowYesAnd(tx.FlowWordMerge()), tx.FlowYesOnly(tx.FlowWordMerge()))
	s.shot("task-accept")
	a.takeCalls()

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
	if a.sides != 3 || s.ctl.at.run != id {
		t.Fatalf("the run that is over opened %d times as %q", a.sides, s.ctl.at.run)
	}

	// A task that cannot be changed shows its runs and offers nothing.
	fixed := showOwner(t, a, 1000, 900, func(o *OwnerArgs) { o.Fixed = live.Just(true) })
	if texts := strings.Join(fixed.Texts(), "|"); strings.Contains(texts, tx.FlowHandOver()) || !strings.Contains(texts, tx.FlowRunStopped()) {
		t.Fatalf("texts=%q", fixed.Texts())
	}
	// One without runs shows nothing at all.
	b := newFakeApp()
	if texts := showOwner(t, b, 1000, 900, func(o *OwnerArgs) { o.Fixed = live.Just(true) }).Texts(); strings.Contains(strings.Join(texts, "|"), tx.FlowTitle()) {
		t.Fatalf("texts=%q", texts)
	}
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
		if isButton(node) && node.Bounds.W > 0 && node.Bounds.X+node.Bounds.W > phoneW {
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
	line := OwnerArgs{Place: "chat:b1", Owner: chatOwner, Fixed: live.Just(true), Compact: live.Just(true), Fold: true}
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
	s.ctl.FlowBegan(at, offer.FlowPick, home.view(id))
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

	// The run asks: its question shows though the line is shut.
	a.homes[devRemote].scripts[id] = play("build").asking("agree", "accept")
	a.moved(id)
	s.settle()
	s.has(tx.FlowAsksPlan(), leaveShown["plan"].Short, tx.FlowHintPlan())
	s.shot("chat-line-asks")
	a.takeCalls()
	s.press(tx.FlowYesPlan())
	if call := s.sent(); !strings.Contains(call, `"do":"answer"`) || !strings.Contains(call, `"node":"agree"`) {
		t.Fatalf("the answer sent %s", call)
	}
	s.settle()
	s.hasNot(tx.FlowYesPlan(), leaveShown["plan"].Short)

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
	line := OwnerArgs{Place: "chat:b1", Owner: chatOwner, Fixed: live.Just(true), Compact: live.Just(true), Fold: true}
	s := showOwner(t, a, phoneW, phoneH, func(o *OwnerArgs) { line.Args = o.Args; *o = line })
	s.settle()
	within := func(when string) {
		t.Helper()
		for _, node := range s.AccessAll() {
			if isButton(node) && node.Bounds.W > 0 && node.Bounds.X+node.Bounds.W > phoneW {
				t.Errorf("%s, %q reaches to %v, the screen is %v wide", when, node.Name, node.Bounds.X+node.Bounds.W, phoneW)
			}
		}
	}
	if got := s.nodeLines(); got != "" {
		t.Fatalf("the shut line lists %q", got)
	}
	s.has(tx.FlowAsksPlan(), leaveShown["plan"].Short, tx.FlowYesPlan())
	within("shut")
	s.shot("chat-phone-asks")
	s.press(tx.FlowTitle() + " " + tx.FlowWordDevelopment())
	s.settle()
	if got, want := s.nodeLines(), "方案 你同意"; !strings.HasPrefix(got, want) || !s.offered(tx.FlowPhoneCanvas()) {
		t.Fatalf("opened, the nodes are %q, want %q", got, want)
	}
	within("opened")
	s.shot("chat-phone-open")

}
