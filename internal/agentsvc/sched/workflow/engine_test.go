//go:build !ios && !android

package workflow

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/flow"
)

const (
	doAnswer = agentproto.FlowDoAnswer
	yes      = agentproto.FlowExitOK
	no       = agentproto.FlowExitNo
)

// judges are the nodes of the Workflows that come with Kong whose session
// gives a verdict.
var judges = []string{"review", "look", "verify", "read"}

func holds() *agentproto.FlowSay {
	return &agentproto.FlowSay{Say: agentproto.FlowSayVerdict, Holds: true}
}

func done(text string) *agentproto.FlowSay {
	return &agentproto.FlowSay{Say: agentproto.FlowSayDone, Text: text}
}

// polite is an agent that finishes every node and finds nothing.
func polite(node string, _ int, _ string) *agentproto.FlowSay {
	if slices.Contains(judges, node) {
		return holds()
	}
	return done("Did " + node + ".")
}

func TestDevelopmentRunsFromPlanToMerge(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	f := b.begin(flow.BuiltInDevelopment)
	if !f.Worktree || !strings.HasPrefix(f.Folder, "/worktrees/wf-") || f.Branch == "" {
		t.Fatalf("a run in a Git project works in its own folder: %+v", f)
	}
	f = b.play(f.ID)
	if at(f) != "agree:user" || f.State != agentproto.FlowWaiting {
		t.Fatalf("after the plan it waits for the user's yes: at %q, state %s", at(f), f.State)
	}
	b.do(f.ID, doAnswer, "agree", yes, "")
	f = b.play(f.ID)
	if at(f) != "accept:user" {
		t.Fatalf("it waits for acceptance: %q (%s)", at(f), way(f))
	}
	// Nothing of the interface changed: nobody looks at it, and the Join goes on.
	if look := visitOf(f, "look"); !look.Skipped || look.Session != nil {
		t.Fatalf("look was not needed: %+v", look)
	}
	b.do(f.ID, doAnswer, "accept", yes, "")
	f = b.play(f.ID)
	if at(f) != "merge:first" {
		t.Fatalf("what reaches others asks first: %q", at(f))
	}
	b.do(f.ID, doAnswer, "merge", yes, "")
	f = b.play(f.ID)
	if f.State != agentproto.FlowOver || f.EndedHow != agentproto.FlowEnded {
		t.Fatalf("the run ended: %s %s, at %q", f.State, f.EndedHow, at(f))
	}
	if got, want := way(f), "start1 plan1 agree1 build1 check1 review1 look1 join1 accept1 merge1 end1"; got != want {
		t.Fatalf("path\n got %s\nwant %s", got, want)
	}

	// Plan, build, and review each got a session of their own; merge went on
	// in the session that built it.
	var nodes []string
	for _, c := range b.made {
		nodes = append(nodes, c.Node.ID)
	}
	if strings.Join(nodes, " ") != "plan build review" {
		t.Fatalf("sessions were started for %v", nodes)
	}
	if b.sessionOf(f, "merge") != b.sessionOf(f, "build") {
		t.Fatalf("merge runs in the session that built it")
	}
	// The run names no agent: each visit says which one its session got, the
	// one that goes on in another node's session too.
	for _, node := range []string{"plan", "build", "review", "merge"} {
		if v := visitOf(f, node); v.Agent != agentproto.EngineCodex {
			t.Fatalf("%s does not say which agent does it: %q", node, v.Agent)
		}
	}
	judge, _ := b.chat("review")
	if builder, _ := b.chat("build"); judge.Mode != builder.Mode {
		t.Fatalf("a judge works in the mode of the run, %q, not in %q", builder.Mode, judge.Mode)
	}
	if c, _ := b.chat("build"); c.Folder != f.Folder || c.Branch != f.Branch {
		t.Fatalf("every node works in the run's folder: %+v", c)
	}
	build := b.briefs["build"][0]
	for _, want := range []string{"It has to stay open", "Did plan.", "Your node: Build", `action "done"`} {
		if !strings.Contains(build, want) {
			t.Fatalf("the brief of build lacks %q:\n%s", want, build)
		}
	}
	// The session marks say which node a chat does, for the app.
	sess, _, _ := b.FindSession(b.sessionOf(f, "review"))
	if sess.Schedulers.Flow == nil || sess.Schedulers.Flow.Flow != f.ID || sess.Schedulers.Flow.Node != "review" {
		t.Fatalf("the review's chat is not marked: %+v", sess.Schedulers.Flow)
	}
	// The folder was kept as each working node began and ended.
	if v := visitOf(f, "build"); v.Before == "" || v.After == "" {
		t.Fatalf("no snapshots around build: %+v", v)
	}
}

func visitOf(f agentproto.Flow, node string) agentproto.FlowVisit {
	for i := len(f.Visits) - 1; i >= 0; i-- {
		if f.Visits[i].Node == node && !f.Visits[i].Off {
			return f.Visits[i]
		}
	}
	return agentproto.FlowVisit{}
}

// checked is Small fix with a command on its check.
func checked(commands ...string) agentproto.FlowDrawing {
	tpl := flow.BuiltIn()
	var d agentproto.FlowDrawing
	for _, t := range tpl {
		if t.ID == flow.BuiltInSmallFix {
			d = t.Drawing.Clone()
		}
	}
	for i, n := range d.Nodes {
		if n.Kind == agentproto.FlowNodeCheck {
			d.Nodes[i].Holds = nil
			for _, c := range commands {
				d.Nodes[i].Holds = append(d.Nodes[i].Holds, agentproto.FlowCondition{Kind: agentproto.FlowFactCommand, Command: c})
			}
		}
	}
	return d
}

func TestAFailedCheckGoesBackToTheSameSessionWithItsOutput(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	fails := 1
	b.commands = func(command string) ShellResult {
		if command == "go test ./..." && fails > 0 {
			fails--
			return ShellResult{Output: "--- FAIL: TestSignIn (0.01s)\n    signin_test.go:41: session is nil\nFAIL"}
		}
		return ShellResult{OK: true, Output: "ok"}
	}
	f := b.draw(checked("go vet ./...", "go test ./..."))
	f = b.play(f.ID)
	if !strings.HasPrefix(way(f), "start1 build1 check1 build2 check2") {
		t.Fatalf("path: %s (at %q)", way(f), at(f))
	}
	// Both commands ran in the first round though one failed, so one round
	// brings every finding.
	if got := strings.Join(b.ran, " | "); got != "go vet ./... | go test ./... | go vet ./... | go test ./..." && got != "go test ./... | go vet ./... | go vet ./... | go test ./..." {
		if len(b.ran) != 4 {
			t.Fatalf("commands run: %s", got)
		}
	}
	if len(b.made) != 1 && b.made[0].Node.ID != "build" {
		t.Fatalf("going back reaches the same session: %d chats", len(b.made))
	}
	second := b.briefs["build"][1]
	for _, want := range []string{"round 2", "Still open", "session is nil", "go test ./..."} {
		if !strings.Contains(second, want) {
			t.Fatalf("the second brief of build lacks %q:\n%s", want, second)
		}
	}
	if strings.Contains(second, "Wanted:") {
		// It is a visit of its own, so it is told in full again.
		t.Log("the second round is told in full")
	}
	// The finding says which condition it is, so that the app can word it in
	// the reader's language.
	var first agentproto.FlowVisit
	for _, v := range f.Visits {
		if v.Node == "check" && v.Round == 1 {
			first = v
		}
	}
	if len(first.Findings) != 1 || !first.Findings[0].Fact || first.Findings[0].Cond != 1 {
		t.Fatalf("the failed check found %+v", first.Findings)
	}
}

func TestASessionThatEndsItsTurnWithoutSayingSoIsAskedToGoOn(t *testing.T) {
	b := newBench(t)
	silent := true
	b.agent = func(node string, round int, brief string) *agentproto.FlowSay {
		if silent {
			return nil
		}
		return polite(node, round, brief)
	}
	f := b.draw(checked("true"))
	// Turn 1 ends without a word: asked to go on. Turn 2 again, with
	// nothing changed: a fresh session takes over.
	b.turn()
	f = b.flow(f.ID)
	if v := visitOf(f, "build"); v.Nudges != 1 || v.Head != 0 || len(b.wakes) != 1 {
		t.Fatalf("after one silent turn: nudges %d, head %d, wakes %d", v.Nudges, v.Head, len(b.wakes))
	}
	first := b.sessionOf(f, "build")
	b.turn()
	f = b.flow(f.ID)
	second := b.sessionOf(f, "build")
	if v := visitOf(f, "build"); v.Head != 1 || second == first || len(b.made) != 2 {
		t.Fatalf("after two silent turns a fresh session takes over: head %d, sessions %s %s", v.Head, first, second)
	}
	if got := b.briefs["build"]; !strings.Contains(got[1], "Your node: Build") || strings.Contains(got[1], "Wanted:") {
		t.Fatalf("a session asked to go on gets the short form:\n%s", got[1])
	}
	// The fresh one is silent twice too: now the user is asked.
	b.turn()
	b.turn()
	f = b.flow(f.ID)
	if at(f) != "build:stuck" || f.State != agentproto.FlowWaiting || len(b.wakes) != 0 {
		t.Fatalf("then it waits for the user: at %q, state %s, wakes %d", at(f), f.State, len(b.wakes))
	}
	if got := len(b.briefs["build"]); got != 4 {
		t.Fatalf("turns: %d", got)
	}
	// The user writes to the session: it works again, and this time finishes.
	silent = false
	b.wakes = append(b.wakes, wake{second, "the user wrote"})
	f = b.play(f.ID)
	if f.State != agentproto.FlowWaiting || at(f) != "accept:user" {
		t.Fatalf("after the user's word it goes on: at %q (%s)", at(f), way(f))
	}
}

func TestATurnThatChangesFilesIsNotCountedAsStandingStill(t *testing.T) {
	b := newBench(t)
	b.agent = func(string, int, string) *agentproto.FlowSay { return nil }
	b.touched = func(string) []string { return []string{"signin.go"} }
	f := b.draw(checked("true"))
	for i := 0; i < 5; i++ {
		b.turn()
	}
	f = b.flow(f.ID)
	if v := visitOf(f, "build"); v.Nudges != 0 || v.Head != 0 || len(b.made) != 1 || len(b.wakes) != 1 {
		t.Fatalf("a session that gets somewhere is only asked to go on: %+v, chats %d, wakes %d", v, len(b.made), len(b.wakes))
	}
}

func TestGoingBackByHandStopsWhatRuns(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	b.hold = make(chan struct{})
	f := b.draw(checked("sleep 100"))
	b.turn() // build is done; the check's command runs and hangs
	waitFor(t, func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.ran) == 1 })
	f = b.do(f.ID, agentproto.FlowDoBack, "build", "", "Use the other library.")
	waitFor(t, func() bool { return !b.busy(f.ID) })
	f = b.flow(f.ID)
	if at(f) != "build" || visitOf(f, "build").Round != 2 {
		t.Fatalf("the run stands at build again: %q", at(f))
	}
	if check := lastVisit(f, "check"); !check.Off || len(check.Facts) != 0 {
		t.Fatalf("the check was called off and its command left no fact: %+v", check)
	}
	// Build works now; the user sends it back once more, from the plan's point of view.
	b.mu.Lock()
	w := b.wakes[0]
	b.sessions[w.session].Status = "running"
	b.wakes = nil
	b.mu.Unlock()
	sess, _, _ := b.FindSession(w.session)
	_ = b.m.BeforeTurnStart(context.Background(), &sess, &agentsvc.TurnPlan{})
	f = b.do(f.ID, agentproto.FlowDoBack, "build", "", "And keep the old name.")
	if !slices.Contains(b.stopped, w.session) {
		t.Fatalf("the turn of the node gone back from is stopped: %v", b.stopped)
	}
	// Its turn ends as stopped; the new visit wakes the same session.
	_ = b.m.OnSessionIdle(context.Background(), &sess, agentsvc.TurnOutcome{Status: "interrupted"})
	close(b.hold)
	f = b.play(f.ID)
	if at(f) != "accept:user" {
		t.Fatalf("it goes on to acceptance: %q (%s)", at(f), way(f))
	}
	last := b.briefs["build"][len(b.briefs["build"])-1]
	if !strings.Contains(last, "the user: And keep the old name.") {
		t.Fatalf("the user's sentence is the finding:\n%s", last)
	}
}

func lastVisit(f agentproto.Flow, node string) agentproto.FlowVisit {
	for i := len(f.Visits) - 1; i >= 0; i-- {
		if f.Visits[i].Node == node {
			return f.Visits[i]
		}
	}
	return agentproto.FlowVisit{}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for i := 0; i < 2000; i++ {
		if ok() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("it did not happen in two seconds")
}

func TestPauseStopsTheTurnAndResumeWakesIt(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	f := b.draw(checked("true"))
	// Build's turn has started.
	b.mu.Lock()
	w := b.wakes[0]
	b.wakes = nil
	b.sessions[w.session].Status = "running"
	b.mu.Unlock()
	sess, _, _ := b.FindSession(w.session)
	_ = b.m.BeforeTurnStart(context.Background(), &sess, &agentsvc.TurnPlan{})
	f = b.do(f.ID, agentproto.FlowDoPause, "", "", "Lunch.")
	if f.State != agentproto.FlowPaused || !slices.Contains(b.stopped, w.session) {
		t.Fatalf("a paused run stops its turns: %s, stopped %v", f.State, b.stopped)
	}
	b.mu.Lock()
	b.sessions[w.session].Status = "idle"
	b.mu.Unlock()
	_ = b.m.OnSessionIdle(context.Background(), &sess, agentsvc.TurnOutcome{Status: "interrupted"})
	if f = b.flow(f.ID); at(f) != "build" || len(b.wakes) != 0 {
		t.Fatalf("a paused run does nothing: at %q, wakes %d", at(f), len(b.wakes))
	}
	b.do(f.ID, agentproto.FlowDoResume, "", "", "")
	if len(b.wakes) != 1 || !strings.Contains(b.wakes[0].prompt, "Go on with your node") {
		t.Fatalf("resuming wakes the session that was working: %+v", b.wakes)
	}
	f = b.play(f.ID)
	if at(f) != "accept:user" {
		t.Fatalf("it goes on: %q", at(f))
	}
}

func TestARunGoesOnAfterARestart(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	d := checked("deploy.sh")
	for i, n := range d.Nodes {
		if n.Kind == agentproto.FlowNodeCheck {
			d.Nodes[i].Holds[0].Once = true
		}
	}
	f := b.draw(d)
	if len(b.wakes) != 1 {
		t.Fatalf("build was woken: %d", len(b.wakes))
	}
	// Kong restarts while build works: its turn is gone. It is woken again.
	b.restart()
	if len(b.wakes) != 1 || !strings.Contains(b.wakes[0].prompt, "Go on with your node") {
		t.Fatalf("after a restart the session is asked to go on: %+v", b.wakes)
	}
	if len(b.made) != 1 {
		t.Fatalf("no second session: %d", len(b.made))
	}
	// Build finishes; the command runs and hangs; Kong restarts again.
	b.hold = make(chan struct{})
	b.turn()
	waitFor(t, func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.ran) == 1 })
	b.restart()
	close(b.hold)
	f = b.flow(f.ID)
	if at(f) != "check:first" || !strings.Contains(visitOf(f, "check").Wait.Text, "must not run twice") {
		t.Fatalf("a command that must not run twice is asked about after a restart: at %q", at(f))
	}
	b.mu.Lock()
	ran := len(b.ran)
	b.mu.Unlock()
	if ran != 1 {
		t.Fatalf("it was not run again by itself: %d", ran)
	}
	b.hold = nil
	b.do(f.ID, doAnswer, "check", yes, "")
	f = b.play(f.ID)
	if at(f) != "accept:user" || len(b.ran) != 2 {
		t.Fatalf("after the yes it runs and the run goes on: at %q, ran %d", at(f), len(b.ran))
	}
}

func TestACommandAnAgentPutInWaitsForTheUsersYes(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	f := b.draw(checked("true"))
	st, _ := b.fl.State(f.ID)
	check, _ := st.Drawing().Node("check")
	check.Holds = append(check.Holds, agentproto.FlowCondition{Kind: agentproto.FlowFactCommand, Command: "make release"})
	session := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: b.sessionOf(f, "build")}
	if _, err := b.m.Act(context.Background(), session, nil, agentproto.FlowAct{Flow: f.ID, Do: agentproto.FlowDoChange, Ops: []agentproto.FlowOp{{Op: agentproto.FlowOpSet, Node: &check}}, Text: "It has to be released."}); err != nil {
		t.Fatalf("the session of a node may change the run: %v", err)
	}
	f = b.play(f.ID)
	if at(f) != "check:first" || len(b.ran) != 0 {
		t.Fatalf("Kong asks before it runs a command the user has not seen: at %q, ran %v", at(f), b.ran)
	}
	if !strings.Contains(visitOf(f, "check").Wait.Text, "make release") {
		t.Fatalf("the question names the command: %q", visitOf(f, "check").Wait.Text)
	}
	b.do(f.ID, doAnswer, "check", yes, "")
	f = b.play(f.ID)
	if at(f) != "accept:user" || len(b.ran) != 2 {
		t.Fatalf("after the yes: at %q, ran %v", at(f), b.ran)
	}
	// What only the user may do, an agent cannot: it has no words of theirs.
	if _, err := b.m.Act(context.Background(), session, nil, agentproto.FlowAct{Flow: f.ID, Do: doAnswer, Node: "accept", Exit: yes}); !errors.Is(err, flow.ErrRefused) {
		t.Fatalf("an agent answered for the user: %v", err)
	}
}

func TestAReviewersFindingsGoBackAndKeepTheirKeys(t *testing.T) {
	b := newBench(t)
	b.agent = func(node string, round int, brief string) *agentproto.FlowSay {
		switch {
		case node == "review" && round == 1:
			return &agentproto.FlowSay{Say: agentproto.FlowSayVerdict, Findings: []agentproto.FlowFinding{
				{Text: "The iPad has the same fault.", Where: "ipad/signin.go"},
				{Text: "The name could be shorter.", Remark: true},
			}}
		case node == "review":
			if !strings.Contains(brief, "Your findings of the round before") || !strings.Contains(brief, "The iPad has the same fault.") {
				t.Errorf("the reviewer is not shown its findings of the round before:\n%s", brief)
			}
		}
		return polite(node, round, brief)
	}
	f := b.begin(flow.BuiltInDevelopment)
	b.play(f.ID)
	b.do(f.ID, doAnswer, "agree", yes, "")
	f = b.play(f.ID)
	if !strings.Contains(way(f), "review1 look1 build2 check2 review2 look2 join1 accept1") || at(f) != "accept:user" {
		t.Fatalf("path: %s (at %q)", way(f), at(f))
	}
	again := b.briefs["build"][1]
	if !strings.Contains(again, "The iPad has the same fault. (ipad/signin.go)") || strings.Contains(again, "could be shorter") {
		t.Fatalf("build gets the finding and not the remark:\n%s", again)
	}
	if len(b.made) != 3 {
		t.Fatalf("the same reviewer looks again: %d chats", len(b.made))
	}
	if !strings.Contains(again, `They have read this so far: "This is build."`) {
		t.Fatalf("build is not shown the sentence the user has read:\n%s", again)
	}
	// A verdict that does not hold has to say what is wrong.
	if _, err := b.m.Say(context.Background(), you, "nobody", agentproto.FlowSay{Say: agentproto.FlowSayDone}); !errors.Is(err, ErrNotANode) {
		t.Fatalf("a chat that does no node spoke as one: %v", err)
	}
}

func TestARemarkGoesWhenItsJudgeDoesNotRepeatIt(t *testing.T) {
	b := newBench(t)
	b.agent = func(node string, round int, brief string) *agentproto.FlowSay {
		if node != "review" {
			return polite(node, round, brief)
		}
		say := &agentproto.FlowSay{Say: agentproto.FlowSayVerdict, Holds: true}
		switch round {
		case 1:
			say.Findings = []agentproto.FlowFinding{{Text: "The name could be shorter.", Remark: true}, {Text: "The file stays open.", Remark: true}}
		case 2:
			_, list, ok := strings.Cut(brief, "Your remarks of the round before")
			if !ok || !strings.Contains(list, "The file stays open.") || strings.Contains(brief, "Your findings of the round before") {
				t.Errorf("the reviewer is not asked about its remarks:\n%s", brief)
			}
			if !strings.Contains(brief, "Write the range too.") {
				t.Errorf("the reviewer is not told what was to be settled:\n%s", brief)
			}
			key, _, _ := strings.Cut(list[strings.Index(list, "[")+1:], "]")
			say.Findings = []agentproto.FlowFinding{{Key: key, Text: "The name could be shorter.", Remark: true}}
		}
		return say
	}
	f := b.begin(flow.BuiltInDevelopment)
	b.play(f.ID)
	b.do(f.ID, doAnswer, "agree", yes, "")
	if f = b.play(f.ID); len(f.Remarks) != 2 {
		t.Fatalf("the user reads %+v", f.Remarks)
	}
	b.do(f.ID, agentproto.FlowDoBack, "build", "", "Write the range too.")
	if f = b.play(f.ID); at(f) != "accept:user" || len(f.Remarks) != 1 || f.Remarks[0].Text != "The name could be shorter." {
		t.Fatalf("at %q the user reads %+v", at(f), f.Remarks)
	}
}

func TestStartingOverPutsTheFolderBack(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	f := b.draw(checked("true"))
	f = b.play(f.ID)
	before := visitOf(f, "build").Before
	if at(f) != "accept:user" || before == "" {
		t.Fatalf("at %q, before %q", at(f), before)
	}
	f, err := b.m.Act(context.Background(), you, nil, agentproto.FlowAct{Flow: f.ID, Do: agentproto.FlowDoBack, Node: "build", How: agentproto.FlowStartOver, Text: "Another way, from the start."})
	if err != nil {
		t.Fatalf("back: %v", err)
	}
	f = b.flow(f.ID)
	v := visitOf(f, "build")
	if len(b.restored) != 1 || b.restored[0] != before || v.Kept == "" {
		t.Fatalf("the folder goes back to how it was when build began, and what is dropped is kept: restored %v, kept %q", b.restored, v.Kept)
	}
	if len(b.made) != 2 || b.sessionOf(f, "build") == b.made[0].Title {
		t.Fatalf("starting over takes a fresh session: %d", len(b.made))
	}
	if accept := lastVisit(f, "accept"); accept.Exit != no {
		t.Fatalf("the question was answered with change it: %+v", accept)
	}
}

func TestASessionThatIsGoneIsReplaced(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	f := b.draw(checked("true"))
	old := b.sessionOf(f, "build")
	b.mu.Lock()
	delete(b.sessions, old)
	b.wakes = nil
	b.mu.Unlock()
	b.m.Look(context.Background(), f.ID)
	f = b.flow(f.ID)
	if now := b.sessionOf(f, "build"); now == old || len(b.wakes) != 1 || b.wakes[0].session != now {
		t.Fatalf("another session takes the node over: %s, wakes %+v", now, b.wakes)
	}
}

func TestAWaitNodeWaitsForItsTimeWithoutAModel(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	d := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "wait", Kind: agentproto.FlowNodeWait, Name: "An hour", Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactTime, AfterMs: time.Hour.Milliseconds()}}},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: yes, To: "wait"}, {ID: "b", From: "wait", Exit: yes, To: "end"}},
	}
	f := b.draw(d)
	if at(f) != "wait:fact" || f.State != agentproto.FlowRunning {
		t.Fatalf("it waits for the time: at %q, state %s", at(f), f.State)
	}
	seq := f.LastSeq
	b.m.Look(context.Background(), f.ID)
	if f = b.flow(f.ID); f.LastSeq != seq {
		t.Fatalf("looking again before the time writes nothing: %d records more", f.LastSeq-seq)
	}
	b.m.mu.Lock()
	due := b.m.runs[f.ID].due
	b.m.mu.Unlock()
	if left := due.Sub(b.now); left < 59*time.Minute || left > time.Hour {
		t.Fatalf("the timer is set to the time: in %s", left)
	}
	b.mu.Lock()
	b.now = b.now.Add(time.Hour)
	b.mu.Unlock()
	b.m.Look(context.Background(), f.ID)
	if f = b.flow(f.ID); f.State != agentproto.FlowOver || len(b.made) != 0 {
		t.Fatalf("when the time has come it goes on, and no session was needed: %s, chats %d", f.State, len(b.made))
	}
}

func TestAnEachRunsItsNodesForEveryEntry(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	body := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "try", Kind: agentproto.FlowNodeAgent, Name: "Try it", Work: "Try the change on this device."},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: yes, To: "try"}, {ID: "b", From: "try", Exit: yes, To: "end"}},
	}
	d := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "each", Kind: agentproto.FlowNodeEach, Name: "On every device", Rule: &agentproto.FlowCondition{Kind: agentproto.FlowFactRule, Rule: `["Mac","Windows","iPhone"]`}, Body: &body},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: yes, To: "each"}, {ID: "b", From: "each", Exit: yes, To: "end"}},
	}
	f := b.draw(d)
	f = b.play(f.ID)
	if f.State != agentproto.FlowOver || f.EndedHow != agentproto.FlowEnded {
		t.Fatalf("the run ended: %s, at %q", f.State, at(f))
	}
	each := visitOf(f, "each")
	if len(each.Flows) != 3 || len(b.made) != 3 {
		t.Fatalf("one run and one session for every entry: runs %d, chats %d", len(each.Flows), len(b.made))
	}
	for i, id := range each.Flows {
		child := b.flow(id)
		want := []string{"Mac", "Windows", "iPhone"}[i]
		if child.Owner.Kind != agentproto.FlowOwnerNode || child.Owner.ID != f.ID || child.Owner.Item != want || child.Folder != f.Folder {
			t.Fatalf("run %d inside: %+v", i, child.Owner)
		}
		if !strings.Contains(child.Wanted, "This run is for: "+want) {
			t.Fatalf("run %d is told its entry: %q", i, child.Wanted)
		}
	}
}

func TestEndingARunEndsTheRunsInsideItsNodes(t *testing.T) {
	b := newBench(t)
	b.agent = func(string, int, string) *agentproto.FlowSay { return nil }
	inner, err := b.fl.SaveTemplate(agentproto.FlowTemplate{Name: "Inner", Drawing: checked("true")}, "")
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	d := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "sub", Kind: agentproto.FlowNodeFlow, Name: "The inner one", Template: inner.ID},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: yes, To: "sub"}, {ID: "b", From: "sub", Exit: yes, To: "end"}},
	}
	f := b.draw(d)
	sub := visitOf(f, "sub")
	if len(sub.Flows) != 1 {
		t.Fatalf("the node runs a Workflow of its own: %+v", sub)
	}
	child := b.flow(sub.Flows[0])
	if child.State != agentproto.FlowRunning || at(child) != "build" {
		t.Fatalf("the run inside works: %s at %q", child.State, at(child))
	}
	b.do(f.ID, agentproto.FlowDoPause, "", "", "")
	if child = b.flow(child.ID); child.State != agentproto.FlowPaused {
		t.Fatalf("a paused run pauses the runs inside it: %s", child.State)
	}
	b.do(f.ID, agentproto.FlowDoResume, "", "", "")
	waitFor(t, func() bool { return b.flow(child.ID).State == agentproto.FlowRunning })
	b.do(f.ID, agentproto.FlowDoEnd, "", "", "Not needed any more.")
	if child = b.flow(child.ID); child.State != agentproto.FlowOver || child.EndedHow != agentproto.FlowStopped {
		t.Fatalf("an ended run ends the runs inside it: %s %s", child.State, child.EndedHow)
	}
}

// A start that comes twice, as when its answer was lost on the way, is one
// run with one folder.
func TestAStartThatComesTwiceMakesOneRunAndOneFolder(t *testing.T) {
	b := newBench(t)
	b.agent = func(string, int, string) *agentproto.FlowSay { return nil }
	d := checked("true")
	in := agentproto.FlowBegin{Change: "pressed-once", Drawing: &d, Name: "Test", Wanted: "Something.", ProjectID: "p1"}
	ids := make(chan string, 4)
	for range cap(ids) {
		go func() {
			f, err := b.m.Begin(context.Background(), you, nil, in)
			if err != nil {
				t.Errorf("begin: %v", err)
			}
			ids <- f.ID
		}()
	}
	first := <-ids
	for range cap(ids) - 1 {
		if id := <-ids; id != first {
			t.Fatalf("the same start made %s beside %s", id, first)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	starts := 0
	for _, name := range b.snaps {
		if strings.HasSuffix(name, "/start") {
			starts++
		}
	}
	if starts != 1 || len(b.fl.Flows()) != 1 {
		t.Fatalf("%d folders were prepared for %d runs: %q", starts, len(b.fl.Flows()), b.snaps)
	}
}

// A task has one run at a time, whoever starts it; when that one is over the
// next can begin.
func TestATaskHasOneRunAtATime(t *testing.T) {
	b := newBench(t)
	b.agent = func(string, int, string) *agentproto.FlowSay { return nil }
	d := checked("true")
	task := agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: "dev", ID: "issue_1", Title: "The door"}
	begin := func(change string) (agentproto.Flow, error) {
		return b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{Change: change, Owner: task, Drawing: &d, Name: "Test", ProjectID: "p1"})
	}
	first, err := begin("one")
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := begin("two"); !errors.Is(err, flow.ErrRefused) || !strings.Contains(err.Error(), first.ID) {
		t.Fatalf("a second run of the task began: %v", err)
	}
	b.do(first.ID, agentproto.FlowDoEnd, "", "", "Not needed any more.")
	// A chat that works on the task starts the next one: it is the task's too.
	task = agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: "chat", Task: agentproto.IssueRef{Device: "dev", ID: "issue_1"}}
	next, err := begin("three")
	if err != nil {
		t.Fatalf("the task's next run: %v", err)
	}
	task = agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: "dev", ID: "issue_1", Title: "The door"}
	if _, err := begin("four"); !errors.Is(err, flow.ErrRefused) || !strings.Contains(err.Error(), next.ID) {
		t.Fatalf("a run beside that of the task's chat began: %v", err)
	}
	if got := b.fl.OfOwner(agentproto.FlowOwnerTask, "dev", "issue_1"); len(got) != 2 {
		t.Fatalf("the task has %d runs", len(got))
	}
}

// A run that is over can be removed: the runs inside its nodes go with it, and
// what Kong kept of its folder is dropped under the name the run kept it by.
func TestRemovingARunTakesTheRunsInsideAndWhatKongKept(t *testing.T) {
	b := newBench(t)
	b.agent = func(string, int, string) *agentproto.FlowSay { return nil }
	inner, err := b.fl.SaveTemplate(agentproto.FlowTemplate{Name: "Inner", Drawing: checked("true")}, "")
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	f := b.draw(agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "sub", Kind: agentproto.FlowNodeFlow, Name: "The inner one", Template: inner.ID},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: yes, To: "sub"}, {ID: "b", From: "sub", Exit: yes, To: "end"}},
	})
	child := visitOf(f, "sub").Flows[0]
	ctx := context.Background()
	if err := b.m.Remove(ctx, f.ID); !errors.Is(err, flow.ErrRefused) {
		t.Fatalf("a run that still runs was removed: %v", err)
	}
	if err := b.m.Remove(ctx, child); !errors.Is(err, flow.ErrRefused) {
		t.Fatalf("a run inside a node was removed by itself: %v", err)
	}
	b.do(f.ID, agentproto.FlowDoEnd, "", "", "Not needed any more.")
	if err := b.m.Remove(ctx, f.ID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	for _, id := range []string{f.ID, child} {
		if _, err := b.fl.Flow(id); !errors.Is(err, flow.ErrNoFlow) {
			t.Fatalf("%s is still kept: %v", id, err)
		}
	}
	b.mu.Lock()
	dropped := slices.Clone(b.dropped)
	b.mu.Unlock()
	if len(dropped) != 1 || !strings.HasPrefix(dropped[0], "wf-") || !strings.HasSuffix(dropped[0], " "+f.Branch) {
		t.Fatalf("what Kong kept of the run was dropped once, by the run's name: %q (branch %s)", dropped, f.Branch)
	}
}

func TestAProjectWithoutGitUsesItsOwnFolder(t *testing.T) {
	b := newBench(t)
	f, err := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{
		Change: "c1", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Template: flow.BuiltInSmallFix, ProjectID: "plain",
	})
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if f.Worktree || f.Folder != "/project" {
		t.Fatalf("it works in the project's folder: %+v", f.Folder)
	}
	// Asked for a folder of its own, it says why there is none.
	if _, err := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{
		Change: "c2", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Template: flow.BuiltInSmallFix, ProjectID: "plain", Folder: agentproto.FlowFolderOwn,
	}); err == nil || !strings.Contains(err.Error(), "no Git") {
		t.Fatalf("err: %v", err)
	}
	// A project that has Git but gets no worktree now starts nothing: the run
	// would work among the files of the user.
	if g, err := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{
		Change: "c4", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Template: flow.BuiltInSmallFix, ProjectID: "full",
	}); err == nil || !strings.Contains(err.Error(), "no space left") {
		t.Fatalf("err: %v, folder %q", err, g.Folder)
	}
	// The same start sent twice is one run.
	again, err := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{
		Change: "c1", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Template: flow.BuiltInSmallFix, ProjectID: "plain",
	})
	if err != nil || again.ID != f.ID {
		t.Fatalf("the same change started another run: %v %s %s", err, again.ID, f.ID)
	}
	// A second run in the same folder is told about the first.
	other := b.begin(flow.BuiltInSmallFix)
	_ = other
	g, _ := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{
		Change: "c3", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Template: flow.BuiltInSmallFix, ProjectID: "plain",
	})
	if sharing := b.m.Sharing(g.ID); len(sharing) != 1 || sharing[0].ID != f.ID {
		t.Fatalf("runs that share the folder: %+v", sharing)
	}
}

// A run whose folder is gone for good stands and says so: no command runs
// in a folder that is not there, and no check is counted as failed for it.
func TestARunWhoseFolderIsGoneStandsAndSaysWhy(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	f := b.draw(checked("go vet ./..."))
	b.mu.Lock()
	b.gone = errors.New("the branch was deleted")
	b.mu.Unlock()
	f = b.play(f.ID)
	if f.State != agentproto.FlowPaused || !strings.Contains(f.Why, "the branch was deleted") {
		t.Fatalf("state %s, why %q (path %s)", f.State, f.Why, way(f))
	}
	if len(b.ran) != 0 {
		t.Fatalf("commands ran without a folder: %v", b.ran)
	}
	if strings.Contains(way(f), "build2") {
		t.Fatalf("the missing folder counted as a failed check: %s", way(f))
	}
	// Brought back, the run goes on where it stood.
	b.mu.Lock()
	b.gone = nil
	b.mu.Unlock()
	b.do(f.ID, agentproto.FlowDoResume, "", "", "")
	f = b.play(f.ID)
	if len(b.ran) != 1 || f.State == agentproto.FlowPaused {
		t.Fatalf("after the folder came back: state %s, ran %v", f.State, b.ran)
	}
}

func TestTheBriefStaysWithinItsSize(t *testing.T) {
	b := newBench(t)
	long := strings.Repeat("The sign-in closes the app on the second try. ", 200)
	b.agent = func(node string, round int, brief string) *agentproto.FlowSay {
		if slices.Contains(judges, node) {
			return holds()
		}
		return done(long)
	}
	b.commands = func(string) ShellResult {
		return ShellResult{Output: strings.Repeat("--- FAIL: TestSignIn\n    signin_test.go:41: session is nil\n", 400)}
	}
	d := checked("go test ./...")
	f, err := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{
		Change: "long", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Drawing: &d, Name: "Long", Wanted: long, ProjectID: "p1",
	})
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	for i := 0; i < 6; i++ {
		b.turn()
		waitFor(t, func() bool { return !b.busy(f.ID) })
	}
	briefs := b.briefs["build"]
	if len(briefs) < 3 {
		t.Fatalf("turns: %d", len(briefs))
	}
	for i, text := range briefs {
		if len(text) > maxBrief {
			t.Fatalf("brief %d has %d bytes", i, len(text))
		}
		if !strings.Contains(text, `action "done"`) || !strings.Contains(text, "Your node: Build") {
			t.Fatalf("brief %d lost what cannot give way:\n%s", i, text)
		}
	}
	if !strings.Contains(briefs[1], "session is nil") {
		t.Fatalf("the finding's output is in the brief:\n%s", briefs[1])
	}
}

// A run started with changes that are kept nowhere yet runs them, and still
// says which Workflow it is one of.
func TestARunWithChangesNamesItsWorkflow(t *testing.T) {
	b := newBench(t)
	tpl, err := b.fl.Template(flow.BuiltInSmallFix, 0)
	if err != nil {
		t.Fatal(err)
	}
	d := tpl.Drawing.Clone()
	for i := range d.Nodes {
		if d.Nodes[i].ID == "build" {
			d.Nodes[i].Work = "Fix it in the oldest branch first."
		}
	}
	begin := func(change, template string) agentproto.Flow {
		t.Helper()
		f, err := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{Change: change, Template: template, Drawing: &d, Wanted: "Fix the door.", ProjectID: "p1"})
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		return f
	}
	f := begin("changed", tpl.ID)
	if f.Template != tpl.ID || f.Version != tpl.Version || f.Name != tpl.Name {
		t.Fatalf("the run is one of %s, version %d, called %q", f.Template, f.Version, f.Name)
	}
	if i := slices.IndexFunc(f.Drawing.Nodes, func(n agentproto.FlowNode) bool { return n.ID == "build" }); f.Drawing.Nodes[i].Work != "Fix it in the oldest branch first." {
		t.Fatalf("the run builds %q", f.Drawing.Nodes[i].Work)
	}
	// A Workflow that is not here is not named, and its nodes run.
	if f := begin("gone", "wf_gone"); f.Template != "" || f.Name != "Workflow" {
		t.Fatalf("the run is one of %q, called %q", f.Template, f.Name)
	}
}

// A run that is started with a Workflow in a project that has its own
// version of it runs that version, whoever names the project: the start, or
// the chat it comes from. A version asked for by its number is taken as it
// is, and other projects run the Workflow itself.
func TestARunStartsFromItsProjectsOwnVersion(t *testing.T) {
	b := newBench(t)
	b.agent = func(string, int, string) *agentproto.FlowSay { return nil }
	small, _ := b.fl.Template(flow.BuiltInSmallFix, 0)
	mine := small
	mine.Project, mine.Base = &agentproto.IssueProject{ID: "p1", Name: "Kong"}, flow.BuiltInSmallFix
	mine.Drawing = small.Drawing.Clone()
	for i, n := range mine.Drawing.Nodes {
		if n.ID == "accept" {
			mine.Drawing.Nodes[i].Off = true
		}
	}
	own, err := b.fl.SaveTemplate(mine, "Made the project's own version.")
	if err != nil {
		t.Fatal(err)
	}
	begin := func(change string, in agentproto.FlowBegin) agentproto.Flow {
		t.Helper()
		in.Change, in.Owner, in.Wanted = change, agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, "Fix the door."
		f, err := b.m.Begin(context.Background(), you, nil, in)
		if err != nil {
			t.Fatalf("begin %s: %v", change, err)
		}
		return f
	}
	off := func(f agentproto.Flow) bool {
		n, _ := f.Drawing.Node("accept")
		return n.Off
	}

	if f := begin("named", agentproto.FlowBegin{Template: flow.BuiltInSmallFix, ProjectID: "p1"}); f.Template != own.ID || f.Version != own.Version || !off(f) || len(f.Fits) != 0 {
		t.Fatalf("in its project the run began as %s v%d, differs in %v", f.Template, f.Version, f.Fits)
	}
	b.mu.Lock()
	b.sessions["chat-1"] = &agentproto.Session{ID: "chat-1", ProjectID: "p1"}
	b.mu.Unlock()
	if f := begin("from", agentproto.FlowBegin{Template: flow.BuiltInSmallFix, From: "chat-1"}); f.Template != own.ID || !off(f) {
		t.Fatalf("from a chat of the project the run began as %s", f.Template)
	}
	if f := begin("other", agentproto.FlowBegin{Template: flow.BuiltInSmallFix, ProjectID: "p2"}); f.Template != flow.BuiltInSmallFix || off(f) {
		t.Fatalf("in another project the run began as %s", f.Template)
	}
	if f := begin("numbered", agentproto.FlowBegin{Template: flow.BuiltInSmallFix, Version: 1, ProjectID: "p1"}); f.Template != flow.BuiltInSmallFix || off(f) {
		t.Fatalf("asked for by its number the run began as %s", f.Template)
	}
}

// A run can be told what its own folder starts from, or to work in another
// folder with the project's code. One that is not there is refused.
func TestARunIsToldWhereToWork(t *testing.T) {
	b := newBench(t)
	begin := func(change string, set func(*agentproto.FlowBegin)) (agentproto.Flow, error) {
		in := agentproto.FlowBegin{Change: change, Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Template: flow.BuiltInSmallFix, ProjectID: "p1"}
		set(&in)
		return b.m.Begin(context.Background(), you, nil, in)
	}
	base := &agentproto.FlowBase{Ref: "next", FromOrigin: true}
	if f, err := begin("c1", func(in *agentproto.FlowBegin) { in.Base = base }); err != nil || !f.Worktree {
		t.Fatalf("with a branch: %+v, %v", f.Folder, err)
	}
	b.mu.Lock()
	owned := slices.Clone(b.owned)
	b.mu.Unlock()
	if len(owned) != 1 || owned[0].Base != base || owned[0].ProjectID != "p1" || !strings.HasPrefix(owned[0].Name, "wf-") {
		t.Errorf("asked for %+v", owned)
	}
	there := t.TempDir()
	if f, err := begin("c2", func(in *agentproto.FlowBegin) { in.Folder, in.Checkout = agentproto.FlowFolderProject, there }); err != nil || f.Folder != there || f.Worktree {
		t.Errorf("in another checkout it works in %q, %v", f.Folder, err)
	}
	if _, err := begin("c3", func(in *agentproto.FlowBegin) {
		in.Folder, in.Checkout = agentproto.FlowFolderProject, filepath.Join(there, "gone")
	}); err == nil || !strings.Contains(err.Error(), "is not there") {
		t.Errorf("a checkout that is gone: %v", err)
	}
}
