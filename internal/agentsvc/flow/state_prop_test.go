//go:build !ios && !android

package flow

import (
	"errors"
	"slices"
	"strconv"
	"testing"

	"pgregory.net/rapid"

	"kong/internal/agentproto"
)

// drawDrawing draws a Workflow that adds up: a way from Start to an End
// through single nodes and through ways side by side that a Join takes in,
// with ways back from its judges, drawn or left to the default.
func drawDrawing(t *rapid.T) agentproto.FlowDrawing {
	var b draft
	n := 0
	id := func(prefix string) string {
		n++
		return prefix + strconv.Itoa(n)
	}
	var workers []string // Agent nodes on the main way so far
	single := func(inWay bool) string {
		kind := rapid.SampledFrom([]string{"agent", "agent", "check", "review", "ask", "wait", "script"}).Draw(t, "kind")
		var node agentproto.FlowNode
		cond := agentproto.FlowCondition{Kind: agentproto.FlowFactCommand, Command: "true", Words: "It passes"}
		switch kind {
		case "agent":
			node = agent(id("a"), "Agent", "Do it.", "")
			if rapid.Bool().Draw(t, "holds") {
				node.Holds = []agentproto.FlowCondition{cond}
			}
			node.Reaches = rapid.IntRange(0, 5).Draw(t, "reaches") == 0
		case "check":
			node = agentproto.FlowNode{ID: id("c"), Kind: agentproto.FlowNodeCheck, Name: "Check", Holds: []agentproto.FlowCondition{cond, cond}[:rapid.IntRange(1, 2).Draw(t, "conds")]}
		case "review":
			node = review(id("r"), "Review", "Judge it.", "")
		case "ask":
			node = ask(id("q"), "Ask", "Is it good?", "")
		case "wait":
			node = agentproto.FlowNode{ID: id("w"), Kind: agentproto.FlowNodeWait, Name: "Wait", Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactTime, AfterMs: 1000}}}
		case "script":
			node = agentproto.FlowNode{ID: id("s"), Kind: agentproto.FlowNodeScript, Name: "Script", Script: &agentproto.FlowScript{Code: "return 1"}}
		}
		if rapid.IntRange(0, 4).Draw(t, "needed") == 0 {
			node.Needed = &agentproto.FlowCondition{Kind: agentproto.FlowFactRule, Rule: "true", Words: "It matters"}
		}
		node.Off = rapid.IntRange(0, 7).Draw(t, "off") == 0 && node.Kind != agentproto.FlowNodeJoin
		b.node(node)
		// A way back for its "no", drawn or left to the default.
		if len(workers) > 0 && slices.Contains(agentproto.FlowExitsOf(node), agentproto.FlowExitNo) && rapid.Bool().Draw(t, "wayBack") {
			b.wire(node.ID, agentproto.FlowExitNo, rapid.SampledFrom(workers).Draw(t, "backTo"))
			if rapid.IntRange(0, 3).Draw(t, "second") == 0 && len(workers) > 1 {
				if other := rapid.SampledFrom(workers).Draw(t, "backTo2"); other != b.d.Wires[len(b.d.Wires)-1].To {
					b.wire(node.ID, agentproto.FlowExitNo, other, "Another reason")
				}
			}
		}
		if node.Kind == agentproto.FlowNodeAgent && !inWay {
			workers = append(workers, node.ID)
		}
		return node.ID
	}
	b.node(startNode)
	last := "start"
	// The way begins with an agent, so there is always somewhere to go back to.
	first := agent(id("a"), "First", "Begin.", "")
	first.Plans = rapid.Bool().Draw(t, "plans")
	b.node(first)
	b.chain(last, first.ID)
	last, workers = first.ID, append(workers, first.ID)
	for range rapid.IntRange(1, 6).Draw(t, "segments") {
		if rapid.IntRange(0, 3).Draw(t, "fork") > 0 {
			next := single(false)
			b.chain(last, next)
			last = next
			continue
		}
		// Ways side by side, each one or two nodes long, into a Join.
		join := agentproto.FlowNode{ID: id("j"), Kind: agentproto.FlowNodeJoin, Name: "Join"}
		var ends []string
		ways := rapid.IntRange(2, 3).Draw(t, "ways")
		for range ways {
			at := single(true)
			b.wire(last, agentproto.FlowExitOK, at)
			if rapid.Bool().Draw(t, "long") {
				next := single(true)
				b.chain(at, next)
				at = next
			}
			ends = append(ends, at)
		}
		b.node(join)
		for _, e := range ends {
			b.chain(e, join.ID)
		}
		if rapid.Bool().Draw(t, "joinBack") {
			b.wire(join.ID, agentproto.FlowExitNo, rapid.SampledFrom(workers).Draw(t, "joinBackTo"))
		}
		last = join.ID
	}
	if rapid.Bool().Draw(t, "end") {
		b.node(endNode)
		b.chain(last, "end")
	}
	return b.d
}

func TestDrawnWorkflowsAddUpAndComeToTheirEnd(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		d := drawDrawing(t)
		if marks := d.Marks(); len(marks) > 0 {
			t.Fatalf("the drawing does not add up: %+v", marks)
		}
		// With everything holding, a flow comes to its end by itself.
		w := newWorld(t, d, true)
		if !w.run(2000) || w.s.Phase() != agentproto.FlowOver {
			t.Fatalf("with everything holding it did not end: %s; at %v", w.path(), w.active())
		}
		for _, v := range w.s.Visits() {
			if v.Round != 1 {
				t.Fatalf("a second round without anything failing: %+v", v)
			}
		}
		w.checkReplay()
	})
}

// TestRandomHistoriesHoldTheInvariants runs random flows through random
// outcomes and random moves by hand, and holds them to the invariants of
// docs/specs/workflows.md 12 that the rules alone can keep.
func TestRandomHistoriesHoldTheInvariants(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		d := drawDrawing(t)
		w := newWorld(t, d, rapid.Bool().Draw(t, "worktree"))
		chance := func(label string, outOf int) bool { return rapid.IntRange(1, outOf).Draw(t, label) == 1 }
		w.fact = func(node string, cond, round int) (bool, string) {
			return !chance("factFails", 3), "--- FAIL: Test" + strconv.Itoa(rapid.IntRange(1, 3).Draw(t, "which"))
		}
		w.needed = func(string) bool { return !chance("notNeeded", 4) }
		w.work = func(node string, round int) (string, *agentproto.FlowVerdict) {
			n, _ := w.s.Graph().Node(node)
			switch {
			case chance("goesOn", 6):
				return "", nil
			case n.Kind == agentproto.FlowNodeReview && chance("findings", 3):
				return agentproto.FlowWorkDone, &agentproto.FlowVerdict{Reason: "Another reason", Findings: []agentproto.FlowFinding{
					{Key: "f" + strconv.Itoa(rapid.IntRange(1, 3).Draw(t, "finding")), Text: "Something is wrong.", Remark: chance("remark", 4)},
				}}
			case n.Kind == agentproto.FlowNodeAgent && chance("stuck", 8):
				return agentproto.FlowWorkStuck, nil
			case n.Kind == agentproto.FlowNodeScript && chance("failed", 5):
				return agentproto.FlowWorkFailed, nil
			}
			return agentproto.FlowWorkDone, nil
		}
		w.answer = func(node string, round int, first bool) string {
			switch {
			case chance("waits", 4):
				return ""
			case !first && chance("no", 3):
				return agentproto.FlowExitNo
			}
			return agentproto.FlowExitOK
		}
		nodes := []string{"ghost"}
		for _, n := range d.Nodes {
			nodes = append(nodes, n.ID)
		}
		refused := func(recs []agentproto.FlowRecord, err error) {
			if err != nil {
				if !errors.Is(err, ErrRefused) {
					t.Fatalf("a move by hand failed otherwise than by being refused: %v", err)
				}
				return
			}
			if err := w.commit(you, recs...); err != nil {
				t.Fatalf("a move the rules gave is refused when stored: %v", err)
			}
		}
		for step := range rapid.IntRange(1, 40).Draw(t, "steps") {
			if !w.run(3000) {
				t.Fatalf("step %d: it never came to rest: %s", step, w.path())
			}
			checkInvariants(t, w)
			node := rapid.SampledFrom(nodes).Draw(t, "node")
			switch rapid.IntRange(0, 10).Draw(t, "hand") {
			case 10:
				refused(w.s.Give(node, agentproto.FlowAgent{Agent: rapid.SampledFrom([]string{"", "codex", "other"}).Draw(t, "agent"), Computer: rapid.SampledFrom([]string{"", "win-1"}).Draw(t, "computer")}, ""))
			case 0:
				how := agentproto.FlowGoOn
				if rapid.Bool().Draw(t, "over") {
					how = agentproto.FlowStartOver
				}
				refused(w.s.Back(node, how, "Again.", w.s.AskedVisit("")))
			case 1:
				refused(w.s.Again(node))
			case 2:
				refused(w.s.Pass(node, ""))
			case 3:
				refused(w.s.Skip(node, ""))
			case 4:
				if asked := w.s.AskedVisit(""); asked != "" {
					refused(w.s.Answer(asked, rapid.SampledFrom([]string{agentproto.FlowExitOK, agentproto.FlowExitNo, "ghost"}).Draw(t, "exit"), "", nil, nil))
				}
			case 5:
				// Work that went on comes to its end.
				for _, v := range w.s.Visits() {
					if v.LeftMs == 0 && v.Session != nil && v.Wait == nil {
						rec := agentproto.FlowRecord{Kind: agentproto.FlowRecordWork, Work: &agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkDone}}
						if err := w.commit(kong, rec); err != nil {
							t.Fatalf("work that ends: %v", err)
						}
						break
					}
				}
			case 6:
				op := agentproto.FlowOpOff
				if rapid.Bool().Draw(t, "on") {
					op = agentproto.FlowOpOn
				}
				rec := agentproto.FlowRecord{Kind: agentproto.FlowRecordNodes, Nodes: &agentproto.FlowNodes{Ops: []agentproto.FlowOp{{Op: op, ID: node}}, Why: "For this piece of work."}}
				if err := w.commit(you, rec); err != nil && !errors.Is(err, ErrRefused) {
					t.Fatalf("switching a node: %v", err)
				}
			case 7:
				kind, body := agentproto.FlowRecordPause, agentproto.FlowRecord{Pause: &agentproto.FlowPause{}}
				if w.s.Phase() == agentproto.FlowPaused {
					kind, body = agentproto.FlowRecordResume, agentproto.FlowRecord{Resume: &agentproto.FlowResume{}}
				}
				body.Kind = kind
				if err := w.commit(you, body); err != nil && !errors.Is(err, ErrRefused) {
					t.Fatalf("pause or resume: %v", err)
				}
			}
		}
		w.run(3000)
		checkInvariants(t, w)
		w.checkReplay()
	})
}

func checkInvariants(t *rapid.T, w *world) {
	s := w.s
	visits := s.Visits()
	actives := 0
	rounds := map[string][]int{}
	busy := false
	for _, v := range visits {
		if v.LeftMs == 0 {
			actives++
			busy = busy || v.Wait != nil || v.Session != nil
		}
		// Ways that wait at a Join share a round until they leave together.
		node, _ := s.Graph().Node(v.Node)
		waitsAtJoin := node.Kind == agentproto.FlowNodeJoin && v.LeftMs == 0
		if !v.Off && v.Into == "" && v.How != agentproto.FlowAgain && !waitsAtJoin {
			rounds[v.Node] = append(rounds[v.Node], v.Round)
		}
	}
	// A flow that is over has nothing under way.
	if s.Phase() == agentproto.FlowOver && actives > 0 {
		t.Fatalf("over, with %d visits under way", actives)
	}
	// A flow that is not waiting, paused, or over has something running, or
	// Kong is deciding. It never stands still silently.
	if s.Phase() == agentproto.FlowRunning && len(s.Next()) == 0 && !busy && s.Stuck() == "" {
		t.Fatalf("it stands still silently: %s; at %v", w.path(), w.active())
	}
	// The passes through a node that count are numbered without gaps.
	for node, rs := range rounds {
		for i, r := range rs {
			if r != i+1 {
				t.Fatalf("rounds of %s: %v\n%s", node, rs, w.story())
			}
		}
	}
	for _, rec := range w.recs {
		m := rec.Move
		if m == nil {
			continue
		}
		// Every move back carries at least one finding, or was made by hand.
		if m.Back && !m.Hand && len(blocking(m.Findings)) == 0 {
			t.Fatalf("a move back without a finding: %+v", *m)
		}
		// Whoever counted a node as passed was the user.
		if m.Hand && rec.By.Kind != agentproto.IssueByPerson {
			t.Fatalf("a move by hand that nobody made: %+v", rec)
		}
	}
	for _, rec := range w.recs {
		if rec.Overrule != nil && rec.By.Kind != agentproto.IssueByPerson {
			t.Fatalf("a judge was overruled by %s", rec.By.Kind)
		}
	}
	// A flow that stopped for the user says where.
	if sum := s.Summary(); sum.State == agentproto.FlowWaiting && sum.Asks == "" {
		t.Fatalf("it waits for the user and does not say for what: %+v", sum)
	}
}
