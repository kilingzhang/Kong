//go:build !ios && !android

package workflows

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

const (
	planWhy  = "A release of settings needs no review, and has to be tried on the test environment first."
	shipName = "Ship 2.1"
)

// release keeps a Workflow of the user's own: Development under another name.
func (a *fakeApp) release() agentproto.FlowTemplate {
	h := a.homes[devRemote]
	dev, _ := h.template(flow.BuiltInDevelopment)
	return h.keep(agentproto.FlowTemplate{Name: "Release", About: "Plan, build, check, and ship.", Drawing: dev.Drawing.Clone(), Changed: changedCopied})
}

// fit has the session of Plan fit a run to its work: it leaves the review
// out and adds a node behind the user's acceptance. Then the user rewrites
// what Build is told.
func (a *fakeApp) fit(id string) {
	h := a.homes[devRemote]
	deploy := agentproto.FlowNode{Kind: agentproto.FlowNodeAgent, Name: "Deploy to test", Work: "Deploy the build to the test environment."}
	ops := flow.NameOps(h.runs[id].Drawing(), []agentproto.FlowOp{
		{Op: agentproto.FlowOpOff, ID: "review"},
		{Op: agentproto.FlowOpAdd, Node: &deploy},
		{Op: agentproto.FlowOpUnwire, ID: "accept-ok-merge"},
		{Op: agentproto.FlowOpWire, Wire: &agentproto.FlowWire{From: "accept", Exit: agentproto.FlowExitOK, To: "#1"}},
		{Op: agentproto.FlowOpWire, Wire: &agentproto.FlowWire{From: "#1", Exit: agentproto.FlowExitOK, To: "merge"}},
	})
	plan := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: "s-plan", Name: "Release · Plan"}
	h.must(id, plan, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{Ops: ops, Why: planWhy}}}, nil)
	build, _ := h.runs[id].Drawing().Node("build")
	build.Work = "Do the items of the plan, and write a test for each."
	h.must(id, byYou, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{Ops: []agentproto.FlowOp{{Op: agentproto.FlowOpSet, Node: &build}}}}}, nil)
}

// fitted is a run of the user's own Workflow that waits for their yes to
// the plan, fitted by the plan.
func (a *fakeApp) fitted(id string) agentproto.FlowTemplate {
	own := a.release()
	a.homes[devRemote].start(id, agentproto.FlowStart{
		Name: shipName, Wanted: "Ship version 2.1.", Template: own.ID, Version: own.Version, Drawing: own.Drawing.Clone(),
		Project: kongProject, Folder: "/work/kong-wf", Worktree: true, Branch: "kong/wf-1", Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex},
	}, play().asking("agree"))
	a.fit(id)
	return own
}

// pressIn presses a button inside something with a name: a row of a list.
func (s *screen) pressIn(row, name string) {
	s.t.Helper()
	var in ui.Rect
	for _, n := range s.AccessAll() {
		if n.Name == row && n.Bounds.W > 0 {
			in = n.Bounds
			break
		}
	}
	if in.W == 0 {
		s.t.Fatalf("nothing named %q, texts=%q", row, s.Texts())
	}
	for _, n := range s.AccessAll() {
		r := n.Bounds
		if n.Name == name && n.Role == ui.RoleButton && !n.Disabled && r.W > 0 && r.X >= in.X && r.X+r.W <= in.X+in.W && r.Y >= in.Y && r.Y+r.H <= in.Y+in.H {
			s.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			s.settle()
			return
		}
	}
	s.t.Fatalf("%q has no button %q, texts=%q", row, name, s.Texts())
}

// fitsShown are the differences the app holds of the run on the canvas.
func (s *screen) fitsShown() string {
	var out []string
	for _, f := range s.ctl.board.run.Fits {
		text := f.Node + ":" + f.How
		if f.Kept {
			text += "+"
		}
		out = append(out, text)
	}
	return strings.Join(out, " ")
}

// What a run changed against its Workflow is counted in its strip and listed
// with who did it and why. A press puts a node back, another takes a change
// into the Workflow, and the node that asks for the user's yes says what
// that yes covers.
func TestWhatARunChangedIsListed(t *testing.T) {
	a := newFakeApp()
	own := a.fitted("run-1")
	s := showPage(t, a, 1280, 800)
	b := func() *board { return s.ctl.board }
	if got := s.fitsShown(); got != "build:changed review:out n1:added" {
		t.Fatalf("the run differs in %s", got)
	}
	rowReview, rowDeploy, rowBuild := tx.FlowFitOff()+" "+tx.FlowWordReview(), tx.FlowFitAdded()+" Deploy to test", tx.FlowFitChanged()+" "+tx.FlowWordBuild()

	// The strip counts them; the list is shut until it is asked for.
	s.has(tx.FlowFitsCount(3))
	s.hasNot(tx.FlowFitsHint())
	s.press(tx.FlowFitsCount(3))
	s.has(tx.FlowFitsTitle(), tx.FlowFitsHint(), tx.FlowFitOff(), tx.FlowFitAdded(), tx.FlowFitChanged(), "Deploy to test",
		tx.FlowFitSaid(tx.FlowWordPlan(), planWhy), tx.IssueYou(), tx.FlowFitBringBack(), tx.FlowFitTakeOut(), tx.FlowFitPutBack(), tx.FlowFitAlways(), tx.FlowFitsOpen())
	s.hasNot(tx.FlowFitKept(), tx.FlowFitsBuiltIn(), tx.FlowFitsDeleted(), "Release · Plan")
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("opening the list called %v", calls)
	}
	s.shot("fits-list")

	// A second press on the count shuts the list, a third opens it again.
	s.press(tx.FlowFitsCount(3))
	if b().fits != nil {
		t.Fatal("a second press on the count left the list open")
	}
	s.hasNot(tx.FlowFitsHint())
	s.press(tx.FlowFitsCount(3))
	s.has(tx.FlowFitsHint())

	// A press on a name brings that node into view.
	b().view.Pan(-4000, 0)
	s.settle()
	if b().inView(b().node("n1")) {
		t.Fatal("the new node is still in view after the canvas moved away")
	}
	s.pressIn(rowDeploy, "Deploy to test")
	for range 60 {
		s.Frame()
	}
	if !b().inView(b().node("n1")) || b().sel != "" {
		t.Fatalf("a press on the name did not bring the node into view, picked %q", b().sel)
	}

	// The node that asks for the yes to the plan says what the run changed,
	// and leads to the list.
	s.Key(0, ui.KeyEscape)
	s.settle()
	s.hasNot(tx.FlowFitsTitle())
	b().goTo(b().node("agree"))
	for range 60 {
		s.Frame()
	}
	s.pressNode("agree")
	if b().sel != "agree" {
		t.Fatalf("the node that asks is not picked: %q", b().sel)
	}
	s.has(tx.FlowFitsTitle(), tx.FlowFitOff(), tx.FlowFitAdded(), tx.FlowWordReview())
	s.hasNot(tx.FlowFitsHint())
	s.shot("fits-asking")
	s.press(tx.FlowFitsTitle())
	if b().sel != "" || !b().fitsShow() {
		t.Fatalf("from the node that asks the list did not open: picked %q", b().sel)
	}
	s.has(tx.FlowFitsHint())
	// A node that asks nothing says nothing of it, and the list comes back
	// when its panel goes.
	b().sel = "build"
	s.settle()
	s.hasNot(tx.FlowFitsTitle(), tx.FlowFitsHint())
	s.press(tx.FlowPanelClose())
	s.has(tx.FlowFitsHint())

	// One press brings the review back.
	s.pressIn(rowReview, tx.FlowFitBringBack())
	if got := s.sent(); got != `act {"flow":"run-1","do":"restore","node":"review"}` {
		t.Fatalf("bringing it back sent %s", got)
	}
	if got := s.fitsShown(); got != "build:changed n1:added" || b().node("review").Off {
		t.Fatalf("after bringing the review back: %s", got)
	}
	s.has(tx.FlowFitsCount(2))
	s.hasNot(tx.FlowFitBringBack(), rowReview)

	// From now on: the Workflow gets the new node, and the row says so.
	s.pressIn(rowDeploy, tx.FlowFitAlways())
	if got := s.sent(); got != `template.take {"flow":"run-1","node":"n1"}` {
		t.Fatalf("from now on sent %s", got)
	}
	kept := s.own()
	if n, ok := kept.Drawing.Node("n1"); !ok || n.Name != "Deploy to test" || kept.Version != own.Version+1 || kept.Changed != "From a run: added Deploy to test." {
		t.Fatalf("the Workflow after taking the node: version %d, %q", kept.Version, kept.Changed)
	}
	if got := s.fitsShown(); got != "build:changed n1:added+" {
		t.Fatalf("the run does not say its Workflow has it: %s", got)
	}
	s.has(tx.FlowFitKept())
	if !s.offered(tx.FlowFitAlways()) {
		t.Fatal("the change that is not in the Workflow offers nothing")
	}
	s.shot("fits-kept")

	// What is added goes with one press, and the wire it stood in comes back.
	s.pressIn(rowDeploy, tx.FlowFitTakeOut())
	if got := s.sent(); got != `act {"flow":"run-1","do":"restore","node":"n1"}` {
		t.Fatalf("taking it out sent %s", got)
	}
	if got := s.fitsShown(); got != "build:changed" || b().node("n1") != nil {
		t.Fatalf("after taking the new node out: %s", got)
	}
	// The last one is put back: nothing differs, the strip counts nothing,
	// and the list says so.
	s.pressIn(rowBuild, tx.FlowFitPutBack())
	a.takeCalls()
	if got := s.fitsShown(); got != "" {
		t.Fatalf("after putting all back: %s", got)
	}
	s.has(tx.FlowFitsNone())
	s.hasNot(tx.FlowFitsHint(), tx.FlowFitPutBack())
	if s.offered(tx.FlowFitsCount(1)) {
		t.Fatal("the strip still counts a change")
	}

	// Escape shuts the list.
	s.Key(0, ui.KeyEscape)
	s.settle()
	if b().fits != nil {
		t.Fatal("Escape did not shut the list")
	}
	s.hasNot(tx.FlowFitsNone())
}

// The Workflow that took a change says so among its versions, in the
// reader's words, and the list of the run leads there.
func TestAChangeTakenFromARunIsAVersion(t *testing.T) {
	a := newFakeApp()
	a.fitted("run-1")
	s := showPage(t, a, 1280, 800)
	s.press(tx.FlowFitsCount(3))
	for _, row := range []string{tx.FlowFitOff() + " " + tx.FlowWordReview(), tx.FlowFitChanged() + " " + tx.FlowWordBuild()} {
		s.pressIn(row, tx.FlowFitAlways())
	}
	a.takeCalls()
	s.press(tx.FlowFitsOpen())
	if s.ctl.at.template == "" || s.ctl.board.run != nil {
		t.Fatalf("the Workflow does not show: %+v", s.ctl.at)
	}
	if n := s.ctl.board.node("review"); n == nil || !n.Off {
		t.Fatal("the Workflow did not leave the review out")
	}
	s.choose(tx.FlowMore(), tx.FlowVersions())
	s.has(tx.FlowVersionN(3), tx.FlowChangedRunChanged(tx.FlowWordBuild()), tx.FlowChangedRunOut(tx.FlowWordReview()), tx.FlowChangedCopied())
	s.hasNot("From a run")
	for words, want := range map[string]string{
		"From a run: added Deploy to test.":   tx.FlowChangedRunAdded("Deploy to test"),
		"From a run: switched on Look.":       tx.FlowChangedRunOn(tx.FlowWordLook()),
		"From a run: new ways from Check.":    tx.FlowChangedRunWays(tx.FlowWordCheck()),
		"From a run: left out a. b.":          tx.FlowChangedRunOut("a. b"),
		"From a run: added .":                 "From a run: added .",
		"From a run: added Deploy":            "From a run: added Deploy",
		"An agent wrote this. From a run: x.": "An agent wrote this. From a run: x.",
	} {
		if got := changedSay(tx, words); got != want {
			t.Errorf("%q is said as %q, want %q", words, got, want)
		}
	}
}

// A Workflow that comes with Kong is not changed. What a run of it changed
// goes, from now on, into the version the run's project has of it, which the
// first change makes: the list says so before, and leads to that version
// after. A run that changed nothing counts nothing.
func TestARunOfOneOfKongsWorkflowsGivesItsProjectAVersion(t *testing.T) {
	a := newFakeApp()
	a.development("run-1", wanted, play().asking("agree"))
	s := showPage(t, a, 1280, 800)
	if s.offered(tx.FlowFitsCount(1)) || len(s.ctl.board.run.Fits) != 0 {
		t.Fatal("a run that changed nothing counts a change")
	}
	a.fit("run-1")
	a.moved("run-1")
	s.settle()
	s.press(tx.FlowFitsCount(3))
	forProject := tx.FlowFitsForProject(tx.FlowWordDevelopment(), "Kong")
	s.has(forProject, tx.FlowFitBringBack(), tx.FlowFitAlways())
	s.hasNot(tx.FlowFitsOpen(), tx.FlowFitKept(), tx.FlowFitsBuiltIn(), tx.FlowFitsDeleted())
	if s.offered(tx.FlowKeepRun()) {
		t.Fatal("the list offers to keep the run where its project takes the changes")
	}
	s.shot("fits-kongs")

	// The first change taken makes the project's version, as Kong has the
	// Workflow, and is that version's next.
	s.pressIn(tx.FlowFitOff()+" "+tx.FlowWordReview(), tx.FlowFitAlways())
	if got := s.sent(); got != `template.take {"flow":"run-1","node":"review"}` {
		t.Fatalf("from now on sent %s", got)
	}
	own := s.own()
	if n, _ := own.Drawing.Node("review"); !n.Off || own.Base != flow.BuiltInDevelopment || own.Project == nil || own.Project.ID != "p-kong" || own.Version != 2 || own.BuiltIn {
		t.Fatalf("the project's version: %+v", own)
	}
	if got := s.fitsShown(); got != "build:changed review:out+ n1:added" {
		t.Fatalf("after the first change the run shows %s", got)
	}
	s.has(tx.FlowFitsProjectVersion("Kong"), tx.FlowFitsOpen(), tx.FlowFitKept(), tx.FlowFitAlways())
	s.hasNot(forProject)
	s.shot("fits-kongs-version")
	// The next one goes into the same version.
	s.pressIn(tx.FlowFitAdded()+" Deploy to test", tx.FlowFitAlways())
	a.takeCalls()
	if own = s.own(); own.Version != 3 {
		t.Fatalf("the second change made version %d", own.Version)
	}

	// The list leads to that version, which says whose it is and what its
	// versions changed, and leads back to Kong's.
	s.press(tx.FlowFitsOpen())
	if s.ctl.at.template != own.ID {
		t.Fatalf("the page shows %+v", s.ctl.at)
	}
	if got, want := s.menuLines(tx.FlowMore()), []string{tx.FlowMenuRename(), tx.FlowCopy(), tx.FlowVersions(), tx.FlowScopeTitle(), tx.FlowMenuSchedule(), tx.FlowMenuRuns(), tx.FlowMenuRestore()}; !slices.Equal(got, want) {
		t.Fatalf("the project's version offers %v, not %v", got, want)
	}
	s.choose(tx.FlowMore(), tx.FlowVersions())
	s.has(tx.FlowChangedForProject(), tx.FlowChangedRunOut(tx.FlowWordReview()), tx.FlowChangedRunAdded("Deploy to test"))
	s.shot("project-version")
	s.Key(0, ui.KeyEscape)
	s.settle()

	// Going back to Kong's asks first, and then the page shows Kong's.
	s.choose(tx.FlowMore(), tx.FlowMenuRestore())
	s.has(tx.FlowRestoreTitle(tx.FlowWordDevelopment()), tx.FlowRestoreText())
	s.shot("restore")
	s.press(tx.FlowRestoreDo())
	if calls := a.takeCalls(); len(calls) != 1 || !strings.HasPrefix(calls[0], "template.delete ") || s.ctl.at.template != flow.BuiltInDevelopment {
		t.Fatalf("going back called %v, the page shows %+v", calls, s.ctl.at)
	}
}

// A run of one of Kong's Workflows that has no project has nowhere to put a
// change: it offers to keep the run as a Workflow instead, and Kong offers
// nothing for it. A run whose Workflow was taken away says so.
func TestARunWithNowhereToPutItsChanges(t *testing.T) {
	a := newFakeApp()
	h := a.homes[devRemote]
	dev, _ := h.template(flow.BuiltInDevelopment)
	h.start("run-1", agentproto.FlowStart{Name: wanted, Wanted: wanted, Template: dev.ID, Version: dev.Version, Drawing: dev.Drawing.Clone()}, play().asking("agree"))
	a.fit("run-1")
	h.often = map[string]int{"out:review": 5}
	s := showPage(t, a, 1280, 800)
	s.press(tx.FlowFitsCount(3))
	s.has(tx.FlowFitsBuiltIn(), tx.FlowKeepRun(), tx.FlowFitBringBack())
	s.hasNot(tx.FlowFitAlways(), tx.FlowFitsOpen(), tx.FlowFitKept(), tx.FlowFitOften(5), tx.FlowFitNo())
	s.press(tx.FlowKeepRun())
	own := s.own()
	if _, ok := own.Drawing.Node("n1"); !ok || s.ctl.at.template != own.ID || own.Base != "" || own.Project != nil {
		t.Fatalf("the run was not kept as a Workflow that shows: %+v", s.ctl.at)
	}

	// A run whose Workflow was taken away says so.
	b := newFakeApp()
	gone := b.fitted("run-2")
	h = b.homes[devRemote]
	h.own = slices.DeleteFunc(h.own, func(t agentproto.FlowTemplate) bool { return t.ID == gone.ID })
	s = showPage(t, b, 1280, 800)
	s.press(tx.FlowFitsCount(3))
	s.has(tx.FlowFitsDeleted(), tx.FlowFitBringBack())
	s.hasNot(tx.FlowFitAlways(), tx.FlowFitsOpen(), tx.FlowFitsBuiltIn())
}

// What enough runs of a Workflow did in the same way is offered to it: the
// count says so, and the change asks. A no is sent and nobody is asked
// again; the change is still taken by hand, and a yes takes it.
func TestAChangeEnoughRunsMadeIsOfferedToTheWorkflow(t *testing.T) {
	a := newFakeApp()
	a.fitted("run-1")
	h := a.homes[devRemote]
	h.often = map[string]int{"out:review": 3}
	s := showPage(t, a, 1280, 800)
	rowReview, rowDeploy := tx.FlowFitOff()+" "+tx.FlowWordReview(), tx.FlowFitAdded()+" Deploy to test"
	count := tx.FlowFitsCount(3)
	asks := count + tx.FlowListSep() + tx.FlowFitsOffered()
	if !s.offered(asks) || s.offered(count) {
		t.Fatalf("the count does not say that something is offered, texts=%q", s.Texts())
	}
	s.shot("fits-offered-strip")
	s.press(asks)
	s.has(tx.FlowFitOften(3), tx.FlowFitNo())
	nos := 0
	for _, n := range s.AccessAll() {
		if n.Name == tx.FlowFitNo() && n.Role == ui.RoleButton && n.Bounds.W > 0 {
			nos++
		}
	}
	if nos != 1 {
		t.Fatalf("%d changes ask", nos)
	}
	s.shot("fits-offered")

	// No: it is said to the computer, and the change asks no more. It can
	// still be taken.
	s.pressIn(rowReview, tx.FlowFitNo())
	if got := s.sent(); got != `template.decline {"flow":"run-1","node":"review"}` {
		t.Fatalf("the no was sent as %s", got)
	}
	s.hasNot(tx.FlowFitOften(3), tx.FlowFitNo())
	if !s.offered(count) || s.offered(asks) || s.ctl.board.fits == nil {
		t.Fatalf("after the no the count still says so, or the list shut")
	}
	s.has(tx.FlowFitAlways())

	// Another change gets to its number while the list shows: the computer
	// says that its Workflows changed, and the run is read again.
	h.often["added:n1"] = 4
	a.store.HandleServerEvent(devRemote, "agent_flow_shelf_changed", nil)
	s.settle()
	s.settle()
	s.has(tx.FlowFitOften(4), tx.FlowFitNo())
	// Yes: the Workflow takes it, and nothing is left to ask.
	s.pressIn(rowDeploy, tx.FlowFitAlways())
	if got := s.sent(); got != `template.take {"flow":"run-1","node":"n1"}` {
		t.Fatalf("the yes was sent as %s", got)
	}
	s.hasNot(tx.FlowFitOften(4), tx.FlowFitNo())
	if got := s.fitsShown(); got != "build:changed review:out n1:added+" {
		t.Fatalf("after the yes the run shows %s", got)
	}

	// A no the computer does not take is said, and the change goes on asking.
	h.often["changed:build"] = 3
	a.store.HandleServerEvent(devRemote, "agent_flow_shelf_changed", nil)
	s.settle()
	s.settle()
	a.refuse = errors.New("the disk is full")
	s.pressIn(tx.FlowFitChanged()+" "+tx.FlowWordBuild(), tx.FlowFitNo())
	a.takeCalls()
	a.refuse = nil
	if len(a.toasts) != 1 || !strings.Contains(a.toasts[0], "the disk is full") {
		t.Fatalf("a refused no said %q", a.toasts)
	}
	s.has(tx.FlowFitOften(3), tx.FlowFitNo())

	// On a phone the list asks the same.
	p := showPhone(t, a)
	p.press(shipName)
	p.shot("phone-fits-offered-line")
	p.press(tx.FlowFitsLine(strings.Join([]string{tx.FlowFitChangedName(tx.FlowWordBuild()), tx.FlowFitOutName(tx.FlowWordReview()), tx.FlowFitAddedName("Deploy to test")}, tx.FlowListSep())))
	p.has(tx.FlowFitOften(3), tx.FlowFitNo())
	p.shot("phone-fits-offered")
}

// In a narrow window the strip has no room for the count: the menu has the
// list. Where the canvas has no room for a panel beside it either, the list
// is a sheet.
func TestTheChangesOfARunInANarrowWindow(t *testing.T) {
	a := newFakeApp()
	a.fitted("run-1")
	s := showPage(t, a, 520, 700)
	if s.offered(tx.FlowFitsCount(3)) {
		t.Fatal("a tight strip shows the count")
	}
	a.pick(t, "flow-run-more", tx.FlowFitsTitle())
	s.settle()
	s.has(tx.FlowFitsTitle(), tx.FlowFitsHint(), tx.FlowFitBringBack(), tx.FlowFitAlways())
	lists := func() int { return strings.Count(strings.Join(s.Texts(), "\n"), tx.FlowFitsHint()) }
	if n := lists(); n != 1 {
		t.Fatalf("the list shows %d times", n)
	}
	s.shot("fits-narrow")
	s.Key(0, ui.KeyEscape)
	s.settle()
	if s.ctl.board.fits != nil {
		t.Fatal("Escape did not shut the list")
	}

	// Narrower still, the list is a sheet, and the only list.
	s.resize(400, 700)
	s.settle()
	a.pick(t, "flow-run-more", tx.FlowFitsTitle())
	s.settle()
	if n := lists(); n != 1 {
		t.Fatalf("with no room for a panel the list shows %d times", n)
	}
	s.has(tx.FlowFitBringBack(), tx.FlowFitAlways())
	s.shot("fits-narrowest")
	s.Key(0, ui.KeyEscape)
	s.settle()
	if s.ctl.board.fits != nil || lists() != 0 {
		t.Fatal("Escape did not shut the sheet")
	}
	// So does a press beside it.
	a.pick(t, "flow-run-more", tx.FlowFitsTitle())
	s.settle()
	if lists() != 1 {
		t.Fatal("the sheet did not open again")
	}
	s.ClickAt(200, 160)
	s.settle()
	if s.ctl.board.fits != nil || lists() != 0 {
		t.Fatal("a press beside the sheet left it open")
	}
}

// On the phone the run says under its map how it differs; a press opens the
// list as a sheet, and the sheet of the node that asks says it too.
func TestTheChangesOfARunOnThePhone(t *testing.T) {
	a := newFakeApp()
	a.fitted("run-1")
	s := showPhone(t, a)
	s.press(shipName)
	b := func() *board { return s.ctl.board }
	line := tx.FlowFitsLine(strings.Join([]string{tx.FlowFitChangedName(tx.FlowWordBuild()), tx.FlowFitOutName(tx.FlowWordReview()), tx.FlowFitAddedName("Deploy to test")}, tx.FlowListSep()))
	s.has(tx.FlowFitsCount(3))
	s.shot("phone-fits-line")
	s.press(line)
	if !b().fitsShow() {
		t.Fatal("the line did not open the list")
	}
	s.has(tx.FlowFitsTitle(), tx.FlowFitsHint(), tx.FlowFitSaid(tx.FlowWordPlan(), planWhy), tx.FlowFitBringBack(), tx.FlowFitAlways())
	s.shot("phone-fits-list")
	s.pressIn(tx.FlowFitOff()+" "+tx.FlowWordReview(), tx.FlowFitBringBack())
	if got := s.sent(); got != `act {"flow":"run-1","do":"restore","node":"review"}` {
		t.Fatalf("bringing it back sent %s", got)
	}
	s.pressIn(tx.FlowFitAdded()+" Deploy to test", tx.FlowFitAlways())
	if got := s.sent(); got != `template.take {"flow":"run-1","node":"n1"}` {
		t.Fatalf("from now on sent %s", got)
	}
	s.has(tx.FlowFitKept())
	s.Key(0, ui.KeyEscape)
	s.settle()
	if b().fits != nil {
		t.Fatal("the sheet is still open")
	}
	s.has(tx.FlowFitsCount(2))

	// The sheet of the node that asks.
	s.press(tx.FlowWordYouAgree())
	s.has(tx.FlowFitsTitle(), tx.FlowFitAdded(), tx.FlowFitChanged())
	s.shot("phone-fits-asking")
}

// The part a task shows of its run tells the node that asks what the run
// changed, over the answers: a yes there is a yes to that too. A press opens
// the run with the list.
func TestATaskSaysWhatItsRunChangedWhereItAsks(t *testing.T) {
	a := newFakeApp()
	own := a.release()
	a.homes[devRemote].start("run-1", agentproto.FlowStart{
		Owner: taskOwner, Name: own.Name, Wanted: taskOwner.Title, Template: own.ID, Version: own.Version, Drawing: own.Drawing.Clone(),
		Project: kongProject, Folder: "/work/kong-wf", Worktree: true, Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex},
	}, play().asking("agree"))
	s := showOwner(t, a, 1000, 900, nil)
	lead := tx.FlowFitsLine("")
	line := tx.FlowFitsLine(strings.Join([]string{
		tx.FlowFitChangedName(tx.FlowWordBuild()), tx.FlowFitOutName(tx.FlowWordReview()), tx.FlowFitAddedName("Deploy to test"),
	}, tx.FlowListSep()))

	// A run that is as its Workflow has it says nothing.
	if s.hasNot(lead); !s.offered(tx.FlowExitAgree()) {
		t.Fatalf("the node does not ask, texts=%q", s.Texts())
	}

	// The run is fitted: the line stands over the answers.
	a.fit("run-1")
	a.moved("run-1")
	s.settle()
	s.has(line)
	var at, yes ui.Rect
	for _, n := range s.AccessAll() {
		if n.Role != ui.RoleButton || n.Bounds.W == 0 {
			continue
		}
		switch n.Name {
		case line:
			at = n.Bounds
		case tx.FlowExitAgree():
			yes = n.Bounds
		}
	}
	if at.W == 0 || yes.W == 0 || at.Y+at.H > yes.Y || at.X+at.W > 850 {
		t.Fatalf("the line lies at %v, the yes at %v", at, yes)
	}
	s.shot("task-fits")

	// A press shows the run on the Workflow side with the list open, and
	// changes nothing.
	a.takeCalls()
	s.press(line)
	if calls := a.takeCalls(); len(calls) != 0 || a.sides != 1 || s.ctl.at.run != "run-1" || s.ctl.board == nil || s.ctl.board.fits == nil {
		t.Fatalf("the line sent %v, turned %d times, shows %q", calls, a.sides, s.ctl.at.run)
	}

	// Once the node is answered, nothing asks and the line is gone with the
	// answers.
	a.homes[devRemote].scripts["run-1"] = play("build")
	s.press(tx.FlowExitAgree())
	a.moved("run-1")
	s.settle()
	s.hasNot(lead)
	if s.offered(tx.FlowExitAgree()) {
		t.Fatal("the yes is still offered after the answer")
	}

	// A phone shows the line no wider than its screen.
	b := newFakeApp()
	own = b.release()
	b.homes[devRemote].start("run-1", agentproto.FlowStart{
		Owner: taskOwner, Name: own.Name, Wanted: taskOwner.Title, Template: own.ID, Version: own.Version, Drawing: own.Drawing.Clone(),
		Project: kongProject, Folder: "/work/kong-wf", Worktree: true, Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex},
	}, play().asking("agree"))
	b.fit("run-1")
	p := showOwner(t, b, phoneW, phoneH, nil)
	p.settle()
	found := false
	for _, n := range p.AccessAll() {
		if n.Name == line && n.Role == ui.RoleButton && n.Bounds.W > 0 {
			found = true
			if n.Bounds.X+n.Bounds.W > phoneW {
				t.Errorf("the line reaches to %v, the screen is %v wide", n.Bounds.X+n.Bounds.W, phoneW)
			}
		}
	}
	if !found {
		t.Fatalf("the phone lacks the line, texts=%q", p.Texts())
	}
	p.shot("task-fits-phone")
}

// What else the list says: that a node was taken out for good, that a change
// left the Workflow not adding up, and that the Workflow got a change from
// elsewhere, as soon as its computer says that its Workflows changed.
func TestTheListOfChangesSaysWhatBecameOfTheWorkflow(t *testing.T) {
	a := newFakeApp()
	h := a.homes[devRemote]
	small, _ := h.template(flow.BuiltInSmallFix)
	own := h.keep(agentproto.FlowTemplate{Name: "Hotfix", About: "Build and ship.", Drawing: small.Drawing.Clone(), Changed: changedCopied})
	h.start("run-1", agentproto.FlowStart{
		Name: shipName, Wanted: "Ship version 2.1.", Template: own.ID, Version: own.Version, Drawing: own.Drawing.Clone(),
		Project: kongProject, Folder: "/work/kong-wf", Worktree: true, Branch: "kong/wf-1", Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex},
	}, play("build"))
	// The session of Build takes the check out, and puts two nodes in a row
	// behind the user's acceptance.
	tag := agentproto.FlowNode{Kind: agentproto.FlowNodeAgent, Name: "Tag the build", Work: "Tag the commit that was accepted."}
	tell := agentproto.FlowNode{Kind: agentproto.FlowNodeAgent, Name: "Tell the team", Work: "Write to the team what ships."}
	ops := flow.NameOps(h.runs["run-1"].Drawing(), []agentproto.FlowOp{
		{Op: agentproto.FlowOpRemove, ID: "check"},
		{Op: agentproto.FlowOpWire, Wire: &agentproto.FlowWire{From: "build", Exit: agentproto.FlowExitOK, To: "accept"}},
		{Op: agentproto.FlowOpAdd, Node: &tag},
		{Op: agentproto.FlowOpAdd, Node: &tell},
		{Op: agentproto.FlowOpUnwire, ID: "accept-ok-merge"},
		{Op: agentproto.FlowOpWire, Wire: &agentproto.FlowWire{From: "accept", Exit: agentproto.FlowExitOK, To: "#1"}},
		{Op: agentproto.FlowOpWire, Wire: &agentproto.FlowWire{From: "#1", Exit: agentproto.FlowExitOK, To: "#2"}},
		{Op: agentproto.FlowOpWire, Wire: &agentproto.FlowWire{From: "#2", Exit: agentproto.FlowExitOK, To: "merge"}},
	})
	builder := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: "s-build", Name: "Hotfix · Build"}
	h.must("run-1", builder, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{Ops: ops, Why: planWhy}}}, nil)
	if marks := h.runs["run-1"].Drawing().Marks(); len(marks) != 0 {
		t.Fatalf("the run does not add up: %v", marks)
	}
	s := showPage(t, a, 1280, 800)
	if got := s.fitsShown(); got != "n1:added n2:added check:out" {
		t.Fatalf("the run differs in %s", got)
	}

	// A node that is gone says so, apart from one that is left out, and comes
	// back with the same press.
	s.press(tx.FlowFitsCount(3))
	rowCheck, rowTell := tx.FlowFitGone()+" "+tx.FlowWordCheck(), tx.FlowFitAdded()+" Tell the team"
	s.has(tx.FlowFitGone())
	s.hasNot(tx.FlowFitOff(), tx.FlowFitUnfinished())
	s.shot("fits-gone")

	// The second of the two new nodes alone has nothing that leads to it in
	// the Workflow: the change is kept, and the list says the Workflow needs
	// a look.
	s.pressIn(rowTell, tx.FlowFitAlways())
	if got := s.sent(); got != `template.take {"flow":"run-1","node":"n2"}` {
		t.Fatalf("from now on sent %s", got)
	}
	if kept := s.own(); len(kept.Drawing.Marks()) == 0 || kept.Version != own.Version+1 {
		t.Fatalf("the Workflow is version %d with %d marks", kept.Version, len(kept.Drawing.Marks()))
	}
	s.has(tx.FlowFitUnfinished(), tx.FlowFitKept())
	s.shot("fits-unfinished")

	// The Workflow loses its check elsewhere, and its computer says that its
	// Workflows changed: the line says that the Workflow has that too.
	st, cur := h.runs["run-1"], s.own()
	more, err := flow.Carry(st.Began(), st.Drawing(), cur.Drawing, "check")
	if err == nil {
		cur.Drawing, err = flow.Edit(cur.Drawing, more)
	}
	if err != nil || len(more) == 0 {
		t.Fatalf("carrying the node that went gave %d changes: %v", len(more), err)
	}
	cur.Changed = "Removed a node."
	h.keep(cur)
	if got := s.fitsShown(); got != "n1:added n2:added+ check:out" {
		t.Fatalf("before its computer said so the run shows %s", got)
	}
	a.store.HandleServerEvent(devRemote, "agent_flow_shelf_changed", nil)
	s.settle()
	s.settle()
	if got := s.fitsShown(); got != "n1:added n2:added+ check:out+" {
		t.Fatalf("after its computer said so the run shows %s", got)
	}
	s.has(tx.FlowFitUnfinished())

	// With the first node too the Workflow adds up, and the list stops saying
	// that it does not.
	s.pressIn(tx.FlowFitAdded()+" Tag the build", tx.FlowFitAlways())
	a.takeCalls()
	if kept := s.own(); len(kept.Drawing.Marks()) != 0 {
		t.Fatalf("with both nodes the Workflow has marks: %v", kept.Drawing.Marks())
	}
	if got := s.fitsShown(); got != "n1:added+ n2:added+ check:out+" {
		t.Fatalf("with everything taken the run shows %s", got)
	}
	s.hasNot(tx.FlowFitUnfinished())
	if s.offered(tx.FlowFitAlways()) {
		t.Fatal("from now on is offered for what the Workflow has")
	}

	// The node that went comes back into the run.
	s.pressIn(rowCheck, tx.FlowFitBringBack())
	if got := s.sent(); got != `act {"flow":"run-1","do":"restore","node":"check"}` {
		t.Fatalf("bringing it back sent %s", got)
	}
	if got := s.fitsShown(); got != "n1:added+ n2:added+" || s.ctl.board.node("check") == nil {
		t.Fatalf("after bringing the check back: %s", got)
	}
}
