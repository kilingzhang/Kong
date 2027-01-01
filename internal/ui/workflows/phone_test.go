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
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const phoneW, phoneH = 393, 852

// showPhone draws the Workflow side as a phone does: the list as a page of
// the Tasks tab, and a run or a Workflow as a screen of its own under a bar
// with the way back.
func showPhone(t *testing.T, a *fakeApp) *screen {
	t.Helper()
	ctl := newPage(a)
	s := &screen{t: t, app: a, ctl: ctl, w: phoneW, h: phoneH}
	scroll := ui.NewScrollState()
	s.draw(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}, func(th *ui.Theme, p kit.Palette) {
		back := kit.PhonePageCanvas(th.Dark, p)
		args, side := s.args(th, p), live.Just[float32](14)
		ui.Column().Key("root").Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(back)).Children(func() {
			ui.Row().Key("bar").Style(style.Width(style.Fill), style.Height(52), style.Padding(0, 14), style.Gap(10), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				word := func(text string, size float32, tone style.Color) {
					ui.Text(text).Style(style.FontSize(size), style.FontWeight(kit.WeightStrong), style.TextColor(tone))
				}
				live.Show(ctl.Opened, func() {
					ui.ButtonBase().Key("back").Style(style.Width(36), style.Height(36), style.Align(style.Center), style.Justify(style.Center)).Label(tx.NavBack()).OnClick(func() { ctl.Show("") }).Children(func() {
						kit.NavBackIcon.StandardView(p.Text)
					})
					word(tx.FlowTitle(), kit.FontHeading, p.Text)
				}, func() {
					word(tx.IssuesTitle(), kit.FontDisplay, p.Text.Alpha(.34))
					word(tx.FlowTitle(), kit.FontDisplay, p.Text)
				})
			})
			ui.Box().Key("body").Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
				live.Show(ctl.Opened, func() {
					none := live.Just[float32](0)
					ctl.RenderPage(PageArgs{Args: args, HeaderH: none, Left: none, Right: none, Back: live.Just(back), Phone: true})
				}, func() {
					ctl.RenderPhoneTab(PhoneArgs{Args: args, Left: side, Right: side, Bottom: live.Just[float32](90), Scroll: scroll})
				})
			})
		})
		ctl.RenderDialogs(args)
	})
	return s
}

// cards are the names of the nodes in the phone's list, from the top.
func (s *screen) cards() string {
	type card struct {
		name string
		y    float32
	}
	var at []card
	for _, n := range s.AccessAll() {
		if n.Role == ui.RoleButton && n.Bounds.W > 300 && slices.ContainsFunc(s.ctl.board.nodes, func(x *node) bool { return say(tx, x.Name) == n.Name }) {
			at = append(at, card{n.Name, n.Bounds.Y})
		}
	}
	slices.SortStableFunc(at, func(x, y card) int { return int(x.y - y.y) })
	var out []string
	for _, c := range at {
		out = append(out, c.name)
	}
	return strings.Join(out, " ")
}

// named are the names of nodes of the canvas in the app's language.
func (s *screen) named(ids ...string) string {
	s.t.Helper()
	var out []string
	for _, id := range ids {
		n := s.ctl.board.node(id)
		if n == nil {
			s.t.Fatalf("no node %q", id)
		}
		out = append(out, say(tx, n.Name))
	}
	return strings.Join(out, " ")
}

// The phone has the runs and the Workflows as a list, a run as a screen with
// its small map and its nodes in the order of the work, and a node as a
// sheet. The user answers on the node's card, with a press or in words.
func TestARunIsFollowedOnThePhone(t *testing.T) {
	a := newFakeApp()
	a.development("run-1", wanted, play().asking("agree", "accept"))
	s := showPhone(t, a)
	s.has(tx.FlowListWaiting(), wanted, tx.FlowListWaits())
	s.hasNot(tx.FlowWordReport())
	if s.ctl.Opened() {
		t.Fatal("the phone does not open on the list")
	}
	s.shot("phone-list")
	s.press(tx.FlowListFlows())
	s.has(tx.FlowListAll(), tx.FlowListBuiltIn(), tx.FlowWordDevelopment(), tx.FlowAboutDevelopment(), tx.FlowWordReport())
	s.hasNot(wanted)
	s.shot("phone-list-flows")
	s.press(tx.FlowListRuns())

	// A run is a screen: its strip, the small map, and the nodes as cards.
	s.press(wanted)
	if !s.ctl.Opened() || s.ctl.at.run != "run-1" {
		t.Fatalf("a press on the run does not open it: %+v", s.ctl.at)
	}
	b := s.ctl.board
	if b == nil || b.full {
		t.Fatal("the run does not open on its nodes as a list")
	}
	s.has(wanted, tx.FlowRunAsksAt(tx.FlowWordYouAgree()), tx.FlowPhoneCanvas())
	if got, want := s.cards(), s.named("start", "plan", "agree", "build"); !strings.HasPrefix(got, want) {
		t.Fatalf("the nodes stand as %q, the work goes %q", got, want)
	}
	s.shot("phone-run")

	// A node is a sheet: what its panel says on a computer, and what can be
	// done with it.
	s.press(tx.FlowWordPlan())
	if b.sel != "plan" {
		t.Fatalf("a press on a card picked %q", b.sel)
	}
	s.has(tx.FlowPanelWork(), tx.FlowWorkPlan(), tx.FlowDoBack(), tx.FlowOpenSession())
	s.shot("phone-run-node")
	s.pressLast(tx.FlowOpenSession())
	if len(a.opened) != 1 || b.sel != "" {
		t.Fatalf("the session of the node was opened as %v, the sheet shows %q", a.opened, b.sel)
	}

	// What a node asks is on its card, with its answers.
	a.takeCalls()
	s.has(tx.FlowItemProof(leaveShown["plan"].Items[0].Proof))
	s.press(tx.FlowYesPlan())
	if got := s.sent(); got != `act {"flow":"run-1","do":"answer","node":"agree","exit":"ok"}` {
		t.Fatalf("the answer was sent as %s", got)
	}
	if got := s.states("agree", "build", "accept"); got != "agree:done build:done accept:asking" {
		t.Fatalf("after the answer the run stands at %s", got)
	}
	s.has(tx.FlowRunAsksAt(tx.FlowWordYouAccept()))

	// Where the run stands is said in the strip, and a press there opens the
	// node that asks, with its question. What is wrong is written there. A
	// finger's Return starts a line, and the button sends.
	s.press(tx.FlowRunAsksAt(tx.FlowWordYouAccept()))
	if b.sel != "accept" {
		t.Fatalf("a press on where the run stands opened %q", b.sel)
	}
	s.shot("phone-run-asks")
	s.write(tx.FlowSayResult(), "The spinner never stops")
	s.say("")
	s.has(tx.FlowSaysCheck(tx.FlowWordBuild()))
	s.shot("phone-run-back")
	s.pressLast(tx.AgentSend())
	if got := s.sent(); got != `act {"flow":"run-1","do":"answer","node":"accept","exit":"no","text":"The spinner never stops"}` {
		t.Fatalf("the answer was sent as %s", got)
	}

	// The map leads to the canvas, and the canvas back to the list.
	b.sel = ""
	s.settle()
	s.press(tx.FlowPhoneCanvas())
	s.press(tx.FlowPhoneNodes())
	if b.full {
		t.Fatal("the nodes do not show as a list again")
	}
	s.press(tx.FlowPhoneCanvas())
	if !b.full {
		t.Fatal("a press on the map does not open the canvas")
	}
	s.shot("phone-run-canvas")
	// A finger moves the canvas, and a node it taps opens as a sheet there
	// too.
	s.press(tx.FlowFit())
	at := b.view
	r := s.canvas()
	s.FingerDown(ui.Point{X: r.X + 300, Y: r.Y + r.H - 120})
	s.Frame()
	s.FingerMove(ui.Point{X: r.X + 180, Y: r.Y + r.H - 120})
	s.Frame()
	s.FingerUp(ui.Point{X: r.X + 180, Y: r.Y + r.H - 120})
	s.settle()
	if b.view.OX >= at.OX || b.sel != "" {
		t.Fatalf("a finger moved the canvas from %v to %v, and picked %q", at.OX, b.view.OX, b.sel)
	}
	s.press(tx.FlowFit())
	x, y := s.at("build", .5, .25)
	s.FingerDown(ui.Point{X: x, Y: y})
	s.Frame()
	s.FingerUp(ui.Point{X: x, Y: y})
	s.settle()
	if b.sel != "build" {
		t.Fatalf("a tap on a node picked %q", b.sel)
	}
	s.has(tx.FlowPanelWork(), tx.FlowDoBack())
	s.Key(0, ui.KeyEscape)
	s.settle()
	if b.sel != "" {
		t.Fatalf("the sheet stays open on %q", b.sel)
	}

	// Sending a node back from its sheet goes to the canvas as well.
	s.press(tx.FlowPhoneNodes())
	s.press(tx.FlowWordPlan())
	s.press(tx.FlowDoBack())
	if !b.full || b.card == nil || b.card.to != "plan" {
		t.Fatalf("back from the sheet: canvas %v, card %+v", b.full, b.card)
	}
	s.press(tx.FlowCancel())

	// The way back leads to the list, and a run opens on its nodes again.
	s.press(tx.NavBack())
	if s.ctl.Opened() {
		t.Fatal("the way back does not lead to the list")
	}
	s.has(tx.FlowListRuns(), wanted)
	s.press(wanted)
	if !s.ctl.Opened() || s.ctl.board.full {
		t.Fatal("the run does not open on its nodes again")
	}

	// A run that is removed leaves its screen.
	a.store.HandleServerEvent(devRemote, "agent_flow_changed", []byte(`{"id":"run-1","ended_at_ms":-1}`))
	s.settle()
	if s.ctl.Opened() {
		t.Fatal("the screen of a run that is gone stays")
	}
}

// A Workflow is changed on the phone from the list of its nodes: a node is
// written in its sheet, a node is added behind another, and one is taken
// away. Wires are drawn on the canvas.
func TestAWorkflowIsChangedOnThePhone(t *testing.T) {
	a := newFakeApp()
	mine := a.ofYours(flow.BuiltInDevelopment)
	s := showPhone(t, a)
	// With no run yet the list begins with the Workflows, the user's own first.
	s.press(tx.FlowWordDevelopment())
	if !s.ctl.Opened() || s.ctl.at.template != mine.ID {
		t.Fatalf("a press on the Workflow does not open it: %+v", s.ctl.at)
	}
	b := func() *board { return s.ctl.board }
	s.has(tx.FlowWordDevelopment(), tx.FlowStart(), tx.FlowPhoneCanvas())
	if got, want := s.cards(), s.named("plan", "agree", "build", "check"); !strings.HasPrefix(got, want) {
		t.Fatalf("the nodes stand as %q, the work goes %q", got, want)
	}
	s.shot("phone-workflow")
	// Which projects use it is not asked on a phone: neither in the strip nor
	// in the menu, which would list every project there is.
	if got, want := a.menu(t, "flow-more"), []string{tx.FlowUndo(), tx.FlowRedo(), tx.FlowMenuRename(), tx.FlowCopy(), tx.FlowVersions(), tx.FlowMenuRuns(), tx.FlowEditDelete()}; !slices.Equal(got, want) {
		t.Fatalf("the menu has %q, want %q", got, want)
	}
	if s.offered(tx.FlowScopeTitle() + ": " + tx.FlowListAll()) {
		t.Fatal("the strip of a phone asks where the Workflow counts")
	}

	// The sheet of a node is where it is written.
	s.press(tx.FlowWordBuild())
	if got := s.field(tx.FlowPanelWork()); got != tx.FlowWorkBuild() {
		t.Fatalf("the work field holds %q", got)
	}
	s.shot("phone-workflow-node")
	s.write(tx.FlowPanelWork(), "Do the items one by one.")
	s.press(tx.FlowFieldName())
	if got := s.kept(); got != changedWork || b().node("build").Work != "Do the items one by one." {
		t.Fatalf("the work was kept as %q: %q", got, b().node("build").Work)
	}

	// A node behind another: the kinds are a sheet, and the new node opens
	// to be written. Until it says what to run, the Workflow cannot start.
	s.press(tx.FlowPhoneAddAfter())
	if b().menu == nil || b().sel != "" {
		t.Fatalf("adding a node shows the menu: %v, the sheet: %q", b().menu != nil, b().sel)
	}
	s.has(tx.FlowAddNode(), kindName(tx, agentproto.FlowNodeCheck), kindName(tx, agentproto.FlowNodeAsk))
	s.shot("phone-workflow-kinds")
	s.press(kindName(tx, agentproto.FlowNodeCheck))
	if got := s.kept(); got != changedAdded {
		t.Fatalf("the node was kept as %q", got)
	}
	added := b().sel
	if added == "" || b().node(added) == nil || b().node(added).Kind != agentproto.FlowNodeCheck {
		t.Fatalf("the new node %q does not open", added)
	}
	if got := ways(b().drawing); !strings.Contains(got, "build.ok>"+added) || !strings.Contains(got, added+".ok>check") {
		t.Fatalf("the new node does not stand between the two: %s", got)
	}
	if marked(b(), added) == "" || s.offered(tx.FlowStart()) {
		t.Fatalf("a check without a command is marked %q, and Start is offered: %v", marked(b(), added), s.offered(tx.FlowStart()))
	}
	s.shot("phone-workflow-added")

	// It stands behind the node it was added to in the list, and is taken
	// away from its sheet.
	s.Key(0, ui.KeyEscape)
	s.settle()
	if got, want := s.cards(), s.named("plan", "agree", "build", added, "check"); !strings.HasPrefix(got, want) {
		t.Fatalf("the nodes stand as %q, the work goes %q", got, want)
	}
	s.shot("phone-workflow-marked")
	// What keeps it from starting is said in the strip, and a press there
	// opens the node it is about.
	if got := codes(b().marks); got != "no_condition" {
		t.Fatalf("the Workflow is marked %q", got)
	}
	s.press(markWords(tx, b().marks[0]))
	if b().sel != added {
		t.Fatalf("a press on what is to be put right opened %q", b().sel)
	}
	s.press(tx.FlowEditDelete())
	if got := s.kept(); got != changedRemoved || b().node(added) != nil || !s.offered(tx.FlowStart()) {
		t.Fatalf("taking the node away was kept as %q", got)
	}

	// A change is taken back, and made again, from the menu of the strip:
	// the list has no corner for it.
	a.pick(t, "flow-more", tx.FlowUndo())
	s.settle()
	if got := s.kept(); got != changedUndone || b().node(added) == nil {
		t.Fatalf("taking the change back was kept as %q", got)
	}
	a.pick(t, "flow-more", tx.FlowRedo())
	s.settle()
	if got := s.kept(); got != changedRedone || b().node(added) != nil {
		t.Fatalf("making the change again was kept as %q", got)
	}

	// No wire is pulled on a phone. One more way out of a node is drawn
	// from its sheet: Build leads back to the node that asks.
	s.press(tx.FlowWordBuild())
	asked := say(tx, b().node("agree").Name)
	if got := a.menu(t, "flow-way-add-build"); !slices.Contains(got, asked) {
		t.Fatalf("a way out of Build can lead to %v", got)
	}
	a.pick(t, "flow-way-add-build", asked)
	s.settle()
	if got := s.kept(); got != changedWired || !strings.Contains(ways(b().drawing), "build.stuck>agree") {
		t.Fatalf("the way was kept as %q: %s", got, ways(b().drawing))
	}
	s.shot("phone-workflow-way")
	s.Key(0, ui.KeyEscape)
	s.settle()

	// The canvas of a phone shows the Workflow and changes nothing: a finger
	// that starts on a node moves the view, and a tap on the exit of a node
	// opens the node, as a tap anywhere on it does.
	s.press(tx.FlowPhoneCanvas())
	s.press(tx.FlowFit())
	a.takeCalls()
	x, y := s.at("build", .5, .5)
	nx, ny := b().node("build").place()
	at := b().view
	s.FingerDown(ui.Point{X: x, Y: y})
	s.Frame()
	s.FingerMove(ui.Point{X: x - 60, Y: y})
	s.Frame()
	s.FingerUp(ui.Point{X: x - 60, Y: y})
	s.settle()
	if px, py := b().node("build").place(); px != nx || py != ny || b().view.OX >= at.OX {
		t.Fatalf("a finger on a node moved it from %v,%v to %v,%v, and the view from %v to %v", nx, ny, px, py, at.OX, b().view.OX)
	}
	x, y = s.exit("build")
	s.FingerDown(ui.Point{X: x - 2, Y: y})
	s.Frame()
	s.FingerUp(ui.Point{X: x - 2, Y: y})
	s.settle()
	if b().menu != nil || b().sel != "build" {
		t.Fatalf("a tap on the exit of a node opened the kinds: %v, and picked %q", b().menu != nil, b().sel)
	}
	s.Key(0, ui.KeyEscape)
	s.settle()
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("the canvas of a phone changed the Workflow: %v", calls)
	}
	if s.offered(tx.FlowAddNode()) || s.offered(tx.FlowTidy()) || !s.offered(tx.FlowUndo()) {
		t.Fatalf("the corner of the canvas offers a node: %v, tidying: %v, undo: %v", s.offered(tx.FlowAddNode()), s.offered(tx.FlowTidy()), s.offered(tx.FlowUndo()))
	}
	s.shot("phone-workflow-canvas")
	s.press(tx.FlowPhoneNodes())

	// A new Workflow begins in a chat, and one drawn by hand opens on its nodes.
	s.press(tx.NavBack())
	s.has(tx.FlowListAll(), tx.FlowListBuiltIn())
	s.ctl.NewWorkflow(tx)
	s.settle()
	if s.ctl.Opened() || a.beside.about.About != agentproto.FlowTalkNew || a.beside.front != 1 {
		t.Fatalf("a chat about %+v opened, the page did: %v", a.beside.about, s.ctl.Opened())
	}
	s.ctl.drawByHand(tx, place{server: devRemote})
	s.settle()
	if got := s.field(tx.FlowNameField()); !s.ctl.Opened() || got != tx.FlowWordNewWorkflow() {
		t.Fatalf("the new Workflow shows as %q, opened: %v", got, s.ctl.Opened())
	}
	if got := s.cards(); got != s.named("end") {
		t.Fatalf("the new Workflow has the nodes %q", got)
	}
	s.shot("phone-workflow-new")
	// The list has a button for one more node, which goes before the End.
	a.takeCalls()
	s.press(tx.FlowAddNode())
	s.press(kindName(tx, agentproto.FlowNodeAsk))
	asks := b().sel
	if got := s.kept(); got != changedAdded || asks == "" {
		t.Fatalf("the node was kept as %q and opens as %q", got, asks)
	}
	if got := ways(b().drawing); !strings.Contains(got, "start.ok>"+asks) || !strings.Contains(got, asks+".ok>end") {
		t.Fatalf("the new node does not stand before the end: %s", got)
	}
	s.Key(0, ui.KeyEscape)
	s.settle()
	if got := s.cards(); got != s.named(asks, "end") {
		t.Fatalf("the Workflow has the nodes %q", got)
	}
	s.shot("phone-workflow-grown")

	// Taking it away leaves its screen.
	a.takeCalls()
	a.pick(t, "flow-more", tx.FlowEditDelete())
	s.settle()
	s.pressLast(tx.FlowEditDelete())
	if s.ctl.Opened() {
		t.Fatal("the screen of a Workflow that is gone stays")
	}
	s.has(tx.FlowListAll())

	// With no computer in reach there is nothing to make it on.
	a.away[devRemote], a.away[devMac] = true, true
	a.toasts = nil
	s.ctl.NewWorkflow(tx)
	if len(a.toasts) != 1 || !strings.Contains(a.toasts[0], tx.FlowNewNoComputer()) {
		t.Fatalf("without a computer the user was told %v", a.toasts)
	}
}
