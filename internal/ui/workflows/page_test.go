//go:build !ios && !android

package workflows

import (
	"testing"

	"kong/internal/agentsvc/flow"
)

// Every text Kong wrote for the Workflows that come with it shows in the
// app's language: a new node or a reworded sentence there has to be added to
// the words of kit.FlowWord too.
func TestTheWordsOfTheBuiltInWorkflowsAreAllKnown(t *testing.T) {
	missing := func(where, s string) {
		if s != "" && say(tx, s) == s {
			t.Errorf("%s: no words for %q", where, s)
		}
	}
	for _, tpl := range flow.BuiltIn() {
		missing(tpl.ID, tpl.Name)
		missing(tpl.ID, tpl.About)
		for _, n := range tpl.Drawing.Nodes {
			at := tpl.ID + "/" + n.ID
			missing(at, n.Name)
			missing(at, n.Work)
			for _, c := range n.Holds {
				missing(at, c.Words)
			}
			if n.Needed != nil {
				missing(at, n.Needed.Words)
			}
			for _, e := range n.Exits {
				missing(at, e.Name)
			}
		}
		for _, w := range tpl.Drawing.Wires {
			missing(tpl.ID+"/"+w.ID, w.Why)
		}
	}
}

func TestThePageShowsTheWorkflowsOfKong(t *testing.T) {
	a := newFakeApp()
	s := showPage(t, a, 1280, 800)
	s.has(tx.FlowTitle(), tx.FlowListBuiltIn(), tx.FlowWordDevelopment(), tx.FlowWordSmallFix(), tx.FlowWordResearch(), tx.FlowWordWriting(), tx.FlowWordReport(), tx.FlowStart())
	s.hasNot(tx.FlowListRunning(), tx.FlowListOver())
	b := s.ctl.board
	if b == nil || b.node("plan") == nil {
		t.Fatalf("the first Workflow is not on the canvas: %+v", s.ctl.at)
	}
	// Laid out from left to right, with the two judges one above the other.
	order := []string{"start", "plan", "agree", "build", "check", "review", "join", "accept", "merge", "end"}
	for i := 1; i < len(order); i++ {
		if before, after := b.node(order[i-1]), b.node(order[i]); before.x+before.w > after.x {
			t.Errorf("%s (%.0f..%.0f) does not stand left of %s (%.0f)", order[i-1], before.x, before.x+before.w, order[i], after.x)
		}
	}
	if review, look := b.node("review"), b.node("look"); review.x != look.x || review.y == look.y {
		t.Errorf("review at %.0f,%.0f and look at %.0f,%.0f do not share a column", review.x, review.y, look.x, look.y)
	}
	s.shot("workflow-development")
}
