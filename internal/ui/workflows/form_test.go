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

// flip presses the switch with a name.
func (s *screen) flip(name string) {
	s.t.Helper()
	for _, n := range s.AccessAll() {
		if n.Name == name && n.Role == ui.RoleSwitch && n.Bounds.W > 0 {
			s.ClickAt(ui.Point{X: n.Bounds.X + n.Bounds.W/2, Y: n.Bounds.Y + n.Bounds.H/2})
			s.settle()
			return
		}
	}
	s.t.Fatalf("no switch named %q, texts=%q", name, s.Texts())
}

// pressLast presses the last button with a name, as the lowest of a list.
func (s *screen) pressLast(name string) {
	s.t.Helper()
	var at *ui.AccessInfo
	for _, n := range s.AccessAll() {
		if n.Name == name && isButton(n) && !n.Disabled && n.Bounds.W > 0 {
			at = &n
		}
	}
	if at == nil {
		s.t.Fatalf("nothing to press named %q, texts=%q", name, s.Texts())
	}
	s.ClickAt(ui.Point{X: at.Bounds.X + at.Bounds.W/2, Y: at.Bounds.Y + at.Bounds.H/2})
	s.settle()
}

// menu are the items of a menu a button opens, by their words.
func (a *fakeApp) menu(t *testing.T, key string) (out []string) {
	t.Helper()
	build := a.menus[key]
	if build == nil {
		if !a.screen.opens(key) {
			t.Fatalf("no menu %q", key)
		}
		out = a.screen.menuNames()
		a.screen.Key(0, ui.KeyEscape)
		a.screen.settle()
		return out
	}
	for _, it := range build() {
		if !it.Separator {
			out = append(out, it.Label)
		}
	}
	return out
}

func marked(b *board, id string) string { return codes(b.marksOf(id)) }

// The panel of a node of a Workflow is where the node is written: its name,
// what it is to do, what has to hold, whether it asks first, and where its
// exits lead. What was written counts when the field is left.
func TestANodeIsWrittenInItsPanel(t *testing.T) {
	a := newFakeApp()
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 800)
	b := func() *board { return s.ctl.board }
	node := func(id string) agentproto.FlowNode {
		t.Helper()
		n := b().node(id)
		if n == nil {
			t.Fatalf("the canvas has no node %q", id)
		}
		return n.FlowNode
	}

	// The name is a field in the head of the panel. Nothing is sent while the
	// user writes; Return keeps it, as the Workflow's next version.
	s.pressNode("build")
	if got := s.field(tx.FlowFieldName()); got != tx.FlowWordBuild() {
		t.Fatalf("the name field holds %q", got)
	}
	s.write(tx.FlowFieldName(), "Write the code")
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("writing alone was sent: %v", calls)
	}
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.kept(); got != changedName || node("build").Name != "Write the code" {
		t.Fatalf("the name was kept as %q, the node is called %q", got, node("build").Name)
	}
	if own := s.own(); own.Version != 2 || own.BuiltIn || own.Name != "Development" {
		t.Fatalf("the computer keeps %q version %d", own.Name, own.Version)
	}
	// Leaving the field after Return keeps nothing a second time, and an empty
	// name is not taken.
	s.press(tx.FlowPanelWork())
	s.write(tx.FlowFieldName(), "")
	s.press(tx.FlowPanelWork())
	if calls := a.takeCalls(); len(calls) != 0 || node("build").Name != "Write the code" {
		t.Fatalf("an empty name was taken: %v, the node is called %q", calls, node("build").Name)
	}
	if got := s.field(tx.FlowFieldName()); got != "Write the code" {
		t.Errorf("the field shows %q after an empty name", got)
	}

	// What the node is to do counts when the user goes on to another field.
	if got := s.field(tx.FlowPanelWork()); got != tx.FlowWorkBuild() {
		t.Fatalf("the work field holds %q", got)
	}
	s.write(tx.FlowPanelWork(), "Do the items one by one.")
	s.press(tx.FlowFieldName())
	if got := s.kept(); got != changedWork || node("build").Work != "Do the items one by one." {
		t.Fatalf("the work was kept as %q: %q", got, node("build").Work)
	}
	s.shot("form-agent")

	// A node that does what cannot be undone asks first.
	s.flip(tx.FlowChipAsksFirst())
	if got := s.kept(); got != changedAsks || !node("build").Reaches {
		t.Fatalf("asking first was kept as %q", got)
	}
	s.flip(tx.FlowChipAsksFirst())
	if got := s.kept(); got != changedAsks || node("build").Reaches {
		t.Fatalf("not asking first was kept as %q", got)
	}

	// Text still in a field when the panel is closed is kept as well.
	s.write(tx.FlowFieldName(), "Build it")
	s.press(tx.FlowPanelClose())
	if got := s.kept(); got != changedName || node("build").Name != "Build it" || b().sel != "" {
		t.Fatalf("closing the panel kept %q, the node is called %q", got, node("build").Name)
	}

	// A new Agent says nothing yet: it is marked until it is told what to do.
	s.onWire(s.wire("build", agentproto.FlowExitOK, "check"), wirePlus)
	s.press(kindName(tx, agentproto.FlowNodeAgent))
	a.takeCalls()
	agent := b().sel
	if got := marked(b(), agent); got != agentproto.FlowMarkNoWork || s.offered(tx.FlowStart()) {
		t.Fatalf("the new Agent is marked %q, Start offered %v", got, s.offered(tx.FlowStart()))
	}
	s.has(markWords(tx, agentproto.FlowMark{Code: agentproto.FlowMarkNoWork}))
	s.shot("form-new-agent")
	s.write(tx.FlowPanelWork(), "Write the tests first.")
	s.press(tx.FlowFieldName())
	if got := s.kept(); got != changedWork || marked(b(), agent) != "" || !s.offered(tx.FlowStart()) {
		t.Fatalf("the work was kept as %q, the node is marked %q", got, marked(b(), agent))
	}

	// A new Check has nothing to judge by. A command is added by writing it
	// and pressing Return; the field is empty again for the next.
	s.onWire(s.wire(agent, agentproto.FlowExitOK, "check"), wirePlus)
	s.press(kindName(tx, agentproto.FlowNodeCheck))
	a.takeCalls()
	check := b().sel
	if got := marked(b(), check); got != agentproto.FlowMarkNoCondition {
		t.Fatalf("the new Check is marked %q", got)
	}
	s.press(tx.FlowFieldCommand())
	s.Type("go test ./...")
	s.Key(0, ui.KeyEnter)
	s.settle()
	holds := func() string {
		var out []string
		for _, c := range node(check).Holds {
			out = append(out, c.Kind+":"+c.Command)
		}
		return strings.Join(out, " | ")
	}
	if got := s.kept(); got != changedHolds || holds() != "command:go test ./..." || marked(b(), check) != "" {
		t.Fatalf("the command was kept as %q: %s, marked %q", got, holds(), marked(b(), check))
	}
	if got := s.field(tx.FlowFieldCommand()); got != "" {
		t.Errorf("the field to add a command still holds %q", got)
	}
	s.Type("go vet ./...")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.kept(); got != changedHolds || holds() != "command:go test ./... | command:go vet ./..." {
		t.Fatalf("the second command was kept as %q: %s", got, holds())
	}
	// A command is changed where it stands.
	s.write(tx.FlowFieldCommandLabel(), "make test")
	s.press(tx.FlowFieldName())
	if got := s.kept(); got != changedHolds || holds() != "command:make test | command:go vet ./..." {
		t.Fatalf("the changed command was kept as %q: %s", got, holds())
	}
	// The fact a check of a plan most often wants is a press away, once.
	s.press(tx.FlowFactItemsDone())
	if got := s.kept(); got != changedHolds || holds() != "command:make test | command:go vet ./... | items:" {
		t.Fatalf("the items were kept as %q: %s", got, holds())
	}
	if s.offered(tx.FlowFactItemsDone()) {
		t.Error("the items are offered a second time")
	}
	s.shot("form-check")
	// Any of them is taken away by its cross, and a command by emptying it.
	s.pressLast(tx.FlowFieldRemove())
	if got := s.kept(); got != changedHolds || holds() != "command:make test | command:go vet ./..." {
		t.Fatalf("after the cross: %q, %s", got, holds())
	}
	s.write(tx.FlowFieldCommandLabel(), "")
	s.press(tx.FlowFieldName())
	if got := s.kept(); got != changedHolds || holds() != "command:go vet ./..." {
		t.Fatalf("after emptying a command: %q, %s", got, holds())
	}

	// The exits. Review has two ways back: one by default, one with a reason.
	s.press(tx.FlowPanelClose())
	b().goTo(b().node("review"))
	s.settle()
	s.pressNode("review")
	s.has(tx.FlowPanelWays(), say(tx, "The plan itself is wrong"))
	// Taking the reason away leaves two ways nobody can choose between.
	s.writeAt(tx.FlowFieldReason(), 1, "")
	s.press(tx.FlowFieldName())
	if got := s.kept(); got != changedWay || marked(b(), "review") != agentproto.FlowMarkWays {
		t.Fatalf("without the reason: %q, marked %q", got, marked(b(), "review"))
	}
	s.shot("form-ways-marked")
	// The first empty reason field belongs to the way to Build.
	s.write(tx.FlowFieldReason(), "The code is wrong")
	s.press(tx.FlowFieldName())
	if got := s.kept(); got != changedWay || marked(b(), "review") != "" {
		t.Fatalf("with a reason: %q, marked %q", got, marked(b(), "review"))
	}
	if w := s.wire("review", agentproto.FlowExitNo, "build"); w.Why != "The code is wrong" {
		t.Errorf("the way to Build says %q", w.Why)
	}

	// A wire leaves by another exit when the user picks one, unless a wire
	// leads that way already.
	s.press(tx.FlowPanelClose())
	b().goTo(b().node("agree"))
	s.settle()
	s.pressNode("agree")
	ask := node("agree")
	yes, no := exitName(tx, ask, agentproto.FlowExitOK), exitName(tx, ask, agentproto.FlowExitNo)
	if got := a.menu(t, "flow-way-agree-ok-build"); !slices.Equal(got, []string{yes, no}) {
		t.Fatalf("the exits to pick from are %v", got)
	}
	a.pick(t, "flow-way-agree-ok-build", no)
	s.settle()
	if got := s.kept(); got != changedWay || !strings.Contains(ways(b().drawing), "agree.no>build") || strings.Contains(ways(b().drawing), "agree.ok>build") {
		t.Fatalf("the exit was kept as %q: %s", got, ways(b().drawing))
	}
	// Nothing leaves by "agree" now: the panel says the Workflow ends there.
	s.has(tx.FlowWayEnds())
	s.shot("form-ways")
	a.pick(t, "flow-way-agree-no-plan", no)
	s.settle()
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("picking the exit a wire has was sent: %v", calls)
	}
	s.press(tx.FlowUndo())
	if a.takeCalls(); !strings.Contains(ways(b().drawing), "agree.ok>build") {
		t.Fatalf("undo left the ways %s", ways(b().drawing))
	}
	// A wire is cut from the panel too.
	s.pressLast(tx.FlowWayCut())
	if got := s.kept(); got != changedCut || strings.Contains(ways(b().drawing), "agree.no>plan") {
		t.Fatalf("the cut was kept as %q: %s", got, ways(b().drawing))
	}
	// A way back nothing is drawn for goes where a run takes it by itself.
	s.has(tx.FlowWayAuto(tx.FlowWordPlan()))
	// One more way is drawn from the panel as well, with no wire to pull: a
	// press names the nodes the node can lead to. Start is none of them, nor
	// the node itself, nor one that way leads to already, and a node that
	// stands before it is a way back.
	s.has(tx.FlowWayAdd())
	name := func(id string) string { return say(tx, node(id).Name) }
	to := a.menu(t, "flow-way-add-agree")
	if slices.Contains(to, name("start")) || slices.Contains(to, name("agree")) || slices.Contains(to, name("build")) || !slices.Contains(to, name("plan")) || !slices.Contains(to, name("check")) {
		t.Fatalf("a way out of the node can lead to %v", to)
	}
	a.pick(t, "flow-way-add-agree", name("plan"))
	s.settle()
	if got := s.kept(); got != changedWired || !strings.Contains(ways(b().drawing), "agree.no>plan") {
		t.Fatalf("the way was kept as %q: %s", got, ways(b().drawing))
	}
	s.shot("form-way-added")

	// A run cannot be written: its panel has no fields.
	a = newFakeApp()
	a.development("run-1", "Sign in with a passkey", play("build"))
	s = showPage(t, a, 1280, 800)
	s.pressNode("build")
	for _, n := range s.AccessAll() {
		if n.Role == ui.RoleTextField && n.Bounds.W > 0 && n.Name != tx.FlowListSearch() {
			t.Errorf("the panel of a run has a field %q", n.Name)
		}
	}
}

// A Workflow is named, described, made, copied and taken away from the strip
// over its canvas.
func TestAWorkflowIsNamedCopiedAndTakenAway(t *testing.T) {
	a := newFakeApp()
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 800)
	own := func() []agentproto.FlowTemplate { return a.homes[devRemote].own }

	// The name and the words about it are fields. Those that Kong wrote are
	// shown in the user's language, and stay as they are until they are changed.
	if name, about := s.field(tx.FlowNameField()), s.field(tx.FlowAboutField()); name != tx.FlowWordDevelopment() || about != tx.FlowAboutDevelopment() {
		t.Fatalf("the fields hold %q and %q", name, about)
	}
	// The menu says at the end of a line what it is now.
	if got, want := s.menuLines(tx.FlowMore()), []string{tx.FlowMenuRename(), tx.FlowCopy(), tx.FlowVersions(), tx.FlowScopeTitle(), tx.FlowMenuRuns(), tx.FlowEditDelete()}; !slices.Equal(got, want) {
		t.Fatalf("one of the user's own offers %v, not %v", got, want)
	}
	s.has(tx.FlowVersionsCount(1), tx.FlowListAll())
	s.shot("menu")
	s.Key(0, ui.KeyEscape)
	s.settle()
	if s.ctl.openMenu != "" {
		t.Fatal("Escape does not shut the menu")
	}
	s.write(tx.FlowAboutField(), "From the plan to the merge.")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.kept(); got != changedMeta || own()[0].Version != 2 || own()[0].Name != "Development" || own()[0].About != "From the plan to the merge." {
		t.Fatalf("the words were kept as %q: %+v", got, own())
	}
	if got := s.ctl.Place(); got != "workflow\n"+devRemote+"\n"+own()[0].ID {
		t.Fatalf("the page shows %q", got)
	}
	// Leaving the field after Return keeps nothing again.
	s.write(tx.FlowNameField(), "Ship it")
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("writing alone was sent: %v", calls)
	}
	r := s.canvas()
	s.ClickAt(ui.Point{X: r.X + r.W - 30, Y: r.Y + r.H - 30})
	s.settle()
	if got := s.kept(); got != changedMeta || own()[0].Name != "Ship it" || own()[0].About != "From the plan to the merge." || own()[0].Version != 3 {
		t.Fatalf("the name was kept as %q: %q, %q, version %d", got, own()[0].Name, own()[0].About, own()[0].Version)
	}
	s.has("Ship it")
	// A name cannot be empty.
	s.write(tx.FlowNameField(), "")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if calls := a.takeCalls(); len(calls) != 0 || own()[0].Name != "Ship it" {
		t.Fatalf("an empty name was taken: %v", calls)
	}
	s.ClickAt(ui.Point{X: r.X + r.W - 30, Y: r.Y + r.H - 30})
	s.settle()
	if got := s.field(tx.FlowNameField()); got != "Ship it" {
		t.Errorf("the field shows %q after an empty name", got)
	}
	s.shot("form-renamed")

	// A copy is one more of the user's own, and the page shows it.
	s.choose(tx.FlowMore(), tx.FlowCopy())
	if got := s.kept(); got != changedCopied || len(own()) != 2 || own()[1].Name != tx.FlowCopyName("Ship it") || len(own()[1].Drawing.Nodes) != len(own()[0].Drawing.Nodes) {
		t.Fatalf("the copy was kept as %q: %d Workflows", got, len(own()))
	}
	if got := s.ctl.Place(); got != "workflow\n"+devRemote+"\n"+own()[1].ID {
		t.Fatalf("after the copy the page shows %q", got)
	}

	// A new Workflow drawn by hand has a beginning and an end, and can be
	// started as it is.
	s.press(tx.FlowNew())
	s.press(tx.FlowMakeByHand())
	if got := s.kept(); got != changedNew || len(own()) != 3 {
		t.Fatalf("the new Workflow was kept as %q: %d Workflows", got, len(own()))
	}
	fresh := own()[2]
	if fresh.Name != newFlowName || ways(fresh.Drawing) != "start.ok>end" || len(fresh.Drawing.Marks()) != 0 {
		t.Fatalf("the new Workflow is %q with the ways %s, marks %v", fresh.Name, ways(fresh.Drawing), fresh.Drawing.Marks())
	}
	if got := s.ctl.Place(); got != "workflow\n"+devRemote+"\n"+fresh.ID {
		t.Fatalf("after the new one the page shows %q", got)
	}
	// Its name is in the user's language until they give it one.
	if got := s.field(tx.FlowNameField()); got != tx.FlowWordNewWorkflow() || !s.offered(tx.FlowStart()) {
		t.Fatalf("the new Workflow shows as %q, Start offered %v", got, s.offered(tx.FlowStart()))
	}
	// The caret is in it: what the user types is the name.
	s.shot("form-new-workflow")
	s.Type("Ship docs")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.kept(); got != changedMeta || own()[2].Name != "Ship docs" {
		t.Fatalf("the name was kept as %q: %q", got, own()[2].Name)
	}

	// Taking one away asks first.
	s.choose(tx.FlowMore(), tx.FlowEditDelete())
	s.has(tx.FlowDeleteTitle("Ship docs"), tx.FlowDeleteText())
	s.shot("form-delete")
	s.press(tx.FlowCancel())
	if calls := a.takeCalls(); len(calls) != 0 || len(own()) != 3 {
		t.Fatalf("Cancel took it away: %v", calls)
	}
	s.hasNot(tx.FlowDeleteText())
	s.choose(tx.FlowMore(), tx.FlowEditDelete())
	s.press(tx.FlowEditDelete())
	if calls := a.takeCalls(); len(calls) != 1 || !strings.HasPrefix(calls[0], "template.delete ") || len(own()) != 2 {
		t.Fatalf("taking away was sent as %v, %d Workflows left", calls, len(own()))
	}
	s.hasNot(tx.FlowDeleteText(), "Ship docs")
	// The page goes on with a Workflow that is there.
	if got := s.ctl.Place(); !strings.HasPrefix(got, "workflow\n"+devRemote+"\n") || strings.HasSuffix(got, fresh.ID) {
		t.Fatalf("after taking it away the page shows %q", got)
	}
	if s.ctl.board == nil || len(s.ctl.board.nodes) == 0 {
		t.Fatal("the canvas is empty after a Workflow was taken away")
	}

	// A computer that refuses says why, and nothing changes.
	a.refuse = errors.New("the disk is full")
	s.press(tx.FlowNew())
	s.press(tx.FlowMakeByHand())
	if len(own()) != 2 || len(a.toasts) != 1 || !strings.Contains(a.toasts[0], tx.FlowChangeFailed()) {
		t.Fatalf("a refused new Workflow: %d Workflows, told as %v", len(own()), a.toasts)
	}
	a.refuse = nil
	a.takeCalls()
	s.ctl.ShowWorkflow(devRemote, own()[0].ID)

	// A Workflow on a computer out of reach cannot be changed; a new one is
	// made on the first computer in reach.
	a.away[devRemote] = true
	s.settle()
	if s.offered(tx.FlowMore()) {
		t.Error("a Workflow on a computer out of reach offers a copy")
	}
	s.press(tx.FlowNew())
	s.press(tx.FlowMakeByHand())
	if got := s.kept(); got != changedNew || len(a.homes[devMac].own) != 1 || len(own()) != 2 {
		t.Fatalf("the new Workflow was kept as %q, %d on the other computer", got, len(a.homes[devMac].own))
	}
	if got := s.ctl.Place(); got != "workflow\n"+devMac+"\n"+a.homes[devMac].own[0].ID {
		t.Fatalf("the page shows %q", got)
	}
	// With no computer in reach nothing can be changed, and asking for a new
	// one says why there is none.
	a.away[devMac], a.toasts = true, nil
	s.settle()
	if s.offered(tx.FlowMore()) {
		t.Error("with no computer in reach a Workflow has a menu")
	}
	for _, n := range s.AccessAll() {
		if n.Role == ui.RoleTextField && n.Bounds.W > 0 && (n.Name == tx.FlowNameField() || n.Name == tx.FlowAboutField()) {
			t.Errorf("a computer out of reach has a field %q", n.Name)
		}
	}
	s.press(tx.FlowNew())
	if len(a.takeCalls()) != 0 || len(a.toasts) != 1 || !strings.Contains(a.toasts[0], tx.FlowNewNoComputer()) {
		t.Errorf("without a computer the user was told %v", a.toasts)
	}
}
