package agentproto

import "testing"

// What came of a run is what its last worker left, with what was done with it
// afterwards, and is known once the run reached an end.
func TestFlowOutcomeIsWhatWasMadeAndWhatBecameOfIt(t *testing.T) {
	d := line()
	d.Nodes = append(d.Nodes, FlowNode{ID: "ask", Kind: FlowNodeAsk, Name: "Look at it"}, FlowNode{ID: "merge", Kind: FlowNodeAgent, Name: "Merge", Reaches: true})
	build := SessionRef{SessionID: "s-build"}
	f := Flow{FlowSummary: FlowSummary{State: FlowOver}, Drawing: d, Visits: []FlowVisit{
		{ID: "v1", Node: "start"},
		{ID: "v2", Node: "a", From: "v1", Text: "A first try."},
		{ID: "v3", Node: "check", From: "v2", Exit: FlowExitNo, Facts: []FlowFact{{}}},
		{ID: "v4", Node: "a", From: "v3", Text: "## Sign in works\nWith a passkey.", Session: &build},
		{ID: "v5", Node: "check", From: "v4", Facts: []FlowFact{{OK: true}}},
		{ID: "v6", Node: "ask", From: "v5", Text: "Fine."},
		{ID: "v7", Node: "merge", From: "v6", Text: "Merged into main. All is well.", Shown: &FlowShown{Short: "Merged into main"}},
		{ID: "v8", Node: "end", From: "v7"},
	}, Nodes: []FlowNodeState{{Node: "check", Visit: "v5", State: FlowNodeDone}}}
	out, ok := f.Outcome()
	if !ok || out.Short != "Sign in works" || out.Whole != f.Visits[3].Text || out.From != "a" || out.Session == nil || *out.Session != build {
		t.Fatalf("what was made: %v %+v", ok, out)
	}
	if len(out.After) != 1 || out.After[0] != (FlowAfter{Node: "merge", Name: "Merge", Text: "Merged into main"}) || out.Checks != 1 {
		t.Fatalf("what became of it: %+v, %d checks", out.After, out.Checks)
	}

	// The user ended it, it goes on, or it left nothing to show.
	stopped, on, bare := f, f, f
	stopped.EndedHow, on.State = FlowStopped, FlowRunning
	bare.Visits = []FlowVisit{{ID: "v1", Node: "start"}, {ID: "v2", Node: "end", From: "v1"}}
	for name, f := range map[string]Flow{"stopped": stopped, "going on": on, "with nothing made": bare} {
		if out, ok := f.Outcome(); ok {
			t.Errorf("a run %s has the outcome %+v", name, out)
		}
	}
}

// reviewed is a review that ended: two readers found something, a third put it
// together into two findings, and the user answered with exit. took are the
// findings the node after that was given.
func reviewed(exit string, took ...FlowFinding) Flow {
	one, two := FlowFinding{Key: "one", Text: "It hits the wrong item."}, FlowFinding{Key: "two", Text: "It says nothing."}
	both := []FlowFinding{one, two}
	d := FlowDrawing{Nodes: []FlowNode{
		{ID: "scope", Kind: FlowNodeAgent, Name: "Take in the change", Plans: true}, {ID: "read", Kind: FlowNodeReview, Name: "Read it"}, {ID: "verify", Kind: FlowNodeReview, Name: "Try to disprove"},
		{ID: "decide", Kind: FlowNodeAsk, Name: "You decide", Exits: []FlowExit{{ID: FlowExitOK, Name: "Fix these"}, {ID: "enough", Name: "That is all"}}},
		{ID: "fix", Kind: FlowNodeAgent, Name: "Fix"}, {ID: "end", Kind: FlowNodeEnd, Name: "Reviewed"},
	}}
	f := Flow{FlowSummary: FlowSummary{State: FlowOver}, Drawing: d, Visits: []FlowVisit{
		{ID: "v1", Node: "scope", Exit: FlowExitOK, Text: "Five files changed.", Shown: &FlowShown{Short: "The change will be read", Items: []FlowItem{{Text: "Read every file"}}}},
		{ID: "v2", Node: "read", From: "v1", Exit: FlowExitNo, Text: "Something.", Findings: []FlowFinding{one, {Key: "wrong", Text: "It leaks."}}},
		{ID: "v3", Node: "verify", From: "v2", Exit: FlowExitNo, Text: "Two of three hold.", Findings: both, Given: []FlowFinding{one}},
		{ID: "v4", Node: "decide", From: "v3", Exit: exit, Given: both},
	}}
	last := "v4"
	if exit == FlowExitOK {
		f.Visits = append(f.Visits, FlowVisit{ID: "v5", Node: "fix", From: "v4", Exit: FlowExitOK, Text: "It hits the right item now.", Given: took})
		last = "v5"
	}
	f.Visits = append(f.Visits, FlowVisit{ID: "v9", Node: "end", From: last, Given: both})
	return f
}

// What the user left open is not called settled, and a review that made
// nothing is what its last reader says, not the plan for reading.
func TestFlowOutcomeSaysWhatWasLeftOpen(t *testing.T) {
	keys := func(all []FlowFinding) (out string) {
		for _, x := range all {
			out += x.Key + " "
		}
		return out
	}
	out, ok := reviewed("enough").Outcome()
	if !ok || out.Short != "Two of three hold." || len(out.Items) != 0 {
		t.Fatalf("a review that made nothing: %v %+v", ok, out)
	}
	if keys(out.Left) != "one two " || out.Settled != 1 {
		t.Errorf("the user ended it: %q left, %d settled", keys(out.Left), out.Settled)
	}
	both := reviewed("enough").Visits[3].Given
	if out, _ = reviewed(FlowExitOK, both...).Outcome(); out.Short != "It hits the right item now." || len(out.Left) != 0 || out.Settled != 3 {
		t.Errorf("all of it fixed: %q, %q left, %d settled", out.Short, keys(out.Left), out.Settled)
	}
	if out, _ = reviewed(FlowExitOK, both[0]).Outcome(); keys(out.Left) != "two " || out.Settled != 2 {
		t.Errorf("one of two picked: %q left, %d settled", keys(out.Left), out.Settled)
	}
	f := reviewed("enough")
	if said := f.Answered(f.Visits[3]); said != "That is all" {
		t.Errorf("the answer reads %q", said)
	}
	if said := f.Answered(f.Visits[2]); said != "" {
		t.Errorf("a reader answered %q", said)
	}
}
