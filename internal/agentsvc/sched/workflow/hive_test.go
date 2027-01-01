//go:build !ios && !android

package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// hiveDrawing is Start, Build by a hive, Check, End, with the way back from
// Check to Build.
func hiveDrawing() agentproto.FlowDrawing {
	return agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart},
			{ID: "build", Kind: agentproto.FlowNodeAgent, Name: "Build", Work: "Build the export.", Who: &agentproto.FlowWorker{
				Hive: []agentproto.FlowAgent{{Agent: agentproto.EngineClaude}, {}},
			}, Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactRule, Words: "A file of 10 MB exports", Rule: "true"}}},
			{ID: "check", Kind: agentproto.FlowNodeCheck, Name: "Check", Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactCommand, Command: "make test"}}},
			{ID: "end", Kind: agentproto.FlowNodeEnd},
		},
		Wires: []agentproto.FlowWire{
			{ID: "w1", From: "start", Exit: yes, To: "build"},
			{ID: "w2", From: "build", Exit: yes, To: "check"},
			{ID: "w3", From: "check", Exit: yes, To: "end"},
			{ID: "w4", From: "check", Exit: no, To: "build"},
		},
	}
}

// silent is an agent that says nothing to the run, as the lead of a hive.
func silent(string, int, string) *agentproto.FlowSay { return nil }

func finish(text string) func(*benchHive) {
	return func(h *benchHive) { h.Finished, h.Conclusion = true, text }
}

func TestAHiveDoesANode(t *testing.T) {
	b := newBench(t)
	b.agent = silent
	failing := true
	b.commands = func(string) ShellResult {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.hives[0].brought == 0 {
			t.Errorf("the check ran before the hive's work was in the run's folder")
		}
		if failing {
			return ShellResult{Output: "FAIL TestExport"}
		}
		return ShellResult{OK: true}
	}
	f := b.play(b.draw(hiveDrawing()).ID)
	if len(b.hives) != 1 {
		t.Fatalf("Kong opened %d hives, want 1", len(b.hives))
	}
	h, lead := b.hives[0], b.sessionOf(f, "build")
	if h.Lead.SessionID != lead || h.Title != "Test · Build" || h.Shared || h.After != "" || len(h.With) != 2 || h.With[0].Agent != agentproto.EngineClaude {
		t.Fatalf("the node's hive: %+v", h.NodeHive)
	}
	if named := agentproto.RoomMemberNames("build")[:3]; h.NamesFrom != "build" || !slices.Equal(h.Names, named) {
		t.Fatalf("its agents are %v by %q, want %v as in the drawing", h.Names, h.NamesFrom, named)
	}
	for _, want := range []string{"Build the export.", "Wanted:\nSomething.", "- A file of 10 MB exports"} {
		if !strings.Contains(h.Goal, want) {
			t.Fatalf("the goal of the hive lacks %q:\n%s", want, h.Goal)
		}
	}
	// The lead hears that its hive does the node, and its turn ends without a
	// reminder: the hive's own word counts.
	if len(b.briefs["build"]) != 1 || !strings.Contains(b.briefs["build"][0], `Your hive does one node of the Workflow run "Test": Build.`) || strings.Contains(b.briefs["build"][0], "Build the export.") {
		t.Fatalf("what the lead was told: %q", b.briefs["build"])
	}
	if v := visitOf(f, "build"); v.Hive != "hive1" || v.Wait != nil || v.State != agentproto.FlowNodeRunning || at(f) != "build" {
		t.Fatalf("while the hive works: %+v", v)
	}

	// It has finished, and one of its members still ends their turn.
	b.hive(1, func(h *benchHive) { finish("The export works.\nIt streams the file.")(h); h.Busy = true })
	if f = b.flow(f.ID); at(f) != "build" || h.Over {
		t.Fatalf("the hive is not at rest yet: at %q, over %v", at(f), h.Over)
	}
	b.hive(1, func(h *benchHive) { h.Busy = false })
	f = b.play(f.ID)
	if !h.Over || h.brought != 1 {
		t.Fatalf("Kong takes the work in and ends the hive: over %v, brought in %d times", h.Over, h.brought)
	}
	first := f.Visits[1]
	if first.Work != agentproto.FlowWorkDone || !strings.HasPrefix(first.Text, "The export works.") {
		t.Fatalf("the node is done with the hive's conclusion: %+v", first)
	}

	// The check does not hold: the node's next round is a hive of its own
	// under the same lead, told what is open, with the chats of the last one.
	if len(b.hives) != 2 || b.hives[1].Lead.SessionID != lead || b.hives[1].After != "hive1" {
		t.Fatalf("the second round: %d hives", len(b.hives))
	}
	if goal := b.hives[1].Goal; !strings.Contains(goal, "Still open") || !strings.Contains(goal, "FAIL TestExport") {
		t.Fatalf("the goal of the second round:\n%s", goal)
	}
	if b.placed[lead] != f.Folder {
		t.Fatalf("the lead works in the run's folder before its next hive opens: %q", b.placed[lead])
	}
	if last := b.briefs["build"][1]; !strings.Contains(last, "Build, round 2.") {
		t.Fatalf("the second brief: %q", last)
	}
	failing = false
	b.hive(2, finish("Fixed."))
	if f = b.play(f.ID); f.State != agentproto.FlowOver || way(f) != "start1 build1 check1 build2 check2 end1" {
		t.Fatalf("the run: %s, %s", f.State, way(f))
	}
}

func TestAHiveLedByAnotherAgent(t *testing.T) {
	b := newBench(t)
	b.agent = silent
	d := hiveDrawing()
	names := d.Nodes[1].Who.Team("build")
	d.Nodes[1].Who.Lead("build", 0)
	d.Nodes[1].Who.Hive[0].Computer = "gpu"
	run := agentproto.FlowAgent{Agent: agentproto.EngineCodex, Model: "gpt-5.4"}
	f, err := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{
		Change: "led", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Drawing: &d, Name: "Test", ProjectID: "p1", Who: run,
	})
	if err != nil {
		t.Fatal(err)
	}
	b.play(f.ID)
	h := b.hives[0]
	if want := []string{names[1], names[0], names[2]}; !slices.Equal(h.Names, want) {
		t.Fatalf("its agents are %v, want %v: everybody keeps their name", h.Names, want)
	}
	// The one that led is still the agent of the run, wherever it works.
	run.Computer = "gpu"
	if h.With[0] != run {
		t.Fatalf("beside the lead works %+v, want %+v", h.With[0], run)
	}
}

func TestAHiveInTheProjectsFolderSharesIt(t *testing.T) {
	b := newBench(t)
	b.agent = silent
	d := hiveDrawing()
	f, err := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{
		Change: "shared", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Drawing: &d, Name: "Test", ProjectID: "p1", Folder: agentproto.FlowFolderProject,
	})
	if err != nil {
		t.Fatal(err)
	}
	f = b.play(f.ID)
	if !b.hives[0].Shared {
		t.Fatal("a run in the project's folder has its hive work there")
	}
	b.hive(1, finish("Done."))
	if f = b.play(f.ID); f.State != agentproto.FlowOver || b.hives[0].brought != 0 || !b.hives[0].Over {
		t.Fatalf("there was nothing to bring in: %s, brought in %d times", f.State, b.hives[0].brought)
	}
}

func TestAHiveThatNeedsTheUserMakesTheNodeAsk(t *testing.T) {
	b := newBench(t)
	b.agent = silent
	f := b.play(b.draw(hiveDrawing()).ID)
	b.hive(1, func(h *benchHive) { h.Waits = "Ada asks: Which port?" })
	f = b.flow(f.ID)
	if f.State != agentproto.FlowWaiting || f.Asks != "Ada asks: Which port?" || at(f) != "build:hive" || visitOf(f, "build").State != agentproto.FlowNodeAsking {
		t.Fatalf("the run asks what the hive asks: %s %q at %q", f.State, f.Asks, at(f))
	}
	seq := f.LastSeq
	b.hive(1, func(*benchHive) {})
	if f = b.flow(f.ID); f.LastSeq != seq {
		t.Fatal("the same question is noted once")
	}
	b.hive(1, func(h *benchHive) { h.Waits = "" })
	if f = b.flow(f.ID); f.State != agentproto.FlowRunning || at(f) != "build" {
		t.Fatalf("answered, it goes on: %s at %q", f.State, at(f))
	}
}

func TestAHivesWorkThatDoesNotGoIn(t *testing.T) {
	b := newBench(t)
	b.agent = silent
	f := b.play(b.draw(hiveDrawing()).ID)

	// Somebody works in the run's folder: Kong looks again, and asks nobody.
	b.hive(1, func(h *benchHive) {
		finish("Done.")(h)
		h.bringErr = fmt.Errorf("%w: a chat works there", ErrFolderBusy)
	})
	f = b.flow(f.ID)
	if f.State != agentproto.FlowRunning || at(f) != "build:folder" || visitOf(f, "build").State != agentproto.FlowNodeIdle || visitOf(f, "build").Wait.UntilMs == 0 {
		t.Fatalf("while the folder is in use: %s at %q, %+v", f.State, at(f), visitOf(f, "build").Wait)
	}
	seq := f.LastSeq
	b.hive(1, func(*benchHive) {})
	if f = b.flow(f.ID); f.LastSeq != seq {
		t.Fatal("it says so once until the time has come")
	}

	// The two do not merge: that is work for the hive, which goes on.
	b.hive(1, func(h *benchHive) { h.bringErr, h.conflicts = nil, []string{"export.go"} })
	h := b.hives[0]
	if f = b.flow(f.ID); len(h.added) != 1 || !strings.Contains(h.added[0], "export.go") || !strings.Contains(h.added[0], "git merge "+f.Branch) || h.Over {
		t.Fatalf("the conflict is a task of the hive: %q, over %v", h.added, h.Over)
	}
	if at(f) != "build:folder" && at(f) != "build" {
		t.Fatalf("the node stays with the hive: %q", at(f))
	}

	// Kong cannot at all: the user is told why.
	b.hive(1, func(h *benchHive) {
		finish("Done, merged.")(h)
		h.conflicts, h.bringErr = nil, errors.New("the disk is full")
	})
	if f = b.flow(f.ID); f.State != agentproto.FlowWaiting || !strings.Contains(f.Asks, "the disk is full") {
		t.Fatalf("Kong says what went wrong: %s %q", f.State, f.Asks)
	}
	b.hive(1, func(h *benchHive) { h.bringErr = nil })
	if f = b.play(f.ID); f.State != agentproto.FlowOver || h.brought != 1 {
		t.Fatalf("it goes in at last: %s, %d times", f.State, h.brought)
	}
}

func TestTheRunLeadsItsHive(t *testing.T) {
	begin := func(t *testing.T) (*bench, agentproto.Flow, *benchHive) {
		b := newBench(t)
		b.agent = silent
		f := b.play(b.draw(hiveDrawing()).ID)
		return b, f, b.hives[0]
	}
	say := func(b *bench, f agentproto.Flow, s agentproto.FlowSay) error {
		lead := b.sessionOf(f, "build")
		_, err := b.m.Say(context.Background(), agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: lead}, lead, s)
		return err
	}
	t.Run("done by its lead", func(t *testing.T) {
		b, f, h := begin(t)
		if err := say(b, f, *done("I think we are done.")); err == nil || !strings.Contains(err.Error(), "finished when the hive is") {
			t.Fatalf("the lead alone does not finish the node: %v", err)
		}
		if f = b.flow(f.ID); at(f) != "build" || h.Over {
			t.Fatalf("nothing moved: %q, over %v", at(f), h.Over)
		}
	})
	t.Run("stuck", func(t *testing.T) {
		b, f, h := begin(t)
		if err := say(b, f, agentproto.FlowSay{Say: agentproto.FlowSayStuck, Text: "There is no export API."}); err != nil {
			t.Fatal(err)
		}
		if f = b.play(f.ID); !h.Over || h.brought != 0 || f.State != agentproto.FlowWaiting {
			t.Fatalf("a node that cannot be done ends its hive: over %v, %s", h.Over, f.State)
		}
	})
	t.Run("paused and resumed", func(t *testing.T) {
		b, f, h := begin(t)
		b.do(f.ID, agentproto.FlowDoPause, "", "", "")
		if h.paused != 1 || h.Over {
			t.Fatalf("the hive stands with its run: paused %d times, over %v", h.paused, h.Over)
		}
		b.do(f.ID, agentproto.FlowDoResume, "", "", "")
		if f = b.play(f.ID); h.Waits != "" || at(f) != "build" || len(b.hives) != 1 {
			t.Fatalf("and goes on with it: waits %q at %q, %d hives", h.Waits, at(f), len(b.hives))
		}
	})
	t.Run("ended", func(t *testing.T) {
		b, f, h := begin(t)
		b.do(f.ID, agentproto.FlowDoEnd, "", "", "")
		if !h.Over || len(b.stopped) != 0 {
			t.Fatalf("the hive ends with its run, and stops its members itself: over %v, stopped %v", h.Over, b.stopped)
		}
	})
	t.Run("sent elsewhere", func(t *testing.T) {
		b, f, h := begin(t)
		b.mu.Lock()
		h.Left = true // a member finished something
		b.mu.Unlock()
		b.do(f.ID, agentproto.FlowDoBack, "build", "", "Stream it.")
		if f = b.play(f.ID); !h.Over || len(b.hives) != 2 {
			t.Fatalf("the hive ends, and the new visit has one of its own: over %v, %d hives", h.Over, len(b.hives))
		}
		goal := b.hives[1].Goal
		if !strings.Contains(goal, "It is on the branch kong/hive1") || !strings.Contains(goal, "Stream it.") {
			t.Fatalf("the new hive is told where the work of the last one is:\n%s", goal)
		}
	})
	t.Run("started over", func(t *testing.T) {
		b, f, h := begin(t)
		b.mu.Lock()
		h.Left = true
		b.mu.Unlock()
		if _, err := b.m.Act(context.Background(), you, nil, agentproto.FlowAct{Flow: f.ID, Do: agentproto.FlowDoBack, Node: "build", How: agentproto.FlowStartOver, Text: "Another way."}); err != nil {
			t.Fatal(err)
		}
		b.play(f.ID)
		if len(b.hives) != 2 || !h.Over {
			t.Fatalf("over %v, %d hives", h.Over, len(b.hives))
		}
		if goal := b.hives[1].Goal; strings.Contains(goal, "kong/hive1") || !strings.Contains(goal, "Another way.") {
			t.Fatalf("what was given up is not handed on:\n%s", goal)
		}
	})
}

func TestTheRunMovesWhileItsHiveOpens(t *testing.T) {
	for what, over := range map[string]bool{agentproto.FlowDoEnd: true, agentproto.FlowDoPause: false} {
		b := newBench(t)
		b.agent = silent
		b.opening = func(lead string) {
			b.opening = nil
			id, _, _ := b.m.SeatOf(lead)
			b.do(id, what, "", "", "")
		}
		f := b.play(b.draw(hiveDrawing()).ID)
		if len(b.hives) != 1 || b.hives[0].Over != over || (b.hives[0].paused == 1) == over {
			t.Fatalf("%s while it opens: %s, over %v, paused %d times", what, f.State, b.hives[0].Over, b.hives[0].paused)
		}
	}
}

func TestTheUserEndsTheHiveOfANode(t *testing.T) {
	b := newBench(t)
	b.agent = func(_ string, _ int, brief string) *agentproto.FlowSay {
		if strings.Contains(brief, "was ended before it finished") {
			return done("Finished it alone.")
		}
		return nil
	}
	f := b.play(b.draw(hiveDrawing()).ID)
	b.hive(1, func(h *benchHive) { h.Over, h.Left = true, true })
	f = b.play(f.ID)
	if f.State != agentproto.FlowOver || len(b.hives) != 1 || visitOf(f, "build").Text != "Finished it alone." {
		t.Fatalf("its lead goes on alone: %s at %q, %d hives", f.State, at(f), len(b.hives))
	}
	if last := b.briefs["build"][len(b.briefs["build"])-1]; !strings.Contains(last, "Build the export.") || !strings.Contains(last, "kong/hive1") {
		t.Fatalf("it is told the work and where the hive's is:\n%s", last)
	}
}

func TestAFinishedHiveThatWasEndedStillCounts(t *testing.T) {
	b := newBench(t)
	b.agent = silent
	f := b.play(b.draw(hiveDrawing()).ID)
	// The user ends it right as it finishes, or Kong stops in between.
	b.mu.Lock()
	finish("Done.")(b.hives[0])
	b.hives[0].Over, b.hives[0].conflicts = true, []string{"export.go"}
	b.mu.Unlock()
	b.restart()
	// Nobody is there to merge it any more: the user hears where it is.
	if f = b.play(f.ID); f.State != agentproto.FlowWaiting || !strings.Contains(f.Asks, "export.go") || !strings.Contains(f.Asks, "kong/hive1") || len(b.hives[0].added) != 0 {
		t.Fatalf("its work does not go in: %s %q", f.State, f.Asks)
	}
	b.hive(1, func(h *benchHive) { h.conflicts = nil })
	if f = b.play(f.ID); f.State != agentproto.FlowOver || b.hives[0].brought != 1 || len(b.hives) != 1 {
		t.Fatalf("its work goes in: %s at %q, brought in %d times", f.State, at(f), b.hives[0].brought)
	}
}

func TestAHiveThatCannotOpen(t *testing.T) {
	b := newBench(t)
	b.agent = silent
	b.hiveErr = errors.New("claude is not installed on Studio")
	f := b.play(b.draw(hiveDrawing()).ID)
	if f.State != agentproto.FlowWaiting || !strings.Contains(f.Asks, "claude is not installed on Studio") || len(b.briefs["build"]) != 0 {
		t.Fatalf("the user is told why: %s %q", f.State, f.Asks)
	}
	// They write to its session: Kong tries again once it rests.
	b.mu.Lock()
	b.hiveErr = nil
	b.wakes = append(b.wakes, wake{b.sessionOf(f, "build"), "try again"})
	b.mu.Unlock()
	if f = b.play(f.ID); len(b.hives) != 1 || at(f) != "build" || visitOf(f, "build").Hive != "hive1" {
		t.Fatalf("the hive opens now: %d hives at %q", len(b.hives), at(f))
	}
}

func TestASessionOpensAHiveForItsNode(t *testing.T) {
	open := func(b *bench, session string) {
		if _, err := (benchHives{b}).Open(context.Background(), NodeHive{Lead: agentproto.SessionRef{SessionID: session}, Goal: "All of it"}); err != nil {
			b.t.Fatal(err)
		}
	}
	t.Run("one that does work", func(t *testing.T) {
		b := newBench(t)
		d := hiveDrawing()
		d.Nodes[1].Who = nil
		b.agent = func(node string, _ int, brief string) *agentproto.FlowSay {
			if !strings.Contains(brief, "Your hive does one node") {
				open(b, "s1-build")
			}
			return nil
		}
		f := b.play(b.draw(d).ID)
		if v := visitOf(f, "build"); v.Hive != "hive1" || v.Nudges != 0 || len(b.hives) != 1 {
			t.Fatalf("the node is the hive's from then on: %+v", v)
		}
		b.hive(1, finish("Done together."))
		if f = b.play(f.ID); f.State != agentproto.FlowOver || visitOf(f, "build").Text != "Done together." {
			t.Fatalf("it ends as a hive Kong opened does: %s %q", f.State, visitOf(f, "build").Text)
		}
	})
	t.Run("one that judges", func(t *testing.T) {
		b := newBench(t)
		d := hiveDrawing()
		d.Nodes[1] = agentproto.FlowNode{ID: "build", Kind: agentproto.FlowNodeReview, Name: "Review", Work: "Is it right?"}
		failing := true
		b.commands = func(string) ShellResult { defer func() { failing = false }(); return ShellResult{OK: !failing} }
		b.agent = func(node string, round int, brief string) *agentproto.FlowSay {
			told := strings.Contains(brief, "Your hive finished with:\nIt is right.")
			switch {
			case round == 2 && told:
				t.Error("the judge is told of the hive of an earlier round")
			case round == 2, told:
				return holds()
			case len(b.hives) == 0:
				open(b, "s1-build")
			}
			return nil
		}
		f := b.play(b.draw(d).ID)
		b.hive(1, finish("It is right."))
		f = b.play(f.ID)
		if f.State != agentproto.FlowOver || !b.hives[0].Over || way(f) != "start1 build1 check1 build2 check2 end1" {
			t.Fatalf("the verdict stays the judge's: %s, %s", f.State, way(f))
		}
		if v := f.Visits[1]; v.Text != "" {
			t.Errorf("the hive's conclusion is not the judge's: %+v", v)
		}
	})
}

func TestAHiveOutlivesARestartAndItsLead(t *testing.T) {
	b := newBench(t)
	b.agent = silent
	f := b.play(b.draw(hiveDrawing()).ID)
	b.restart()
	if f = b.play(f.ID); len(b.hives) != 1 || at(f) != "build" {
		t.Fatalf("after a restart the hive is the same: %d hives at %q", len(b.hives), at(f))
	}
	// The hives tell the engine by themselves.
	b.mu.Lock()
	b.hives[0].Waits = "Ada asks: Which port?"
	b.mu.Unlock()
	b.m.HiveMoved("hive1")
	b.m.HiveMoved("hive9") // of no run
	for i := 0; b.flow(f.ID).State != agentproto.FlowWaiting; i++ {
		if i > 2000 {
			t.Fatal("the engine does not hear its hive")
		}
		time.Sleep(time.Millisecond)
	}
	b.hive(1, func(h *benchHive) { h.Waits = "" })

	// Its lead is deleted: another one takes over, with a hive of its own.
	lead := b.sessionOf(f, "build")
	b.mu.Lock()
	delete(b.sessions, lead)
	b.mu.Unlock()
	b.m.Look(context.Background(), f.ID)
	if f = b.play(f.ID); !b.hives[0].Over || len(b.hives) != 2 || b.hives[1].Lead.SessionID == lead {
		t.Fatalf("a new lead has a new hive: over %v, %d hives", b.hives[0].Over, len(b.hives))
	}
}
