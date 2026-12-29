//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
)

// judgedWorkflow is work that a reviewer judges and the user has the last word
// on, each at a stage of the task.
func judgedWorkflow() *agentproto.FlowDrawing {
	return &agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "build", Kind: agentproto.FlowNodeAgent, Name: "Build", Work: "Make the change.", Stage: agentproto.IssueStageBuild},
			{ID: "review", Kind: agentproto.FlowNodeReview, Name: "Review", Work: "Look at the change.", Stage: agentproto.IssueStageTest},
			{ID: "open", Kind: agentproto.FlowNodeAsk, Name: "Open points", Work: "What is to be done about these?", Stage: agentproto.IssueStageTest},
			{ID: "accept", Kind: agentproto.FlowNodeAsk, Name: "You accept", Work: "Is it right?", Stage: agentproto.IssueStageTest},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{
			{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "build"},
			{ID: "w2", From: "build", Exit: agentproto.FlowExitOK, To: "review"},
			{ID: "w3", From: "review", Exit: agentproto.FlowExitOK, To: "accept"},
			{ID: "w4", From: "review", Exit: agentproto.FlowExitNo, To: "open"},
			{ID: "w5", From: "open", Exit: agentproto.FlowExitOK, To: "accept"},
			{ID: "w6", From: "open", Exit: agentproto.FlowExitNo, To: "build"},
			{ID: "w7", From: "accept", Exit: agentproto.FlowExitOK, To: "end"},
		},
	}
}

// taskBench is a flowBench with tasks beside its runs.
type taskBench struct {
	*flowBench
	changes int
}

func (b *taskBench) make(title string) agentproto.Issue {
	b.t.Helper()
	var out agentproto.IssueOutput
	callInto(b.t, b.ctx, b.hs.rpc, "agent.issue.create", agentproto.IssueCreateInput{Change: "make " + title, Open: agentproto.IssueOpen{Title: title}}, &out)
	return out.Issue
}

func (b *taskBench) task(id string) agentproto.Issue {
	b.t.Helper()
	var out agentproto.IssueOutput
	callInto(b.t, b.ctx, b.hs.rpc, "agent.issue.get", agentproto.IssueGetInput{ID: id}, &out)
	return out.Issue
}

// relation is how a task is tied to a thing, "" when it is not.
func (b *taskBench) relation(id, kind, thing string) string {
	b.t.Helper()
	for _, l := range b.task(id).Links {
		if l.Kind == kind && l.ID == thing {
			return l.Relation
		}
	}
	return ""
}

func (b *taskBench) change(id string, records ...agentproto.IssueRecord) {
	b.t.Helper()
	b.changes++
	callInto(b.t, b.ctx, b.hs.rpc, "agent.issue.change", agentproto.IssueChangeInput{ID: id, Change: fmt.Sprintf("change-%d", b.changes), Records: records}, nil)
}

func (b *taskBench) countsFor(run, id string) {
	b.t.Helper()
	eventually(b.t, "the run to count for "+id, func() bool {
		ref, _ := b.run(run).Owner.ForTask()
		return ref.ID == id
	})
}

func (b *taskBench) act(act agentproto.FlowAct) {
	b.t.Helper()
	b.changes++
	act.Change = fmt.Sprintf("act-%d", b.changes)
	callInto(b.t, b.ctx, b.hs.rpc, "agent.flow.act", act, nil)
}

// says has the chat of a node say how it went, and end its turn.
func (b *taskBench) says(chat string, args map[string]any) {
	b.t.Helper()
	b.must(chat, args)
	b.hs.engine.endHeldTurnOf(chat, "completed")
}

// told lets the turn end with which the chat of a run hears that it asks.
func (b *taskBench) told(chat string) {
	b.t.Helper()
	eventually(b.t, "the chat to hear of its run", func() bool { return b.hs.agent.HasActiveTurn(chat) })
	b.hs.engine.endHeldTurnOf(chat, "completed")
	eventually(b.t, "the chat to be done", func() bool { return !b.hs.agent.HasActiveTurn(chat) })
	b.seen = b.turns()
}

// TestARunGoesWithItsTask takes a run through all it has to do with tasks
// (docs/specs/workflows.md 7): a message that names a task starts a run for
// it, the run goes along when the user gives its chat another task or ties the
// run itself to one, findings that are left for later become tasks, and when
// the run is over the task has what came of it and asks whether it is done.
func TestARunGoesWithItsTask(t *testing.T) {
	b := &taskBench{flowBench: newFlowBench(t)}
	b.hs.engine.setHold(true)
	first, second := b.make("The title has a typo"), b.make("The footer is empty")
	var began startedByMessage
	callInto(t, b.ctx, b.hs.rpc, "agent.session.create", map[string]any{
		"project_id": b.projectID, "engine": agentproto.EngineFake,
		"initial_turn": map[string]any{"prompt": fmt.Sprintf("Do #T-%d, please.", first.Number), "skip_translation": true},
		"workflow":     agentproto.FlowBegin{Name: "Judged", Drawing: judgedWorkflow(), Folder: agentproto.FlowFolderOwn, Change: "msg-1"},
	}, &began)
	chat, id := began.Session, began.Flow.ID
	if chat.Issue == nil || chat.Issue.ID != first.ID {
		t.Fatalf("the chat works on %+v", chat.Issue)
	}
	b.countsFor(id, first.ID)
	const run = agentproto.ResourceFlow
	eventually(t, "the named task to have the run and its stage", func() bool {
		return b.relation(first.ID, run, id) == agentproto.RelationWorksOn && b.task(first.ID).Stage == agentproto.IssueStageBuild
	})

	// The reviewer finds three things. One is kept as a task: it is made once,
	// says where it came from, and the run settles it no more.
	b.says(b.working(id, "build", 1), map[string]any{"action": "done", "text": "Changed the title.", "short": "The title is right."})
	b.says(b.working(id, "review", 1), map[string]any{"action": "verdict", "holds": false, "text": "Two things.", "short": "Two things are open.", "findings": []map[string]any{
		{"text": "The title is cut off on a phone. It has no room there.", "where": "title.txt:1"},
		{"text": "The title is not translated."},
		{"text": "The word could be shorter.", "remark": true},
	}})
	eventually(t, "the user to be asked about what is open", func() bool { return b.run(id).State == agentproto.FlowWaiting })
	b.told(chat.ID)
	d, ok := b.run(id).Decision()
	if !ok || len(d.Open) != 2 {
		t.Fatalf("it asks %+v", d)
	}
	file := func(refs ...agentproto.FlowFindingRef) (out agentproto.FlowFileOutput) {
		t.Helper()
		callInto(t, b.ctx, b.hs.rpc, "agent.flow.make_tasks", agentproto.FlowFileInput{Flow: id, Findings: refs}, &out)
		return out
	}
	filed := file(d.Open[0].Ref())
	if again := file(d.Open[0].Ref()); len(filed.Filed) != 1 || len(again.Filed) != 1 || again.Filed[0].Issue.ID != filed.Filed[0].Issue.ID {
		t.Fatalf("filed %+v, and again %+v", filed.Filed, again.Filed)
	}
	kept := b.task(filed.Filed[0].Issue.ID)
	if kept.Title != "The title is cut off on a phone" || !strings.Contains(kept.Description, "It has no room there.") || !strings.Contains(kept.Description, "`title.txt:1`") ||
		kept.Project == nil || kept.Project.ID != b.projectID || kept.By.Kind != agentproto.IssueByPerson {
		t.Fatalf("the finding became %+v", kept)
	}
	if b.relation(kept.ID, agentproto.ResourceIssue, first.ID) != agentproto.RelationSplitFrom || b.relation(kept.ID, run, id) != agentproto.RelationMentions {
		t.Fatalf("it is tied to %+v", kept.Links)
	}
	// An agent does the same with the keys that read shows.
	remark := b.run(id).Remarks[0]
	b.must(chat.ID, map[string]any{"action": "make_tasks", "pick": []string{remark.Key}})
	if _, ok := b.run(id).FiledAs(remark); !ok {
		t.Fatalf("filed: %+v", b.run(id).Filed)
	}
	if read := b.must(chat.ID, map[string]any{"action": "read"}); strings.Count(read.raw, "a task of its own now") < 2 {
		t.Fatalf("read does not say what became a task: %s", read.raw)
	}
	b.act(agentproto.FlowAct{Flow: id, Do: agentproto.FlowDoAnswer, Node: "open", Exit: agentproto.FlowExitNo, Text: "Settle the rest."})
	builder := b.working(id, "build", 2)
	if _, brief := b.lastTurnOf(builder); !strings.Contains(brief, "not translated") || strings.Contains(brief, "cut off on a phone") {
		t.Fatalf("the second round is to settle:\n%s", brief)
	}

	// The user gives the chat another task by hand, and the run goes along. The
	// task before remembers it, the other one is at its stage.
	callInto(t, b.ctx, b.hs.rpc, "agent.issue.bind", agentproto.IssueBindInput{SessionID: chat.ID, Issue: second.Ref()}, nil)
	b.countsFor(id, second.ID)
	eventually(t, "both tasks to know", func() bool {
		return b.relation(first.ID, run, id) == agentproto.RelationRelated && b.relation(second.ID, run, id) == agentproto.RelationWorksOn && b.task(second.ID).Stage == agentproto.IssueStageBuild
	})
	// Taken off the task, it counts for none, and the task forgets it.
	at := slices.IndexFunc(b.task(second.ID).Links, func(l agentproto.ResourceLink) bool { return l.Kind == run })
	this := b.task(second.ID).Links[at].Resource
	b.change(second.ID, agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &agentproto.IssueUnlink{Resource: &this}})
	b.countsFor(id, "")
	if got := b.relation(second.ID, run, id); got != "" {
		t.Fatalf("the task has the run again, as %q", got)
	}
	// Tied to a task by hand, it counts for that one.
	b.change(first.ID, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{Resource: this, Relation: agentproto.RelationWorksOn, From: agentproto.LinkFromRequest, Why: "you linked it"}})
	b.countsFor(id, first.ID)

	// It reaches its end: the task has the result with a copy of its picture,
	// signed by the run, and asks whether it is done.
	shot := filepath.Join(t.TempDir(), "phone.png")
	if err := os.WriteFile(shot, []byte("a picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.says(builder, map[string]any{"action": "done", "text": "Translated the title.", "short": "The title is right in both languages.", "pictures": []string{shot}})
	reviewer := b.working(id, "review", 2)
	if _, brief := b.lastTurnOf(reviewer); !strings.Contains(brief, "tasks of their own now") || !strings.Contains(brief, "cut off on a phone") {
		t.Fatalf("the reviewer is not told what became a task:\n%s", brief)
	}
	b.says(reviewer, map[string]any{"action": "verdict", "holds": true, "text": "Good.", "short": "It is good."})
	eventually(t, "the user to be asked for the last word", func() bool { return slices.Contains(b.run(id).At, "You accept") })
	b.told(chat.ID)
	b.act(agentproto.FlowAct{Flow: id, Do: agentproto.FlowDoAnswer, Node: "accept", Exit: agentproto.FlowExitOK})
	eventually(t, "the task to have the result", func() bool { return len(b.task(first.ID).Comments) == 1 })
	said := b.task(first.ID).Comments[0]
	if said.Text != "The title is right in both languages." || said.By.Kind != agentproto.IssueByKong || said.By.ID != id || said.By.Name != "Judged" || len(said.Files) != 1 || said.Files[0].Name != "phone.png" {
		t.Fatalf("the task says %+v", said)
	}
	var copied agentproto.IssueFileOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.issue.file.read", agentproto.IssueFileInput{ID: first.ID, Path: said.Files[0].Path}, &copied)
	if string(copied.Data) != "a picture" {
		t.Fatalf("the picture became %q", copied.Data)
	}
	asked := func() []agentproto.ResourceLink { return b.task(first.ID).Finished(nil) }
	eventually(t, "the task to ask whether it is done", func() bool { return len(asked()) == 1 })
	b.told(chat.ID)
	left := asked()[0]
	left.KeptOpen = true
	b.change(first.ID, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &left})
	if got := asked(); len(got) != 0 || b.task(first.ID).State != agentproto.IssueOpenState {
		t.Fatalf("the user left it open and is asked %+v", got)
	}

	// Sent back to a stage, it goes to the first work of that stage, and may
	// end anew.
	if stages := b.run(id).Stages; !slices.Equal(stages, []string{agentproto.IssueStageBuild, agentproto.IssueStageTest}) {
		t.Fatalf("it can go back to %q", stages)
	}
	b.act(agentproto.FlowAct{Flow: id, Do: agentproto.FlowDoBack, Stage: agentproto.IssueStageBuild, Text: "Shorter, please."})
	b.working(id, "build", 3)
	eventually(t, "the task to be at work again", func() bool {
		is := b.task(first.ID)
		return is.Stage == agentproto.IssueStageBuild && slices.ContainsFunc(is.Links, func(l agentproto.ResourceLink) bool {
			return l.Kind == run && l.State == agentproto.SeenRunning && !l.KeptOpen
		})
	})
}

// TestARunElsewhereGoesWithTheTaskOfItsChat: the run lives with its project on
// one computer, its chat and the tasks are on another. The run counts for the
// task the chat takes up, and what came of it reaches that task with its
// pictures.
func TestARunElsewhereGoesWithTheTaskOfItsChat(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	shot := filepath.Join(t.TempDir(), "export.png")
	if err := os.WriteFile(shot, bytes.Repeat([]byte("picture "), 100<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	hands := newFlowHands(func(a *flowHand) map[string]any {
		if !strings.Contains(a.brief, "Write it.") {
			return nil
		}
		return map[string]any{"action": "done", "text": "Exports the list.", "short": "The list can be exported.", "pictures": []string{shot}}
	})
	p := newChatHomePair(t, ctx, hands.on)
	params := map[string]any{
		"project_id": p.projectID, "project_host": p.project.hostID, "engine": agentproto.EngineCodex,
		"initial_turn": map[string]any{"prompt": "Export the list.", "skip_translation": true},
		"workflow": agentproto.FlowBegin{Name: "Export", Folder: agentproto.FlowFolderOwn, Change: "msg-1", Drawing: &agentproto.FlowDrawing{
			Nodes: []agentproto.FlowNode{
				{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
				{ID: "build", Kind: agentproto.FlowNodeAgent, Name: "Build", Work: "Write it.", Stage: agentproto.IssueStageBuild},
				{ID: "accept", Kind: agentproto.FlowNodeAsk, Name: "You accept", Work: "Is it right?", Stage: agentproto.IssueStageTest},
				{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
			},
			Wires: []agentproto.FlowWire{
				{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "build"}, {ID: "w2", From: "build", Exit: agentproto.FlowExitOK, To: "accept"},
				{ID: "w3", From: "accept", Exit: agentproto.FlowExitOK, To: "end"}, {ID: "w4", From: "accept", Exit: agentproto.FlowExitNo, To: "build"},
			},
		}},
	}
	var began startedByMessage
	callInto(t, ctx, p.chat.rpc, "agent.session.create", params, &began)
	id := began.Flow.ID
	p.run(t, hands, id, "the run to ask", func(f agentproto.Flow) bool { return f.State == agentproto.FlowWaiting })
	var made agentproto.IssueOutput
	callInto(t, ctx, p.chat.rpc, "agent.issue.create", agentproto.IssueCreateInput{Change: "make", Open: agentproto.IssueOpen{Title: "Export"}}, &made)
	task := func() agentproto.Issue {
		var out agentproto.IssueOutput
		callInto(t, ctx, p.chat.rpc, "agent.issue.get", agentproto.IssueGetInput{ID: made.Issue.ID}, &out)
		return out.Issue
	}
	eventually(t, "the chat to know its run", func() bool {
		_, err := p.chat.call(t, ctx, began.Session.ID, ctrlmcp.ToolFlow, map[string]any{"action": "read"})
		return err == nil
	})
	callInto(t, ctx, p.chat.rpc, "agent.issue.bind", agentproto.IssueBindInput{SessionID: began.Session.ID, Issue: made.Issue.Ref()}, nil)
	p.run(t, hands, id, "the run to count for the task", func(f agentproto.Flow) bool {
		ref, ok := f.Owner.ForTask()
		return ok && ref.ID == made.Issue.ID && ref.Device == p.chat.hostID
	})
	eventually(t, "the task to have the run and its stage", func() bool {
		is := task()
		return is.Stage == agentproto.IssueStageTest && slices.ContainsFunc(is.Links, func(l agentproto.ResourceLink) bool {
			return l.Kind == agentproto.ResourceFlow && l.ID == id && l.Device == p.project.hostID && l.Relation == agentproto.RelationWorksOn
		})
	})
	callInto(t, ctx, p.project.rpc, "agent.flow.act", agentproto.FlowAct{Flow: id, Change: "yes", Do: agentproto.FlowDoAnswer, Node: "accept", Exit: agentproto.FlowExitOK}, nil)
	eventually(t, "the task to have the result", func() bool { return len(task().Comments) == 1 })
	said := task().Comments[0]
	if said.Text != "The list can be exported." || said.By.Device != p.project.hostID || len(said.Files) != 1 || said.Files[0].Size != 800<<10 {
		t.Fatalf("the task says %+v", said)
	}
	eventually(t, "the task to ask whether it is done", func() bool { return len(task().Finished(nil)) == 1 })
}
