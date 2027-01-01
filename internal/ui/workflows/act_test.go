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
	"kong/internal/client/agentchat"
)

// tool holds the pointer over a node and presses a button of the bar that
// shows then.
func (s *screen) tool(id, do string) {
	s.t.Helper()
	x, y := s.at(id, .5, .2)
	s.MoveTo(ui.Point{X: x, Y: y})
	s.settle()
	b := s.ctl.board
	tools := b.tools(b.node(id))
	i := slices.IndexFunc(tools, func(t tool) bool { return t.do == do })
	if i < 0 {
		s.t.Fatalf("%s does not offer %q: %v", id, do, s.offers(id))
	}
	s.pressSpot("tool:" + string(rune('0'+i)))
}

// offers are the actions the bar over a node has.
func (s *screen) offers(id string) string {
	var out []string
	for _, t := range s.ctl.board.tools(s.ctl.board.node(id)) {
		out = append(out, t.do)
	}
	return strings.Join(out, " ")
}

// sent is the one call the last press made, without its change ID.
func (s *screen) sent() string {
	s.t.Helper()
	calls := s.app.takeCalls()
	if len(calls) != 1 {
		s.t.Fatalf("one call expected, got %v", calls)
	}
	call := calls[0]
	if i := strings.Index(call, `"change":"`); i >= 0 {
		j := i + len(`"change":"`) + strings.Index(call[i+len(`"change":"`):], `"`) + 1
		call = strings.Replace(call[:i]+call[j:], `,,`, `,`, 1)
		call = strings.Replace(strings.Replace(call, `{,`, `{`, 1), `,}`, `}`, 1)
	}
	return call
}

// failedCheck is a run whose check said no once: the work is back at Build.
func failedCheck(a *fakeApp) *script {
	sc := play()
	sc.hold = func(node string, round int) bool { return node == "build" && round == 2 }
	sc.fails = func(node string, cond, round int) string {
		if node == "check" && cond == 1 && round == 1 {
			return "--- FAIL: TestTokenIsReadAgain (0.02s)"
		}
		return ""
	}
	sc.asking("accept")
	a.development("run-1", wanted, sc)
	return sc
}

// A check that said no can be run once more, or counted as passed when it
// judged wrongly; both are offered on the node, with the words for them.
func TestWhatSaidNoIsRunAgainOrCountedAsPassed(t *testing.T) {
	a := newFakeApp()
	sc := failedCheck(a)
	s := showPage(t, a, 1280, 800)
	if got := s.offers("check"); got != "again pass back" {
		t.Fatalf("the failed check offers %q", got)
	}
	if got := s.offers("build"); got != "skip open" {
		t.Errorf("the node at work offers %q", got)
	}
	if got := s.offers("plan"); got != "back open" {
		t.Errorf("a node that is through offers %q", got)
	}
	if got := s.offers("review"); got != "" {
		t.Errorf("a node the run has not come to offers %q", got)
	}
	x, y := s.at("check", .5, .2)
	s.MoveTo(ui.Point{X: x, Y: y})
	s.settle()
	s.shot("run-bar-on-failed-check")

	// Run again: the same round once more, and what its no had started stops.
	sc.fails = nil
	s.tool("check", agentproto.FlowDoAgain)
	if got := s.sent(); got != `act {"flow":"run-1","do":"again","node":"check"}` {
		t.Fatalf("again was sent as %s", got)
	}
	if got := s.states("build", "check", "accept"); got != "build:done check:done accept:asking" {
		t.Fatalf("after running it again the run stands at %s", got)
	}

	// Count as passed, on a run of its own.
	b := newFakeApp()
	failedCheck(b)
	s = showPage(t, b, 1280, 800)
	s.tool("check", agentproto.FlowDoPass)
	if got := s.sent(); got != `act {"flow":"run-1","do":"pass","node":"check"}` {
		t.Fatalf("pass was sent as %s", got)
	}
	if n := s.ctl.board.node("check"); n.visit == nil || !n.visit.Passed || n.state != agentproto.FlowNodeDone {
		t.Fatalf("the check stands at %q, visit %+v", n.state, n.visit)
	}
	if got := s.states("accept"); got != "accept:asking" {
		t.Errorf("counted as passed, the run stands at %s", got)
	}
	s.pressNode("check")
	s.has(tx.FlowStatePassed())
	s.shot("run-counted-as-passed")
}

// "Change it" on a node that asks opens its panel with the caret in the field:
// what is written there goes back the drawn way by itself, and the user picks an
// earlier node, or starting over.
func TestTheUserSendsTheWorkBack(t *testing.T) {
	a := newFakeApp()
	a.development("run-1", wanted, play().asking("accept"))
	s := showPage(t, a, 1280, 800)

	s.pressAnswer("accept", agentproto.FlowExitNo)
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("the answer went off before anything was said: %v", calls)
	}
	// Return without a word does nothing: silence is never an answer.
	s.Key(0, ui.KeyEnter)
	s.settle()
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("nothing was written, and it sent %v", calls)
	}

	// The drawn way with a reason is the plain answer "change it".
	s.say("The spinner never stops")
	s.has(tx.FlowSaysCheck(tx.FlowWordBuild()))
	s.hasNot(tx.FlowYesAnd(tx.FlowWordMerge()))
	if b := s.ctl.board; b.aim != "build" {
		t.Fatalf("the canvas shows the way to %q", b.aim)
	}
	s.shot("say-back")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.sent(); got != `act {"flow":"run-1","do":"answer","node":"accept","exit":"no","text":"The spinner never stops"}` {
		t.Fatalf("the answer was sent as %s", got)
	}
	s.hasNot(tx.FlowSaysCheck(tx.FlowWordBuild()))
	if got := s.states("build", "accept"); got != "build:done accept:asking" {
		t.Fatalf("after the way back the run stands at %s", got)
	}
	if n := s.ctl.board.node("build"); n.round != 2 || n.visit == nil || len(n.visit.Given) != 1 || n.visit.Given[0].Text != "The spinner never stops" || !n.visit.Given[0].ByUser {
		t.Errorf("build is in round %d and was given %+v", n.round, n.visit)
	}

	// Further back than the drawn way, and from scratch: both are picked under
	// the words.
	s.press(tx.FlowSayResult())
	s.say("Wrong approach")
	s.choose(tx.FlowSaysCheck(tx.FlowWordBuild()), tx.FlowSaysPickBack(tx.FlowWordPlan()))
	s.has(tx.FlowSaysCheck(tx.FlowWordPlan()))
	s.choose(tx.FlowSaysCheck(tx.FlowWordPlan()), tx.FlowSaysPickOver(tx.FlowWordPlan()))
	s.has(tx.FlowSaysOver(tx.FlowWordPlan()))
	s.shot("say-over")
	s.press(tx.AgentSend())
	if got := s.sent(); got != `act {"flow":"run-1","do":"back","node":"plan","how":"over","text":"Wrong approach"}` {
		t.Fatalf("going back was sent as %s", got)
	}
	// The plan is made anew by a fresh session, told why, and the run goes
	// all the way to the question again.
	if got := s.states("plan", "build", "accept"); got != "plan:done build:done accept:asking" {
		t.Fatalf("started over from the plan, the run stands at %s", got)
	}
	if n := s.ctl.board.node("plan"); n.round != 2 || n.visit == nil || !n.visit.Fresh || n.visit.Say != "Wrong approach" {
		t.Errorf("the plan is in round %d and was not made anew: %+v", n.round, n.visit)
	}

	// From the bar of a node, with no node that asks: straight to the card.
	s.press(tx.FlowPanelClose())
	s.press(tx.FlowFit())
	s.tool("plan", agentproto.FlowDoBack)
	s.has(tx.FlowBackTitle(tx.FlowWordPlan()))
	s.shot("back-card")
	s.press(tx.FlowCancel())
	s.hasNot(tx.FlowBackGoOn())
}

// Starting over a node that works beside others drops its own work only, and
// the card says so. Before the ways part, everything from there on goes.
func TestStartingOverBesideOthersSaysWhatGoes(t *testing.T) {
	agent := func(id, name string) agentproto.FlowNode {
		return agentproto.FlowNode{ID: id, Kind: agentproto.FlowNodeAgent, Name: name, Work: "Do your part."}
	}
	wire := func(from, to string) agentproto.FlowWire {
		return agentproto.FlowWire{ID: from + "-" + to, From: from, Exit: agentproto.FlowExitOK, To: to}
	}
	a := newFakeApp()
	a.homes[devRemote].start("run-1", agentproto.FlowStart{
		Name: "Export", Wanted: "Export to a file.", Project: kongProject, Folder: "/work/kong-wf", Worktree: true, Branch: "kong/wf-1", Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex},
		Drawing: agentproto.FlowDrawing{
			Nodes: []agentproto.FlowNode{
				{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"}, agent("plan", "Plan"), agent("app", "The app"), agent("server", "The server"),
				{ID: "join", Kind: agentproto.FlowNodeJoin, Name: "Join"}, agent("notes", "Notes"), {ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
			},
			Wires: []agentproto.FlowWire{wire("start", "plan"), wire("plan", "app"), wire("plan", "server"), wire("app", "join"), wire("server", "join"), wire("join", "notes"), wire("notes", "end")},
		},
	}, play("notes"))
	s := showPage(t, a, 1280, 800)
	s.pressNode("app")
	s.tool("app", agentproto.FlowDoBack)
	s.press(tx.FlowBackOver())
	s.has(tx.FlowBackOverBesideHint())
	s.hasNot(tx.FlowBackOverHint())
	s.shot("back-card-beside")
	s.press(tx.FlowCancel())
	s.pressNode("plan")
	s.tool("plan", agentproto.FlowDoBack)
	s.press(tx.FlowBackOver())
	s.has(tx.FlowBackOverHint())
	s.hasNot(tx.FlowBackOverBesideHint())
}

// A node that is pressed opens its panel: what it does, what has to hold,
// where its ways lead, and what each round came to.
func TestANodeShowsWhatItIsInItsPanel(t *testing.T) {
	a := newFakeApp()
	failedCheck(a)
	s := showPage(t, a, 1280, 800)
	s.pressNode("check")
	s.has(tx.FlowWordCheck(), tx.FlowPanelHolds(), "go vet ./...", "go test ./internal/session/...", tx.FlowFactItemsDone(),
		tx.FlowPanelWays(), tx.FlowWordReview(), tx.FlowWordBuild(), tx.FlowPanelRounds(), "TestTokenIsReadAgain")
	s.shot("panel-check")

	s.pressNode("build")
	s.has(tx.FlowPanelWork(), tx.FlowWorkBuild(), tx.FlowChipRound(2), tx.FlowOpenSession())
	s.hasNot(tx.FlowPanelHolds())
	s.shot("panel-build")
	s.press(tx.FlowOpenSession())
	if len(a.opened) != 1 || a.opened[0] != devRemote+" s-build" {
		t.Fatalf("opened %v", a.opened)
	}
	s.press(tx.FlowPanelClose())
	s.hasNot(tx.FlowPanelWork())

	// On the canvas of a Workflow the panel tells what a node is for.
	s = showPage(t, newFakeApp(), 1280, 800)
	s.pressNode("agree")
	s.has(tx.FlowPanelAsks(), tx.FlowAskPlan(), tx.FlowPanelWays(), tx.FlowWordPlan(), tx.FlowWordBuild())
	s.hasNot(tx.FlowPanelRounds())
	s.shot("panel-workflow-node")
}

// What a node is told reads formatted where it cannot be changed, and as a line
// without marks on the node.
func TestWhatANodeIsToldReadsFormatted(t *testing.T) {
	a := newFakeApp()
	own := a.homes[devRemote]
	t0, _ := own.template(flow.BuiltInDevelopment)
	told := t0.Drawing.Clone()
	for i, n := range told.Nodes {
		if n.ID == "build" {
			told.Nodes[i].Work = "## Goal\n\nDo the items **one by one**, and run `go vet`:\n\n- read the plan\n- [ ] ask when in doubt"
		}
	}
	sc := play()
	sc.hold = func(node string, _ int) bool { return node == "build" }
	sc.asking("accept")
	own.start("run-1", agentproto.FlowStart{Name: wanted, Wanted: wanted, Template: t0.ID, Version: t0.Version, Drawing: told, Project: kongProject, Folder: "/work/kong-wf",
		Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex}}, sc)
	s := showPage(t, a, 1280, 800)
	s.pressNode("build")
	s.has("Do the items one by one, and run go vet:", "ask when in doubt")
	s.hasNot("**one by one**", "## Goal")
	s.shot("panel-told")
	for text, want := range map[string]string{
		"## Goal\nmore": "Goal", "- [x] **ask** first": "ask first", "> - quoted": "quoted", "#12 comes first": "#12 comes first", "-5 degrees": "-5 degrees", "* * *": "*",
	} {
		if got := plainLine(text); got != want {
			t.Errorf("%q reads %q, want %q", text, got, want)
		}
	}
}

// A run is paused, resumed, and ended from the bar at the top, and removed
// once it is over, after a yes.
func TestARunIsPausedEndedAndRemoved(t *testing.T) {
	a := newFakeApp()
	a.development("run-1", wanted, play("build"))
	s := showPage(t, a, 1280, 800)
	s.press(tx.FlowPause())
	if got := s.sent(); got != `act {"flow":"run-1","do":"pause"}` {
		t.Fatalf("pause was sent as %s", got)
	}
	s.has(tx.FlowRunPaused(), tx.FlowResume())
	if s.offered(tx.FlowPause()) {
		t.Error("a paused run can be paused")
	}
	s.shot("run-paused")
	s.press(tx.FlowResume())
	if got := s.sent(); got != `act {"flow":"run-1","do":"resume"}` {
		t.Fatalf("resume was sent as %s", got)
	}
	s.has(tx.FlowPause())

	// What the home refuses is said, and nothing changes.
	a.refuse = errors.New("the folder is in use")
	s.press(tx.FlowEnd())
	if a.takeCalls(); len(a.toasts) != 1 || a.toasts[0] != "error "+tx.FlowActFailed()+": the folder is in use" {
		t.Fatalf("the refusal was said as %v", a.toasts)
	}
	s.has(tx.FlowPause())
	a.refuse = nil

	s.press(tx.FlowEnd())
	if got := s.sent(); got != `act {"flow":"run-1","do":"end"}` {
		t.Fatalf("end was sent as %s", got)
	}
	s.has(tx.FlowRunStopped(), tx.FlowListOver())
	s.hasNot(tx.FlowListRunning())
	if s.offered(tx.FlowPause()) || s.offered(tx.FlowEnd()) {
		t.Error("a run that is over can be paused or ended")
	}

	s.choose(tx.FlowMore(), tx.FlowRemove())
	s.has(tx.FlowRemoveTitle(wanted), tx.FlowRemoveText())
	s.shot("run-remove")
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("removed before the yes: %v", calls)
	}
	s.press(tx.FlowRemove()) // the question lies over the page: its button is the one in reach
	if got := s.sent(); got != `remove {"id":"run-1"}` {
		t.Fatalf("remove was sent as %s", got)
	}
	s.hasNot(wanted, tx.FlowListOver())
	s.has(tx.FlowWordDevelopment(), tx.FlowStart())
}

// A Workflow is started in the message box of a new chat, whatever is pressed:
// Start in the strip, the Start node, or the pen of the list. The page has no
// box of its own, and shows the run once the user comes back to it.
func TestAWorkflowIsStartedInAChat(t *testing.T) {
	a := newFakeApp()
	s := showPage(t, a, 1280, 800)
	opened := func(by, id string) {
		t.Helper()
		if want := (agentchat.FlowPick{ServerID: devRemote, ID: id}); a.boxes != 1 || a.picked != want || a.box != a.at {
			t.Errorf("%s opened %d chats, the last for %+v in %+v", by, a.boxes, a.picked, a.box)
		}
		a.boxes = 0
	}
	s.press(tx.FlowStart())
	opened("Start", flow.BuiltInDevelopment)
	if s.pressNode("start"); s.ctl.board.sel != "" {
		t.Errorf("a press on the Start node opened the panel of %q", s.ctl.board.sel)
	}
	opened("the Start node", flow.BuiltInDevelopment)
	s.press(tx.FlowWordSmallFix())
	s.press(tx.FlowListStart())
	opened("the pen", flow.BuiltInSmallFix)
	s.shot("start-buttons")

	s.press(tx.FlowWordDevelopment())
	s.press(tx.FlowStart())
	id := a.send("Sign in with a passkey")
	got := s.sent()
	for _, want := range []string{`chat {`, `"template":"` + flow.BuiltInDevelopment + `"`, `"wanted":"Sign in with a passkey"`, `"project_id":"p-kong"`} {
		if !strings.Contains(got, want) {
			t.Errorf("the start lacks %s: %s", want, got)
		}
	}
	s.ctl.ShowRun(id)
	s.settle()
	s.has(tx.FlowListRunning(), "Sign in with a passkey", tx.FlowPause())
	if s.offered(tx.FlowStart()) {
		t.Error("a run offers to be started")
	}
	if got := s.states("plan"); got != "plan:running" {
		t.Errorf("the new run stands at %s", got)
	}
	s.shot("run-just-started")

	// To start one more, the pen takes the Workflow of the run that shows.
	a.boxes = 0
	s.press(tx.FlowListStart())
	opened("the pen beside a run", flow.BuiltInDevelopment)
}

// A window with no room for the list has it as a menu, and what a computer
// out of reach keeps says so.
func TestANarrowWindowAndAComputerOutOfReach(t *testing.T) {
	a := newFakeApp()
	a.development("run-1", wanted, play("build"))
	s := showPage(t, a, 750, 760)
	s.hasNot(tx.FlowListBuiltIn())
	s.has(wanted, tx.FlowPause(), tx.FlowEnd(), tx.FlowWordDevelopment())
	s.shot("narrow-run")
	// The Workflow's name is the first to leave when the strip gets narrow,
	// so that no button is pushed over its edge.
	s.resize(620, 760)
	s.settle()
	s.has(wanted, tx.FlowPause(), tx.FlowEnd())
	s.hasNot(tx.FlowWordDevelopment())
	// With less room still its buttons are icons that say what they do.
	s.resize(440, 760)
	s.settle()
	s.has(wanted, tx.FlowPause(), tx.FlowEnd())
	s.hasNot(tx.FlowWordDevelopment())
	s.shot("tight-run")
	s.press(tx.FlowPause())
	if calls := a.takeCalls(); len(calls) != 1 || !strings.Contains(calls[0], `"do":"pause"`) {
		t.Fatalf("pause in the tight strip was sent as %v", calls)
	}
	s.press(tx.FlowResume())
	a.takeCalls()
	s.resize(620, 760)
	s.settle()
	// The list opens under its button, with the runs, and shuts once
	// something in it was picked.
	s.press(tx.FlowTitle())
	s.has(tx.FlowListRuns(), tx.FlowListFlows(), tx.FlowListRunning())
	s.shot("narrow-list")
	s.press(tx.FlowListFlows())
	// The menus of its rows open on top of it, and it stays.
	want := []string{tx.FlowMenuRename(), tx.FlowCopy(), tx.FlowScopeTitle(), tx.FlowMenuRuns()}
	s.rightPress(tx.FlowWordSmallFix())
	if got := s.menuNames(); !slices.Equal(got, want) {
		t.Fatalf("in the open list a row offers %q", got)
	}
	s.shot("narrow-row-menu")
	s.Key(0, ui.KeyEscape)
	s.settle()
	if got := s.menuNames(); len(got) > 0 || s.ctl.openMenu != switchMenu {
		t.Fatalf("after Escape %q and the list %q are open", got, s.ctl.openMenu)
	}
	s.pressMore(tx.FlowWordSmallFix())
	if got := s.menuNames(); !slices.Equal(got, want) || s.ctl.openMenu != switchMenu {
		t.Fatalf("in the open list the button offers %q, open %q", got, s.ctl.openMenu)
	}
	s.shot("narrow-more-menu")
	s.line(tx.FlowMenuRuns())
	if s.ctl.openMenu != switchMenu {
		t.Fatal("picking in a row's menu shut the list")
	}
	s.press(tx.FlowListFlows())
	s.press(tx.FlowWordSmallFix())
	if s.ctl.openMenu != "" {
		t.Error("the list stays open")
	}
	s.has(tx.FlowWordSmallFix(), tx.FlowStart())
	if s.ctl.board.node("review") != nil {
		t.Error("the canvas still shows the run")
	}
	s.shot("narrow-window")

	wide := showPage(t, a, 1280, 800)
	wide.has(wanted, tx.FlowPause())
	a.away[devRemote] = true
	a.store.Rev()
	wide.settle()
	wide.shot("home-out-of-reach")
}
