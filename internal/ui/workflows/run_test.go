//go:build !ios && !android

package workflows

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

const wanted = "The phone app closes after signing in"

// states are the nodes of the canvas with how they stand, as "node:state".
func (s *screen) states(nodes ...string) string {
	var out []string
	for _, id := range nodes {
		out = append(out, id+":"+s.state(id))
	}
	return strings.Join(out, " ")
}

// pressAnswer presses an answer on a node that asks.
func (s *screen) pressAnswer(id, exit string) {
	s.t.Helper()
	b := s.ctl.board
	n := b.node(id)
	answers := b.faceAnswers(n)
	i := slices.IndexFunc(answers, func(a answer) bool { return a.exit == exit })
	if i < 0 {
		s.t.Fatalf("%s does not offer %q: %+v", id, exit, answers)
	}
	box := b.answerBoxes(n, len(answers))[i]
	r := s.canvas()
	x, y := b.view.Screen(box.X+box.W/2, box.Y+box.H/2)
	s.ClickAt(ui.Point{X: r.X + x, Y: r.Y + y})
	s.settle()
}

// A run is followed on the canvas from the first question to its end, and
// the user answers on the nodes.
// The node a run is at stays whole in sight while the canvas loses room, as
// it does when a chat opens beside it. A view the user moved away from that
// node stays where they put it.
func TestTheNodeOfTheRunStaysInSightAsTheCanvasShrinks(t *testing.T) {
	a := newFakeApp()
	a.development("run-1", wanted, play().asking("agree"))
	s := showPage(t, a, 1280, 800)
	b := s.ctl.board
	asks := b.node("agree")
	if !b.inView(asks) {
		t.Fatal("the node that asks does not show at first")
	}
	at := b.view
	// The room goes step by step, as with a panel that slides in.
	for _, h := range []int{640, 520, 420} {
		s.resize(1280, h)
		s.Frame()
	}
	s.settle()
	if !b.inView(asks) || b.view.OY == at.OY {
		t.Fatalf("with less room the node that asks is cut: the view went from %v to %v", at.OY, b.view.OY)
	}
	s.shot("canvas-made-smaller")

	// The user looks at the end of the flow: more or less room moves nothing.
	b.view.Pan(-2000, 0)
	s.settle()
	if b.inView(asks) {
		t.Fatal("the node that asks still shows")
	}
	at = b.view
	for _, h := range []int{520, 400, 800} {
		s.resize(1280, h)
		s.settle()
	}
	if b.view.OX != at.OX || b.view.OY != at.OY {
		t.Errorf("the view the user chose moved from %v,%v to %v,%v", at.OX, at.OY, b.view.OX, b.view.OY)
	}
}

func TestARunIsFollowedOnTheCanvas(t *testing.T) {
	a := newFakeApp()
	sc := play("build").asking("agree", "accept", "merge")
	a.development("run-1", wanted, sc)
	s := showPage(t, a, 1280, 800)

	// What runs comes first in the list and is what the page shows.
	s.has(tx.FlowListWaiting(), wanted, tx.FlowRunAsksAt(tx.FlowWordYouAgree()), tx.FlowPause(), tx.FlowEnd())
	if got := s.states("plan", "agree", "build"); got != "plan:done agree:asking build:" {
		t.Fatalf("the run stands at %s", got)
	}
	s.shot("run-asks-plan")

	s.pressAnswer("agree", agentproto.FlowExitOK)
	if calls := a.takeCalls(); len(calls) != 1 || !strings.Contains(calls[0], `"do":"answer","node":"agree","exit":"ok"`) {
		t.Fatalf("the answer was sent as %v", calls)
	}
	if got := s.states("agree", "build"); got != "agree:done build:running" {
		t.Fatalf("after the yes the run stands at %s", got)
	}
	s.has(tx.FlowWordBuild())
	a.doing = map[string]string{"s-build": "正在改手机上的行距，然后跑一遍手机的测试"}
	s.shot("run-building")

	// The check fails once and sends the work back; the second round holds.
	sc.busy["build"] = false
	sc.hold = func(node string, round int) bool { return node == "build" && round == 2 }
	sc.fails = func(node string, cond, round int) string {
		if node == "check" && cond == 1 && round == 1 {
			return "--- FAIL: TestTokenIsReadAgain (0.02s)\n    session_test.go:41: token is empty after sign in"
		}
		return ""
	}
	a.moved("run-1")
	s.settle()
	if got := s.states("build", "check"); got != "build:running check:failed" {
		t.Fatalf("after the failed check the run stands at %s", got)
	}
	if n := s.ctl.board.node("build"); n.round != 2 {
		t.Errorf("build is in round %d", n.round)
	}
	s.has(tx.FlowRunAtRound(tx.FlowWordBuild(), 2))
	s.shot("run-sent-back")

	// The reviewer finds something, and the work goes back once more.
	sc.hold = func(node string, round int) bool { return node == "build" && round == 3 }
	sc.finds = func(node string, round int) *agentproto.FlowVerdict {
		if node == "review" && round == 1 {
			return &agentproto.FlowVerdict{Findings: []agentproto.FlowFinding{
				{Key: "f1", Text: "The screen closes when the token arrives late.", Where: "session.go:88"},
				{Key: "f2", Text: "No test covers a slow network."},
			}}
		}
		return nil
	}
	a.moved("run-1")
	s.settle()
	if got := s.states("build", "check", "review"); got != "build:running check:stale review:failed" {
		t.Fatalf("after the review the run stands at %s", got)
	}
	s.shot("run-review-found")

	// Then everything holds and the user is asked to accept.
	sc.hold = nil
	a.moved("run-1")
	s.settle()
	if got := s.states("review", "look", "join", "accept"); got != "review:done look:done join:done accept:asking" {
		t.Fatalf("before acceptance the run stands at %s", got)
	}
	s.has(tx.FlowRunAsksAt(tx.FlowWordYouAccept()))
	s.shot("run-asks-acceptance")

	// Merging cannot be undone, so it asks first even after the yes.
	s.pressAnswer("accept", agentproto.FlowExitOK)
	a.takeCalls()
	if got := s.states("accept", "merge"); got != "accept:done merge:asking" {
		t.Fatalf("before merging the run stands at %s", got)
	}
	s.shot("run-asks-before-merge")
	s.has(tx.FlowAsksReach(tx.FlowWordMerge()))
	s.press(tx.FlowYesReach(tx.FlowWordMerge()))
	if got := s.states("merge", "end"); got != "merge:done end:done" {
		t.Fatalf("at the end the run stands at %s", got)
	}
	s.has(tx.FlowListOver(), tx.FlowRunEnded())
	if s.offered(tx.FlowPause()) || s.offered(tx.FlowRemove()) {
		t.Error("a run that is over can be paused, or is removed with one press")
	}
	// The end shows what came of it: what was made, with its pictures, what
	// Kong knows for a fact, and what was done with it.
	s.has(leaveShown["build"].Short, tx.FlowWordMerge(), leaveShown["merge"].Short, tx.FlowFactsItems(3), tx.FlowOpenSession())
	s.shot("run-over")
	s.press(tx.FlowWholeText())
	s.has(tx.FlowWholeLess())
	a.takeCalls()
	s.choose(tx.FlowMore(), tx.FlowRemove())
	s.has(tx.FlowRemoveText())
}
