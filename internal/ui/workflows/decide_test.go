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
	"kong/internal/ui/live"
)

// inChat starts a run of one of Kong's Workflows from the sample chat.
func (a *fakeApp) inChat(id, template string, sc *script) { a.runFor(chatOwner, id, template, sc) }

func (a *fakeApp) runFor(owner agentproto.FlowOwner, id, template string, sc *script) {
	t, _ := a.homes[devRemote].template(template)
	a.homes[devRemote].start(id, agentproto.FlowStart{Owner: owner, Name: t.Name, Wanted: "Fix the crash", Template: t.ID, Version: t.Version,
		Drawing: t.Drawing.Clone(), Project: kongProject, Folder: "/work/kong-wf", Worktree: true, Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex}}, sc)
}

// overBox draws the line over the message box of the sample chat.
func overBox(t *testing.T, a *fakeApp, w int) *screen {
	t.Helper()
	return showOwner(t, a, w, 700, func(o *OwnerArgs) {
		o.Place, o.Owner, o.Fixed, o.Compact, o.Fold = chatPlace("b1"), chatOwner, live.Just(true), live.Just(true), true
	})
}

// understands has the computer's model read words by what they hold.
func (a *fakeApp) understands(words map[string]string) {
	a.means = func(in agentproto.FlowChoose) agentproto.FlowChosen {
		for word, key := range words {
			if strings.Contains(in.Text, word) {
				return agentproto.FlowChosen{Key: key}
			}
		}
		return agentproto.FlowChosen{}
	}
}

// A yes to the result says at once that it is merged too, and the other yes
// that it is not.
func TestOneYesTakesAndMergesTheWork(t *testing.T) {
	for _, both := range []bool{true, false} {
		a := newFakeApp()
		a.development("run-1", wanted, play().asking("accept", "merge"))
		s := showPage(t, a, 1280, 800)
		// What came of it is there at once: the sentence, the pictures, and
		// what Kong knows for a fact.
		s.has(tx.FlowAsksResult(), leaveShown["build"].Short, tx.FlowFactsChecks(2), tx.FlowFactsItems(3))
		word, want, end := tx.FlowYesAnd(tx.FlowWordMerge()), `"exit":"ok","covers":["merge"]`, "merge:done"
		if !both {
			word, want, end = tx.FlowYesOnly(tx.FlowWordMerge()), `"exit":"ok"}`, "merge:asking"
		}
		s.press(word)
		if got := s.sent(); !strings.Contains(got, want) {
			t.Errorf("%s sent %s", word, got)
		}
		if got := s.states("merge"); got != end {
			t.Errorf("after %s the run stands at %s", word, got)
		}
	}
}

// Pictures that are gone are left out, and a press shows them large.
func TestTheQuestionShowsThePictures(t *testing.T) {
	a := newFakeApp()
	a.hidden = map[string]bool{"/work/kong-wf/shots/home.png": true}
	a.development("run-1", wanted, play().asking("accept"))
	s := showPage(t, a, 1280, 800)
	if s.offered("home.png") {
		t.Error("a picture that is gone has a place")
	}
	s.press("retry.png")
	if want := []string{"1 of 3: /work/kong-wf/shots/retry.png"}; !slices.Equal(a.shows, want) {
		t.Errorf("the press opened %q, want %q", a.shows, want)
	}
}

// All of the plan opens in the question itself.
func TestTheWholePlanOpensInTheQuestion(t *testing.T) {
	a := newFakeApp()
	a.development("run-1", wanted, play().asking("agree"))
	whole := left["plan"]
	defer func() { left["plan"] = whole }()
	s := showPage(t, a, 1280, 800)
	s.hasNot(whole)
	s.press(tx.FlowWholePlan())
	s.has(whole)
	s.shot("ask-whole-plan")
	s.press(tx.FlowWholeLess())
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Errorf("reading the plan sent %v", calls)
	}
}

// However long a plan is, its answers stay in sight at the foot of the panel:
// in the real app a plan of four items had them below its edge.
func TestALongPlanKeepsItsAnswersInSight(t *testing.T) {
	shown := leaveShown["plan"]
	defer func() { leaveShown["plan"] = shown }()
	long := shown
	long.Items = nil
	for range 9 {
		long.Items = append(long.Items, agentproto.FlowItem{Text: "Tell `--due` apart from the words around it, and say so when it is no date", Proof: "`python3 -m unittest` has a case for each"})
	}
	leaveShown["plan"] = long
	a := newFakeApp()
	a.development("run-1", wanted, play().asking("agree"))
	s := showPage(t, a, 960, 660)
	s.shot("ask-long-plan")
	at := ui.Rect{}
	for _, n := range s.AccessAll() {
		if n.Role == ui.RoleButton && n.Name == tx.FlowYesPlan() {
			at = n.Bounds
		}
	}
	if at.W <= 0 || at.Y+at.H > 660 {
		t.Errorf("the yes stands at %+v", at)
	}
	for _, text := range s.Texts() {
		if strings.Contains(text, "`") {
			t.Errorf("a mark of code shows: %s", text)
		}
	}
}

// A model says what the words mean, and the question says what sending them
// does before they are sent.
func TestWordsUnderAQuestionAreRead(t *testing.T) {
	a := newFakeApp()
	a.understands(map[string]string{"spacing": "back:build", "whole idea": "back:plan", "fine": "yes:ok", "ship": "yes:ok+merge"})
	a.development("run-1", wanted, play().asking("accept", "merge"))
	s := showPage(t, a, 1280, 800)
	s.press(tx.FlowSayResult())

	// While the user writes nothing is asked, and once they stop it is.
	s.Type("The spa")
	s.settle()
	s.has(tx.FlowSaysReading())
	if len(a.chose) != 0 {
		t.Fatalf("the words were read while they were written: %+v", a.chose)
	}
	s.say("cing on the phone is too tight")
	s.has(tx.FlowSaysCheck(tx.FlowWordBuild()))
	if len(a.chose) != 1 || a.chose[0].For != agentproto.FlowChooseAnswer || !strings.Contains(a.chose[0].About, leaveShown["build"].Short) {
		t.Fatalf("the model was asked %+v", a.chose)
	}
	s.shot("say-read")

	// Other words can mean another step.
	s.Key(ui.Super, ui.KeyA)
	s.say("The whole idea is wrong")
	s.has(tx.FlowSaysCheck(tx.FlowWordPlan()))

	// Return right after the last letter: the words are read first, and then
	// they go by themselves.
	s.Key(ui.Super, ui.KeyA)
	s.Type("Only the spacing")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.sent(); got != `act {"flow":"run-1","do":"answer","node":"accept","exit":"no","text":"Only the spacing"}` {
		t.Fatalf("the words were sent as %s", got)
	}
	if got := s.states("accept"); got != "accept:asking" || s.ctl.board.node("build").round != 2 {
		t.Fatalf("after it the run stands at %s", got)
	}

	// Words that say yes are one, and what cannot be undone is said twice.
	s.press(tx.FlowSayResult())
	s.say("ship it")
	s.has(tx.FlowSaysYes(tx.FlowYesAnd(tx.FlowWordMerge())))
	s.Key(0, ui.KeyEnter)
	s.settle()
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("the first Return merged: %v", calls)
	}
	s.has(tx.FlowSaysAgain(tx.FlowYesAnd(tx.FlowWordMerge())))
	s.shot("say-again")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.sent(); !strings.Contains(got, `"exit":"ok","text":"ship it","covers":["merge"]`) {
		t.Fatalf("the second Return sent %s", got)
	}
}

// Without a model the words go back the drawn way, which the question says, and
// words nobody read are never a yes.
func TestWithoutAModelWordsAreNoYes(t *testing.T) {
	a := newFakeApp()
	a.development("run-1", wanted, play().asking("accept", "merge"))
	s := showPage(t, a, 1280, 800)
	s.press(tx.FlowSayResult())
	s.say("fine, ship it")
	s.has(tx.FlowSaysCheck(tx.FlowWordBuild()))

	// Before a node that reaches others there is a way back, or a yes that is
	// said by hand.
	s.Key(ui.Super, ui.KeyA)
	s.Key(0, ui.KeyBackspace)
	s.settle()
	s.press(tx.FlowYesOnly(tx.FlowWordMerge()))
	a.takeCalls()
	s.has(tx.FlowAsksReach(tx.FlowWordMerge()))
	s.press(tx.FlowSayResult())
	s.say("go")
	s.has(tx.FlowSaysCheck(tx.FlowWordBuild()))
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.sent(); !strings.Contains(got, `"do":"back"`) || !strings.Contains(got, `"node":"build"`) {
		t.Fatalf("before the merge the words were sent as %s", got)
	}
}

// The Workflow for reviewing code asks which findings are to be fixed: the
// ticked ones go to the node that fixes, and with none ticked it has no work.
func TestTheUserPicksWhatIsFixed(t *testing.T) {
	a := newFakeApp()
	sc := play("fix").asking("decide")
	sc.finds = func(node string, round int) *agentproto.FlowVerdict {
		if node != "read" && node != "verify" || round != 1 {
			return nil
		}
		return &agentproto.FlowVerdict{Findings: []agentproto.FlowFinding{
			{Key: "f1", Text: "A second sign-in while the first one runs writes the token twice.", Where: "internal/session/token.go:88"},
			{Key: "f2", Text: "The error of the read is dropped, and the page waits for ever.", Where: "internal/session/session.go:41"},
			{Key: "f3", Text: "No test covers a token that has run out.", Where: "internal/session/session_test.go:12", Unsure: true},
		}}
	}
	a.inChat("run-1", flow.BuiltInCodeReview, sc)
	s := overBox(t, a, 760)
	b := s.ctl.parts["run-1"]
	if b == nil || !b.asks || b.ask.Kind != agentproto.FlowDecideOpen {
		t.Fatalf("the run does not ask what to do with what was found: %+v", b)
	}
	s.shot("review-decide")
	fix := (&pen{ctl: s.ctl, tx: tx}).answerLabel(b, b.ask.Answers[0])
	s.tickOff("A second sign-in while the first one runs writes the token twice.")
	s.has(tx.FlowFindingUnsure("No test covers a token that has run out."), tx.FlowHintOpen()) // nobody proved it: it is not ticked by itself
	s.shot("review-decide-one")
	a.takeCalls()
	s.press(fix)
	if got := s.sent(); !strings.Contains(got, `"pick":["f2"]`) {
		t.Fatalf("%s sent %s", fix, got)
	}
}

// What the user does not want fixed now can become a task of its own: one
// finding, or all without a tick. The run leaves those alone, and each says
// which task it is.
func TestFindingsBecomeTasks(t *testing.T) {
	a := newFakeApp()
	sc := play("fix").asking("decide")
	sc.finds = func(node string, round int) *agentproto.FlowVerdict {
		if node != "read" && node != "verify" || round != 1 {
			return nil
		}
		return &agentproto.FlowVerdict{Findings: []agentproto.FlowFinding{
			{Key: "f1", Text: "退出登录后，旧的登录状态还留着。", Where: "internal/session/token.go:88"},
			{Key: "f2", Text: "网络断开时一直转圈，没有提示。", Where: "internal/session/session.go:41"},
			{Key: "f3", Text: "列表很长时滚动会卡。", Where: "internal/session/list.go:12"},
		}}
	}
	a.inChat("run-1", flow.BuiltInCodeReview, sc)
	s := overBox(t, a, 760)
	s.shot("review-file")
	a.takeCalls()
	s.press(tx.FlowFile())
	if got := s.sent(); !strings.Contains(got, `"key":"f1"`) || !strings.Contains(got, `"home":"dev"`) || strings.Contains(got, `"key":"f2"`) {
		t.Fatalf("one finding was sent as %s", got)
	}
	s.has("T-13 · dev-remote")
	s.press("T-13 · dev-remote")
	if len(a.opened) != 1 || a.opened[0] != devRemote+":task:task-13" {
		t.Errorf("its task opened as %v", a.opened)
	}
	s.hasNot(tx.FlowFileUnticked(1))
	s.tickOff("列表很长时滚动会卡。")
	s.shot("review-file-one")
	a.takeCalls()
	s.press(tx.FlowFileUnticked(1))
	if got := s.sent(); !strings.Contains(got, `"key":"f3"`) || strings.Contains(got, `"key":"f2"`) {
		t.Fatalf("those without a tick were sent as %s", got)
	}
	s.has("T-14 · dev-remote")
	p := showPhone(t, a)
	p.ctl.ShowRun("run-1")
	p.settle()
	p.shot("phone-review-file")
	p.has("T-13 · dev-remote")
	b := s.ctl.parts["run-1"]
	fix := (&pen{ctl: s.ctl, tx: tx}).answerLabel(b, b.ask.Answers[0])
	s.press(fix)
	if got := s.sent(); !strings.Contains(got, `"pick":["f2"]`) {
		t.Fatalf("%s sent %s", fix, got)
	}
}

// What the reviewers left for the user stands with what the run made, and can
// become tasks once the run is over.
func TestRemarksStandWithTheResult(t *testing.T) {
	a := newFakeApp()
	sc := play()
	sc.finds = func(node string, round int) *agentproto.FlowVerdict {
		if node != "review" {
			return nil
		}
		v := &agentproto.FlowVerdict{Holds: true}
		for i, words := range []string{"按钮上的字可以再短一点。", "导出的文件名可以带上日期。", "空列表时可以把按钮藏起来。", "提示可以晚一点消失。"} {
			v.Findings = append(v.Findings, agentproto.FlowFinding{Key: fmt.Sprint("r", i+1), Text: words, Remark: true})
		}
		return v
	}
	a.runFor(taskOwner, "run-1", flow.BuiltInDevelopment, sc)
	s := showOwner(t, a, 1000, 1000, nil)
	s.has(tx.FlowRemarks(4), "按钮上的字可以再短一点。")
	s.hasNot("提示可以晚一点消失。")
	s.has(tx.FlowFileAll(4))
	s.shot("task-remarks")
	s.press(tx.FlowRemarksMore(1))
	a.takeCalls()
	s.press(tx.FlowFileAll(4))
	if got := s.sent(); strings.Count(got, `"key":"r`) != 4 || strings.Contains(got, `"home"`) {
		t.Fatalf("all remarks were sent as %s", got) // they go where the run's own task is
	}
	s.has("T-13 · dev-remote", "T-16 · dev-remote")
	s.hasNot(tx.FlowFileAll(4))
	s.shot("task-remarks-filed")
}

// A review that the user ends with findings open says so, and offers a task for
// each of them. It does not call them settled.
func TestAReviewThatIsEndedSaysWhatWasLeftOpen(t *testing.T) {
	a := newFakeApp()
	sc := play("fix").asking("decide")
	const wrong = "Marking an item done can hit another one than the list showed."
	sc.finds = func(node string, round int) *agentproto.FlowVerdict {
		switch node {
		case "read":
			return &agentproto.FlowVerdict{Findings: []agentproto.FlowFinding{{Key: "f1", Text: wrong}, {Key: "f0", Text: "Dates may be cut off."}}}
		case "verify":
			return &agentproto.FlowVerdict{Findings: []agentproto.FlowFinding{{Key: "f1", Text: wrong, Where: "todo.py:61"}}}
		}
		return nil
	}
	a.inChat("run-1", flow.BuiltInCodeReview, sc)
	s := showPage(t, a, 960, 690)
	s.ctl.ShowRun("run-1")
	s.settle()
	fix, enough := tx.FlowExitFixThese(), tx.FlowExitThatIsAll()
	s.has(fix, enough, wrong)
	s.shot("review-asks-narrow")
	s.press(enough)
	s.has(tx.FlowLeftOpen(1), wrong, tx.FlowFactsSettledSome(1))
	s.hasNot(tx.FlowFactsSettled(2))
	s.shot("review-ended")
	a.takeCalls()
	s.press(tx.FlowFile())
	if got := s.sent(); !strings.Contains(got, `"key":"f1"`) {
		t.Fatalf("what was left open was sent as %s", got)
	}
	s.shot("review-ended-filed")
	p := showPhone(t, a)
	p.ctl.ShowRun("run-1")
	p.settle()
	p.has(tx.FlowLeftOpen(1))
	p.shot("phone-review-ended")
}

// tickOff takes the tick off a finding.
func (s *screen) tickOff(words string) {
	s.t.Helper()
	for _, n := range s.AccessAll() {
		if n.Role == ui.RoleCheckBox && n.Name == words && n.Bounds.W > 0 {
			if !n.Checked {
				s.t.Fatalf("%q has no tick", words)
			}
			s.ClickAt(ui.Point{X: n.Bounds.X + 20, Y: n.Bounds.Y + n.Bounds.H/2})
			s.settle()
			return
		}
	}
	s.t.Fatalf("no finding %q, texts=%q", words, s.Texts())
}

// What a run made shows at the task it was for, and on a phone before the
// nodes. A run the user stopped made nothing.
func TestWhatARunMadeShowsWhereItIsLookedFor(t *testing.T) {
	a := newFakeApp()
	a.runFor(taskOwner, "run-1", flow.BuiltInSmallFix, play())
	s := showOwner(t, a, 1000, 900, nil)
	s.has(tx.FlowHandOver(), leaveShown["build"].Short, leaveShown["merge"].Short, tx.FlowOpenSession())
	s.shot("task-made")
	a.takeCalls()
	s.press(tx.FlowOpenSession())
	if len(a.opened) != 1 {
		t.Fatalf("the session that made it opened as %v", a.opened)
	}

	p := showPhone(t, a)
	p.ctl.ShowRun("run-1")
	p.settle()
	p.has(leaveShown["build"].Short, leaveShown["merge"].Short)
	p.shot("phone-made")

	b := newFakeApp()
	b.runFor(taskOwner, "run-1", flow.BuiltInSmallFix, play().asking("accept"))
	b.homes[devRemote].must("run-1", byYou, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordEnd, End: &agentproto.FlowEnd{How: agentproto.FlowStopped}}}, nil)
	s = showOwner(t, b, 1000, 900, nil)
	s.has(tx.FlowRunStopped())
	s.hasNot(leaveShown["build"].Short)
}
