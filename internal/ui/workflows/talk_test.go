//go:build !ios && !android

package workflows

import (
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// fakeTalk stands in for the chat beside the canvas.
type fakeTalk struct {
	// goes says that one goes along with the page, and shows that it is in
	// sight.
	goes, shows bool
	// asked are the chats that were shown, the last at the end, and front
	// counts those the user asked for.
	asked []Talk
	front int
	// about is what the chat is about by now, and busy that its agent works.
	about agentproto.FlowTalk
	busy  bool
	wrote string
}

func (a *fakeApp) Talk(t Talk, front bool) {
	a.beside.asked = append(a.beside.asked, t)
	if a.beside.about = t.About; front {
		a.beside.front++
	}
}
func (a *fakeApp) TalkGoes() bool   { return a.beside.goes }
func (a *fakeApp) TalkBeside() bool { return a.beside.shows }
func (a *fakeApp) Talked() (agentproto.FlowTalk, string, bool) {
	return a.beside.about, devRemote, a.beside.busy
}
func (a *fakeApp) TalkWrite(words string) { a.beside.wrote = words }

var byAgent = agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: "s-talk"}

// changes has an agent keep a Workflow as its next version.
func (a *fakeApp) changes(t agentproto.FlowTemplate, news map[string]string) agentproto.FlowTemplate {
	h := a.homes[devRemote]
	t = h.keep(t)
	i := slices.IndexFunc(h.own, func(o agentproto.FlowTemplate) bool { return o.ID == t.ID })
	h.own[i].By, h.own[i].News, h.own[i].ChangedAtMs = &byAgent, news, testNow.UnixMilli()
	a.store.HandleServerEvent(devRemote, "agent_flow_shelf_changed", []byte("{}"))
	return h.own[i]
}

// looksForHoles puts one more review before the user looks, and leaves the
// other one out.
func looksForHoles(d agentproto.FlowDrawing) []agentproto.FlowOp {
	safe := agentproto.FlowNode{Kind: agentproto.FlowNodeReview, Name: "Safety", Work: "Look for holes."}
	ops := []agentproto.FlowOp{{Op: agentproto.FlowOpOff, ID: "review"}, {Op: agentproto.FlowOpAdd, Node: &safe}}
	for _, w := range d.Wires {
		if w.To == "accept" {
			ops = append(ops, agentproto.FlowOp{Op: agentproto.FlowOpUnwire, ID: w.ID}, agentproto.FlowOp{Op: agentproto.FlowOpWire, Wire: &agentproto.FlowWire{From: w.From, Exit: w.Exit, To: "#1"}})
		}
	}
	return flow.NameOps(d, append(ops, agentproto.FlowOp{Op: agentproto.FlowOpWire, Wire: &agentproto.FlowWire{From: "#1", Exit: agentproto.FlowExitOK, To: "accept"}}))
}

// The beginning of a run says what the user wrote, and why Auto took its
// Workflow.
func TestARunSaysWhyItsWorkflowWasPicked(t *testing.T) {
	const wanted, why = "The typo on the sign-in page", "One small change, and nothing to plan"
	a := newFakeApp()
	id, err := a.homes[devRemote].begin(agentproto.FlowBegin{Change: "auto", Template: flow.BuiltInSmallFix, Name: "Typo", Wanted: wanted, Chosen: why, ProjectID: "p-kong"})
	if err != nil {
		t.Fatal(err)
	}
	s := showPage(t, a, 1280, 800)
	s.ctl.ShowRun(id)
	s.settle()
	s.ctl.board.sel = "start"
	s.settle()
	s.has(tx.FlowPanelWanted(), wanted, tx.FlowPanelChosen(), why)
	s.shot("run-start")
	p := showPhone(t, a)
	p.ctl.ShowRun(id)
	p.settle()
	p.ctl.board.sel = "start"
	p.settle()
	p.has(wanted, why)
	p.shot("phone-run-start")
}

// The chat goes along with what the page shows, and a button leads to it while
// it is out of sight.
func TestTheChatGoesAlongWithThePage(t *testing.T) {
	a := newFakeApp()
	own := a.release()
	a.inChat("run-1", flow.BuiltInDevelopment, play("plan"))
	a.beside.goes = true
	s := showPage(t, a, 1280, 800)
	s.ctl.ShowRun("run-1")
	s.settle()
	last := func() Talk {
		t.Helper()
		if len(a.beside.asked) == 0 {
			t.Fatal("no chat was shown")
		}
		return a.beside.asked[len(a.beside.asked)-1]
	}
	if got := last(); got.About != (agentproto.FlowTalk{About: agentproto.FlowTalkRun, ID: "run-1"}) || got.Owner.SessionID != chatOwner.ID || a.beside.front != 0 {
		t.Fatalf("beside the run stands %+v, asked for %d times", got, a.beside.front)
	}
	n := len(a.beside.asked)
	s.settle()
	if len(a.beside.asked) != n {
		t.Fatal("the chat is turned again and again")
	}
	s.ctl.ShowWorkflow(devRemote, own.ID)
	s.settle()
	if got := last(); got.About != (agentproto.FlowTalk{About: agentproto.FlowTalkWorkflow, ID: own.ID}) || got.Owner.SessionID != "" {
		t.Fatalf("beside the Workflow stands %+v", got)
	}
	s.press(tx.FlowTalk())
	if a.beside.front != 1 {
		t.Fatal("the button does not lead to the chat")
	}
	a.beside.shows = true
	s.settle()
	if s.offered(tx.FlowTalk()) {
		t.Fatal("a button leads to a chat that is in sight")
	}

	// One that the user shut does not come back by itself.
	a.beside.goes, a.beside.shows = false, false
	n = len(a.beside.asked)
	s.ctl.ShowWorkflow(devRemote, flow.BuiltInWriting)
	s.settle()
	if len(a.beside.asked) != n || !s.offered(tx.FlowTalk()) {
		t.Fatalf("a chat the user shut came back: %+v", a.beside.asked[n:])
	}
}

// A new Workflow begins with what the user says, and the page has it once the
// chat drew it.
func TestANewWorkflowBeginsWithASentence(t *testing.T) {
	a := newFakeApp()
	s := showPage(t, a, 1280, 800)
	s.press(tx.FlowNew())
	s.has(tx.FlowMakeTitle(), tx.FlowMakeText())
	if got := a.beside.about.About; got != agentproto.FlowTalkNew || a.beside.front != 1 || s.ctl.Place() != "new\n"+devRemote {
		t.Fatalf("the page shows %q beside a chat about %q", s.ctl.Place(), got)
	}
	s.press(tx.FlowMakeNotes())
	if a.beside.wrote != tx.FlowMakeNotes() {
		t.Fatalf("the message box has %q", a.beside.wrote)
	}
	s.shot("talk-new")
	a.beside.busy = true
	s.settle()
	s.has(tx.FlowMakeBusy())
	s.hasNot(tx.FlowMakeTitle())
	s.shot("talk-new-busy")
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("something was kept before it was said: %v", calls)
	}
	small, _ := a.homes[devRemote].template(flow.BuiltInSmallFix)
	made := a.changes(agentproto.FlowTemplate{Name: "Release notes", Drawing: small.Drawing.Clone()}, nil)
	a.beside.about, a.beside.busy = agentproto.FlowTalk{About: agentproto.FlowTalkWorkflow, ID: made.ID}, false
	s.settle()
	if got := s.ctl.Place(); got != "workflow\n"+devRemote+"\n"+made.ID || s.ctl.board.news != nil {
		t.Fatalf("the page shows %q, news %+v", got, s.ctl.board.news)
	}
}

// What an agent changed in a Workflow is marked and said, until the user takes
// it back, has seen it, or some time has gone by.
func TestWhatAnAgentChangedCanBeTakenBack(t *testing.T) {
	a := newFakeApp()
	own := a.release()
	s := showPage(t, a, 1280, 800)
	s.ctl.ShowWorkflow(devRemote, own.ID)
	s.settle()
	safe := func(d agentproto.FlowDrawing) string {
		if i := slices.IndexFunc(d.Nodes, func(n agentproto.FlowNode) bool { return n.Name == "Safety" }); i >= 0 {
			return d.Nodes[i].ID
		}
		return ""
	}
	has := func() bool { return safe(s.own().Drawing) != "" }
	change := func(words string) {
		next, _ := a.homes[devRemote].template(own.ID)
		if next.Changed = words; !has() {
			var err error
			if next.Drawing, err = flow.Edit(next.Drawing, looksForHoles(next.Drawing)); err != nil {
				t.Fatal(err)
			}
		}
		a.changes(next, map[string]string{safe(next.Drawing): agentproto.FlowFitAdded, "review": agentproto.FlowFitOut})
		s.settle()
	}
	change("Another agent looks for holes")
	s.has("Another agent looks for holes")
	if news := s.ctl.board.news; news.word(tx, safe(s.own().Drawing)) != tx.FlowNewsAdded() || news.word(tx, "review") != "" {
		t.Fatalf("the news are %+v", news)
	}
	s.shot("talk-news")
	a.takeCalls()
	s.press(tx.FlowUndo())
	if got := s.kept(); has() || got != changedUndone {
		t.Fatalf("the change is there still: %v, kept as %q", has(), got)
	}
	s.hasNot("Another agent looks for holes")

	// The user has seen it: it stays, and is nothing new.
	change("Again")
	s.press(tx.FlowNewsSeen())
	if s.hasNot("Again"); !has() || s.ctl.board.news != nil {
		t.Fatal("what the user has seen went, or is new still")
	}
	change("Once more")
	s.has("Once more")
	a.later = newsLast + time.Minute
	s.settle()
	s.hasNot("Once more")
}

// The version an agent made of one of Kong's goes when its change is taken
// back.
func TestAChangeOfOneOfKongsCanBeTakenBack(t *testing.T) {
	a := newFakeApp()
	s := showPage(t, a, 1280, 800)
	s.ctl.ShowWorkflow(devRemote, flow.BuiltInSmallFix)
	s.settle()
	next, _ := a.homes[devRemote].template(flow.BuiltInSmallFix)
	next.ID, next.Base, next.BuiltIn, next.Changed = "", flow.BuiltInSmallFix, false, "Says more about the work"
	made := a.changes(next, map[string]string{"build": agentproto.FlowFitChanged})
	s.settle()
	if got := s.ctl.Place(); got != "workflow\n"+devRemote+"\n"+made.ID {
		t.Fatalf("the page shows %q", got)
	}
	s.has("Says more about the work")
	s.press(tx.FlowUndo())
	if len(a.homes[devRemote].own) != 0 || s.ctl.Place() != "workflow\n"+devRemote+"\n"+flow.BuiltInSmallFix {
		t.Fatalf("after the undo the page shows %q, calls %v", s.ctl.Place(), a.takeCalls())
	}
}

// What the chat of a run changed in it is taken back as one, on the canvas and
// on a phone.
func TestWhatAnAgentChangedInARunCanBeTakenBack(t *testing.T) {
	const why = "Another agent looks for holes before it is merged"
	begin := func(a *fakeApp) {
		a.inChat("run-1", flow.BuiltInDevelopment, play("build"))
	}
	fit := func(a *fakeApp) {
		h := a.homes[devRemote]
		h.must("run-1", byAgent, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{Why: why, Ops: looksForHoles(h.runs["run-1"].Drawing())}}}, nil)
		a.moved("run-1")
	}
	a := newFakeApp()
	begin(a)
	s := showPage(t, a, 1280, 800)
	s.ctl.ShowRun("run-1")
	s.settle()
	fit(a)
	s.settle()
	s.has(why)
	if got := s.fitsShown(); !strings.Contains(got, "review:"+agentproto.FlowFitOut) || !strings.Contains(got, ":"+agentproto.FlowFitAdded) {
		t.Fatalf("the run differs in %q", got)
	}
	s.shot("talk-run-news")
	a.takeCalls()
	s.press(tx.FlowUndo())
	s.settle()
	if got := s.fitsShown(); got != "" {
		t.Fatalf("after the undo the run differs in %q, calls %v", got, a.takeCalls())
	}
	s.hasNot(why)
	if s.ctl.board.news != nil {
		t.Fatalf("the change is news still: %+v", s.ctl.board.news)
	}

	p := newFakeApp()
	begin(p)
	s = showPhone(t, p)
	s.ctl.ShowRun("run-1")
	s.settle()
	fit(p)
	s.settle()
	s.has(why, tx.FlowNewsAdded())
	s.shot("phone-talk-run-news")
	s.press(tx.FlowUndo())
	s.settle()
	s.hasNot(why)
	if got := s.fitsShown(); got != "" {
		t.Fatalf("after the undo the run differs in %q", got)
	}
}
