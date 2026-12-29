//go:build !ios && !android

package workflows

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// inList are the names of the rows and heads of the list that shows, from the
// top.
func (s *screen) inList() []string {
	s.t.Helper()
	type row struct {
		name string
		y    float32
	}
	var rows []row
	for _, n := range s.AccessAll() {
		if n.Role == ui.RoleButton && n.Bounds.X < listW && n.Bounds.W > listW-30 {
			rows = append(rows, row{n.Name, n.Bounds.Y})
		}
	}
	slices.SortStableFunc(rows, func(x, y row) int { return int(x.y - y.y) })
	var out []string
	for _, r := range rows {
		out = append(out, r.name)
	}
	return out
}

// ranIn starts a run in a project that has gone as far as its script goes.
func (a *fakeApp) ranIn(id, title, project, name string, sc *script) {
	h := a.homes[devRemote]
	tpl, _ := h.template(flow.BuiltInSmallFix)
	h.start(id, agentproto.FlowStart{
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: "s-" + id, Title: title}, Name: title, Wanted: title, Template: tpl.ID, Version: 1, Drawing: tpl.Drawing.Clone(),
		Project: &agentproto.IssueProject{ID: project, Name: name}, Folder: "/work/" + project, Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex},
	}, sc)
}

// The list of the runs has those that wait for the user first, then what is
// under way, then what is over; or the projects, each with its runs. It is
// searched, and shows one project or the runs of one Workflow alone.
func TestTheListOfTheRuns(t *testing.T) {
	a := newFakeApp()
	a.ranIn("run-1", "Sign in with a passkey", "p-kong", "Kong", play("build"))
	a.ranIn("run-2", "The menu closes too early", "p-kong", "Kong", play().asking("accept"))
	a.ranIn("run-3", "New front page", "p-site", "website", play().asking("accept"))
	a.ranIn("run-4", "Old news", "p-site", "website", play())
	s := showPage(t, a, 1280, 800)
	s.has(tx.FlowListWaiting(), tx.FlowListRunning(), tx.FlowListOver())
	rows := s.inList()
	if len(rows) != 4 || !slices.Contains(rows[:2], "The menu closes too early") || rows[2] != "Sign in with a passkey" || rows[3] != "Old news" {
		t.Fatalf("the runs stand as %q", rows)
	}
	s.shot("list-runs")

	s.press(tx.FlowListGroup())
	if got := s.inList(); strings.Join(got, " | ") != "website | New front page | Old news | Kong | The menu closes too early | Sign in with a passkey" {
		t.Fatalf("by project the runs stand as %q", got)
	}
	s.shot("list-runs-grouped")
	// A project folds.
	s.press("Kong")
	if got := s.inList(); strings.Join(got, " | ") != "website | New front page | Old news | Kong" {
		t.Fatalf("with Kong folded the list is %q", got)
	}
	s.press("Kong")
	s.press(tx.FlowListUngroup())

	// Searching looks at the names, the projects and the Workflows.
	s.press(tx.FlowListSearch())
	s.Type("web")
	s.settle()
	if got := s.inList(); strings.Join(got, " | ") != "New front page | Old news" {
		t.Fatalf("the search finds %q", got)
	}
	s.Key(0, ui.KeyEscape)
	s.settle()

	// One project alone: what is started then goes there as well.
	s.choose(tx.FlowListFilter(), "website")
	s.has(tx.FlowListOnly("website"))
	if got := s.inList(); strings.Join(got, " | ") != "New front page | Old news" {
		t.Fatalf("the website has %q", got)
	}
	if s.press(tx.FlowListStart()); a.box.project != "p-site" {
		t.Fatalf("the pen starts in %+v", a.box)
	}
	s.shot("list-one-project")
	s.press(tx.FlowListOnly("website") + " " + tx.FlowListShowAll())
	if got := s.inList(); len(got) != 4 {
		t.Fatalf("all of it is %q", got)
	}

	// The runs of one Workflow, from the menu of that Workflow.
	a.development("run-5", "Write the plan", play("plan"))
	a.moved("run-5")
	s.press(tx.FlowListFlows())
	s.press(tx.FlowWordDevelopment())
	s.choose(tx.FlowMore(), tx.FlowMenuRuns())
	if got := s.inList(); strings.Join(got, " | ") != "Write the plan" {
		t.Fatalf("the runs of Development are %q", got)
	}
	s.press(tx.FlowListOnly(tx.FlowWordDevelopment()) + " " + tx.FlowListShowAll())

	// What can be done with a run is on its row too.
	s.rightPress("Sign in with a passkey")
	if got := s.menuNames(); !slices.Equal(got, []string{tx.FlowOwnerOpenChat(), tx.FlowPause(), tx.FlowEnd()}) {
		t.Fatalf("a run under way offers %q", got)
	}
	s.shot("list-run-menu")
	// Pressing another row takes its menu in place of that one.
	s.rightPress("The menu closes too early")
	if got := s.ctl.rightMenu; got != "flow-run-run-2" {
		t.Fatalf("the menu of %q is open", got)
	}
	s.Key(0, ui.KeyEscape)
	s.settle()
	s.rightPress("Old news")
	s.line(tx.FlowRemove())
	s.has(tx.FlowRemoveTitle("Old news"))
}

// Of many runs that are over the list shows the latest, and more on a press.
func TestTheListOfRunsThatAreOverIsShort(t *testing.T) {
	a := newFakeApp()
	for i := range overShown + 5 {
		a.ranIn(fmt.Sprintf("run-%02d", i), fmt.Sprintf("Fix %02d", i), "p-kong", "Kong", play())
	}
	s := showPage(t, a, 1280, 2000)
	s.press(tx.FlowListRuns())
	if got := s.inList(); len(got) != overShown+1 || got[overShown] != tx.FlowListEarlier(5) {
		t.Fatalf("the list has %d rows, the last is %q", len(got), got[len(got)-1])
	}
	s.press(tx.FlowListEarlier(5))
	if got := s.inList(); len(got) != overShown+5 {
		t.Fatalf("then it has %d rows", len(got))
	}
}

// The list of the Workflows has those of a project under the project, and those
// for every project after them. Each says what it does, or what the user
// changed in it, and has its menu.
func TestTheListOfTheWorkflows(t *testing.T) {
	a := newFakeApp()
	h := a.homes[devRemote]
	tpl, _ := h.template(flow.BuiltInDevelopment)
	tpl.ID, tpl.Base, tpl.BuiltIn, tpl.Project, tpl.Drawing = "", tpl.ID, false, kongProject, tpl.Drawing.Clone()
	for i := range tpl.Drawing.Nodes {
		if tpl.Drawing.Nodes[i].ID == "check" {
			tpl.Drawing.Nodes[i].Work = "Run the tests of what changed."
		}
	}
	own := h.keep(tpl)
	a.homes[devMac].keep(agentproto.FlowTemplate{Name: "Publish", About: "Build and publish the page.", Project: &agentproto.IssueProject{ID: "p-site", Name: "website"}, Drawing: tpl.Drawing.Clone()})
	h.keep(agentproto.FlowTemplate{Name: "Tidy up", Drawing: agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"}, {ID: "a", Kind: agentproto.FlowNodeAgent, Name: "Sweep", Work: "Sweep."}, {ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"}},
		Wires: []agentproto.FlowWire{{ID: "1", From: "start", Exit: agentproto.FlowExitOK, To: "a"}, {ID: "2", From: "a", Exit: agentproto.FlowExitOK, To: "end"}},
	}})
	s := showPage(t, a, 1280, 800)
	if s.ctl.at.template != own.ID {
		t.Errorf("the page begins with %+v, not with the project's own", s.ctl.at)
	}
	want := []string{"Kong", tx.FlowWordDevelopment(), "website", "Publish", tx.FlowListAll(), "Tidy up", tx.FlowWordDevelopment()}
	if got := s.inList(); len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Fatalf("the Workflows stand as %q", got)
	}
	// The computer of a project stands beside it where it is not this one,
	// and a Workflow with no words about it is told by its steps.
	s.has(devMac, tx.FlowDiffChanged(tx.FlowWordCheck()), "Build and publish the page.", "Sweep", tx.FlowAboutDevelopment(), tx.FlowListBuiltIn())
	s.shot("list-flows")

	// Its menu is on its row as well, for the other button of the mouse.
	// It opens at the pointer and is the one the button has, line by line.
	x, y := s.rightPress(tx.FlowWordDevelopment())
	if got := s.menuNames(); !slices.Equal(got, []string{tx.FlowMenuRename(), tx.FlowCopy(), tx.FlowVersions(), tx.FlowScopeTitle(), tx.FlowMenuRuns(), tx.FlowMenuRestore()}) {
		t.Fatalf("the row offers %q", got)
	}
	first := s.menuItems()[0].Bounds
	if first.X < x || first.X > x+12 || first.Y < y || first.Y > y+12 {
		t.Fatalf("pressed at %v, %v the menu begins at %+v", x, y, first)
	}
	right, wide := s.says(), first.W
	s.shot("list-row-menu")
	s.Key(0, ui.KeyEscape)
	s.settle()
	if got := s.menuNames(); len(got) > 0 || s.ctl.rightMenu != "" {
		t.Fatalf("Escape leaves %q", got)
	}
	at := s.ctl.at
	s.pressMore(tx.FlowWordDevelopment())
	if got := s.says(); got != right || s.menuItems()[0].Bounds.W != wide {
		t.Fatalf("the button has %q, the other button of the mouse %q", got, right)
	}
	s.shot("list-more-menu")
	s.Key(0, ui.KeyEscape)
	s.settle()
	// So has the row of a Workflow that the page does not show.
	s.pressMore("Tidy up")
	if got := s.menuNames(); len(got) == 0 || s.ctl.at != at {
		t.Fatalf("the other row offers %q, the page shows %+v", got, s.ctl.at)
	}
	s.Key(0, ui.KeyEscape)
	s.settle()
	// The keys move in it as well. Renaming puts the caret into its name.
	s.ctl.ShowWorkflow(devRemote, flow.BuiltInResearch)
	s.settle()
	s.rightPress(tx.FlowWordDevelopment())
	s.Key(0, ui.KeyDown)
	s.settle()
	s.Key(0, ui.KeyEnter)
	s.settle()
	s.Type("Ship Kong")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := h.own[0].Name; got != "Ship Kong" {
		t.Fatalf("it is called %q", got)
	}
	// Where it counts is said by the chip beside its name, whose menu opens.
	s.rightPress("Ship Kong")
	s.line(tx.FlowScopeTitle())
	if s.ctl.openMenu != scopeMenu {
		t.Fatalf("the menu %q is open", s.ctl.openMenu)
	}
	s.has(tx.FlowPlaceOnly("Kong"))
	s.Key(0, ui.KeyEscape)
	s.settle()

	// A new one is for the project the list shows alone.
	s.choose(tx.FlowListFilter(), "Kong")
	a.takeCalls()
	s.press(tx.FlowNew())
	if got := a.beside.about; got != (agentproto.FlowTalk{About: agentproto.FlowTalkNew, Project: "p-kong"}) {
		t.Fatalf("it is said in a chat about %+v", got)
	}
	s.press(tx.FlowMakeByHand())
	if call := s.sent(); !strings.Contains(call, `"project":{"id":"p-kong","name":"Kong"}`) {
		t.Fatalf("the new Workflow: %s", call)
	}
	// Nothing of a name says so.
	s.press(tx.FlowListSearch())
	s.Type("nothing like it")
	s.settle()
	s.has(tx.FlowListNoFind())
	s.press(tx.FlowListClear())
	s.hasNot(tx.FlowListNoFind())
}

// The menus of the page are driven with the keys.
func TestAMenuIsDrivenWithTheKeys(t *testing.T) {
	a := newFakeApp()
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 800)
	s.press(tx.FlowMore())
	s.Key(0, ui.KeyDown)
	s.settle()
	s.Key(0, ui.KeyDown)
	s.settle()
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.kept(); got != changedCopied || s.ctl.openMenu != "" {
		t.Fatalf("the second line was kept as %q, open %q", got, s.ctl.openMenu)
	}
}
