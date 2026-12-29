//go:build !ios && !android

package workflow

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/flow"
)

// abreast is a Workflow whose two ways change files at the same time, each
// judged by a command, before a node after the Join goes on with both.
func abreast() agentproto.FlowDrawing {
	agent := func(id, name string) agentproto.FlowNode {
		return agentproto.FlowNode{ID: id, Kind: agentproto.FlowNodeAgent, Name: name, Work: "Do your part."}
	}
	check := func(id string) agentproto.FlowNode {
		return agentproto.FlowNode{ID: id, Kind: agentproto.FlowNodeCheck, Name: "Check " + id, Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactCommand, Command: "test " + id}}}
	}
	return agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			agent("plan", "Plan"), agent("app", "The app"), check("app-ok"), agent("Server", "The server"), check("server-ok"),
			{ID: "join", Kind: agentproto.FlowNodeJoin, Name: "Join"}, agent("notes", "Notes"),
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{
			{ID: "1", From: "start", Exit: yes, To: "plan"},
			{ID: "2", From: "plan", Exit: yes, To: "app"}, {ID: "3", From: "plan", Exit: yes, To: "Server"},
			{ID: "4", From: "app", Exit: yes, To: "app-ok"}, {ID: "5", From: "Server", Exit: yes, To: "server-ok"},
			{ID: "6", From: "app-ok", Exit: yes, To: "join"}, {ID: "7", From: "app-ok", Exit: no, To: "app"},
			{ID: "8", From: "server-ok", Exit: yes, To: "join"}, {ID: "9", From: "server-ok", Exit: no, To: "Server"},
			{ID: "10", From: "join", Exit: yes, To: "notes"}, {ID: "11", From: "notes", Exit: yes, To: "end"},
		},
	}
}

var serverCopy = "server-" + shortHash("Server")

// Nodes that change files side by side each work in a folder of their own.
// Kong brings the work of each into the run's folder once its session says
// done, before it is judged, and what follows the Join works in that one.
func TestNodesThatChangeFilesSideBySideHaveFoldersOfTheirOwn(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	failed := false
	b.commands = func(command string) ShellResult {
		b.mu.Lock()
		defer b.mu.Unlock()
		if command == "test app" && !slices.Contains(b.merged, "app") || command == "test Server" && !slices.Contains(b.merged, serverCopy) {
			t.Errorf("%q was judged before the work was in: %v", command, b.merged)
		}
		if command == "test app-ok" && !failed {
			failed = true
			return ShellResult{Output: "one test fails"}
		}
		return ShellResult{OK: true}
	}
	f := b.play(b.draw(abreast()).ID)
	if f.State != agentproto.FlowOver || f.EndedHow != agentproto.FlowEnded {
		t.Fatalf("the run is %s at %q", f.State, at(f))
	}
	for node, want := range map[string]string{"plan": "", "app": "-app", "Server": "-" + serverCopy, "notes": ""} {
		c, _ := b.chat(node)
		if c.Folder != f.Folder+want || c.Branch != f.Branch+want {
			t.Errorf("%s works in %s on %s", node, c.Folder, c.Branch)
		}
		v := visitOf(f, node)
		if (v.Copy != nil) != (want != "") || v.Copy != nil && (!v.Copy.In || v.Copy.Commit == "") {
			t.Errorf("the copy of %s: %+v", node, v.Copy)
		}
	}
	// The app went back once: the same copy was brought up to the run's folder,
	// and its session went on in it.
	slices.Sort(b.copied)
	if got, want := strings.Join(b.copied, " | "), "app | app | "+serverCopy; got != want {
		t.Errorf("copies were made or brought up: %s", got)
	}
	if got := b.placed[b.sessionOf(f, "app")]; got != f.Folder+"-app" {
		t.Errorf("the second round of the app is in %q", got)
	}
	if n := len(b.merged); n != 3 {
		t.Errorf("%d merges: %v", n, b.merged)
	}
	brief := b.briefs["app"][0]
	if !strings.Contains(brief, "a folder of your own, on the branch "+f.Branch+"-app") || !strings.Contains(brief, "into the run's branch "+f.Branch+" ") {
		t.Errorf("the app was told:\n%s", brief)
	}
	if strings.Contains(b.briefs["notes"][0], "folder of your own") {
		t.Errorf("the notes were told:\n%s", b.briefs["notes"][0])
	}
}

// What does not merge is given back to the session that made it. Left as it
// was, it is the user's to decide.
func TestWorkThatDoesNotMergeGoesBackToItsSession(t *testing.T) {
	b := newBench(t)
	tries := 0
	b.merges = func(name string) ([]string, error) {
		if name != "app" {
			return nil, nil
		}
		switch tries++; {
		case tries <= 2:
			return []string{"login.go"}, nil
		case tries <= 4:
			return []string{"session.go"}, nil
		}
		return nil, nil
	}
	b.agent = polite
	f := b.play(b.draw(abreast()).ID)
	// The first time it is told, and it comes back with the same files.
	if tries != 2 || at(f) != "app:stuck join" && at(f) != "join app:stuck" {
		t.Fatalf("after %d tries the run stands at %q", tries, at(f))
	}
	v := visitOf(f, "app")
	if v.Wait.Text != agentproto.FlowWhyCopyConflict.Text("login.go") || v.Work != agentproto.FlowWorkStarted || v.Round != 1 {
		t.Fatalf("it waits for %+v, its work is %s", v.Wait, v.Work)
	}
	briefs := b.briefs["app"]
	if len(briefs) != 2 || !strings.Contains(briefs[1], "do not merge: login.go") || !strings.Contains(briefs[1], "`git merge "+f.Branch+"`") {
		t.Fatalf("its session was told %q", briefs)
	}
	if n := slices.Index(b.ran, "test app-ok"); n >= 0 {
		t.Fatal("work that is not in was judged")
	}

	// A turn of the session that is seen to end only now adds nothing: Kong
	// does not ask it to go on with what is the user's to decide.
	b.m.turnOver(t.Context(), &agentproto.Session{ID: v.Session.SessionID, Status: "idle"}, agentsvc.TurnOutcome{Status: "completed", TurnID: "late"})
	if now := at(b.flow(f.ID)); len(b.wakes) != 0 || now != at(f) {
		t.Fatalf("a turn that ended late has the run at %q, with %d wakes", now, len(b.wakes))
	}

	// The user writes to the session, which goes on with other files, is told
	// of those, and then has it.
	say := func() {
		b.mu.Lock()
		b.wakes = append(b.wakes, wake{v.Session.SessionID, "the user writes"})
		b.mu.Unlock()
	}
	say()
	f = b.play(f.ID)
	if tries != 4 || !strings.Contains(at(f), "app:stuck") {
		t.Fatalf("after %d tries the run stands at %q", tries, at(f))
	}
	say()
	f = b.play(f.ID)
	if f.State != agentproto.FlowOver || !visitOf(f, "app").Copy.In {
		t.Fatalf("the run is %s at %q after %d tries", f.State, at(f), tries)
	}
}

// Work waits until the run's folder is free, and Kong tries by itself.
func TestWorkWaitsUntilTheRunsFolderIsFree(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	var broken error
	busy := true
	b.merges = func(name string) ([]string, error) {
		if name == "app" && busy {
			return nil, fmt.Errorf("%w: %q", ErrFolderBusy, "Review")
		}
		if name == "app" {
			return nil, broken
		}
		return nil, nil
	}
	f := b.play(b.draw(abreast()).ID)
	v := visitOf(f, "app")
	if v.Wait == nil || v.Wait.For != agentproto.FlowWaitFolder || v.Wait.UntilMs == 0 || v.Wait.Text != agentproto.FlowWhyCopyBusy.Text() || f.State == agentproto.FlowWaiting {
		t.Fatalf("it waits for %+v, the run is %s", v.Wait, f.State)
	}
	seq := f.LastSeq
	b.m.Look(t.Context(), f.ID)
	if got := b.flow(f.ID).LastSeq; got != seq {
		t.Fatalf("looking again wrote %d records", got-seq)
	}
	// It is still in use a while later: Kong looks once more after that.
	b.later(2 * time.Minute)
	b.m.Look(t.Context(), f.ID)
	if next := visitOf(b.flow(f.ID), "app").Wait; next == nil || next.UntilMs <= b.clock().UnixMilli() {
		t.Fatalf("Kong never looks again: %+v", next)
	}
	busy, broken = false, errors.New("the disk is full")
	b.mu.Lock()
	b.now = b.now.Add(2 * time.Minute)
	b.mu.Unlock()
	b.m.Look(t.Context(), f.ID)
	f = b.play(f.ID)
	if v = visitOf(f, "app"); f.State != agentproto.FlowWaiting || v.Wait == nil || v.Wait.UntilMs != 0 || v.Wait.Text != agentproto.FlowWhyCopyNotIn.Text("the disk is full") {
		t.Fatalf("the run is %s, it waits for %+v", f.State, v.Wait)
	}
	broken = nil
	b.m.Look(t.Context(), f.ID)
	if f = b.play(f.ID); f.State != agentproto.FlowOver {
		t.Fatalf("the run is %s at %q", f.State, at(f))
	}
}

// Nothing is merged into the folder while Kong runs a command there.
func TestNothingIsMergedUnderACommand(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	b.hold = make(chan struct{})
	f := b.draw(abreast())
	b.turn() // the plan
	b.turn() // one of the two: its check runs now
	b.commandRuns()
	b.turn() // the other has to wait
	f = b.flow(f.ID)
	if len(b.merged) != 1 || !strings.Contains(at(f), ":"+agentproto.FlowWaitFolder) {
		t.Fatalf("merged %v while a command runs, at %q", b.merged, at(f))
	}
	close(b.hold)
	if f = b.play(f.ID); f.State != agentproto.FlowOver || len(b.m.inUse.commands) != 0 {
		t.Fatalf("the run is %s at %q, %v commands run", f.State, at(f), b.m.inUse.commands)
	}
}

// commandRuns waits until a command has begun.
func (b *bench) commandRuns() {
	b.t.Helper()
	waitFor(b.t, func() bool {
		b.m.inUse.mu.Lock()
		defer b.m.inUse.mu.Unlock()
		return len(b.m.inUse.commands) > 0
	})
}

// A command waits until a merge under way in its folder is over.
func TestNoCommandBeginsDuringAMerge(t *testing.T) {
	b := newBench(t)
	over, err := b.m.inUse.merge("/run")
	if err != nil {
		t.Fatal(err)
	}
	ran := make(chan ShellResult)
	go func() { ran <- b.m.runIn(t.Context(), "/run", "make test") }()
	select {
	case <-ran:
		t.Fatal("a command ran while work was merged")
	case <-time.After(20 * time.Millisecond):
	}
	over()
	if res := <-ran; !res.OK {
		t.Fatalf("the command came to %+v", res)
	}
}

// What a hive made does not go in under the command of a node beside it either.
func TestTheWorkOfAHiveWaitsForACommand(t *testing.T) {
	b := newBench(t)
	b.agent = func(node string, round int, brief string) *agentproto.FlowSay {
		if node == "Server" {
			return nil // it leads a hive
		}
		return polite(node, round, brief)
	}
	b.hold = make(chan struct{})
	d := abreast()
	d.Nodes[4].Who = &agentproto.FlowWorker{Hive: []agentproto.FlowAgent{{}}}
	f := b.draw(d)
	b.turn() // the plan
	b.turn() // the two at once: the check of the app runs now
	b.commandRuns()
	b.turn()
	b.hive(1, finish("Done."))
	f = b.flow(f.ID)
	if visitOf(f, "Server").Copy != nil {
		t.Error("a node done by a hive has a copy, which its members have anyway")
	}
	if h := b.hives[0]; len(b.merged) != 1 || h.brought != 0 || visitOf(f, "Server").Wait == nil || visitOf(f, "Server").Wait.For != agentproto.FlowWaitFolder {
		t.Fatalf("merged %v and the hive's %d times while a command runs, at %q", b.merged, h.brought, at(f))
	}
	close(b.hold)
	if f = b.play(f.ID); f.State != agentproto.FlowOver || b.hives[0].brought != 1 {
		t.Fatalf("the run is %s at %q, the hive's work went in %d times", f.State, at(f), b.hives[0].brought)
	}
}

// Starting over beside others takes only the node's own work back, and a start
// over before them gives each a new copy.
func TestStartingOverBesideOthersLeavesTheirWork(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	f := b.play(b.draw(abreast()).ID)
	first := visitOf(f, "app").Copy.Commit
	over := func(node string) agentproto.Flow {
		t.Helper()
		if _, err := b.m.Act(t.Context(), you, nil, agentproto.FlowAct{Flow: f.ID, Do: agentproto.FlowDoBack, Node: node, How: agentproto.FlowStartOver, Text: "Another way."}); err != nil {
			t.Fatal(err)
		}
		return b.play(f.ID)
	}
	b.copied, b.restored = nil, nil
	f = over("app")
	if len(b.restored) != 0 {
		t.Fatalf("the run's folder was put back to %v: the others' work is gone", b.restored)
	}
	if got := strings.Join(b.copied, " | "); got != "app-over1 "+first {
		t.Fatalf("the copies are %q", got)
	}
	second := visitOf(f, "app").Copy.Commit
	b.copied = nil
	f = over("app")
	if got := strings.Join(b.copied, " | "); got != "app-over2 "+second+","+first {
		t.Fatalf("the copies are %q", got)
	}
	b.copied = nil
	f = over("plan")
	slices.Sort(b.copied)
	if got := strings.Join(b.copied, " | "); len(b.restored) != 1 || got != "app-over3 | "+serverCopy+"-over1" {
		t.Fatalf("the folder was put back %d times, the copies are %q", len(b.restored), got)
	}
	if f.State != agentproto.FlowOver {
		t.Fatalf("the run is %s at %q", f.State, at(f))
	}
}

// What a node that could not go on had done comes in when the user counts it
// as passed.
func TestCountingANodeAsPassedBringsItsWorkIn(t *testing.T) {
	b := newBench(t)
	b.agent = func(node string, round int, brief string) *agentproto.FlowSay {
		if node == "app" {
			return &agentproto.FlowSay{Say: agentproto.FlowSayStuck, Text: "It cannot be done."}
		}
		return polite(node, round, brief)
	}
	d := abreast()
	d.Wires = append(d.Wires, agentproto.FlowWire{ID: "ask", From: "app", Exit: agentproto.FlowExitStuck, To: "tell"}, agentproto.FlowWire{ID: "told", From: "tell", Exit: yes, To: "join"})
	d.Nodes = append(d.Nodes, agentproto.FlowNode{ID: "tell", Kind: agentproto.FlowNodeAsk, Name: "Look at it", Work: "It cannot go on. What now?"})
	f := b.play(b.draw(d).ID)
	if v := visitOf(f, "app"); v.LeftMs == 0 || v.Copy == nil || v.Copy.In || slices.Contains(b.merged, "app") {
		t.Fatalf("half done work is in: %+v, at %q", v.Copy, at(f))
	}
	b.merges = func(string) ([]string, error) { return []string{"login.go"}, nil }
	pass := agentproto.FlowAct{Flow: f.ID, Do: agentproto.FlowDoPass, Node: "app", Text: "Good enough."}
	if _, err := b.m.Act(t.Context(), you, nil, pass); !errors.Is(err, flow.ErrRefused) || !strings.Contains(err.Error(), "login.go") {
		t.Fatalf("with a conflict: %v", err)
	}
	b.merges = nil
	if _, err := b.m.Act(t.Context(), you, nil, pass); err != nil {
		t.Fatal(err)
	}
	f = b.play(f.ID)
	if v := visitOf(f, "app"); !v.Passed || !v.Copy.In || !slices.Contains(b.merged, "app") {
		t.Fatalf("it is counted as passed without its work: %+v", v.Copy)
	}

	// One that is refused, here because the node is under way again, brings
	// nothing in.
	b = newBench(t)
	b.agent = func(node string, round int, brief string) *agentproto.FlowSay {
		if node == "app" {
			return &agentproto.FlowSay{Say: agentproto.FlowSayStuck, Text: "It cannot be done."}
		}
		return polite(node, round, brief)
	}
	f = b.play(b.draw(d).ID)
	b.agent = silent
	b.do(f.ID, agentproto.FlowDoBack, "app", "", "Try once more.")
	b.play(f.ID)
	pass.Flow = f.ID
	if _, err := b.m.Act(t.Context(), you, nil, pass); !errors.Is(err, flow.ErrRefused) || slices.Contains(b.merged, "app") {
		t.Fatalf("refused with %v, and merged %v", err, b.merged)
	}
}

// The runs of an Each side by side share the run's folder, so every node in
// them that changes files has a copy, and none has one when they follow each
// other.
func TestRunsSideBySideInsideANodeHaveCopies(t *testing.T) {
	for _, side := range []bool{false, true} {
		b := newBench(t)
		b.agent = polite
		body := agentproto.FlowDrawing{
			Nodes: []agentproto.FlowNode{
				{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
				{ID: "try", Kind: agentproto.FlowNodeAgent, Name: "Try it", Work: "Try the change."},
				{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
			},
			Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: yes, To: "try"}, {ID: "b", From: "try", Exit: yes, To: "end"}},
		}
		f := b.play(b.draw(agentproto.FlowDrawing{
			Nodes: []agentproto.FlowNode{
				{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
				{ID: "each", Kind: agentproto.FlowNodeEach, Name: "Each", Abreast: side, Rule: &agentproto.FlowCondition{Kind: agentproto.FlowFactRule, Rule: `["Mac","Windows"]`}, Body: &body},
				{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
			},
			Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: yes, To: "each"}, {ID: "b", From: "each", Exit: yes, To: "end"}},
		}).ID)
		if f.State != agentproto.FlowOver || len(b.made) != 2 {
			t.Fatalf("side %v: the run is %s with %d chats", side, f.State, len(b.made))
		}
		if one, two := b.made[0].Folder, b.made[1].Folder; (one != two) != side || (one != f.Folder) != side || len(b.merged) != map[bool]int{true: 2}[side] {
			t.Errorf("side %v: they work in %s and %s, merged %v", side, one, two, b.merged)
		}
	}
}

// A node that reaches others works on what the run has, and a run in the
// project's own folder makes no copies.
func TestWhoHasNoCopy(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	d := abreast()
	for i := range d.Nodes {
		d.Nodes[i].Reaches = d.Nodes[i].ID == "app"
	}
	f := b.play(b.draw(d).ID)
	b.do(f.ID, doAnswer, "app", yes, "")
	f = b.play(f.ID)
	if c, _ := b.chat("app"); c.Folder != f.Folder || visitOf(f, "app").Copy != nil {
		t.Errorf("a node that publishes works in %s", c.Folder)
	}
	if c, _ := b.chat("Server"); c.Folder == f.Folder {
		t.Error("the one beside it works in the run's folder")
	}

	b = newBench(t)
	b.agent = polite
	d = abreast()
	g, err := b.m.Begin(t.Context(), you, nil, agentproto.FlowBegin{
		Change: "plain", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Drawing: &d, Name: "Test", Wanted: "Something.", ProjectID: "p1", Folder: agentproto.FlowFolderProject,
	})
	if err != nil {
		t.Fatal(err)
	}
	if g = b.play(g.ID); g.State != agentproto.FlowOver || len(b.copied)+len(b.merged) != 0 {
		t.Errorf("in the project's folder: %s, copies %v, merges %v", g.State, b.copied, b.merged)
	}

	// Where no copy can be made the node does not begin, and says why.
	b = newBench(t)
	b.agent = polite
	b.copyErr = errors.New("no space left on the disk")
	f = b.play(b.draw(abreast()).ID)
	if v := visitOf(f, "app"); f.State != agentproto.FlowWaiting || v.Session != nil || v.Wait == nil || v.Wait.Text != agentproto.FlowWhyNoCopy.Text("no space left on the disk") {
		t.Errorf("the run is %s, the node waits for %+v", f.State, v.Wait)
	}
}

// The ways go on beside each other: what changes in one while Kong makes a
// folder or merges in the other neither starts a session twice nor wakes one
// that is told nothing, and no merge is forgotten.
func TestWaysSideBySideDoNotDisturbEachOther(t *testing.T) {
	b := newBench(t)
	id, tries := "", 0
	b.beside = func() {
		if _, _, err := b.fl.Do(id, "", kong, func(st *flow.State) ([]agentproto.FlowRecord, error) {
			return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordSpent, Spent: &agentproto.FlowSpent{Visit: st.Visits()[1].ID, Use: agentproto.ModelUse{Tokens: 1}}}}, nil
		}); err != nil {
			t.Error(err)
		}
	}
	b.merges = func(name string) ([]string, error) {
		if tries++; name == "app" && tries < 3 {
			return []string{fmt.Sprintf("file%d.go", tries)}, nil
		}
		return nil, nil
	}
	b.agent = polite
	f := b.draw(abreast())
	id = f.ID
	f = b.play(id)
	if f.State != agentproto.FlowOver || f.EndedHow != agentproto.FlowEnded {
		t.Fatalf("the run is %s at %q", f.State, at(f))
	}
	if len(b.made) != 4 {
		t.Errorf("%d sessions were started for four nodes", len(b.made))
	}
	for node, briefs := range b.briefs {
		if slices.Contains(briefs, "") {
			t.Errorf("%s had a turn with nothing to do: %q", node, briefs)
		}
	}
	for _, node := range []string{"app", "Server"} {
		if v := visitOf(f, node); v.Copy == nil || !v.Copy.In || v.Copy.Commit == "" || len(v.Copy.Conflicts) != 0 {
			t.Errorf("the copy of %s: %+v", node, v.Copy)
		}
	}
	if len(b.merged) != 2 {
		t.Errorf("merged %v", b.merged)
	}
}

// A visit stands as long as nothing but its counters changed.
func TestWhenAVisitStillStands(t *testing.T) {
	b := newBench(t)
	b.agent = silent
	f := b.draw(checked("true"))
	st, err := b.fl.State(f.ID)
	if err != nil {
		t.Fatal(err)
	}
	visit := visitOf(f, "build").ID
	now := func() *flow.State { cur, _ := b.fl.State(f.ID); return cur }
	if !stands(st, now(), visit) {
		t.Error("nothing changed")
	}
	b.m.count(t.Context(), spender{flow: f.ID, visit: visit}, "s1", "t1", agentproto.ModelUse{Tokens: 1000}, 1000)
	if cur := now(); !stands(st, cur, visit) || cur.Summary().Use.Tokens != 1000 {
		t.Errorf("a turn was counted, %d tokens", cur.Summary().Use.Tokens)
	}
	node, _ := st.Graph().Node("build")
	node.Work = "Build something else."
	if _, err := b.m.Act(t.Context(), you, nil, agentproto.FlowAct{Flow: f.ID, Do: agentproto.FlowDoChange, Text: "It is something else.", Ops: []agentproto.FlowOp{{Op: agentproto.FlowOpSet, Node: &node}}}); err != nil {
		t.Fatal(err)
	}
	if stands(st, now(), visit) {
		t.Error("its node was changed")
	}
	st = now()
	b.do(f.ID, agentproto.FlowDoPause, "", "", "")
	if stands(st, now(), visit) {
		t.Error("the run was paused")
	}
}

// What the user does to a run while Kong acts for it counts: no session is made
// for a node that was called off, and none that was is woken.
func TestANodeThatIsCalledOffMeanwhile(t *testing.T) {
	for _, tc := range []struct {
		name string
		made int // sessions made in vain
	}{{"its folder is made", 0}, {"its session is made", 1}} {
		b := newBench(t)
		b.agent = polite
		f := b.draw(abreast())
		once := true
		pause := func() {
			if once {
				once = false
				if _, err := b.m.Act(t.Context(), you, nil, agentproto.FlowAct{Flow: f.ID, Do: agentproto.FlowDoPause}); err != nil {
					t.Error(err)
				}
			}
		}
		if tc.made == 0 {
			b.beside = pause
		} else {
			b.making = pause
		}
		if f = b.play(f.ID); f.State != agentproto.FlowPaused || len(b.wakes) != 0 || len(b.briefs["app"])+len(b.briefs["Server"]) != 0 {
			t.Fatalf("%s: the run is %s, the app was told %q, the server %q", tc.name, f.State, b.briefs["app"], b.briefs["Server"])
		}
		b.do(f.ID, agentproto.FlowDoResume, "", "", "")
		if f = b.play(f.ID); f.State != agentproto.FlowOver || len(b.made) != 4+tc.made {
			t.Fatalf("%s: the run is %s at %q, with %d sessions for four nodes", tc.name, f.State, at(f), len(b.made))
		}
	}
}
