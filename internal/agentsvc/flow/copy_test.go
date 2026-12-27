//go:build !ios && !android

package flow

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// twoWays draws a -> (b1 -> c1 | b2) -> join -> end, where c1 judges b1.
func twoWays() agentproto.FlowDrawing {
	var b draft
	b.node(startNode)
	b.node(agent("a", "A", "a", ""))
	b.node(agent("b1", "B1", "b", ""))
	b.node(agent("b2", "B2", "b", ""))
	b.node(agentproto.FlowNode{ID: "c1", Kind: agentproto.FlowNodeCheck, Name: "C1", Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactCommand, Command: "true"}}})
	b.node(agentproto.FlowNode{ID: "join", Kind: agentproto.FlowNodeJoin, Name: "Join"})
	b.node(endNode)
	b.chain("start", "a", "b1", "c1", "join", "end")
	b.wire("a", agentproto.FlowExitOK, "b2")
	b.wire("b2", agentproto.FlowExitOK, "join")
	b.wire("c1", agentproto.FlowExitNo, "b1")
	return b.d
}

// The copy of a visit is told as it stands. Work that does not merge is its
// session's again, and work that came in waits for nothing.
func TestACopyIsToldAsItStands(t *testing.T) {
	w := newWorld(t, twoWays(), true)
	w.work = func(node string, round int) (string, *agentproto.FlowVerdict) {
		if node == "b1" {
			return "", nil
		}
		return agentproto.FlowWorkDone, nil
	}
	w.run(100)
	id := w.s.NodeState("b1").Visit
	visit := func() agentproto.FlowVisit { v, _ := w.s.Visit(id); return v }
	tell := func(recs ...agentproto.FlowRecord) { t.Helper(); w.must(kong, recs, nil) }
	of := func(c agentproto.FlowCopy) agentproto.FlowRecord {
		c.Visit, c.Folder, c.Branch = id, "/copies/b1", "kong/run-b1"
		return agentproto.FlowRecord{Kind: agentproto.FlowRecordCopy, Copy: &c}
	}
	done := agentproto.FlowRecord{Kind: agentproto.FlowRecordWork, Work: &agentproto.FlowWork{Visit: id, State: agentproto.FlowWorkDone, Text: "Built."}}
	wait := func(until int64) agentproto.FlowRecord {
		return agentproto.FlowRecord{Kind: agentproto.FlowRecordWait, Wait: &agentproto.FlowWait{Visit: id, For: agentproto.FlowWaitFolder, Text: "busy", UntilMs: until}}
	}

	tell(of(agentproto.FlowCopy{}))
	if v := visit(); v.Copy == nil || v.Copy.Folder != "/copies/b1" || v.Copy.In || v.Work != agentproto.FlowWorkStarted {
		t.Fatalf("a new copy: %+v, its work is %s", v.Copy, v.Work)
	}
	tell(agentproto.FlowRecord{Kind: agentproto.FlowRecordWork, Work: &agentproto.FlowWork{Visit: id, State: agentproto.FlowWorkStarted, Nudges: 1}})
	tell(done, of(agentproto.FlowCopy{Conflicts: []string{"login.go"}}))
	if v := visit(); v.Work != agentproto.FlowWorkStarted || v.Nudges != 0 || !slices.Equal(v.Copy.Conflicts, []string{"login.go"}) {
		t.Fatalf("after a conflict: %+v, its work is %s", v.Copy, v.Work)
	}

	// A wait with a time is Kong's, one without is the user's.
	tell(done, wait(w.now+60_000))
	if v := visit(); v.State == agentproto.FlowNodeAsking || w.s.Summary().State == agentproto.FlowWaiting {
		t.Fatalf("the node stands at %s, the run at %s", v.State, w.s.Summary().State)
	}
	tell(wait(0))
	if v := visit(); v.State != agentproto.FlowNodeAsking || w.s.Summary().State != agentproto.FlowWaiting {
		t.Fatalf("the node stands at %s, the run at %s", v.State, w.s.Summary().State)
	}
	tell(of(agentproto.FlowCopy{In: true, Commit: "c0ffee"}))
	if v := visit(); v.Wait != nil || v.Work != agentproto.FlowWorkDone || !v.Copy.In || v.Copy.Commit != "c0ffee" || len(v.Copy.Conflicts) != 0 {
		t.Fatalf("after it came in: %+v, waits for %+v, its work is %s", v.Copy, v.Wait, v.Work)
	}
	w.run(100)
	if w.s.Phase() != agentproto.FlowOver {
		t.Fatalf("the run stands at %v", w.active())
	}
	// What is over is told too, and moves nothing.
	tell(of(agentproto.FlowCopy{Conflicts: []string{"login.go"}}))
	if v := visit(); v.Work != agentproto.FlowWorkDone || w.s.Phase() != agentproto.FlowOver {
		t.Fatalf("a visit that is over: its work is %s", v.Work)
	}
	w.checkReplay()

	if err := w.commit(kong, agentproto.FlowRecord{Kind: agentproto.FlowRecordCopy, Copy: &agentproto.FlowCopy{Visit: "nobody"}}); !errors.Is(err, ErrRefused) {
		t.Fatalf("the copy of a visit that is not there: %v", err)
	}
}

// While another way waits at the Join, a node beside it can be counted as
// passed and run once more: the run has not moved on from it.
func TestANodeBesideAWayThatWaitsAtTheJoinCanStillBeJudged(t *testing.T) {
	stuck := func(t *testing.T) *world {
		w := newWorld(t, twoWays(), true)
		w.fact = func(string, int, int) (bool, string) { return false, "FAIL" }
		w.work = func(node string, round int) (string, *agentproto.FlowVerdict) {
			if node == "b1" && round == 2 {
				return "", nil
			}
			return agentproto.FlowWorkDone, nil
		}
		w.run(100)
		if got := w.states("b1", "c1", "b2"); got != "b1:running/2 c1:failed/1 b2:done/1" || !slices.Contains(w.active(), "join") {
			t.Fatalf("before: %s, at %v", got, w.active())
		}
		return w
	}
	w := stuck(t)
	recs, err := w.s.Pass("c1", "It is right as it is.")
	w.must(you, recs, err)
	w.run(100)
	if w.s.Phase() != agentproto.FlowOver || strings.Contains(w.path(), "b12") {
		t.Fatalf("path: %s", w.path())
	}
	w.checkReplay()

	w = stuck(t)
	w.fact = func(string, int, int) (bool, string) { return true, "" }
	recs, err = w.s.Again("c1")
	w.must(you, recs, err)
	w.run(100)
	if w.s.Phase() != agentproto.FlowOver {
		t.Fatalf("judged again, the run stands at %v: %s", w.active(), w.path())
	}
	w.checkReplay()
}
