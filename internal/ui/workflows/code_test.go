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

// call takes the calls the page made and returns the one that begins with a
// word.
func (s *screen) call(word string) string {
	s.t.Helper()
	calls := s.app.takeCalls()
	for _, c := range calls {
		if strings.HasPrefix(c, word+" ") {
			return c
		}
	}
	s.t.Fatalf("no call %q among %v", word, calls)
	return ""
}

// A Branch and a Script node are written in their panel: the words first, the
// code folded under them and written from the words on a press, what a
// script may use as a short list, the exits, and a trial of what stands
// there.
func TestRulesAndScriptsAreWrittenInThePanel(t *testing.T) {
	a := newFakeApp()
	s := showOwn(t, a, flow.BuiltInReport, 1280, 800)
	b := func() *board { return s.ctl.board }
	node := func(id string) agentproto.FlowNode {
		t.Helper()
		n := b().node(id)
		if n == nil {
			t.Fatalf("the canvas has no node %q", id)
		}
		return n.FlowNode
	}

	// A Branch from the menu takes the sentence as the words of its rule, and
	// parts into two ways. Its panel says that the rule is missing.
	s.press(tx.FlowAddNode())
	s.Type("Docs only when every changed file is under docs/")
	s.press(kindName(tx, agentproto.FlowNodeBranch))
	if got := s.kept(); got != changedAdded {
		t.Fatalf("adding was kept as %q", got)
	}
	br := node("branch-1")
	if br.Rule == nil || br.Rule.Words != "Docs only when every changed file is under docs/" || br.Rule.Rule != "" || len(br.Exits) != 2 || br.Exits[0].ID != "yes" {
		t.Fatalf("the new branch is %+v, rule %+v", br, br.Rule)
	}
	if b().sel != "branch-1" || !strings.Contains(marked(b(), "branch-1"), agentproto.FlowMarkNoRule) {
		t.Fatalf("the panel shows %q, marks %q", b().sel, marked(b(), "branch-1"))
	}
	if got := s.field(tx.FlowPanelRule()); got != br.Rule.Words {
		t.Fatalf("the words of the rule stand as %q", got)
	}
	s.has(tx.FlowAnswerYes(), tx.FlowWordOtherwise())

	// A press has the code written from the words. It stands under them,
	// open, and the mark goes.
	rule := `files.every(f => f.startsWith("docs/"))`
	a.written = agentproto.FlowWritten{Rule: rule}
	s.press(tx.FlowWriteCode())
	calls := a.takeCalls()
	if len(calls) != 2 || !strings.HasPrefix(calls[0], `write {"template":"wf_1","node":{"id":"branch-1"`) || !strings.Contains(calls[0], `"cond":-2`) || !strings.Contains(calls[1], changedCode) {
		t.Fatalf("writing the code called %v", calls)
	}
	if got := node("branch-1").Rule.Rule; got != rule || strings.Contains(marked(b(), "branch-1"), agentproto.FlowMarkNoRule) {
		t.Fatalf("the rule is %q, marks %q", got, marked(b(), "branch-1"))
	}
	if got := s.field(tx.FlowPanelCode()); got != rule {
		t.Fatalf("the code stands as %q", got)
	}

	// Words that were just written count for the press, though the field was
	// not left.
	s.write(tx.FlowPanelRule(), "Docs only when nothing but docs changed")
	s.press(tx.FlowWriteCode())
	calls = a.takeCalls()
	if len(calls) != 2 || !strings.Contains(calls[0], changedWords) || !strings.Contains(calls[1], "Docs only when nothing but docs changed") || !strings.HasPrefix(calls[1], "write ") {
		t.Fatalf("writing after new words called %v", calls)
	}

	// A trial says what the rule gives now and what it would have given
	// where runs decided before, in the names of the exits.
	a.tried = agentproto.FlowTried{Cases: []agentproto.FlowTriedCase{
		{Now: true, Gives: "true"},
		{Name: "Report of week 51", Round: 2, Gives: `"otherwise"`, Was: "yes"},
		{Name: "Report of week 50", Err: "nodes.collect is undefined"},
	}}
	s.press(tx.FlowTry())
	if got := s.call("try"); got != `try {"template":"wf_1","node":"branch-1","rule":"files.every(f =\u003e f.startsWith(\"docs/\"))","cond":-2,"project_id":"p-kong"}` {
		t.Fatalf("the trial was asked as %s", got)
	}
	s.has(tx.FlowTried(), tx.FlowTriedNow(), "Report of week 51 · "+tx.FlowChipRound(2), tx.FlowTriedWas(tx.FlowAnswerYes()), "nodes.collect is undefined")
	s.shot("rule-tried")
	s.press(tx.FlowTriedShut())
	s.hasNot(tx.FlowTriedNow())

	// Exits: one more, another name, and one less.
	s.write(tx.FlowFieldExit(), "Needs a look")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.kept(); got != changedExits {
		t.Fatalf("a new exit was kept as %q", got)
	}
	if exits := node("branch-1").Exits; len(exits) != 3 || exits[2] != (agentproto.FlowExit{ID: "needs-a-look", Name: "Needs a look"}) {
		t.Fatalf("the exits are %+v", exits)
	}
	s.writeAt(tx.FlowFieldExitName(), 0, "Docs only")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.kept(); got != changedExits || node("branch-1").Exits[0] != (agentproto.FlowExit{ID: "yes", Name: "Docs only"}) {
		t.Fatalf("renaming was kept as %q, the exits are %+v", got, node("branch-1").Exits)
	}
	s.pressLast(tx.FlowFieldRemove())
	if got := s.kept(); got != changedExits || len(node("branch-1").Exits) != 2 {
		t.Fatalf("taking an exit away was kept as %q, the exits are %+v", got, node("branch-1").Exits)
	}
	// An exit that goes takes the wires that leave by it along, and no other.
	for _, to := range []string{"compose", "verify"} {
		s.ctl.connect(b(), tx, "branch-1", to)
		s.settle()
		if got := s.kept(); got != changedWired {
			t.Fatalf("a wire to %q was kept as %q", to, got)
		}
	}
	if got := ways(b().drawing); !strings.Contains(got, "branch-1.yes>compose") || !strings.Contains(got, "branch-1.otherwise>verify") {
		t.Fatalf("the ways are %s", got)
	}
	s.press(tx.FlowFieldRemove())
	if got, exits := ways(b().drawing), node("branch-1").Exits; s.kept() != changedExits || len(exits) != 1 || exits[0].ID != "otherwise" ||
		strings.Contains(got, "branch-1.yes>") || !strings.Contains(got, "branch-1.otherwise>verify") {
		t.Fatalf("without its first exit the node has %+v, the ways are %s", exits, got)
	}
	s.press(tx.FlowPanelClose())

	// A Script node: its words, then code that comes with what it has to be
	// granted, which the panel lists.
	s.press(tx.FlowAddNode())
	s.press(kindName(tx, agentproto.FlowNodeScript))
	if got := s.kept(); got != changedAdded || b().sel != "script-1" {
		t.Fatalf("adding was kept as %q, the panel shows %q", got, b().sel)
	}
	s.has(tx.FlowGrantNothing())
	s.write(tx.FlowPanelScript(), "Say which branch this is.")
	code := "const out = await kong.run(\"git rev-parse --abbrev-ref HEAD\");\nreturn { text: out.output.trim() };"
	a.written = agentproto.FlowWritten{Script: &agentproto.FlowScript{Words: "ignored", Code: code, Grants: agentproto.FlowGrants{Commands: []string{"git rev-parse --abbrev-ref HEAD"}, Files: true}}}
	s.press(tx.FlowWriteCode())
	a.takeCalls()
	sc := node("script-1").Script
	if sc == nil || sc.Words != "Say which branch this is." || sc.Code != code || !sc.Grants.Files || !slices.Equal(sc.Grants.Commands, []string{"git rev-parse --abbrev-ref HEAD"}) {
		t.Fatalf("the script is %+v", sc)
	}
	s.has(tx.FlowGrantCommand(), "git rev-parse --abbrev-ref HEAD", tx.FlowGrantFiles())
	s.hasNot(tx.FlowGrantNothing())

	// What it may use is changed by hand: a switch from the menu, a word
	// written into a field the menu shows, and a cross.
	if got := a.menu(t, "flow-grant-add-script-1"); !slices.Equal(got, []string{tx.FlowFieldGrantCommand(), tx.FlowFieldGrantAddress(), tx.FlowFieldGrantSession(), tx.FlowGrantTask(), tx.FlowGrantTell()}) {
		t.Fatalf("the menu offers %q", got)
	}
	a.pick(t, "flow-grant-add-script-1", tx.FlowGrantTell())
	s.settle()
	if got := s.kept(); got != changedGrants || !node("script-1").Script.Grants.Tell {
		t.Fatalf("granting a message was kept as %q", got)
	}
	a.pick(t, "flow-grant-add-script-1", tx.FlowFieldGrantAddress())
	s.settle()
	s.write(tx.FlowFieldGrantAddress(), "api.github.com")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.kept(); got != changedGrants || !slices.Equal(node("script-1").Script.Grants.Addresses, []string{"api.github.com"}) {
		t.Fatalf("granting an address was kept as %q: %+v", got, node("script-1").Script.Grants)
	}
	// What it may use already is not granted twice, and makes no version.
	s.write(tx.FlowFieldGrantAddress(), "api.github.com")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if calls := a.takeCalls(); len(calls) != 0 || !slices.Equal(node("script-1").Script.Grants.Addresses, []string{"api.github.com"}) {
		t.Fatalf("granting an address twice called %v: %+v", calls, node("script-1").Script.Grants)
	}
	s.press(tx.FlowFieldRemove())
	if got := s.kept(); got != changedGrants || len(node("script-1").Script.Grants.Commands) != 0 {
		t.Fatalf("taking a grant away was kept as %q: %+v", got, node("script-1").Script.Grants)
	}

	// A trial of a script shows what it left and the calls it made, with
	// those a trial leaves out.
	a.tried = agentproto.FlowTried{Text: "main", Results: map[string]string{"branch": "main"}, Log: "looked at HEAD", Steps: []agentproto.FlowStep{
		{N: 1, Call: "run", Args: `["git rev-parse --abbrev-ref HEAD"]`, Ended: true, Result: `{"ok":true}`},
		{N: 2, Call: "tell", Args: `["On main"]`, Ended: true, Left: true},
	}}
	s.press(tx.FlowTry())
	if got := s.call("try"); !strings.HasPrefix(got, `try {"template":"wf_1","node":"script-1","script":{"words":"Say which branch this is.","code":"const out`) {
		t.Fatalf("the trial was asked as %s", got)
	}
	s.has(tx.FlowTriedExit(tx.FlowExitHolds()), tx.FlowStepRun("git rev-parse --abbrev-ref HEAD"), tx.FlowStepTell("On main"), tx.FlowTriedLeft(), "looked at HEAD", "branch")
	s.shot("script-tried")
	a.tried = agentproto.FlowTried{Failed: "This node may not run \"make\": grant the command to it."}
	s.press(tx.FlowTriedShut())
	s.press(tx.FlowTry())
	a.takeCalls()
	s.has("grant the command to it")
	s.hasNot(tx.FlowTriedExit(tx.FlowExitHolds()))

	// A computer without an AI provider says so, and the code stays.
	a.refuse = errors.New("Kong needs an AI provider for this")
	s.press(tx.FlowWriteCode())
	if len(a.toasts) == 0 || !strings.Contains(a.toasts[len(a.toasts)-1], tx.FlowWriteFailed()) || node("script-1").Script.Code != code {
		t.Fatalf("a refused write: toasts %v", a.toasts)
	}
}

// A new exit is known by its name's letters and digits, by a number where
// the name has none or another exit has them, and never by a word every node
// has.
func TestANewExitHasAnIDOfItsOwn(t *testing.T) {
	n := agentproto.FlowNode{Exits: []agentproto.FlowExit{{ID: "docs", Name: "Docs"}, {ID: "docs-2", Name: "Docs again"}}}
	for name, want := range map[string]string{
		"Needs a look!": "needs-a-look",
		"Docs & code":   "docs-code",
		"  Code too ":   "code-too",
		"Docs":          "docs-3",
		"OK":            "ok-2",
		"No":            "no-2",
		"Stuck":         "stuck-2",
		"\u6587\u6863":  "exit-2",
		"v2":            "v2",
	} {
		if got := exitID(n, name); got != want {
			t.Errorf("an exit named %q is known as %q, want %q", name, got, want)
		}
	}
}

// released is a Workflow with a script that asks which channel a build goes
// to.
func released() agentproto.FlowDrawing {
	return agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "release", Kind: agentproto.FlowNodeScript, Name: "Release", Script: &agentproto.FlowScript{
				Words:  "Ask which channel the build goes to, then tag it.",
				Code:   "const to = await kong.ask(\"Which channel?\", [\"Beta\", \"Stable\", \"Both\", \"Neither\"]);\nreturn { text: to.answer };",
				Grants: agentproto.FlowGrants{Commands: []string{"git tag *"}, Tell: true},
			}},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: agentproto.FlowExitOK, To: "release"}, {ID: "b", From: "release", Exit: agentproto.FlowExitOK, To: "end"}},
	}
}

// A script that asks shows its question with its own answers: on the node's
// face as many as fit, in its panel all of them, beside what the script may
// use and the calls it made.
func TestAScriptAsksWithItsOwnAnswers(t *testing.T) {
	a := newFakeApp()
	home := a.homes[devRemote]
	home.start("run-1", agentproto.FlowStart{Name: "Ship 0.3", Wanted: "Ship 0.3", Drawing: released(), Project: kongProject, Folder: "/work/kong-wf", Worktree: true}, play("release"))
	visit := ""
	for _, v := range home.view("run-1").Visits {
		if v.Node == "release" {
			visit = v.ID
		}
	}
	answers := []agentproto.FlowExit{{ID: "Beta", Name: "Beta"}, {ID: "Stable", Name: "Stable"}, {ID: "Both", Name: "Both"}, {ID: "Neither", Name: "Neither"}}
	home.must("run-1", byKong, []agentproto.FlowRecord{
		{Kind: agentproto.FlowRecordStep, Step: &agentproto.FlowStep{Visit: visit, N: 1, Call: "run", Args: `["git tag --list"]`}},
		{Kind: agentproto.FlowRecordStep, Step: &agentproto.FlowStep{Visit: visit, N: 1, Ended: true, Result: `{"ok":true}`}},
		{Kind: agentproto.FlowRecordStep, Step: &agentproto.FlowStep{Visit: visit, N: 2, Call: "ask", Args: `["Which channel?",["Beta","Stable","Both","Neither"]]`}},
		{Kind: agentproto.FlowRecordWait, Wait: &agentproto.FlowWait{Visit: visit, For: agentproto.FlowWaitUser, Text: "Which channel?", Step: 2, Answers: answers}},
	}, nil)
	s := showPage(t, a, 1280, 800)
	b := s.ctl.board
	n := b.node("release")
	if n == nil || n.state != agentproto.FlowNodeAsking || b.asked(n) == nil {
		t.Fatalf("the script's node stands at %+v", n)
	}
	if all, face := b.answers(n), b.faceAnswers(n); len(all) != 4 || len(face) != 3 || face[2].exit != answerMore || b.height(n) != headH+4+30+12+20 {
		t.Fatalf("the answers are %+v, on the face %+v, the node is %v tall", all, face, b.height(n))
	}
	s.shot("script-asks")

	// The face has no room for four: its last button opens the panel, which
	// has them all, with the script and what it did.
	s.pressAnswer("release", answerMore)
	if calls := a.takeCalls(); b.sel != "release" || len(calls) != 0 {
		t.Fatalf("more answers: the panel shows %q, calls %v", b.sel, calls)
	}
	s.has("Which channel?", "Beta", "Stable", "Both", "Neither", "Ask which channel the build goes to, then tag it.",
		tx.FlowPanelGrants(), "git tag *", tx.FlowGrantTell(), tx.FlowPanelSteps(), tx.FlowStepRun("git tag --list"), tx.FlowStepAsk("Which channel?"))
	// The code is folded under the words until it is opened.
	s.hasNot("const to = await kong.ask")
	s.press(tx.FlowPanelCode())
	s.has("const to = await kong.ask")
	s.shot("script-asks-panel")

	// An answer from the panel goes to the script.
	s.press("Both")
	if got := s.sent(); got != `act {"flow":"run-1","do":"answer","node":"release","exit":"Both"}` {
		t.Fatalf("the answer was sent as %s", got)
	}
	if n := s.ctl.board.node("release"); n.state != agentproto.FlowNodeRunning || len(s.ctl.board.answers(n)) != 0 {
		t.Fatalf("answered, the node stands at %q", n.state)
	}
}
