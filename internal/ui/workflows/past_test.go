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
)

// Every change to a Workflow of the user's own is a version. The list shows
// what each changed and when; a press shows the Workflow as it was, which
// cannot be changed there; and bringing a version back is one change, which
// can be taken back.
func TestTheVersionsOfAWorkflow(t *testing.T) {
	a := newFakeApp()
	s := showOwn(t, a, flow.BuiltInDevelopment, 1280, 800)
	b := func() *board { return s.ctl.board }
	// Three more versions: a node switched off, a node taken out, the first
	// switched on again.
	s.edit("review", toolSwitch)
	s.edit("agree", toolDelete)
	s.edit("review", toolSwitch)
	a.takeCalls()
	if own := s.own(); own.Version != 4 || b().node("agree") != nil || b().node("review").Off {
		t.Fatalf("the Workflow is at version %d", own.Version)
	}

	// The list: the newest first and marked, each with what it changed.
	s.choose(tx.FlowMore(), tx.FlowVersions())
	s.has(tx.FlowVersions(), tx.FlowVersionHint(), tx.FlowVersionN(4), tx.FlowVersionN(3), tx.FlowVersionN(2), tx.FlowVersionNow(),
		tx.FlowChangedOn(), tx.FlowChangedRemoved(), tx.FlowChangedOff())
	s.hasNot(tx.FlowVersionBack())
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("reading the versions was counted as a change: %v", calls)
	}
	s.shot("past-list")

	// A press shows the second version: the node that was taken out is there
	// and the other is off. Nothing of it can be changed, and the strip
	// offers no start.
	s.press(tx.FlowVersionN(2))
	if !b().looksBack() || b().node("agree") == nil || !b().node("review").Off || b().ed.can {
		t.Fatalf("looking at version 2 the canvas has agree: %v, and can be changed: %v", b().node("agree") != nil, b().ed.can)
	}
	s.has(tx.FlowVersionLooking(2), tx.FlowVersionBack())
	if s.offered(tx.FlowStart()) || s.offered(tx.FlowUndo()) || s.offers("agree") != "" {
		t.Errorf("an earlier version offers Start: %v, undo: %v, and on a node %q", s.offered(tx.FlowStart()), s.offered(tx.FlowUndo()), s.offers("agree"))
	}
	s.shot("past-looking")
	// A node of it is read in its panel, and the list comes back behind it.
	s.pressNode("agree")
	s.has(tx.FlowWordYouAgree())
	s.hasNot(tx.FlowVersionBack(), tx.FlowEditDelete())
	s.press(tx.FlowPanelClose())
	s.has(tx.FlowVersionBack())
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("looking at a version called %v", calls)
	}
	// The newest is the Workflow as it is.
	s.press(tx.FlowVersionN(4))
	if b().looksBack() || b().node("agree") != nil || !b().ed.can {
		t.Fatal("the newest version is not the Workflow as it is")
	}
	s.hasNot(tx.FlowVersionBack())
	// Looking back takes nothing away from what can be undone.
	if !s.offered(tx.FlowUndo()) {
		t.Error("after looking at an earlier version nothing can be undone")
	}

	// Bringing version 2 back is the fifth version, with the drawing of the
	// second. The list is shut and the canvas can be changed again.
	s.press(tx.FlowVersionN(2))
	s.press(tx.FlowVersionBack())
	if got := s.kept(); got != fmt.Sprintf(changedBack, 2) {
		t.Fatalf("bringing a version back was kept as %q", got)
	}
	own := s.own()
	if own.Version != 5 || b().past != nil || b().node("agree") == nil || !b().node("review").Off || !b().ed.can {
		t.Fatalf("after bringing it back: version %d, list open: %v", own.Version, b().past != nil)
	}
	if _, ok := own.Drawing.Node("agree"); !ok {
		t.Fatal("the computer's Workflow lacks the node that came back")
	}
	if !s.offered(tx.FlowStart()) {
		t.Error("the Workflow that came back cannot be started")
	}
	// It is taken back like any change.
	s.press(tx.FlowUndo())
	if got := s.kept(); got != changedUndone || b().node("agree") != nil || b().node("review").Off {
		t.Fatalf("taking it back was kept as %q", got)
	}

	// The list says so in the reader's words, also for what an agent wrote.
	home := a.homes[devRemote]
	home.past[own.ID][0].Changed = "Saved by Codex."
	s.choose(tx.FlowMore(), tx.FlowVersions())
	s.has(tx.FlowVersionN(6), tx.FlowChangedUndone(), tx.FlowChangedBack(2), "Saved by Codex.")
	s.shot("past-after")

	// A change made while the list is open is a version in it.
	s.edit("review", toolSwitch)
	s.kept()
	s.settle()
	s.has(tx.FlowVersionN(7))
	// Shutting the list while an earlier version shows brings the Workflow
	// back as it is.
	s.press(tx.FlowVersionN(3))
	if !b().looksBack() {
		t.Fatal("version 3 is not looked at")
	}
	s.Key(0, ui.KeyEscape)
	s.settle()
	if b().past != nil || b().looksBack() || !b().node("review").Off || !b().ed.can {
		t.Fatalf("after the list was shut: open %v, review off %v", b().past != nil, b().node("review").Off)
	}
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("shutting the list called %v", calls)
	}

	// One of Kong's has no versions to offer.
	s.press(tx.FlowWordReport())
	if got := s.menuLines(tx.FlowMore()); slices.Contains(got, tx.FlowVersions()) || slices.Contains(got, tx.FlowEditDelete()) {
		t.Errorf("a Workflow of Kong offers %v", got)
	}
}

// What a version changed is said in the reader's language for everything
// the app writes, and a sentence the app does not know stands as written.
func TestWhatAVersionChangedIsSaid(t *testing.T) {
	for _, words := range []string{changedWords, changedCode, changedGrants, changedExits, changedMoved, changedTidied, changedOff, changedOn, changedRemoved, changedAdded,
		changedWired, changedCut, changedName, changedWork, changedHolds, changedAsks, changedWay, changedMeta, changedNew, changedCopied, changedUndone, changedRedone,
		changedKept, changedField, changedKind, changedFromRun, fmt.Sprintf(changedBack, 12)} {
		if got := changedSay(tx, words); got == words || got == "" {
			t.Errorf("%q is shown as it is kept", words)
		}
	}
	if got := changedSay(tx, fmt.Sprintf(changedBack, 12)); got != tx.FlowChangedBack(12) {
		t.Errorf("bringing version 12 back is said as %q", got)
	}
	for _, words := range []string{"Saved by Codex.", "Brought back version 12. And more.", "Brought back version x."} {
		if got := changedSay(tx, words); got != words {
			t.Errorf("%q is said as %q", words, got)
		}
	}
}

// A run is kept as a Workflow of the user's own, with the nodes and wires
// it came to have.
func TestARunIsKeptAsAWorkflow(t *testing.T) {
	a := newFakeApp()
	home := a.homes[devRemote]
	d := released()
	home.start("run-1", agentproto.FlowStart{Name: "Ship 0.3", Wanted: "Ship 0.3", Template: flow.BuiltInSmallFix, Drawing: d, Project: kongProject, Folder: "/work/kong-wf", Worktree: true}, play("release"))
	s := showPage(t, a, 1280, 800)
	if s.ctl.at.run != "run-1" {
		t.Fatalf("the page shows %+v", s.ctl.at)
	}
	s.press(tx.FlowMore())
	s.shot("menu-run")
	s.line(tx.FlowKeepRun())
	calls := a.takeCalls()
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "template.save ") || !strings.HasSuffix(calls[0], `"changed":"`+changedFromRun+`"}`) {
		t.Fatalf("keeping the run called %v", calls)
	}
	own := s.own()
	if own.Name != tx.FlowCopyName(tx.FlowWordSmallFix()) || len(own.Drawing.Nodes) != len(d.Nodes) || len(own.Drawing.Wires) != len(d.Wires) || own.BuiltIn {
		t.Fatalf("the Workflow that was kept is %q with %d nodes", own.Name, len(own.Drawing.Nodes))
	}
	if got := s.ctl.Place(); got != "workflow\n"+devRemote+"\n"+own.ID {
		t.Fatalf("after keeping the run the page shows %q", got)
	}
}

// On the phone the versions are a sheet over the list of nodes: a press
// shows that version in the map and the list behind it, and the button under
// the list brings it back.
func TestTheVersionsOfAWorkflowOnThePhone(t *testing.T) {
	a := newFakeApp()
	a.ofYours(flow.BuiltInDevelopment)
	s := showPhone(t, a)
	s.press(tx.FlowWordDevelopment())
	b := func() *board { return s.ctl.board }
	// Two more versions: what Build is told, twice.
	for _, work := range []string{"Do the items one by one.", "Do them all at once."} {
		s.press(tx.FlowWordBuild())
		s.write(tx.FlowPanelWork(), work)
		s.press(tx.FlowFieldName())
		if got := s.kept(); got != changedWork {
			t.Fatalf("the work was kept as %q", got)
		}
		s.Key(0, ui.KeyEscape)
		s.settle()
	}
	if b().sel != "" || s.own().Version != 3 {
		t.Fatalf("the sheet of the node is open: %q, version %d", b().sel, s.own().Version)
	}
	a.pick(t, "flow-more", tx.FlowVersions())
	s.settle()
	s.has(tx.FlowVersions(), tx.FlowVersionN(3), tx.FlowVersionN(2), tx.FlowVersionNow(), tx.FlowChangedWork())
	s.shot("phone-past-list")
	s.press(tx.FlowVersionN(2))
	if !b().looksBack() || b().node("build").Work != "Do the items one by one." {
		t.Fatalf("version 2 shows the work %q", b().node("build").Work)
	}
	s.has(tx.FlowVersionLooking(2), tx.FlowVersionBack())
	s.shot("phone-past-looking")
	s.press(tx.FlowVersionBack())
	if got := s.kept(); got != fmt.Sprintf(changedBack, 2) || b().past != nil || s.own().Version != 4 || b().node("build").Work != "Do the items one by one." {
		t.Fatalf("bringing it back was kept as %q, version %d", got, s.own().Version)
	}
	s.hasNot(tx.FlowVersions())
	// Pulling the sheet away while an earlier version shows brings the
	// Workflow back as it is.
	a.pick(t, "flow-more", tx.FlowVersions())
	s.settle()
	s.press(tx.FlowVersionN(3))
	s.Key(0, ui.KeyEscape)
	s.settle()
	if b().past != nil || b().looksBack() || b().node("build").Work != "Do the items one by one." {
		t.Fatalf("after the sheet went: open %v, the work %q", b().past != nil, b().node("build").Work)
	}
}
