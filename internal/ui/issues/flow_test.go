package issues

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

// A task that was handed to a Workflow shows the run in a part of its own:
// the run and the chats that do its nodes stay out of the Chats and the Links,
// and the timeline tells what the run did to the task in words of its own.
func TestATaskShowsTheWorkflowItWasHandedTo(t *testing.T) {
	a := newFakeApp()
	id := a.make(devRemote, 140, 3*time.Hour, agentproto.IssueOpen{
		Title: "手机端登录后闪退", Project: kongProject, Stage: agentproto.IssueStagePlan,
		Description: "手机上登录后偶尔会闪退。",
	})
	run := agentproto.Resource{Kind: agentproto.ResourceFlow, Device: devRemote, ID: "flow-1"}
	a.goes(id, agentproto.FlowSummary{ID: run.ID, Name: "Development", State: agentproto.FlowRunning})
	a.link(id, 2*time.Hour, kong, agentproto.ResourceLink{
		Resource: run, Relation: agentproto.RelationWorksOn, Why: "the task was handed to it",
		ResourceSeen: agentproto.ResourceSeen{Title: "Development", State: agentproto.SeenRunning},
	})
	// A chat that does a node works on the task as every chat of it does, and
	// so does one the user opened.
	seat := a.chat(devRemote, "s-plan", "写方案的会话", "", agentproto.EngineCodex, "p-kong", time.Hour, func(s *agentproto.Session) {
		s.Schedulers.Flow = &agentproto.FlowSeat{Flow: run.ID, Node: "plan"}
	})
	a.link(id, time.Hour, kong, seat)
	a.link(id, 50*time.Minute, you, a.chat(devRemote, "s-talk", "聊聊这个闪退", "", agentproto.EngineCodex, "p-kong", 50*time.Minute, nil))
	// The run moves the task to the stage it enters, and ends.
	stage := agentproto.IssueStageBuild
	a.rec(id, 40*time.Minute, agentproto.IssueAuthor{Kind: agentproto.IssueByKong, Device: run.Device, ID: run.ID, Name: "Development"},
		agentproto.IssueRecord{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Stage: &stage}})
	a.rec(id, 10*time.Minute, kong, agentproto.IssueRecord{Kind: agentproto.IssueRecordSeen, Seen: &agentproto.IssueSeen{
		Resource: &run, ResourceSeen: agentproto.ResourceSeen{Title: "Development", State: agentproto.SeenClosed, Note: "Done"},
	}})
	// A run of something else that somebody linked is a link like any other.
	a.link(id, 5*time.Minute, you, agentproto.ResourceLink{
		Resource: agentproto.Resource{Kind: agentproto.ResourceFlow, Device: devRemote, ID: "flow-9"}, Relation: agentproto.RelationRelated,
		ResourceSeen: agentproto.ResourceSeen{Title: "Small fix", State: agentproto.SeenIdle},
	})

	s := showPage(t, a, 1208, 1000)
	s.ctl.openTask(id)
	s.settle()
	// told has the app hear of what was written since, as the home says it.
	told := func() {
		raw, _ := json.Marshal(a.view(id).IssueSummary)
		a.store.HandleServerEvent(devRemote, raw)
		s.settle()
		s.settle()
	}

	// The part stands under the description and over the chats.
	part, text, chats := s.at("workflow part of "+id+" fixed=false"), s.at("手机上登录后偶尔会闪退。"), s.at(tx.IssueChats())
	if !(text < part && part < chats) {
		t.Fatalf("the description is at %v, the Workflow part at %v, the chats at %v", text, part, chats)
	}
	// The chat of a node and the run itself are the part's to show.
	if n := len(s.buttons("写方案的会话")); n != 0 {
		t.Errorf("the chat of a node is listed %d times among the chats", n)
	}
	s.only("聊聊这个闪退")
	lines := strings.Join(s.Texts(), "\n")
	for _, want := range []string{
		"交给 Workflow「开发」处理",
		"阶段从「方案」变为「实现」",
		"Workflow「开发」结束：完成",
		"小修复",
	} {
		if !strings.Contains(lines, want) {
			t.Errorf("%q does not show, texts=%q", want, s.Texts())
		}
	}
	// The run of the task is the part's to show; a run somebody linked is a
	// link like any other.
	links, activity := strings.Index(lines, "\n"+tx.IssueLinks()+"\n"), strings.Index(lines, "\n"+tx.IssueTimeline()+"\n")
	if links < 0 || activity < links {
		t.Fatalf("the links are at %d and the activity at %d, texts=%q", links, activity, s.Texts())
	}
	if among := lines[links:activity]; strings.Contains(among, "开发") || !strings.Contains(among, "小修复\nWorkflow · dev-remote") {
		t.Errorf("the links show %q", among)
	}
	// What the run moved names it, and not the chat it has none of.
	if !strings.Contains(lines, "Workflow「开发」\n") {
		t.Errorf("the stage does not say that the Workflow moved it, texts=%q", s.Texts())
	}
	if strings.Contains(lines, "Development") || strings.Contains(lines, "Small fix") {
		t.Errorf("a name that comes with Kong shows in English, texts=%q", s.Texts())
	}
	s.shot("task-workflow-lines")

	// A run that somebody stopped has no end to name, and one that goes on
	// after its end says so.
	a.rec(id, 4*time.Minute, kong, agentproto.IssueRecord{Kind: agentproto.IssueRecordSeen, Seen: &agentproto.IssueSeen{
		Resource: &run, ResourceSeen: agentproto.ResourceSeen{Title: "Development", State: agentproto.SeenRunning},
	}})
	a.rec(id, 3*time.Minute, kong, agentproto.IssueRecord{Kind: agentproto.IssueRecordSeen, Seen: &agentproto.IssueSeen{
		Resource: &run, ResourceSeen: agentproto.ResourceSeen{Title: "Development", State: agentproto.SeenClosed},
	}})
	told()
	s.has("Workflow「开发」继续处理", "Workflow「开发」已停止")

	// A closed task is not handed to a Workflow.
	a.rec(id, time.Minute, you, agentproto.IssueRecord{Kind: agentproto.IssueRecordClose, Close: &agentproto.IssueClose{As: agentproto.IssueCompleted}})
	told()
	s.has("workflow part of " + id + " fixed=true")
}

// The list says what works on a task in the app's language: a Workflow by the
// name it shows under everywhere else, and what it asks in its own words.
func TestTheListNamesTheWorkflowThatWorksOnATask(t *testing.T) {
	a := newFakeApp()
	id := a.make(devRemote, 141, 3*time.Hour, agentproto.IssueOpen{Title: "手机端登录后闪退", Project: kongProject})
	run := agentproto.Resource{Kind: agentproto.ResourceFlow, Device: devRemote, ID: "flow-1"}
	a.goes(id, agentproto.FlowSummary{ID: run.ID, Name: "Development", State: agentproto.FlowRunning})
	a.link(id, 2*time.Hour, kong, agentproto.ResourceLink{
		Resource: run, Relation: agentproto.RelationWorksOn,
		ResourceSeen: agentproto.ResourceSeen{Title: "Development", State: agentproto.SeenRunning},
	})

	s := showPage(t, a, 1208, 1000)
	s.has("「开发」正在处理")
	s.hasNot("Development")

	a.rec(id, time.Minute, kong, agentproto.IssueRecord{Kind: agentproto.IssueRecordSeen, Seen: &agentproto.IssueSeen{
		Resource: &run, ResourceSeen: agentproto.ResourceSeen{Title: "Development", State: agentproto.SeenWaiting, Note: "Is the plan good to build?"},
	}})
	raw, _ := json.Marshal(a.view(id).IssueSummary)
	a.store.HandleServerEvent(devRemote, raw)
	s.settle()
	s.settle()
	s.has("在等你回答：方案可以开始做了吗？")
	s.hasNot("Is the plan good to build?")
}

// runningTask is a task that a run of a Workflow works on: its plan was made,
// it was built, and it is being tested.
func runningTask(a *fakeApp) string {
	id := a.make(devRemote, 142, 3*time.Hour, agentproto.IssueOpen{Title: "导出成表格", Project: kongProject, Stage: agentproto.IssueStageTest, Description: "列表能存成一个表格文件。"})
	run := agentproto.Resource{Kind: agentproto.ResourceFlow, Device: devRemote, ID: "flow-2"}
	a.goes(id, agentproto.FlowSummary{
		ID: run.ID, Name: "Development", State: agentproto.FlowRunning, Steps: "dddn--", Stage: agentproto.IssueStageTest, At: []string{"Check"},
		Stages: []string{agentproto.IssueStageBuild, agentproto.IssueStageTest},
	})
	a.link(id, 2*time.Hour, kong, agentproto.ResourceLink{Resource: run, Relation: agentproto.RelationWorksOn, ResourceSeen: agentproto.ResourceSeen{Title: "Development", State: agentproto.SeenRunning}})
	return id
}

// A task is handed to a Workflow from its menu and from the window that makes
// it. While a run works on it, the menu leads there.
func TestATaskIsHandedOverFromMenusAndTheNewTask(t *testing.T) {
	a := newFakeApp()
	idle := a.make(devRemote, 143, time.Hour, agentproto.IssueOpen{Title: "修好退出登录", Project: kongProject})
	busy := runningTask(a)
	s := showPage(t, a, 1208, 900)
	menuOf := func(title string) {
		t.Helper()
		if err := s.RightClick(title); err != nil {
			t.Fatal(err)
		}
		s.settle()
	}
	opened := func(want string) {
		t.Helper()
		if n := len(a.opened); n == 0 || a.opened[n-1] != want {
			t.Errorf("opened %q, want %q", a.opened, want)
		}
	}
	menuOf("修好退出登录")
	s.shot("menu-hand-over")
	s.press(tx.FlowHandOver())
	opened("workflow for " + idle)
	menuOf("导出成表格")
	s.hasNot(tx.FlowHandOver())
	s.press(tx.IssueOpenRun())
	opened("flow flow-2")

	s.ctl.newTask(agentproto.IssueOpen{})
	s.settle()
	s.ctl.make.Description = "搜索时按回车没有反应\n只在中文输入法下出现。"
	s.settle()
	s.shot("new-task-hand-over")
	s.press(tx.FlowHandOver())
	made := s.ctl.Shown()
	if made == "" || made == busy || a.view(made).Title != "搜索时按回车没有反应" {
		t.Fatalf("made %q, %+v", made, a.view(made).IssueSummary)
	}
	opened("workflow for " + made)
}

// Moving a task back asks whether its run goes back as well. Moving it on says
// that the run stays where it is.
func TestMovingATaskAsksAboutItsRun(t *testing.T) {
	a := newFakeApp()
	id := runningTask(a)
	s := showPage(t, a, 1208, 900)
	move := func(stage string) {
		a.takeCalls()
		s.ctl.setStage(tx, []string{id}, stage)
		s.settle()
	}
	move(agentproto.IssueStageBuild)
	s.has(tx.IssueBackTitle(tx.IssueStageBuild()))
	s.shot("move-back")
	s.press(tx.IssueBackLeave())
	s.sent(`"edit":{"stage":"build"}`)
	if s.ctl.along.open || strings.Contains(strings.Join(a.calls, " "), "flow.act") {
		t.Fatal("only the stage was to change")
	}
	move(agentproto.IssueStageTest) // where the run is: nothing to ask or to say
	if s.ctl.along.open || s.ctl.undo.text != nil {
		t.Fatal("it asks though the run is there")
	}
	move(agentproto.IssueStageBuild)
	s.ctl.along.text = "日期要写成 2026-01-01 "
	s.typed(0, ui.KeyEnter)
	s.sent(`"flow":"flow-2"`, `"do":"back"`, `"stage":"build"`, `"text":"日期要写成 2026-01-01"`)

	move(agentproto.IssueStageDeploy)
	if s.ctl.along.open {
		t.Fatal("a run is not sent ahead")
	}
	s.has(tx.IssueStageAlone("T-142 · dev-remote", tx.IssueStageDeploy(), tx.IssueStageTest()))
	s.press(tx.IssuesUndo())
	s.sent(`"edit":{"stage":"build"}`)
	// A stage it never was at is none it can go back to.
	move(agentproto.IssueStagePlan)
	if s.ctl.along.open {
		t.Fatal("the run was never at that stage")
	}

	p := showPhone(t, a)
	p.ctl.setStage(tx, []string{id}, agentproto.IssueStageBuild)
	p.settle()
	p.has(tx.IssueBackTitle(tx.IssueStageBuild()), tx.IssueBackLeave())
	p.shot("phone-move-back")
}

// Closing or deleting a task asks whether its run ends too.
func TestClosingATaskAsksAboutItsRun(t *testing.T) {
	for _, gone := range []bool{false, true} {
		a := newFakeApp()
		id := runningTask(a)
		s := showPage(t, a, 1208, 900)
		if gone {
			s.ctl.remove(tx, []string{id})
		} else {
			s.ctl.close(tx, []string{id}, agentproto.IssueCompleted)
		}
		s.settle()
		s.has(tx.IssueEndTitle())
		if !gone {
			s.shot("close-with-run")
		}
		a.takeCalls()
		s.press(tx.IssueEndGo())
		s.sent(`"flow":"flow-2"`, `"do":"end"`)
	}
}

// What came of a run is a comment of the task with its pictures. The task then
// asks whether it is done, once for all that finished, and never closes itself.
func TestWhatCameOfARunIsOnTheTask(t *testing.T) {
	a := newFakeApp()
	id := a.make(devRemote, 144, 3*time.Hour, agentproto.IssueOpen{Title: "导出成表格", Project: kongProject, Stage: agentproto.IssueStageTest, Description: "列表能存成一个表格文件。"})
	run := agentproto.Resource{Kind: agentproto.ResourceFlow, Device: devRemote, ID: "flow-3"}
	a.goes(id, agentproto.FlowSummary{ID: run.ID, Name: "Development", State: agentproto.FlowOver, EndedHow: agentproto.FlowEnded, EndName: "Done"})
	a.link(id, 2*time.Hour, kong, agentproto.ResourceLink{Resource: run, Relation: agentproto.RelationWorksOn, ResourceSeen: agentproto.ResourceSeen{Title: "Development", State: agentproto.SeenRunning}})
	a.rec(id, 10*time.Minute, kong, agentproto.IssueRecord{Kind: agentproto.IssueRecordSeen, Seen: &agentproto.IssueSeen{
		Resource: &run, ResourceSeen: agentproto.ResourceSeen{Title: "Development", State: agentproto.SeenClosed, Note: "Done"},
	}})
	text := "列表右上角多了「导出」，点一下就存成表格。\n\n中文表头在 Excel 里能正常显示。"
	a.rec(id, 10*time.Minute, agentproto.IssueAuthor{Kind: agentproto.IssueByKong, Device: run.Device, ID: run.ID, Name: "Development"},
		agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &text, Files: []agentproto.IssueFile{
			{Path: "1.png", Name: "list.png", Size: 9}, {Path: "2.png", Name: "excel.png", Size: 9}, {Path: "3.csv", Name: "sample.csv", Size: 9}, {Path: "4.png", Name: "gone.png", Size: 9},
		}}})
	s := showPage(t, a, 1208, 1100)
	s.has(tx.IssueStandsFlowDone("开发"))
	s.ctl.openTask(id)
	s.settle()
	s.has(tx.IssueFlowDoneNotice("开发"), "Workflow「开发」", "sample.csv", "gone.png")
	if lines := strings.Join(s.Texts(), "\n"); strings.Contains(lines, tx.IssueFlowEnded("开发", "完成")) {
		t.Errorf("that it is over is told twice, texts=%q", s.Texts())
	}
	s.shot("task-result")
	s.press("excel.png")
	if last := a.opened[len(a.opened)-1]; last != "picture excel.png of 2" {
		t.Errorf("opened %q", a.opened)
	}
	s.press(tx.IssueNotYet())
	s.sent(`"kept_open":true`)
	s.hasNot(tx.IssueFlowDoneNotice("开发"))
	if a.view(id).State != agentproto.IssueOpenState {
		t.Error("the task closed by itself")
	}
}
