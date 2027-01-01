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

// newModelApp is an app whose computers have a model.
func newModelApp() *fakeApp {
	a := newFakeApp()
	a.means = func(agentproto.FlowChoose) agentproto.FlowChosen { return agentproto.FlowChosen{} }
	return a
}

// answers has the computer's model answer the next sentences about a drawing
// with changes, as the engine lays them out: its say, and the ops it writes.
func (a *fakeApp) answers(t *testing.T, say string, ops ...agentproto.FlowOp) {
	t.Helper()
	a.draws = func(in agentproto.FlowDraw) (agentproto.FlowDrawn, error) {
		if len(ops) == 0 {
			return agentproto.FlowDrawn{Say: say}, nil
		}
		next, err := flow.Edit(in.Drawing, flow.NameOps(in.Drawing, ops))
		if err != nil {
			t.Errorf("the change does not fit the drawing: %v", err)
		}
		return agentproto.FlowDrawn{Ops: flow.NameOps(in.Drawing, ops), Drawing: next, Say: say}, nil
	}
}

// letGo has the computer answer what it was asked while it held its answers.
func (s *screen) letGo() {
	s.t.Helper()
	held := s.app.held
	if s.app.holds, s.app.held = false, nil; len(held) == 0 {
		s.t.Fatal("the computer was asked nothing")
	}
	for _, fn := range held {
		fn()
	}
	s.settle()
}

// tell writes a sentence into a field and sends it with Return.
func (s *screen) tell(field, words string) {
	s.t.Helper()
	s.write(field, words)
	s.Key(0, ui.KeyEnter)
	s.settle()
}

// drew is the one sentence the model was given last.
func (s *screen) drew() agentproto.FlowDraw {
	s.t.Helper()
	if len(s.app.drew) != 1 {
		s.t.Fatalf("one sentence expected, the model was given %d", len(s.app.drew))
	}
	in := s.app.drew[0]
	s.app.drew = nil
	return in
}

func changed(n agentproto.FlowNode) agentproto.FlowOp {
	return agentproto.FlowOp{Op: agentproto.FlowOpSet, ID: n.ID, Node: &n}
}

// A node changes as the user says it at the foot of its panel. The canvas marks
// it, a line says what is otherwise, and one press takes that back.
func TestANodeChangesAsItIsSaid(t *testing.T) {
	a := newModelApp()
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 900)
	s.pressNode("build")
	n := s.ctl.board.node("build").FlowNode.Clone()
	n.Work = "Write the tests, then the code."
	a.answers(t, "Build writes the tests first.", changed(n))
	s.settle()

	a.holds = true
	s.tell(tx.FlowSayNode(), "write the tests first")
	s.has(tx.FlowSaying("write the tests first"))
	s.shot("said-busy")
	if s.ctl.board.node("build").Work == n.Work {
		t.Fatal("the node changed before the model answered")
	}
	s.letGo()
	in := s.drew()
	if in.For != agentproto.FlowDrawChange || in.Node != "build" || in.Words != "write the tests first" || !in.Keeps || !in.Everywhere || in.Name == "" || len(in.Drawing.Nodes) == 0 {
		t.Fatalf("the model was asked %+v", in)
	}
	if got := s.ctl.board.node("build").Work; got != n.Work {
		t.Fatalf("the node is told %q", got)
	}
	s.has("Build writes the tests first.")
	if got := s.field(tx.FlowSayNode()); got != "" {
		t.Fatalf("the sentence still stands in the field: %q", got)
	}
	if got := s.own().Drawing; !slices.ContainsFunc(got.Nodes, func(o agentproto.FlowNode) bool { return o.ID == "build" && o.Work == n.Work }) {
		t.Fatalf("the computer does not keep the change: %+v", got)
	}
	s.shot("said-done")
	s.press(tx.FlowUndo())
	if got := s.ctl.board.node("build").Work; got == n.Work {
		t.Fatal("taking it back left the change")
	}
	s.hasNot("Build writes the tests first.")
}

// A sentence is formatted while it is written, at a node and under a question,
// and goes as it was typed.
func TestASentenceIsFormattedAsItIsWritten(t *testing.T) {
	const words = "Write the **tests** first, then `go vet`:\n- one for each case\n- [ ] ask Sam"
	list := func(s *screen, name string, mods ui.Modifiers) {
		t.Helper()
		s.write(name, "- one")
		s.Key(mods, ui.KeyEnter)
		s.settle()
		if got := s.field(name); got != "- one\n- " {
			t.Fatalf("the list goes on as %q", got)
		}
		s.Key(0, ui.KeyBackspace)
		s.settle()
		if got := s.field(name); got != "- one\n" {
			t.Fatalf("Backspace leaves %q", got)
		}
		s.write(name, words)
		tick, ok := s.AccessByRole(ui.RoleCheckBox, "ask Sam")
		if !ok {
			t.Fatal("no box to tick")
		}
		s.ClickAt(ui.Point{X: tick.Bounds.X + tick.Bounds.W/2, Y: tick.Bounds.Y + tick.Bounds.H/2})
		s.settle()
		if got := s.field(name); got != strings.Replace(words, "[ ]", "[x]", 1) {
			t.Fatalf("a tick leaves %q", got)
		}
		s.write(name, words)
	}

	a := newModelApp()
	a.answers(t, "Which command runs your tests?")
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 900)
	s.pressNode("build")
	list(s, tx.FlowSayNode(), ui.Shift)
	s.shot("said-formatted")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if in := s.drew(); in.Words != words {
		t.Fatalf("it went as %q", in.Words)
	}

	a = newFakeApp()
	a.development("run-1", wanted, play().asking("accept", "merge"))
	s = showPage(t, a, 1280, 800)
	s.press(tx.FlowSayResult())
	list(s, tx.FlowSayResult(), ui.Shift)
	s.shot("said-formatted-question")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.sent(); !strings.Contains(got, `"text":"Write the **tests** first, then `+"`go vet`"+`:\n- one for each case\n- [ ] ask Sam"`) {
		t.Fatalf("the answer went as %s", got)
	}

	// A finger's Return goes on with the list.
	a = newFakeApp()
	a.development("run-1", wanted, play().asking("accept", "merge"))
	s = showPhone(t, a)
	s.press(wanted)
	s.press(tx.FlowRunAsksAt(tx.FlowWordYouAccept()))
	list(s, tx.FlowSayResult(), 0)
	s.shot("said-formatted-phone")
}

// What the model has to know first it asks, where the sentence was written, and
// the answer goes to it with its question. A sentence that nothing came of
// stands in the field again.
func TestASentenceIsAskedBackOrComesBack(t *testing.T) {
	a := newModelApp()
	a.answers(t, "Which command runs your tests?")
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 900)
	s.pressNode("build")
	s.tell(tx.FlowSayNode(), "the tests have to pass")
	s.has("Which command runs your tests?")
	s.shot("said-asks")
	s.app.drew = nil

	a.draws = func(agentproto.FlowDraw) (agentproto.FlowDrawn, error) {
		return agentproto.FlowDrawn{}, errors.New("the model is busy")
	}
	s.tell(tx.FlowSayAnswer(), "make test")
	want := "the tests have to pass\n(Which command runs your tests?)\nmake test"
	if in := s.drew(); in.Words != want || in.Node != "build" {
		t.Fatalf("the answer went as %q at %q", in.Words, in.Node)
	}
	s.has("the model is busy")
	if got := s.field(tx.FlowSayNode()); got != "make test" {
		t.Fatalf("after the failure the field holds %q", got)
	}
	s.shot("said-failed")
	n := s.ctl.board.node("build").FlowNode.Clone()
	n.Holds = []agentproto.FlowCondition{{Kind: agentproto.FlowFactCommand, Command: "make test", Words: "The tests pass"}}
	a.answers(t, "Build has to pass the tests.", changed(n))
	s.Key(0, ui.KeyEnter)
	s.settle()
	if in := s.drew(); in.Words != want {
		t.Fatalf("sent again it went as %q", in.Words)
	}
	s.hasNot("the model is busy")
	s.has("Build has to pass the tests.", "The tests pass", "make test")

	// Called off, nothing changes, and the words are there to send again.
	a.holds = true
	s.tell(tx.FlowSayNode(), "ask me first")
	s.press(tx.FlowSayStop())
	s.hasNot(tx.FlowSaying("ask me first"))
	s.letGo()
	if got := s.field(tx.FlowSayNode()); got != "ask me first" {
		t.Fatalf("called off, the field holds %q", got)
	}
	s.has("Build has to pass the tests.")
}

// What has to hold is said, and stands with what it means over the command that
// proves it. When a node is needed is said too, and a press takes it away.
func TestConditionsAreSaid(t *testing.T) {
	a := newModelApp()
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 1100)
	n := s.ctl.board.node("build").FlowNode.Clone()
	n.Holds = append(n.Holds, agentproto.FlowCondition{Kind: agentproto.FlowFactCommand, Command: "go vet ./...", Words: "Nothing suspicious is left"})
	a.answers(t, "Build has to leave nothing suspicious.", changed(n))
	s.pressNode("build")
	s.tell(tx.FlowSayHolds(), "nothing suspicious in the code")
	if in := s.drew(); in.For != agentproto.FlowDrawHolds || in.Node != "build" {
		t.Fatalf("the model was asked %+v", in)
	}
	s.has("Nothing suspicious is left", "go vet ./...")
	s.shot("said-holds")

	n = s.ctl.board.node("build").FlowNode.Clone()
	n.Needed = &agentproto.FlowCondition{Kind: agentproto.FlowFactFiles, Files: []string{"*.go"}, Words: "Code changed"}
	a.answers(t, "Build is only done when code changed.", changed(n))
	s.hasNot(tx.FlowPanelNeeded())
	s.press(tx.FlowNeededAdd())
	s.tell(tx.FlowSayNeeded(), "only when code changed")
	if in := s.drew(); in.For != agentproto.FlowDrawNeeded || in.Node != "build" {
		t.Fatalf("the model was asked %+v", in)
	}
	s.has(tx.FlowPanelNeeded(), "Code changed")
	s.hasNot(tx.FlowNeededAdd())
	s.shot("said-needed")
	// The conditions stand above it, each with its own cross.
	s.pressLast(tx.FlowFieldRemove())
	if s.ctl.board.node("build").Needed != nil {
		t.Fatal("the condition is still there")
	}
}

// What the user says in the menu of kinds becomes the nodes that do it, where
// the menu was opened.
func TestAStepIsSaidInTheMenuOfKinds(t *testing.T) {
	a := newModelApp()
	a.answers(t, "Changelog comes in after Build.",
		agentproto.FlowOp{Op: agentproto.FlowOpAdd, Node: &agentproto.FlowNode{ID: "changelog", Kind: agentproto.FlowNodeAgent, Name: "Changelog", Work: "Write the changelog."}},
		agentproto.FlowOp{Op: agentproto.FlowOpWire, Wire: &agentproto.FlowWire{From: "build", Exit: agentproto.FlowExitOK, To: "changelog"}})
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 900)
	s.press(tx.FlowAddNode())
	s.Type("write the changelog")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if in := s.drew(); in.For != agentproto.FlowDrawStep || in.Words != "write the changelog" {
		t.Fatalf("the model was asked %+v", in)
	}
	b := s.ctl.board
	if n := b.node("changelog"); n == nil || n.Work != "Write the changelog." || b.menu != nil {
		t.Fatalf("the node came as %+v, the menu is open: %v", n, b.menu != nil)
	}
	s.has("Changelog comes in after Build.")
	s.shot("said-step")
}

// Beside the sentence stands the button that sends it, as soon as there is
// something to send: in the menu of the canvas and in the sheet of the phone.
func TestTheSentenceForAStepIsSentAtAPress(t *testing.T) {
	sends := func(s *screen) (n int) {
		for _, it := range s.AccessAll() {
			if it.Name == tx.AgentSend() && it.Role == ui.RoleButton && !it.Disabled && it.Bounds.W > 0 {
				n++
			}
		}
		return n
	}
	for _, phone := range []bool{false, true} {
		a := newModelApp()
		own := a.ofYours(flow.BuiltInDevelopment)
		var s *screen
		if phone {
			s = showPhone(t, a)
			s.ctl.ShowWorkflow(devRemote, own.ID)
			s.settle()
			s.press(tx.FlowWordBuild())
			s.press(tx.FlowPhoneAddAfter())
		} else {
			s = showOwn(t, a, flow.BuiltInDevelopment, 1280, 900)
			s.press(tx.FlowAddNode())
		}
		before := sends(s)
		s.write(tx.FlowMenuSay(), "  ")
		if sends(s) != before {
			t.Fatal("there is nothing to send yet")
		}
		s.write(tx.FlowMenuSay(), "write the changelog")
		if sends(s) != before+1 {
			t.Fatalf("%d buttons send, %d did before the sentence", sends(s), before)
		}
		if phone {
			s.shot("phone-say-step")
		} else {
			s.shot("say-step")
		}
		s.pressLast(tx.AgentSend())
		if in := s.drew(); in.For != agentproto.FlowDrawStep || in.Words != "write the changelog" {
			t.Fatalf("the model was asked %+v", in)
		}
	}
}

// The user goes on while the model writes: what they did stays, and what the
// sentence changed comes to it.
func TestTheCanvasMayChangeWhileAModelWrites(t *testing.T) {
	a := newModelApp()
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 900)
	n := s.ctl.board.node("build").FlowNode.Clone()
	n.Work = "Write the tests, then the code."
	a.answers(t, "Build writes the tests first.", changed(n))
	s.pressNode("build")
	a.holds = true
	s.tell(tx.FlowSayNode(), "tests first")
	asked := a.held
	a.holds, a.held = false, nil
	s.ctl.setNode(s.ctl.board, tx, "check", changedName, func(n *agentproto.FlowNode) { n.Name = "Prove it" })
	s.settle()
	a.held = asked
	s.letGo()
	if got := s.ctl.board.node("build").Work; got != n.Work {
		t.Fatalf("the sentence was lost: %q", got)
	}
	if got := s.ctl.board.node("check").Name; got != "Prove it" {
		t.Fatalf("what the user did meanwhile was lost: %q", got)
	}
}

// What does not add up is put right at a press.
func TestADrawingIsMendedAtAPress(t *testing.T) {
	a := newModelApp()
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 900)
	s.ctl.change(s.ctl.board, tx, "Cut.", func(d *agentproto.FlowDrawing) {
		d.Wires = slices.DeleteFunc(d.Wires, func(w agentproto.FlowWire) bool { return w.To == "check" })
	})
	s.settle()
	if len(s.ctl.board.marks) == 0 {
		t.Fatal("a node that nothing leads to adds up")
	}
	a.answers(t, "Build leads to Check again.", agentproto.FlowOp{Op: agentproto.FlowOpWire, Wire: &agentproto.FlowWire{From: "build", Exit: agentproto.FlowExitOK, To: "check"}})
	s.shot("mend")
	s.press(tx.FlowMend())
	if in := s.drew(); in.For != agentproto.FlowDrawMend || in.Words != "" {
		t.Fatalf("the model was asked %+v", in)
	}
	s.has("Build leads to Check again.")
	if slices.ContainsFunc(s.ctl.board.drawing.Wires, func(w agentproto.FlowWire) bool { return w.To == "check" }) == false {
		t.Fatal("nothing leads to the node still")
	}
}

// One of Kong's own Workflows changes at a sentence as at any change: it asks
// first where that counts, in the words of the sentence.
func TestASentenceAsksWhereItCounts(t *testing.T) {
	a := newModelApp()
	s := showPage(t, a, 1280, 900)
	s.ctl.ShowWorkflow(devRemote, flow.BuiltInDevelopment)
	s.settle()
	n := s.ctl.board.node("build").FlowNode.Clone()
	n.Work = "Write the tests, then the code."
	a.answers(t, "Build writes the tests first.", changed(n))
	s.pressNode("build")
	s.tell(tx.FlowSayNode(), "tests first")
	if !s.ctl.board.asksPlace() || len(a.homes[devRemote].own) != 0 {
		t.Fatalf("it asks: %v, the computer keeps %d", s.ctl.board.asksPlace(), len(a.homes[devRemote].own))
	}
	if !slices.ContainsFunc(s.Texts(), func(text string) bool { return strings.Contains(text, "Build writes the tests first") }) {
		t.Fatalf("the question does not say what changed: %q", s.Texts())
	}
	s.shot("said-place")
}

// Without a model the page is as it was: nothing asks for a sentence.
func TestWithoutAModelNothingIsSaid(t *testing.T) {
	a := newFakeApp()
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 900)
	s.ctl.change(s.ctl.board, tx, "Cut.", func(d *agentproto.FlowDrawing) {
		d.Wires = slices.DeleteFunc(d.Wires, func(w agentproto.FlowWire) bool { return w.To == "check" })
	})
	s.settle()
	s.hasNot(tx.FlowMend())
	s.pressNode("build")
	s.hasNot(tx.FlowSayNode(), tx.FlowSayHolds(), tx.FlowNeededAdd(), tx.FlowMend())
	s.has(tx.FlowFieldCommand())
}

// The model reads the drawing in the language of the app, as the user does. What
// it leaves alone is kept as it was, so that it still follows the language.
func TestAModelReadsWhatTheUserReads(t *testing.T) {
	a := newModelApp()
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 900)
	was := s.ctl.board.drawing.Clone()
	a.draws = func(in agentproto.FlowDraw) (agentproto.FlowDrawn, error) {
		n, _ := in.Drawing.Node("build")
		if n.Name != tx.FlowWordBuild() || strings.Contains(n.Work, "Do the items") {
			t.Errorf("the model reads %q: %q", n.Name, n.Work)
		}
		n = n.Clone()
		n.Work += "先写测试。"
		ops := []agentproto.FlowOp{changed(n)}
		next, err := flow.Edit(in.Drawing, ops)
		return agentproto.FlowDrawn{Ops: ops, Drawing: next, Say: "实现会先写测试。"}, err
	}
	s.pressNode("build")
	s.tell(tx.FlowSayNode(), "先写测试")
	for _, n := range s.own().Drawing.Nodes {
		before, _ := was.Node(n.ID)
		if n.ID == "build" {
			if n.Name != "Build" || !strings.HasSuffix(n.Work, "先写测试。") {
				t.Errorf("the node is kept as %q: %q", n.Name, n.Work)
			}
		} else if !sameNode(before, n) {
			t.Errorf("%s changed too: %+v", n.ID, n)
		}
	}
	if len(s.own().Drawing.Wires) != len(was.Wires) || !same(s.own().Drawing.Wires, was.Wires) {
		t.Error("the wires changed too")
	}
}
