//go:build !ios && !android

package flow

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// glue is a run of Build, then a Script node, then the end.
func glue(script agentproto.FlowNode) agentproto.FlowDrawing {
	var b draft
	b.node(startNode)
	b.node(agent("build", "Build", "Build it.", ""))
	script.ID, script.Kind = "glue", agentproto.FlowNodeScript
	if script.Name == "" {
		script.Name = "Glue"
	}
	b.node(script)
	b.node(endNode)
	b.chain("start", "build", "glue", "end")
	b.wire("glue", agentproto.FlowExitNo, "build")
	return b.d
}

func stepRec(s agentproto.FlowStep) agentproto.FlowRecord {
	return agentproto.FlowRecord{Kind: agentproto.FlowRecordStep, Step: &s}
}

// atGlue lets a run go until its script works.
func atGlue(t *testing.T, script agentproto.FlowNode) (*world, string) {
	t.Helper()
	w := newWorld(t, glue(script), true)
	w.work = func(node string, _ int) (string, *agentproto.FlowVerdict) {
		if node == "glue" {
			return "", nil
		}
		return agentproto.FlowWorkDone, nil
	}
	w.run(50)
	visit := w.s.NodeState("glue").Visit
	if v, ok := w.s.Visit(visit); !ok || v.Work != agentproto.FlowWorkStarted {
		t.Fatalf("the script does not work: %+v\n%s", v, w.story())
	}
	return w, visit
}

// The calls of a script are kept with what came back, in the order the
// script made them, and in the order it heard of them
// (docs/specs/workflows.md 3.6).
func TestAVisitKeepsTheCallsOfItsScript(t *testing.T) {
	w, visit := atGlue(t, agentproto.FlowNode{Script: &agentproto.FlowScript{Code: "return 1"}})
	w.must(kong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordWork, Work: &agentproto.FlowWork{Visit: visit, State: agentproto.FlowWorkStarted, Input: `{"round":1}`}}}, nil)
	w.must(kong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordWork, Work: &agentproto.FlowWork{Visit: visit, State: agentproto.FlowWorkStarted, Input: `{"round":9}`}}}, nil)
	if got := w.s.Input(visit); got != `{"round":1}` {
		t.Fatalf("what the script is handed changed to %s", got)
	}

	long := `"` + strings.Repeat("é", 2000) + `"`
	w.must(kong, []agentproto.FlowRecord{
		stepRec(agentproto.FlowStep{Visit: visit, N: 1, Call: "run", Args: `["make"]`}),
		stepRec(agentproto.FlowStep{Visit: visit, N: 2, Call: "files.read", Args: `["a.txt"]`}),
	}, nil)
	for name, bad := range map[string]agentproto.FlowStep{
		"a gap":            {Visit: visit, N: 4, Call: "run"},
		"no call":          {Visit: visit, N: 3},
		"no number":        {Visit: visit, Call: "run"},
		"a visit not here": {Visit: "v99", N: 1, Call: "run"},
	} {
		if err := w.commit(kong, stepRec(bad)); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	// The second call comes back first.
	w.must(kong, []agentproto.FlowRecord{stepRec(agentproto.FlowStep{Visit: visit, N: 2, Ended: true, Result: long})}, nil)
	w.must(kong, []agentproto.FlowRecord{stepRec(agentproto.FlowStep{Visit: visit, N: 1, Ended: true, Err: "exit status 2"})}, nil)
	if err := w.commit(kong, stepRec(agentproto.FlowStep{Visit: visit, N: 1, Ended: true, Result: `"again"`})); err == nil {
		t.Fatal("a call was ended twice")
	}
	steps := w.s.Steps(visit)
	if len(steps) != 2 || steps[0].Done != 2 || steps[1].Done != 1 || steps[0].Err != "exit status 2" || steps[1].Result != long ||
		steps[0].AtMs == 0 || steps[1].EndedMs <= steps[1].AtMs || steps[0].Call != "run" || steps[0].Args != `["make"]` {
		t.Fatalf("the steps are %+v", steps)
	}
	// What a visit shows is short; the steps themselves stay whole.
	v, _ := w.s.Visit(visit)
	if len(v.Steps) != 2 || !v.Steps[1].Cut || len(v.Steps[1].Result) > maxStepShown || v.Steps[0].Cut || !strings.HasPrefix(long, v.Steps[1].Result) {
		t.Fatalf("the visit shows %+v", v.Steps)
	}
	if !strings.HasSuffix(v.Steps[1].Result, "é") {
		t.Fatalf("the cut went through a letter: %q", v.Steps[1].Result[len(v.Steps[1].Result)-4:])
	}

	// What it leaves, with the end of what it printed.
	w.must(kong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordWork, Work: &agentproto.FlowWork{
		Visit: visit, State: agentproto.FlowWorkDone, Exit: agentproto.FlowExitNo, Text: "Not yet.", Log: "tried twice\n",
	}}}, nil)
	if v, _ := w.s.Visit(visit); v.Log != "tried twice\n" {
		t.Fatalf("the visit shows the log %q", v.Log)
	}
	w.run(50)
	if v, _ := w.s.Visit(visit); v.Exit != agentproto.FlowExitNo || v.State != agentproto.FlowNodeFailed || w.s.NodeState("build").Round != 2 {
		t.Fatalf("after the script named the exit that does not hold: %+v\n%s", v, w.story())
	}
	// A visit that was left takes no more steps.
	if err := w.commit(kong, stepRec(agentproto.FlowStep{Visit: visit, N: 3, Call: "run"})); err == nil {
		t.Fatal("a visit that is over took a step")
	}
	w.checkReplay()
}

// A script asks the user with answers of its own. The answer is kept at the
// call until the script hears it.
func TestAScriptAsksTheUser(t *testing.T) {
	w, visit := atGlue(t, agentproto.FlowNode{
		Script: &agentproto.FlowScript{Code: "return 1"},
		Exits:  []agentproto.FlowExit{{ID: "retry", Name: "Retry"}},
	})
	w.must(kong, []agentproto.FlowRecord{
		stepRec(agentproto.FlowStep{Visit: visit, N: 1, Call: "ask", Args: `["Ship it?"]`}),
		{Kind: agentproto.FlowRecordWait, Wait: &agentproto.FlowWait{
			Visit: visit, For: agentproto.FlowWaitUser, Text: "Ship it?", Step: 1,
			Answers: []agentproto.FlowExit{{ID: "now", Name: "Now"}, {ID: "later", Name: "Tomorrow"}},
		}},
	}, nil)
	if sum := w.s.Summary(); sum.State != agentproto.FlowWaiting || sum.Asks != "Ship it?" {
		t.Fatalf("the run shows %+v", sum)
	}
	if v, _ := w.s.Visit(visit); v.State != agentproto.FlowNodeAsking || v.Wait == nil || len(v.Wait.Answers) != 2 {
		t.Fatalf("the visit shows %+v", v)
	}
	if todos := w.s.Next(); len(todos) != 0 {
		t.Fatalf("it waits for the user: %+v", todos)
	}
	// The exits of the node are no answers to the script's question.
	for _, exit := range []string{agentproto.FlowExitOK, "retry", ""} {
		if _, err := w.s.Answer(visit, exit, "", nil, nil); err == nil {
			t.Errorf("%q was taken as an answer", exit)
		}
	}
	recs, err := w.s.Answer(visit, "later", "After the demo.", []string{"deploy"}, nil)
	w.must(you, recs, err)
	v, _ := w.s.Visit(visit)
	if v.Wait != nil || v.State != agentproto.FlowNodeRunning || len(v.Steps) != 1 || v.Steps[0].Done != 0 ||
		v.Steps[0].Got != `{"answer":"later","text":"After the demo."}` {
		t.Fatalf("after the answer the visit shows %+v", v)
	}
	if _, err := w.s.Answer(visit, "now", "", nil, nil); err == nil {
		t.Fatal("an answer was taken though nothing is asked")
	}
	// The script hears it, and what it heard is the step's answer.
	w.must(kong, []agentproto.FlowRecord{stepRec(agentproto.FlowStep{Visit: visit, N: 1, Ended: true, Result: v.Steps[0].Got})}, nil)
	// An answer for a call that has ended, or that was never made, is refused.
	for _, step := range []int{1, 2} {
		a := agentproto.FlowAnswer{Visit: visit, Exit: "now", Step: step}
		if err := w.commit(you, agentproto.FlowRecord{Kind: agentproto.FlowRecordAnswer, Answer: &a}); err == nil {
			t.Errorf("an answer for step %d was taken", step)
		}
	}
	w.checkReplay()
}

// A yes to a script's own question answers that question. It is no yes to
// what agents put into the drawing meanwhile.
func TestAYesToAScriptsQuestionIsNoYesToTheDrawing(t *testing.T) {
	w, visit := atGlue(t, agentproto.FlowNode{Script: &agentproto.FlowScript{Code: "return 1"}})
	build, _ := w.s.Drawing().Node("build")
	build.Holds = []agentproto.FlowCondition{{Kind: agentproto.FlowFactCommand, Command: "make install"}}
	w.must(agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: "s-build"}, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{
		Ops: []agentproto.FlowOp{{Op: agentproto.FlowOpSet, Node: &build}}, Why: "It has to be installed.",
	}}}, nil)
	w.must(kong, []agentproto.FlowRecord{
		stepRec(agentproto.FlowStep{Visit: visit, N: 1, Call: "ask", Args: `["Go on?"]`}),
		{Kind: agentproto.FlowRecordWait, Wait: &agentproto.FlowWait{
			Visit: visit, For: agentproto.FlowWaitUser, Text: "Go on?", Step: 1,
			Answers: []agentproto.FlowExit{{ID: agentproto.FlowExitOK, Name: "Yes"}, {ID: agentproto.FlowExitNo, Name: "No"}},
		}},
	}, nil)
	recs, err := w.s.Answer(visit, agentproto.FlowExitOK, "", nil, nil)
	w.must(you, recs, err)
	if w.s.Trusted("make install") {
		t.Fatal("a yes to the script's question let Kong run a command an agent put in")
	}
	w.checkReplay()
}

// A script an agent puts into a run, or changes there, runs only after the
// user's yes when it may use more than its own head; a node of the user's own
// kind always asks (docs/specs/workflows.md 10).
func TestKongRunsAScriptAnAgentPutInOnlyAfterTheUsersYes(t *testing.T) {
	granted := agentproto.FlowScript{Code: `await kong.run("make")`, Grants: agentproto.FlowGrants{Commands: []string{"make"}}}
	by := agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: "s-build"}
	cases := []struct {
		name    string
		started agentproto.FlowNode
		change  func(n *agentproto.FlowNode)
		asks    bool
	}{
		{name: "as it was started", started: agentproto.FlowNode{Script: &granted}},
		{name: "its code changed", started: agentproto.FlowNode{Script: &granted}, asks: true, change: func(n *agentproto.FlowNode) {
			n.Script = &agentproto.FlowScript{Code: `await kong.run("make"); await kong.run("make install")`, Grants: granted.Grants}
		}},
		{name: "a grant more", started: agentproto.FlowNode{Script: &granted}, asks: true, change: func(n *agentproto.FlowNode) {
			n.Script = &agentproto.FlowScript{Code: granted.Code, Grants: agentproto.FlowGrants{Commands: []string{"make"}, Files: true}}
		}},
		{name: "only its name changed", started: agentproto.FlowNode{Script: &granted}, change: func(n *agentproto.FlowNode) { n.Name = "Make" }},
		{name: "new code that may use nothing", started: agentproto.FlowNode{Script: &granted}, change: func(n *agentproto.FlowNode) {
			n.Script = &agentproto.FlowScript{Code: `return flow.round < 3`}
		}},
		{name: "a node of the user's own kind", started: agentproto.FlowNode{Script: &granted}, asks: true, change: func(n *agentproto.FlowNode) {
			n.Script, n.Own, n.Fields = nil, "kind_release", map[string]string{"channel": "beta"}
		}},
		{name: "other fields for the user's own kind", started: agentproto.FlowNode{Own: "kind_release", Fields: map[string]string{"channel": "beta"}}, asks: true,
			change: func(n *agentproto.FlowNode) { n.Fields = map[string]string{"channel": "stable"} }},
		{name: "another script under the name of the user's own kind", started: agentproto.FlowNode{Own: "kind_release", Script: &agentproto.FlowScript{Code: "return 1"}}, asks: true,
			change: func(n *agentproto.FlowNode) { n.Script = &agentproto.FlowScript{Code: `await kong.run("make")`} }},
		{name: "more to use under the name of the user's own kind", started: agentproto.FlowNode{Own: "kind_release", Script: &agentproto.FlowScript{Code: "return 1"}}, asks: true,
			change: func(n *agentproto.FlowNode) {
				n.Script = &agentproto.FlowScript{Code: "return 1", Grants: agentproto.FlowGrants{Files: true}}
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t, glue(tc.started), true)
			w.work = func(string, int) (string, *agentproto.FlowVerdict) { return "", nil }
			w.run(50)
			if tc.change != nil {
				n, _ := w.s.Drawing().Node("glue")
				tc.change(&n)
				w.must(by, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{Ops: []agentproto.FlowOp{{Op: agentproto.FlowOpSet, Node: &n}}, Why: "It needs more."}}}, nil)
			}
			build := w.s.NodeState("build").Visit
			w.must(by, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordWork, Work: &agentproto.FlowWork{Visit: build, State: agentproto.FlowWorkDone}}}, nil)
			for i := 0; i < 5; i++ {
				todos := w.s.Next()
				if len(todos) != 1 || todos[0].Kind != TodoLeave {
					break
				}
				recs, err := w.s.Leave(todos[0])
				w.must(kong, recs, err)
			}
			todos := w.s.Next()
			if len(todos) != 1 || todos[0].Node.ID != "glue" {
				t.Fatalf("todos: %+v", todos)
			}
			if !tc.asks {
				if todos[0].Kind != TodoWork {
					t.Fatalf("the script does not simply run: %+v", todos[0])
				}
				return
			}
			if todos[0].Kind != TodoFirst || !todos[0].Script {
				t.Fatalf("the user is not asked for the script: %+v", todos[0])
			}
			w.must(kong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordWait, Wait: &agentproto.FlowWait{Visit: todos[0].Visit, For: agentproto.FlowWaitFirst}}}, nil)
			if todos := w.s.Next(); len(todos) != 0 {
				t.Fatalf("it waits for the user: %+v", todos)
			}
			recs, err := w.s.Answer(todos[0].Visit, agentproto.FlowExitOK, "", nil, nil)
			w.must(you, recs, err)
			if todos = w.s.Next(); len(todos) != 1 || todos[0].Kind != TodoWork {
				t.Fatalf("after the yes the script runs: %+v", todos)
			}
			w.checkReplay()
		})
	}
}
