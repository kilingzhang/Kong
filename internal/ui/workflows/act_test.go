//go:build !ios && !android

package workflows

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/ui/kit"
)

// tool holds the pointer over a node and presses a button of the bar that
// shows then.
func (s *screen) tool(id, do string) {
	s.t.Helper()
	x, y := s.at(id, .5, .2)
	s.Move(x, y)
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
	s.Move(x, y)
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

// "Change it" on a node that asks opens the card that says where the work
// goes back to and how: the drawn way by default, any earlier node by a
// press on it, going on from what is there or starting over.
func TestTheUserSendsTheWorkBack(t *testing.T) {
	a := newFakeApp()
	a.development("run-1", wanted, play().asking("accept"))
	s := showPage(t, a, 1280, 800)

	s.pressAnswer("accept", agentproto.FlowExitNo)
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("the answer went off before the card was filled: %v", calls)
	}
	s.has(tx.FlowBackTitle(tx.FlowWordBuild()), tx.FlowBackGoOn(), tx.FlowBackOver(), tx.FlowBackGoOnHint(), tx.FlowBackPick())
	s.shot("back-card")

	// The drawn way with a reason is the plain answer "change it".
	s.press(tx.FlowBackWhy())
	s.Type("The spinner never stops")
	s.settle()
	s.press(tx.FlowBackGo())
	if got := s.sent(); got != `act {"flow":"run-1","do":"answer","node":"accept","exit":"no","text":"The spinner never stops"}` {
		t.Fatalf("the answer was sent as %s", got)
	}
	s.hasNot(tx.FlowBackGoOn())
	if got := s.states("build", "accept"); got != "build:done accept:asking" {
		t.Fatalf("after the way back the run stands at %s", got)
	}
	if n := s.ctl.board.node("build"); n.round != 2 || n.visit == nil || len(n.visit.Given) != 1 || n.visit.Given[0].Text != "The spinner never stops" || !n.visit.Given[0].ByUser {
		t.Errorf("build is in round %d and was given %+v", n.round, n.visit)
	}

	// The view stays with the node the work went back to; a press on where
	// the run stands goes to the node that asks again.
	s.press(tx.FlowRunAsksAt(tx.FlowWordYouAccept()))
	// Further back than the drawn way, and from scratch: a press on the node.
	s.pressAnswer("accept", agentproto.FlowExitNo)
	s.press(tx.FlowFit())
	s.pressNode("plan")
	s.has(tx.FlowBackTitle(tx.FlowWordPlan()))
	s.press(tx.FlowBackOver())
	s.has(tx.FlowBackOverHint())
	s.shot("back-card-start-over")
	s.press(tx.FlowBackWhy())
	s.Type("Wrong approach")
	s.settle()
	s.press(tx.FlowBackGo())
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
	s.tool("plan", agentproto.FlowDoBack)
	s.has(tx.FlowBackTitle(tx.FlowWordPlan()))
	s.hasNot(tx.FlowBackPick())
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
	s.has(tx.FlowRunStopped(), tx.FlowListOver(), tx.FlowRemove())
	s.hasNot(tx.FlowListRunning())
	if s.offered(tx.FlowPause()) || s.offered(tx.FlowEnd()) {
		t.Error("a run that is over can be paused or ended")
	}

	s.press(tx.FlowRemove())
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

// A Workflow is started by writing what is wanted into the message box under
// its canvas, which opens a chat with the run in it. The page goes on to the
// run.
func TestAWorkflowIsStartedWithAMessage(t *testing.T) {
	a := newFakeApp()
	s := showPage(t, a, 1280, 800)
	s.has(tx.FlowBoxPlaceholderPage(tx.FlowWordDevelopment()))

	// The box stands on the canvas without covering a node, and a press on
	// the Start node puts the caret into it.
	b := s.ctl.board
	if !b.stands.docked || b.stands.box.H <= 0 {
		t.Fatalf("the box is not there: %+v", b.stands.box)
	}
	for _, n := range b.nodes {
		if _, y := s.at(n.ID, .5, 1); y > b.stands.box.Y {
			t.Errorf("%s reaches to %.0f, under the box at %.0f", n.ID, y, b.stands.box.Y)
		}
	}
	if s.pressNode("start"); b.sel != "" {
		t.Errorf("a press on Start opened the panel of %q", b.sel)
	}
	s.Type("Sign in with a passkey")
	s.settle()
	s.shot("start-box")

	// Another Workflow of the list goes under the same words.
	s.press(tx.FlowWordSmallFix())
	s.has(tx.FlowBoxPlaceholderPage(tx.FlowWordSmallFix()), "Sign in with a passkey")
	s.press(tx.FlowWordDevelopment())
	s.press(tx.FlowStart())
	got := s.sent()
	for _, want := range []string{`chat {`, `"template":"` + flow.BuiltInDevelopment + `"`, `"wanted":"Sign in with a passkey"`, `"project_id":"p-kong"`} {
		if !strings.Contains(got, want) {
			t.Errorf("the start lacks %s: %s", want, got)
		}
	}
	// The page shows the run, at its first node, and the list its runs.
	s.has(tx.FlowListRunning(), "Sign in with a passkey", tx.FlowPause())
	s.hasNot(tx.FlowBoxPlaceholderPage(tx.FlowWordDevelopment()))
	if got := s.states("plan"); got != "plan:running" {
		t.Errorf("the new run stands at %s", got)
	}
	s.shot("run-just-started")

	// The pen of the list leads back to the box, under the Workflow of the run
	// that shows.
	s.press(tx.FlowListStart())
	if s.ctl.at.template != flow.BuiltInDevelopment {
		t.Fatalf("to start one more the page shows %+v", s.ctl.at)
	}
	s.Type("And on the phone")
	s.settle()
	if a.wanted != "And on the phone" {
		t.Fatalf("the caret is not in the box, which holds %q", a.wanted)
	}
}

// A window with no room for the list has it as a menu, and what a computer
// out of reach keeps says so.
func TestANarrowWindowAndAComputerOutOfReach(t *testing.T) {
	a := newFakeApp()
	a.development("run-1", wanted, play("build"))
	s := showPage(t, a, 620, 760)
	s.hasNot(tx.FlowListBuiltIn())
	s.has(wanted, tx.FlowPause(), tx.FlowEnd(), tx.FlowWordDevelopment())
	s.shot("narrow-run")
	// A strip with less room still leaves out the Workflow's name, and its
	// buttons are icons that say what they do.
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

// A task is handed to a Workflow in a sheet: it has no message box. A run of a
// project without Git works in the project's folder: there is nothing to pick,
// and nothing that would refuse the start.
func TestTheSheetOfATaskPicksTheProjectAndItsFolder(t *testing.T) {
	a := newFakeApp()
	a.plain = "p-site"
	s := showPage(t, a, 1280, 800)
	task := OwnerArgs{Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, ID: "i1"}, ServerID: devRemote, ProjectID: "p-kong"}
	s.ctl.HandOver(task)
	s.settle()
	s.has(tx.FlowBeginProject(), "Kong", tx.FlowBeginFolder(), tx.FlowBeginFolderOwn(), tx.FlowBeginAgent(), tx.FlowBeginNote())
	s.hasNot(tx.FlowBeginFolderNoGit())
	// The agent is the one the project's chats used last.
	s.has("Codex gpt-test high")
	s.shot("start-sheet")

	// Nothing starts without saying what is wanted. The sheet lies over the
	// page, so its button is the last one.
	begin := func() { s.pressLast(tx.FlowStart()) }
	begin()
	s.has(tx.FlowBeginNoWanted())
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("started without a word: %v", calls)
	}
	s.Type("Tidy up\nThe phone first.")
	s.settle()
	a.pick(t, "flows-folder", tx.FlowBeginFolderProject())
	s.settle()
	s.has(tx.FlowBeginFolderProject())
	a.pick(t, "flows-folder", tx.FlowBeginFolderOwn())
	// By itself a run gets a worktree where it can: the start does not insist.
	a.pick(t, "flows-project", "website")
	s.settle()
	s.has("website", tx.FlowBeginFolderNoGit())
	s.hasNot(tx.FlowBeginFolderOwn())
	s.shot("start-no-git")
	// With another project the agent is that project's, until one is picked by
	// hand: that one stays.
	s.has(kit.EngineName(agentproto.EngineAntigravity))
	s.press("agent-fields")
	a.pick(t, "flows-project", "Kong")
	s.settle()
	s.has("Kong", "Codex")
	s.hasNot("Codex gpt-test high")
	a.pick(t, "flows-project", "website")
	s.settle()
	begin()
	got := s.sent()
	for _, want := range []string{`begin {`, `"owner":{"kind":"task","id":"i1"}`, `"template":"` + flow.BuiltInDevelopment + `"`,
		`"wanted":"Tidy up\nThe phone first."`, `"project_id":"p-site"`, `"who":{"agent":"codex"}`} {
		if !strings.Contains(got, want) {
			t.Errorf("the start lacks %s: %s", want, got)
		}
	}
	if strings.Contains(got, `"folder"`) {
		t.Errorf("without Git the start names a folder: %s", got)
	}
	s.hasNot(tx.FlowBeginNote())
}
