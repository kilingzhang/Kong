package issues

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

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
	a.runs = map[string]string{run.ID: id}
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
	if !strings.Contains(lines, "Workflow\n") {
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
	a.runs = map[string]string{run.ID: id}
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
