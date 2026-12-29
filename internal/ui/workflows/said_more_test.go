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

// A rule is its words: with a model its code is written once they are left, and
// what it would have decided stands under them. The code stays folded.
func TestARuleWritesItselfFromItsWords(t *testing.T) {
	a := newModelApp()
	s := showOwn(t, a, flow.BuiltInReport, 1280, 1000)
	s.press(tx.FlowAddNode())
	s.press(tx.FlowKindBranch())
	node := func() agentproto.FlowNode { return s.ctl.board.node("branch-1").FlowNode }
	s.hasNot(tx.FlowWriteCode(), tx.FlowTry())
	a.takeCalls()

	rule := `files.every(f => f.startsWith("docs/"))`
	a.written = agentproto.FlowWritten{Rule: rule}
	for i := range 6 {
		a.tried.Cases = append(a.tried.Cases, agentproto.FlowTriedCase{Name: "Report of week " + string(rune('1'+i)), Round: 1, Gives: "true"})
	}
	s.write(tx.FlowPanelRule(), "Only the docs changed")
	a.holds = true
	s.press(tx.FlowPanelRule())
	s.pressNode("collect") // the field is left
	if len(a.held) == 0 {
		t.Fatal("leaving the words had nothing written")
	}
	s.letGo()
	s.pressNode("branch-1")
	if got := node().Rule; got.Words != "Only the docs changed" || got.Rule != rule {
		t.Fatalf("the rule is %+v", got)
	}
	calls := strings.Join(a.takeCalls(), "\n")
	if strings.Count(calls, "write {") != 1 || strings.Count(calls, "try {") != 1 {
		t.Fatalf("one writing and one trial expected, got %s", calls)
	}
	s.has(tx.FlowTried(), "Report of week 4", tx.FlowTriedMore(2), tx.FlowWriteAgain())
	s.hasNot("Report of week 5", rule)
	s.shot("rule-said")
	s.press(tx.FlowTriedMore(2))
	s.has("Report of week 6")

	// What the rule took the words for stands there too, without earlier runs.
	again := func(picks *agentproto.FlowPicks) {
		a.tried = agentproto.FlowTried{Picks: picks}
		s.press(tx.FlowWriteAgain())
		s.press(tx.FlowTry())
	}
	again(&agentproto.FlowPicks{Project: "Kong", Files: 171, Places: []string{"internal/transport/", "internal/kongrpc/"}, More: true})
	s.has(tx.FlowPicks(171, "Kong", "internal/transport"+tx.FlowPicksBetween()+"internal/kongrpc …"))
	s.shot("rule-picks")
	again(&agentproto.FlowPicks{Project: "Kong"})
	s.has(tx.FlowPicksNone("Kong"))
	s.shot("rule-picks-none")
}

// While the caret is still behind the words of a rule, a button under them sends
// them, and so does Return, as in every field that takes a sentence.
func TestTheWordsOfARuleAreSentAtAPress(t *testing.T) {
	for _, press := range []bool{true, false} {
		a := newModelApp()
		s := showOwn(t, a, flow.BuiltInReport, 1280, 1000)
		s.press(tx.FlowAddNode())
		s.press(tx.FlowKindBranch())
		a.takeCalls()
		a.written = agentproto.FlowWritten{Rule: `files.length > 0`}
		s.press(tx.FlowPanelRule())
		s.Type("Something changed")
		s.settle()
		if calls := a.takeCalls(); len(calls) != 0 {
			t.Fatalf("the words were sent while they are written: %q", calls)
		}
		if s.shot("rule-typed"); press {
			s.press(tx.FlowWriteCode())
		} else {
			s.Key(0, ui.KeyEnter)
			s.settle()
		}
		if got := s.ctl.board.node("branch-1").Rule; got.Words != "Something changed" || got.Rule != a.written.Rule {
			t.Fatalf("by the button %v: the rule is %+v", press, got)
		}
		if calls := strings.Join(a.takeCalls(), "\n"); strings.Count(calls, "write {") != 1 {
			t.Fatalf("by the button %v: one writing expected, got %s", press, calls)
		}
	}
}

// In a small window the line about a change is read whole beside an open panel,
// and the strip keeps the name of a Workflow that has something to be put right.
func TestASmallWindowSaysItAll(t *testing.T) {
	a := newModelApp()
	s := showOwn(t, a, flow.BuiltInReport, 1190, 820)
	s.pressNode("collect")
	n := s.ctl.board.node("collect").FlowNode.Clone()
	n.Work, n.Reaches = "Post it.", true
	said := "Collect now posts what it found only when the notes changed; otherwise it goes on without a word."
	a.answers(t, said, changed(n))
	s.tell(tx.FlowSayNode(), "only when the notes changed")
	s.has(said)
	s.shot("said-small")
	lines := false
	for _, it := range s.AccessAll() {
		lines = lines || it.Name == said && it.Bounds.H > 42
	}
	if !lines {
		t.Fatal("the line about the change is cut")
	}

	if s.field(tx.FlowAboutField()) == "" {
		t.Fatal("the strip does not say what the Workflow is for")
	}
	s.press(tx.FlowAddNode())
	s.press(tx.FlowKindBranch())
	if len(s.ctl.board.marks) == 0 {
		t.Fatal("a branch without a rule adds up")
	}
	for _, it := range s.AccessAll() {
		if it.Name == tx.FlowAboutField() {
			t.Fatal("what the Workflow is for takes the room of its name")
		}
	}
	s.has(tx.FlowMend(), tx.FlowMarksCount(len(s.ctl.board.marks)))
	s.shot("marks-small")
}

// What no rule can tell is said under the words, no old code stays under them,
// and a press puts a node in its place that can.
func TestWhatNoRuleCanTellGoesToAReview(t *testing.T) {
	a := newModelApp()
	s := showOwn(t, a, flow.BuiltInReport, 1280, 1000)
	s.press(tx.FlowAddNode())
	s.press(tx.FlowKindBranch())
	node := func() agentproto.FlowNode { return s.ctl.board.node("branch-1").FlowNode }
	say := func(words string, out agentproto.FlowWritten) {
		a.written = out
		if s.ctl.board.sel != "branch-1" {
			s.pressNode("branch-1")
		}
		s.write(tx.FlowPanelRule(), words)
		s.pressNode("collect") // the field is left
		s.pressNode("branch-1")
	}
	say("Only the docs changed", agentproto.FlowWritten{Rule: `files.every(f => f.startsWith("docs/"))`})
	why := "Whether the text is good is a judgement. A review can make it."
	say("The text is good", agentproto.FlowWritten{Cannot: why})
	if got := node().Rule; got.Words != "The text is good" || got.Rule != "" || !strings.Contains(marked(s.ctl.board, "branch-1"), agentproto.FlowMarkNoRule) {
		t.Fatalf("the rule is %+v, marks %q", got, marked(s.ctl.board, "branch-1"))
	}
	s.has(why, tx.FlowCannotChange())
	s.hasNot(tx.FlowTry(), tx.FlowWriteAgain())
	s.shot("rule-cannot")

	a.draws = func(in agentproto.FlowDraw) (agentproto.FlowDrawn, error) {
		old, _ := in.Drawing.Node(in.Node)
		n := agentproto.FlowNode{ID: "review-1", Kind: agentproto.FlowNodeReview, Name: "Good text?", Work: "Judge whether the text is good.", X: old.X, Y: old.Y}
		ops := []agentproto.FlowOp{{Op: agentproto.FlowOpRemove, ID: in.Node}, {Op: agentproto.FlowOpAdd, Node: &n}}
		d, err := flow.Edit(in.Drawing, ops)
		return agentproto.FlowDrawn{Ops: ops, Drawing: d, Say: "A review judges the text now."}, err
	}
	s.press(tx.FlowCannotChange())
	s.settle()
	if in := s.drew(); in.For != agentproto.FlowDrawJudge || in.Node != "branch-1" || in.Words != "The text is good" {
		t.Fatalf("the model was asked %+v", in)
	}
	if b := s.ctl.board; b.node("branch-1") != nil || b.node("review-1") == nil || b.sel != "review-1" {
		t.Fatalf("the panel shows %q", b.sel)
	}
	s.has("A review judges the text now.", "Judge whether the text is good.")
	s.shot("rule-judged")

	// Other words are not what could not be told.
	s.press(tx.FlowAddNode())
	s.press(tx.FlowKindBranch())
	say("The text is good", agentproto.FlowWritten{Cannot: why})
	s.has(why)
	say("Only the docs changed", agentproto.FlowWritten{Rule: `files.length > 0`})
	s.hasNot(why, tx.FlowCannotChange())
}

// Words that go on while the code is written have it written once more.
func TestTheWordsOfARuleMayGoOn(t *testing.T) {
	a := newModelApp()
	s := showOwn(t, a, flow.BuiltInReport, 1280, 1000)
	s.press(tx.FlowAddNode())
	s.press(tx.FlowKindBranch())
	a.takeCalls()
	a.written = agentproto.FlowWritten{Rule: "true"}
	a.holds = true
	b := s.ctl.board
	words := func(text string) {
		s.ctl.setNode(b, tx, "branch-1", changedWords, func(n *agentproto.FlowNode) {
			n.Rule = &agentproto.FlowCondition{Kind: agentproto.FlowFactRule, Words: text}
		})
	}
	words("Only the docs changed")
	s.ctl.writeCode(b, tx, "branch-1", placeRule)
	words("Only the docs or the tests changed")
	s.letGo()
	calls := slices.DeleteFunc(a.takeCalls(), func(c string) bool { return !strings.HasPrefix(c, "write ") })
	if len(calls) != 2 || !strings.Contains(calls[1], "or the tests") {
		t.Fatalf("the code was written from %v", calls)
	}
}

// A node of the user's own is said in one sentence: its name, fields, script,
// and exits are written, and a second sentence changes them.
func TestANodeOfTheUsersOwnIsSaid(t *testing.T) {
	a := newModelApp()
	s := showOwn(t, a, flow.BuiltInReport, 1280, 1400)
	st := func() *ownState { return &s.ctl.own }
	kind := agentproto.FlowKind{
		Name: "Post to the team", About: "One message to a channel", Mark: "bell",
		Fields: []agentproto.FlowField{{ID: "channel", Label: "Channel", Kind: agentproto.FlowFieldChoice, Options: []string{"general", "builds"}, Default: "general"}},
		Exits:  []agentproto.FlowExit{{ID: "quiet", Name: "Nothing to say"}},
		Script: agentproto.FlowScript{Code: "await kong.fetch(url)", Grants: agentproto.FlowGrants{Addresses: []string{"hooks.example.com"}}},
	}
	a.written = agentproto.FlowWritten{Kind: &kind}
	a.takeCalls()

	// What was said in the menu of kinds is written at once.
	s.press(tx.FlowAddNode())
	s.Type("post a message to our team channel")
	a.holds = true
	s.press(tx.FlowOwnMake())
	s.has(tx.FlowOwnTitle(), tx.FlowOwnWriting())
	s.hasNot(tx.FlowOwnFields())
	s.shot("own-said-busy")
	s.letGo()
	if got := s.call("write"); !strings.Contains(got, `"words":"post a message to our team channel"`) || strings.Contains(got, `"own"`) {
		t.Fatalf("the model was asked %s", got)
	}
	if st().name != kind.Name || st().about != kind.About || st().mark != "bell" || len(st().fields) != 1 {
		t.Fatalf("the sheet has %q %q %q and %d fields", st().name, st().about, st().mark, len(st().fields))
	}
	s.has("Post to the team", tx.FlowOwnDetails())
	s.hasNot("await kong.fetch(url)")
	s.shot("own-said")
	s.press(tx.FlowOwnDetails())
	s.has("hooks.example.com", tx.FlowOwnFields(), tx.FlowPanelExits())
	s.shot("own-said-details")

	// A second sentence changes what there is.
	kind.Name = "Post to two channels"
	s.lastField(tx.FlowOwnSayMore(), "to two channels at once")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.call("write"); !strings.Contains(got, `"words":"to two channels at once"`) || !strings.Contains(got, `"own":{`) || !strings.Contains(got, `"id":"channel"`) {
		t.Fatalf("the model was asked %s", got)
	}
	if n := st().b.node(draftNode); st().name != "Post to two channels" || n.Script.Words != "post a message to our team channel\nto two channels at once" {
		t.Fatalf("the sheet has %q, told %q", st().name, n.Script.Words)
	}

	// What nothing came of stands in the field again, with why.
	a.refuse = errors.New("the model is busy")
	s.lastField(tx.FlowOwnSayMore(), "and to a third")
	s.Key(0, ui.KeyEnter)
	s.settle()
	s.has("the model is busy")
	if st().said.text != "and to a third" || st().name != "Post to two channels" {
		t.Fatalf("the field holds %q, the sheet %q", st().said.text, st().name)
	}
	a.refuse = nil
	a.takeCalls()
	s.press(tx.FlowOwnKeep())
	if got := s.kind(); got.Name != "Post to two channels" || got.Mark != "bell" || len(got.Fields) != 1 || len(got.Exits) != 1 || got.Script.Code == "" {
		t.Fatalf("the computer keeps %+v", got)
	}
}

// A sheet that is shut while the model writes stays shut.
func TestAShutSheetIsNotFilled(t *testing.T) {
	a := newModelApp()
	s := showOwn(t, a, flow.BuiltInReport, 1280, 1000)
	a.written = agentproto.FlowWritten{Kind: &agentproto.FlowKind{Name: "Late", Script: agentproto.FlowScript{Code: "return 1"}}}
	s.press(tx.FlowAddNode())
	s.Type("anything")
	a.holds = true
	s.press(tx.FlowOwnMake())
	s.ctl.shutOwn()
	s.settle()
	s.letGo()
	if s.ctl.own.open || s.ctl.own.name != "" {
		t.Fatalf("the sheet is %+v", s.ctl.own)
	}
}

// A run that stands says why, and hands that to the agent in the chat. The words
// wait in the message box for the user to send.
func TestAPausedRunGoesToTheAgent(t *testing.T) {
	a := newModelApp()
	a.runFor(taskOwner, "run-1", flow.BuiltInDevelopment, play("build"))
	a.homes[devRemote].must("run-1", byKong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordPause, Pause: &agentproto.FlowPause{Why: "The folder of this run is gone."}}}, nil)
	s := showPage(t, a, 1280, 900)
	s.has("The folder of this run is gone.", tx.FlowPausedHand())
	s.shot("paused-hand")
	s.press(tx.FlowPausedHand())
	if a.beside.wrote != tx.FlowPausedAsk("The folder of this run is gone.") {
		t.Fatalf("the message box holds %q", a.beside.wrote)
	}
}

// What lies ahead of a run changes at a sentence too, for this run alone.
func TestARunChangesAheadAsItIsSaid(t *testing.T) {
	a := newModelApp()
	a.runFor(taskOwner, "run-1", flow.BuiltInDevelopment, play("build"))
	s := showPage(t, a, 1280, 900)
	s.pressNode("plan")
	s.hasNot(tx.FlowSayNode()) // the run was there already
	n := s.ctl.board.node("review").FlowNode.Clone()
	n.Work = "Judge the change with care."
	a.answers(t, "Review looks with more care.", changed(n))
	a.takeCalls()
	s.pressNode("review")
	s.shot("run-say")
	s.tell(tx.FlowSayNode(), "look with more care")
	if in := s.drew(); in.For != agentproto.FlowDrawChange || in.Node != "review" || !slices.Contains(in.Passed, "plan") || slices.Contains(in.Passed, "review") {
		t.Fatalf("the model was asked %+v", in)
	}
	if got := s.sent(); !strings.Contains(got, `"do":"change"`) || !strings.Contains(got, "Judge the change with care.") || !strings.Contains(got, `"text":"Review looks with more care."`) {
		t.Fatalf("the run was sent %s", got)
	}
}

// A run is kept as a Workflow for all work like it, under a name that says what
// it is for. Without an answer it is kept as it went.
func TestAKeptRunIsMadeForAllWorkLikeIt(t *testing.T) {
	a := newModelApp()
	a.runFor(taskOwner, "run-1", flow.BuiltInDevelopment, play("build"))
	s := showPage(t, a, 1280, 900)
	a.draws = func(in agentproto.FlowDraw) (agentproto.FlowDrawn, error) {
		out := agentproto.FlowDrawn{Drawing: in.Drawing.Clone(), Name: "Fix a crash", About: "Find the cause, fix it, prove it.", Say: "Kept."}
		for i := range out.Drawing.Nodes {
			if out.Drawing.Nodes[i].ID == "build" {
				out.Drawing.Nodes[i].Work = "Fix the cause."
			}
		}
		return out, nil
	}
	e, run := s.ctl.board.entry, s.ctl.board.run
	a.holds = true
	s.ctl.keepRun(tx, e, run, "Fix the crash")
	s.settle()
	s.has(tx.FlowKeeping())
	s.shot("keep-run")
	s.letGo()
	if in := s.drew(); in.For != agentproto.FlowDrawKeep || len(in.Passed) != 0 {
		t.Fatalf("the model was asked %+v", in)
	}
	own := s.own()
	if n, _ := own.Drawing.Node("build"); own.Name != "Fix a crash" || own.About == "" || n.Work != "Fix the cause." {
		t.Fatalf("the computer keeps %q (%q), Build is told %q", own.Name, own.About, n.Work)
	}

	a.homes[devRemote].own = nil
	a.draws = nil
	s.ctl.ShowRun("run-1")
	s.settle()
	s.ctl.keepRun(tx, e, run, "Fix the crash")
	s.settle()
	if own := s.own(); own.Name != tx.FlowCopyName("Fix the crash") {
		t.Fatalf("without an answer the computer keeps %q", own.Name)
	}
}

// On a phone the whole Workflow and each of its nodes take a sentence.
func TestSentencesOnThePhone(t *testing.T) {
	a := newModelApp()
	own := a.ofYours(flow.BuiltInDevelopment)
	s := showPhone(t, a)
	s.ctl.ShowWorkflow(devRemote, own.ID)
	s.settle()
	n := s.ctl.board.node("build").FlowNode.Clone()
	n.Work = "Write the tests, then the code."
	a.answers(t, "Build writes the tests first.", changed(n))
	s.shot("phone-say")
	s.write(tx.FlowTalkChange(), "tests first")
	s.pressLast(tx.AgentSend())
	if in := s.drew(); in.For != agentproto.FlowDrawChange || in.Node != "" || in.Words != "tests first" {
		t.Fatalf("the model was asked %+v", in)
	}
	s.has("Build writes the tests first.")
	s.shot("phone-said")
	s.press(tx.FlowWordBuild())
	s.has(tx.FlowSayNode())
	s.shot("phone-node-say")
}
