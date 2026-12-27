//go:build !ios && !android

package flow

import (
	"testing"

	"kong/internal/agentproto"
)

func spentRec(visit string, tokens, ms int64) agentproto.FlowRecord {
	return agentproto.FlowRecord{Kind: agentproto.FlowRecordSpent, Spent: &agentproto.FlowSpent{Visit: visit, WorkMs: ms, Use: agentproto.ModelUse{Calls: 1, Tokens: tokens, Input: tokens - 10, Cached: tokens / 2, Output: 10}}}
}

// What the turns of a node used is counted in the round it was for, and for
// the run as a whole, also once that round, or the run, is over.
func TestARunCountsWhatItsRoundsUse(t *testing.T) {
	w := newWorld(t, smallFix().Drawing, true)
	w.fact = func(node string, _, round int) (bool, string) { return node != "check" || round > 1, "FAIL" }
	w.answer = func(string, int, bool) string { return "" }
	w.run(50)
	var rounds []string
	for _, v := range w.s.Visits() {
		if v.Node == "build" {
			rounds = append(rounds, v.ID)
		}
	}
	if len(rounds) != 2 {
		t.Fatalf("build went round %d times: %s", len(rounds), w.story())
	}
	w.must(kong, []agentproto.FlowRecord{spentRec(rounds[0], 1000, 60_000), spentRec(rounds[0], 500, 30_000), spentRec(rounds[1], 200, 5_000)}, nil)
	if err := w.commit(kong, spentRec("v99", 1, 1)); err == nil {
		t.Error("a turn was counted for a visit that never was")
	}
	recs, err := Act(w.s, agentproto.FlowAct{Do: agentproto.FlowDoEnd}, "")
	w.must(you, recs, err)
	w.must(kong, []agentproto.FlowRecord{spentRec(rounds[1], 50, 1_000)}, nil)
	first, _ := w.s.Visit(rounds[0])
	second, _ := w.s.Visit(rounds[1])
	if want := (agentproto.ModelUse{Calls: 2, Tokens: 1500, Input: 1480, Cached: 750, Output: 20}); first.Use != want || first.WorkMs != 90_000 {
		t.Errorf("round 1: %+v, %d ms", first.Use, first.WorkMs)
	}
	if second.Use.Tokens != 250 || second.WorkMs != 6_000 {
		t.Errorf("round 2: %+v, %d ms", second.Use, second.WorkMs)
	}
	if f := w.s.View(); f.Use.Tokens != 1750 || f.Use.Calls != 4 || f.State != agentproto.FlowOver {
		t.Errorf("the run: %+v, %s", f.Use, f.State)
	}
	if limit := (agentproto.FlowRecord{Kind: agentproto.FlowRecordLimit, Limit: &agentproto.FlowLimit{Tokens: 1 << 40}}); w.commit(you, limit) == nil {
		t.Error("a run that is over took a limit")
	}
	w.checkReplay()
}

// A limit is the user's to set, ahead of what was used. Once they were asked
// and let the run go on, it has none.
func TestARunAsksAtItsLimitOnce(t *testing.T) {
	w := newWorld(t, smallFix().Drawing, true)
	w.work = func(string, int) (string, *agentproto.FlowVerdict) { return "", nil }
	w.run(50)
	build := w.s.NodeState("build").Visit
	limit := func(n int64) error {
		recs, err := Act(w.s, agentproto.FlowAct{Do: agentproto.FlowDoLimit, Tokens: n}, "")
		if err != nil {
			return err
		}
		return w.commit(you, recs...)
	}
	if _, reached := w.s.Reaches(agentproto.ModelUse{Tokens: 1 << 40}); reached {
		t.Error("a run without a limit reached it")
	}
	w.must(kong, []agentproto.FlowRecord{spentRec(build, 400, 0)}, nil)
	for _, bad := range []int64{-1, 1, 400} {
		if limit(bad) == nil {
			t.Errorf("a limit of %d after 400 was taken", bad)
		}
	}
	if err := limit(1000); err != nil {
		t.Fatal(err)
	}
	if got := w.s.View().Limit; got != 1000 {
		t.Errorf("the run shows %d", got)
	}
	if _, reached := w.s.Reaches(agentproto.ModelUse{Tokens: 599}); reached {
		t.Error("reached too early")
	}
	if at, reached := w.s.Reaches(agentproto.ModelUse{Tokens: 600}); !reached || at != 1000 {
		t.Errorf("reached %v at %d", reached, at)
	}
	pause := agentproto.FlowRecord{Kind: agentproto.FlowRecordPause, Pause: &agentproto.FlowPause{}}
	resume := agentproto.FlowRecord{Kind: agentproto.FlowRecordResume, Resume: &agentproto.FlowResume{}}
	// A pause for another reason leaves the limit.
	w.must(you, []agentproto.FlowRecord{pause, resume}, nil)
	if w.s.View().Limit != 1000 {
		t.Error("a pause of the user's own took the limit away")
	}
	w.must(kong, []agentproto.FlowRecord{spentRec(build, 700, 0), pause}, nil)
	if _, reached := w.s.Reaches(agentproto.ModelUse{Tokens: 1}); reached {
		t.Error("a paused run asks again")
	}
	w.must(you, []agentproto.FlowRecord{resume}, nil)
	if _, reached := w.s.Reaches(agentproto.ModelUse{Tokens: 1 << 40}); reached || w.s.View().Limit != 0 {
		t.Errorf("after the yes it still has a limit of %d", w.s.View().Limit)
	}
	if err := limit(5000); err != nil {
		t.Fatal(err)
	}
	if err := limit(0); err != nil || w.s.View().Limit != 0 {
		t.Errorf("a limit taken away: %v, %d", err, w.s.View().Limit)
	}
	w.checkReplay()
}

// A check and a script cost no tokens, and the time they took shows. What
// they waited for others is not their time.
func TestACheckAndAScriptShowTheirTime(t *testing.T) {
	check := func(kinds ...string) agentproto.FlowNode {
		n := agentproto.FlowNode{ID: "n", Kind: agentproto.FlowNodeCheck}
		for _, k := range kinds {
			n.Holds = append(n.Holds, agentproto.FlowCondition{Kind: k})
		}
		return n
	}
	glue := agentproto.FlowNode{ID: "n", Kind: agentproto.FlowNodeScript, Script: &agentproto.FlowScript{Code: "1"}}
	step := func(call string, from, to int64) agentproto.FlowStep {
		return agentproto.FlowStep{Call: call, AtMs: from, EndedMs: to}
	}
	done := visit{id: "v", node: "n", enteredMs: 1000, leftMs: 9000}
	with := func(change func(*visit)) visit { v := done; change(&v); return v }
	for name, c := range map[string]struct {
		node agentproto.FlowNode
		v    visit
		want int64
	}{
		"commands":            {check(agentproto.FlowFactCommand, agentproto.FlowFactItems, agentproto.FlowFactRule), done, 8000},
		"the code host":       {check(agentproto.FlowFactCommand, agentproto.FlowFactRequest), done, 0},
		"the clock":           {check(agentproto.FlowFactTime), done, 0},
		"an event":            {check(agentproto.FlowFactEvent), done, 0},
		"under way":           {check(agentproto.FlowFactCommand), with(func(v *visit) { v.leftMs = 0 }), 0},
		"skipped":             {check(agentproto.FlowFactCommand), with(func(v *visit) { v.skipped = true }), 0},
		"called off":          {check(agentproto.FlowFactCommand), with(func(v *visit) { v.off = true }), 0},
		"an agent":            {agentproto.FlowNode{ID: "n", Kind: agentproto.FlowNodeAgent}, done, 0},
		"a node that is gone": {agentproto.FlowNode{ID: "other", Kind: agentproto.FlowNodeCheck}, done, 0},
		"a script":            {glue, with(func(v *visit) { v.steps = []agentproto.FlowStep{step("run", 1000, 4000)} }), 8000},
		"a script that waited": {glue, with(func(v *visit) {
			v.steps = []agentproto.FlowStep{step("ask", 1000, 4000), step("agent", 4000, 5000), step("wait", 5000, 7000)}
		}), 2000},
		"a script side by side": {glue, with(func(v *visit) {
			v.steps = []agentproto.FlowStep{step("agent", 1000, 8000), step("agent", 1000, 8000), step("ask", 8000, 0)}
		}), 0},
	} {
		s := &State{drawing: agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{c.node}}}
		if got := s.machineMs(&c.v); got != c.want {
			t.Errorf("%s: %d ms, want %d", name, got, c.want)
		}
	}
}

func TestASessionWorksForTheVisitItWasGivenLast(t *testing.T) {
	s := &State{visits: []*visit{
		{id: "v1", session: &agentproto.SessionRef{SessionID: "s"}},
		{id: "v2", session: &agentproto.SessionRef{SessionID: "s", Device: "hostid:game"}},
	}}
	if v, ok := s.Spender("s"); !ok || v != "v2" {
		t.Fatalf("it works for %q", v)
	}
	if _, ok := s.Spender("t"); ok {
		t.Fatal("a chat that works for nothing")
	}
}
